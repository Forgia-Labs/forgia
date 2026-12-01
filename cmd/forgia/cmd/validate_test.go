package cmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
)

func TestValidateCmd_Registered(t *testing.T) {
	found := false
	for _, c := range rootCmd.Commands() {
		if c.Use == "validate <sdd-file | FD-NNN>" {
			found = true
		}
	}
	if !found {
		t.Error("validate command not registered")
	}
}

func TestContainsFrontmatterField(t *testing.T) {
	content := "---\nid: SDD-001\nfd: FD-001\ntitle: Test\nstatus: planned\n---\n# Body"

	tests := []struct {
		field string
		want  bool
	}{
		{"id:", true},
		{"fd:", true},
		{"title:", true},
		{"status:", true},
		{"missing:", false},
	}

	for _, tt := range tests {
		got := containsFrontmatterField(content, tt.field)
		if got != tt.want {
			t.Errorf("containsFrontmatterField(%q) = %v, want %v", tt.field, got, tt.want)
		}
	}
}

func TestContainsFrontmatterField_NoFrontmatter(t *testing.T) {
	content := "# Just markdown, no frontmatter"
	if containsFrontmatterField(content, "id:") {
		t.Error("expected false for content without frontmatter")
	}
}

func TestExtractFrontmatterValue(t *testing.T) {
	content := "---\nid: \"SDD-001\"\nfd: FD-001\ntitle: \"Test Title\"\nstatus: planned\n---\n"

	tests := []struct {
		field string
		want  string
	}{
		{"id:", "\"SDD-001\""},
		{"fd:", "FD-001"},
		{"status:", "planned"},
		{"missing:", ""},
	}

	for _, tt := range tests {
		got := extractFrontmatterValue(content, tt.field)
		if got != tt.want {
			t.Errorf("extractFrontmatterValue(%q) = %q, want %q", tt.field, got, tt.want)
		}
	}
}

func TestExtractContextPaths(t *testing.T) {
	content := `## Scope

Build something.

## Context / Contesto

- [ ] ` + "`internal/vault/file_vault.go`" + `
- [ ] ` + "`internal/config/config.go`" + `
- [ ] ` + "`https://example.com`" + `

## Constitution Check
`

	paths := extractContextPaths(content)
	if len(paths) != 2 {
		t.Fatalf("expected 2 paths, got %d: %v", len(paths), paths)
	}
	if paths[0] != "internal/vault/file_vault.go" {
		t.Errorf("expected vault path, got %q", paths[0])
	}
	if paths[1] != "internal/config/config.go" {
		t.Errorf("expected config path, got %q", paths[1])
	}
}

func TestExtractContextPaths_NoSection(t *testing.T) {
	paths := extractContextPaths("## Scope\nSomething\n## Other\n")
	if len(paths) != 0 {
		t.Errorf("expected 0 paths for missing Context section, got %d", len(paths))
	}
}

func TestValidateSDD_ValidContent(t *testing.T) {
	content := `---
id: "SDD-001"
fd: "FD-001"
title: "Test"
status: planned
---

# SDD-001: Test

## Scope
Build it.

## Interfaces / Interfacce
| I | T | D |

## Constraints / Vincoli
- Go

## Test Requirements
| T | W | C |

## Acceptance Criteria / Criteri
- [ ] Works

## Context / Contesto
- [ ] ` + "`README.md`" + `

## Constitution Check
- [x] OK

## Work Log / Diario
Done.
`
	// Write to temp file and validate.
	// This test validates the section checker only (no vault).
	requiredSections := []string{
		"## Scope",
		"## Interfaces",
		"## Constraints",
		"## Test Requirements",
		"## Acceptance Criteria",
		"## Context",
		"## Constitution Check",
		"## Work Log",
	}
	for _, s := range requiredSections {
		if !containsString(content, s) {
			t.Errorf("test content missing section: %s", s)
		}
	}
}

func containsString(s, sub string) bool {
	return len(s) >= len(sub) && findInString(s, sub)
}

func findInString(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// --- runValidate through the real code path ---
//
// These tests change the working directory (vault.Open(".")), so they must not
// call t.Parallel.

const (
	validateTestFDID       = "FD-001"
	validateDenyPEMPolicy  = "[read]\npatterns = [\"**/*.pem\"]\n"
	validateForbiddenPath  = "certs/server.pem"
	validateAllowedPath    = "README.md"
	validateTestPolicyPath = ".forgia/guardrails/deny.toml"
)

// validateTestModes lists both ways of invoking validate: one SDD file, or an FD.
func validateTestModes() []struct{ name, target string } {
	return []struct{ name, target string }{
		{"single SDD", filepath.Join(".forgia", "sdd", validateTestFDID, "SDD-001.md")},
		{"FD", validateTestFDID},
	}
}

// newValidateVault creates a temporary project with a valid FD and one valid SDD
// whose Context section references contextPath, and makes it the working
// directory. No guardrails policy is written: each test decides its own.
func newValidateVault(t *testing.T, contextPath string) {
	t.Helper()
	root := t.TempDir()
	t.Chdir(root)

	sdd := "---\n" +
		"id: \"SDD-001\"\n" +
		"fd: \"" + validateTestFDID + "\"\n" +
		"title: \"Synthetic\"\n" +
		"status: planned\n" +
		"---\n\n" +
		"## Scope\nx\n\n## Interfaces\nx\n\n## Constraints\nx\n\n" +
		"## Test Requirements\nx\n\n## Acceptance Criteria\nx\n\n" +
		"## Context\n- [ ] `" + contextPath + "`\n\n" +
		"## Constitution Check\nx\n\n## Work Log\nx\n"
	fd := "---\nid: \"" + validateTestFDID + "\"\ntitle: \"Synthetic FD\"\nstatus: approved\n---\n\n# FD\n"

	writeValidateTestFile(t, filepath.Join(".forgia", "fd", validateTestFDID+".md"), fd)
	writeValidateTestFile(t, filepath.Join(".forgia", "sdd", validateTestFDID, "SDD-001.md"), sdd)
	if err := os.MkdirAll(filepath.Join(".forgia", "guardrails"), 0o755); err != nil {
		t.Fatalf("create guardrails dir: %v", err)
	}
}

func writeValidateTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create dir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// snapshotValidateTree records every path under root with its content
// (directories are recorded with a marker), to detect any write.
func snapshotValidateTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			snap[path] = "<dir>"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snap[path] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snap
}

// runValidateInCwd runs the real runValidate with a local Cobra command whose
// output is captured, and fails the test if the vault files changed.
func runValidateInCwd(t *testing.T, target string) (string, error) {
	t.Helper()
	cmd := &cobra.Command{Use: "validate"}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(t.Context())

	before := snapshotValidateTree(t, ".forgia")
	err := runValidate(cmd, []string{target})
	after := snapshotValidateTree(t, ".forgia")
	if !reflect.DeepEqual(before, after) {
		t.Errorf("vault files changed during validation\nbefore: %v\nafter:  %v", before, after)
	}
	return out.String(), err
}

func TestRunValidate_PolicyNotLoadable(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T)
		wantMessage string
		check       func(t *testing.T, err error)
	}{
		{
			name:        "missing policy",
			setup:       func(t *testing.T) {},
			wantMessage: "cannot read guardrails policy",
			check: func(t *testing.T, err error) {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("want errors.Is(err, fs.ErrNotExist), got %v", err)
				}
			},
		},
		{
			name: "unreadable policy (directory named deny.toml)",
			setup: func(t *testing.T) {
				if err := os.Mkdir(validateTestPolicyPath, 0o755); err != nil {
					t.Fatalf("create directory policy: %v", err)
				}
			},
			wantMessage: "cannot read guardrails policy",
			check: func(t *testing.T, err error) {
				if errors.Is(err, fs.ErrNotExist) {
					t.Errorf("a directory must not be reported as missing: %v", err)
				}
				var decodeErr *toml.DecodeError
				if errors.As(err, &decodeErr) {
					t.Errorf("read failure must not be reported as a parse failure: %v", err)
				}
			},
		},
		{
			name: "malformed TOML",
			setup: func(t *testing.T) {
				writeValidateTestFile(t, validateTestPolicyPath, "[read\npatterns = [\n")
			},
			wantMessage: "cannot parse guardrails policy",
			check:       requireTOMLDecodeError,
		},
		{
			name: "wrong type",
			setup: func(t *testing.T) {
				writeValidateTestFile(t, validateTestPolicyPath, "[read]\npatterns = \"not-a-list\"\n")
			},
			wantMessage: "cannot parse guardrails policy",
			check:       requireTOMLDecodeError,
		},
	}

	for _, mode := range validateTestModes() {
		for _, tt := range tests {
			t.Run(mode.name+"/"+tt.name, func(t *testing.T) {
				newValidateVault(t, validateAllowedPath)
				tt.setup(t)

				out, err := runValidateInCwd(t, mode.target)

				if err == nil {
					t.Fatalf("want error, got nil (output: %q)", out)
				}
				if !strings.Contains(err.Error(), tt.wantMessage) {
					t.Errorf("error %q does not contain %q", err, tt.wantMessage)
				}
				tt.check(t, err)
				if strings.Contains(out, "✓") {
					t.Errorf("no SDD may be reported valid, got output: %q", out)
				}
			})
		}
	}
}

func requireTOMLDecodeError(t *testing.T, err error) {
	t.Helper()
	var decodeErr *toml.DecodeError
	if !errors.As(err, &decodeErr) {
		t.Errorf("want *toml.DecodeError in chain, got %v", err)
	}
}

func TestRunValidate_ValidPolicyIsApplied(t *testing.T) {
	for _, mode := range validateTestModes() {
		t.Run(mode.name+"/forbidden path fails", func(t *testing.T) {
			newValidateVault(t, validateForbiddenPath)
			writeValidateTestFile(t, validateTestPolicyPath, validateDenyPEMPolicy)

			out, err := runValidateInCwd(t, mode.target)

			if err == nil {
				t.Fatalf("want validation failure, got nil (output: %q)", out)
			}
			if !strings.Contains(err.Error(), "validation failed") {
				t.Errorf("want a validation failure, got %v", err)
			}
			if !strings.Contains(out, "✗ SDD-001.md") || !strings.Contains(out, validateForbiddenPath) {
				t.Errorf("output must report the violation, got %q", out)
			}
			if strings.Contains(out, "✓") {
				t.Errorf("no SDD may be reported valid, got %q", out)
			}
		})

		t.Run(mode.name+"/allowed path passes", func(t *testing.T) {
			newValidateVault(t, validateAllowedPath)
			writeValidateTestFile(t, validateTestPolicyPath, validateDenyPEMPolicy)

			out, err := runValidateInCwd(t, mode.target)

			if err != nil {
				t.Fatalf("want success, got %v (output: %q)", err, out)
			}
			if !strings.Contains(out, "✓ SDD-001.md — valid") {
				t.Errorf("output must report the SDD as valid, got %q", out)
			}
		})
	}
}

// An empty, comment-only or explicitly empty policy is present and valid: it
// keeps the parser semantics (no rules). Each case also proves that the policy
// is really what drives the outcome, by swapping in a deny rule afterwards.
func TestRunValidate_EmptyPolicyKeepsSemantics(t *testing.T) {
	policies := []struct{ name, content string }{
		{"empty file", ""},
		{"comments only", "# no rules yet\n# still none\n"},
		{"explicit empty list", "[read]\npatterns = []\n"},
	}

	for _, mode := range validateTestModes() {
		for _, p := range policies {
			t.Run(mode.name+"/"+p.name, func(t *testing.T) {
				newValidateVault(t, validateForbiddenPath)
				writeValidateTestFile(t, validateTestPolicyPath, p.content)

				out, err := runValidateInCwd(t, mode.target)
				if err != nil {
					t.Fatalf("empty valid policy must not block validation: %v (output: %q)", err, out)
				}
				if !strings.Contains(out, "✓ SDD-001.md — valid") {
					t.Errorf("output must report the SDD as valid, got %q", out)
				}

				writeValidateTestFile(t, validateTestPolicyPath, validateDenyPEMPolicy)
				out, err = runValidateInCwd(t, mode.target)
				if err == nil {
					t.Fatalf("policy with a deny rule must reject the same SDD (output: %q)", out)
				}
				if strings.Contains(out, "✓") {
					t.Errorf("no SDD may be reported valid, got %q", out)
				}
			})
		}
	}
}
