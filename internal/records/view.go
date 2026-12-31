package records

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// IssuesView renders issues in the shape of the contract validation output:
// rule, severity and message always, path, pointer and repair when present.
// The result is never nil.
func IssuesView(is []contract.Issue) []any {
	out := make([]any, 0, len(is))
	for _, i := range is {
		m := map[string]any{"rule": i.Rule, "severity": i.Severity, "message": i.Message}
		if i.Path != "" {
			m["path"] = i.Path
		}
		if i.Pointer != "" {
			m["pointer"] = i.Pointer
		}
		if i.Repair != "" {
			m["repair"] = i.Repair
		}
		out = append(out, m)
	}
	return out
}

// treeAny converts a parsed tree into plain values (integers stay int64).
func treeAny(v *contract.Value) any {
	if v == nil {
		return nil
	}
	switch v.Kind {
	case contract.KindObject:
		m := make(map[string]any, len(v.Members))
		for _, mem := range v.Members {
			m[mem.Key] = treeAny(mem.Val)
		}
		return m
	case contract.KindArray:
		a := make([]any, len(v.Items))
		for i, it := range v.Items {
			a[i] = treeAny(it)
		}
		return a
	case contract.KindString:
		return v.Str
	case contract.KindInt:
		return v.Int
	case contract.KindBool:
		return v.Bool
	}
	return nil
}

func recordAny(rf *recFile) map[string]any {
	if rf == nil || rf.Tree == nil {
		return nil
	}
	m, _ := treeAny(rf.Tree).(map[string]any)
	return m
}

// ResultView builds the result keys of a write (the only place they are built).
func ResultView(r *Result) map[string]any {
	m := map[string]any{
		"kind": r.Kind, "fd": r.FD, "sdd": r.SDD, "file": r.File, "path": r.Path,
		"record_sha256": r.RecordSHA256, "recorded_at": r.RecordedAt,
		"written": r.Written, "view_stale": r.ViewStale, "record": r.Record,
		"warnings": append([]string{}, r.Warnings...),
	}
	if r.Attempt != "" {
		m["attempt"] = r.Attempt
	}
	if r.Sequence > 0 {
		m["sequence"] = r.Sequence
	}
	if r.BundleSHA256 != "" {
		m["bundle_sha256"] = r.BundleSHA256
	}
	return m
}

func resultFrom(kind Kind, fd, sdd, attempt string, rf *recFile, written bool) *Result {
	r := &Result{Kind: string(kind), FD: fd, SDD: sdd, Attempt: attempt, File: rf.Name, Path: rf.Rel,
		RecordSHA256: rf.SHA, Written: written, Record: recordAny(rf)}
	if rec := r.Record; rec != nil {
		r.RecordedAt, _ = rec["recorded_at"].(string)
	}
	return r
}

// attemptIssues returns the issues of one attempt (never nil).
func (a *attemptRec) issueList() []contract.Issue {
	if a.Issues == nil {
		return []contract.Issue{}
	}
	return a.Issues
}

// viewIssues returns what the views show for one attempt: its issues and the
// findings on its steering rechecks (never nil). Without recheck findings it
// is issueList.
func (a *attemptRec) viewIssues() []contract.Issue {
	if len(a.RecheckIssues) == 0 {
		return a.issueList()
	}
	return append(append([]contract.Issue{}, a.Issues...), a.RecheckIssues...)
}

// viewVerified reports that the attempt records and its steering rechecks
// verify. An invalid recheck is shown as verified false without making the
// attempt corrupt.
func (a *attemptRec) viewVerified() bool { return a.verified() && len(a.RecheckIssues) == 0 }

func (a *attemptRec) recordsView() []any {
	out := []any{}
	add := func(rf *recFile) {
		if rf != nil && rf.Data != nil {
			out = append(out, map[string]any{"file": rf.Name, "sha256": rf.SHA})
		}
	}
	add(a.Rec)
	add(a.Report)
	for _, r := range a.Reviews {
		add(r)
	}
	add(a.Decision)
	for _, r := range a.Rechecks {
		add(r)
	}
	return out
}

// Show returns the attempt_get shape of one committed attempt. An attempt
// directory without attempt.json is precondition_failed attempt_incomplete; an
// unknown id is invalid_input. Reads only.
func Show(ctx context.Context, s *vault.Store, k Kit, fd, sdd, attempt string) (map[string]any, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	if err := validateSDDRef(fd, sdd); err != nil {
		return nil, err
	}
	if err := ValidateAttemptID(attempt); err != nil {
		return nil, err
	}
	st, err := loadSDD(ctx, s, k.Schemas, fd, sdd)
	if err != nil {
		return nil, err
	}
	a := st.find(attempt)
	if a == nil {
		if inc := st.findIncomplete(attempt); inc != nil {
			return nil, &contract.PreconditionError{Details: []contract.Issue{issue(RuleAttemptIncomplete, inc.Dir, "",
				"the attempt directory has no attempt.json: it is incomplete and invisible", "repeat the identical attempt_open to complete it, or run forgia attempt repair")}}
		}
		return nil, vault.Errorf(vault.CodeInvalidInput, "attempt not found")
	}
	stale, err := viewStale(ctx, s, k, st)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"fd": fd, "sdd": sdd, "attempt": attempt, "state": a.state(),
		"attempt_record": recordAny(a.Rec), "reviews": []any{}, "records": a.recordsView(),
		"verified": a.viewVerified(), "issues": IssuesView(a.viewIssues()), "view_stale": stale,
	}
	if a.Doc != nil {
		out["sequence"] = a.Doc.Sequence
	}
	sv, err := steeringProjection(ctx, s, k, st, a)
	if err != nil {
		return nil, err
	}
	if sv != nil {
		out["steering_verification"] = sv
	}
	if a.Report != nil {
		out["report"] = recordAny(a.Report)
	}
	revs := []any{}
	for _, r := range a.Reviews {
		revs = append(revs, recordAny(r))
	}
	out["reviews"] = revs
	if a.Decision != nil {
		out["decision"] = recordAny(a.Decision)
	}
	return out, nil
}

// List returns the attempt_list shape of one SDD. An attempt whose attempt.json
// is unreadable or schema-invalid is listed with state "invalid" and
// verified false; it does not stop the listing. Reads only.
func List(ctx context.Context, s *vault.Store, k Kit, fd, sdd string) (map[string]any, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	st, err := loadSDD(ctx, s, k.Schemas, fd, sdd)
	if err != nil {
		return nil, err
	}
	stale, err := viewStale(ctx, s, k, st)
	if err != nil {
		return nil, err
	}
	atts := []any{}
	for _, a := range st.Attempts {
		it := map[string]any{"attempt": a.ID, "state": a.state(), "rounds": len(a.Reviews),
			"verified": a.viewVerified(), "issues": IssuesView(a.viewIssues())}
		if a.Doc != nil {
			it["sequence"] = a.Doc.Sequence
			it["contract_revision"] = a.Doc.Payload.ContractRevision
			it["recorded_at"] = a.Doc.RecordedAt
			if a.Doc.Payload.Supersedes != "" {
				it["supersedes"] = a.Doc.Payload.Supersedes
			}
		}
		if a.ReportDoc != nil {
			it["outcome"] = a.ReportDoc.Payload.Outcome
		}
		atts = append(atts, it)
	}
	inc := []any{}
	for _, d := range st.Incomplete {
		inc = append(inc, d.ID)
	}
	out := map[string]any{
		"fd": fd, "sdd": sdd, "attempts": atts, "incomplete": inc,
		"verified": !st.corrupt() && len(st.RecheckIssues) == 0, "issues": IssuesView(st.allIssues()), "view_stale": stale,
	}
	if st.Final != nil {
		out["finalization"] = recordAny(st.Final)
	}
	return out, nil
}

// allIssues returns the issues of the SDD's records followed by the findings
// on steering rechecks (never nil).
func (st *sddState) allIssues() []contract.Issue {
	if len(st.RecheckIssues) == 0 {
		return nonNil(st.Issues)
	}
	return append(append([]contract.Issue{}, st.Issues...), st.RecheckIssues...)
}

func nonNil(is []contract.Issue) []contract.Issue {
	if is == nil {
		return []contract.Issue{}
	}
	return is
}
