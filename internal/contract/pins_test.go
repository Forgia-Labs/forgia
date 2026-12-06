package contract

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	otherGuideline = ".forgia/architecture/other.yaml"
	constitution   = ".forgia/constitution.md"
)

var sdd2Ref = Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-002"}

func strs(l ...string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

func setPerms(d obj, write, forbidden []string) {
	d["permissions"] = obj{"write": strs(write...), "forbidden": strs(forbidden...)}
}

// sddIn returns the input form of an SDD with its own id, no dependency and the
// given write patterns and guideline path.
func sddIn(id string, write []string, guideline string) obj {
	d := sddInput()
	d["id"] = id
	d["dependencies"] = list()
	d["interfaces"] = list(obj{"name": "x.Y", "kind": "provides", "description": "Y."})
	setPerms(d, write, []string{"internal/tasks/testdata/golden/**"})
	d["guidelines"] = list(obj{"path": guideline, "applies": "all"})
	return d
}

// fdIn is the FD input with two write patterns.
func fdIn(write, forbidden []string) obj {
	d := fdInput()
	setPerms(d, write, forbidden)
	return d
}

// real runs LoadForWrite, Prepare (with the real Checks) and Commit.
func (e *env) real(store *vault.Store, ref Ref, in obj, rationale *string) (*Pair, []Issue, error) {
	var pair *Pair
	var issues []Issue
	err := e.lock(store, func(tx *vault.Tx) error {
		cur, _, err := LoadForWrite(context.Background(), tx, e.v, ref)
		if err != nil {
			return err
		}
		if cur.Absent() {
			cur = nil
		}
		var plan Plan
		rat := rationale
		if cur == nil && rat == nil {
			rat = strp(testRationale)
		}
		plan, issues, err = Prepare(context.Background(), tx, e.v, NewChecks(), ref, mustJSONSilent(in), rat, cur, actorA, t0)
		if err != nil {
			return err
		}
		pair, err = Commit(context.Background(), tx, plan)
		return err
	})
	return pair, issues, err
}

func (e *env) mustReal(ref Ref, in obj) *Pair {
	e.t.Helper()
	p, _, err := e.real(e.s, ref, in, nil)
	if err != nil {
		e.t.Fatalf("write %s: %v", ref, err)
	}
	return p
}

func (e *env) staleness(ref Ref, ex Exempt) StaleReport {
	e.t.Helper()
	var rep StaleReport
	err := e.lock(e.s, func(tx *vault.Tx) error {
		p, err := Load(context.Background(), tx.Store, e.v, ref)
		if err != nil {
			return err
		}
		var parent *Pair
		if ref.Kind == vault.DocSDD {
			parent, err = Load(context.Background(), tx.Store, e.v, Ref{Kind: vault.DocFD, FD: ref.FD})
			if err != nil {
				return err
			}
		}
		rep, err = Staleness(context.Background(), tx.Store, p, parent, ex)
		return err
	})
	if err != nil {
		e.t.Fatalf("Staleness: %v", err)
	}
	return rep
}

func (e *env) revalidate(store *vault.Store, ref Ref, expected string, ex Exempt) (RevalidateResult, error) {
	var res RevalidateResult
	err := e.lock(store, func(tx *vault.Tx) error {
		var err error
		res, err = Revalidate(context.Background(), tx, e.v, ref, expected, actorB, t1, ex)
		return err
	})
	return res, err
}

type fakeExempt struct {
	finalized map[string]bool // "FD/SDD"
	archived  map[string]bool // identity
	err       error
}

func (f *fakeExempt) Finalized(fd, sdd string) (bool, error) { return f.finalized[fd+"/"+sdd], f.err }
func (f *fakeExempt) Archived(id string) (string, string, bool, error) {
	return "", "", f.archived[id], f.err
}

// staleRefs returns the sorted "ref:reason" list of a report.
func staleRefs(r StaleReport) string {
	var out []string
	for _, c := range r.Changes {
		out = append(out, c.Ref+":"+c.Reason)
	}
	return strings.Join(out, ",")
}

// world creates an FD with two write patterns and two SDDs (each with its own
// guideline and write pattern).
func newWorld(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.mustReal(fdRef, fdIn([]string{"internal/tasks/**", "internal/other/**"}, []string{"internal/tasks/testdata/golden/**"}))
	e.mustReal(sddRef, sddIn("SDD-001", []string{"internal/tasks/**"}, guidelinePath))
	e.mustReal(sdd2Ref, sddIn("SDD-002", []string{"internal/other/**"}, otherGuideline))
	return e
}

func (e *env) staleSet() string {
	e.t.Helper()
	var out []string
	for _, r := range []Ref{fdRef, sddRef, sdd2Ref} {
		if e.staleness(r, nil).Stale {
			out = append(out, r.ID())
		}
	}
	return strings.Join(out, ",")
}

func TestComputeInputsPins(t *testing.T) {
	e := newWorld(t)
	cons := vault.Revision(e.readFile(constitution))
	fd, sdd := e.load(fdRef), e.load(sddRef)
	if len(fd.FD.Inputs) != 1 || fd.FD.Inputs[0] != (Pin{Ref: constitutionRef, SHA256: cons}) {
		t.Errorf("FD inputs: %+v", fd.FD.Inputs)
	}
	want := []Pin{
		{Ref: refForbidden, SHA256: sha256Hex([]byte(`["internal/tasks/testdata/golden/**"]`))},
		{Ref: refCovering, SHA256: sha256Hex([]byte(`["internal/tasks/**"]`))},
		{Ref: constitutionRef, SHA256: cons},
	}
	if fmt.Sprint(sdd.SDD.Inputs) != fmt.Sprint(want) {
		t.Errorf("SDD inputs:\n got %+v\nwant %+v", sdd.SDD.Inputs, want)
	}
	if got := sdd.SDD.Guidelines[0].SHA256; got != vault.Revision(e.readFile(guidelinePath)) {
		t.Errorf("guideline digest %s", got)
	}
	// a pattern that covers nothing gives the empty array; the same list in another
	// order and with a duplicate gives the same forbidden digest
	empty := sha256Hex([]byte(`[]`))
	var pins []Pin
	err := e.lock(e.s, func(tx *vault.Tx) error {
		var is []Issue
		var err error
		pins, is, err = ComputeInputs(context.Background(), tx.Store, Candidate{Ref: sddRef,
			SDD:    &SDD{Permissions: Permissions{Write: []string{"cmd/**"}}},
			Parent: &Pair{Ref: fdRef, Paths: fdRef.Paths(), FD: &FD{Permissions: Permissions{Write: []string{"a/**"}, Forbidden: []string{"z", "a", "z"}}}}})
		if len(is) != 0 {
			t.Errorf("issues %+v", is)
		}
		return err
	})
	if err != nil || pins[1].SHA256 != empty || pins[0].SHA256 != sha256Hex([]byte(`["a","z"]`)) {
		t.Errorf("pins %+v err %v", pins, err)
	}
	// the covering pin lists every FD pattern covering at least one SDD pattern
	got := coveringPatterns([]string{"a/**", "a/b/**", "c/**", "**"}, []string{"a/b/x", "a/b/y"})
	if fmt.Sprint(got) != "[** a/** a/b/**]" {
		t.Errorf("covering: %v", got)
	}
	// parent unavailable and unreadable constitution
	err = e.lock(e.s, func(tx *vault.Tx) error {
		_, is, err := ComputeInputs(context.Background(), tx.Store, Candidate{Ref: sddRef, SDD: &SDD{}})
		if err != nil || len(is) != 1 || is[0].Rule != "parent_unavailable" {
			t.Errorf("parent: %+v %v", is, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(){
		"missing": func() { e.remove(constitution) },
		"denied":  func() { e.setReadDeny(constitution) },
	} {
		mutate()
		err = e.lock(e.reopen(), func(tx *vault.Tx) error {
			pins, is, err := ComputeInputs(context.Background(), tx.Store, Candidate{Ref: fdRef, FD: &FD{}})
			if err != nil || pins != nil || len(is) != 1 || is[0].Rule != "input_unreadable" || is[0].Severity != SeverityError {
				t.Errorf("%s: %+v %+v %v", name, pins, is, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		e.writeFile(constitution, "constitution\n")
		e.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"nothing/**\"]\n")
	}
}

func TestStalenessLocality(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		e := newWorld(t)
		if s := e.staleSet(); s != "" {
			t.Errorf("stale: %s", s)
		}
	})
	t.Run("guideline change stales exactly its declaring contracts", func(t *testing.T) {
		e := newWorld(t)
		e.writeFile(guidelinePath, "rule: changed\n")
		if s := e.staleSet(); s != "FD-3fa2,SDD-001" {
			t.Errorf("stale: %s", s)
		}
		r := e.staleness(sddRef, nil)
		if staleRefs(r) != "file:"+guidelinePath+":changed" || r.Changes[0].Recorded == r.Changes[0].Current || r.Changes[0].Current == "" {
			t.Errorf("changes: %+v", r.Changes)
		}
		e.writeFile(guidelinePath, "rule: one\n")
		e.writeFile(otherGuideline, "rule: changed\n")
		if s := e.staleSet(); s != "SDD-002" {
			t.Errorf("stale: %s", s)
		}
	})
	t.Run("constitution change stales every FD and SDD", func(t *testing.T) {
		e := newWorld(t)
		e.writeFile(constitution, "a different constitution\n")
		if s := e.staleSet(); s != "FD-3fa2,SDD-001,SDD-002" {
			t.Errorf("stale: %s", s)
		}
		if r := e.staleness(fdRef, nil); staleRefs(r) != constitutionRef+":changed" {
			t.Errorf("changes %+v", r.Changes)
		}
	})
	fdChange := func(e *env, write, forbidden []string) {
		e.t.Helper()
		if _, _, err := e.real(e.s, fdRef, fdIn(write, forbidden), nil); err != nil {
			e.t.Fatalf("FD update: %v", err)
		}
	}
	t.Run("removing a covering FD write pattern stales exactly the SDDs it covered", func(t *testing.T) {
		e := newWorld(t)
		fdChange(e, []string{"internal/tasks/**"}, []string{"internal/tasks/testdata/golden/**"})
		if s := e.staleSet(); s != "SDD-002" {
			t.Errorf("stale: %s", s)
		}
		if r := e.staleness(sdd2Ref, nil); staleRefs(r) != refCovering+":changed" {
			t.Errorf("changes %+v", r.Changes)
		}
	})
	t.Run("adding an FD write pattern that covers nothing leaves the SDDs valid", func(t *testing.T) {
		e := newWorld(t)
		fdChange(e, []string{"internal/tasks/**", "internal/other/**", "docs/**"}, []string{"internal/tasks/testdata/golden/**"})
		if s := e.staleSet(); s != "" {
			t.Errorf("stale: %s", s)
		}
	})
	t.Run("adding an FD forbidden pattern stales all child SDDs", func(t *testing.T) {
		e := newWorld(t)
		fdChange(e, []string{"internal/tasks/**", "internal/other/**"}, []string{"internal/tasks/testdata/golden/**", "internal/other/x/**"})
		if s := e.staleSet(); s != "SDD-001,SDD-002" {
			t.Errorf("stale: %s", s)
		}
		if r := e.staleness(sddRef, nil); staleRefs(r) != refForbidden+":changed" {
			t.Errorf("changes %+v", r.Changes)
		}
	})
	t.Run("reordering the FD forbidden list stales none", func(t *testing.T) {
		e2 := newEnv(t)
		e2.mustReal(fdRef, fdIn([]string{"internal/tasks/**"}, []string{"b/**", "a/**"}))
		e2.mustReal(sddRef, sddIn("SDD-001", []string{"internal/tasks/**"}, guidelinePath))
		if _, _, err := e2.real(e2.s, fdRef, fdIn([]string{"internal/tasks/**"}, []string{"a/**", "b/**", "b/**"}), nil); err != nil {
			t.Fatal(err)
		}
		if r := e2.staleness(sddRef, nil); r.Stale {
			t.Errorf("reordering stales: %+v", r.Changes)
		}
	})
	t.Run("a deny policy change that denies no pinned file stales none and changes Effective", func(t *testing.T) {
		e := newWorld(t)
		before := e.policyDeny()
		e.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"elsewhere/**\", \"**/.env\"]\n")
		if s := e.staleSet(); s != "" {
			t.Errorf("stale: %s", s)
		}
		if after := e.policyDeny(); fmt.Sprint(before) == fmt.Sprint(after) || fmt.Sprint(after) != "[elsewhere/** **/.env]" {
			t.Errorf("DenyWrite before %v after %v", before, after)
		}
	})
	t.Run("a pinned file that becomes denied, missing or oversize is changed with the precise reason", func(t *testing.T) {
		e := newWorld(t)
		origConstitution := string(e.readFile(constitution))
		e.setReadDeny("**/constraints.yaml")
		if r := e.stalenessWith(sddRef, nil); staleRefs(r) != "file:"+guidelinePath+":denied" {
			t.Errorf("denied: %+v", r.Changes)
		}
		e.writeFile(".forgia/guardrails/deny.toml", "[write]\npatterns = [\"nothing/**\"]\n")
		e.remove(guidelinePath)
		if r := e.staleness(sddRef, nil); staleRefs(r) != "file:"+guidelinePath+":missing" || r.Changes[0].Current != "" {
			t.Errorf("missing: %+v", r.Changes)
		}
		e.remove(constitution)
		if r := e.staleness(fdRef, nil); staleRefs(r) != "file:"+guidelinePath+":missing,"+constitutionRef+":missing" {
			t.Errorf("missing constitution: %+v", r.Changes)
		}
		e.writeFile(constitution, origConstitution)
		big := filepath.Join(e.root, guidelinePath)
		if err := os.WriteFile(big, make([]byte, maxGuidelineBytes+1), 0o644); err != nil {
			t.Fatal(err)
		}
		if r := e.staleness(sddRef, nil); staleRefs(r) != "file:"+guidelinePath+":unreadable" || r.Changes[0].Current != "" {
			t.Errorf("oversize: %+v", r.Changes)
		}
	})
	t.Run("exempt contracts are not stale and read nothing", func(t *testing.T) {
		e := newWorld(t)
		e.writeFile(guidelinePath, "rule: changed\n")
		e.remove(otherGuideline)
		ex := &fakeExempt{finalized: map[string]bool{"FD-3fa2/SDD-001": true}, archived: map[string]bool{"sdd:FD-3fa2/SDD-002": true}}
		for _, r := range []Ref{sddRef, sdd2Ref} {
			rep := e.staleness(r, ex)
			if !rep.Exempt || rep.Stale || len(rep.Changes) != 0 {
				t.Errorf("%s: %+v", r, rep)
			}
		}
		if rep := e.staleness(fdRef, ex); rep.Exempt || !rep.Stale {
			t.Errorf("FD is not exempt: %+v", rep)
		}
		ex.archived["fd:FD-3fa2"] = true
		if rep := e.staleness(fdRef, ex); !rep.Exempt || rep.Stale {
			t.Errorf("archived FD: %+v", rep)
		}
		ex.err = fmt.Errorf("boom")
		err := e.lock(e.s, func(tx *vault.Tx) error {
			p, _ := Load(context.Background(), tx.Store, e.v, fdRef)
			_, err := Staleness(context.Background(), tx.Store, p, nil, ex)
			return err
		})
		if err == nil {
			t.Error("an Exempt failure must be returned")
		}
	})
	t.Run("fails closed", func(t *testing.T) {
		e := newWorld(t)
		err := e.lock(e.s, func(tx *vault.Tx) error {
			sdd, _ := Load(context.Background(), tx.Store, e.v, sddRef)
			rep, err := Staleness(context.Background(), tx.Store, sdd, nil, nil)
			if err != nil || !rep.Stale || staleRefs(rep) != "fd:FD-3fa2:parent_unavailable" {
				t.Errorf("nil parent: %+v %v", rep, err)
			}
			rep, _ = Staleness(context.Background(), tx.Store, sdd, &Pair{Ref: fdRef}, nil)
			if staleRefs(rep) != "fd:FD-3fa2:parent_unavailable" {
				t.Errorf("parent without document: %+v", rep)
			}
			rep, _ = Staleness(context.Background(), tx.Store, &Pair{Ref: sddRef}, nil, nil)
			if !rep.Stale || rep.Changes[0].Reason != "pair_invalid" {
				t.Errorf("invalid pair: %+v", rep)
			}
			rep, _ = Staleness(context.Background(), tx.Store, nil, nil, nil)
			if !rep.Stale || rep.Changes[0].Reason != "pair_invalid" {
				t.Errorf("nil pair: %+v", rep)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

// stalenessWith loads the pair before the policy changes would hide it: here
// the pair is loaded from the current store, so the guideline read policy is
// not applied to the load of the contract itself.
func (e *env) stalenessWith(ref Ref, ex Exempt) StaleReport {
	e.t.Helper()
	return e.staleness(ref, ex)
}

func (e *env) policyDeny() []string {
	e.t.Helper()
	g, err := e.reopen().Policy()
	if err != nil {
		e.t.Fatal(err)
	}
	return Effective(Permissions{}, nil, g).DenyWrite
}

func mtimeOf(t *testing.T, e *env, rel string) time.Time {
	t.Helper()
	fi, err := os.Stat(filepath.Join(e.root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return fi.ModTime()
}
