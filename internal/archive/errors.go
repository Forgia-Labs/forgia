package archive

import (
	"errors"
	"fmt"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Error is an error of this package. Rule is the stable rule ID; the vault
// error carries the classification (vault.CodeOf works through Unwrap) and the
// client-safe message. Issues holds the details of an aggregate failure.
type Error struct {
	Rule   string
	V      *vault.Error
	Issues []contract.Issue
}

func (e *Error) Error() string {
	if e.Rule == "" {
		return e.V.Error()
	}
	return e.Rule + ": " + e.V.Error()
}

// Unwrap exposes the classified vault error.
func (e *Error) Unwrap() error { return e.V }

func errf(code vault.ErrorCode, rule, format string, args ...any) *Error {
	return &Error{Rule: rule, V: &vault.Error{Code: code, Message: fmt.Sprintf(format, args...)}}
}

func errCause(code vault.ErrorCode, rule string, cause error, format string, args ...any) *Error {
	return &Error{Rule: rule, V: &vault.Error{Code: code, Message: fmt.Sprintf(format, args...), Err: cause}}
}

// invalid is an invalid_input error without a rule.
func invalid(format string, args ...any) *Error {
	return errf(vault.CodeInvalidInput, "", format, args...)
}

// RuleOf returns the stable rule ID carried by an error produced by this
// package; ok is false for errors without a rule (I/O, policy, platform).
func RuleOf(err error) (rule string, ok bool) {
	var e *Error
	if errors.As(err, &e) && e.Rule != "" {
		return e.Rule, true
	}
	return "", false
}

// issue builds a contract.Issue of severity error.
func issue(rule, path, msg, repair string) contract.Issue {
	return contract.Issue{Rule: rule, Severity: contract.SeverityError, Path: path, Message: msg, Repair: repair}
}

func warning(rule, path, msg, repair string) contract.Issue {
	return contract.Issue{Rule: rule, Severity: contract.SeverityWarning, Path: path, Message: msg, Repair: repair}
}
