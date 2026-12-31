package vault

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"
)

// FD-017 SDD-001, case I-07: FileVault.Init creates no dev-guide directory in
// a managed vault (one that holds steering.toml); in an unmanaged vault it
// creates the directories of the base.

// baseInitDirs are the directories FileVault.Init creates at the base commit
// 00653d2, listed here by hand from that code.
var baseInitDirs = []string{
	"architecture", "architecture/contexts",
	"dev-guide", "dev-guide/lang", "dev-guide/principles",
	"fd", "fd/_templates",
	"guardrails",
	"logs",
	"ops", "ops/_templates",
	"sdd", "sdd/_templates",
}

func dirsBelow(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(root, p); d.IsDir() && rel != "." {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func initAt(t *testing.T, forgiaDir string) {
	t.Helper()
	fv := &FileVault{dir: forgiaDir, logger: slog.With("component", "vault-test")}
	if err := fv.Init(context.Background(), InitOptions{ProjectName: "p"}); err != nil {
		t.Fatal(err)
	}
}

func TestFileVaultInitUnmanagedCreatesTheBaseDirectories(t *testing.T) {
	forgiaDir := filepath.Join(t.TempDir(), ".forgia")
	if err := os.MkdirAll(forgiaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initAt(t, forgiaDir)
	if got := dirsBelow(t, forgiaDir); !slices.Equal(got, baseInitDirs) {
		t.Fatalf("directories of an unmanaged vault\n got %v\nwant %v", got, baseInitDirs)
	}
	for _, f := range []string{"constitution.md", "guardrails/deny.toml"} {
		if _, err := os.Stat(filepath.Join(forgiaDir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	// a second Init changes nothing
	initAt(t, forgiaDir)
	if got := dirsBelow(t, forgiaDir); !slices.Equal(got, baseInitDirs) {
		t.Fatalf("after a second Init: %v", got)
	}
}

func TestFileVaultInitManagedCreatesNoDevGuide(t *testing.T) {
	forgiaDir := filepath.Join(t.TempDir(), ".forgia")
	if err := os.MkdirAll(forgiaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// managed: the manifest exists (its content is not read here)
	if err := os.WriteFile(filepath.Join(forgiaDir, "steering.toml"), []byte("schema = \"forgia.steering-project/v1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initAt(t, forgiaDir)
	want := slices.DeleteFunc(slices.Clone(baseInitDirs), func(d string) bool {
		return d == "dev-guide" || d == "dev-guide/lang" || d == "dev-guide/principles"
	})
	if got := dirsBelow(t, forgiaDir); !slices.Equal(got, want) {
		t.Fatalf("directories of a managed vault\n got %v\nwant %v", got, want)
	}
	if _, err := os.Lstat(filepath.Join(forgiaDir, "dev-guide")); !os.IsNotExist(err) {
		t.Fatalf("Init created dev-guide in a managed vault: %v", err)
	}
	// InitVault (the opener used with a project directory) behaves the same
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".forgia"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".forgia", "steering.toml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InitVault(context.Background(), project, InitOptions{ProjectName: "p"}); err != nil {
		t.Fatal(err)
	}
	if got := dirsBelow(t, filepath.Join(project, ".forgia")); !slices.Equal(got, want) {
		t.Fatalf("InitVault in a managed vault: %v", got)
	}
	// a Dev Guide that is already there is left alone
	if err := os.MkdirAll(filepath.Join(forgiaDir, "dev-guide", "lang"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(forgiaDir, "dev-guide", "lang", "go.md"), []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initAt(t, forgiaDir)
	if b, err := os.ReadFile(filepath.Join(forgiaDir, "dev-guide", "lang", "go.md")); err != nil || string(b) != "kept\n" {
		t.Fatalf("an existing Dev Guide file changed: %q %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(forgiaDir, "dev-guide", "principles")); !os.IsNotExist(err) {
		t.Fatalf("Init completed the Dev Guide of a managed vault: %v", err)
	}
}
