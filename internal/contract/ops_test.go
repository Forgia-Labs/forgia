package contract

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

func (w *lw) hookAt(point string, nth int) vault.FaultHook {
	n := 0
	return func(p string) error {
		if p != point {
			return nil
		}
		defer func() { n++ }()
		if n == nth {
			return errHook
		}
		return nil
	}
}

func TestCreateSDDChecksTheParentItself(t *testing.T) {
	type tc struct {
		name  string
		setup func(w *lw)
		want  string // rule set, or "ok"
	}
	cases := []tc{
		{"approved parent", func(w *lw) {}, "ok"},
		{"in-progress parent", func(w *lw) {
			if _, err := w.createSDD(sdd1Input()); err != nil {
				w.t.Fatal(err)
			}
			w.d.attempts["FD-3fa2/SDD-001"] = true
		}, "ok"},
		{"planned parent", func(w *lw) { w.resetFD() }, "fd_not_approved"},
		{"parent approval stale", func(w *lw) {
			if _, err := w.update(fdRef, tweakGoal(fdInputLC(), "edited"), actorA, at(1)); err != nil {
				w.t.Fatal(err)
			}
		}, "fd_approval_stale"},
		{"parent stale (constitution changed)", func(w *lw) { w.writeFile(constitution, "changed\n") }, "fd_stale"},
		{"parent rejected", func(w *lw) { w.must(w.trans(fdRef, StatusRejected, actorB, "x", nil, at(1))) }, "fd_not_approved"},
		{"parent abandoned", func(w *lw) { w.must(w.trans(fdRef, StatusAbandoned, actorB, "x", nil, at(1))) }, "fd_not_approved"},
		{"parent closed", func(w *lw) {
			w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('1'), StatusFinalized}
			w.d.archived["sdd:FD-3fa2/SDD-002"] = archItem{hex64('2'), StatusCancelled}
			w.must(w.trans(fdRef, StatusClosed, actorB, "", nil, at(1)))
		}, "fd_not_approved"},
		{"parent complete takes no new work", func(w *lw) {
			w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('1'), StatusFinalized}
			w.d.archived["sdd:FD-3fa2/SDD-002"] = archItem{hex64('2'), StatusCancelled}
		}, "ok-after-states"},
		{"parent lifecycle missing", func(w *lw) { w.remove(fdRef.Paths().Lifecycle) }, "lifecycle_missing"},
		{"id outside planned_sdds", func(w *lw) {}, "sdd_not_planned"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newLW(t)
			if _, err := w.createFD(fdInputLC()); err != nil {
				t.Fatal(err)
			}
			w.approveFD()
			c.setup(w)
			in := sdd2Input()
			if c.name == "id outside planned_sdds" {
				in = sddIn("SDD-009", []string{"internal/other/**"}, otherGuideline)
			}
			_, err := w.createSDD(in)
			switch c.want {
			case "ok":
				if err != nil {
					t.Fatalf("got %v", err)
				}
			case "ok-after-states":
				// both planned SDDs are finalized: the FD is complete and refuses new SDDs
				if got := rules(err); got != "fd_not_approved" {
					t.Fatalf("got %q (%v)", got, err)
				}
			default:
				if got := rules(err); got != c.want {
					t.Fatalf("got %q, want %q (%v)", got, c.want, err)
				}
				if w.exists(sdd2Ref.Paths().Dir) {
					t.Error("a refused create left a folder")
				}
			}
		})
	}
}

func TestCreateFDAndIdempotence(t *testing.T) {
	w := newLW(t)
	p1, err := w.createFD(fdInputLC())
	if err != nil {
		t.Fatal(err)
	}
	lcBefore := w.readFile(fdRef.Paths().Lifecycle)
	// lifecycle-first: the creating actor is the author
	if !strings.Contains(string(lcBefore), `"name":"planner"`) || !strings.Contains(string(lcBefore), p1.ContractRevision) {
		t.Errorf("lifecycle: %s", lcBefore)
	}
	// a committed identical pair is returned as it is, even by another actor later
	var p2 *Pair
	err = w.tx(w.s, func(tx *vault.Tx) error {
		var err error
		p2, _, err = CreateFD(context.Background(), tx, w.ev, fdRef, mustJSONSilent(fdInputLC()), testRationale, actorB, at(30))
		return err
	})
	if err != nil || p2.ContractRevision != p1.ContractRevision || string(w.readFile(fdRef.Paths().Lifecycle)) != string(lcBefore) {
		t.Errorf("idempotent create: %v", err)
	}
	// different input is a conflict
	err = w.tx(w.s, func(tx *vault.Tx) error {
		_, _, err := CreateFD(context.Background(), tx, w.ev, fdRef, mustJSONSilent(tweakGoal(fdInputLC(), "other")), testRationale, actorA, t0)
		return err
	})
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("different input: %v", err)
	}
	// wrong kinds and a mismatching id
	err = w.tx(w.s, func(tx *vault.Tx) error {
		_, _, err := CreateFD(context.Background(), tx, w.ev, sddRef, mustJSONSilent(fdInputLC()), testRationale, actorA, t0)
		return err
	})
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("kind: %v", err)
	}
	err = w.tx(w.s, func(tx *vault.Tx) error {
		_, _, err := CreateSDD(context.Background(), tx, w.ev, fdRef, mustJSONSilent(sdd1Input()), testRationale, actorA, t0)
		return err
	})
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("kind: %v", err)
	}
	// a committed pair whose lifecycle was removed: Transition refuses, Repair does not create it
	w.remove(fdRef.Paths().Lifecycle)
	_, _, err = w.transOn(w.s, fdRef, StatusApproved, actorB, "", reviewerGate, at(1), hex64('1'))
	if !errHasRule(err, "lifecycle_missing") {
		t.Errorf("Transition: %v", err)
	}
	rep := w.repair(w.s, fdRef)
	if rep.Outcome != OutcomeBlocked || w.exists(fdRef.Paths().Lifecycle) {
		t.Errorf("Repair: %+v", rep)
	}
	// Update refuses lifecycle_missing too (N-R12)
	_, err = w.updateAs(w.s, fdRef, tweakGoal(fdInputLC(), "x"), nil, p1.ContractRevision, p1.MarkdownRevision, actorA, at(2))
	if !errHasRule(err, "lifecycle_missing") {
		t.Errorf("Update: %v", err)
	}
	// ... and Revalidate
	err = w.tx(w.s, func(tx *vault.Tx) error {
		_, err := Revalidate(context.Background(), tx, w.v, fdRef, p1.ContractRevision, actorB, at(3), w.d)
		return err
	})
	if !errHasRule(err, "lifecycle_missing") {
		t.Errorf("Revalidate: %v", err)
	}
	// Create of the same pair reports lifecycle_missing as well (002A Noop rule)
	err = w.tx(w.s, func(tx *vault.Tx) error {
		_, _, err := CreateFD(context.Background(), tx, w.ev, fdRef, mustJSONSilent(fdInputLC()), testRationale, actorA, t0)
		return err
	})
	if !errHasRule(err, "lifecycle_missing") {
		t.Errorf("Create: %v", err)
	}
}

func TestUpdateRules(t *testing.T) {
	t.Run("refused for finalized, cancelled, terminal FD, archived", func(t *testing.T) {
		type tc struct {
			name  string
			ref   Ref
			in    func() obj
			setup func(w *lw)
			want  string
		}
		cases := []tc{
			{"finalized SDD", sdd1, sdd1Input, func(w *lw) { w.d.finalized["FD-3fa2/SDD-001"] = true }, "sdd_finalized"},
			{"cancelled SDD", sdd1, sdd1Input, func(w *lw) { w.must(w.trans(sdd1, StatusCancelled, actorA, "x", nil, at(1))) }, "terminal_state"},
			{"archived SDD", sdd1, sdd1Input, func(w *lw) { w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('1'), StatusCancelled} }, "terminal_state"},
			{"rejected FD", fdRef, fdInputLC, func(w *lw) { w.must(w.trans(fdRef, StatusRejected, actorB, "x", nil, at(1))) }, "terminal_state"},
			{"abandoned FD", fdRef, fdInputLC, func(w *lw) { w.must(w.trans(fdRef, StatusAbandoned, actorB, "x", nil, at(1))) }, "terminal_state"},
			{"closed FD", fdRef, fdInputLC, func(w *lw) {
				w.d.finalized["FD-3fa2/SDD-001"] = true
				w.d.finalized["FD-3fa2/SDD-002"] = true
				w.must(w.trans(fdRef, StatusClosed, actorB, "", nil, at(1)))
			}, "terminal_state"},
			{"archived FD", fdRef, fdInputLC, func(w *lw) { w.d.archived["fd:FD-3fa2"] = archItem{hex64('1'), StatusClosed} }, "terminal_state"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				w := newLW(t)
				w.world()
				c.setup(w)
				p := w.load(c.ref)
				_, err := w.updateAs(w.s, c.ref, tweakGoal(c.in(), "new goal"), nil, p.ContractRevision, p.MarkdownRevision, actorA, at(20))
				if got := rules(err); got != c.want {
					t.Fatalf("got %q, want %q (%v)", got, c.want, err)
				}
				if w.load(c.ref).ContractRevision != p.ContractRevision {
					t.Error("a refused update wrote")
				}
			})
		}
	})
	t.Run("revisions", func(t *testing.T) {
		w := newLW(t)
		w.world()
		p := w.load(sdd1)
		in := tweakGoal(sdd1Input(), "g2")
		for name, c := range map[string]struct {
			rev, md string
			code    vault.ErrorCode
		}{
			"stale json":     {hex64('0'), p.MarkdownRevision, vault.CodeConflict},
			"stale markdown": {p.ContractRevision, hex64('0'), vault.CodeConflict},
			"empty json":     {"", p.MarkdownRevision, vault.CodeInvalidInput},
			"absent md":      {p.ContractRevision, "absent", vault.CodeInvalidInput},
		} {
			if _, err := w.updateAs(w.s, sdd1, in, nil, c.rev, c.md, actorA, at(1)); vault.CodeOf(err) != c.code {
				t.Errorf("%s: %v", name, err)
			}
		}
		if _, err := w.updateAs(w.s, sdd1, in, nil, p.ContractRevision, p.MarkdownRevision, actorA, at(1)); err != nil {
			t.Fatal(err)
		}
		if w.load(sdd1).SDD.Goal != "g2" {
			t.Error("the update did not apply")
		}
	})
	t.Run("a hand-edited Markdown is acknowledged with its revision and a rationale", func(t *testing.T) {
		w := newLW(t)
		w.world()
		p := w.load(sdd1)
		w.writeFile(p.Paths.Markdown, string(p.Markdown)+"\nA hand-written note.\n")
		edited := w.load(sdd1)
		if findRule(edited.Issues, "pair_unbound") == nil {
			t.Fatal("expected pair_unbound")
		}
		_, err := w.updateAs(w.s, sdd1, sdd1Input(), nil, p.ContractRevision, edited.MarkdownRevision, actorA, at(1))
		if !errHasRule(err, "rationale_required") {
			t.Fatalf("without a rationale: %v", err)
		}
		if _, err = w.updateAs(w.s, sdd1, sdd1Input(), strp2("Replacement rationale."), p.ContractRevision, p.MarkdownRevision, actorA, at(1)); vault.CodeOf(err) != vault.CodeConflict {
			t.Fatalf("with the old Markdown revision: %v", err)
		}
		if _, err = w.updateAs(w.s, sdd1, sdd1Input(), strp2("Replacement rationale."), p.ContractRevision, edited.MarkdownRevision, actorA, at(1)); err != nil {
			t.Fatalf("acknowledged: %v", err)
		}
		if got := w.load(sdd1); HasErrors(got.Issues) || !strings.Contains(string(got.Markdown), "Replacement rationale.") {
			t.Errorf("after: %+v", got.Issues)
		}
	})
	t.Run("an update after acceptance returns the derived status to in-progress", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.readySDD(sdd1)
		p := w.load(sdd1)
		w.d.attempts["FD-3fa2/SDD-001"] = true
		w.d.accepted["FD-3fa2/SDD-001"] = p.ContractRevision
		lc := w.lifecycle(sdd1)
		if st, _ := EffectiveSDD(lc, p.ContractRevision, "FD-3fa2", "SDD-001", w.d); st.Value != StatusAccepted {
			t.Fatalf("before: %+v", st)
		}
		np, err := w.update(sdd1, tweakGoal(sdd1Input(), "after acceptance"), actorA, at(10))
		if err != nil {
			t.Fatal(err)
		}
		st, _ := EffectiveSDD(w.lifecycle(sdd1), np.ContractRevision, "FD-3fa2", "SDD-001", w.d)
		if st.Value != StatusInProgress || len(st.Flags) != 1 || st.Flags[0] != FlagApprovalStale {
			t.Errorf("after: %+v", st)
		}
	})
	t.Run("an FD update cannot drop a planned id that has an SDD", func(t *testing.T) {
		w := newLW(t)
		if _, err := w.createFD(fdInputLC()); err != nil {
			t.Fatal(err)
		}
		w.approveFD()
		if _, err := w.createSDD(sdd1Input()); err != nil {
			t.Fatal(err)
		}
		in := fdInputLC()
		in["planned_sdds"] = list(obj{"id": "SDD-002", "title": "CLI"})
		if _, err := w.update(fdRef, in, actorA, at(1)); !errHasRule(err, "planned_sdd_removed") {
			t.Errorf("on disk: %v", err)
		}
		in["planned_sdds"] = list(obj{"id": "SDD-001", "title": "Storage"})
		if _, err := w.update(fdRef, in, actorA, at(1)); err != nil {
			t.Errorf("dropping an id without an SDD: %v", err)
		}
		in["planned_sdds"] = list()
		w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('1'), StatusFinalized}
		w.remove(sdd1.Paths().Lifecycle)
		w.remove(sdd1.Paths().JSON)
		w.remove(sdd1.Paths().Markdown)
		w.remove(sdd1.Paths().Dir)
		if _, err := w.update(fdRef, in, actorA, at(2)); !errHasRule(err, "planned_sdd_removed") {
			t.Errorf("archived: %v", err)
		}
	})
}

func TestO4ExistingReadySDDAfterAnFDEdit(t *testing.T) {
	w := newLW(t)
	w.world()
	w.readySDD(sdd1)
	if _, err := w.update(fdRef, tweakGoal(fdInputLC(), "edit"), actorA, at(10)); err != nil {
		t.Fatal(err)
	}
	if lc := w.lifecycle(sdd1); lc.Status != StatusReady {
		t.Errorf("stored status changed: %+v", lc)
	}
	// Transition does not recheck the FD for transitions outside the ready row
	if _, _, err := w.trans(sdd1, StatusPlanned, actorA, "", nil, at(11)); err != nil {
		t.Errorf("ready -> planned: %v", err)
	}
	w.readySDD2(sdd1)
}

func (w *lw) readySDD2(ref Ref) {
	// ready needs an approved parent: now refused
	_, _, err := w.trans(ref, StatusReady, actorA, "", nil, at(12))
	if !errHasRule(err, "fd_approval_stale") {
		w.t.Errorf("ready with a stale FD approval: %v", err)
	}
}

// ---- recovery order, by outcome ----

func TestRecoveryOrderUpdate(t *testing.T) {
	rows := []struct {
		point   string
		forward bool
	}{
		{"create.after_link", false},
		{"replace.after_rename", true},
		{"rename_replace.before_rename", true},
		{"rename_replace.after_rename", true},
	}
	for _, ref := range []Ref{fdRef, sddRef} {
		for _, row := range rows {
			t.Run(string(ref.Kind)+"/"+row.point, func(t *testing.T) {
				w := newLW(t)
				w.world()
				base := sdd1Input
				if ref.Kind == vault.DocFD {
					base = fdInputLC
				}
				seen := w.load(ref) // the revision the user saw before the crash
				in := tweakGoal(base(), "goal after the update")
				_, err := w.updateAs(w.reopenHooked(w.hookAt(row.point, 0)), ref, in, nil, seen.ContractRevision, seen.MarkdownRevision, actorA, at(20))
				if !errors.Is(err, errHook) {
					t.Fatalf("crash not injected: %v", err)
				}
				store2 := w.reopen()
				_, err = w.updateAs(store2, ref, tweakGoal(base(), "goal of the retry"), nil, seen.ContractRevision, seen.MarkdownRevision, actorA, at(21))
				after := w.load(ref)
				goal := func(p *Pair) string {
					if p.FD != nil {
						return p.FD.Goal
					}
					return p.SDD.Goal
				}
				if row.forward {
					if vault.CodeOf(err) != vault.CodeConflict {
						t.Fatalf("rolled forward: want conflict, got %v", err)
					}
					if goal(after) != "goal after the update" || after.ContractRevision == seen.ContractRevision {
						t.Errorf("the rolled-forward JSON was overwritten: %q", goal(after))
					}
				} else {
					if err != nil || goal(after) != "goal of the retry" {
						t.Fatalf("rolled back: want success, got %v (%q)", err, goal(after))
					}
				}
				if HasErrors(after.Issues) || after.Pending {
					t.Errorf("final state: %+v pending=%v", after.Issues, after.Pending)
				}
			})
		}
	}
}

func (w *lw) reopenHooked(h vault.FaultHook) *vault.Store { return w.env.reopen().WithFaultHook(h) }

func TestRecoveryOrderTransition(t *testing.T) {
	for _, point := range []string{"replace.after_rename"} {
		w := newLW(t)
		w.world()
		rev := w.lcRev(sdd1)
		_, _, err := w.transOn(w.reopenHooked(w.hookAt(point, 0)), sdd1, StatusReady, actorA, "", nil, at(5), rev)
		if !errors.Is(err, errHook) {
			t.Fatalf("crash not injected: %v", err)
		}
		if w.lifecycle(sdd1).Status != StatusReady {
			t.Fatal("the replace did not land")
		}
		// the user retries with the revision seen before the crash: conflict, no overwrite
		_, _, err = w.transOn(w.reopen(), sdd1, StatusCancelled, actorA, "x", nil, at(6), rev)
		if vault.CodeOf(err) != vault.CodeConflict || w.lifecycle(sdd1).Status != StatusReady {
			t.Errorf("retry with the old revision: %v", err)
		}
		// with the fresh revision the same request is a no-change
		_, _, err = w.transOn(w.reopen(), sdd1, StatusReady, actorA, "", nil, at(6), w.lcRev(sdd1))
		if !errHasRule(err, "no_change") {
			t.Errorf("retry with the new revision: %v", err)
		}
	}
}

func TestRecoveryOrderTransitionRecoversThePair(t *testing.T) {
	// an interrupted contract update leaves a pending Markdown: Transition recovers first
	w := newLW(t)
	w.world()
	seen := w.load(sdd1)
	_, err := w.updateAs(w.reopenHooked(w.hookAt("replace.after_rename", 0)), sdd1, tweakGoal(sdd1Input(), "g2"), nil, seen.ContractRevision, seen.MarkdownRevision, actorA, at(1))
	if !errors.Is(err, errHook) {
		t.Fatal(err)
	}
	if !w.exists(sdd1.Paths().Pending) {
		t.Fatal("setup: no pending file")
	}
	lc, _, err := w.transOn(w.reopen(), sdd1, StatusReady, actorA, "", nil, at(5), w.lcRev(sdd1))
	if err != nil {
		t.Fatalf("transition after an interrupted update: %v", err)
	}
	p := w.load(sdd1)
	if p.Pending || p.SDD.Goal != "g2" || lc.ContractRevision != p.ContractRevision {
		t.Errorf("pending=%v goal=%s binding=%s rev=%s", p.Pending, p.SDD.Goal, lc.ContractRevision, p.ContractRevision)
	}
}

func TestRecoveryOrderCreateSDDRecoversTheParent(t *testing.T) {
	for _, forward := range []bool{false, true} {
		w := newLW(t)
		if _, err := w.createFD(fdInputLC()); err != nil {
			t.Fatal(err)
		}
		w.approveFD()
		seen := w.load(fdRef)
		point := "create.after_link"
		if forward {
			point = "replace.after_rename"
		}
		_, err := w.updateAs(w.reopenHooked(w.hookAt(point, 0)), fdRef, tweakGoal(fdInputLC(), "edited"), nil, seen.ContractRevision, seen.MarkdownRevision, actorA, at(20))
		if !errors.Is(err, errHook) {
			t.Fatal(err)
		}
		_, err = w.createSDDOn(w.reopen(), sdd1Input(), actorA, at(21))
		if forward {
			// rolled forward: the FD changed, its approval is stale; never a pending-parent error
			if got := rules(err); got != "fd_approval_stale" {
				t.Errorf("rolled forward parent: %q (%v)", got, err)
			}
		} else if err != nil {
			t.Errorf("rolled back parent: %v", err)
		}
		if w.load(fdRef).Pending {
			t.Error("the parent is still pending")
		}
	}
}

func TestRevalidateRecoversThePendingParent(t *testing.T) {
	w := newLW(t)
	w.world()
	seen := w.load(fdRef)
	_, err := w.updateAs(w.reopenHooked(w.hookAt("replace.after_rename", 0)), fdRef, tweakGoal(fdInputLC(), "edited"), nil, seen.ContractRevision, seen.MarkdownRevision, actorA, at(20))
	if !errors.Is(err, errHook) {
		t.Fatal(err)
	}
	sp := w.load(sdd1)
	err = w.tx(w.reopen(), func(tx *vault.Tx) error {
		_, err := Revalidate(context.Background(), tx, w.v, sdd1, sp.ContractRevision, actorB, at(21), w.d)
		return err
	})
	if err != nil {
		t.Fatalf("Revalidate with a pending parent: %v", err)
	}
	if w.load(fdRef).Pending {
		t.Error("the parent was not recovered")
	}
}

func TestCreateCrashRetry(t *testing.T) {
	for _, ref := range []Ref{fdRef, sddRef} {
		mk := func(t *testing.T) *lw {
			w := newLW(t)
			if ref.Kind == vault.DocSDD {
				if _, err := w.createFD(fdInputLC()); err != nil {
					t.Fatal(err)
				}
				w.approveFD()
			}
			return w
		}
		create := func(w *lw, store *vault.Store, actor Actor, minutes int) error {
			return w.tx(store, func(tx *vault.Tx) error {
				var err error
				if ref.Kind == vault.DocFD {
					_, _, err = CreateFD(context.Background(), tx, w.ev, ref, mustJSONSilent(fdInputLC()), testRationale, actor, at(minutes))
				} else {
					_, _, err = CreateSDD(context.Background(), tx, w.ev, ref, mustJSONSilent(sdd1Input()), testRationale, actor, at(minutes))
				}
				return err
			})
		}
		// the uninterrupted run, with the hit count
		rw := mk(t)
		count := 0
		if err := create(rw, rw.reopenHooked(func(string) error { count++; return nil }), actorA, 10); err != nil {
			t.Fatal(err)
		}
		refTree := rw.snapshot(ref.Paths().Dir)
		for hit := 0; hit < count; hit++ {
			t.Run(string(ref.Kind)+"/hit"+itoa(hit), func(t *testing.T) {
				w := mk(t)
				n := 0
				err := create(w, w.reopenHooked(func(string) error {
					defer func() { n++ }()
					if n == hit {
						return errHook
					}
					return nil
				}), actorA, 10)
				if !errors.Is(err, errHook) {
					t.Fatalf("crash not injected: %v", err)
				}
				state := w.stateLetters(ref)
				if err := create(w, w.reopen(), actorB, 40); err != nil {
					t.Fatalf("retry: %v", err)
				}
				final := w.snapshot(ref.Paths().Dir)
				if strings.Contains(state, "J") {
					// the commit marker was written: roll forward keeps the first author and time
					if d := sameSnap(final, refTree); d != "" {
						t.Errorf("rolled-forward tree differs: %s", d)
					}
				} else {
					if d := sameSnap(normalizeLifecycle(t, final), normalizeLifecycle(t, refTree)); d != "" {
						t.Errorf("rewritten tree differs beyond history[0].at and actor: %s", d)
					}
					if !strings.Contains(final[ref.Paths().Lifecycle], `"name":"coordinator"`) {
						t.Error("a rewritten create records the retrying actor")
					}
				}
				if got := w.load(ref); len(got.Issues) != 0 {
					t.Errorf("final state invalid: %+v", got.Issues)
				}
			})
		}
	}
}

// ---- concurrency ----

func TestConcurrentOperations(t *testing.T) {
	race := func(t *testing.T, fns ...func() error) []error {
		var wg sync.WaitGroup
		out := make([]error, len(fns))
		for i := range fns {
			wg.Add(1)
			go func() { defer wg.Done(); out[i] = fns[i]() }()
		}
		wg.Wait()
		return out
	}
	conflicts := func(errs []error) (ok, conflict int) {
		for _, e := range errs {
			switch {
			case e == nil:
				ok++
			case vault.CodeOf(e) == vault.CodeConflict:
				conflict++
			default:
				t.Errorf("unexpected error %v", e)
			}
		}
		return
	}
	t.Run("two Updates on one pair", func(t *testing.T) {
		w := newLW(t)
		w.world()
		p := w.load(sdd1)
		s1, s2 := w.reopen(), w.reopen()
		errs := race(t,
			func() error {
				_, err := w.updateAs(s1, sdd1, tweakGoal(sdd1Input(), "A"), nil, p.ContractRevision, p.MarkdownRevision, actorA, at(30))
				return err
			},
			func() error {
				_, err := w.updateAs(s2, sdd1, tweakGoal(sdd1Input(), "B"), nil, p.ContractRevision, p.MarkdownRevision, actorB, at(30))
				return err
			})
		if ok, c := conflicts(errs); ok != 1 || c != 1 {
			t.Errorf("ok=%d conflict=%d (%v)", ok, c, errs)
		}
		if got := w.load(sdd1); HasErrors(got.Issues) {
			t.Errorf("issues %+v", got.Issues)
		}
	})
	t.Run("two Transitions on one lifecycle", func(t *testing.T) {
		w := newLW(t)
		w.world()
		rev := w.lcRev(sdd1)
		s1, s2 := w.reopen(), w.reopen()
		errs := race(t,
			func() error {
				_, _, err := w.transOn(s1, sdd1, StatusReady, actorA, "", nil, at(30), rev)
				return err
			},
			func() error {
				_, _, err := w.transOn(s2, sdd1, StatusCancelled, actorB, "x", nil, at(30), rev)
				return err
			})
		if ok, c := conflicts(errs); ok != 1 || c != 1 {
			t.Errorf("ok=%d conflict=%d (%v)", ok, c, errs)
		}
		if lc := w.lifecycle(sdd1); len(lc.History) != 2 {
			t.Errorf("history %+v", lc.History)
		}
	})
	t.Run("Update racing Transition: the binding is the revision current at the write", func(t *testing.T) {
		for i := 0; i < 4; i++ {
			w := newLW(t)
			w.world()
			p := w.load(sdd1)
			rev := w.lcRev(sdd1)
			s1, s2 := w.reopen(), w.reopen()
			errs := race(t,
				func() error {
					_, err := w.updateAs(s1, sdd1, tweakGoal(sdd1Input(), "raced"), nil, p.ContractRevision, p.MarkdownRevision, actorA, at(30))
					return err
				},
				func() error {
					_, _, err := w.transOn(s2, sdd1, StatusReady, actorA, "", nil, at(30), rev)
					return err
				})
			if ok, c := conflicts(errs); ok != 2 || c != 0 {
				t.Fatalf("different files: both must win: %v", errs)
			}
			after := w.load(sdd1)
			lc := w.lifecycle(sdd1)
			last := lc.History[len(lc.History)-1]
			if lc.ContractRevision != last.ContractRevision || (lc.ContractRevision != p.ContractRevision && lc.ContractRevision != after.ContractRevision) {
				t.Errorf("binding %s, entry %s, before %s, after %s", lc.ContractRevision, last.ContractRevision, p.ContractRevision, after.ContractRevision)
			}
		}
	})
}

func TestOpsRejectZeroNow(t *testing.T) {
	w := newLW(t)
	ctx := context.Background()
	check := func(t *testing.T, err error) {
		t.Helper()
		if vault.CodeOf(err) != vault.CodeInvalidInput || !strings.Contains(err.Error(), "now is required") {
			t.Errorf("want invalid_input now is required, got %v", err)
		}
	}
	t.Run("CreateFD", func(t *testing.T) {
		err := w.tx(w.s, func(tx *vault.Tx) error {
			_, _, err := CreateFD(ctx, tx, w.ev, fdRef, mustJSONSilent(fdInputLC()), testRationale, actorA, time.Time{})
			return err
		})
		check(t, err)
		if p := w.load(fdRef); p.JSON != nil {
			t.Error("a refused create wrote the pair")
		}
	})
	if _, err := w.createFD(fdInputLC()); err != nil {
		t.Fatal(err)
	}
	w.approveFD()
	t.Run("CreateSDD", func(t *testing.T) {
		err := w.tx(w.s, func(tx *vault.Tx) error {
			_, _, err := CreateSDD(ctx, tx, w.ev, sdd1, mustJSONSilent(sdd1Input()), testRationale, actorA, time.Time{})
			return err
		})
		check(t, err)
	})
	if _, err := w.createSDD(sdd1Input()); err != nil {
		t.Fatal(err)
	}
	t.Run("Update", func(t *testing.T) {
		_, err := w.update(sdd1, tweakGoal(sdd1Input(), "another goal"), actorA, time.Time{})
		check(t, err)
	})
}
