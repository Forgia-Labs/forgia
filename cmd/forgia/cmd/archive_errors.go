package cmd

import (
	"context"
	"errors"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// archiveFail maps an error of an archive command to the error that emitError
// reports: a rule-carrying library error gets the code of the shared archive
// table (internal/mcp ArchiveErrorEnvelope, which the MCP tools use too); the
// CLI exit follows from the code (exitCodeFor). For a command that waits for the
// archive lock (locks), a conflict without a rule that comes from the expired
// wait is rule archive_locked. The same conflict without an expired wait is an
// interrupt: it stays a rule-less conflict whose message says so.
func archiveFail(err error, locks bool) error {
	if err == nil {
		return nil
	}
	_, ruled := archive.RuleOf(err)
	ctxErr := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
	if !ruled && !locks && ctxErr && vault.CodeOf(err) == vault.CodeConflict {
		return &vault.Error{Code: vault.CodeConflict, Message: "interrupted while waiting for the archive lock", Err: err}
	}
	if !ruled && locks && vault.CodeOf(err) == vault.CodeConflict && ctxErr {
		return &records.IssueError{Code: vault.CodeConflict, Details: []contract.Issue{{
			Rule: "archive_locked", Severity: contract.SeverityError, Path: ".forgia/archive/.archive.lock",
			Message: "another archive command holds .forgia/archive/.archive.lock",
			Repair:  "wait for it to finish, or run 'forgia archive recover' after a crash"}}}
	}
	return mcp.ArchiveError(err)
}
