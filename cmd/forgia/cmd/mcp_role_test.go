package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/config"
	"github.com/forgia-labs/forgia/internal/mcp"
)

func TestParseServeOptionsRole(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name    string
		args    []string
		wantErr string
		role    mcp.Role
	}{
		{"none", nil, "", ""},
		{"executor", []string{"--role", "executor"}, "", mcp.RoleExecutor},
		{"reviewer", []string{"--role=reviewer"}, "", mcp.RoleReviewer},
		{"coordinator", []string{"--role", "coordinator"}, "", mcp.RoleCoordinator},
		{"empty", []string{"--role", ""}, "--role must be one of", ""},
		{"admin", []string{"--role", "admin"}, "--role must be one of", ""},
		{"case matters", []string{"--role", "Executor"}, "--role must be one of", ""},
		{"with authoring", []string{"--project-root", root, "--authoring", "--role", "executor"}, "cannot be combined with --authoring", ""},
		{"with authoring and bad value", []string{"--project-root", root, "--authoring", "--role", "admin"}, "cannot be combined with --authoring", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := serveFlagsCmd(tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			opts, err := parseServeOptions(c)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil || opts.role != tc.role {
				t.Fatalf("opts %+v err %v", opts, err)
			}
		})
	}
	// a usage error needs no file access: no vault, no project directory
	t.Chdir(t.TempDir())
	c, _ := serveFlagsCmd("--role", "admin")
	if err := runMCPServe(c, nil); err == nil || !strings.Contains(err.Error(), "--role") {
		t.Fatalf("runMCPServe: %v", err)
	}
}

// serveRole runs a role server over a project with a sentinel provider and a
// counting wireProviders fake; it returns the output and the wire count.
func serveRole(t *testing.T, role mcp.Role, requests ...string) (out string, wired int, marker string) {
	t.Helper()
	empty := "# comment only\n"
	proj, marker := sentinelProject(t, &empty)
	t.Chdir(proj)
	old := wireProviders
	wireProviders = func(ctx context.Context, cfg *config.Config) (*mcp.ProviderRegistry, error) {
		wired++
		return old(ctx, cfg)
	}
	t.Cleanup(func() { wireProviders = old })
	var buf bytes.Buffer
	in := strings.NewReader(strings.Join(requests, "\n") + "\n")
	if err := serveOrdinaryRole(context.Background(), in, &buf, role); err != nil {
		t.Fatal(err)
	}
	return buf.String(), wired, marker
}

func toolNamesOf(t *testing.T, out string) []string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		var resp struct {
			ID     int `json:"id"`
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(line), &resp) == nil && resp.ID == 1 {
			var names []string
			for _, tl := range resp.Result.Tools {
				names = append(names, tl.Name)
			}
			return names
		}
	}
	t.Fatalf("no tools/list response in %s", out)
	return nil
}

func TestServeRoleWiresNothingAndFiltersTools(t *testing.T) {
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	hidden := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"forgia_vault_attempt_decide","arguments":{}}}`
	for role, want := range map[mcp.Role]struct{ has, lacks []string }{
		mcp.RoleExecutor:    {[]string{"forgia_vault_attempt_report", "forgia_vault_attempt_get", "forgia_vault_contract_export"}, []string{"forgia_vault_attempt_review", "forgia_vault_attempt_open", "forgia_vault_fd_create", "forgia_vault_status"}},
		mcp.RoleReviewer:    {[]string{"forgia_vault_attempt_review", "forgia_vault_contract_get"}, []string{"forgia_vault_attempt_report", "forgia_vault_contract_export", "forgia_vault_lifecycle_set"}},
		mcp.RoleCoordinator: {[]string{"forgia_vault_attempt_open", "forgia_vault_attempt_decide", "forgia_vault_sdd_finalize", "forgia_vault_lifecycle_set", "forgia_vault_status"}, nil},
	} {
		out, wired, marker := serveRole(t, role, list, hidden)
		if wired != 0 {
			t.Errorf("%s: WireProviders called %d times", role, wired)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%s: the sentinel provider was spawned", role)
		}
		names := toolNamesOf(t, out)
		set := map[string]bool{}
		for _, n := range names {
			set[n] = true
			if !strings.HasPrefix(n, "forgia_vault_") {
				t.Errorf("%s: a non-vault tool is visible: %s", role, n)
			}
		}
		for _, n := range want.has {
			if !set[n] {
				t.Errorf("%s lacks %s", role, n)
			}
		}
		for _, n := range want.lacks {
			if set[n] {
				t.Errorf("%s must not see %s", role, n)
			}
		}
		if role != mcp.RoleCoordinator && !strings.Contains(out, `"error"`) {
			t.Errorf("%s: a hidden tool call must be a protocol error: %s", role, out)
		}
	}
}

// Without a role the ordinary server still wires providers (unchanged).
func TestServeWithoutRoleStillWiresProviders(t *testing.T) {
	_, wired, marker := serveRole(t, "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if wired != 1 {
		t.Fatalf("wired %d", wired)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("positive control: the sentinel should launch: %v", err)
	}
}
