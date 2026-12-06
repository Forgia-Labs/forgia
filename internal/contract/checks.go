package contract

import (
	"context"
	"fmt"

	"github.com/forgia-labs/forgia/internal/vault"
)

type checksImpl struct{}

// NewChecks returns the Checks implementation consumed by Prepare: Inputs is
// ComputeInputs. Check validates pattern syntax for an FD; for an SDD it adds
// narrowing against the parent FD (permission_widening), deny-policy warnings
// (policy read through Store.Policy) and the dependency graph (cycles through
// the candidate are errors, unknown targets and unreadable siblings are
// warnings). It never reads pins.
func NewChecks() Checks { return checksImpl{} }

func (checksImpl) Inputs(ctx context.Context, s *vault.Store, c Candidate) ([]Pin, []Issue, error) {
	return ComputeInputs(ctx, s, c)
}

func (checksImpl) Check(ctx context.Context, s *vault.Store, c Candidate) ([]Issue, error) {
	path := c.Ref.Paths().JSON
	if c.Ref.Kind != vault.DocSDD || c.SDD == nil {
		if c.FD == nil {
			return nil, vault.Errorf(vault.CodeInvalidInput, "the candidate holds no document")
		}
		return syntaxIssues(c.FD.Permissions, path, "FD"), nil
	}
	if c.Parent == nil || c.Parent.FD == nil {
		return []Issue{{Rule: "parent_unavailable", Severity: SeverityError, Path: path,
			Message: "the parent FD is missing or not loadable", Repair: "create or repair the parent FD first"}}, nil
	}
	out := narrowing(c.Parent.FD.Permissions, c.SDD.Permissions, c.Parent.Paths.JSON, path)
	g, err := s.Policy()
	if err != nil {
		return nil, err
	}
	for _, w := range DenyWarnings(ctx, g, c.SDD.Permissions) {
		w.Path = path
		out = append(out, w)
	}
	graph, err := dependencyIssues(ctx, s, c, path)
	if err != nil {
		return nil, err
	}
	return append(out, graph...), nil
}

// siblingEdges reads the dependency targets of a sibling SDD without the full
// validator: the JSON must parse strictly, name schema forgia.sdd/v1 and its
// own id, and carry a dependencies array of objects with a string sdd.
func siblingEdges(ctx context.Context, s *vault.Store, fd, sdd string) ([]string, bool, error) {
	doc, st, err := readOpt(ctx, s, SDDFiles(fd, sdd).JSON, MaxContractBytes)
	if err != nil {
		switch vault.CodeOf(err) {
		case vault.CodePolicyDenied, vault.CodeConflict, vault.CodeInvalidInput:
			return nil, false, nil
		}
		return nil, false, err
	}
	if st != filePresent {
		return nil, false, nil
	}
	tree, perr := ParseStrict(doc.Data)
	if perr != nil {
		return nil, false, nil
	}
	if sc := tree.Get("schema"); sc == nil || sc.Kind != KindString || sc.Str != SchemaSDD {
		return nil, false, nil
	}
	if id := tree.Get("id"); id == nil || id.Kind != KindString || id.Str != sdd {
		return nil, false, nil
	}
	deps := tree.Get("dependencies")
	if deps == nil || deps.Kind != KindArray {
		return nil, false, nil
	}
	var out []string
	for _, d := range deps.Items {
		t := d.Get("sdd")
		if t == nil || t.Kind != KindString {
			return nil, false, nil
		}
		out = append(out, t.Str)
	}
	return out, true, nil
}

// dependencyIssues builds the graph of the feature from EnumerateSDDs plus the
// candidate's own edges and reports what concerns the candidate.
func dependencyIssues(ctx context.Context, s *vault.Store, c Candidate, path string) ([]Issue, error) {
	slots, _, err := EnumerateSDDs(ctx, s, c.Parent)
	if err != nil {
		return nil, err
	}
	self := c.Ref.SDD
	edges := map[string][]string{self: nil}
	for _, d := range c.SDD.Dependencies {
		edges[self] = append(edges[self], d.SDD)
	}
	var out []Issue
	for _, sl := range slots {
		if sl.ID == self {
			continue
		}
		if _, ok := edges[sl.ID]; !ok {
			edges[sl.ID] = nil
		}
		if !sl.OnDisk {
			continue
		}
		deps, ok, err := siblingEdges(ctx, s, c.Ref.FD, sl.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, Issue{Rule: "dependency_graph_incomplete", Severity: SeverityWarning, Path: SDDFiles(c.Ref.FD, sl.ID).JSON,
				Message: fmt.Sprintf("%s cannot be read as a contract; its dependencies are not part of the graph", sl.ID),
				Repair:  "repair the sibling SDD so the graph can be checked in full"})
			continue
		}
		edges[sl.ID] = deps
	}
	cycles, _ := dependencyAnalysis(edges)
	for _, cy := range cycles {
		for _, m := range cy {
			if m == self {
				out = append(out, cycleIssue(cy, path))
				break
			}
		}
	}
	for i, d := range c.SDD.Dependencies {
		if _, ok := edges[d.SDD]; !ok {
			out = append(out, unknownIssue(depEdge{self, d.SDD}, path, fmt.Sprintf("/dependencies/%d/sdd", i)))
		}
	}
	return out, nil
}
