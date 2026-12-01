package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func serveFlagsCmd(args ...string) (*cobra.Command, error) {
	c := &cobra.Command{Use: "serve"}
	addServeFlags(c)
	return c, c.ParseFlags(args)
}

func TestParseServeOptionsFlagCombinations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cases := []struct {
		name    string
		args    []string
		wantErr string
		wantAut bool
	}{
		{"neither", nil, "", false},
		{"both", []string{"--project-root", root, "--authoring"}, "", true},
		{"authoring only", []string{"--authoring"}, "requires an explicit --project-root", false},
		{"root only", []string{"--project-root", root}, "requires --authoring", false},
		{"empty root", []string{"--project-root", "", "--authoring"}, "must not be empty", false},
		{"blank root", []string{"--project-root", "  ", "--authoring"}, "must not be empty", false},
		{"explicit false", []string{"--project-root", root, "--authoring=false"}, "requires --authoring", false},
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
			if err != nil || opts.authoring != tc.wantAut {
				t.Fatalf("opts %+v err %v", opts, err)
			}
		})
	}
}

func TestServeAuthoringRejectsBadRootsWithoutWrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	file := filepath.Join(dir, "f")
	_ = os.WriteFile(file, nil, 0o600)
	for _, root := range []string{missing, file, "/"} {
		err := serveAuthoring(context.Background(), root, strings.NewReader(""), &bytes.Buffer{})
		if err == nil {
			t.Errorf("root %q should fail", root)
		}
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("missing root was created")
	}
	// A vault entry that is a symlink fails startup without following it.
	proj := t.TempDir()
	_ = os.Symlink(proj, filepath.Join(proj, ".forgia"))
	if err := serveAuthoring(context.Background(), proj, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("symlink vault must fail startup")
	}
	// An existing vault with a malformed policy fails startup with the cause.
	bad := t.TempDir()
	_ = os.MkdirAll(filepath.Join(bad, ".forgia/guardrails"), 0o755)
	_ = os.WriteFile(filepath.Join(bad, ".forgia/guardrails/deny.toml"), []byte("[read\n"), 0o644)
	err := serveAuthoring(context.Background(), bad, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("want malformed policy error, got %v", err)
	}
}

func TestServeAuthoringAbsentVaultServesProtocolOnly(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()
	var out bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"forgia_vault_fd_list","arguments":{}}}` + "\n")
	if err := serveAuthoring(context.Background(), proj, in, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"forgia_vault_init", "forgia_vault_authoring_context", "vault_not_initialized"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in %s", want, s)
		}
	}
	if strings.Contains(s, "forgia_vault_status") {
		t.Error("authoring catalog leaked an ordinary tool")
	}
	if entries, _ := os.ReadDir(proj); len(entries) != 0 {
		t.Fatalf("serving wrote files: %v", entries)
	}
}

// sentinelProject builds an ordinary-mode project whose config names a
// sentinel provider executable that records when it is launched.
func sentinelProject(t *testing.T, policy *string) (proj, marker string) {
	t.Helper()
	proj = t.TempDir()
	marker = filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "sentinel")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	forgia := filepath.Join(proj, ".forgia")
	_ = os.MkdirAll(filepath.Join(forgia, "guardrails"), 0o755)
	cfg := "[mcp.providers.sentinel]\ncommand = \"" + script + "\"\nnamespace = \"sentinel\"\n"
	_ = os.WriteFile(filepath.Join(forgia, "config.toml"), []byte(cfg), 0o644)
	if policy != nil {
		_ = os.WriteFile(filepath.Join(forgia, "guardrails/deny.toml"), []byte(*policy), 0o644)
	}
	return proj, marker
}

func TestServeOrdinaryLoadsPolicyBeforeStartingProviders(t *testing.T) {
	bad := "[read\n"
	wrong := "[read]\npatterns = \"x\"\n"
	for name, policy := range map[string]*string{"missing": nil, "malformed": &bad, "wrong type": &wrong} {
		t.Run(name, func(t *testing.T) {
			proj, marker := sentinelProject(t, policy)
			t.Chdir(proj)
			err := serveOrdinary(context.Background(), strings.NewReader(""), &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "guardrails policy") {
				t.Fatalf("want policy startup error, got %v", err)
			}
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Fatal("sentinel provider ran despite invalid policy")
			}
		})
	}
	t.Run("valid empty policy keeps parser semantics", func(t *testing.T) {
		empty := "# comment only\n"
		proj, marker := sentinelProject(t, &empty)
		t.Chdir(proj)
		if err := serveOrdinary(context.Background(), strings.NewReader(""), &bytes.Buffer{}); err != nil {
			t.Fatalf("empty policy must start: %v", err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("positive control: sentinel should have launched with a valid policy: %v", err)
		}
	})
}
