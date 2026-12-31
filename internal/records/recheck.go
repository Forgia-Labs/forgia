package records

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Steering recheck (FD-015 SDD-001): evidence that a delivered artifact was
// checked again against a newer revision of a verify-only guide. A recheck is
// stored beside its attempt as steering-recheck-NNNNNN.json. It never enters
// the review list, the decision bindings or verifyChain, and an invalid
// recheck does not make the attempt corrupt.
//
// The records trust the completeness of the attempt directory, as they do for
// review rounds: a gap in the sequence is recheck_invalid, but the removal of
// the newest recheck file cannot be detected.

const repairRecheck = "records are never edited; restore the recheck record from a backup"

// ---- load and verify ----

// reportArtifacts returns the artifacts of the stored report that have a
// path, as (path, sha256), without duplicates, sorted by path then digest.
func (a *attemptRec) reportArtifacts() []FileDigest {
	if a.ReportDoc == nil {
		return nil
	}
	seen := map[FileDigest]bool{}
	out := []FileDigest{}
	for _, x := range a.ReportDoc.Payload.Artifacts {
		if x.Path == "" {
			continue
		}
		fd := FileDigest{Path: x.Path, SHA256: x.SHA256}
		if !seen[fd] {
			seen[fd] = true
			out = append(out, fd)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].SHA256 < out[j].SHA256
	})
	return out
}

// loadRechecks reads the steering recheck entries of one attempt directory and
// applies the load rules L1 to L8. All rules read record files only, so the
// shallow and the deep load agree. Findings go to RecheckIssues, never to
// Issues.
//
// Every entry whose name is a recheck name counts, whatever it is: an entry
// that is not a regular file, or that the read policy denies, is an invalid
// recheck and is never opened. Skipping it would let an older record stand as
// the latest one; failing the load would let one evidence file block the
// attempt's own records. Other I/O failures are errors.
func (a *attemptRec) loadRechecks(ctx context.Context, s *vault.Store, sc *Schemas, st *sddState, has map[string]vault.DirEntry) error {
	var seqs []int
	for name := range has {
		if n, ok := parseRecheckFile(name); ok {
			seqs = append(seqs, n)
		}
	}
	if len(seqs) == 0 {
		return nil
	}
	sort.Ints(seqs)
	want := a.reportArtifacts()
	for i, n := range seqs {
		name := RecheckFile(n)
		rel := a.Dir + "/" + name
		before := len(a.RecheckIssues)
		bad := func(ptr, msg string) {
			a.RecheckIssues = append(a.RecheckIssues, issue(RuleRecheckInvalid, rel, ptr, msg, repairRecheck))
		}
		var rf *recFile
		var is []contract.Issue
		denied := func(err error) bool { return vault.CodeOf(err) == vault.CodePolicyDenied }
		switch err := s.CheckRead(rel); {
		case has[name].Kind != vault.KindFile:
			bad("", "the recheck entry is not a regular file")
		case err != nil && denied(err):
			bad("", "the recheck record is denied for read by the guardrails policy")
		case err != nil:
			return err
		default:
			var rerr error
			if rf, is, rerr = readRec(ctx, s, sc, KindSteeringRecheck, rel); rerr != nil {
				switch {
				case denied(rerr):
					rf = nil
					bad("", "the recheck record is denied for read by the guardrails policy")
				case vault.CodeOf(rerr) == vault.CodeConflict:
					// the entry stopped being a regular file while it was read
					rf = nil
					bad("", "the recheck entry is not a regular file")
				default:
					return rerr
				}
			} else if rf == nil {
				bad("", "the recheck record disappeared while it was read")
			}
		}
		if rf == nil {
			rf = &recFile{Name: name, Rel: rel}
		}
		// L1: schema and size
		for _, x := range is {
			bad(x.Pointer, "the recheck record does not satisfy its schema: "+x.Message)
		}
		var doc *RecheckDoc
		var d RecheckDoc
		if decode(rf, &d) {
			doc = &d
			a.checkRecheck(st, doc, n, want, bad)
		}
		// L3 (contiguity) and L8 (count)
		if n != i+1 {
			bad("/sequence", "the recheck sequences of the attempt are not contiguous from 1")
		}
		if n > MaxRechecks {
			bad("/sequence", fmt.Sprintf("the attempt holds more than %d rechecks", MaxRechecks))
		}
		a.Rechecks = append(a.Rechecks, rf)
		a.RecheckDocs = append(a.RecheckDocs, doc)
		a.RecheckOK = append(a.RecheckOK, doc != nil && len(a.RecheckIssues) == before)
	}
	return nil
}

// checkRecheck applies L2 to L7 to one decoded recheck.
func (a *attemptRec) checkRecheck(st *sddState, d *RecheckDoc, fileSeq int, want []FileDigest, bad func(ptr, msg string)) {
	// L2: folder identity
	if d.FD != st.FD || d.SDD != st.SDD {
		bad("/fd", "the record names another FD or SDD than its folder")
	}
	if d.Payload.Attempt != a.ID {
		bad("/payload/attempt", "the record names another attempt than its folder")
	}
	// L3: sequence equals the file name
	if d.Sequence != fileSeq {
		bad("/sequence", "the sequence differs from the file name")
	}
	// L4: a delivered report is stored and the reviewed values equal it
	rep := a.ReportDoc
	switch {
	case a.Report == nil || rep == nil:
		bad("/payload/reviewed", "the attempt has no valid stored report")
	default:
		if rep.Payload.Outcome != "delivered" {
			bad("/payload/reviewed", "the stored report is not delivered")
		}
		if d.Payload.Reviewed.ReportSHA256 != a.Report.SHA {
			bad("/payload/reviewed/report_sha256", "the recheck does not bind the stored report")
		}
		if d.Payload.Reviewed.ContractRevision != rep.Payload.ContractRevision {
			bad("/payload/reviewed/contract_revision", "the recheck binds another contract revision than the report")
		}
		if d.Payload.Reviewed.CodeRevision != rep.Payload.CodeRevision {
			bad("/payload/reviewed/code_revision", "the recheck binds another code revision than the report")
		}
		// L5: the reviewer is not the executor
		if d.Payload.Actor.Name == rep.Payload.Actor.Name {
			bad("/payload/actor/name", "the recheck actor has the same declared name as the executor")
		}
		// L6: the bindings are the local artifacts of the stored report
		if !sameDigests(d.Bindings.Artifacts, want) {
			bad("/bindings/artifacts", "the bound artifacts are not the local artifacts of the stored report")
		}
	}
	// L7: no duplicate guide or check
	if ptr, dup := duplicateInRecheck(d.Payload); dup {
		bad(ptr, "a guide or a check id appears twice")
	}
}

func sameDigests(a, b []FileDigest) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// duplicateInRecheck returns the pointer (relative to the record) of the
// first duplicate guide identity, guide path or check id.
func duplicateInRecheck(p RecheckPayload) (string, bool) {
	ids, paths := map[[2]string]bool{}, map[string]bool{}
	for i, g := range p.Guides {
		id := [2]string{g.Package, g.Document}
		if ids[id] {
			return fmt.Sprintf("/payload/guides/%d/document", i), true
		}
		if paths[g.Path] {
			return fmt.Sprintf("/payload/guides/%d/path", i), true
		}
		ids[id], paths[g.Path] = true, true
		checks := map[string]bool{}
		for j, c := range g.Checks {
			if checks[c.ID] {
				return fmt.Sprintf("/payload/guides/%d/checks/%d/id", i, j), true
			}
			checks[c.ID] = true
		}
	}
	return "", false
}

// recheckSeq returns the sequence in the file name of a recheck record.
func recheckSeq(rf *recFile) int {
	n, _ := parseRecheckFile(rf.Name)
	return n
}

// ---- eligibility and evidence ----

// lifeState is what closes an SDD for rechecks.
type lifeState struct {
	finalized, archived, sddTerminal, fdTerminal bool
}

func (l lifeState) closed() bool {
	return l.finalized || l.archived || l.sddTerminal || l.fdTerminal
}

// lifeOf reads the closing state of the SDD of st: a valid finalization, an
// archived item of its identity, a cancelled SDD, a terminal parent FD.
func lifeOf(ctx context.Context, s *vault.Store, st *sddState, d contract.Derived) (lifeState, error) {
	l := lifeState{finalized: st.finalized()}
	if d == nil {
		d = contract.StoredOnly{}
	}
	_, _, ok, err := d.Archived("sdd:" + st.FD + "/" + st.SDD)
	if err != nil {
		return l, err
	}
	l.archived = ok
	if l.sddTerminal, err = contract.StoredTerminal(ctx, s, contract.Ref{Kind: vault.DocSDD, FD: st.FD, SDD: st.SDD}); err != nil {
		return l, err
	}
	if l.fdTerminal, err = contract.StoredTerminal(ctx, s, contract.Ref{Kind: vault.DocFD, FD: st.FD}); err != nil {
		return l, err
	}
	return l, nil
}

func (a *attemptRec) delivered() bool {
	return a.Report != nil && a.ReportDoc != nil && a.ReportDoc.Payload.Outcome == "delivered"
}

func (a *attemptRec) rejected() bool {
	return a.Decision != nil && (a.DecisionDoc == nil || a.DecisionDoc.Payload.Decision != "accepted")
}

// eligible is the predicate of G1 for attempt a: the attempt with the highest
// sequence; a delivered report; the consumed contract revision equals rev; no
// decision or an accepted one; the SDD not finalized, archived or terminal.
func (st *sddState) eligible(a *attemptRec, l lifeState, rev string) bool {
	return a != nil && a.Doc != nil && a == st.latest() && a.delivered() &&
		rev != "" && a.Doc.Consumed.ContractRevision == rev && !a.rejected() && !l.closed()
}

// receiptPaths returns the guideline paths of the consumed bundle.json. A
// reported artifact with one of these paths is a reading receipt. ok is false
// when the bundle was not read (shallow load) or cannot be decoded.
func (a *attemptRec) receiptPaths() (map[string]bool, bool) {
	gs, ok := a.bundleGuidelines()
	if !ok {
		return nil, false
	}
	out := map[string]bool{}
	for _, g := range gs {
		out[g.Path] = true
	}
	return out, true
}

// bundleGuidelines returns the guidelines of the consumed bundle.json.
func (a *attemptRec) bundleGuidelines() ([]contract.Guideline, bool) {
	if a.BundleCopy == nil {
		return nil, false
	}
	var b struct {
		Guidelines []contract.Guideline `json:"guidelines"`
	}
	if json.Unmarshal(a.BundleCopy, &b) != nil {
		return nil, false
	}
	return b.Guidelines, true
}

// artifactsVerified reports that every reported local artifact hashes to its
// reported digest now, and that at least one of them is not a reading
// receipt. It hashes files: only the deep readers call it. A missing, changed,
// oversized, denied or non-regular artifact is false; other failures are
// errors.
func (a *attemptRec) artifactsVerified(ctx context.Context, s *vault.Store) (bool, error) {
	receipts, ok := a.receiptPaths()
	if !ok {
		return false, nil
	}
	work := 0
	for _, x := range a.reportArtifacts() {
		res, err := s.HashFile(ctx, x.Path, MaxArtifactBytes)
		if err != nil {
			switch {
			case vault.IsNotFound(err), vault.CodeOf(err) == vault.CodeInvalidInput, vault.CodeOf(err) == vault.CodePolicyDenied,
				vault.CodeOf(err) == vault.CodeConflict:
				return false, nil
			}
			return false, err
		}
		if res.SHA256 != x.SHA256 {
			return false, nil
		}
		if !receipts[x.Path] {
			work++
		}
	}
	return work > 0, nil
}

// evidenceOf builds the SteeringEvidence of the latest attempt from a deeply
// loaded state. It is the one function behind Derived.SteeringEvidence,
// stateDerived.SteeringEvidence and the attempt view.
func evidenceOf(ctx context.Context, s *vault.Store, st *sddState, d contract.Derived, rev string) (contract.SteeringEvidence, lifeState, error) {
	var ev contract.SteeringEvidence
	l, err := lifeOf(ctx, s, st, d)
	if err != nil {
		return ev, l, err
	}
	a := st.latest()
	if a != nil {
		ev.Attempt, ev.State = a.ID, a.state()
	}
	if st.corrupt() {
		// corrupt attempt records are never eligible and establish nothing
		ev.Invalid = true
		return ev, l, nil
	}
	if a == nil {
		return ev, l, nil
	}
	if a.Report != nil {
		ev.ReportSHA256 = a.Report.SHA
	}
	ev.Eligible = st.eligible(a, l, rev)
	ev.Invalid = len(a.RecheckIssues) > 0
	for i, doc := range a.RecheckDocs {
		if doc == nil || !a.RecheckOK[i] {
			continue
		}
		rc := contract.SteeringRecheck{Sequence: doc.Sequence, Path: a.Rechecks[i].Rel, SHA256: a.Rechecks[i].SHA}
		for _, g := range doc.Payload.Guides {
			passed := len(g.Checks) > 0
			for _, c := range g.Checks {
				if c.Result != "pass" {
					passed = false
				}
			}
			rc.Guides = append(rc.Guides, contract.SteeringRecheckGuide{Package: g.Package, Document: g.Document, Path: g.Path, SHA256: g.SHA256, Passed: passed})
		}
		ev.Rechecks = append(ev.Rechecks, rc)
	}
	if a.delivered() {
		if ev.ArtifactsVerified, err = a.artifactsVerified(ctx, s); err != nil {
			return ev, l, err
		}
	}
	return ev, l, nil
}

// steeringEvidence is the deep read behind the SteeringEvidence method of both
// records implementations of contract.Derived.
func steeringEvidence(ctx context.Context, s *vault.Store, sc *Schemas, inner contract.Derived, fd, sdd, rev string) (contract.SteeringEvidence, error) {
	st, err := loadSDD(ctx, s, sc, fd, sdd)
	if err != nil {
		return contract.SteeringEvidence{}, err
	}
	ev, _, err := evidenceOf(ctx, s, st, inner, rev)
	return ev, err
}

// ---- the attempt view ----

// currentRevision returns the contract revision of the stored SDD JSON ("" when
// it is absent or over the limit).
func currentRevision(ctx context.Context, s *vault.Store, fd, sdd string) (string, error) {
	ref := contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: sdd}
	doc, err := s.ReadFile(ctx, ref.Paths().JSON, contract.MaxContractBytes)
	switch {
	case err == nil:
		return doc.Revision, nil
	case vault.IsNotFound(err) || tooLarge(err):
		return "", nil
	}
	return "", err
}

// recheckFilesView lists the stored recheck files of an attempt.
func (a *attemptRec) recheckFilesView() []any {
	out := []any{}
	for _, rf := range a.Rechecks {
		if rf == nil || rf.Data == nil {
			continue
		}
		out = append(out, map[string]any{"file": rf.Name, "sequence": recheckSeq(rf), "sha256": rf.SHA})
	}
	return out
}

// steeringProjection returns the steering_verification member of the attempt
// view of a, or nil when the kit has no steering view or the project selects
// no steering. st must be deeply loaded. It is a deep read: it hashes the
// reported artifacts and the selected guide files.
func steeringProjection(ctx context.Context, s *vault.Store, k Kit, st *sddState, a *attemptRec) (map[string]any, error) {
	view := k.Env.Steering
	if view == nil {
		return nil, nil
	}
	guidelines, bundleOK := a.bundleGuidelines()
	drift := contract.SteeringDrift(ctx, s, view, guidelines)
	if !drift.Selected {
		return nil, nil
	}
	if !bundleOK && !drift.Unknown {
		drift = contract.SteeringDriftResult{Selected: true, PinsRevision: drift.PinsRevision, Unknown: true,
			Reason: "the consumed bundle of the attempt cannot be read"}
	}
	rev, err := currentRevision(ctx, s, st.FD, st.SDD)
	if err != nil {
		return nil, err
	}
	ev, life, err := evidenceOf(ctx, s, st, k.Env.Derived, rev)
	if err != nil {
		return nil, err
	}
	// History: a closed SDD, or an attempt that is superseded, rejected or
	// bound to another revision. Corrupt attempt records are not history: the
	// evidence is invalid and the status is unknown.
	flags := contract.SteeringFlags{Historical: life.closed()}
	if !flags.Historical && !st.corrupt() {
		flags.Historical = a != st.latest() || a.rejected() || a.Doc == nil || a.Doc.Consumed.ContractRevision != rev
	}
	if !flags.Historical && !drift.Unknown {
		if flags.GuidesVerified, err = contract.VerifySteeringGuides(ctx, s, drift.Changed()); err != nil {
			return nil, err
		}
	}
	status := contract.SteeringVerification(drift, ev, flags)
	guides := []any{}
	for _, r := range drift.Records {
		g := map[string]any{"package": r.Package, "document": r.Document, "state": r.State,
			"pinned": map[string]any{"path": r.Path, "sha256": r.SHA256}}
		if r.Selected.Path != "" {
			g["selected"] = map[string]any{"path": r.Selected.Path, "sha256": r.Selected.SHA256}
		}
		guides = append(guides, g)
	}
	out := map[string]any{
		"status": status.Status, "pins_revision": drift.PinsRevision, "guides": guides,
		"rechecks": a.recheckFilesView(), "issues": IssuesView(nonNil(a.RecheckIssues)),
	}
	if drift.Unknown {
		out["reason"] = drift.Reason
	}
	if len(drift.Missing) > 0 {
		missing := []any{}
		for _, m := range drift.Missing {
			missing = append(missing, map[string]any{"package": m.Package, "document": m.Document, "path": m.Path, "sha256": m.SHA256})
		}
		out["missing"] = missing
	}
	if status.Record != nil {
		out["record"] = map[string]any{"path": status.Record.Path, "sequence": status.Record.Sequence, "sha256": status.Record.SHA256}
	}
	return out, nil
}

// ---- the Work Log block ----

// renderRechecks writes the recorded rechecks of an attempt as history. It
// writes nothing for an attempt without recheck files, and never a status: the
// Work Log stays a function of the records alone.
func renderRechecks(b *strings.Builder, a *attemptRec) {
	if len(a.Rechecks) == 0 {
		return
	}
	b.WriteString("#### Steering recheck\n\n")
	for i, rf := range a.Rechecks {
		n := recheckSeq(rf)
		d := a.RecheckDocs[i]
		if d == nil {
			b.WriteString(fmt.Sprintf("- Recheck %d: invalid record, not rendered\n", n))
			continue
		}
		p := d.Payload
		plain(b, fmt.Sprintf("Recheck %d recorded", n), d.RecordedAt)
		actorBlock(b, fmt.Sprintf("Recheck %d reviewer", n), p.Actor)
		plain(b, fmt.Sprintf("Recheck %d report sha256", n), p.Reviewed.ReportSHA256)
		plain(b, fmt.Sprintf("Recheck %d attestation", n), d.Attestation)
		for j, g := range p.Guides {
			plain(b, fmt.Sprintf("Recheck %d guide %d", n, j+1), g.Package+" "+g.Document)
			field(b, fmt.Sprintf("Recheck %d guide %d path", n, j+1), g.Path)
			plain(b, fmt.Sprintf("Recheck %d guide %d sha256", n, j+1), g.SHA256)
			for x, c := range g.Checks {
				plain(b, fmt.Sprintf("Recheck %d guide %d check %d", n, j+1, x+1), c.ID+" "+c.Result)
				field(b, fmt.Sprintf("Recheck %d guide %d check %d evidence", n, j+1, x+1), c.Evidence)
			}
		}
	}
	b.WriteString("\n")
}

// ---- the write ----

// SteeringRecheck records a steering recheck of an attempt
// (steering-recheck-NNNNNN.json). The sequence and the artifact bindings are
// computed by the server. An exact retry of a stored valid payload is a read:
// it returns the stored record and writes nothing.
func SteeringRecheck(ctx context.Context, tx *vault.Tx, k Kit, r PayloadRequest) (*Result, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	if err := validateSDDRef(r.FD, r.SDD); err != nil {
		return nil, err
	}
	if r.Now.IsZero() {
		return nil, invalid("", "", "now is required: the recording time is taken from the request only")
	}
	tree, canon, err := k.Schemas.parsePayload(KindSteeringRecheck, r.Payload)
	if err != nil {
		return nil, err
	}
	c := &wctx{ctx: ctx, tx: tx, k: k, fd: r.FD, sdd: r.SDD, tree: tree, canon: canon, now: r.Now,
		attempt: tree.Get("attempt").Str}
	var p RecheckPayload
	if err := json.Unmarshal(canon, &p); err != nil {
		return nil, vault.Errorf(vault.CodeIO, "a validated payload does not decode")
	}
	// retry: a read of an existing valid record, nothing else runs
	if res, done, err := c.recheckRetry(); done || err != nil {
		return res, err
	}
	if err := scanError(ScanPayload(KindSteeringRecheck, tree)); err != nil {
		return nil, err
	}
	if err := recheckPathRule(tx.Store, p); err != nil {
		return nil, err
	}
	if err := c.loadPairs(); err != nil {
		return nil, err
	}
	if c.st, err = strictState(ctx, tx.Store, k.Schemas, c.fd, c.sdd); err != nil {
		return nil, err
	}
	if c.att = c.st.find(c.attempt); c.att == nil {
		if inc := c.st.findIncomplete(c.attempt); inc != nil {
			return nil, blockersError([]contract.Issue{issue(RuleAttemptIncomplete, inc.Dir, "",
				"the attempt directory has no attempt.json: it is incomplete", "repeat the identical attempt_open or run forgia attempt repair")})
		}
		return nil, blockersError([]contract.Issue{issue(RuleAttemptMissing, attemptDir(c.fd, c.sdd, c.attempt), "/attempt",
			"no committed attempt has this id", "open the attempt first")})
	}
	blockers, artifacts, err := recheckGuards(c, p)
	if err != nil {
		return nil, err
	}
	if err := blockersError(blockers); err != nil {
		return nil, err
	}
	seq := 1
	for _, rf := range c.att.Rechecks {
		if n := recheckSeq(rf); n >= seq {
			seq = n + 1
		}
	}
	data, err := buildRecord(KindSteeringRecheck, c.fd, c.sdd, canon, c.now,
		map[string]any{"sequence": seq, "bindings": RecheckBindings{Artifacts: artifacts}})
	if err != nil {
		return nil, err
	}
	res, err := c.finish(KindSteeringRecheck, path.Join(c.att.Dir, RecheckFile(seq)), data)
	if err != nil {
		return nil, err
	}
	res.Sequence = seq
	return res, nil
}

// recheckRetry looks for a stored valid recheck of the attempt with the same
// canonical payload. It only reads (through the store, under its read policy).
func (c *wctx) recheckRetry() (*Result, bool, error) {
	st, err := loadSDDMode(c.ctx, c.tx.Store, c.k.Schemas, c.fd, c.sdd, false)
	if err != nil {
		return nil, false, err
	}
	a := st.find(c.attempt)
	if a == nil {
		return nil, false, nil
	}
	for i, rf := range a.Rechecks {
		if !a.RecheckOK[i] || rf.Tree == nil || !bytes.Equal(payloadOf(rf.Tree), c.canon) {
			continue
		}
		res := resultFrom(KindSteeringRecheck, c.fd, c.sdd, c.attempt, rf, false)
		res.Sequence = a.RecheckDocs[i].Sequence
		if res.ViewStale, err = viewStale(c.ctx, c.tx.Store, c.k, st); err != nil {
			return nil, false, err
		}
		return res, true, nil
	}
	return nil, false, nil
}

// recheckPathRule applies the path rule to every guide path of a new payload:
// a clean project-relative path under .forgia/steering/ that the read policy
// allows.
func recheckPathRule(s *vault.Store, p RecheckPayload) error {
	var out []contract.Issue
	for i, g := range p.Guides {
		ptr := fmt.Sprintf("/guides/%d/path", i)
		if CleanRel(g.Path) != nil || path.Clean(g.Path) != g.Path || !strings.HasPrefix(g.Path, contract.SteeringPrefix) {
			out = append(out, issue(RulePathInvalid, "", ptr, "the guide path is not a clean project-relative path under "+contract.SteeringPrefix,
				"name the selected document path of the guide"))
			continue
		}
		if err := s.CheckRead(g.Path); err != nil {
			if vault.CodeOf(err) == vault.CodePolicyDenied {
				return &IssueError{Code: vault.CodePolicyDenied, Details: []contract.Issue{issue("policy_denied", "", ptr,
					"the guide path is denied for read by the guardrails policy", "a denied guide cannot be rechecked")}}
			}
			return err
		}
	}
	if len(out) > 0 {
		sortIssues(out)
		return &IssueError{Code: vault.CodeInvalidInput, Details: out}
	}
	return nil
}

// recheckGuards returns every blocker of a new recheck and the verified local
// artifacts of the report (the server bindings).
func recheckGuards(c *wctx, p RecheckPayload) ([]contract.Issue, []FileDigest, error) {
	a, st := c.att, c.st
	var out []contract.Issue
	add := func(rule, rel, ptr, msg, repair string) { out = append(out, issue(rule, rel, ptr, msg, repair)) }

	// stored rechecks
	if len(a.RecheckIssues) > 0 {
		add(RuleRecheckInvalid, a.Dir, "", "a stored recheck of the attempt is invalid", "forgia attempt show names the findings; "+repairRecheck)
	}
	if len(a.Rechecks) >= MaxRechecks {
		add(RuleMaxRechecks, a.Dir, "", fmt.Sprintf("the attempt already holds %d rechecks", MaxRechecks), "rebind the SDD to the selected guide and open a new attempt")
	}

	// eligibility (G1)
	life, err := lifeOf(c.ctx, c.tx.Store, st, c.k.Env.Derived)
	if err != nil {
		return nil, nil, err
	}
	rev := ""
	if c.sp != nil && c.sp.JSON != nil {
		rev = c.sp.ContractRevision
	}
	if life.finalized {
		add(RuleRecheckNotEligible, finalizationPath(c.fd, c.sdd), "", "the SDD is finalized: rechecking ends at finalization", "record follow-up work in a new SDD")
	}
	if life.archived {
		add(RuleRecheckNotEligible, sddDir(c.fd, c.sdd), "", "the SDD is archived", "nothing to do")
	}
	if life.sddTerminal {
		add(RuleSDDCancelled, contract.Ref{Kind: vault.DocSDD, FD: c.fd, SDD: c.sdd}.Paths().Lifecycle, "", "the SDD is cancelled", "nothing to do")
	}
	if life.fdTerminal {
		add(RuleFDTerminal, contract.Ref{Kind: vault.DocFD, FD: c.fd}.Paths().Lifecycle, "", "the parent FD is terminal", "nothing to do")
	}
	if top := st.latest(); top != nil && a != top {
		add(RuleNotLatestAttempt, a.Dir, "/attempt", "only the attempt with the highest sequence can be rechecked", "recheck "+top.ID)
	}
	if a.rejected() {
		add(RuleRecheckNotEligible, a.Dir+"/"+fileDecision, "/attempt", "the attempt is rejected", "rebind the SDD and open a new attempt")
	}
	if a.Doc == nil || a.Doc.Consumed.ContractRevision != rev {
		add(RuleAttemptOutdated, a.Dir+"/"+fileAttempt, "", "the attempt consumed another contract revision than the current one", "rebind and review the current revision, then open a new attempt")
	}
	rep := a.ReportDoc
	switch {
	case a.Report == nil || rep == nil:
		add(RuleReportMissing, a.Dir+"/"+fileReport, "", "the attempt has no report yet", "the executor reports first")
		return out, nil, nil
	case rep.Payload.Outcome != "delivered":
		add(RuleReportNotDelivered, a.Dir+"/"+fileReport, "/payload/outcome", "the report outcome is not delivered", "only a delivered artifact can be rechecked")
	}

	// bindings and provenance
	if p.Reviewed.ReportSHA256 != a.Report.SHA {
		add(RuleReviewBinding, "", "/reviewed/report_sha256", "the recheck does not bind the stored report digest", "quote record_sha256 of the report result")
	}
	if p.Reviewed.ContractRevision != rep.Payload.ContractRevision {
		add(RuleReviewBinding, "", "/reviewed/contract_revision", "the recheck names another contract revision than the report", "use the contract revision of the report")
	}
	if p.Reviewed.CodeRevision != rep.Payload.CodeRevision {
		add(RuleReviewBinding, "", "/reviewed/code_revision", "the recheck names another code revision than the report", "use the code revision of the report")
	}
	if p.Actor.Name == rep.Payload.Actor.Name {
		add(RuleReviewerNotIndep, "", "/actor/name", "the recheck actor has the same declared name as the executor", "a different actor rechecks")
	}
	if ptr, dup := duplicateInRecheck(p); dup {
		add(RuleDuplicateID, "", strings.TrimPrefix(ptr, "/payload"), "a guide or a check id appears twice", "name each guide and each check once")
	}

	// reported local artifacts (G5) and reading receipts (X2)
	receipts, ok := a.receiptPaths()
	if !ok {
		return nil, nil, &contract.PreconditionError{Details: []contract.Issue{issue(RuleAttemptCorrupt, a.Dir+"/"+fileBundle, "",
			"the consumed bundle cannot be read", "forgia attempt show")}}
	}
	artifacts := a.reportArtifacts()
	work := 0
	for _, x := range artifacts {
		if err := c.tx.Store.CheckRead(x.Path); err != nil {
			if vault.CodeOf(err) == vault.CodePolicyDenied {
				return nil, nil, &IssueError{Code: vault.CodePolicyDenied, Details: []contract.Issue{issue("policy_denied", a.Dir+"/"+fileReport, "",
					"a reported artifact path is denied for read by the guardrails policy", "a denied artifact cannot be rechecked")}}
			}
			return nil, nil, err
		}
		if !receipts[x.Path] {
			work++
		}
		res, err := c.tx.Store.HashFile(c.ctx, x.Path, MaxArtifactBytes)
		switch {
		case err == nil && res.SHA256 == x.SHA256:
		case err == nil:
			add(RuleArtifactDigest, a.Dir+"/"+fileReport, "", "a reported artifact no longer hashes to its reported sha256", "recheck the artifact that was delivered, or deliver a new attempt")
		case vault.IsNotFound(err) || vault.CodeOf(err) == vault.CodeInvalidInput:
			add(RuleArtifactDigest, a.Dir+"/"+fileReport, "", "a reported artifact is missing or not a regular file within the size limit", "restore the delivered artifact")
		default:
			return nil, nil, err
		}
	}
	if work == 0 {
		add(RuleRecheckNotEligible, a.Dir+"/"+fileReport, "/payload/artifacts",
			"the report names no local artifact besides reading receipts: a code revision, a URI or a consumed guideline path is not a verifiable artifact",
			"a recheck needs a reported artifact file of the work")
	}

	// selection and guides
	drift := contract.SteeringDrift(c.ctx, c.tx.Store, c.k.Env.Steering, mustGuidelines(a))
	switch {
	case !drift.Selected:
		add(contract.RuleSteeringUnselected, "", "", "the project selects no steering", "a recheck needs an active steering selection")
	case drift.Unknown:
		add(contract.RuleSteeringUnresolved, "", "", drift.Reason, "repair the steering selection, then retry")
	default:
		member := map[contract.SteeringGuide]bool{}
		for _, g := range drift.Changed() {
			member[g] = true
		}
		for i, g := range p.Guides {
			ptr := fmt.Sprintf("/guides/%d", i)
			sg := contract.SteeringGuide{Package: g.Package, Document: g.Document, Path: g.Path, SHA256: g.SHA256}
			if !member[sg] {
				add(RuleRecheckGuide, "", ptr, "the guide is not a changed verify-only guide of the attempt with this package, document, path and sha256",
					"name the selected revision of a verify-only guide that changed; other changes need a rebind")
				continue
			}
			ok, err := contract.VerifySteeringGuides(c.ctx, c.tx.Store, []contract.SteeringGuide{sg})
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				add(RuleRecheckGuide, g.Path, ptr+"/sha256", "the guide file does not hash to the selected sha256 now", "repair the steering package, then retry")
			}
		}
	}
	return out, artifacts, nil
}

// mustGuidelines returns the guidelines of the consumed bundle (nil when it
// cannot be decoded; the caller has checked receiptPaths first).
func mustGuidelines(a *attemptRec) []contract.Guideline {
	gs, _ := a.bundleGuidelines()
	return gs
}
