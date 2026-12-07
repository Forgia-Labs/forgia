package contract

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func (w *lw) validateFD() Report {
	w.t.Helper()
	r, err := ValidateFD(context.Background(), w.s, w.ev, "FD-3fa2")
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *lw) validateSDD(ref Ref) Report {
	w.t.Helper()
	r, err := ValidateSDD(context.Background(), w.s, w.ev, ref.FD, ref.SDD)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func ruleList(r Report) string {
	var out []string
	for _, i := range r.Issues {
		out = append(out, i.Rule)
	}
	return strings.Join(out, ",")
}

func hasIssue(r Report, rule string) bool {
	for _, i := range r.Issues {
		if i.Rule == rule {
			return true
		}
	}
	return false
}

func TestValidateReport(t *testing.T) {
	w := newLW(t)
	w.world()
	for _, r := range []Report{w.validateFD(), w.validateSDD(sdd1), w.validateSDD(sdd2)} {
		if !r.Valid || r.Stale || HasErrors(r.Issues) || len(r.Limitations) != 1 || r.Limitations[0] != LimitationProse || r.ContractRevision == "" {
			t.Errorf("%+v", r)
		}
	}
	if r := w.validateFD(); r.Status.Value != StatusApproved {
		t.Errorf("FD status %+v", r.Status)
	}
	if r := w.validateSDD(sdd1); r.Status.Value != StatusPlanned {
		t.Errorf("SDD status %+v", r.Status)
	}
	w.readySDD(sdd1)
	if r := w.validateSDD(sdd1); r.Status.Value != StatusReady {
		t.Errorf("SDD ready status %+v", r.Status)
	}
	// stale: the report is invalid and says why
	w.writeFile(otherGuideline, "rule: changed\n")
	r := w.validateSDD(sdd2)
	if r.Valid || !r.Stale || !hasIssue(r, "pin_stale") || findRule(r.Issues, "pin_stale").Repair != "contract_revalidate" {
		t.Errorf("stale: %+v", r)
	}
	if w.validateSDD(sdd1).Stale {
		t.Error("SDD-001 does not use other.yaml")
	}
}

func TestValidateRuleFamilies(t *testing.T) {
	t.Run("widening, deny warning and a missing parent", func(t *testing.T) {
		w := newLW(t)
		w.world()
		if _, err := w.update(sdd1, sddIn("SDD-001", []string{"internal/tasks/store.go"}, guidelinePath), actorA, at(1)); err != nil {
			t.Fatal(err)
		}
		w.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"internal/tasks/store.go\"]\n")
		r := w.validateSDD(sdd1)
		if !r.Valid || !hasIssue(r, "permission_denied_by_policy") || !anyWarning(r) {
			t.Errorf("deny warning expected: %+v", r.Issues)
		}
		if _, err := w.update(fdRef, fdIn([]string{"internal/other/**"}, []string{"internal/tasks/testdata/golden/**"}), actorA, at(1)); err != nil {
			t.Fatal(err)
		}
		r = w.validateSDD(sdd1)
		if r.Valid || !hasIssue(r, "permission_widening") || !hasIssue(r, "pin_stale") {
			t.Errorf("widening: %+v", r.Issues)
		}
		w.remove(fdRef.Paths().JSON)
		r = w.validateSDD(sdd1)
		if r.Valid || !hasIssue(r, "parent_unavailable") {
			t.Errorf("parent missing: %+v", r.Issues)
		}
	})
	t.Run("a dependency cycle across SDDs", func(t *testing.T) {
		w := newLW(t)
		w.world()
		in := sdd1Input()
		in["dependencies"] = list(obj{"sdd": "SDD-002", "requires": "finalized"})
		if _, err := w.update(sdd1, in, actorA, at(1)); err != nil {
			t.Fatal(err)
		}
		w.setDeps(sdd2, `[{"requires":"finalized","sdd":"SDD-001"}]`)
		fd := w.validateFD()
		if fd.Valid || !hasIssue(fd, "dependency_cycle") {
			t.Errorf("FD: %+v", fd.Issues)
		}
		if s := w.validateSDD(sdd1); s.Valid || !hasIssue(s, "dependency_cycle") {
			t.Errorf("SDD-001: %+v", s.Issues)
		}
	})
	t.Run("lifecycle_missing and lifecycle_corrupt", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.remove(sdd1.Paths().Lifecycle)
		if r := w.validateSDD(sdd1); r.Valid || !hasIssue(r, "lifecycle_missing") {
			t.Errorf("missing: %+v", r.Issues)
		}
		w.setLifecycleText(sdd2, `"status":"planned"`, `"status":"cancelled"`)
		if r := w.validateSDD(sdd2); r.Valid || !hasIssue(r, "lifecycle_corrupt") {
			t.Errorf("corrupt: %+v", r.Issues)
		}
		w.writeFile(fdRef.Paths().Lifecycle, "{}\n")
		if r := w.validateFD(); r.Valid || !hasIssue(r, "lifecycle_corrupt") {
			t.Errorf("schema corrupt: %+v", r.Issues)
		}
	})
	t.Run("a missing pair is one pair_missing, not two findings", func(t *testing.T) {
		w := newLW(t)
		w.world()
		r := w.validateSDD(Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-009"})
		if r.Valid || !hasIssue(r, "pair_missing") || hasIssue(r, "lifecycle_missing") {
			t.Errorf("%+v", r.Issues)
		}
	})
	t.Run("errors and Derived failures", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.d.fail["Archived"] = errDerived
		if _, err := ValidateSDD(context.Background(), w.s, w.ev, "FD-3fa2", "SDD-001"); !errors.Is(err, errDerived) {
			t.Errorf("%v", err)
		}
		if _, err := ValidateFD(context.Background(), w.s, w.ev, "FD-3fa2"); !errors.Is(err, errDerived) {
			t.Errorf("%v", err)
		}
		if _, err := ValidateFD(context.Background(), w.s, w.ev, "nope"); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("%v", err)
		}
		if _, err := ValidateFD(context.Background(), w.s, Env{}, "FD-3fa2"); err == nil {
			t.Error("no validator")
		}
	})
}

func anyWarning(r Report) bool {
	for _, i := range r.Issues {
		if i.Severity == SeverityWarning {
			return true
		}
	}
	return false
}

// setDeps rewrites the dependencies member of a stored SDD JSON by hand.
func (w *lw) setDeps(ref Ref, deps string) {
	w.t.Helper()
	s := string(w.readFile(ref.Paths().JSON))
	i := strings.Index(s, `"dependencies":[`)
	if i < 0 {
		w.t.Fatal("no dependencies member")
	}
	j := strings.Index(s[i:], "]") + i
	w.writeFile(ref.Paths().JSON, s[:i]+`"dependencies":`+deps+s[j+1:])
}

func TestValidateExemptItems(t *testing.T) {
	// every change that must not matter to an exempt item
	disturb := func(w *lw) {
		// narrow the FD, change a guideline and the constitution, add a forbidden pattern, and add a cycle among other SDDs
		in := fdIn([]string{"internal/other/**"}, []string{"internal/tasks/testdata/golden/**", "internal/other/secret/**"})
		if _, err := w.update(fdRef, in, actorA, at(1)); err != nil {
			w.t.Fatal(err)
		}
		w.writeFile(guidelinePath, "rule: changed\n")
		w.writeFile(constitution, "changed\n")
		w.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"internal/**\", \"internal/tasks/store.go\"]\n")
	}
	exemptions := []struct {
		name  string
		make  func(w *lw)
		isFin bool
	}{
		{"finalized SDD", func(w *lw) { w.d.finalized["FD-3fa2/SDD-001"] = true }, true},
		{"archived SDD", func(w *lw) { w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('1'), StatusFinalized} }, false},
		{"cancelled SDD (terminal)", func(w *lw) { w.must(w.trans(sdd1, StatusCancelled, actorA, "x", nil, at(1))) }, false},
	}
	for _, ex := range exemptions {
		t.Run(ex.name, func(t *testing.T) {
			w := newLW(t)
			w.world()
			in := sddIn("SDD-001", []string{"internal/tasks/store.go"}, guidelinePath)
			in["dependencies"] = list(obj{"sdd": "SDD-002", "requires": "finalized"})
			if _, err := w.update(sdd1, in, actorA, at(1)); err != nil {
				t.Fatal(err)
			}
			ex.make(w)
			disturb(w)
			w.setDeps(sdd2, `[{"requires":"finalized","sdd":"SDD-001"}]`) // a cycle through the exempt item
			r := w.validateSDD(sdd1)
			if !r.Valid || r.Stale {
				t.Fatalf("exempt item: %+v", r.Issues)
			}
			for _, rule := range []string{"pin_stale", "permission_widening", "dependency_cycle", "permission_denied_by_policy", "parent_unavailable"} {
				if hasIssue(r, rule) {
					t.Errorf("exempt item reports %s", rule)
				}
			}
			// the same changes make a non-finalized SDD invalid
			other := w.validateSDD(sdd2)
			if other.Valid || !hasIssue(other, "pin_stale") || !hasIssue(other, "dependency_cycle") {
				t.Errorf("SDD-002: %+v", other.Issues)
			}
		})
	}
	t.Run("terminal FDs and an archived FD", func(t *testing.T) {
		for _, c := range []struct {
			name string
			make func(w *lw)
		}{
			{"rejected", func(w *lw) { w.must(w.trans(fdRef, StatusRejected, actorB, "x", nil, at(1))) }},
			{"abandoned", func(w *lw) { w.must(w.trans(fdRef, StatusAbandoned, actorB, "x", nil, at(1))) }},
			{"archived", func(w *lw) { w.d.archived["fd:FD-3fa2"] = archItem{hex64('1'), StatusClosed} }},
		} {
			w := newLW(t)
			w.world()
			c.make(w)
			w.writeFile(guidelinePath, "rule: changed\n")
			w.writeFile(constitution, "changed\n")
			if r := w.validateFD(); !r.Valid || r.Stale || hasIssue(r, "pin_stale") {
				t.Errorf("%s: %+v", c.name, r.Issues)
			}
		}
	})
	t.Run("a closed FD", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.d.finalized["FD-3fa2/SDD-001"] = true
		w.must(w.trans(sdd2, StatusCancelled, actorA, "x", nil, at(1)))
		w.must(w.trans(fdRef, StatusClosed, actorB, "", nil, at(2)))
		w.writeFile(constitution, "changed\n")
		if r := w.validateFD(); !r.Valid || r.Status.Value != StatusClosed {
			t.Errorf("%+v", r)
		}
	})
	t.Run("an exempt item keeps pair and lifecycle integrity", func(t *testing.T) {
		mk := func(t *testing.T) *lw {
			w := newLW(t)
			w.world()
			w.d.finalized["FD-3fa2/SDD-001"] = true
			return w
		}
		w := mk(t)
		w.writeFile(sdd1.Paths().JSON, `{"schema":"forgia.sdd/v1"}`+"\n")
		if r := w.validateSDD(sdd1); r.Valid {
			t.Errorf("schema error: %+v", r.Issues)
		}
		w = mk(t)
		p := w.load(sdd1)
		w.writeFile(p.Paths.Markdown, string(p.Markdown)+"\nhand edit\n")
		if r := w.validateSDD(sdd1); r.Valid || !hasIssue(r, "pair_unbound") {
			t.Errorf("unbound markdown: %+v", r.Issues)
		}
		w = mk(t)
		w.setLifecycleText(sdd1, `"status":"planned"`, `"status":"cancelled"`)
		if r := w.validateSDD(sdd1); r.Valid || !hasIssue(r, "lifecycle_corrupt") {
			t.Errorf("corrupt lifecycle: %+v", r.Issues)
		}
		w = mk(t)
		w.remove(sdd1.Paths().Lifecycle)
		if r := w.validateSDD(sdd1); r.Valid || !hasIssue(r, "lifecycle_missing") {
			t.Errorf("missing lifecycle: %+v", r.Issues)
		}
	})
	t.Run("a guideline denied by the read policy later does not invalidate an exempt item", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.d.finalized["FD-3fa2/SDD-001"] = true
		w.setReadDeny("**/constraints.yaml")
		if r := w.validateSDD(sdd1); !r.Valid {
			t.Errorf("exempt: %+v", r.Issues)
		}
		if r := w.validateSDD(sdd2); !r.Valid {
			// SDD-002 uses other.yaml: unaffected
			t.Errorf("SDD-002: %+v", r.Issues)
		}
		w.d.finalized["FD-3fa2/SDD-001"] = false
		if r := w.validateSDD(sdd1); r.Valid {
			t.Errorf("a non-exempt item with a denied guideline must be invalid: %+v", r.Issues)
		}
	})
}
