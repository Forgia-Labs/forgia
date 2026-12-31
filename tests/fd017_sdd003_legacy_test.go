package e2e

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/boardsync"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/skill"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-003, case A-39: the legacy document writers and arch_init give
// the same results and write the same bytes as before they took the vault
// lock. The golden file was captured from the code at the base of SDD-003
// (commit 00653d2 with the SDD-001 and SDD-002 change sets), before any of
// those writers was changed, by running this test with
// FORGIA_FD017_CAPTURE=1. The only new entry since is the lock file.

const fd017LegacyGolden = "testdata/fd017-sdd003/legacy-writers.golden"

// fd017CodeProvider is the "code" provider that arch_init wraps.
type fd017CodeProvider struct{ result map[string]any }

func (p *fd017CodeProvider) Name() string { return "code" }
func (p *fd017CodeProvider) Tools() []mcp.ToolDefinition {
	return []mcp.ToolDefinition{{Name: "get_architecture", Namespace: "code"}}
}
func (p *fd017CodeProvider) Healthy() bool               { return true }
func (p *fd017CodeProvider) Start(context.Context) error { return nil }
func (p *fd017CodeProvider) Stop() error                 { return nil }
func (p *fd017CodeProvider) Call(context.Context, string, map[string]any) (any, error) {
	return p.result, nil
}

// fd017ArchInit runs the arch_init skill over v with a fixed provider answer.
func fd017ArchInit(ctx context.Context, v skill.VaultReader, result map[string]any) error {
	providers := mcp.NewProviderRegistry()
	providers.Register(&fd017CodeProvider{result: result})
	reg := skill.NewRegistry()
	if err := skill.RegisterCompositeSkills(reg, providers, v); err != nil {
		return err
	}
	s, ok := reg.Get("arch_init")
	if !ok {
		return fmt.Errorf("arch_init is not registered")
	}
	exec, ok := s.(interface {
		Execute(context.Context, map[string]any) (any, error)
	})
	if !ok {
		return fmt.Errorf("arch_init cannot be executed")
	}
	_, err := exec.Execute(ctx, map[string]any{})
	return err
}

// fd017LegacyOps runs every legacy writer once over a fresh vault in dir and
// returns the result of each operation, one line each.
func fd017LegacyOps(t *testing.T, dir string) []string {
	t.Helper()
	ctx := context.Background()
	var out []string
	note := func(what string, err error) {
		line := what + ": ok"
		if err != nil {
			line = what + ": " + strings.ReplaceAll(err.Error(), dir, "<root>")
		}
		out = append(out, line)
	}
	v, err := vault.InitVault(ctx, dir, vault.InitOptions{ProjectName: "legacy", Author: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	fv := v.(*vault.FileVault)
	fd := func(id string, competes ...string) *vault.FD {
		return &vault.FD{ID: id, Title: "Feature " + id, Status: vault.FDPlanned, Priority: "high", Effort: "M", Impact: "L",
			Author: "fixture", Created: "2026-03-01", Tags: []string{"x"}, UpstreamIssue: "issue-7", CompetesWith: competes}
	}
	note("CreateFD FD-aaa", v.CreateFD(ctx, fd("FD-aaa", "FD-bbb")))
	note("CreateFD FD-bbb", v.CreateFD(ctx, fd("FD-bbb")))
	note("CreateFD FD-ccc", v.CreateFD(ctx, fd("FD-ccc")))
	note("CreateFD FD-aaa again", v.CreateFD(ctx, fd("FD-aaa")))
	note("CreateFD bad id", v.CreateFD(ctx, fd("../x")))
	note("CreateSDD SDD-001", v.CreateSDD(ctx, &vault.SDD{ID: "SDD-001", FD: "FD-aaa", Title: "Step", Status: vault.SDDPlanned, Created: "2026-03-02", Scope: "Do it."}))
	note("CreateSDD SDD-001 again", v.CreateSDD(ctx, &vault.SDD{ID: "SDD-001", FD: "FD-aaa", Title: "Step", Status: vault.SDDPlanned}))

	// A body written by a person is preserved by an update.
	fdPath := filepath.Join(dir, ".forgia", "fd", "FD-aaa.md")
	data, err := os.ReadFile(fdPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fdPath, append(data, []byte("\n## Problem\n\nWritten by a person.\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := v.GetFD(ctx, "FD-aaa")
	if err != nil {
		t.Fatal(err)
	}
	got.Title = "Feature FD-aaa, renamed"
	got.Reviewed = true
	note("UpdateFD FD-aaa", v.UpdateFD(ctx, got))
	note("UpdateFD missing", v.UpdateFD(ctx, fd("FD-zzz")))
	sdd, err := v.GetSDD(ctx, "FD-aaa", "SDD-001")
	if err != nil {
		t.Fatal(err)
	}
	sdd.AssignedTo = "someone"
	note("UpdateSDD SDD-001", v.UpdateSDD(ctx, sdd))
	note("UpdateSDD missing", v.UpdateSDD(ctx, &vault.SDD{ID: "SDD-009", FD: "FD-aaa", Title: "none"}))

	adapter := boardsync.NewVaultAdapter(v)
	note("sync FD-bbb approved", adapter.UpdateStatus(ctx, "FD-bbb", "approved"))
	note("sync FD-bbb bad status", adapter.UpdateStatus(ctx, "FD-bbb", "nonsense"))
	note("sync FD-nope approved", adapter.UpdateStatus(ctx, "FD-nope", "approved"))
	note("sync SDD-001 in-progress", adapter.UpdateStatus(ctx, "SDD-001", "in-progress"))
	note("sync SDD-001 bad status", adapter.UpdateStatus(ctx, "SDD-001", "nonsense"))
	note("sync SDD-404 done", adapter.UpdateStatus(ctx, "SDD-404", "done"))

	n, err := fv.RejectCompetitors(ctx, "FD-aaa", "FD-aaa was chosen")
	note(fmt.Sprintf("RejectCompetitors FD-aaa (%d)", n), err)
	n, err = fv.RejectCompetitors(ctx, "FD-aaa", "FD-aaa was chosen")
	note(fmt.Sprintf("RejectCompetitors FD-aaa again (%d)", n), err)
	n, err = fv.RejectCompetitors(ctx, "FD-nope", "none")
	note(fmt.Sprintf("RejectCompetitors FD-nope (%d)", n), err)

	first := map[string]any{
		"system_context": map[string]any{"name": "Legacy", "description": "First description"},
		"containers":     []any{map[string]any{"name": "CLI", "technology": "Go", "purpose": "Command line"}},
	}
	note("arch_init first", fd017ArchInit(ctx, fv, first))
	second := map[string]any{
		"system_context": map[string]any{"name": "Legacy"},
		"containers": []any{
			map[string]any{"name": "CLI", "technology": "Go", "purpose": "Changed purpose"},
			map[string]any{"name": "Server", "technology": "Go", "purpose": "Serves"},
		},
	}
	note("arch_init merge", fd017ArchInit(ctx, fv, second))
	return out
}

// fd017LegacyDump renders the vault below dir: every entry with its type and
// permission bits, and the bytes of every regular file. The two lock files
// are left out: they are the stated difference.
func fd017LegacyDump(t *testing.T, dir string) string {
	t.Helper()
	var paths []string
	root := filepath.Join(dir, ".forgia")
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err == nil {
			paths = append(paths, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel == ".forgia/.authoring.lock" || rel == ".forgia/archive/.archive.lock" {
			continue
		}
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "== %s %s\n", rel, fi.Mode())
		if fi.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			b.Write(data)
			if !strings.HasSuffix(string(data), "\n") {
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

func TestFD017SDD003LegacyWritersUnchangedOutsideAMigration(t *testing.T) { // A-39
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	results := fd017LegacyOps(t, dir)
	got := strings.Join(results, "\n") + "\n" + fd017LegacyDump(t, dir)
	if os.Getenv("FORGIA_FD017_CAPTURE") == "1" {
		if err := os.MkdirAll(filepath.Dir(fd017LegacyGolden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fd017LegacyGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("captured %s", fd017LegacyGolden)
		return
	}
	want, err := os.ReadFile(fd017LegacyGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("the legacy writers changed their results or bytes.\n--- got\n%s\n--- want\n%s", got, want)
	}
	// The only new entry is the lock file, created owner-only by the first
	// writer because it was missing.
	fi, err := os.Lstat(filepath.Join(dir, ".forgia", ".authoring.lock"))
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() != 0 {
		t.Fatalf("the lock file: %v %v", fi, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".forgia", "archive")); err == nil {
		t.Fatal("the legacy writers created an archive entry")
	}
}
