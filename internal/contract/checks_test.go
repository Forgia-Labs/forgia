package contract

import (
	"context"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func issueSet(is []Issue, sev string) string {
	var out []string
	for _, i := range is {
		if i.Severity == sev {
			out = append(out, i.Rule+"@"+i.Pointer)
		}
	}
	return strings.Join(out, ",")
}

// fdPlanned is an FD with three planned SDDs.
func fdPlanned(t *testing.T, e *env) {
	t.Helper()
	d := fdIn([]string{"internal/**"}, []string{"internal/tasks/testdata/golden/**"})
	d["planned_sdds"] = list(obj{"id": "SDD-001", "title": "A"}, obj{"id": "SDD-002", "title": "B"}, obj{"id": "SDD-003", "title": "C"})
	e.mustReal(fdRef, d)
}

func sddDeps(id string, deps ...string) obj {
	d := sddIn(id, []string{"internal/tasks/**"}, guidelinePath)
	var l []any
	for _, x := range deps {
		l = append(l, obj{"sdd": x, "requires": "finalized"})
	}
	d["dependencies"] = list(l...)
	return d
}

func TestChecksFD(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name  string
		write []string
		forb  []string
		rule  string
	}{
		{"absolute write", []string{"/a"}, nil, "/permissions/write/0"},
		{"bad star forbidden", []string{"a"}, []string{"b", "a*b"}, "/permissions/forbidden/1"},
		{"dotdot", []string{"a/../b"}, nil, "/permissions/write/0"},
		{"empty segment", []string{"a//b"}, nil, "/permissions/write/0"},
	} {
		_, _, err := e.real(e.s, fdRef, fdIn(c.write, nonNil(c.forb)), nil)
		pe := wantPrecondition(t, err)
		if len(pe.Details) != 1 || pe.Details[0].Rule != "permission_pattern_invalid" || pe.Details[0].Pointer != c.rule || pe.Details[0].Path != fdRef.Paths().JSON {
			t.Errorf("%s: %+v", c.name, pe.Details)
		}
		if e.exists(fdRef.Paths().Dir) {
			t.Errorf("%s: a refused create left files", c.name)
		}
	}
	// a valid FD passes with no issues and a nil document is a precondition of the caller
	if _, is, err := e.real(e.s, fdRef, fdIn([]string{"a/**"}, nil), nil); err != nil || len(is) != 0 {
		t.Errorf("valid FD: %+v %v", is, err)
	}
	if _, err := NewChecks().Check(context.Background(), e.s, Candidate{Ref: fdRef}); vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("empty candidate: %v", err)
	}
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func TestChecksSDD(t *testing.T) {
	t.Run("widening refuses on write and names the patterns", func(t *testing.T) {
		e := newEnv(t)
		e.mustReal(fdRef, fdIn([]string{"internal/tasks/**"}, nil))
		_, _, err := e.real(e.s, sddRef, sddIn("SDD-001", []string{"internal/tasks/x/**", "cmd/**"}, guidelinePath), nil)
		pe := wantPrecondition(t, err)
		if len(pe.Details) != 1 || pe.Details[0].Rule != "permission_widening" || pe.Details[0].Pointer != "/permissions/write/1" ||
			!strings.Contains(pe.Details[0].Message, `"cmd/**"`) || !strings.Contains(pe.Details[0].Message, `"internal/tasks/**"`) {
			t.Errorf("details: %+v", pe.Details)
		}
		if e.exists(sddRef.Paths().Dir) {
			t.Error("a refused create left files")
		}
	})
	t.Run("invalid SDD patterns and an invalid parent pattern", func(t *testing.T) {
		e := newEnv(t)
		e.mustReal(fdRef, fdIn([]string{"internal/**"}, nil))
		d := sddIn("SDD-001", []string{"internal/a"}, guidelinePath)
		setPerms(d, []string{"internal/a"}, []string{"x*y"})
		_, _, err := e.real(e.s, sddRef, d, nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "permission_pattern_invalid" || is[0].Pointer != "/permissions/forbidden/0" {
			t.Errorf("forbidden: %+v", is)
		}
		// a parent that holds an invalid pattern (planted: Check is called directly)
		is, err := NewChecks().Check(context.Background(), e.s, Candidate{Ref: sddRef,
			SDD:    &SDD{Permissions: Permissions{Write: []string{"a"}}},
			Parent: &Pair{Ref: fdRef, Paths: fdRef.Paths(), FD: &FD{Permissions: Permissions{Write: []string{"a", "b//c"}}}}})
		if err != nil || issueSet(is, SeverityError) != "permission_pattern_invalid@/permissions/write/1" || is[0].Path != fdRef.Paths().JSON {
			t.Errorf("parent pattern: %+v %v", is, err)
		}
	})
	t.Run("a missing parent is parent_unavailable", func(t *testing.T) {
		e := newEnv(t)
		is, err := NewChecks().Check(context.Background(), e.s, Candidate{Ref: sddRef, SDD: &SDD{}})
		if err != nil || len(is) != 1 || is[0].Rule != "parent_unavailable" || is[0].Severity != SeverityError {
			t.Errorf("%+v %v", is, err)
		}
	})
	t.Run("a literal write pattern denied by policy warns, a wildcard does not", func(t *testing.T) {
		e := newEnv(t)
		e.mustReal(fdRef, fdIn([]string{"internal/**"}, nil))
		e.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"**/.env\", \"internal/secret/**\", \"!internal/secret/ok/**\"]\n")
		d := sddIn("SDD-001", []string{"internal/app/.env", "internal/secret/**", "internal/secret/ok/a.txt"}, guidelinePath)
		p, is, err := e.real(e.reopen(), sddRef, d, nil)
		if err != nil || p == nil {
			t.Fatalf("a warning must not refuse: %v", err)
		}
		if got := issueSet(is, SeverityWarning); got != "permission_denied_by_policy@/permissions/write/0" {
			t.Errorf("warnings: %s", got)
		}
		if is[0].Path != sddRef.Paths().JSON {
			t.Errorf("path: %+v", is[0])
		}
	})
	t.Run("dependency_unknown is a warning on write", func(t *testing.T) {
		e := newEnv(t)
		fdPlanned(t, e)
		p, is, err := e.real(e.s, sddRef, sddDeps("SDD-001", "SDD-009", "SDD-002"), nil)
		if err != nil || p == nil {
			t.Fatalf("%v", err)
		}
		if got := issueSet(is, SeverityWarning); got != "dependency_unknown@/dependencies/0/sdd" {
			t.Errorf("warnings: %s (SDD-002 is planned, so only SDD-009 is unknown)", got)
		}
	})
	t.Run("a cycle introduced by an SDD write is refused", func(t *testing.T) {
		e := newEnv(t)
		fdPlanned(t, e)
		e.mustReal(sddRef, sddDeps("SDD-001", "SDD-002"))
		_, _, err := e.real(e.s, sdd2Ref, sddDeps("SDD-002", "SDD-001"), nil)
		pe := wantPrecondition(t, err)
		if len(pe.Details) != 1 || pe.Details[0].Rule != "dependency_cycle" || pe.Details[0].Message != "cycle among SDD-001, SDD-002" {
			t.Errorf("two-node: %+v", pe.Details)
		}
		sdd3 := Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-003"}
		e.mustReal(sdd2Ref, sddDeps("SDD-002", "SDD-003"))
		_, _, err = e.real(e.s, sdd3, sddDeps("SDD-003", "SDD-001"), nil)
		pe = wantPrecondition(t, err)
		if len(pe.Details) != 1 || pe.Details[0].Message != "cycle among SDD-001, SDD-002, SDD-003" {
			t.Errorf("three-node: %+v", pe.Details)
		}
		if e.exists(sdd3.Paths().Dir) {
			t.Error("a refused create left files")
		}
		// an acyclic update of an existing SDD still works; a cyclic one is refused
		if _, _, err := e.real(e.s, sdd2Ref, sddDeps("SDD-002", "SDD-003"), nil); err != nil {
			t.Errorf("unchanged update: %v", err)
		}
		_, _, err = e.real(e.s, sddRef, sddDeps("SDD-001", "SDD-002"), nil)
		if err != nil {
			t.Errorf("SDD-001 -> SDD-002 -> SDD-003 is acyclic: %v", err)
		}
	})
	t.Run("an unreadable sibling is reported as an incomplete graph", func(t *testing.T) {
		e := newEnv(t)
		fdPlanned(t, e)
		e.mustReal(sddRef, sddDeps("SDD-001"))
		e.writeFile(sddRef.Paths().JSON, "{broken")
		p, is, err := e.real(e.s, sdd2Ref, sddDeps("SDD-002", "SDD-001"), nil)
		if err != nil || p == nil {
			t.Fatalf("%v", err)
		}
		if got := issueSet(is, SeverityWarning); got != "dependency_graph_incomplete@" {
			t.Errorf("warnings: %s", got)
		}
		if !strings.Contains(is[0].Message, "SDD-001") || is[0].Path != sddRef.Paths().JSON {
			t.Errorf("issue: %+v", is[0])
		}
		// the sibling that fails to load contributes no edges: no cycle can be seen through it
		for _, bad := range []string{`{"schema":"forgia.sdd/v1","id":"SDD-009","dependencies":[]}`, `{"schema":"x","id":"SDD-001","dependencies":[]}`,
			`{"schema":"forgia.sdd/v1","id":"SDD-001","dependencies":[{"sdd":5}]}`, `{"schema":"forgia.sdd/v1","id":"SDD-001"}`} {
			e.writeFile(sddRef.Paths().JSON, bad)
			deps, ok, err := siblingEdges(context.Background(), e.s, "FD-3fa2", "SDD-001")
			if ok || deps != nil || err != nil {
				t.Errorf("%s: %v %v %v", bad, deps, ok, err)
			}
		}
	})
}
