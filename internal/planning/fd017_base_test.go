package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-001, case K-01: in an unmanaged vault the composed context of
// `forgia skill` (text, Inputs and size warnings) is byte-identical to the
// base, for every shell method.
//
// The goldens under testdata/fd017-base were written by this same test, run
// with FORGIA_FD017_CAPTURE set on an export of the base commit 00653d2 (the
// code before FD-017); tests/testdata/fd017-base/capture.sh does that. This
// file therefore uses only what the base has.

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

// fd017UnmanagedProject is an unmanaged vault with a Dev Guide (one guide
// denied by the policy, one too large), architecture, contexts and overview
// files.
func fd017UnmanagedProject(t *testing.T) *project {
	t.Helper()
	p := newProject(t)
	p.write(".forgia/dev-guide/top.md", "TOP-LEVEL-GUIDE (not part of the composed context)")
	p.write(".forgia/dev-guide/principles/clean-code.md", "# Clean code\n")
	p.write(".forgia/dev-guide/principles/solid.md", "# SOLID\n")
	p.write(".forgia/dev-guide/principles/denied-x.md", "DENIED")
	p.write(".forgia/dev-guide/lang/go.md", "# Go — conventions\n")
	p.write(".forgia/dev-guide/lang/big.md", strings.Repeat("b", MaxFileBytes+1))
	p.write(".forgia/dev-guide/lang/notes.txt", "not a guide")
	p.write(".forgia/architecture/system-context.yaml", "name: Base\n")
	p.write(".forgia/architecture/secret.yaml", "DENIED")
	p.write(".forgia/contexts/billing.yaml", "name: billing\n")
	p.write("README.md", "# Project <readme> & more\n")
	p.write("go.mod", "module example.test/base\n")
	p.write("docs/ARCHITECTURE.md", "DENIED by docs/**")
	return p
}

func TestFD017ComposeContextUnmanagedEqualsBase(t *testing.T) {
	p := fd017UnmanagedProject(t)
	s, err := vault.OpenStore(p.root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, m := range ShellMethods() {
		got, err := ComposeContext(context.Background(), s, m.Context())
		if err != nil {
			t.Fatalf("%s: %v", m.Name, err)
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", " ")
		if err := enc.Encode(map[string]any{"text": got.Text, "inputs": got.Inputs, "warnings": got.Warnings}); err != nil {
			t.Fatal(err)
		}
		fd017Golden(t, "compose-"+m.Name+".json", buf.Bytes())
	}
}
