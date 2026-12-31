package records

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Derived is the records implementation of contract.Derived. It only reads and
// is safe without the vault lock. Archived delegates to inner (SDD-005
// supplies the catalog; nil means contract.StoredOnly).
//
// A corrupt record (unparsable, schema-invalid or failing a binding) is handled
// in two fail-closed ways. The read side (the five contract.Derived methods,
// used by status and listings) never errors for that SDD: it reports
// AttemptsPresent true, UndecidedAttempt true, AcceptedFor and Finalized false,
// so the SDD cannot advance while every other SDD keeps listing. Mutating
// guards call Check, which fails with precondition_failed attempt_corrupt.
// I/O and policy failures are errors on both sides (note B of review r2).
// Check is deliberately not part of the contract.Derived interface.
type Derived struct {
	s     *vault.Store
	sc    *Schemas
	inner contract.Derived
}

// NewDerived returns the records Derived over store s; inner nil means
// contract.StoredOnly{}.
func NewDerived(s *vault.Store, sc *Schemas, inner contract.Derived) *Derived {
	if inner == nil {
		inner = contract.StoredOnly{}
	}
	return &Derived{s: s, sc: sc, inner: inner}
}

var _ contract.Derived = (*Derived)(nil)

// load is the shallow read of the read side (see loadSDDMode).
func (d *Derived) load(fd, sdd string) (*sddState, error) {
	return loadSDDMode(context.Background(), d.s, d.sc, fd, sdd, false)
}

// Check is the strict check of the mutating guards: nil, or a
// *contract.PreconditionError with rule attempt_corrupt.
func (d *Derived) Check(fd, sdd string) error {
	_, err := strictState(context.Background(), d.s, d.sc, fd, sdd)
	return err
}

// AttemptsPresent reports a directory under attempts/ with attempt.json.
func (d *Derived) AttemptsPresent(fd, sdd string) (bool, error) {
	st, err := d.load(fd, sdd)
	if err != nil {
		return false, err
	}
	return len(st.Attempts) > 0 || st.corrupt(), nil
}

// UndecidedAttempt reports a committed attempt without decision.json.
func (d *Derived) UndecidedAttempt(fd, sdd string) (bool, error) {
	st, err := d.load(fd, sdd)
	if err != nil {
		return false, err
	}
	if st.corrupt() {
		return true, nil
	}
	for _, a := range st.Attempts {
		if a.Decision == nil {
			return true, nil
		}
	}
	return false, nil
}

// AcceptedFor reports that the highest-sequence attempt has an accepted
// decision bound to rev.
func (d *Derived) AcceptedFor(fd, sdd, rev string) (bool, error) {
	st, err := d.load(fd, sdd)
	if err != nil {
		return false, err
	}
	return st.acceptedFor(rev), nil
}

func (st *sddState) acceptedFor(rev string) bool {
	if st.corrupt() {
		return false
	}
	a := st.latest()
	return a != nil && a.DecisionDoc != nil && a.DecisionDoc.Payload.Decision == "accepted" &&
		a.DecisionDoc.Bindings.ContractRevision == rev
}

// finalized reports a schema-valid finalization whose attempt's decision is
// accepted and hashes to decision_sha256.
func (st *sddState) finalized() bool { return !st.corrupt() && st.FinalDoc != nil }

// Finalized reports a valid finalization.
func (d *Derived) Finalized(fd, sdd string) (bool, error) {
	st, err := d.load(fd, sdd)
	if err != nil {
		return false, err
	}
	return st.finalized(), nil
}

// SteeringEvidence describes the recheck evidence of the latest attempt for
// rev. Unlike the five answers above it is a deep read: it loads the consumed
// files and hashes the reported artifacts. Status listings do not call it.
func (d *Derived) SteeringEvidence(fd, sdd, rev string) (contract.SteeringEvidence, error) {
	return steeringEvidence(context.Background(), d.s, d.sc, d.inner, fd, sdd, rev)
}

// Archived delegates to inner.
func (d *Derived) Archived(identity string) (string, string, bool, error) {
	return d.inner.Archived(identity)
}
