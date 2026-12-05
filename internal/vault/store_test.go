package vault

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	forgia "github.com/forgia-labs/forgia"
)

func newProject(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, s.RootPath()
}

func initProject(t *testing.T) (*Store, string) {
	t.Helper()
	s, root := newProject(t)
	res, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	if err != nil || !res.Created {
		t.Fatalf("init: %+v %v", res, err)
	}
	return s, root
}

func wantCode(t *testing.T, err error, code ErrorCode) {
	t.Helper()
	if err == nil || CodeOf(err) != code {
		t.Fatalf("want code %s, got %v", code, err)
	}
}

func TestOpenStoreRejectsBadRoots(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"empty": "", "root": "/", "missing": filepath.Join(t.TempDir(), "nope"), "file": f,
	} {
		if s, err := OpenStore(p); err == nil {
			_ = s.Close()
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestInitCreatesPrivateVaultAndRepeatIsByteStable(t *testing.T) {
	t.Parallel()
	s, root := initProject(t)
	fi, err := os.Lstat(filepath.Join(root, ".forgia"))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("vault mode: %v %v", fi, err)
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if e.Name() != ".forgia" {
			t.Errorf("owned artifact left outside vault: %s", e.Name())
		}
	}
	if _, err := os.Lstat(filepath.Join(root, ".forgia", ".authoring.lock")); err == nil {
		t.Error("init must not create the lock")
	}
	before := snapshot(t, root)
	res, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	if err != nil || res.Created || len(res.Warnings) != 0 {
		t.Fatalf("repeat: %+v %v", res, err)
	}
	if after := snapshot(t, root); after != before {
		t.Fatal("repeat init changed bytes")
	}
	con, _ := os.ReadFile(filepath.Join(root, ".forgia/constitution.md"))
	if !strings.HasPrefix(string(con), "---\nproject_name: Demo\ndocument_language: en\n---\n# Constitution") {
		t.Fatalf("constitution labels: %q", con[:80])
	}
	// Different labels conflict without changes.
	_, err = s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Other", "en")
	wantCode(t, err, CodeConflict)
	_, err = s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "it")
	wantCode(t, err, CodeConflict)
	if after := snapshot(t, root); after != before {
		t.Fatal("conflicting init changed bytes")
	}
}

func snapshot(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			fmt.Fprintf(&b, "D %s\n", rel)
			return nil
		}
		data, _ := os.ReadFile(p)
		fmt.Fprintf(&b, "F %s %s\n", rel, Revision(data))
		return nil
	})
	return b.String()
}

func TestInitInputValidation(t *testing.T) {
	t.Parallel()
	s, _ := newProject(t)
	for _, tc := range []struct{ name, lang string }{
		{"", "en"}, {"a\nb", "en"}, {strings.Repeat("x", 121), "en"}, {"ok", ""}, {"ok", "EN"},
		{"ok", "en_US"}, {"ok", "en-" + strings.Repeat("a", 40)}, {"ok", "e"}, {"bad\x01", "en"},
	} {
		_, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), tc.name, tc.lang)
		wantCode(t, err, CodeInvalidInput)
	}
	if _, err := os.Lstat(filepath.Join(s.RootPath(), ".forgia")); err == nil {
		t.Fatal("invalid input created a vault")
	}
	for _, lang := range []string{"en", "pt-BR", "zh-Hant-TW"} {
		if ValidateInitInput("ok", lang) != nil {
			t.Errorf("language %s should be valid", lang)
		}
	}
}

func TestInitConcurrentOnlyOneCreates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const n = 8
	var wg sync.WaitGroup
	created := make(chan bool, n)
	errs := make(chan error, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := OpenStore(dir)
			if err != nil {
				errs <- err
				return
			}
			defer s.Close()
			res, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Race", "en")
			if err != nil {
				errs <- err
				return
			}
			created <- res.Created
		}()
	}
	wg.Wait()
	close(created)
	close(errs)
	for err := range errs {
		t.Fatalf("initializer failed: %v", err)
	}
	count := 0
	for c := range created {
		if c {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("created by %d initializers, want 1", count)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("stage leftovers: %v", entries)
	}
}

func TestInitNeverReplacesExistingEntries(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(root string){
		"empty dir": func(r string) { _ = os.Mkdir(filepath.Join(r, ".forgia"), 0o755) },
		"file":      func(r string) { _ = os.WriteFile(filepath.Join(r, ".forgia"), []byte("x"), 0o644) },
		"symlink":   func(r string) { _ = os.Symlink(r, filepath.Join(r, ".forgia")) },
		"no policy": func(r string) {
			_ = os.MkdirAll(filepath.Join(r, ".forgia"), 0o755)
			_ = os.WriteFile(filepath.Join(r, ".forgia/constitution.md"), []byte("# c"), 0o644)
		},
		"bad policy": func(r string) { writeVault(r, "[read\n") },
		"wrong type": func(r string) { writeVault(r, "[read]\npatterns = \"x\"\n") },
	} {
		t.Run(name, func(t *testing.T) {
			s, root := newProject(t)
			setup(root)
			before := snapshot(t, root)
			_, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
			if err == nil {
				t.Fatal("expected failure")
			}
			if after := snapshot(t, root); after != before {
				t.Fatalf("existing entry modified:\n%s\n---\n%s", before, after)
			}
		})
	}
}

func writeVault(root, policy string) {
	_ = os.MkdirAll(filepath.Join(root, ".forgia/guardrails"), 0o755)
	_ = os.WriteFile(filepath.Join(root, ".forgia/constitution.md"), []byte("# c\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, ".forgia/guardrails/deny.toml"), []byte(policy), 0o644)
}

func TestInitLegacyVaultWarnsAndCrashStageIsUntouched(t *testing.T) {
	t.Parallel()
	s, root := newProject(t)
	writeVault(root, "# comment-only policy\n")
	stage := filepath.Join(root, ".forgia-init-crashed")
	_ = os.Mkdir(stage, 0o700)
	_ = os.WriteFile(filepath.Join(stage, "keep"), []byte("x"), 0o600)
	res, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	if err != nil || res.Created {
		t.Fatalf("legacy: %+v %v", res, err)
	}
	joined := strings.Join(res.Warnings, "\n")
	for _, want := range []string{"project_name", "document_language", ".forgia-init-crashed"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings missing %q: %v", want, res.Warnings)
		}
	}
	if _, err := os.Stat(filepath.Join(stage, "keep")); err != nil {
		t.Fatal("crash stage was touched")
	}
}

func TestPolicyIsReloadedAndEnforcedOnActualPaths(t *testing.T) {
	t.Parallel()
	s, root := initProject(t)
	ctx := context.Background()
	secret := filepath.Join(root, ".forgia/fd/FD-0001-slugged-title.md")
	_ = os.WriteFile(secret, []byte("---\nid: FD-0001\n---\nbody\n"), 0o644)
	if _, err := s.ReadFile(ctx, ".forgia/fd/FD-0001-slugged-title.md", 1<<20); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(root, ".forgia/guardrails/deny.toml")
	orig, _ := os.ReadFile(policy)
	_ = os.WriteFile(policy, []byte("[read]\npatterns = [\".forgia/fd/FD-0001-*\"]\n"), 0o644)
	_, err := s.ReadFile(ctx, ".forgia/fd/FD-0001-slugged-title.md", 1<<20)
	wantCode(t, err, CodePolicyDenied)
	if strings.Contains(err.Error(), "body") {
		t.Fatal("denied content leaked")
	}
	_ = os.WriteFile(policy, orig, 0o644)
	if _, err := s.ReadFile(ctx, ".forgia/fd/FD-0001-slugged-title.md", 1<<20); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(policy)
	_, err = s.ReadFile(ctx, ".forgia/constitution.md", 1<<20)
	wantCode(t, err, CodeInvalidPolicy)
	_ = os.Mkdir(policy, 0o755) // unreadable: directory in place of file
	_, err = s.ReadFile(ctx, ".forgia/constitution.md", 1<<20)
	wantCode(t, err, CodeInvalidPolicy)
}

func TestPathSafety(t *testing.T) {
	t.Parallel()
	s, root := initProject(t)
	ctx := context.Background()
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "x.md"), []byte("x"), 0o644)
	_ = os.Symlink(outside, filepath.Join(root, ".forgia/linked"))
	_ = os.Symlink(filepath.Join(outside, "x.md"), filepath.Join(root, ".forgia/fd/link.md"))
	for _, p := range []string{"/etc/passwd", "../x", ".forgia/../x", "", ".", `a\b`, ".forgia/linked/x.md", ".forgia/fd/link.md"} {
		if _, err := s.ReadFile(ctx, p, 1<<20); err == nil {
			t.Errorf("path %q should be rejected", p)
		}
	}
	err := s.WithLock(ctx, func(tx *Tx) error {
		_, err := tx.Create(ctx, ".forgia/linked/new.md", []byte("x"))
		return err
	})
	if err == nil {
		t.Fatal("create through symlink must fail")
	}
	if _, err := os.Stat(filepath.Join(outside, "new.md")); err == nil {
		t.Fatal("wrote outside root")
	}
}

func TestLockKeepsInodeAndCreateReplaceSemantics(t *testing.T) {
	t.Parallel()
	s, root := initProject(t)
	ctx := context.Background()
	rel := ".forgia/fd/FD-0abc.md"
	var rev1 string
	run := func(fn func(tx *Tx) error) error { return s.WithLock(ctx, fn) }
	if err := run(func(tx *Tx) error {
		d, err := tx.Create(ctx, rel, []byte("one"))
		rev1 = d.Revision
		return err
	}); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(root, ".forgia/.authoring.lock")
	fi1, err := os.Lstat(lock)
	if err != nil || fi1.Mode().Perm() != 0o600 {
		t.Fatalf("lock: %v %v", fi1, err)
	}
	err = run(func(tx *Tx) error { _, err := tx.Create(ctx, rel, []byte("two")); return err })
	wantCode(t, err, CodeConflict)
	err = run(func(tx *Tx) error {
		_, err := tx.Replace(ctx, rel, Revision([]byte("zzz")), []byte("three"))
		return err
	})
	wantCode(t, err, CodeConflict)
	if b, _ := os.ReadFile(filepath.Join(root, rel)); string(b) != "one" {
		t.Fatalf("stale replace changed bytes: %s", b)
	}
	if err := run(func(tx *Tx) error { _, err := tx.Replace(ctx, rel, rev1, []byte("three")); return err }); err != nil {
		t.Fatal(err)
	}
	fi2, _ := os.Lstat(lock)
	if !os.SameFile(fi1, fi2) {
		t.Fatal("lock inode changed")
	}
	// A symlinked lock is rejected.
	_ = os.Remove(lock)
	_ = os.Symlink(filepath.Join(root, rel), lock)
	if err := run(func(*Tx) error { return nil }); err == nil {
		t.Fatal("symlink lock must be rejected")
	}
}

func TestWithLockRequiresVault(t *testing.T) {
	t.Parallel()
	s, _ := newProject(t)
	wantCode(t, s.WithLock(context.Background(), func(*Tx) error { return nil }), CodeNotInitialized)
}

// TestCrossProcessWriters runs real child processes that race to create the
// same document and to replace it from one expected revision.
func TestCrossProcessWriters(t *testing.T) {
	if os.Getenv("FORGIA_VAULT_HELPER") != "" {
		return
	}
	_, root := initProject(t)
	const n = 6
	run := func(mode, arg string) (ok, conflict int) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
				cmd.Env = append(os.Environ(), "FORGIA_VAULT_HELPER="+mode, "FORGIA_HELPER_ROOT="+root,
					"FORGIA_HELPER_ARG="+arg, fmt.Sprintf("FORGIA_HELPER_N=%d", i))
				out, _ := cmd.Output()
				mu.Lock()
				defer mu.Unlock()
				switch strings.TrimSpace(string(out)) {
				case "OK":
					ok++
				case "CONFLICT":
					conflict++
				default:
					t.Errorf("helper result %q", out)
				}
			}()
		}
		wg.Wait()
		return
	}
	if ok, c := run("create", ""); ok != 1 || c != n-1 {
		t.Fatalf("create race: ok=%d conflict=%d", ok, c)
	}
	data, _ := os.ReadFile(filepath.Join(root, ".forgia/fd/FD-race.md"))
	if ok, c := run("replace", Revision(data)); ok != 1 || c != n-1 {
		t.Fatalf("replace race: ok=%d conflict=%d", ok, c)
	}
	// Automatic SDD ids: every process allocates under the lock; all succeed with distinct ids.
	if ok, c := run("sddalloc", ""); ok != n || c != 0 {
		t.Fatalf("alloc: ok=%d conflict=%d", ok, c)
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".forgia/sdd/FD-race"))
	if len(entries) != n {
		t.Fatalf("allocated %d SDDs, want %d", len(entries), n)
	}
}

func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("FORGIA_VAULT_HELPER")
	if mode == "" {
		return
	}
	ctx := context.Background()
	s, err := OpenStore(os.Getenv("FORGIA_HELPER_ROOT"))
	if err != nil {
		fmt.Println("ERR", err)
		os.Exit(0)
	}
	n := os.Getenv("FORGIA_HELPER_N")
	err = s.WithLock(ctx, func(tx *Tx) error {
		switch mode {
		case "create":
			_, err := tx.Create(ctx, ".forgia/fd/FD-race.md", []byte("created by "+n))
			return err
		case "replace":
			_, err := tx.Replace(ctx, ".forgia/fd/FD-race.md", os.Getenv("FORGIA_HELPER_ARG"), []byte("replaced by "+n))
			return err
		default:
			recs, err := ListSDDs(ctx, tx, "FD-race", true)
			if err != nil {
				return err
			}
			_, err = tx.Create(ctx, ".forgia/sdd/FD-race/"+NextSDDID(recs)+".md", []byte("---\nid: "+NextSDDID(recs)+"\n---\n"))
			return err
		}
	})
	switch CodeOf(err) {
	case CodeConflict:
		if err != nil {
			fmt.Println("CONFLICT")
			os.Exit(0)
		}
	}
	if err != nil {
		fmt.Println("ERR", err)
	} else {
		fmt.Println("OK")
	}
	os.Exit(0)
}
