package contract

import (
	"context"
	"fmt"

	"github.com/forgia-labs/forgia/internal/vault"
)

// LimitationProse is always present in Report.Limitations.
const LimitationProse = "Prose outside generated blocks is not semantically compared; reviewing it remains a human or reviewer duty."

// Report is the result of ValidateFD and ValidateSDD. Valid is false on any
// error issue; Stale is true when a recorded pin no longer matches (never for
// an exempt item); Status is the effective status.
type Report struct {
	Valid, Stale     bool
	Status           Status
	ContractRevision string
	Issues           []Issue
	Limitations      []string
}

// contractEval is the evaluation of one loaded pair against its current
// sources: the loader's issues, stale pins, and the Checks findings.
type contractEval struct {
	pair, stale, check []Issue
	isStale            bool
}

func (c contractEval) all() []Issue {
	out := append([]Issue(nil), c.pair...)
	out = append(out, c.stale...)
	return append(out, c.check...)
}

// blockers returns the error issues of the evaluation.
func (c contractEval) blockers() []Issue {
	var out []Issue
	for _, i := range c.all() {
		if i.Severity == SeverityError {
			out = append(out, i)
		}
	}
	return out
}

func pairErrors(p *Pair) []Issue {
	var out []Issue
	for _, i := range p.Issues {
		if i.Severity == SeverityError {
			out = append(out, i)
		}
	}
	return out
}

// evaluate runs the loader's findings, staleness (pin_stale, an error: repair
// contract_revalidate) and Checks.Check for a loaded pair against the current
// parent. A contract that env.Derived reports exempt skips staleness and
// Checks. An unloadable pair reports only the loader's issues.
func evaluate(ctx context.Context, s *vault.Store, env Env, p, parent *Pair) (contractEval, error) {
	ce := contractEval{pair: append([]Issue(nil), p.Issues...)}
	if p.FD == nil && p.SDD == nil {
		return ce, nil
	}
	if p.Ref.Kind == vault.DocSDD && (parent == nil || parent.FD == nil) {
		path := p.Paths.JSON
		ce.check = append(ce.check, blocker("parent_unavailable", path, "", "the parent FD is missing or not loadable", "create or repair the parent FD first"))
		ce.isStale = true
		return ce, nil
	}
	rep, err := Staleness(ctx, s, p, parent, env.derived())
	if err != nil {
		return ce, err
	}
	if rep.Exempt {
		return ce, nil
	}
	ce.isStale = rep.Stale
	for _, c := range rep.Changes {
		ce.stale = append(ce.stale, Issue{Rule: "pin_stale", Severity: SeverityError, Path: p.Paths.JSON, Pointer: "/inputs",
			Message: fmt.Sprintf("pin %s is stale (%s)", c.Ref, c.Reason), Repair: "contract_revalidate"})
	}
	cand := Candidate{Ref: p.Ref, FD: p.FD, SDD: p.SDD, Parent: parent}
	chk, err := env.checks().Check(ctx, s, cand)
	if err != nil {
		return ce, err
	}
	ce.check = chk
	return ce, nil
}

// exemptFor decides, through Derived and the stored lifecycle, whether a
// contract is exempt from every contract-versus-current-parent check: a
// finalized SDD, an archived item, or a terminal item that can no longer
// change (FD stored closed, rejected, abandoned; SDD stored cancelled).
func exemptFor(ref Ref, lc *Lifecycle, d Derived) (bool, error) {
	if lc != nil && terminalStatus(ref.Kind, lc.Status) {
		return true, nil
	}
	if ref.Kind == vault.DocSDD {
		fin, err := d.Finalized(ref.FD, ref.SDD)
		if err != nil || fin {
			return fin, err
		}
		_, _, ok, err := d.Archived(sddIdentity(ref.FD, ref.SDD))
		return ok, err
	}
	_, _, ok, err := d.Archived(fdIdentity(ref.FD))
	return ok, err
}

// ValidateFD validates the FD pair read-only: the loader and pair rules, the
// lifecycle (lifecycle_missing, lifecycle_corrupt), the effective status and,
// for a non-exempt FD, staleness, pattern syntax and the full dependency graph
// of the feature (cycles are errors, unknown targets warnings). An exempt FD
// (archived or stored closed, rejected, abandoned) reports only schema, pair
// and lifecycle integrity. Never writes.
func ValidateFD(ctx context.Context, s *vault.Store, env Env, fd string) (Report, error) {
	return validate(ctx, s, env, Ref{Kind: vault.DocFD, FD: fd})
}

// ValidateSDD is ValidateFD for an SDD. A finalized SDD, an archived item and a
// stored cancelled SDD are exempt: narrowing the FD later never makes them
// invalid. A non-exempt SDD also reports staleness, permission_widening, deny
// warnings and dependency cycles through it.
func ValidateSDD(ctx context.Context, s *vault.Store, env Env, fd, sdd string) (Report, error) {
	return validate(ctx, s, env, Ref{Kind: vault.DocSDD, FD: fd, SDD: sdd})
}

func validate(ctx context.Context, s *vault.Store, env Env, ref Ref) (Report, error) {
	if err := env.validate(); err != nil {
		return Report{}, err
	}
	if err := ref.Validate(); err != nil {
		return Report{}, err
	}
	d := env.derived()
	p, err := Load(ctx, s, env.Validator, ref)
	if err != nil {
		return Report{}, err
	}
	rep := Report{ContractRevision: p.ContractRevision, Limitations: []string{LimitationProse}}
	var issues []Issue

	lc, _, lblock, err := lifecycleLoad(ctx, s, env.Validator, ref)
	if err != nil {
		return Report{}, err
	}
	// A missing lifecycle of a pair that does not exist at all is not reported twice.
	if len(lblock) > 0 && p.JSON == nil && p.Markdown == nil && lblock[0].Rule == "lifecycle_missing" {
		lblock = nil
	}
	if lc != nil {
		lblock = checkHistory(lc, ref)
		if len(lblock) > 0 {
			lc = nil
		}
	}
	exempt, err := exemptFor(ref, lc, d)
	if err != nil {
		return Report{}, err
	}

	pairIssues := p.Issues
	if exempt {
		pairIssues = nil
		for _, i := range p.Issues {
			if unreadableGuidelineIssue(p, i) {
				continue // a read-policy finding about a current file, not the item's own integrity
			}
			pairIssues = append(pairIssues, i)
		}
	}
	issues = append(issues, pairIssues...)
	issues = append(issues, lblock...)

	var parent *Pair
	if ref.Kind == vault.DocSDD && !exempt {
		if parent, err = Load(ctx, s, env.Validator, Ref{Kind: vault.DocFD, FD: ref.FD}); err != nil {
			return Report{}, err
		}
	}
	if !exempt && (p.FD != nil || p.SDD != nil) {
		ce, err := evaluate(ctx, s, env, p, parent)
		if err != nil {
			return Report{}, err
		}
		issues = append(issues, ce.stale...)
		issues = append(issues, ce.check...)
		rep.Stale = ce.isStale
		if ref.Kind == vault.DocFD {
			graph, err := featureGraphIssues(ctx, s, p)
			if err != nil {
				return Report{}, err
			}
			issues = append(issues, graph...)
		}
	}

	// effective status
	switch ref.Kind {
	case vault.DocFD:
		states, err := CollectSDDStates(ctx, s, env, p)
		if err != nil {
			return Report{}, err
		}
		if rep.Status, err = EffectiveFD(lc, p.ContractRevision, ref.FD, states, d); err != nil {
			return Report{}, err
		}
	default:
		if rep.Status, err = EffectiveSDD(lc, p.ContractRevision, ref.FD, ref.SDD, d); err != nil {
			return Report{}, err
		}
	}
	rep.Issues = issues
	rep.Valid = !HasErrors(issues)
	return rep, nil
}

// unreadableGuidelineIssue applies the structural test of errorsOnly to one
// issue of p.
func unreadableGuidelineIssue(p *Pair, i Issue) bool {
	if i.Severity != SeverityError {
		return false
	}
	return len(errorsOnly(p, []Issue{i})) == 0
}

// featureGraphIssues builds the dependency graph of the whole feature from the
// readable SDDs on disk and reports every cycle (error) and every unknown
// target (warning); an unreadable sibling is the warning
// dependency_graph_incomplete.
func featureGraphIssues(ctx context.Context, s *vault.Store, fdPair *Pair) ([]Issue, error) {
	slots, _, err := EnumerateSDDs(ctx, s, fdPair)
	if err != nil {
		return nil, err
	}
	fd := fdPair.Ref.FD
	edges := map[string][]string{}
	var out []Issue
	for _, sl := range slots {
		edges[sl.ID] = nil
		if !sl.OnDisk {
			continue
		}
		deps, ok, err := siblingEdges(ctx, s, fd, sl.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, Issue{Rule: "dependency_graph_incomplete", Severity: SeverityWarning, Path: SDDFiles(fd, sl.ID).JSON,
				Message: fmt.Sprintf("%s cannot be read as a contract; its dependencies are not part of the graph", sl.ID),
				Repair:  "repair the SDD so the graph can be checked in full"})
			continue
		}
		edges[sl.ID] = deps
	}
	cycles, unknown := dependencyAnalysis(edges)
	for _, cy := range cycles {
		out = append(out, cycleIssue(cy, fdPair.Paths.JSON))
	}
	for _, e := range unknown {
		out = append(out, unknownIssue(e, SDDFiles(fd, e.From).JSON, ""))
	}
	return out, nil
}
