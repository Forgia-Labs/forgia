package contract

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

var (
	sdd1 = sddRef
	sdd2 = sdd2Ref
)

type transCase struct {
	name string
	row  string // transition table row
	run  func(w *lw) error
	want string // sorted unique rule IDs of the PreconditionError, or "ok", or "code:<vault code>"
}

func tr(w *lw, ref Ref, to string, actor Actor, reason string, rv *Reviewer, minutes int) error {
	_, _, err := w.trans(ref, to, actor, reason, rv, at(minutes))
	return err
}

const (
	rowReady    = "SDD planned->ready"
	rowUnready  = "SDD ready->planned"
	rowCancel   = "SDD ->cancelled"
	rowApprove  = "FD planned->approved"
	rowClose    = "FD approved->closed"
	rowReject   = "FD ->rejected/abandoned"
	rowTerminal = "terminal and no change"
)

func transitionCases() []transCase {
	fdNarrow := func() obj {
		return fdIn([]string{"internal/tasks/**"}, []string{"internal/tasks/testdata/golden/**"})
	}
	_ = fdNarrow
	return []transCase{
		// SDD planned -> ready
		{"ready ok", rowReady, func(w *lw) error { return tr(w, sdd1, StatusReady, actorA, "", nil, 5) }, "ok"},
		{"ready ok with attempts present on a planned stale binding", rowReady, func(w *lw) error {
			w.readySDD(sdd1)
			w.d.attempts["FD-3fa2/SDD-001"] = true
			if _, err := w.update(sdd1, tweakGoal(sdd1Input(), "changed"), actorA, at(6)); err != nil {
				return err
			}
			return tr(w, sdd1, StatusReady, actorA, "", nil, 7) // ready -> ready with a stale binding
		}, "ok"},
		{"ready refused: SDD stale (constitution changed)", rowReady, func(w *lw) error {
			w.writeFile(constitution, "changed\n")
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "fd_stale,pin_stale"},
		{"ready refused: widening after the FD narrowed", rowReady, func(w *lw) error {
			if _, err := w.update(fdRef, fdIn([]string{"internal/other/**"}, []string{"internal/tasks/testdata/golden/**"}), actorA, at(1)); err != nil {
				return err
			}
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "fd_approval_stale,permission_widening,pin_stale"},
		{"ready refused: FD approval stale", rowReady, func(w *lw) error {
			if _, err := w.update(fdRef, tweakGoal(fdInputLC(), "changed"), actorA, at(1)); err != nil {
				return err
			}
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "fd_approval_stale"},
		{"ready refused: FD rejected", rowReady, func(w *lw) error {
			if err := tr(w, fdRef, StatusRejected, actorB, "no", nil, 1); err != nil {
				return err
			}
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "fd_not_approved"},
		{"ready refused: FD complete takes no new work", rowReady, func(w *lw) error {
			w.d.finalized["FD-3fa2/SDD-002"] = true
			w.must(w.trans(sdd1, StatusCancelled, actorA, "dropped", nil, at(2)))
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "terminal_state"},
		{"ready refused: dependency missing", rowReady, func(w *lw) error {
			in := sdd1Input()
			in["dependencies"] = list(obj{"sdd": "SDD-009", "requires": "finalized"})
			if _, err := w.update(sdd1, in, actorA, at(1)); err != nil {
				return err
			}
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "dependency_unresolved"},
		{"ready ok: dependency not finalized or cancelled does not block", rowReady, func(w *lw) error {
			in := sdd1Input()
			in["dependencies"] = list(obj{"sdd": "SDD-002", "requires": "finalized"})
			if _, err := w.update(sdd1, in, actorA, at(1)); err != nil {
				return err
			}
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "ok"},
		{"ready refused: SDD finalized", rowReady, func(w *lw) error {
			w.d.finalized["FD-3fa2/SDD-001"] = true
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "sdd_finalized"},
		{"ready refused: SDD archived", rowReady, func(w *lw) error {
			w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('9'), StatusClosed}
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "sdd_archived"},
		{"ready refused: already ready and bound", rowReady, func(w *lw) error {
			w.readySDD(sdd1)
			return tr(w, sdd1, StatusReady, actorA, "", nil, 6)
		}, "no_change"},
		{"ready refused: invalid pair (Markdown unbound)", rowReady, func(w *lw) error {
			w.writeFile(sdd1.Paths().Markdown, string(w.readFile(sdd1.Paths().Markdown))+"\nhand edit\n")
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "pair_block_unknown,pair_unbound"},
		{"ready: a Derived failure is an error, not a guess", rowReady, func(w *lw) error {
			w.d.fail["AttemptsPresent"] = errDerived
			return tr(w, sdd1, StatusReady, actorA, "", nil, 5)
		}, "code:derived"},
		// SDD ready -> planned
		{"unready ok", rowUnready, func(w *lw) error {
			w.readySDD(sdd1)
			return tr(w, sdd1, StatusPlanned, actorA, "", nil, 6)
		}, "ok"},
		{"unready refused: attempts present", rowUnready, func(w *lw) error {
			w.readySDD(sdd1)
			w.d.attempts["FD-3fa2/SDD-001"] = true
			return tr(w, sdd1, StatusPlanned, actorA, "", nil, 6)
		}, "attempts_present"},
		{"planned -> planned is no change", rowUnready, func(w *lw) error { return tr(w, sdd1, StatusPlanned, actorA, "", nil, 6) }, "no_change"},
		// SDD -> cancelled
		{"cancel from planned ok", rowCancel, func(w *lw) error { return tr(w, sdd1, StatusCancelled, actorA, "not needed", nil, 5) }, "ok"},
		{"cancel from ready ok, decided attempts allowed", rowCancel, func(w *lw) error {
			w.readySDD(sdd1)
			w.d.attempts["FD-3fa2/SDD-001"] = true
			return tr(w, sdd1, StatusCancelled, actorA, "not needed", nil, 6)
		}, "ok"},
		{"cancel refused: finalized", rowCancel, func(w *lw) error {
			w.d.finalized["FD-3fa2/SDD-001"] = true
			return tr(w, sdd1, StatusCancelled, actorA, "x", nil, 6)
		}, "sdd_finalized"},
		{"cancel refused: archived finalized", rowCancel, func(w *lw) error {
			w.d.archived["sdd:FD-3fa2/SDD-001"] = archItem{hex64('9'), StatusFinalized}
			return tr(w, sdd1, StatusCancelled, actorA, "x", nil, 6)
		}, "sdd_finalized"},
		{"cancel refused: undecided attempt", rowCancel, func(w *lw) error {
			w.d.undecided["FD-3fa2/SDD-001"] = true
			return tr(w, sdd1, StatusCancelled, actorA, "x", nil, 6)
		}, "attempt_undecided"},
		{"cancel refused: no reason", rowCancel, func(w *lw) error { return tr(w, sdd1, StatusCancelled, actorA, "", nil, 6) }, "reason_required"},
		{"cancel refused: blank reason", rowCancel, func(w *lw) error { return tr(w, sdd1, StatusCancelled, actorA, " \n\t", nil, 6) }, "reason_required"},
		{"cancel refused: reason too long", rowCancel, func(w *lw) error {
			return tr(w, sdd1, StatusCancelled, actorA, strings.Repeat("r", MaxReasonBytes+1), nil, 6)
		}, "reason_too_long"},
		{"cancel ok: reason at the limit", rowCancel, func(w *lw) error {
			return tr(w, sdd1, StatusCancelled, actorA, strings.Repeat("r", MaxReasonBytes), nil, 6)
		}, "ok"},
		// FD planned -> approved
		{"approve ok", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, actorB, "", reviewerGate, 1)
		}, "ok"},
		{"approve again after a contract change rebinds", rowApprove, func(w *lw) error {
			if _, err := w.update(fdRef, tweakGoal(fdInputLC(), "changed"), actorA, at(1)); err != nil {
				return err
			}
			return tr(w, fdRef, StatusApproved, actorB, "", reviewerGate, 2)
		}, "ok"},
		{"approve ok: case differs from the author", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, Actor{Kind: "human", Name: "Planner"}, "", &Reviewer{Actor: Actor{Kind: "agent", Name: "PLANNER"}}, 1)
		}, "ok"},
		{"approve ok with a review reference", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, actorB, "", &Reviewer{Actor: Actor{Kind: "agent", Name: "gate1"},
				Ref: &ReviewerRef{Path: ".forgia/reviews/r1.md", SHA256: hex64('5')}}, 1)
		}, "ok"},
		{"approve refused: stale pair", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			w.writeFile(constitution, "changed\n")
			return tr(w, fdRef, StatusApproved, actorB, "", reviewerGate, 1)
		}, "pin_stale"},
		{"approve refused: no reviewer", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, actorB, "", nil, 1)
		}, "reviewer_required"},
		{"approve refused: invalid reviewer actor", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, actorB, "", &Reviewer{Actor: Actor{Kind: "agent"}}, 1)
		}, "reviewer_invalid"},
		{"approve refused: invalid review reference", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, actorB, "", &Reviewer{Actor: Actor{Kind: "agent", Name: "g"}, Ref: &ReviewerRef{Path: "p", SHA256: "zz"}}, 1)
		}, "reviewer_invalid"},
		{"approve refused: actor is the author", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, actorA, "", reviewerGate, 1)
		}, "approval_not_distinct"},
		{"approve refused: reviewer is the author", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusApproved, actorB, "", &Reviewer{Actor: actorA}, 1)
		}, "approval_not_distinct"},
		{"approve refused: already approved and bound", rowApprove, func(w *lw) error {
			return tr(w, fdRef, StatusApproved, actorB, "", reviewerGate, 1)
		}, "no_change"},
		{"approve refused: first history entry is not null -> planned", rowApprove, func(w *lw) error {
			w.mustFDPlanned()
			w.setLifecycleText(fdRef, `"from":null`, `"from":"planned"`)
			return tr(w, fdRef, StatusApproved, actorB, "", reviewerGate, 1)
		}, "author_unknown,lifecycle_corrupt"},
		// FD approved -> closed
		{"close ok when complete", rowClose, func(w *lw) error {
			w.d.finalized["FD-3fa2/SDD-001"] = true
			w.must(w.trans(sdd2, StatusCancelled, actorA, "unneeded", nil, at(2)))
			return tr(w, fdRef, StatusClosed, actorB, "", nil, 3)
		}, "ok"},
		{"close refused: not complete", rowClose, func(w *lw) error { return tr(w, fdRef, StatusClosed, actorB, "", nil, 3) }, "fd_not_complete"},
		{"close refused: all cancelled", rowClose, func(w *lw) error {
			w.must(w.trans(sdd1, StatusCancelled, actorA, "a", nil, at(2)))
			w.must(w.trans(sdd2, StatusCancelled, actorA, "b", nil, at(3)))
			return tr(w, fdRef, StatusClosed, actorB, "", nil, 4)
		}, "fd_not_complete"},
		{"close refused: stale approval", rowClose, func(w *lw) error {
			w.d.finalized["FD-3fa2/SDD-001"] = true
			w.d.finalized["FD-3fa2/SDD-002"] = true
			if _, err := w.update(fdRef, tweakGoal(fdInputLC(), "changed"), actorA, at(1)); err != nil {
				return err
			}
			return tr(w, fdRef, StatusClosed, actorB, "", nil, 3)
		}, "fd_approval_stale,fd_not_complete"},
		{"close refused: from planned", rowClose, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusClosed, actorB, "", nil, 3)
		}, "transition_invalid"},
		// FD -> rejected / abandoned
		{"reject from planned ok", rowReject, func(w *lw) error {
			w.mustFDPlanned()
			return tr(w, fdRef, StatusRejected, actorB, "superseded", nil, 1)
		}, "ok"},
		{"abandon from approved ok", rowReject, func(w *lw) error { return tr(w, fdRef, StatusAbandoned, actorB, "dropped", nil, 1) }, "ok"},
		{"reject refused: finalized SDD", rowReject, func(w *lw) error {
			w.d.finalized["FD-3fa2/SDD-001"] = true
			return tr(w, fdRef, StatusRejected, actorB, "x", nil, 1)
		}, "sdd_finalized"},
		{"abandon refused: archived finalized SDD", rowReject, func(w *lw) error {
			w.remove(sdd2.Paths().Lifecycle)
			w.remove(sdd2.Paths().JSON)
			w.remove(sdd2.Paths().Markdown)
			w.remove(sdd2.Paths().Dir)
			w.d.archived["sdd:FD-3fa2/SDD-002"] = archItem{hex64('6'), StatusFinalized}
			return tr(w, fdRef, StatusAbandoned, actorB, "x", nil, 1)
		}, "sdd_finalized"},
		{"reject refused: undecided attempt", rowReject, func(w *lw) error {
			w.d.undecided["FD-3fa2/SDD-002"] = true
			return tr(w, fdRef, StatusRejected, actorB, "x", nil, 1)
		}, "attempt_undecided"},
		{"reject refused: no reason", rowReject, func(w *lw) error { return tr(w, fdRef, StatusRejected, actorB, "", nil, 1) }, "reason_required"},
		{"reject: a Derived failure is an error", rowReject, func(w *lw) error {
			w.d.fail["UndecidedAttempt"] = errDerived
			return tr(w, fdRef, StatusRejected, actorB, "x", nil, 1)
		}, "code:derived"},
		// terminal states and no change
		{"terminal FD has no outgoing transition", rowTerminal, func(w *lw) error {
			w.must(w.trans(fdRef, StatusRejected, actorB, "x", nil, at(1)))
			return tr(w, fdRef, StatusApproved, actorB, "", reviewerGate, 2)
		}, "terminal_state"},
		{"terminal FD to itself is terminal_state", rowTerminal, func(w *lw) error {
			w.must(w.trans(fdRef, StatusAbandoned, actorB, "x", nil, at(1)))
			return tr(w, fdRef, StatusAbandoned, actorB, "x", nil, 2)
		}, "terminal_state"},
		{"cancelled SDD has no outgoing transition", rowTerminal, func(w *lw) error {
			w.must(w.trans(sdd1, StatusCancelled, actorA, "x", nil, at(1)))
			return tr(w, sdd1, StatusReady, actorA, "", nil, 2)
		}, "terminal_state"},
		{"approved to planned is not a transition", rowTerminal, func(w *lw) error { return tr(w, fdRef, StatusPlanned, actorB, "", nil, 1) }, "transition_invalid"},
		// arguments, revisions, clock
		{"clock regression is refused and names the retry", rowTerminal, func(w *lw) error {
			return tr(w, sdd1, StatusReady, actorA, "", nil, -600)
		}, "clock_regression"},
		{"a zero Now is invalid_input", rowTerminal, func(w *lw) error {
			_, _, err := w.trans(sdd1, StatusReady, actorA, "", nil, time.Time{})
			return err
		}, "code:invalid_input"},
		{"an SDD cannot be approved", rowTerminal, func(w *lw) error { return tr(w, sdd1, StatusApproved, actorA, "", nil, 1) }, "code:invalid_input"},
		{"an FD cannot be ready", rowTerminal, func(w *lw) error { return tr(w, fdRef, StatusReady, actorB, "", nil, 1) }, "code:invalid_input"},
		{"expected revision absent", rowTerminal, func(w *lw) error {
			_, _, err := w.transOn(w.s, sdd1, StatusReady, actorA, "", nil, at(5), "absent")
			return err
		}, "code:invalid_input"},
		{"expected revision empty", rowTerminal, func(w *lw) error {
			_, _, err := w.transOn(w.s, sdd1, StatusReady, actorA, "", nil, at(5), "")
			return err
		}, "code:invalid_input"},
		{"expected revision stale", rowTerminal, func(w *lw) error {
			_, _, err := w.transOn(w.s, sdd1, StatusReady, actorA, "", nil, at(5), hex64('0'))
			return err
		}, "code:conflict"},
		{"an actor with a leading blank is invalid_input", rowTerminal, func(w *lw) error {
			return tr(w, sdd1, StatusReady, Actor{Kind: "agent", Name: " x"}, "", nil, 5)
		}, "code:invalid_input"},
		// lifecycle integrity
		{"lifecycle missing", rowTerminal, func(w *lw) error {
			w.remove(sdd1.Paths().Lifecycle)
			_, _, err := w.transOn(w.s, sdd1, StatusReady, actorA, "", nil, at(5), hex64('1'))
			return err
		}, "lifecycle_missing"},
		{"lifecycle schema violation", rowTerminal, func(w *lw) error {
			w.writeFile(sdd1.Paths().Lifecycle, `{"schema":"forgia.lifecycle/v1"}`+"\n")
			return transOnErr(w, sdd1, StatusReady)
		}, "lifecycle_corrupt"},
		{"history: last entry does not end in the status (SDD ready)", rowTerminal, func(w *lw) error {
			w.setLifecycleText(sdd1, `"status":"planned"`, `"status":"cancelled"`)
			return transOnErr(w, sdd1, StatusReady)
		}, "lifecycle_corrupt"},
		{"history: last entry does not end in the status (SDD cancel)", rowTerminal, func(w *lw) error {
			w.setLifecycleText(sdd1, `"status":"planned"`, `"status":"cancelled"`)
			return transOnErr(w, sdd1, StatusCancelled)
		}, "lifecycle_corrupt"},
		{"history: corrupt FD history refuses approval too", rowTerminal, func(w *lw) error {
			w.setLifecycleText(fdRef, `"status":"approved"`, `"status":"rejected"`)
			return transOnErr(w, fdRef, StatusAbandoned)
		}, "lifecycle_corrupt"},
		{"history: a decreasing time", rowTerminal, func(w *lw) error {
			w.readySDD(sdd1)
			w.setLifecycleText(sdd1, `"at":"2026-12-05T10:00:00Z"`, `"at":"2026-12-05T23:00:00Z"`)
			return transOnErr(w, sdd1, StatusPlanned)
		}, "lifecycle_corrupt"},
		{"history: a reviewer on an SDD entry", rowTerminal, func(w *lw) error {
			w.setLifecycleText(sdd1, `"contract_revision":"`, `"reviewer":{"actor":{"kind":"agent","name":"x"}},"contract_revision":"`)
			return transOnErr(w, sdd1, StatusReady)
		}, "lifecycle_corrupt"},
		{"history: binding differs from the last entry", rowTerminal, func(w *lw) error {
			w.readySDD(sdd1)
			s := string(w.readFile(sdd1.Paths().Lifecycle))
			// the top-level binding is the last "contract_revision" in canonical order? replace its digest
			rev := w.load(sdd1).ContractRevision
			if !strings.HasPrefix(s, `{"contract_revision":"`+rev+`","fd"`) {
				w.t.Fatalf("binding not found in %s", s)
			}
			w.writeFile(sdd1.Paths().Lifecycle, strings.Replace(s, rev, hex64('0'), 1))
			return transOnErr(w, sdd1, StatusPlanned)
		}, "lifecycle_corrupt"},
	}
}

func transOnErr(w *lw, ref Ref, to string) error {
	_, _, err := w.trans(ref, to, actorA, "r", reviewerGate, at(50))
	return err
}

func (w *lw) mustFDPlanned() {
	w.t.Helper()
	// the world approves the FD; tests that need a planned FD start from a fresh one
	w.resetFD()
}

// resetFD recreates the FD and SDD folders: a new vault with a planned FD.
func (w *lw) resetFD() {
	w.t.Helper()
	nw := newLW(w.t)
	if _, err := nw.createFD(fdInputLC()); err != nil {
		w.t.Fatal(err)
	}
	w.env, w.d, w.ev = nw.env, nw.d, nw.ev
}

func TestTransitionTable(t *testing.T) {
	rowsOK, rowsBad := map[string]bool{}, map[string]bool{}
	cases := transitionCases()
	if len(cases) < 40 {
		t.Fatalf("only %d transition cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newLW(t)
			w.world()
			err := c.run(w)
			switch {
			case c.want == "ok":
				rowsOK[c.row] = true
				if err != nil {
					t.Fatalf("got %v", err)
				}
				for _, ref := range []Ref{fdRef, sdd1, sdd2} {
					if !w.exists(ref.Paths().Lifecycle) {
						continue
					}
					b := w.readFile(ref.Paths().Lifecycle)
					if c, err := Canonical(b); err != nil || string(c)+"\n" != string(b) {
						t.Errorf("%s: lifecycle.json is not Canonical + newline", ref)
					}
					if is := w.v.Validate(SchemaLifecycle, b); len(is) != 0 {
						t.Errorf("%s: schema %+v", ref, is)
					}
				}
			case strings.HasPrefix(c.want, "code:"):
				rowsBad[c.row] = true
				code := strings.TrimPrefix(c.want, "code:")
				if code == "derived" {
					if err == nil || !strings.Contains(err.Error(), errDerived.Error()) {
						t.Fatalf("got %v", err)
					}
					return
				}
				if err == nil || string(vault.CodeOf(err)) != code {
					t.Fatalf("got %v (code %s), want %s", err, vault.CodeOf(err), code)
				}
			default:
				rowsBad[c.row] = true
				if got := rules(err); got != c.want {
					t.Fatalf("rules %q, want %q (%v)", got, c.want, err)
				}
			}
		})
	}
	for _, row := range []string{rowReady, rowUnready, rowCancel, rowApprove, rowClose, rowReject, rowTerminal} {
		if !rowsBad[row] || (!rowsOK[row] && row != rowTerminal) {
			t.Errorf("row %q lacks a positive or a negative case (ok=%v bad=%v)", row, rowsOK[row], rowsBad[row])
		}
	}
}

func TestTransitionEntryAndBytes(t *testing.T) {
	w := newLW(t)
	w.world()
	p := w.load(sdd1)
	before := w.readFile(sdd1.Paths().Lifecycle)
	lc, rev, err := w.trans(sdd1, StatusReady, actorB, "", nil, at(5))
	if err != nil {
		t.Fatal(err)
	}
	after := w.readFile(sdd1.Paths().Lifecycle)
	if rev != vault.Revision(after) {
		t.Error("the returned revision is not the stored one")
	}
	c, err := Canonical(after)
	if err != nil || string(c)+"\n" != string(after) {
		t.Errorf("lifecycle.json is not Canonical + newline: %v", err)
	}
	if is := w.v.Validate(SchemaLifecycle, after); len(is) != 0 {
		t.Errorf("schema: %+v", is)
	}
	if lc.Status != StatusReady || lc.ContractRevision != p.ContractRevision || len(lc.History) != 2 {
		t.Errorf("lifecycle %+v", lc)
	}
	e := lc.History[1]
	if e.At != at(5).Format("2006-01-02T15:04:05Z") || *e.From != StatusPlanned || e.To != StatusReady || e.Actor != actorB || e.ContractRevision != p.ContractRevision || e.Reviewer != nil {
		t.Errorf("entry %+v", e)
	}
	// append only: the first entry bytes are unchanged
	oldHist := strings.SplitN(strings.SplitN(string(before), `"history":[`, 2)[1], `],"kind"`, 2)[0]
	if !strings.Contains(string(after), `"history":[`+oldHist+`,{`) {
		t.Error("the old history is not a prefix of the new")
	}
	// binding is cleared by leaving ready
	lc2, _, err := w.trans(sdd1, StatusPlanned, actorB, "", nil, at(6))
	if err != nil || lc2.ContractRevision != "" || strings.Contains(string(w.readFile(sdd1.Paths().Lifecycle)), `"contract_revision":"`+p.ContractRevision+`","history"`) {
		t.Errorf("binding not cleared: %+v %v", lc2, err)
	}
	// an approval records reviewer with reference
	lcf := w.lifecycle(fdRef)
	if lcf.Status != StatusApproved || lcf.History[1].Reviewer == nil || lcf.History[1].Reviewer.Actor.Name != "gate1" {
		t.Errorf("FD lifecycle %+v", lcf)
	}
	// a transition request never reads a clock
	for _, f := range []string{"lifecycle.go", "ops.go", "bundle.go", "status.go", "validate.go", "derived.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "time.Now(") {
			t.Errorf("%s reads the clock", f)
		}
	}
}

func TestClockRegressionText(t *testing.T) {
	w := newLW(t)
	w.world()
	_, _, err := w.trans(sdd1, StatusReady, actorA, "", nil, at(-600))
	var pe *PreconditionError
	if !errorsAs(err, &pe) || !strings.Contains(pe.Details[0].Repair, "later") || !strings.Contains(pe.Details[0].Repair, "Now") {
		t.Errorf("clock_regression text: %v", err)
	}
	// equal time is allowed
	if _, _, err := w.trans(sdd1, StatusReady, actorA, "", nil, at(0)); err != nil {
		t.Errorf("equal time: %v", err)
	}
}

func TestApprovalWhitespaceActorIsRefusedByTheSchema(t *testing.T) {
	w := newLW(t)
	w.resetFD()
	_, _, err := w.trans(fdRef, StatusApproved, Actor{Kind: "human", Name: "coordinator "}, "", reviewerGate, at(1))
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("got %v", err)
	}
	_, _, err = w.trans(fdRef, StatusApproved, actorB, "", &Reviewer{Actor: Actor{Kind: "agent", Name: " gate"}}, at(1))
	if !errHasRule(err, "reviewer_invalid") {
		t.Errorf("reviewer with a leading blank: %v", err)
	}
	if w.lifecycle(fdRef).Status != StatusPlanned {
		t.Error("a refused approval changed the lifecycle")
	}
}

func TestAuthorUnknownEmptyHistory(t *testing.T) {
	w := newLW(t)
	w.resetFD()
	w.writeFile(fdRef.Paths().Lifecycle, `{"fd":"FD-3fa2","history":[],"kind":"fd","schema":"forgia.lifecycle/v1","status":"planned"}`+"\n")
	_, _, err := w.trans(fdRef, StatusApproved, actorB, "", reviewerGate, at(1))
	if !errHasRule(err, "lifecycle_corrupt") {
		t.Errorf("empty history: %v", err)
	}
}

func TestBypassedWriteGivesConflict(t *testing.T) {
	w := newLW(t)
	w.world()
	rev := w.lcRev(sdd1)
	// somebody changes the file between the caller's read and the transition
	w.setLifecycleText(sdd1, `"actor":{"kind":"agent","model":"m1","name":"planner"}`, `"actor":{"kind":"agent","model":"m1","name":"planner"}`)
	w.writeFile(sdd1.Paths().Lifecycle, string(w.readFile(sdd1.Paths().Lifecycle))+" ")
	_, _, err := w.transOn(w.s, sdd1, StatusReady, actorA, "", nil, at(5), rev)
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("got %v", err)
	}
}
