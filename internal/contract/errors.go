package contract

import (
	"fmt"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Issue severities.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// Issue is one finding. Rule is a stable rule ID, Path the project-relative
// file (empty when not tied to a file), Pointer an RFC 6901 pointer into the
// JSON document (empty for the document or when not applicable). Message
// never contains file contents. Repair names the way out, when there is one.
type Issue struct{ Rule, Severity, Path, Pointer, Message, Repair string }

// Location returns Path, or Path+"#"+Pointer when a pointer is present.
func (i Issue) Location() string {
	if i.Pointer == "" {
		return i.Path
	}
	return i.Path + "#" + i.Pointer
}

// HasErrors reports whether any issue has severity error.
func HasErrors(issues []Issue) bool {
	for _, i := range issues {
		if i.Severity == SeverityError {
			return true
		}
	}
	return false
}

// PreconditionError reports that a precondition of an operation failed. It
// carries every issue (errors and warnings) in the order produced. It unwraps
// to a *vault.Error with code precondition_failed so generic code mapping
// works; SDD-003 maps Details with errors.As.
type PreconditionError struct{ Details []Issue }

// Error returns the first message and the count of further issues.
func (e *PreconditionError) Error() string {
	if len(e.Details) == 0 {
		return "precondition_failed: precondition failed"
	}
	msg := fmt.Sprintf("precondition_failed: %s: %s", e.Details[0].Rule, e.Details[0].Message)
	if n := len(e.Details) - 1; n > 0 {
		msg += fmt.Sprintf(" (+%d more)", n)
	}
	return msg
}

// Unwrap returns a *vault.Error with code precondition_failed.
func (e *PreconditionError) Unwrap() error {
	return vault.Errorf(vault.CodePreconditionFailed, "precondition failed")
}
