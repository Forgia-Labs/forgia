package records

import (
	"fmt"
	"sort"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Rule IDs of this package (the contract library keeps its own).
const (
	RuleRecordSchema          = "record_schema"
	RuleRecordBinding         = "record_binding"
	RuleAttemptCorrupt        = "attempt_corrupt"
	RuleAttemptMissing        = "attempt_missing"
	RuleAttemptIncomplete     = "attempt_incomplete"
	RuleAttemptUndecided      = "attempt_undecided"
	RuleAttemptDecided        = "attempt_decided"
	RuleAlreadyAccepted       = "already_accepted"
	RuleMaxAttempts           = "max_attempts"
	RuleSupersedesRequired    = "supersedes_required"
	RuleSupersedesMismatch    = "supersedes_mismatch"
	RuleBundleMismatch        = "bundle_mismatch"
	RuleContractRevisionStale = "contract_revision_stale"
	RuleConsumedMismatch      = "consumed_mismatch"
	RuleCriteriaIncomplete    = "criteria_incomplete"
	RuleReportMissing         = "report_missing"
	RuleRoundGap              = "round_gap"
	RuleReviewBinding         = "review_binding"
	RuleReviewerNotIndep      = "reviewer_not_independent"
	RuleUnknownCriterion      = "unknown_criterion"
	RuleDuplicateID           = "duplicate_id"
	RuleReasonRequired        = "reason_required"
	RuleReviewsChanged        = "reviews_changed"
	RuleReportNotDelivered    = "report_not_delivered"
	RuleReviewNotAccept       = "review_not_accept"
	RuleAttemptOutdated       = "attempt_outdated"
	RuleDeciderNotIndep       = "decider_not_independent"
	RuleDecisionMissing       = "decision_missing"
	RuleDecisionNotAccepted   = "decision_not_accepted"
	RuleDecisionHashMismatch  = "decision_hash_mismatch"
	RuleNotLatestAttempt      = "not_latest_attempt"
	RuleContractChanged       = "contract_changed"
	RuleSDDStale              = "sdd_stale"
	RuleSDDCancelled          = "sdd_cancelled"
	RuleFDTerminal            = "fd_terminal"
	RuleRetrospectiveEmpty    = "retrospective_empty"
	RuleStringTooLong         = "string_too_long"
	RuleDocumentTooLarge      = "document_too_large"
	RulePathInvalid           = "path_invalid"
	RuleURIScheme             = "uri_scheme"
	RuleArtifactDigest        = "artifact_digest_mismatch"
	RuleSecretDetected        = "secret_detected"
	RuleTempLeftover          = "temp_leftover"
	RuleUnexpectedEntry       = "unexpected_entry"
	RuleViewStale             = "view_stale"

	// Steering recheck (FD-015). The two steering_* names are the rule names
	// of the selection side (contract.RuleSteeringUnselected, ...Unresolved).
	RuleRecheckInvalid     = "recheck_invalid"
	RuleRecheckNotEligible = "recheck_not_eligible"
	RuleRecheckGuide       = "recheck_guide"
	RuleMaxRechecks        = "max_rechecks"
)

// conflictRules are the blocker rule IDs of the conflict class (FD-012
// SDD-004 decision 9): when they are the only blockers the error is conflict.
var conflictRules = map[string]bool{RuleContractRevisionStale: true, RuleBundleMismatch: true}

// IssueError is a classified failure that carries rule issues. It unwraps to a
// *vault.Error with the same code, so generic code mapping keeps working;
// surfaces map Details the way they map contract.PreconditionError details.
type IssueError struct {
	Code    vault.ErrorCode
	Details []contract.Issue
}

// Error returns the code, the first rule and its message (never payload text).
func (e *IssueError) Error() string {
	if len(e.Details) == 0 {
		return string(e.Code)
	}
	msg := fmt.Sprintf("%s: %s: %s", e.Code, e.Details[0].Rule, e.Details[0].Message)
	if n := len(e.Details) - 1; n > 0 {
		msg += fmt.Sprintf(" (+%d more)", n)
	}
	return msg
}

// Unwrap returns the *vault.Error of the same code.
func (e *IssueError) Unwrap() error {
	msg := string(e.Code)
	if len(e.Details) > 0 {
		msg = e.Details[0].Rule + ": " + e.Details[0].Message
	}
	return vault.Errorf(e.Code, "%s", msg)
}

func issue(rule, path, ptr, msg, repair string) contract.Issue {
	return contract.Issue{Rule: rule, Severity: contract.SeverityError, Path: path, Pointer: ptr, Message: msg, Repair: repair}
}

func warning(rule, path, msg, repair string) contract.Issue {
	return contract.Issue{Rule: rule, Severity: contract.SeverityWarning, Path: path, Message: msg, Repair: repair}
}

func invalid(rule, ptr, format string, args ...any) error {
	return &IssueError{Code: vault.CodeInvalidInput, Details: []contract.Issue{issue(rule, "", ptr, fmt.Sprintf(format, args...), "")}}
}

func sortIssues(is []contract.Issue) {
	sort.SliceStable(is, func(i, j int) bool {
		a, b := is[i], is[j]
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Pointer != b.Pointer {
			return a.Pointer < b.Pointer
		}
		return a.Message < b.Message
	})
}

func dedupe(is []contract.Issue) []contract.Issue {
	out := make([]contract.Issue, 0, len(is))
	for i, v := range is {
		if i == 0 || v != is[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// blockersError turns the collected blockers into the error of the operation:
// a *contract.PreconditionError listing every blocker sorted, or an
// *IssueError with code conflict when every blocker is of the conflict class.
// No blockers means nil.
func blockersError(blockers []contract.Issue) error {
	if len(blockers) == 0 {
		return nil
	}
	b := append([]contract.Issue(nil), blockers...)
	sortIssues(b)
	b = dedupe(b)
	only := true
	for _, i := range b {
		if !conflictRules[i.Rule] {
			only = false
		}
	}
	if only {
		return &IssueError{Code: vault.CodeConflict, Details: b}
	}
	return &contract.PreconditionError{Details: b}
}
