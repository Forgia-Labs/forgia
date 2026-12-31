package contract

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

type archItem struct{ rev, term string }

// fakeDerived is the test double of Derived: it records every call.
type fakeDerived struct {
	mu        sync.Mutex
	attempts  map[string]bool
	undecided map[string]bool
	finalized map[string]bool
	accepted  map[string]string // "FD/SDD" -> contract revision
	archived  map[string]archItem
	fail      map[string]error // method name -> error
	calls     []string
}

func newFakeDerived() *fakeDerived {
	return &fakeDerived{attempts: map[string]bool{}, undecided: map[string]bool{}, finalized: map[string]bool{},
		accepted: map[string]string{}, archived: map[string]archItem{}, fail: map[string]error{}}
}

func (f *fakeDerived) rec(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	return f.fail[name]
}

func (f *fakeDerived) AttemptsPresent(fd, sdd string) (bool, error) {
	return f.attempts[fd+"/"+sdd], f.rec("AttemptsPresent")
}
func (f *fakeDerived) UndecidedAttempt(fd, sdd string) (bool, error) {
	return f.undecided[fd+"/"+sdd], f.rec("UndecidedAttempt")
}
func (f *fakeDerived) AcceptedFor(fd, sdd, rev string) (bool, error) {
	r, ok := f.accepted[fd+"/"+sdd]
	return ok && r == rev, f.rec("AcceptedFor")
}
func (f *fakeDerived) Finalized(fd, sdd string) (bool, error) {
	return f.finalized[fd+"/"+sdd], f.rec("Finalized")
}
func (f *fakeDerived) Archived(id string) (string, string, bool, error) {
	it, ok := f.archived[id]
	return it.rev, it.term, ok, f.rec("Archived")
}

func (f *fakeDerived) SteeringEvidence(string, string, string) (SteeringEvidence, error) {
	return SteeringEvidence{}, f.rec("SteeringEvidence")
}

func (f *fakeDerived) called(name string) bool {
	for _, c := range f.calls {
		if c == name {
			return true
		}
	}
	return false
}

var errDerived = errors.New("derived failed")

// lw is a world for the lifecycle operations: a vault, the fake Derived and an
// Env wired to both.
type lw struct {
	*env
	d  *fakeDerived
	ev Env
}

func newLW(t *testing.T) *lw {
	t.Helper()
	e := newEnv(t)
	d := newFakeDerived()
	return &lw{env: e, d: d, ev: Env{Validator: e.v, Derived: d}}
}

var (
	reviewerGate = &Reviewer{Actor: Actor{Kind: "agent", Name: "gate1"}}
	sdd2Input    = func() obj { return sddIn("SDD-002", []string{"internal/other/**"}, otherGuideline) }
	sdd1Input    = func() obj { return sddIn("SDD-001", []string{"internal/tasks/**"}, guidelinePath) }
	fdInputLC    = func() obj {
		return fdIn([]string{"internal/tasks/**", "internal/other/**"}, []string{"internal/tasks/testdata/golden/**"})
	}
)

func at(minutes int) time.Time { return t1.Add(time.Duration(minutes) * time.Minute) }

func (w *lw) tx(store *vault.Store, fn func(tx *vault.Tx) error) error {
	return store.WithLock(context.Background(), fn)
}

func (w *lw) createFD(in obj) (*Pair, error) {
	var p *Pair
	err := w.tx(w.s, func(tx *vault.Tx) error {
		var err error
		p, _, err = CreateFD(context.Background(), tx, w.ev, fdRef, mustJSONSilent(in), testRationale, actorA, t0)
		return err
	})
	return p, err
}

func (w *lw) createSDD(in obj) (*Pair, error) {
	return w.createSDDOn(w.s, in, actorA, t0)
}

func (w *lw) createSDDOn(store *vault.Store, in obj, actor Actor, now time.Time) (*Pair, error) {
	var p *Pair
	ref := Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: in["id"].(string)}
	err := w.tx(store, func(tx *vault.Tx) error {
		var err error
		p, _, err = CreateSDD(context.Background(), tx, w.ev, ref, mustJSONSilent(in), testRationale, actor, now)
		return err
	})
	return p, err
}

func (w *lw) lcRev(ref Ref) string { return vault.Revision(w.readFile(ref.Paths().Lifecycle)) }

func (w *lw) trans(ref Ref, to string, actor Actor, reason string, rv *Reviewer, now time.Time) (*Lifecycle, string, error) {
	return w.transOn(w.s, ref, to, actor, reason, rv, now, w.lcRev(ref))
}

func (w *lw) transOn(store *vault.Store, ref Ref, to string, actor Actor, reason string, rv *Reviewer, now time.Time, rev string) (*Lifecycle, string, error) {
	var lc *Lifecycle
	var nrev string
	err := w.tx(store, func(tx *vault.Tx) error {
		var err error
		lc, nrev, err = Transition(context.Background(), tx, w.ev, TransitionRequest{Ref: ref, To: to, Actor: actor,
			Reason: reason, Reviewer: rv, ExpectedRevision: rev, Now: now})
		return err
	})
	return lc, nrev, err
}

func (w *lw) must(lc *Lifecycle, _ string, err error) *Lifecycle {
	w.t.Helper()
	if err != nil {
		w.t.Fatalf("transition: %v", err)
	}
	return lc
}

func (w *lw) approveFD() {
	w.t.Helper()
	w.must(w.trans(fdRef, StatusApproved, actorB, "", reviewerGate, at(0)))
}

func (w *lw) readySDD(ref Ref) {
	w.t.Helper()
	w.must(w.trans(ref, StatusReady, actorA, "", nil, at(5)))
}

// world creates an approved FD with planned SDD-001 and SDD-002 and creates
// both SDDs (planned).
func (w *lw) world() {
	w.t.Helper()
	if _, err := w.createFD(fdInputLC()); err != nil {
		w.t.Fatalf("create FD: %v", err)
	}
	w.approveFD()
	if _, err := w.createSDD(sdd1Input()); err != nil {
		w.t.Fatalf("create SDD-001: %v", err)
	}
	if _, err := w.createSDD(sdd2Input()); err != nil {
		w.t.Fatalf("create SDD-002: %v", err)
	}
}

func (w *lw) lifecycle(ref Ref) *Lifecycle {
	w.t.Helper()
	lc, _, is, err := LoadLifecycle(context.Background(), w.s, w.v, ref)
	if err != nil || lc == nil {
		w.t.Fatalf("lifecycle %s: %v %+v", ref, err, is)
	}
	return lc
}

// setLifecycle rewrites lifecycle.json of ref with edit applied to a copy of
// the decoded canonical document, bypassing every guard.
func (w *lw) setLifecycleText(ref Ref, old, repl string) {
	w.t.Helper()
	s := string(w.readFile(ref.Paths().Lifecycle))
	if !strings.Contains(s, old) {
		w.t.Fatalf("lifecycle does not contain %q: %s", old, s)
	}
	w.writeFile(ref.Paths().Lifecycle, strings.Replace(s, old, repl, 1))
}

func rules(err error) string {
	var pe *PreconditionError
	if !errors.As(err, &pe) {
		return "not-precondition:" + errString(err)
	}
	var out []string
	for _, i := range pe.Details {
		out = append(out, i.Rule)
	}
	sort.Strings(out)
	return strings.Join(uniq(out), ",")
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

func uniq(s []string) []string {
	var out []string
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func errHasRule(err error, rule string) bool {
	var pe *PreconditionError
	if !errors.As(err, &pe) {
		return false
	}
	for _, i := range pe.Details {
		if i.Rule == rule {
			return true
		}
	}
	return false
}

func (w *lw) update(ref Ref, in obj, actor Actor, now time.Time) (*Pair, error) {
	p := w.load(ref)
	return w.updateAs(w.s, ref, in, nil, p.ContractRevision, p.MarkdownRevision, actor, now)
}

func (w *lw) updateAs(store *vault.Store, ref Ref, in obj, rationale *string, rev, mdRev string, actor Actor, now time.Time) (*Pair, error) {
	var out *Pair
	err := w.tx(store, func(tx *vault.Tx) error {
		var err error
		out, _, err = Update(context.Background(), tx, w.ev, ref, mustJSONSilent(in), rationale, rev, mdRev, actor, now)
		return err
	})
	return out, err
}

// tweakGoal returns in with a different goal (a contract change that keeps every pin).
func tweakGoal(in obj, goal string) obj {
	c := obj{}
	for k, v := range in {
		c[k] = v
	}
	c["goal"] = goal
	return c
}

func strp2(s string) *string { return &s }
