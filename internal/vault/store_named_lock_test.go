package vault

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
)

// Tests here lower the package lockWait and therefore do not run in parallel.

func lowerLockWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := lockWait
	lockWait = d
	t.Cleanup(func() { lockWait = old })
}

func archiveProject(t *testing.T) (*Store, string) {
	t.Helper()
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		if err := tx.Mkdir(ctx, ".forgia/archive"); err != nil {
			t.Fatal(err)
		}
	})
	return s, root
}

func TestWithNamedLockRefusals(t *testing.T) {
	s, root := initProject(t)
	ctx := context.Background()
	noop := func(context.Context) error { t.Fatal("fn ran"); return nil }
	wantCode(t, s.WithNamedLock(ctx, ".forgia/other.lock", noop), CodeInvalidInput)
	wantCode(t, s.WithNamedLock(ctx, ".forgia/.authoring.lock", noop), CodeInvalidInput)
	wantCode(t, s.WithNamedLock(ctx, "", noop), CodeInvalidInput)
	// Parent missing.
	wantCode(t, s.WithNamedLock(ctx, archiveLockRel, noop), CodeInvalidInput)
	absent(t, root, ".forgia/archive")
	// Parent is a symlink.
	_ = os.Symlink("guardrails", filepath.Join(root, ".forgia/archive"))
	wantCode(t, s.WithNamedLock(ctx, archiveLockRel, noop), CodeConflict)
	_ = os.Remove(filepath.Join(root, ".forgia/archive"))
	// Parent is a file.
	put(t, root, ".forgia/archive", "x", 0o644)
	wantCode(t, s.WithNamedLock(ctx, archiveLockRel, noop), CodeConflict)
	_ = os.Remove(filepath.Join(root, ".forgia/archive"))
	// Vault absent.
	o, _ := newProject(t)
	wantCode(t, o.WithNamedLock(ctx, archiveLockRel, noop), CodeNotInitialized)
}

func TestWithNamedLockLockFileValidation(t *testing.T) {
	s, root := archiveProject(t)
	ctx := context.Background()
	if err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if m := mode(t, root, archiveLockRel); m != 0o600 {
		t.Fatalf("lock mode %o", m)
	}
	_ = os.Chmod(filepath.Join(root, archiveLockRel), 0o644)
	wantCode(t, s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { return nil }), CodeConflict)
	_ = os.Chmod(filepath.Join(root, archiveLockRel), 0o600)
	if err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestWithNamedLockContentionGoroutines(t *testing.T) {
	lowerLockWait(t, 300*time.Millisecond)
	s, _ := archiveProject(t)
	ctx := context.Background()
	held := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error {
			close(held)
			<-release
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}()
	<-held
	err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { t.Error("second holder ran"); return nil })
	wantCode(t, err, CodeConflict)
	if !strings.Contains(err.Error(), archiveLockRel+" is locked by another process") {
		t.Fatalf("message: %v", err)
	}
	// The named lock is independent of the vault lock.
	if err := s.WithLock(ctx, func(*Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
	if err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestWithNamedLockExactlyOneHolder(t *testing.T) {
	s, _ := archiveProject(t)
	ctx := context.Background()
	var holders, maxHolders atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error {
				n := holders.Add(1)
				for {
					m := maxHolders.Load()
					if n <= m || maxHolders.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				holders.Add(-1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if maxHolders.Load() != 1 {
		t.Fatalf("max concurrent holders %d", maxHolders.Load())
	}
}

func TestNamedLockThenVaultLockNest(t *testing.T) {
	s, _ := archiveProject(t)
	ctx := context.Background()
	bounded(t, 5*time.Second, func() {
		err := s.WithNamedLock(ctx, archiveLockRel, func(lctx context.Context) error {
			return s.WithLock(lctx, func(tx *Tx) error {
				_, err := tx.Create(lctx, "nested.md", []byte("x"))
				return err
			})
		})
		if err != nil {
			t.Error(err)
		}
	})
}

func TestWithLockMessageUnchanged(t *testing.T) {
	lowerLockWait(t, 200*time.Millisecond)
	s, _ := initProject(t)
	ctx := context.Background()
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.WithLock(ctx, func(*Tx) error { close(held); <-release; return nil })
	}()
	<-held
	err := s.WithLock(ctx, func(*Tx) error { return nil })
	wantCode(t, err, CodeConflict)
	if e, ok := err.(*Error); !ok || e.Message != "vault is locked by another writer" {
		t.Fatalf("message changed: %v", err)
	}
	close(release)
	<-done
}

// TestNamedLockCrossProcess: real processes contend; exactly one holder at a
// time, and a lowered lockWait in the child yields conflict while the parent
// holds the lock.
func TestNamedLockCrossProcess(t *testing.T) {
	if os.Getenv("FORGIA_NLOCK_HELPER") != "" {
		return
	}
	s, root := archiveProject(t)
	ctx := context.Background()
	spawn := func(mode string, wait string, i int) string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestNamedLockHelperProcess$")
		cmd.Env = append(os.Environ(), "FORGIA_NLOCK_HELPER="+mode, "FORGIA_HELPER_ROOT="+root,
			"FORGIA_NLOCK_WAIT="+wait, fmt.Sprintf("FORGIA_HELPER_N=%d", i))
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
	}
	// Parent holds; child with short wait gets conflict.
	err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error {
		if got := spawn("hold", "200ms", 0); got != "CONFLICT" {
			t.Errorf("child while held: %q", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Free again: children serialise through a mutual-exclusion marker.
	var wg sync.WaitGroup
	results := make([]string, 5)
	for i := range results {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = spawn("hold", "20s", i) }()
	}
	wg.Wait()
	for i, r := range results {
		if r != "OK" {
			t.Errorf("child %d: %q", i, r)
		}
	}
}

func TestNamedLockHelperProcess(t *testing.T) {
	mode := os.Getenv("FORGIA_NLOCK_HELPER")
	if mode == "" {
		return
	}
	if d, err := time.ParseDuration(os.Getenv("FORGIA_NLOCK_WAIT")); err == nil {
		lockWait = d // helper-only knob, read here and nowhere in production code
	}
	root := os.Getenv("FORGIA_HELPER_ROOT")
	s, err := OpenStore(root)
	if err != nil {
		fmt.Println("ERR", err)
		os.Exit(0)
	}
	marker := filepath.Join(root, "holder.marker")
	err = s.WithNamedLock(context.Background(), archiveLockRel, func(context.Context) error {
		if err := os.Mkdir(marker, 0o700); err != nil {
			return fmt.Errorf("two holders: %w", err)
		}
		time.Sleep(60 * time.Millisecond)
		return os.Remove(marker)
	})
	switch {
	case err == nil:
		fmt.Println("OK")
	case CodeOf(err) == CodeConflict:
		fmt.Println("CONFLICT")
	default:
		fmt.Println("ERR", err)
	}
	os.Exit(0)
}

func TestNamedLockRootReplacedWhileWaiting(t *testing.T) {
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
	if err := s1.WithLock(ctx, func(tx *Tx) error { return tx.Mkdir(ctx, ".forgia/archive") }); err != nil {
		t.Fatal(err)
	}
	hold, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = s1.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { close(hold); <-release; return nil })
	}()
	<-hold
	ran := false
	result := make(chan error, 1)
	go func() {
		result <- s2.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { ran = true; return nil })
	}()
	time.Sleep(100 * time.Millisecond)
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
		t.Fatal("fn ran after the root was replaced")
	}
}

func TestNamedLockVaultDisappearsWhileWaiting(t *testing.T) {
	s1, root := archiveProject(t)
	s2, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	ctx := context.Background()
	hold, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = s1.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { close(hold); <-release; return nil })
	}()
	<-hold
	result := make(chan error, 1)
	go func() {
		result <- s2.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { t.Error("fn ran"); return nil })
	}()
	time.Sleep(100 * time.Millisecond)
	if err := os.Rename(filepath.Join(root, ".forgia"), filepath.Join(root, "moved-vault")); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case err := <-result:
		wantCode(t, err, CodeNotInitialized)
	case <-time.After(10 * time.Second):
		t.Fatal("waiter did not finish")
	}
}
