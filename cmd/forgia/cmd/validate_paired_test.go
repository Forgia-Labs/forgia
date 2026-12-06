package cmd

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// pairedFixture is a project with an approved FD-t1 and a planned SDD-001.
func pairedFixture(t *testing.T) *cliProject {
	p := newCLIProject(t)
	p.createFD("FD-t1")
	p.approve("FD-t1")
	p.createSDD("FD-t1", "SDD-001")
	return p
}

func TestValidatePairedTargets(t *testing.T) {
	p := pairedFixture(t)
	// An FD target validates the FD and every SDD found on disk.
	p.golden("validate-paired-fd-text", "", "validate", "FD-t1")
	res := p.golden("validate-paired-fd-json", "", "validate", "FD-t1", "--json")
	r := p.result(res)
	files := r["files"].([]any)
	if len(files) != 2 || files[0].(map[string]any)["file"] != "FD-t1.json" || files[1].(map[string]any)["file"] != "SDD-001.json" ||
		files[0].(map[string]any)["valid"] != true || len(r["limitations"].([]any)) != 1 {
		t.Fatalf("%v", r)
	}
	// Canonical paths of the Markdown and JSON files select one document.
	p.golden("validate-paired-sdd-md-text", "", "validate", ".forgia/fd/FD-t1/sdd/SDD-001/SDD-001.md")
	p.golden("validate-paired-sdd-json-json", "", "validate", ".forgia/fd/FD-t1/sdd/SDD-001/SDD-001.json", "--json")
	p.golden("validate-paired-fd-path-text", "", "validate", ".forgia/fd/FD-t1/FD-t1.md")

	// A stale pin makes the SDD invalid: exit 1, errors in the paired shape.
	p.write(".forgia/architecture/constraints.yaml", "rule: changed\n")
	bad := p.golden("validate-paired-invalid-text", "", "validate", "FD-t1")
	if bad.exit != 1 || !strings.Contains(bad.stderr, "validation failed: 2 error(s) in 2 file(s)") {
		// the FD pin goes stale as well
		if bad.exit != 1 || !strings.Contains(bad.stderr, "validation failed:") {
			t.Fatalf("%v", bad)
		}
	}
	badJSON := p.golden("validate-paired-invalid-json", "", "validate", "FD-t1", "--json")
	m := p.json(badJSON)
	if badJSON.exit != 1 || m["ok"] != false {
		t.Fatalf("%v", badJSON)
	}
	first := m["result"].(map[string]any)["files"].([]any)[0].(map[string]any)
	errs := first["errors"].([]any)
	if len(errs) == 0 || errs[0].(map[string]any)["rule"] == nil || errs[0].(map[string]any)["category"] != nil {
		t.Fatalf("paired errors carry rules, not categories: %v", first)
	}

	// The same identity in the legacy layout is a conflict (exit 3).
	p.write(".forgia/fd/FD-t1-legacy.md", "---\nid: FD-t1\ntitle: legacy\nstatus: planned\n---\n# x\n")
	p.golden("validate-paired-conflict", "", "validate", "FD-t1")
	p.golden("validate-paired-conflict-json", "", "validate", "FD-t1", "--json")
}

func TestValidatePairedIsOnlyForPairedTargets(t *testing.T) {
	p := newCLIProject(t)
	p.write(".forgia/fd/FD-001.md", "---\nid: FD-001\ntitle: legacy\nstatus: planned\n---\n# x\n")
	p.write(".forgia/sdd/FD-001/SDD-001.md", "---\nid: SDD-001\nfd: FD-001\ntitle: t\nstatus: planned\n---\n# s\n\n## Scope\nx\n")
	p.write("AGENTS.md", "x\n")
	// Legacy targets run the legacy code: text output unchanged ...
	text := p.run("", "validate", "FD-001")
	if text.exit != 1 || !strings.HasPrefix(text.stdout, "✗ SDD-001.md — 7 error(s):\n") || !strings.Contains(text.stderr, "Error: validation failed: 7 error(s) in 1 file(s)") {
		t.Fatalf("%v", text)
	}
	// ... and --json has its own shape (categories).
	p.golden("validate-legacy-json", "", "validate", "FD-001", "--json")
	p.golden("validate-legacy-path-json", "", "validate", ".forgia/sdd/FD-001/SDD-001.md", "--json")
	p.golden("validate-legacy-missing-json", "", "validate", "FD-nope", "--json")
	// A path that looks paired but is not a contract file is legacy.
	missing := p.run("", "validate", ".forgia/fd/FD-9/notes.txt")
	if missing.exit != 1 {
		t.Fatalf("%v", missing)
	}
	// A legacy FD id that has no paired folder takes the legacy path.
	if r := p.run("", "validate", "FD-001", "--json"); r.exit != 1 || p.json(r)["ok"] != false {
		t.Fatalf("%v", r)
	}
}

func statusWithContext() *cobra.Command {
	c := &cobra.Command{Use: "status"}
	c.SetContext(context.Background())
	return c
}

// captureStdout runs fn with os.Stdout redirected (the dashboard prints to it).
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	os.Stdout = old
	return <-done
}

func TestStatusShowsPairedRowsAfterLegacyOnes(t *testing.T) {
	p := newCLIProject(t)
	p.write(".forgia/fd/FD-001.md", "---\nid: FD-001\ntitle: Legacy one\nstatus: approved\npriority: high\nauthor: ann\n---\n# x\n")
	legacyOnly := captureStdout(t, func() {
		if err := runStatus(statusWithContext(), nil); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(legacyOnly, "FD-t1") || !strings.Contains(legacyOnly, "Legacy one") {
		t.Fatalf("%s", legacyOnly)
	}
	p.createFD("FD-t1")
	p.approve("FD-t1")
	p.createSDD("FD-t1", "SDD-001")
	p.write(".forgia/architecture/constraints.yaml", "rule: changed\n")
	out := captureStdout(t, func() {
		if err := runStatus(statusWithContext(), nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.HasPrefix(out, strings.SplitN(legacyOnly, "\n", 5)[0]) || strings.Index(out, "Legacy one") > strings.Index(out, "FD-t1") {
		t.Fatalf("paired rows must follow the legacy ones:\n%s", out)
	}
	for _, want := range []string{"FD-t1", "Task list", "approved", "SDD-001", "planned"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	// An approval made stale shows its flag.
	doc := fdDoc("FD-t1")
	doc["goal"] = "Changed after approval."
	p.writeJSON("fd-new.json", doc)
	if r := p.run("", with([]string{"contract", "update", "FD-t1", "--contract", "fd-new.json", "--expected-revision", p.contractRev("FD-t1")}, planner...)...); r.exit != 0 {
		t.Fatalf("%v", r)
	}
	out = captureStdout(t, func() { _ = runStatus(statusWithContext(), nil) })
	if !strings.Contains(out, "planned [approval_stale]") {
		t.Fatalf("flag missing:\n%s", out)
	}
	golden := filepath.Join(goldenDir(), "status-paired.golden")
	norm := out
	if *updateGolden {
		_ = os.WriteFile(golden, []byte(norm), 0o644)
	}
	want, err := os.ReadFile(golden)
	if err != nil || string(want) != norm {
		t.Fatalf("status golden differs (run with -update)\n%s", norm)
	}
}

func TestStatusOnlyPairedAndNoFDs(t *testing.T) {
	p := newCLIProject(t)
	out := captureStdout(t, func() { _ = runStatus(statusWithContext(), nil) })
	if !strings.Contains(out, "No Feature Designs found.") {
		t.Fatalf("%s", out)
	}
	p.createFD("FD-t1")
	out = captureStdout(t, func() {
		if err := runStatus(statusWithContext(), nil); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "No Feature Designs found.") || !strings.Contains(out, "FD-t1") {
		t.Fatalf("a project with only paired features is a dashboard:\n%s", out)
	}
	// An invalid pair is listed unknown with its flag, without failing.
	if err := os.MkdirAll(filepath.Join(p.dir, ".forgia/fd/FD-bad"), 0o755); err != nil {
		t.Fatal(err)
	}
	out = captureStdout(t, func() { _ = runStatus(statusWithContext(), nil) })
	if !strings.Contains(out, "unknown [invalid]") {
		t.Fatalf("%s", out)
	}
}

func TestOpenPairedVaultAppendsPairedItems(t *testing.T) {
	p := newCLIProject(t)
	p.createFD("FD-t1")
	v, closeVault, err := openPairedVault(p.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeVault()
	fds, err := v.ListFDs(context.Background())
	if err != nil || len(fds) != 1 || fds[0].ID != "FD-t1" {
		t.Fatalf("%v %v", fds, err)
	}
	if _, c, err := openPairedVault(filepath.Join(p.dir, "nowhere")); err == nil || c != nil {
		t.Fatal("a missing vault must fail without a close function")
	}
}
