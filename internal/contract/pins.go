package contract

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	constitutionPath = ".forgia/constitution.md"
	constitutionRef  = "file:" + constitutionPath
	refForbidden     = "fd:/permissions/forbidden"
	refCovering      = "fd:/permissions/write#covering"
)

// Exempt is satisfied by SDD-002C's Derived: a finalized SDD and an archived
// item are never re-evaluated against current sources.
type Exempt interface {
	Finalized(fd, sdd string) (bool, error)
	Archived(identity string) (itemRevision, terminal string, ok bool, err error)
}

// PinChange is one pin that no longer matches. Reason is one of: changed,
// missing, denied, unreadable, parent_unavailable, pair_invalid. Recorded and
// Current are digests (empty when absent); no file content is ever reported.
type PinChange struct{ Ref, Recorded, Current, Reason string }

// StaleReport is the computed staleness of a contract; it is never stored.
type StaleReport struct {
	Stale, Exempt bool
	Changes       []PinChange
}

// digestList is the digest of the canonical JSON array of list (JCS: strings
// escaped as the canonical serializer does, no whitespace).
func digestList(list []string) (string, error) {
	items := make([]*Value, len(list))
	for i, s := range list {
		items[i] = mkStr(s)
	}
	arr := &Value{Kind: KindArray, Items: items}
	return sha256Hex(arr.Serialize()), nil
}

// coveringPatterns returns the sorted, de-duplicated FD write patterns that
// cover at least one SDD write pattern (pins decision 4). Patterns that do not
// parse are skipped (they are refused by the pattern check).
func coveringPatterns(fdWrite, sddWrite []string) []string {
	var sdd []Pattern
	for _, s := range sddWrite {
		if p, err := ParsePattern(s); err == nil {
			sdd = append(sdd, p)
		}
	}
	out := []string{}
	for _, f := range fdWrite {
		fp, err := ParsePattern(f)
		if err != nil {
			continue
		}
		for _, sp := range sdd {
			if Covers(fp, sp) {
				out = append(out, f)
				break
			}
		}
	}
	return sortedUnique(out)
}

// fileReason classifies a failed pinned-file read; fatal failures (I/O,
// cancellation) are returned as errors.
func fileReason(err error) (string, error) {
	switch {
	case vault.IsNotFound(err):
		return "missing", nil
	case vault.CodeOf(err) == vault.CodePolicyDenied:
		return "denied", nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), vault.CodeOf(err) == vault.CodeIO:
		return "", err
	}
	return "unreadable", nil
}

// ComputeInputs computes the inputs tuple of a candidate in the stored order
// (FD: constitution; SDD: forbidden, covering, constitution). A constitution
// that cannot be read is the error issue input_unreadable. An SDD without a
// loaded parent is parent_unavailable.
func ComputeInputs(ctx context.Context, s *vault.Store, c Candidate) ([]Pin, []Issue, error) {
	path := c.Ref.Paths().JSON
	var issues []Issue
	var pins []Pin
	if c.Ref.Kind == vault.DocSDD {
		if c.SDD == nil || c.Parent == nil || c.Parent.FD == nil {
			return nil, []Issue{{Rule: "parent_unavailable", Severity: SeverityError, Path: path,
				Message: "the parent FD is missing or not loadable", Repair: "create or repair the parent FD first"}}, nil
		}
		fb, err := digestList(sortedUnique(c.Parent.FD.Permissions.Forbidden))
		if err != nil {
			return nil, nil, vault.Errorf(vault.CodeIO, "forbidden pin cannot be computed")
		}
		cv, err := digestList(coveringPatterns(c.Parent.FD.Permissions.Write, c.SDD.Permissions.Write))
		if err != nil {
			return nil, nil, vault.Errorf(vault.CodeIO, "covering pin cannot be computed")
		}
		pins = append(pins, Pin{Ref: refForbidden, SHA256: fb}, Pin{Ref: refCovering, SHA256: cv})
	}
	res, err := s.HashFile(ctx, constitutionPath, maxGuidelineBytes)
	if err != nil {
		if _, fatal := fileReason(err); fatal != nil {
			return nil, nil, fatal
		}
		issues = append(issues, Issue{Rule: "input_unreadable", Severity: SeverityError, Path: path, Pointer: "/inputs",
			Message: "the constitution " + classifyReadError(err),
			Repair:  "restore .forgia/constitution.md or change the vault policy"})
		return nil, issues, nil
	}
	return append(pins, Pin{Ref: constitutionRef, SHA256: res.SHA256}), issues, nil
}

// Staleness recomputes every pin of p from the current files and the current
// parent FD and compares it with the stored inputs and guidelines[].sha256. It
// is computed, never stored. An SDD needs its parent (parent_unavailable is
// stale, fail closed); an invalid pair is pair_invalid. A pinned file that is
// missing, denied or too large counts as changed with the precise reason and no
// content. A contract exempt per ex (finalized SDD, archived item) is
// {Exempt: true, Stale: false} and no pinned file is read. Changes are sorted
// by Ref.
func Staleness(ctx context.Context, s *vault.Store, p *Pair, parent *Pair, ex Exempt) (StaleReport, error) {
	if p == nil {
		return StaleReport{Stale: true, Changes: []PinChange{{Ref: "pair", Reason: "pair_invalid"}}}, nil
	}
	ref := p.Ref
	if ex != nil {
		exempt := false
		if ref.Kind == vault.DocSDD {
			f, err := ex.Finalized(ref.FD, ref.SDD)
			if err != nil {
				return StaleReport{}, err
			}
			exempt = f
			if !exempt {
				_, _, ok, err := ex.Archived("sdd:" + ref.FD + "/" + ref.SDD)
				if err != nil {
					return StaleReport{}, err
				}
				exempt = ok
			}
		} else {
			_, _, ok, err := ex.Archived("fd:" + ref.FD)
			if err != nil {
				return StaleReport{}, err
			}
			exempt = ok
		}
		if exempt {
			return StaleReport{Exempt: true}, nil
		}
	}
	var recorded []Pin
	var guidelines []Guideline
	switch {
	case ref.Kind == vault.DocSDD && p.SDD != nil:
		recorded, guidelines = p.SDD.Inputs, p.SDD.Guidelines
	case ref.Kind == vault.DocFD && p.FD != nil:
		recorded, guidelines = p.FD.Inputs, p.FD.Guidelines
	default:
		return StaleReport{Stale: true, Changes: []PinChange{{Ref: "pair:" + ref.String(), Reason: "pair_invalid"}}}, nil
	}
	rec := map[string]string{}
	for _, in := range recorded {
		rec[in.Ref] = in.SHA256
	}
	var changes []PinChange
	cmp := func(r, cur string) {
		if rec[r] != cur {
			changes = append(changes, PinChange{Ref: r, Recorded: rec[r], Current: cur, Reason: "changed"})
		}
	}
	if ref.Kind == vault.DocSDD {
		if parent == nil || parent.FD == nil || parent.Ref.FD != ref.FD {
			return StaleReport{Stale: true, Changes: []PinChange{{Ref: "fd:" + ref.FD, Reason: "parent_unavailable"}}}, nil
		}
		fb, err := digestList(sortedUnique(parent.FD.Permissions.Forbidden))
		if err != nil {
			return StaleReport{}, vault.Errorf(vault.CodeIO, "forbidden pin cannot be computed")
		}
		cv, err := digestList(coveringPatterns(parent.FD.Permissions.Write, p.SDD.Permissions.Write))
		if err != nil {
			return StaleReport{}, vault.Errorf(vault.CodeIO, "covering pin cannot be computed")
		}
		cmp(refForbidden, fb)
		cmp(refCovering, cv)
	}
	fileChange := func(r, rel, recordedSHA string) error {
		res, err := s.HashFile(ctx, rel, maxGuidelineBytes)
		if err != nil {
			reason, fatal := fileReason(err)
			if fatal != nil {
				return fatal
			}
			changes = append(changes, PinChange{Ref: r, Recorded: recordedSHA, Reason: reason})
			return nil
		}
		if res.SHA256 != recordedSHA {
			changes = append(changes, PinChange{Ref: r, Recorded: recordedSHA, Current: res.SHA256, Reason: "changed"})
		}
		return nil
	}
	if err := fileChange(constitutionRef, constitutionPath, rec[constitutionRef]); err != nil {
		return StaleReport{}, err
	}
	for _, g := range guidelines {
		if err := fileChange("file:"+g.Path, g.Path, g.SHA256); err != nil {
			return StaleReport{}, err
		}
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].Ref < changes[j].Ref })
	return StaleReport{Stale: len(changes) > 0, Changes: changes}, nil
}

// RevalidateResult is the outcome of Revalidate.
type RevalidateResult struct {
	Pair    *Pair
	Changed bool
	Changes []PinChange
}

func pre(rule, path, msg, repair string) error {
	return &PreconditionError{Details: []Issue{{Rule: rule, Severity: SeverityError, Path: path, Message: msg, Repair: repair}}}
}

// stripComputed returns the input form of a stored contract: the JSON without
// markdown, inputs and guidelines[].sha256.
func stripComputed(stored []byte) (Input, error) {
	tree, err := ParseStrict(stored)
	if err != nil {
		return nil, err
	}
	keep := tree.Members[:0:0]
	for _, m := range tree.Members {
		if m.Key == "markdown" || m.Key == "inputs" {
			continue
		}
		if m.Key == "guidelines" && m.Val.Kind == KindArray {
			for _, g := range m.Val.Items {
				k := g.Members[:0:0]
				for _, gm := range g.Members {
					if gm.Key != "sha256" {
						k = append(k, gm)
					}
				}
				g.Members = k
			}
		}
		keep = append(keep, m)
	}
	tree.Members = keep
	return Input(tree.Serialize()), nil
}

// Revalidate re-pins a stale contract under the caller's vault lock. It runs
// LoadForWrite (recovery first; expectedRevision is compared with the recovered
// pair) and, for an SDD, LoadForWrite of the parent too (one recovery rule for
// every mutating operation; the parent must have no error issue).
// It refuses with PreconditionError when the contract is exempt
// (revalidate_exempt), when the pair has an error issue (repair:
// contract_update) or the parent is unavailable, and with conflict when
// expectedRevision differs from the current JSON revision. When Staleness
// reports no change nothing is written (Changed false). Otherwise the stored
// JSON without its computed fields goes through Prepare (rationale kept
// byte for byte; NewChecks) and Commit as an update: a missing or denied
// guideline refuses with guideline_unreadable, a widening with
// permission_widening. The contract revision changes, so bound approvals become
// approval_stale (SDD-002C); lifecycle.json is never touched. actor and now are
// part of the library signature for the callers' audit records; an update
// records neither.
func Revalidate(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref,
	expectedRevision string, actor Actor, now time.Time, ex Exempt) (RevalidateResult, error) {
	if err := ref.Validate(); err != nil {
		return RevalidateResult{}, err
	}
	if err := vault.ValidateRevision(expectedRevision); err != nil {
		return RevalidateResult{}, err
	}
	cur, _, err := LoadForWrite(ctx, tx, v, ref)
	if err != nil {
		return RevalidateResult{}, err
	}
	paths := ref.Paths()
	if cur.JSON == nil {
		return RevalidateResult{}, &PreconditionError{Details: errorsOnly(cur, cur.Issues)}
	}
	if cur.ContractRevision != expectedRevision {
		return RevalidateResult{}, vault.Errorf(vault.CodeConflict, "the JSON changed: current revision is %s", cur.ContractRevision)
	}
	var parent *Pair
	if ref.Kind == vault.DocSDD {
		parentRef := Ref{Kind: vault.DocFD, FD: ref.FD}
		parent, _, err = LoadForWrite(ctx, tx, v, parentRef)
		var pe *PreconditionError
		if errors.As(err, &pe) {
			// a parent whose recovery is blocked is unavailable
			return RevalidateResult{}, &PreconditionError{Details: append([]Issue{{Rule: "parent_unavailable", Severity: SeverityError,
				Path: parentRef.Paths().JSON, Message: "the parent FD is missing or has errors", Repair: "repair the parent FD first"}}, pe.Details...)}
		}
		if err != nil {
			return RevalidateResult{}, err
		}
	}
	rep, err := Staleness(ctx, tx.Store, cur, parent, ex)
	if err != nil {
		return RevalidateResult{}, err
	}
	if rep.Exempt {
		return RevalidateResult{}, pre("revalidate_exempt", paths.JSON,
			"a finalized or archived contract is never revalidated", "nothing to do: the recorded pins stay as they are")
	}
	lc, _, _, err := LoadLifecycle(ctx, tx.Store, v, ref)
	if err != nil {
		return RevalidateResult{}, err
	}
	if lc != nil && terminalStatus(ref.Kind, lc.Status) {
		return RevalidateResult{}, pre("terminal", paths.Lifecycle,
			fmt.Sprintf("a %s contract is terminal and is never revalidated", lc.Status),
			"nothing to do: a terminal contract keeps its recorded pins")
	}
	if parent != nil && (parent.FD == nil || len(errorsOnly(parent, parent.Issues)) > 0) {
		return RevalidateResult{}, &PreconditionError{Details: append([]Issue{{Rule: "parent_unavailable", Severity: SeverityError,
			Path: parent.Paths.JSON, Message: "the parent FD is missing or has errors", Repair: "repair the parent FD first"}},
			errorsOnly(parent, parent.Issues)...)}
	}
	if cur.FD == nil && cur.SDD == nil || len(errorsOnly(cur, cur.Issues)) > 0 {
		return RevalidateResult{}, &PreconditionError{Details: append([]Issue{{Rule: "pair_invalid", Severity: SeverityError, Path: paths.JSON,
			Message: "the pair has errors other than stale pins", Repair: "repair the pair, or acknowledge a hand edit with contract_update"}},
			errorsOnly(cur, cur.Issues)...)}
	}
	if !rep.Stale {
		return RevalidateResult{Pair: cur}, nil
	}
	in, err := stripComputed(cur.JSON)
	if err != nil {
		return RevalidateResult{}, vault.Errorf(vault.CodeIO, "the stored JSON cannot be reread: %v", err)
	}
	plan, _, err := Prepare(ctx, tx, v, NewChecks(), ref, in, nil, cur, actor, now)
	if err != nil {
		return RevalidateResult{}, err
	}
	if plan.Noop {
		return RevalidateResult{Pair: cur}, nil
	}
	if plan.ExpectedJSON != expectedRevision {
		return RevalidateResult{}, vault.Errorf(vault.CodeConflict, "the JSON changed: current revision is %s", plan.ExpectedJSON)
	}
	pair, err := Commit(ctx, tx, plan)
	if err != nil {
		return RevalidateResult{}, err
	}
	return RevalidateResult{Pair: pair, Changed: true, Changes: rep.Changes}, nil
}

// terminalStatus reports whether a stored lifecycle status is terminal for the
// kind: an FD that is closed, rejected or abandoned, an SDD that is cancelled.
// Finalized and archived items are exempt by Staleness, not terminal here.
func terminalStatus(kind vault.DocKind, status string) bool {
	if kind == vault.DocFD {
		return status == StatusClosed || status == StatusRejected || status == StatusAbandoned
	}
	return status == StatusCancelled
}

// errorsOnly returns the error issues of pair p that block a revalidation. The
// loader reports a pinned guideline that the read policy no longer allows with
// the same rule (guideline_path) as a malformed guideline path; it is staleness
// in disguise and is left to Prepare, which refuses with guideline_unreadable.
// The two are told apart by rule and pointer: a guideline_path issue on
// /guidelines/N/path whose path is syntactically acceptable can only be the
// read-policy finding. Message text is never inspected.
func errorsOnly(p *Pair, is []Issue) []Issue {
	var gl []Guideline
	switch {
	case p != nil && p.FD != nil:
		gl = p.FD.Guidelines
	case p != nil && p.SDD != nil:
		gl = p.SDD.Guidelines
	}
	var out []Issue
	for _, i := range is {
		if i.Severity == SeverityError && !unreadableGuideline(gl, i) {
			out = append(out, i)
		}
	}
	return out
}

func unreadableGuideline(gl []Guideline, i Issue) bool {
	if i.Rule != "guideline_path" {
		return false
	}
	rest, ok := strings.CutPrefix(i.Pointer, "/guidelines/")
	if !ok {
		return false
	}
	num, ok := strings.CutSuffix(rest, "/path")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 0 || n >= len(gl) {
		return false
	}
	return guidelinePathProblem(gl[n].Path) == ""
}
