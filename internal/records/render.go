package records

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// effectiveStatus returns the effective status value of the SDD (mirrored in
// the WORKLOG.md frontmatter).
func effectiveStatus(ctx context.Context, s *vault.Store, k Kit, fd, sdd string) (string, error) {
	st, err := loadSDDMode(ctx, s, k.Schemas, fd, sdd, false)
	if err != nil {
		return "", err
	}
	return effectiveStatusOf(ctx, s, k, st)
}

// stateDerived answers the records questions from an already loaded state (so
// one render reads the records once) and delegates the catalog to inner.
type stateDerived struct {
	st    *sddState
	inner contract.Derived
	s     *vault.Store
	sc    *Schemas
}

// SteeringEvidence performs its own deep load (the loaded state may be
// shallow), through the same function as Derived.SteeringEvidence.
func (d stateDerived) SteeringEvidence(_, _, rev string) (contract.SteeringEvidence, error) {
	return steeringEvidence(context.Background(), d.s, d.sc, d.inner, d.st.FD, d.st.SDD, rev)
}

func (d stateDerived) AttemptsPresent(string, string) (bool, error) {
	return len(d.st.Attempts) > 0 || d.st.corrupt(), nil
}
func (d stateDerived) UndecidedAttempt(string, string) (bool, error) {
	if d.st.corrupt() {
		return true, nil
	}
	for _, a := range d.st.Attempts {
		if a.Decision == nil {
			return true, nil
		}
	}
	return false, nil
}
func (d stateDerived) AcceptedFor(_, _, rev string) (bool, error) { return d.st.acceptedFor(rev), nil }
func (d stateDerived) Finalized(string, string) (bool, error)     { return d.st.finalized(), nil }
func (d stateDerived) Archived(id string) (string, string, bool, error) {
	return d.inner.Archived(id)
}

func effectiveStatusOf(ctx context.Context, s *vault.Store, k Kit, st *sddState) (string, error) {
	fd, sdd := st.FD, st.SDD
	ref := contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: sdd}
	lc, _, _, err := contract.LoadLifecycle(ctx, s, k.Env.Validator, ref)
	if err != nil {
		return "", err
	}
	rev := ""
	doc, err := s.ReadFile(ctx, ref.Paths().JSON, contract.MaxContractBytes)
	switch {
	case err == nil:
		rev = doc.Revision
	case vault.IsNotFound(err) || tooLarge(err):
	default:
		return "", err
	}
	var inner contract.Derived = k.Env.Derived
	if inner == nil {
		inner = contract.StoredOnly{}
	} else if rd, ok := inner.(*Derived); ok {
		inner = rd.inner
	}
	es, err := contract.EffectiveSDD(lc, rev, fd, sdd, stateDerived{st: st, inner: inner, s: s, sc: k.Schemas})
	if err != nil {
		return "", err
	}
	return es.Value, nil
}

// Render returns the WORKLOG.md bytes of one SDD, deterministic from the
// records plus the effective status. It reads only and returns nil when the SDD
// has no committed attempt (such an SDD has no WORKLOG.md).
func Render(ctx context.Context, s *vault.Store, k Kit, fd, sdd string) ([]byte, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	st, err := loadSDDMode(ctx, s, k.Schemas, fd, sdd, false)
	if err != nil {
		return nil, err
	}
	return renderState(ctx, s, k, st)
}

func renderState(ctx context.Context, s *vault.Store, k Kit, st *sddState) ([]byte, error) {
	if len(st.Attempts) == 0 {
		return nil, nil
	}
	status, err := effectiveStatusOf(ctx, s, k, st)
	if err != nil {
		return nil, err
	}
	return worklog(st, status), nil
}

// viewStale reports (read-only) that WORKLOG.md is absent while attempts exist
// or differs from Render.
func viewStale(ctx context.Context, s *vault.Store, k Kit, st *sddState) (bool, error) {
	want, err := renderState(ctx, s, k, st)
	if err != nil || want == nil {
		return false, err
	}
	doc, err := s.ReadFile(ctx, worklogPath(st.FD, st.SDD), 8<<20)
	switch {
	case err == nil:
		return !bytes.Equal(doc.Data, want), nil
	case vault.IsNotFound(err) || tooLarge(err):
		return true, nil
	}
	return false, err
}

// RenderWrite regenerates WORKLOG.md after a record write: Create when absent,
// else Replace with the revision just read (no write when the bytes are
// already current). Result keys: path, written, replaced_sha256?.
func RenderWrite(ctx context.Context, tx *vault.Tx, k Kit, fd, sdd string) (map[string]any, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	st, err := loadSDDMode(ctx, tx.Store, k.Schemas, fd, sdd, false)
	if err != nil {
		return nil, err
	}
	return renderWriteState(ctx, tx, k, st)
}

func renderWriteState(ctx context.Context, tx *vault.Tx, k Kit, st *sddState) (map[string]any, error) {
	rel := worklogPath(st.FD, st.SDD)
	out := map[string]any{"path": rel, "written": false}
	want, err := renderState(ctx, tx.Store, k, st)
	if err != nil || want == nil {
		return out, err
	}
	doc, err := tx.ReadFile(ctx, rel, 8<<20)
	switch {
	case err == nil:
		if bytes.Equal(doc.Data, want) {
			return out, nil
		}
		out["replaced_sha256"] = doc.Revision
		if _, err := tx.Replace(ctx, rel, doc.Revision, want); err != nil {
			return out, err
		}
	case vault.IsNotFound(err):
		if _, err := tx.Create(ctx, rel, want); err != nil {
			return out, err
		}
	default:
		return out, err
	}
	out["written"] = true
	return out, nil
}

// quote writes a client text as blockquote lines inside a list item, so no
// field can forge a heading, frontmatter or a fenced block.
func quote(b *strings.Builder, text string) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.NewReplacer(" ", "\n", " ", "\n", "\u0085", "\n", "\v", "\n", "\f", "\n").Replace(text)
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			b.WriteString("  >\n")
			continue
		}
		b.WriteString("  > " + line + "\n")
	}
}

// field writes "- label:" followed by the quoted client text.
func field(b *strings.Builder, label, text string) {
	b.WriteString("- " + label + ":\n")
	quote(b, text)
}

// plain writes a value that the schema constrains to a single safe line (ids,
// digests, times, enum values, numbers).
func plain(b *strings.Builder, label, value string) {
	b.WriteString("- " + label + ": " + value + "\n")
}

func actorBlock(b *strings.Builder, label string, a contract.Actor) {
	field(b, label, a.Name)
	plain(b, label+" kind", a.Kind)
	for _, f := range []struct{ n, v string }{{"model", a.Model}, {"harness", a.Harness}, {"session", a.Session}} {
		if f.v != "" {
			field(b, label+" "+f.n, f.v)
		}
	}
}

func codeRevisionBlock(b *strings.Builder, label string, c CodeRevision) {
	plain(b, label+" vcs", c.VCS)
	if c.Commit != "" {
		plain(b, label+" commit", c.Commit)
	}
	plain(b, label+" dirty", fmt.Sprintf("%t", c.Dirty))
}

func worklog(st *sddState, status string) []byte {
	var b strings.Builder
	b.WriteString("---\nid: " + st.SDD + "\nfd: " + st.FD + "\nstatus: " + status + "\n---\n\n")
	b.WriteString("<!-- Generated by Forgia from the attempt records. Do not edit: the next record write or `forgia attempt render` overwrites this file. -->\n\n")
	b.WriteString("## Work Log\n\n")
	for _, a := range st.Attempts {
		renderAttempt(&b, a)
	}
	b.WriteString("### Retrospective\n\n")
	if st.FinalDoc == nil {
		b.WriteString("Not finalized.\n")
		return []byte(b.String())
	}
	f := st.FinalDoc
	plain(&b, "Attempt", f.Payload.Attempt)
	plain(&b, "Finalized at", f.RecordedAt)
	actorBlock(&b, "Finalized by", f.Payload.Actor)
	plain(&b, "Attestation", f.Attestation)
	field(&b, "What worked", f.Payload.Retrospective.Worked)
	field(&b, "What did not work", f.Payload.Retrospective.DidntWork)
	field(&b, "Suggestions", f.Payload.Retrospective.Suggest)
	return []byte(b.String())
}

func renderAttempt(b *strings.Builder, a *attemptRec) {
	b.WriteString("### Attempt " + a.ID + "\n\n")
	if a.Doc == nil {
		b.WriteString("The records of this attempt are invalid and are not rendered; run `forgia attempt list` for the findings.\n\n")
		return
	}
	d := a.Doc
	b.WriteString("#### Agent\n\n")
	actorBlock(b, "Executor", d.Payload.Actor)
	plain(b, "Sequence", fmt.Sprintf("%d", d.Sequence))
	plain(b, "Opened", d.RecordedAt)
	if a.ReportDoc != nil {
		plain(b, "Reported", a.ReportDoc.RecordedAt)
	} else {
		plain(b, "Reported", "not yet")
	}
	if d.Payload.Supersedes != "" {
		plain(b, "Supersedes", d.Payload.Supersedes)
	}
	plain(b, "Contract revision", d.Consumed.ContractRevision)
	plain(b, "Attestation", d.Attestation)
	b.WriteString("\n#### Decisions\n\n")
	if r := a.ReportDoc; r != nil {
		for i, x := range r.Payload.Decisions {
			field(b, fmt.Sprintf("Decision %d what", i+1), x.What)
			field(b, fmt.Sprintf("Decision %d why", i+1), x.Why)
		}
		for i, x := range r.Payload.Deviations {
			field(b, fmt.Sprintf("Deviation %d", i+1), x)
		}
		if len(r.Payload.Decisions)+len(r.Payload.Deviations) == 0 {
			b.WriteString("None recorded.\n")
		}
	} else {
		b.WriteString("No report recorded.\n")
	}
	b.WriteString("\n#### Output\n\n")
	if r := a.ReportDoc; r != nil {
		p := r.Payload
		plain(b, "Outcome", p.Outcome)
		codeRevisionBlock(b, "Code revision", p.CodeRevision)
		for i, c := range p.Changes {
			field(b, fmt.Sprintf("Change %d path", i+1), c.Path)
			plain(b, fmt.Sprintf("Change %d kind", i+1), c.Change)
			if c.SHA256 != "" {
				plain(b, fmt.Sprintf("Change %d sha256", i+1), c.SHA256)
			}
		}
		field(b, "Environment os", p.Environment.OS)
		field(b, "Environment arch", p.Environment.Arch)
		for i, t := range p.Environment.Toolchains {
			field(b, fmt.Sprintf("Toolchain %d name", i+1), t.Name)
			field(b, fmt.Sprintf("Toolchain %d version", i+1), t.Version)
		}
		for i, t := range p.Tests {
			plain(b, fmt.Sprintf("Test %d id", i+1), t.ID)
			field(b, fmt.Sprintf("Test %d command", i+1), t.Command)
			plain(b, fmt.Sprintf("Test %d result", i+1), t.Result)
			field(b, fmt.Sprintf("Test %d evidence", i+1), t.Evidence)
		}
		for i, c := range p.Criteria {
			plain(b, fmt.Sprintf("Criterion %d id", i+1), c.ID)
			plain(b, fmt.Sprintf("Criterion %d claim", i+1), c.Claim)
			field(b, fmt.Sprintf("Criterion %d evidence", i+1), c.Evidence)
		}
		for i, x := range p.Problems {
			field(b, fmt.Sprintf("Problem %d", i+1), x)
		}
		for i, e := range p.Escalations {
			field(b, fmt.Sprintf("Escalation %d when", i+1), e.When)
			plain(b, fmt.Sprintf("Escalation %d route", i+1), e.Route)
			plain(b, fmt.Sprintf("Escalation %d status", i+1), e.Status)
		}
		for i, x := range p.Artifacts {
			if x.URI != "" {
				field(b, fmt.Sprintf("Artifact %d uri", i+1), x.URI)
			} else {
				field(b, fmt.Sprintf("Artifact %d path", i+1), x.Path)
			}
			plain(b, fmt.Sprintf("Artifact %d sha256", i+1), x.SHA256)
			field(b, fmt.Sprintf("Artifact %d description", i+1), x.Description)
		}
		for i, x := range p.MissingEvidence {
			field(b, fmt.Sprintf("Missing evidence %d", i+1), x)
		}
	} else {
		b.WriteString("No report recorded.\n")
	}
	b.WriteString("\n#### Review\n\n")
	if len(a.Reviews) == 0 {
		b.WriteString("No review recorded.\n")
	}
	for i, rv := range a.ReviewDocs {
		n := i + 1
		if rv == nil {
			b.WriteString(fmt.Sprintf("- Round %d: invalid record, not rendered\n", n))
			continue
		}
		p := rv.Payload
		plain(b, fmt.Sprintf("Round %d verdict", n), p.Verdict)
		actorBlock(b, fmt.Sprintf("Round %d reviewer", n), p.Actor)
		plain(b, fmt.Sprintf("Round %d recorded", n), rv.RecordedAt)
		plain(b, fmt.Sprintf("Round %d report sha256", n), p.Reviewed.ReportSHA256)
		field(b, fmt.Sprintf("Round %d independence", n), p.Independence.Statement)
		for j, c := range p.Criteria {
			plain(b, fmt.Sprintf("Round %d criterion %d", n, j+1), c.ID+" "+c.Verdict)
			field(b, fmt.Sprintf("Round %d criterion %d evidence", n, j+1), c.Evidence)
		}
		for j, t := range p.TestsRerun {
			plain(b, fmt.Sprintf("Round %d rerun %d", n, j+1), t.ID+" "+t.Result)
			field(b, fmt.Sprintf("Round %d rerun %d command", n, j+1), t.Command)
			field(b, fmt.Sprintf("Round %d rerun %d evidence", n, j+1), t.Evidence)
		}
		for j, f := range p.Findings {
			plain(b, fmt.Sprintf("Round %d finding %d severity", n, j+1), f.Severity)
			field(b, fmt.Sprintf("Round %d finding %d", n, j+1), f.Text)
			if f.Path != "" {
				field(b, fmt.Sprintf("Round %d finding %d path", n, j+1), f.Path)
			}
		}
	}
	b.WriteString("\n#### Decision\n\n")
	if dd := a.DecisionDoc; dd != nil {
		plain(b, "Decision", dd.Payload.Decision)
		actorBlock(b, "Decided by", dd.Payload.Actor)
		plain(b, "Decided at", dd.RecordedAt)
		plain(b, "Human approval (claim, "+dd.Attestation+", not verified)", fmt.Sprintf("%t", dd.Payload.HumanApproval))
		plain(b, "Reviewed rounds", fmt.Sprintf("%d", dd.Payload.ReviewedRounds))
		field(b, "Reason", dd.Payload.Reason)
		plain(b, "Bound contract revision", dd.Bindings.ContractRevision)
	} else {
		b.WriteString("Not decided.\n")
	}
	b.WriteString("\n")
	renderRechecks(b, a)
}
