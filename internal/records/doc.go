// Package records implements the Forgia attempt records of FD-012 section 7:
// the five record schemas, the write-once record files of an attempt
// (attempt, executor report, review, decision, finalization), the idempotent
// write rules, the attempt directory write order with crash recovery, the
// verification of stored records, the generated WORKLOG.md view and the
// records implementation of contract.Derived.
//
// Forgia stores and gates records; it never executes, dispatches or verifies
// identities: every record carries attestation "recorded-claim". All mutating
// functions run under the caller's vault lock (*vault.Tx) and take the time as
// an argument; the package never reads a clock, spawns a process or uses the
// network. Error messages never echo payload text.
package records
