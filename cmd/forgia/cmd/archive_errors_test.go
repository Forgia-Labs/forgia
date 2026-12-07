package cmd

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

func ruleErr(rule string, class vault.ErrorCode) error {
	return &archive.Error{Rule: rule, V: &vault.Error{Code: class, Message: "message of " + rule}}
}

// TestArchiveErrorTable pins (rule, library class) -> (MCP code, CLI exit) for
// every rule named in SDD-006, 005A and 005B; an unnamed rule is exit 1.
func TestArchiveErrorTable(t *testing.T) {
	const (
		inv  = vault.CodeInvalidInput
		con  = vault.CodeConflict
		pre  = vault.CodePreconditionFailed
		pol  = vault.CodePolicyDenied
		ioe  = vault.CodeIO
		code = "precondition_failed"
	)
	rows := []struct {
		rule  string
		class vault.ErrorCode
		mcp   string
		exit  int
	}{
		{"item_not_found", inv, "invalid_input", 2},
		{"release_not_found", inv, "invalid_input", 2},
		{"path_not_in_item", inv, "invalid_input", 2},
		{"path_invalid", inv, "invalid_input", 2},
		{"catalog_conflict", con, "conflict", 3},
		{"index_conflict", con, "conflict", 3},
		{"journal_conflict", con, "conflict", 3},
		{"release_conflict", con, "conflict", 3},
		{"archive_locked", con, "conflict", 3},
		{"secret_detected", pol, "policy_denied", 4},
		{"unsupported_platform", ioe, "io_error", 4},
		{"journal_unfinished", pre, code, 1},
		{"journal_state", con, code, 1},
		{"journal_corrupt", con, code, 1},
		{"source_changed", con, code, 1},
		{"pack_verification_failed", con, code, 1},
		{"too_many_items", inv, code, 1},
		{"source_invalid", con, code, 1},
		{"retire_unsafe", con, code, 1},
		{"pack_missing", con, code, 1},
		{"pack_mismatch", con, code, 1},
		{"item_too_large", inv, code, 1},
		{"member_mismatch", con, code, 1},
		{"member_missing", con, code, 1},
		{"zip_size_mismatch", con, code, 1},
		{"item_unresolved", con, code, 1},
		{"catalog_corrupt", con, code, 1},
		{"release_corrupt", con, code, 1},
		{"release_name", inv, code, 1},
		{"release_summary", inv, code, 1},
		{"release_items", inv, code, 1},
		{"release_duplicate", inv, code, 1},
		{"target_invalid", inv, code, 1},
		{"target_exists", inv, code, 1},
		{"target_symlink", inv, code, 1},
		{"target_parent_invalid", inv, code, 1},
		{"target_in_vault", inv, code, 1},
		{"archived", pre, code, 1},
		{"a_rule_nobody_named", con, code, 1},
	}
	if len(rows) < 30 {
		t.Fatalf("only %d rows", len(rows))
	}
	for _, r := range rows {
		t.Run(r.rule, func(t *testing.T) {
			for _, locks := range []bool{false, true} {
				got := archiveFail(ruleErr(r.rule, r.class), locks)
				c, msg, details, exit := classify(got)
				if string(c) != r.mcp || exit != r.exit {
					t.Fatalf("locks=%v: code %s exit %d, want %s %d", locks, c, exit, r.mcp, r.exit)
				}
				if len(details) == 0 || details[0]["rule"] != r.rule || msg == "" {
					t.Fatalf("details: %v %q", details, msg)
				}
			}
			// the MCP envelope maps the same error to the same code
			mc, _, ok := mcp.ArchiveErrorEnvelope(ruleErr(r.rule, r.class))
			if !ok || mc != r.mcp {
				t.Fatalf("envelope: %s %v", mc, ok)
			}
		})
	}
}

func TestArchiveErrorsWithoutARule(t *testing.T) {
	deadline := &vault.Error{Code: vault.CodeConflict, Message: "x is locked by another process", Err: context.DeadlineExceeded}
	for name, c := range map[string]struct {
		err   error
		locks bool
		code  string
		exit  int
		rule  string
	}{
		"lock wait expired":           {deadline, true, "conflict", 3, "archive_locked"},
		"lock wait cancelled":         {&vault.Error{Code: vault.CodeConflict, Message: "busy", Err: context.Canceled}, true, "conflict", 3, "archive_locked"},
		"deadline on a read command":  {deadline, false, "conflict", 3, ""},
		"conflict without a deadline": {&vault.Error{Code: vault.CodeConflict, Message: "lock path is not a regular file"}, true, "conflict", 3, ""},
		"policy denied":               {&vault.Error{Code: vault.CodePolicyDenied, Message: "read denied"}, false, "policy_denied", 4, ""},
		"io error":                    {&vault.Error{Code: vault.CodeIO, Message: "disk"}, true, "io_error", 4, ""},
		"not initialized":             {&vault.Error{Code: vault.CodeNotInitialized, Message: "no vault"}, false, "vault_not_initialized", 4, ""},
		"unsupported format":          {&vault.Error{Code: vault.CodeUnsupportedFormat, Message: "x"}, false, "unsupported_format", 4, ""},
		"invalid input":               {&vault.Error{Code: vault.CodeInvalidInput, Message: "bad"}, false, "invalid_input", 2, ""},
		"blockers":                    {&contract.PreconditionError{Details: []contract.Issue{{Rule: "not_terminal", Message: "m"}}}, true, "precondition_failed", 1, "not_terminal"},
		"wrapped rule error":          {fmt.Errorf("outer: %w", ruleErr("item_not_found", vault.CodeInvalidInput)), false, "invalid_input", 2, "item_not_found"},
		"unclassified error is io":    {errors.New("boom"), false, "io_error", 4, ""},
	} {
		t.Run(name, func(t *testing.T) {
			code, _, details, exit := classify(archiveFail(c.err, c.locks))
			if string(code) != c.code || exit != c.exit {
				t.Fatalf("code %s exit %d, want %s %d", code, exit, c.code, c.exit)
			}
			if c.rule != "" && (len(details) == 0 || details[0]["rule"] != c.rule) {
				t.Fatalf("details: %v", details)
			}
		})
	}
	if archiveFail(nil, true) != nil {
		t.Fatal("nil must stay nil")
	}
}

func TestArchiveLockWaitBounds(t *testing.T) {
	p := newArchProject(t)
	for _, c := range []struct {
		wait string
		exit int
	}{{"99ms", 2}, {"0s", 2}, {"-1s", 2}, {"15001ms", 2}, {"1m", 2}, {"100ms", 0}, {"15s", 0}, {"1s", 0}} {
		t.Run(c.wait, func(t *testing.T) {
			if res := p.run("", "archive", "verify", "--lock-wait", c.wait, "--json"); res.exit != c.exit {
				t.Fatalf("--lock-wait %s: exit %d, want %d: %s", c.wait, res.exit, c.exit, res.stdout)
			}
		})
	}
}
