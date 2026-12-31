package records

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Verify checks the stored records of one SDD without repairing anything: the
// four contract copies and bundle.json against the digests of attempt.json,
// every record against its schema and its folder (fd, sdd, attempt), the
// report against the consumed revision, reviews against the report, decision
// bindings against the stored digests and the finalization against its
// decision. Findings are issues (attempt_corrupt, record_binding,
// record_schema, document_too_large); a .tmp-* file is the warning
// temp_leftover. Steering recheck records are checked too (recheck_invalid);
// their findings follow the others and do not make the attempt corrupt. An
// SDD without records verifies cleanly. I/O and policy failures are errors.
func Verify(ctx context.Context, s *vault.Store, k Kit, fd, sdd string) ([]contract.Issue, error) {
	if k.Schemas == nil {
		return nil, vault.Errorf(vault.CodeInvalidInput, "the kit has no record schemas")
	}
	st, err := loadSDD(ctx, s, k.Schemas, fd, sdd)
	if err != nil {
		return nil, err
	}
	if len(st.RecheckIssues) == 0 {
		return st.Issues, nil
	}
	return st.allIssues(), nil
}

// strictState is the strict check used by every mutating guard (the
// Derived.Check of the records): it fails with a precondition_failed
// attempt_corrupt when any record of the SDD is unreadable, unparsable,
// schema-invalid or inconsistent.
func strictState(ctx context.Context, s *vault.Store, sc *Schemas, fd, sdd string) (*sddState, error) {
	st, err := loadSDD(ctx, s, sc, fd, sdd)
	if err != nil {
		return nil, err
	}
	if st.corrupt() {
		return nil, corruptError(st)
	}
	return st, nil
}

func corruptError(st *sddState) error {
	var errs []contract.Issue
	for _, i := range st.Issues {
		if i.Severity == contract.SeverityError {
			errs = append(errs, i)
		}
	}
	lead := issue(RuleAttemptCorrupt, sddDir(st.FD, st.SDD), "",
		"the attempt records of this SDD are corrupt; nothing is written until they are restored",
		"forgia attempt show or list names the findings; records are never edited, restore from a backup")
	return &contract.PreconditionError{Details: append([]contract.Issue{lead}, errs...)}
}
