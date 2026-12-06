package contract

import (
	"context"
	"errors"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// TestDerivedFailuresFailClosed: whenever an operation consulted a Derived
// method that failed, the operation returns that error and writes nothing.
func TestDerivedFailuresFailClosed(t *testing.T) {
	ctx := context.Background()
	for _, m := range []string{"AttemptsPresent", "UndecidedAttempt", "AcceptedFor", "Finalized", "Archived"} {
		t.Run(m, func(t *testing.T) {
			w := bundleWorld(t)
			ops := []struct {
				name string
				run  func() error
			}{
				{"transition ready->planned", func() error { _, _, err := w.trans(sdd1, StatusPlanned, actorA, "", nil, at(60)); return err }},
				{"transition cancel", func() error { _, _, err := w.trans(sdd2, StatusCancelled, actorA, "x", nil, at(60)); return err }},
				{"transition sdd2 ready", func() error { _, _, err := w.trans(sdd2, StatusReady, actorA, "", nil, at(61)); return err }},
				{"transition fd reject", func() error { _, _, err := w.trans(fdRef, StatusRejected, actorB, "x", nil, at(60)); return err }},
				{"transition fd close", func() error { _, _, err := w.trans(fdRef, StatusClosed, actorB, "", nil, at(60)); return err }},
				{"update sdd", func() error {
					p := w.load(sdd1)
					_, err := w.updateAs(w.s, sdd1, tweakGoal(bundleSDD1(), "z"), nil, p.ContractRevision, p.MarkdownRevision, actorA, at(60))
					return err
				}},
				{"update fd", func() error {
					p := w.load(fdRef)
					_, err := w.updateAs(w.s, fdRef, tweakGoal(bundleFD(), "z"), nil, p.ContractRevision, p.MarkdownRevision, actorA, at(60))
					return err
				}},
				{"create sdd", func() error {
					_, err := w.createSDDOn(w.s, sddIn("SDD-008", []string{"internal/other/**"}, otherGuideline), actorA, at(60))
					return err
				}},
				{"validate sdd", func() error { _, err := ValidateSDD(ctx, w.s, w.ev, "FD-3fa2", "SDD-001"); return err }},
				{"validate fd", func() error { _, err := ValidateFD(ctx, w.s, w.ev, "FD-3fa2"); return err }},
				{"bundle", func() error { _, err := w.bundle(sdd1); return err }},
				{"collect", func() error { _, err := CollectSDDStates(ctx, w.s, w.ev, w.load(fdRef)); return err }},
				{"revalidate", func() error {
					return w.tx(w.s, func(tx *vault.Tx) error {
						_, err := Revalidate(ctx, tx, w.v, sdd1, w.load(sdd1).ContractRevision, actorB, at(60), w.d)
						return err
					})
				}},
			}
			for _, op := range ops {
				w.d.fail = map[string]error{m: errDerived}
				w.d.calls = nil
				before := w.snapshot(".forgia")
				err := op.run()
				if w.d.called(m) && !errors.Is(err, errDerived) {
					t.Errorf("%s returned %v after a failing %s", op.name, err, m)
				}
				if errors.Is(err, errDerived) {
					if d := sameSnap(before, w.snapshot(".forgia")); d != "" {
						t.Errorf("%s wrote although %s failed: %s", op.name, m, d)
					}
				}
			}
		})
	}
}

func TestParentUnavailable(t *testing.T) {
	w := bundleWorld(t)
	// an unreadable parent JSON: the SDD can be neither made ready nor exported
	w.writeFile(fdRef.Paths().JSON, "{broken")
	if _, err := w.bundle(sdd1); !errHasRule(err, "parent_unavailable") {
		t.Errorf("bundle: %v", err)
	}
	w.must(w.trans(sdd1, StatusPlanned, actorA, "", nil, at(10)))
	if _, _, err := w.trans(sdd1, StatusReady, actorA, "", nil, at(11)); !errHasRule(err, "parent_unavailable") {
		t.Errorf("ready: %v", err)
	}
	if r := w.validateSDD(sdd1); r.Valid || !hasIssue(r, "parent_unavailable") {
		t.Errorf("validate: %+v", r.Issues)
	}
	// CreateSDD of a new SDD under it
	if _, err := w.createSDD(sddIn("SDD-004", []string{"internal/other/**"}, otherGuideline)); !errHasRule(err, "parent_unavailable") {
		t.Errorf("create: %v", err)
	}
}
