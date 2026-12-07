package vault

import (
	"errors"
	"fmt"
	"io/fs"
)

// ErrorCode is the stable, client-visible classification of a storage failure.
type ErrorCode string

// Error codes returned by the native MCP authoring surface.
const (
	CodeNotInitialized    ErrorCode = "vault_not_initialized"
	CodeInvalidInput      ErrorCode = "invalid_input"
	CodeInvalidPolicy     ErrorCode = "invalid_policy"
	CodePolicyDenied      ErrorCode = "policy_denied"
	CodeConflict          ErrorCode = "conflict"
	CodeUnsupportedFormat ErrorCode = "unsupported_format"
	// CodePreconditionFailed reports that a contract precondition failed; the
	// details travel in contract.PreconditionError.
	CodePreconditionFailed ErrorCode = "precondition_failed"
	CodeIO                 ErrorCode = "io_error"
)

// Error is a classified storage failure. Message is safe to return to a client
// (it never contains denied document content); Err keeps the underlying cause
// for diagnostics on stderr and errors.Is/As.
type Error struct {
	Code    ErrorCode
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap exposes the underlying cause.
func (e *Error) Unwrap() error { return e.Err }

func newError(code ErrorCode, cause error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Err: cause}
}

// CodeOf returns the classification of err, or CodeIO for unclassified errors.
func CodeOf(err error) ErrorCode {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeIO
}

// IsNotFound reports whether err wraps a missing filesystem entry.
func IsNotFound(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// Errorf builds a classified error with a client-safe message.
func Errorf(code ErrorCode, format string, args ...any) *Error {
	return newError(code, nil, format, args...)
}
