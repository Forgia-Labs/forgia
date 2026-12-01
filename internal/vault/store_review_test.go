//go:build unix

package vault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
)

// within fails the test when fn does not return in time (bounded probes).
func within(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("operation did not finish within %s", d)
	}
}

func writeFDFile(t *testing.T, root, name, fm string) {
	t.Helper()
	p := filepath.Join(root, ".forgia/fd", name)
	if err := os.WriteFile(p, []byte("---\n"+fm+"---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Finding 1: nested duplicate keys and alias bombs/cycles are explicit errors.
func TestYAMLNestedDuplicatesAndAliasLimits(t *testing.T) {
	t.Parallel()
	s, root := initProject(t)
	ctx := context.Background()
	cases := map[string]string{
		"nested duplicate":   "id: FD-0001\nx:\n  a: 1\n  a: 2\n",
		"duplicate in seq":   "id: FD-0001\nx:\n  - {k: 1, k: 2}\n",
		"alias cycle":        "id: FD-0001\nx_fixture: &loop [*loop]\n",
		"mapping alias loop": "id: FD-0001\nm: &m\n  self: *m\n",
		"deep nesting":       "id: FD-0001\nx: " + strings.Repeat("[", 200) + strings.Repeat("]", 200) + "\n",
		"alias bomb": "id: FD-0001\na: &a [x, x, x, x, x, x, x, x, x, x]\nb: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]\n" +
			"c: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b]\nd: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c]\n" +
			"e: &e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d]\nf: &f [*e, *e, *e, *e, *e, *e, *e, *e, *e, *e]\n",
	}
	for name, fm := range cases {
		writeFDFile(t, root, "FD-0001.md", fm)
		within(t, 5*time.Second, func() {
			_, err := ListFDs(ctx, s)
			wantCode(t, err, CodeInvalidInput)
		})
		_ = name
	}
	// Benign anchors, aliases and nested unknown data keep their values.
	writeFDFile(t, root, "FD-0001.md", "id: FD-0001\nbase: &b {k: v, n: [1, 2]}\nuse: *b\nx:\n  deep:\n    list: [a, {b: c}]\n")
	recs, err := ListFDs(ctx, s)
	if err != nil || len(recs) != 1 {
		t.Fatalf("benign: %v %v", recs, err)
	}
	use := recs[0].Frontmatter["use"].(map[string]any)
	if use["k"] != "v" || len(use["n"].([]any)) != 2 {
		t.Fatalf("alias value lost: %v", use)
	}
	if recs[0].Frontmatter["x"].(map[string]any)["deep"].(map[string]any)["list"].([]any)[1].(map[string]any)["b"] != "c" {
		t.Fatal("nested value lost")
	}
}

// Finding 2: a FIFO where a policy/document is expected fails without blocking.
func TestFIFOIsRejectedBeforeOpen(t *testing.T) {
	t.Parallel()
	s, root := initProject(t)
	ctx := context.Background()
	fifo := func(rel string) {
		full := filepath.Join(root, rel)
		_ = os.Remove(full)
		if err := syscall.Mkfifo(full, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fifo(".forgia/fd/FD-0002.md")
	within(t, 3*time.Second, func() {
		_, err := ListFDs(ctx, s)
		wantCode(t, err, CodeConflict)
		_, err = s.ReadFile(ctx, ".forgia/fd/FD-0002.md", 1<<20)
		wantCode(t, err, CodeConflict)
	})
	_ = os.Remove(filepath.Join(root, ".forgia/fd/FD-0002.md"))

	fifo(".forgia/dev-guide/pipe.md")
	within(t, 3*time.Second, func() {
		if _, err := s.ReadDir(ctx, ".forgia/dev-guide/pipe.md"); err == nil {
			t.Error("fifo accepted as directory")
		}
	})
	_ = os.Remove(filepath.Join(root, ".forgia/dev-guide/pipe.md"))

	policy := ".forgia/guardrails/deny.toml"
	_ = os.Remove(filepath.Join(root, policy))
	fifo(policy)
	within(t, 3*time.Second, func() {
		_, err := s.State(ctx)
		wantCode(t, err, CodeInvalidPolicy)
		_, err = s.Policy()
		wantCode(t, err, CodeInvalidPolicy)
	})
}

// Finding 3: a config.toml denied by the read policy is never parsed.
func TestExistingInitHonoursConfigReadPolicy(t *testing.T) {
	t.Parallel()
	s, root := newProject(t)
	writeVault(root, "[read]\npatterns = [\".forgia/config.toml\"]\n")
	_ = os.WriteFile(filepath.Join(root, ".forgia/config.toml"), []byte("this is [not toml\n"), 0o644)
	_, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	wantCode(t, err, CodePolicyDenied)
	// Control: the same malformed file is reported as malformed when readable.
	writeVault(root, "# open policy\n")
	_, err = s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	wantCode(t, err, CodeUnsupportedFormat)
}

// Finding 4: a replaced root pathname is rejected, also after waiting for the lock.
func TestReplacedRootPathnameIsRejected(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.InitVault(ctx, forgia.VaultTemplateFS(), "Demo", "en"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadFile(ctx, ".forgia/constitution.md", 1<<20); err != nil {
		t.Fatal(err)
	}

	moved := filepath.Join(parent, "project.moved")
	if err := os.Rename(s.RootPath(), moved); err != nil {
		t.Fatal(err)
	}
	// Pathname gone: reads fail even though the old inode is still open.
	_, err = s.ReadFile(ctx, ".forgia/constitution.md", 1<<20)
	wantCode(t, err, CodeConflict)
	// Symlink substituted at the old pathname pointing at the moved tree.
	if err := os.Symlink(moved, s.RootPath()); err != nil {
		t.Fatal(err)
	}
	_, err = s.ReadFile(ctx, ".forgia/constitution.md", 1<<20)
	wantCode(t, err, CodeConflict)
	_, err = s.State(ctx)
	wantCode(t, err, CodeConflict)
	ran := false
	wantCode(t, s.WithLock(ctx, func(*Tx) error { ran = true; return nil }), CodeConflict)
	if ran {
		t.Fatal("mutation scope ran against a replaced root")
	}
}

func TestRootReplacedWhileWaitingForLock(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	_ = os.Mkdir(root, 0o755)
	s1, _ := OpenStore(root)
	defer s1.Close()
	s2, _ := OpenStore(root)
	defer s2.Close()
	ctx := context.Background()
	if _, err := s1.InitVault(ctx, forgia.VaultTemplateFS(), "Demo", "en"); err != nil {
		t.Fatal(err)
	}
	hold, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = s1.WithLock(ctx, func(*Tx) error { close(hold); <-release; return nil })
	}()
	<-hold
	ran := false
	result := make(chan error, 1)
	go func() { result <- s2.WithLock(ctx, func(*Tx) error { ran = true; return nil }) }()
	time.Sleep(100 * time.Millisecond) // s2 is now polling for the lock
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, root); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case err := <-result:
		wantCode(t, err, CodeConflict)
	case <-time.After(10 * time.Second):
		t.Fatal("waiter did not finish")
	}
	if ran {
		t.Fatal("mutation ran after the root was replaced during the lock wait")
	}
}

// Finding 5: an existing non-owner-only lock is rejected and left untouched.
func TestExistingLockMustBeOwnerOnly(t *testing.T) {
	t.Parallel()
	s, root := initProject(t)
	lock := filepath.Join(root, ".forgia/.authoring.lock")
	if err := os.WriteFile(lock, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lock, 0o644); err != nil {
		t.Fatal(err)
	}
	ran := false
	err := s.WithLock(context.Background(), func(*Tx) error { ran = true; return nil })
	wantCode(t, err, CodeConflict)
	if ran {
		t.Fatal("mutation ran with an unsafe lock")
	}
	fi, _ := os.Lstat(lock)
	b, _ := os.ReadFile(lock)
	if fi.Mode().Perm() != 0o644 || string(b) != "keep" {
		t.Fatalf("existing lock was modified: %o %q", fi.Mode().Perm(), b)
	}
	for _, mode := range []os.FileMode{0o640, 0o604, 0o666} {
		_ = os.Chmod(lock, mode)
		wantCode(t, s.WithLock(context.Background(), func(*Tx) error { return nil }), CodeConflict)
	}
	_ = os.Chmod(lock, 0o600)
	if err := s.WithLock(context.Background(), func(*Tx) error { return nil }); err != nil {
		t.Fatalf("owner-only lock should work: %v", err)
	}
}
