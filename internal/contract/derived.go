package contract

import "github.com/forgia-labs/forgia/internal/vault"

// Derived answers questions about state that lives in later packages
// (attempt records, decisions, finalizations, the catalog). It uses primitive
// types only. Any error makes the calling function fail closed: status
// functions, transitions, exports and validation return the error and never
// guess. Derived satisfies Exempt (Finalized and Archived) structurally.
type Derived interface {
	// AttemptsPresent reports that a committed attempt (attempt.json) exists;
	// incomplete attempt directories are invisible.
	AttemptsPresent(fd, sdd string) (bool, error)
	// UndecidedAttempt reports a committed attempt without decision.json.
	UndecidedAttempt(fd, sdd string) (bool, error)
	// AcceptedFor reports that the latest decision is accepted and bound to
	// contractRevision.
	AcceptedFor(fd, sdd, contractRevision string) (bool, error)
	// Finalized reports that a valid finalization exists in the active vault.
	Finalized(fd, sdd string) (bool, error)
	// Archived looks an identity ("sdd:FD/SDD" or "fd:FD") up in the catalog.
	// terminal is the terminal state of the archived item (finalized,
	// cancelled, closed, rejected, abandoned). When several item revisions of
	// one identity exist, an item with terminal finalized wins (a recorded
	// finalization is not undone); otherwise the item with the greatest
	// catalog sequence, an integer SDD-005 assigns at catalog commit under the
	// vault lock as one more than the highest existing sequence for that
	// identity (first item: 1).
	Archived(identity string) (itemRevision, terminal string, ok bool, err error)
	// SteeringEvidence describes the recheck evidence of the latest attempt of
	// an SDD for contractRevision (FD-015). It is a deep read: it hashes the
	// reported artifacts. It is not used by status listings.
	SteeringEvidence(fd, sdd, contractRevision string) (SteeringEvidence, error)
}

// StoredOnly is the Derived of a vault without records and catalog: every
// query is false and Archived reports ok=false. SDD-004 and SDD-005 supply the
// real implementations.
type StoredOnly struct{}

func (StoredOnly) AttemptsPresent(string, string) (bool, error)     { return false, nil }
func (StoredOnly) UndecidedAttempt(string, string) (bool, error)    { return false, nil }
func (StoredOnly) AcceptedFor(string, string, string) (bool, error) { return false, nil }
func (StoredOnly) Finalized(string, string) (bool, error)           { return false, nil }
func (StoredOnly) Archived(string) (string, string, bool, error)    { return "", "", false, nil }
func (StoredOnly) SteeringEvidence(string, string, string) (SteeringEvidence, error) {
	return SteeringEvidence{}, nil
}

// Env bundles what the operations of this package need besides the store:
// the schema Validator, the Checks implementation (nil means NewChecks()) and
// the Derived answers (nil means StoredOnly). Steering is the selection port
// of FD-015; nil means the project selects no steering, and NewEnv leaves it
// nil.
type Env struct {
	Validator *Validator
	Checks    Checks
	Derived   Derived
	Steering  SteeringView
}

func (e Env) checks() Checks {
	if e.Checks == nil {
		return NewChecks()
	}
	return e.Checks
}

func (e Env) derived() Derived {
	if e.Derived == nil {
		return StoredOnly{}
	}
	return e.Derived
}

func (e Env) validate() error {
	if e.Validator == nil {
		return vault.Errorf(vault.CodeInvalidInput, "the environment has no schema validator")
	}
	return nil
}

func sddIdentity(fd, sdd string) string { return "sdd:" + fd + "/" + sdd }
func fdIdentity(fd string) string       { return "fd:" + fd }
