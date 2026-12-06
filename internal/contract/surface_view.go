package contract

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/forgia-labs/forgia/internal/vault"
)

// This file holds the single source of the result shapes shared by the MCP
// tools and the CLI; every map key is fixed here.

func statusView(st Status) map[string]any {
	flags := st.Flags
	if flags == nil {
		flags = []string{}
	}
	return map[string]any{"value": st.Value, "flags": flags}
}

// IssuesView renders issues as {rule, severity, path, pointer, message, repair}.
func IssuesView(is []Issue) []map[string]any {
	out := make([]map[string]any, 0, len(is))
	for _, i := range is {
		out = append(out, map[string]any{"rule": i.Rule, "severity": i.Severity, "path": i.Path,
			"pointer": i.Pointer, "message": i.Message, "repair": i.Repair})
	}
	return out
}

func splitIssues(is []Issue) (errs, warns []Issue) {
	for _, i := range is {
		if i.Severity == SeverityError {
			errs = append(errs, i)
		} else {
			warns = append(warns, i)
		}
	}
	return errs, warns
}

// ReportView renders a validation Report.
func ReportView(r Report) map[string]any {
	lim := r.Limitations
	if lim == nil {
		lim = []string{}
	}
	return map[string]any{"valid": r.Valid, "stale": r.Stale, "status": statusView(r.Status),
		"contract_revision": r.ContractRevision, "issues": IssuesView(r.Issues), "limitations": lim}
}

// RepairView renders a RepairReport.
func RepairView(r RepairReport) map[string]any {
	actions := make([]map[string]any, 0, len(r.Actions))
	for _, a := range r.Actions {
		actions = append(actions, map[string]any{"action": a.Action, "path": a.Path})
	}
	return map[string]any{"ref": r.Ref.String(), "before": r.Before, "outcome": r.Outcome,
		"actions": actions, "blockers": IssuesView(r.Blockers), "replaced_markdown_sha256": r.ReplacedMarkdownSHA256}
}

// ChangesView renders pin changes as {ref, recorded, current, reason}.
func ChangesView(cs []PinChange) []map[string]any {
	out := make([]map[string]any, 0, len(cs))
	for _, c := range cs {
		out = append(out, map[string]any{"ref": c.Ref, "recorded": c.Recorded, "current": c.Current, "reason": c.Reason})
	}
	return out
}

func identity(m map[string]any, ref Ref) {
	m["kind"] = string(ref.Kind)
	m["id"] = ref.ID()
	if ref.Kind == vault.DocSDD {
		m["fd"] = ref.FD
	}
}

// treeOf decodes stored JSON keeping numbers exact.
func treeOf(b []byte) any {
	if b == nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil
	}
	return v
}

// notFoundPair reports a pair without any trace (no folder).
func notFoundPair(ctx context.Context, s *vault.Store, l *loaded) (bool, error) {
	if !l.pair.Absent() {
		return false, nil
	}
	dir := l.pair.Paths.Dir
	if err := s.CheckRead(dir); err != nil {
		return false, err
	}
	ok, err := s.Exists(dir)
	return !ok, err
}

// PairView is the contract_get shape of one pair: identity, paths, revisions,
// the exact Markdown text, the parsed stored contract, the effective status,
// the author, the lifecycle revision and the findings of the loader and the
// lifecycle (errors in issues, warnings in warnings).
func PairView(ctx context.Context, s *vault.Store, env Env, ref Ref) (map[string]any, error) {
	if err := env.validate(); err != nil {
		return nil, err
	}
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	l, err := loadItem(ctx, s, env, ref)
	if err != nil {
		return nil, err
	}
	if gone, err := notFoundPair(ctx, s, l); err != nil {
		return nil, err
	} else if gone {
		return nil, vault.Errorf(vault.CodeInvalidInput, "%s %s not found", ref.Kind, ref.String())
	}
	st, err := effective(ctx, s, env, l)
	if err != nil {
		return nil, err
	}
	errs, warns := splitIssues(l.issues)
	m := map[string]any{
		"layout": vault.LayoutPaired, "path": l.pair.Paths.JSON, "markdown_path": l.pair.Paths.Markdown,
		"contract_revision": l.pair.ContractRevision, "markdown_revision": l.pair.MarkdownRevision,
		"markdown": string(l.pair.Markdown), "contract": treeOf(l.pair.JSON),
		"status": statusView(st), "lifecycle_revision": l.lcRev,
		"issues": IssuesView(errs), "warnings": IssuesView(warns),
	}
	author := ""
	if l.lc != nil {
		author, _ = authorOf(l.lc)
	}
	m["author"] = author
	identity(m, ref)
	return m, nil
}

// LifecycleView is the lifecycle_get shape: effective and stored status, the
// binding, the lifecycle revision, the author and the history. A missing or
// corrupt lifecycle.json gives lifecycle null and its issues (a read, not an
// error).
func LifecycleView(ctx context.Context, s *vault.Store, env Env, ref Ref) (map[string]any, error) {
	if err := env.validate(); err != nil {
		return nil, err
	}
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	p, err := Load(ctx, s, env.Validator, ref)
	if err != nil {
		return nil, err
	}
	lc, rev, block, err := lifecycleLoad(ctx, s, env.Validator, ref)
	if err != nil {
		return nil, err
	}
	if lc != nil {
		if block = checkHistory(lc, ref); len(block) > 0 {
			lc = nil
		}
	}
	m := map[string]any{"lifecycle_revision": rev}
	identity(m, ref)
	if lc == nil {
		if len(block) > 0 && p.Absent() && block[0].Rule == "lifecycle_missing" {
			dir := ref.Paths().Dir
			if err := s.CheckRead(dir); err != nil {
				return nil, err
			}
			if ok, err := s.Exists(dir); err != nil {
				return nil, err
			} else if !ok {
				return nil, vault.Errorf(vault.CodeInvalidInput, "%s %s not found", ref.Kind, ref.String())
			}
		}
		st := Status{Value: StatusUnknown, Flags: []string{FlagInvalid}}
		if !HasErrors(p.Issues) && len(block) > 0 && block[0].Rule == "lifecycle_missing" {
			// A pair without lifecycle reads as stored planned (its effective status).
			st = Status{Value: StatusPlanned}
		}
		m["status"] = statusView(st)
		m["stored_status"] = ""
		m["bound"] = false
		m["author"] = ""
		m["history"] = []any{}
		m["lifecycle"] = nil
		m["issues"] = IssuesView(block)
		return m, nil
	}
	st, err := lifecycleStatus(ctx, s, env, p, lc)
	if err != nil {
		return nil, err
	}
	m["status"] = statusView(st)
	m["stored_status"] = lc.Status
	if lc.ContractRevision != "" {
		m["contract_revision"] = lc.ContractRevision
	}
	m["bound"] = bound(lc, p.ContractRevision)
	author, _ := authorOf(lc)
	m["author"] = author
	hist := make([]any, 0, len(lc.History))
	for _, h := range lc.History {
		raw, err := json.Marshal(h)
		if err != nil {
			return nil, vault.Errorf(vault.CodeIO, "encode history")
		}
		hist = append(hist, treeOf(raw))
	}
	m["history"] = hist
	return m, nil
}

// lifecycleStatus computes the effective status for a trusted lifecycle; a
// pair that cannot be read as valid is unknown.
func lifecycleStatus(ctx context.Context, s *vault.Store, env Env, p *Pair, lc *Lifecycle) (Status, error) {
	if HasErrors(p.Issues) {
		return Status{Value: StatusUnknown, Flags: []string{FlagInvalid}}, nil
	}
	return effective(ctx, s, env, &loaded{pair: p, lc: lc})
}
