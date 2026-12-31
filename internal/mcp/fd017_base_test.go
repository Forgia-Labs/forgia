package mcp

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-001, case C-01: in an unmanaged vault the result of
// authoring_context is byte-identical to the base, for every kind.
//
// The goldens under testdata/fd017-base were written by this same test, run
// with FORGIA_FD017_CAPTURE set on an export of the base commit 00653d2 (the
// code before FD-017); tests/testdata/fd017-base/capture.sh does that. This
// file therefore uses only what the base has, and its fixture is written here
// file by file so that it does not depend on the embedded vault template.

// fd017Golden compares got with a golden of the base or, in capture mode,
// writes it.
func fd017Golden(t *testing.T, name string, got []byte) {
	t.Helper()
	if dir := os.Getenv("FORGIA_FD017_CAPTURE"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(filepath.Join("testdata", "fd017-base", name))
	if err != nil {
		t.Fatalf("golden of the base: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the base (%d bytes, base %d bytes)\n--- got\n%.2000s\n--- base\n%.2000s", name, len(got), len(want), got, want)
	}
}

// fd017UnmanagedVault writes a small unmanaged vault: a Dev Guide in its
// three directories, the architecture slots, contexts and templates.
func fd017UnmanagedVault(t *testing.T, root string) {
	t.Helper()
	files := map[string]string{
		".forgia/constitution.md":                        "---\nproject_name: Base vault\ndocument_language: en\n---\n# Constitution\n\nRule one.\n",
		".forgia/guardrails/deny.toml":                   "[read]\npatterns = [\"**/secret-*.md\"]\n",
		".forgia/dev-guide/top.md":                       "# Top guide\n",
		".forgia/dev-guide/coding-conventions.md":        "# Coding conventions\n\nUse <angle> & \"quotes\".\n",
		".forgia/dev-guide/notes.txt":                    "not a guide\n",
		".forgia/dev-guide/principles/clean-code.md":     "# Clean code\n",
		".forgia/dev-guide/principles/solid.md":          "# SOLID\n",
		".forgia/dev-guide/lang/go.md":                   "# Go\n",
		".forgia/dev-guide/lang/shell.md":                "# Shell — set -euo pipefail\n",
		".forgia/architecture/system-context.yaml":       "name: Base\ndescription: d\nactors: []\n",
		".forgia/architecture/containers.yaml":           "containers: []\n",
		".forgia/architecture/technology-decisions.yaml": "decisions: []\n",
		".forgia/architecture/quality-attributes.yaml":   "attributes: []\n",
		".forgia/architecture/constraints.yaml":          "constraints: []\n",
		".forgia/architecture/glossary.yaml":             "terms: []\n",
		".forgia/contexts/_template.yaml":                "name: \"\"\n",
		".forgia/contexts/billing.yaml":                  "name: billing\n",
		".forgia/fd/_templates/fd-template.md":           "# FD template\n",
		".forgia/sdd/_templates/sdd-template.md":         "# SDD template\n",
		".forgia/sdd/_templates/sdd-template.yaml":       "meta: {}\n",
	}
	for rel, content := range files {
		write(t, root, rel, content)
	}
}

func TestFD017AuthoringContextUnmanagedEqualsBase(t *testing.T) {
	s, err := vault.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	fd017UnmanagedVault(t, s.RootPath())
	p := NewVaultProvider(s, ModeAuthoring, nil)
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"architecture", map[string]any{"kind": "architecture"}},
		{"fd", map[string]any{"kind": "fd"}},
		{"sdd", map[string]any{"kind": "sdd"}},
		{"contract", map[string]any{"kind": "contract"}},
		// refusals keep their code and text too
		{"error-kind", map[string]any{"kind": "other"}},
		{"error-no-kind", map[string]any{}},
		{"error-argument", map[string]any{"kind": "fd", "path": "/etc/passwd"}},
	} {
		res, err := p.Call(context.Background(), "authoring_context", c.args)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		env := res.(map[string]any)
		text := env["content"].([]map[string]any)[0]["text"].(string)
		if isErr, _ := env["isError"].(bool); isErr {
			text = "isError\n" + text
		}
		fd017Golden(t, "authoring-context-"+c.name+".json", []byte(text))
	}
	// the calls wrote nothing and created no entry
	if _, err := os.Lstat(filepath.Join(s.RootPath(), ".forgia", "steering")); !os.IsNotExist(err) {
		t.Fatalf("authoring_context created .forgia/steering: %v", err)
	}
}
