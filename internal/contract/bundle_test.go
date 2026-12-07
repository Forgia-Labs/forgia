package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

const bundleConstitution = "Constitution used by the bundle goldens.\n"

var (
	sdd3 = Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-003"}
	sdd4 = Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-004"}
)

func bundleFD() obj {
	d := fdInputLC()
	setPerms(d, []string{"internal/tasks/**", "internal/other/**"}, []string{"internal/tasks/testdata/golden/**", "docs/private/**"})
	d["planned_sdds"] = list(
		obj{"id": "SDD-001", "title": "Storage"}, obj{"id": "SDD-002", "title": "CLI"},
		obj{"id": "SDD-003", "title": "Third"}, obj{"id": "SDD-004", "title": "Fourth"})
	return d
}

func bundleSDD1() obj {
	d := sddIn("SDD-001", []string{"internal/tasks/**"}, otherGuideline)
	d["dependencies"] = list(
		obj{"sdd": "SDD-002", "requires": "finalized"}, // on disk, not finalized
		obj{"sdd": "SDD-003", "requires": "finalized"}, // on disk, finalized
		obj{"sdd": "SDD-004", "requires": "finalized"}, // on disk, stored cancelled
		obj{"sdd": "SDD-005", "requires": "finalized"}, // archived finalized
		obj{"sdd": "SDD-006", "requires": "finalized"}, // archived cancelled
		obj{"sdd": "SDD-007", "requires": "finalized"}, // archived, other terminal
	)
	return d
}

// bundleWorld builds the golden fixture: an approved FD, SDD-001 ready with
// dependencies of every resolved kind.
func bundleWorld(t *testing.T) *lw {
	t.Helper()
	w := newLW(t)
	w.writeFile(constitution, bundleConstitution)
	w.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"*.pem\", \"secrets/**\", \"!secrets/public/**\"]\n")
	if _, err := w.createFD(bundleFD()); err != nil {
		t.Fatal(err)
	}
	w.approveFD()
	for _, in := range []obj{bundleSDD1(), sddIn("SDD-002", []string{"internal/other/**"}, otherGuideline),
		sddIn("SDD-003", []string{"internal/other/**"}, otherGuideline), sddIn("SDD-004", []string{"internal/other/**"}, otherGuideline)} {
		if _, err := w.createSDD(in); err != nil {
			t.Fatal(err)
		}
	}
	w.must(w.trans(sdd4, StatusCancelled, actorA, "dropped", nil, at(1)))
	w.d.finalized["FD-3fa2/SDD-003"] = true
	w.d.archived["sdd:FD-3fa2/SDD-005"] = archItem{hex64('5'), StatusFinalized}
	w.d.archived["sdd:FD-3fa2/SDD-006"] = archItem{hex64('6'), StatusCancelled}
	w.d.archived["sdd:FD-3fa2/SDD-007"] = archItem{hex64('7'), StatusClosed}
	w.readySDD(sdd1)
	return w
}

func (w *lw) bundle(ref Ref) ([]byte, error) {
	return Bundle(context.Background(), w.s, w.ev, ref.FD, ref.SDD)
}

func TestBundleGolden(t *testing.T) {
	w := bundleWorld(t)
	b, err := w.bundle(sdd1)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := w.bundle(sdd1)
	if err != nil || !bytes.Equal(b, b2) {
		t.Fatalf("two computations differ: %v", err)
	}
	if !bytes.HasSuffix(b, []byte("}\n")) {
		t.Error("no trailing newline")
	}
	if c, err := CanonicalLimit(b, MaxBundleDepth); err != nil || string(c)+"\n" != string(b) {
		t.Errorf("not Canonical+newline: %v", err)
	}
	if is := w.v.Validate(SchemaBundle, b); len(is) != 0 {
		t.Errorf("schema: %+v", is)
	}
	golden(t, "bundle/bundle.golden.json", b)
	golden(t, "bundle/bundle.golden.sha256", []byte(BundleSHA256(b)+"\n"))
	if BundleSHA256(b) != vault.Revision(b) {
		t.Error("BundleSHA256 is not the store revision")
	}
	// the dependencies keep the order of the SDD and resolve as specified
	var doc struct {
		Dependencies []map[string]string `json:"dependencies"`
		Contract     json.RawMessage     `json:"contract"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range doc.Dependencies {
		got = append(got, d["sdd"]+":"+d["state"]+"/"+d["source"]+":"+d["item_revision"])
	}
	want := "SDD-002:not-finalized/active:,SDD-003:finalized/active:,SDD-004:cancelled/active:," +
		"SDD-005:finalized/archive:" + hex64('5') + ",SDD-006:cancelled/archive:" + hex64('6') + ",SDD-007:not-finalized/archive:" + hex64('7')
	if strings.Join(got, ",") != want {
		t.Errorf("dependencies %v", got)
	}
	// the contract is the stored SDD (extensions survive)
	p := w.load(sdd1)
	tree, _ := ParseStrict(p.JSON)
	if !bytes.Equal(doc.Contract, tree.Serialize()) || !strings.Contains(string(doc.Contract), `"extensions"`) {
		t.Error("the embedded contract differs from the stored SDD")
	}
}

func maskKeys(t *testing.T, b []byte, keys ...string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if strings.Contains(k, ".") {
			parts := strings.SplitN(k, ".", 2)
			delete(m[parts[0]].(map[string]any), parts[1])
			continue
		}
		delete(m, k)
	}
	out, _ := json.Marshal(m)
	return string(out)
}

func TestBundleInvariants(t *testing.T) {
	t.Run("reordering the FD forbidden patterns leaves the bytes unchanged", func(t *testing.T) {
		w := bundleWorld(t)
		before, _ := w.bundle(sdd1)
		in := bundleFD()
		setPerms(in, []string{"internal/tasks/**", "internal/other/**"}, []string{"docs/private/**", "internal/tasks/testdata/golden/**"})
		if _, err := w.update(fdRef, in, actorA, at(10)); err != nil {
			t.Fatal(err)
		}
		if _, err := w.bundle(sdd1); !errHasRule(err, "fd_approval_stale") {
			t.Fatalf("O-4: an FD edit makes the export refuse: %v", err)
		}
		w.must(w.trans(fdRef, StatusApproved, actorB, "", reviewerGate, at(11)))
		after, err := w.bundle(sdd1)
		if err != nil {
			t.Fatal(err)
		}
		// only the FD revision differs: it hashes the stored (unsorted) JSON
		if maskKeys(t, before, "fd_contract_revision") != maskKeys(t, after, "fd_contract_revision") {
			t.Errorf("effective permissions or pins changed\n%s\n%s", before, after)
		}
	})
	t.Run("a deny policy change alters only deny_write", func(t *testing.T) {
		w := bundleWorld(t)
		before, _ := w.bundle(sdd1)
		w.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"*.key\"]\n")
		after, err := w.bundle(sdd1)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(before, after) {
			t.Fatal("the policy change had no effect")
		}
		if maskKeys(t, before, "effective_permissions.deny_write") != maskKeys(t, after, "effective_permissions.deny_write") {
			t.Error("more than deny_write changed")
		}
		if !strings.Contains(string(after), `"deny_write":["*.key"]`) {
			t.Errorf("deny_write: %s", after)
		}
	})
	t.Run("no policy gives an empty deny_write", func(t *testing.T) {
		w := bundleWorld(t)
		w.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = []\n")
		b, err := w.bundle(sdd1)
		if err != nil || !strings.Contains(string(b), `"deny_write":[]`) {
			t.Errorf("%v %s", err, b)
		}
	})
	t.Run("a deeply nested and large extensions member still bundles", func(t *testing.T) {
		w := newLW(t)
		if _, err := w.createFD(fdInputLC()); err != nil {
			t.Fatal(err)
		}
		w.approveFD()
		in := sdd1Input()
		leaf := any(obj{"leaf": "x"})
		for i := 0; i < 27; i++ {
			leaf = obj{"k": leaf}
		}
		in["extensions"] = obj{"example.org": leaf, "big.example": strings.Repeat("y", 8000)}
		if _, err := w.createSDD(in); err != nil {
			t.Fatalf("create: %v", err)
		}
		w.readySDD(sdd1)
		b, err := w.bundle(sdd1)
		if err != nil {
			t.Fatalf("bundle: %v", err)
		}
		if is := w.v.Validate(SchemaBundle, b); len(is) != 0 {
			t.Errorf("%+v", is)
		}
	})
}

func TestBundlePreconditions(t *testing.T) {
	type tc struct {
		name  string
		setup func(w *lw)
		want  string
	}
	cases := []tc{
		{"SDD pair invalid", func(w *lw) {
			p := w.load(sdd1)
			w.writeFile(p.Paths.Markdown, string(p.Markdown)+"\nhand edit\n")
		}, "pair_block_unknown,pair_unbound"},
		{"FD pair invalid", func(w *lw) {
			p := w.load(fdRef)
			w.writeFile(p.Paths.Markdown, string(p.Markdown)+"\nhand edit\n")
		}, "pair_block_unknown,pair_unbound"},
		{"SDD stale", func(w *lw) { w.writeFile(otherGuideline, "rule: changed\n") }, "pin_stale"},
		{"FD stale", func(w *lw) { w.writeFile(guidelinePath, "rule: changed\n") }, "fd_stale"},
		{"FD approval stale", func(w *lw) {
			if _, err := w.update(fdRef, tweakGoal(bundleFD(), "edited"), actorA, at(10)); err != nil {
				w.t.Fatal(err)
			}
		}, "fd_approval_stale"},
		{"FD not approved", func(w *lw) {
			w.d.finalized["FD-3fa2/SDD-003"] = false
			w.must(w.trans(fdRef, StatusRejected, actorB, "x", nil, at(10)))
		}, "fd_not_approved"},
		{"SDD not ready", func(w *lw) { w.must(w.trans(sdd1, StatusPlanned, actorA, "", nil, at(10))) }, "sdd_not_ready"},
		{"SDD approval stale", func(w *lw) {
			if _, err := w.update(sdd1, tweakGoal(bundleSDD1(), "edited"), actorA, at(10)); err != nil {
				w.t.Fatal(err)
			}
		}, "approval_stale"},
		{"dependency missing", func(w *lw) {
			w.d.finalized["FD-3fa2/SDD-003"] = false
			w.must(w.trans(sdd3, StatusCancelled, actorA, "x", nil, at(10)))
			for _, f := range []string{sdd3.Paths().Lifecycle, sdd3.Paths().JSON, sdd3.Paths().Markdown, sdd3.Paths().Dir} {
				w.remove(f)
			}
		}, "dependency_unresolved"},
		{"lifecycle missing", func(w *lw) { w.remove(sdd1.Paths().Lifecycle) }, "lifecycle_missing"},
		{"lifecycle corrupt", func(w *lw) { w.setLifecycleText(sdd1, `"status":"ready"`, `"status":"cancelled"`) }, "lifecycle_corrupt"},
		{"lifecycle history inconsistent", func(w *lw) {
			w.setLifecycleText(sdd1, `"at":"2026-12-05T10:00:00Z"`, `"at":"2026-12-05T23:00:00Z"`)
		}, "lifecycle_corrupt"},
		{"derived in-progress never satisfies ready", func(w *lw) {
			w.must(w.trans(sdd1, StatusPlanned, actorA, "", nil, at(10)))
			w.d.attempts["FD-3fa2/SDD-001"] = true
		}, "sdd_not_ready"},
		{"derived accepted never satisfies ready", func(w *lw) {
			w.must(w.trans(sdd1, StatusPlanned, actorA, "", nil, at(10)))
			w.d.attempts["FD-3fa2/SDD-001"] = true
			w.d.accepted["FD-3fa2/SDD-001"] = w.load(sdd1).ContractRevision
		}, "sdd_not_ready"},
		{"finalized SDD is not dispatchable (alone, even when stale)", func(w *lw) {
			w.d.finalized["FD-3fa2/SDD-001"] = true
			w.writeFile(otherGuideline, "rule: changed\n")
		}, "not_dispatchable"},
		{"cancelled SDD is not dispatchable", func(w *lw) {
			w.must(w.trans(sdd1, StatusCancelled, actorA, "x", nil, at(10)))
			w.writeFile(constitution, "changed\n")
		}, "not_dispatchable"},
		{"archived SDD is not dispatchable", func(w *lw) {
			w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('1'), StatusFinalized}
		}, "not_dispatchable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := bundleWorld(t)
			c.setup(w)
			b, err := w.bundle(sdd1)
			if b != nil || rules(err) != c.want {
				t.Fatalf("rules %q, want %q (%v)", rules(err), c.want, err)
			}
		})
	}
	t.Run("a widening is reported", func(t *testing.T) {
		w := bundleWorld(t)
		if _, err := w.update(fdRef, func() obj {
			d := bundleFD()
			setPerms(d, []string{"internal/other/**"}, []string{"docs/private/**"})
			return d
		}(), actorA, at(10)); err != nil {
			t.Fatal(err)
		}
		_, err := w.bundle(sdd1)
		if !errHasRule(err, "permission_widening") {
			t.Errorf("%v", err)
		}
	})
	t.Run("a Derived failure is an error", func(t *testing.T) {
		w := bundleWorld(t)
		w.d.fail["Archived"] = errDerived
		if _, err := w.bundle(sdd1); !errors.Is(err, errDerived) {
			t.Errorf("%v", err)
		}
	})
	t.Run("a missing SDD", func(t *testing.T) {
		w := bundleWorld(t)
		if _, err := Bundle(context.Background(), w.s, w.ev, "FD-3fa2", "SDD-009"); !errHasRule(err, "pair_missing") {
			t.Errorf("%v", err)
		}
		if _, err := Bundle(context.Background(), w.s, w.ev, "FD-3fa2", "bad"); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("%v", err)
		}
		if _, err := Bundle(context.Background(), w.s, Env{}, "FD-3fa2", "SDD-001"); err == nil {
			t.Error("no validator")
		}
	})
	t.Run("at least six conditions at once, sorted, each reported", func(t *testing.T) {
		w := bundleWorld(t)
		p := w.load(sdd1)
		w.writeFile(p.Paths.Markdown, string(p.Markdown)+"\nhand edit\n")                           // pair_unbound, pair_block_unknown
		if _, err := w.update(fdRef, tweakGoal(bundleFD(), "edited"), actorA, at(10)); err != nil { // fd_approval_stale
			t.Fatal(err)
		}
		w.writeFile(constitution, "changed\n") // pin_stale, fd_stale
		for _, f := range []string{sdd3.Paths().Lifecycle, sdd3.Paths().JSON, sdd3.Paths().Markdown, sdd3.Paths().Dir} {
			w.remove(f)
		}
		w.d.finalized["FD-3fa2/SDD-003"] = false // dependency_unresolved
		_, err := w.bundle(sdd1)
		var pe *PreconditionError
		if !errors.As(err, &pe) {
			t.Fatal(err)
		}
		got := rules(err)
		for _, want := range []string{"pair_unbound", "pair_block_unknown", "pin_stale", "fd_stale", "fd_approval_stale", "dependency_unresolved"} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %s in %s", want, got)
			}
		}
		if len(strings.Split(got, ",")) < 6 {
			t.Errorf("only %s", got)
		}
		for i := 1; i < len(pe.Details); i++ {
			a, b := pe.Details[i-1], pe.Details[i]
			if a.Rule > b.Rule {
				t.Errorf("not sorted: %s before %s", a.Rule, b.Rule)
			}
		}
	})
}

func TestBundleEmptyListsAndPolicyErrors(t *testing.T) {
	w := newLW(t)
	if _, err := w.createFD(fdInputLC()); err != nil {
		t.Fatal(err)
	}
	w.approveFD()
	in := sdd1Input()
	in["guidelines"] = list()
	in["dependencies"] = list()
	in["interfaces"] = list()
	if _, err := w.createSDD(in); err != nil {
		t.Fatal(err)
	}
	w.readySDD(sdd1)
	b, err := w.bundle(sdd1)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"guidelines":[]`, `"dependencies":[]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s", want)
		}
	}
	// an unreadable policy fails closed
	w.writeFile(".forgia/guardrails/deny.toml", "this is = not [valid\n")
	if _, err := w.bundle(sdd1); err == nil {
		t.Error("an invalid policy must not give a bundle")
	}
	// a dependency whose folder cannot be read under the policy is an error, not "missing"
	w2 := bundleWorld(t)
	w2.setReadDeny(".forgia/fd/FD-3fa2/sdd/SDD-002/**")
	if _, err := w2.bundle(sdd1); err == nil || errHasRule(err, "dependency_unresolved") {
		t.Errorf("denied dependency folder: %v", err)
	}
}

func TestBundleOverLimitIsPrecondition(t *testing.T) {
	w := newLW(t)
	path := sdd1.Paths().JSON
	rule := func(err error) string {
		var pe *PreconditionError
		if !errors.As(err, &pe) || len(pe.Details) != 1 {
			return fmt.Sprintf("not a single-issue precondition: %v", err)
		}
		return pe.Details[0].Rule
	}
	t.Run("depth over the bundle limit", func(t *testing.T) {
		deep := strings.Repeat(`{"k":`, MaxBundleDepth+1) + "1" + strings.Repeat("}", MaxBundleDepth+1)
		_, err := CanonicalLimit([]byte(deep), MaxBundleDepth)
		if got := rule(bundleCanonicalError(err, path)); got != "bundle_too_large" {
			t.Errorf("rule %s", got)
		}
		if vault.CodeOf(bundleCanonicalError(err, path)) != vault.CodePreconditionFailed {
			t.Errorf("code %s", vault.CodeOf(bundleCanonicalError(err, path)))
		}
	})
	t.Run("another canonicalization failure stays io_error", func(t *testing.T) {
		err := bundleCanonicalError(&ParseError{Code: "syntax"}, path)
		if vault.CodeOf(err) != vault.CodeIO {
			t.Errorf("code %s", vault.CodeOf(err))
		}
	})
	t.Run("size over the bundle limit", func(t *testing.T) {
		over := append([]byte(`{"schema":"`+SchemaBundle+`"}`), make([]byte, MaxBundleBytes)...)
		is := w.v.Validate(SchemaBundle, over)
		if got := rule(bundleLimitError(is, path)); got != "bundle_too_large" {
			t.Errorf("rule %s", got)
		}
	})
	t.Run("a schema bug stays io_error", func(t *testing.T) {
		if err := bundleLimitError([]Issue{{Rule: "schema", Message: "missing property"}}, path); err != nil {
			t.Errorf("limit error for a plain schema issue: %v", err)
		}
	})
}
