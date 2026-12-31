package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// FD-017 SDD-003: the seams of the migration in this package: the atomic
// exchange and its probe (A-08, A-29), the staging wrapper (A-33), the lock
// identity (A-21, A-22 at the level of the lock path), the pending check
// before a lock file exists, the closed backup, and FileVault.Init.

const (
	testStaging = MigrationStagingPrefix + "00112233aabbccdd"
	testRecord  = `{"schema":"forgia.migration/v1","tool":"t","plan_digest":"` + digitsA + `","source_head":"` + digitsB +
		`","staging":"` + testStaging + `","recovered":[],"manual":[],"inventory":[]}` + "\n"
	digitsA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digitsB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func testCompletion() string {
	return `{"schema":"forgia.migration-completion/v1","record_sha256":"` + sum(testRecord) + `","plan_digest":"` + digitsA +
		`","source_head":"` + digitsB + `","backup":"forgia"}`
}

func rootNames(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func supportedHost() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }

func TestProbeExchangeOnHost(t *testing.T) { // A-08, A-29
	s, root := initProject(t)
	before := rootNames(t, root)
	err := s.ProbeExchange()
	if supportedHost() && err != nil {
		t.Fatalf("the exchange is not available on %s: %v", runtime.GOOS, err)
	}
	if !supportedHost() && (err == nil || CodeOf(err) != CodeIO || !strings.Contains(err.Error(), "migration_exchange_unavailable")) {
		t.Fatalf("an unsupported host must fail the probe: %v", err)
	}
	if after := rootNames(t, root); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("the probe left an entry: %v", after)
	}
	// The injected failure of the exchange call: the same refusal, and both
	// scratch entries are removed.
	hooked := s.WithFaultHook(func(point string) error {
		if point == "exchange.probe" {
			return errors.New("not supported here")
		}
		return nil
	})
	err = hooked.ProbeExchange()
	if err == nil || CodeOf(err) != CodeIO || !strings.Contains(err.Error(), "migration_exchange_unavailable") {
		t.Fatalf("%v", err)
	}
	if after := rootNames(t, root); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("a failed probe left an entry: %v", after)
	}
}

func TestRenameExchangeSwapsTwoDirectories(t *testing.T) { // A-29
	if !supportedHost() {
		t.Skip("the exchange helper is unsupported on this platform; see TestStubsReportUnsupported")
	}
	s, root := newProject(t)
	put(t, root, "a/in-a.txt", "a", 0o644)
	put(t, root, "b/in-b.txt", "b", 0o644)
	if err := renameExchange(s.dir.Fd(), "a", s.dir.Fd(), "b"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"a/in-b.txt", "b/in-a.txt"} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("after the exchange: %v", err)
		}
	}
	// Both names must exist: the exchange never creates one.
	if err := renameExchange(s.dir.Fd(), "a", s.dir.Fd(), "missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("exchange with a missing name: %v", err)
	}
	// The cross-directory no-replace rename fails on an existing target, even
	// an empty directory.
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := renameNoReplaceAt(s.dir.Fd(), "a", s.dir.Fd(), "empty"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("no-replace onto an empty directory: %v", err)
	}
}

func TestStagingWrapperOperations(t *testing.T) { // A-33
	if !supportedHost() {
		t.Skip("needs the atomic exchange")
	}
	s, root := initProject(t)
	ctx := context.Background()
	for _, bad := range []string{"", "staging", MigrationStagingPrefix + "xyz", MigrationStagingPrefix + "00112233/x", "../" + testStaging} {
		if _, err := s.CreateStaging(bad); CodeOf(err) != CodeInvalidInput {
			t.Fatalf("CreateStaging(%q): %v", bad, err)
		}
	}
	if err := os.Chmod(filepath.Join(root, VaultDir), 0o750); err != nil {
		t.Fatal(err)
	}
	g, err := s.CreateStaging(testStaging)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	// While it is staged the vault directory is private; Seal gives it the
	// bits of the original (checked below, before the exchange).
	if mode(t, root, testStaging) != 0o700 || mode(t, root, testStaging+"/.forgia") != 0o700 {
		t.Fatalf("modes: wrapper %o, staged vault %o", mode(t, root, testStaging), mode(t, root, testStaging+"/.forgia"))
	}
	if _, err := s.CreateStaging(testStaging); CodeOf(err) != CodeConflict {
		t.Fatalf("a second wrapper of the same name: %v", err)
	}

	// Write is exclusive and stays below .forgia/ of the wrapper.
	if err := g.Write(".forgia/sub/new.md", []byte("staged\n")); err != nil {
		t.Fatal(err)
	}
	wantCode(t, g.Write(".forgia/sub/new.md", []byte("again\n")), CodeConflict)
	wantCode(t, g.Write("outside.md", []byte("x")), CodeInvalidInput)
	wantCode(t, g.Write(".forgia/../escape.md", []byte("x")), CodeInvalidInput)

	// CopyFrom reads through the policy of the project and keeps the mode.
	put(t, root, ".forgia/private.md", "private\n", 0o600)
	put(t, root, ".forgia/secret.pem", "denied\n", 0o644)
	res, err := g.CopyFrom(ctx, ".forgia/private.md", 1<<20)
	if err != nil || res.SHA256 != sum("private\n") || mode(t, root, testStaging+"/.forgia/private.md") != 0o600 {
		t.Fatalf("copy: %+v %v", res, err)
	}
	if _, err := g.CopyFrom(ctx, ".forgia/secret.pem", 1<<20); CodeOf(err) != CodePolicyDenied {
		t.Fatalf("a denied source: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, testStaging, ".forgia", "secret.pem")); err == nil {
		t.Fatal("a denied source was copied")
	}
	wantCode(t, func() error { _, err := g.CopyFrom(ctx, ".forgia/private.md", 1<<20); return err }(), CodeConflict)

	// The store of the wrapper sees the staged vault as its .forgia.
	if ok, err := g.Store().Exists(".forgia/sub/new.md"); err != nil || !ok {
		t.Fatalf("the store of the wrapper: %v %v", ok, err)
	}

	// Seal: the staged vault directory gets the bits of the original.
	if err := g.Seal(); err != nil {
		t.Fatal(err)
	}
	if mode(t, root, testStaging) != 0o700 || mode(t, root, testStaging+"/.forgia") != 0o750 {
		t.Fatalf("sealed modes: wrapper %o, staged vault %o", mode(t, root, testStaging), mode(t, root, testStaging+"/.forgia"))
	}

	// Exchange: atomic, both ways.
	if err := g.Exchange(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".forgia", "sub", "new.md")); err != nil {
		t.Fatal("the staged vault is not .forgia after the exchange")
	}
	if _, err := os.Lstat(filepath.Join(root, testStaging, ".forgia", "constitution.md")); err != nil {
		t.Fatal("the original is not parked after the exchange")
	}
	if err := g.Exchange(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".forgia", "constitution.md")); err != nil {
		t.Fatal("the original is not back after the second exchange")
	}

	// ToBackup never replaces; FromBackup brings it back.
	put(t, root, "forgia", "taken\n", 0o644)
	wantCode(t, g.ToBackup(), CodeConflict)
	if err := os.Remove(filepath.Join(root, "forgia")); err != nil {
		t.Fatal(err)
	}
	if err := g.ToBackup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "forgia", "sub", "new.md")); err != nil {
		t.Fatal("the vault of the wrapper is not forgia/")
	}
	// The wrapper is empty now; with a file in it, it is left.
	put(t, root, testStaging+"/note.txt", "x", 0o644)
	if removed, err := g.Remove(); err != nil || removed {
		t.Fatalf("a wrapper that is not empty: %v %v", removed, err)
	}
	if err := os.Remove(filepath.Join(root, testStaging, "note.txt")); err != nil {
		t.Fatal(err)
	}
	if err := g.FromBackup(); err != nil {
		t.Fatal(err)
	}
	wantCode(t, g.FromBackup(), CodeConflict) // forgia is gone
	if err := g.ToBackup(); err != nil {
		t.Fatal(err)
	}
	if removed, err := g.Remove(); err != nil || !removed {
		t.Fatalf("an empty wrapper: %v %v", removed, err)
	}
	if _, err := os.Lstat(filepath.Join(root, testStaging)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the wrapper is still there")
	}
	// A symbolic link in place of a wrapper is refused.
	if err := os.Symlink("forgia", filepath.Join(root, testStaging)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenStaging(testStaging); CodeOf(err) != CodeConflict {
		t.Fatalf("a symbolic link as wrapper: %v", err)
	}
}

func TestPendingVaultRefusesBeforeALockFileExists(t *testing.T) { // A-13 at the lock path
	s, root := initProject(t)
	ctx := context.Background()
	put(t, root, ".forgia/archive/keep", "x", 0o644)
	put(t, root, migrationRecordRel, testRecord, 0o644)
	refused := func(what string, err error) {
		t.Helper()
		if CodeOf(err) != CodeConflict || !strings.Contains(err.Error(), "migration_pending") || !strings.Contains(err.Error(), "forgia migration apply") {
			t.Fatalf("%s: %v", what, err)
		}
	}
	refused("WithLock", s.WithLock(ctx, func(*Tx) error { t.Fatal("fn ran"); return nil }))
	refused("WithNamedLock", s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { t.Fatal("fn ran"); return nil }))
	_, err := s.LockVault(ctx)
	refused("LockVault", err)
	for _, rel := range []string{lockRel, archiveLockRel} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			t.Fatalf("a refused writer created %s", rel)
		}
	}
	// The migration itself is not refused, and it is subject to the same
	// validation of the lock file.
	lock, err := s.LockVaultForMigration(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if mode(t, root, lockRel) != 0o600 {
		t.Fatalf("lock mode %o", mode(t, root, lockRel))
	}
	if cur, err := lock.Current(); err != nil || !cur {
		t.Fatalf("Current: %v %v", cur, err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("a second release: %v", err)
	}
	// With the bound completion file every writer works again.
	put(t, root, migrationCompletionRel, testCompletion(), 0o644)
	if err := s.WithLock(ctx, func(*Tx) error { return nil }); err != nil {
		t.Fatalf("a completed vault: %v", err)
	}
	if err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("a completed vault, named lock: %v", err)
	}
	// The pending state is checked again after the lock is acquired: the
	// completion file disappears while the writer waits.
	lowerLockWait(t, 5*time.Second)
	holder, err := s.LockVaultForMigration(ctx)
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan struct{})
	var once sync.Once
	done := make(chan error, 1)
	go func() {
		w := s.WithLockObserver(func(event string) {
			if event == "lock.wait" {
				once.Do(func() { close(waiting) })
			}
		})
		done <- w.WithLock(ctx, func(*Tx) error { t.Error("fn ran in a pending vault"); return nil })
	}()
	<-waiting
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(migrationCompletionRel))); err != nil {
		t.Fatal(err)
	}
	if err := holder.Release(); err != nil {
		t.Fatal(err)
	}
	refused("a writer that waited while the vault became pending", <-done)
}

func TestLockIdentityIsCheckedAfterAcquiring(t *testing.T) { // A-21, A-22 at the lock path
	if !supportedHost() {
		t.Skip("needs the atomic exchange")
	}
	s, root := initProject(t)
	ctx := context.Background()
	lowerLockWait(t, 10*time.Second)
	// A second vault beside the first, with a lock file of its own.
	g, err := s.CreateStaging(testStaging)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	for _, rel := range []string{".forgia/guardrails/deny.toml", ".forgia/constitution.md"} {
		if _, err := g.CopyFrom(ctx, rel, 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	held, err := s.LockVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := g.Store().LockVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A writer waits on the lock of the first vault.
	var events []string
	var mu sync.Mutex
	waiting := make(chan struct{})
	var once sync.Once
	done := make(chan error, 1)
	go func() {
		w := s.WithLockObserver(func(event string) {
			mu.Lock()
			events = append(events, event)
			mu.Unlock()
			if event == "lock.wait" {
				once.Do(func() { close(waiting) })
			}
		})
		done <- w.WithLock(ctx, func(tx *Tx) error {
			_, err := tx.Create(ctx, ".forgia/written.md", []byte("once\n"))
			return err
		})
	}()
	<-waiting
	// The vaults are exchanged and both locks are released: the writer wakes
	// holding the lock file of the vault that was moved away.
	if err := g.Exchange(); err != nil {
		t.Fatal(err)
	}
	if cur, err := held.Current(); err != nil || cur {
		t.Fatalf("the held lock still reads as current: %v %v", cur, err)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	if err := other.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the writer: %v", err)
	}
	mu.Lock()
	joined := strings.Join(events, " ")
	mu.Unlock()
	if strings.Count(joined, "lock.retry") != 1 || strings.Count(joined, "lock.acquired") != 1 {
		t.Fatalf("events: %s", joined)
	}
	// The write is in the vault that is .forgia now, and nowhere else.
	if _, err := os.Lstat(filepath.Join(root, ".forgia", "written.md")); err != nil {
		t.Fatal("the write is not in the current vault")
	}
	if _, err := os.Lstat(filepath.Join(root, testStaging, ".forgia", "written.md")); err == nil {
		t.Fatal("the write is in the vault that was moved away")
	}
}

func TestBackupNameIsClosedOnlyWithARecord(t *testing.T) { // A-24 at the store
	s, root := initProject(t)
	ctx := context.Background()
	put(t, root, "forgia/note.md", "content of the backup\n", 0o644)
	if doc, err := s.ReadFile(ctx, "forgia/note.md", 1<<20); err != nil || string(doc.Data) != "content of the backup\n" {
		t.Fatalf("without a record the name is an ordinary one: %v", err)
	}
	put(t, root, migrationRecordRel, "not even a valid record", 0o644)
	for _, rel := range []string{"forgia", "forgia/note.md", "FORGIA/note.md", "forgia/a/b"} {
		wantCode(t, s.CheckRead(rel), CodePolicyDenied)
	}
	_, err := s.ReadFile(ctx, "forgia/note.md", 1<<20)
	wantCode(t, err, CodePolicyDenied)
	if strings.Contains(err.Error(), "content of the backup") {
		t.Fatal("the refusal discloses content")
	}
	for _, rel := range []string{"forgia-old/note.md", "docs/forgia/note.md", ".forgia/constitution.md"} {
		if err := s.CheckRead(rel); err != nil {
			t.Fatalf("%s is closed as well: %v", rel, err)
		}
	}
	// The view of the migration is the one reader of the backup.
	put(t, root, "forgia/guardrails/deny.toml", "[read]\npatterns = [\"**/*.pem\"]\n", 0o644)
	put(t, root, "forgia/cert.pem", "denied\n", 0o644)
	view := s.MigrationBackupView()
	entries, err := view.ReadDir(ctx, ".forgia")
	if err != nil || len(entries) != 3 {
		t.Fatalf("view listing: %v %v", entries, err)
	}
	res, err := view.HashFile(ctx, ".forgia/note.md", 1<<20)
	if err != nil || res.SHA256 != sum("content of the backup\n") || res.Path != ".forgia/note.md" {
		t.Fatalf("view hash: %+v %v", res, err)
	}
	// The policy of the backup is applied to the paths it had as .forgia/.
	_, err = view.HashFile(ctx, ".forgia/cert.pem", 1<<20)
	wantCode(t, err, CodePolicyDenied)
	_, err = view.HashFile(ctx, "forgia/note.md", 1<<20)
	wantCode(t, err, CodeInvalidInput)
}

func TestFileVaultInitWritesNothingInAPendingVault(t *testing.T) { // S4
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, migrationRecordRel, testRecord, 0o644)
	put(t, root, ".forgia/steering.toml", "x", 0o644)
	put(t, root, policyRel, "# no rule\n", 0o644)
	before := dirsBelow(t, root)
	_, err = InitVault(context.Background(), root, InitOptions{ProjectName: "p"})
	if CodeOf(err) != CodeConflict || !strings.Contains(err.Error(), "migration_pending") {
		t.Fatalf("Init in a pending vault: %v", err)
	}
	if after := dirsBelow(t, root); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("Init created %v", after)
	}
	for _, rel := range []string{".forgia/constitution.md", ".forgia/fd", ".forgia/logs", lockRel} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			t.Fatalf("Init wrote %s", rel)
		}
	}
	// Opening stays a read in every state.
	if _, err := Open(root); err != nil {
		t.Fatal(err)
	}
	if after := dirsBelow(t, root); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("Open created %v", after)
	}
	// Once the migration is completed Init works as in any managed vault: no
	// dev-guide directory. A vault that exists is written under its lock, so
	// the lock file is there afterwards, owner-only.
	put(t, root, migrationCompletionRel, testCompletion(), 0o644)
	if _, err := InitVault(context.Background(), root, InitOptions{ProjectName: "p"}); err != nil {
		t.Fatalf("Init in a completed vault: %v", err)
	}
	for _, d := range dirsBelow(t, root) {
		if strings.Contains(d, "dev-guide") {
			t.Fatalf("Init created %s in a managed vault", d)
		}
	}
	if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(lockRel))); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("Init of an existing vault did not write under the vault lock: %v %v", fi, err)
	}
}

// Review of SDD-003, first finding: what Init writes is decided inside the
// vault lock, not before it. An Init that starts on an unmanaged vault and
// waits for the lock while the vault becomes managed (a migration ran)
// creates no dev-guide directory; one that waits while the vault becomes
// pending writes nothing at all.
func TestFileVaultInitDecidesUnderTheVaultLock(t *testing.T) {
	ctx := context.Background()
	lowerLockWait(t, 10*time.Second)
	// waitingInit starts Init on an existing unmanaged vault whose lock is
	// held, lets change run once Init waits on that lock, releases the lock
	// and returns the result of Init.
	waitingInit := func(t *testing.T, change func(root string)) (string, error) {
		t.Helper()
		s, root := initProject(t)
		// The scaffold of the test project holds the Dev Guide: it is taken
		// out, so that what is there afterwards was created by Init.
		if err := os.RemoveAll(filepath.Join(root, VaultDir, "dev-guide")); err != nil {
			t.Fatal(err)
		}
		held, err := s.LockVault(ctx)
		if err != nil {
			t.Fatal(err)
		}
		waiting := make(chan struct{})
		var once sync.Once
		fv := &FileVault{dir: filepath.Join(root, VaultDir), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
		fv.SetLockObserver(func(event string) {
			if event == "lock.wait" {
				once.Do(func() { close(waiting) })
			}
		})
		done := make(chan error, 1)
		go func() { done <- fv.Init(ctx, InitOptions{ProjectName: "p"}) }()
		select {
		case <-waiting:
		case err := <-done:
			t.Fatalf("Init did not wait for the vault lock: %v", err)
		case <-time.After(8 * time.Second):
			t.Fatal("Init never reached the vault lock")
		}
		change(root)
		if err := held.Release(); err != nil {
			t.Fatal(err)
		}
		return root, <-done
	}
	t.Run("the vault became managed while Init waited", func(t *testing.T) {
		root, err := waitingInit(t, func(root string) { put(t, root, ".forgia/steering.toml", "x", 0o644) })
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		for _, d := range dirsBelow(t, root) {
			if strings.Contains(d, "dev-guide") {
				t.Fatalf("Init created %s in a vault that was managed when it wrote", d)
			}
		}
		if _, err := os.Lstat(filepath.Join(root, ".forgia", "logs")); err != nil {
			t.Fatal("Init did not write the rest of the scaffold")
		}
	})
	t.Run("the vault became pending while Init waited", func(t *testing.T) {
		var before []string
		root, err := waitingInit(t, func(root string) {
			put(t, root, migrationRecordRel, testRecord, 0o644)
			before = dirsBelow(t, root)
		})
		if CodeOf(err) != CodeConflict || !strings.Contains(err.Error(), "migration_pending") {
			t.Fatalf("Init in a vault that became pending: %v", err)
		}
		if after := dirsBelow(t, root); strings.Join(after, ",") != strings.Join(before, ",") {
			t.Fatalf("the refused Init created %v", after)
		}
	})
	t.Run("an unmanaged vault keeps its Dev Guide directories", func(t *testing.T) {
		root, err := waitingInit(t, func(string) {})
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, ".forgia", "dev-guide", "lang")); err != nil {
			t.Fatal("Init of an unmanaged vault no longer creates the Dev Guide directories")
		}
	})
}

// Review of SDD-003, second finding: the wrapper is removed only when the
// entry at its name is still the directory that the staging opened. Another
// directory at that name, also an empty one, is left as it is.
func TestStagingRemoveLeavesAReplacedWrapper(t *testing.T) {
	s, root := initProject(t)
	g, err := s.CreateStaging(testStaging)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	wrapper := filepath.Join(root, testStaging)
	if err := os.Remove(filepath.Join(wrapper, VaultDir)); err != nil {
		t.Fatal(err)
	}
	// The wrapper of this run is moved away and another empty directory
	// takes its name.
	moved := filepath.Join(root, "moved-away")
	if err := os.Rename(wrapper, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(wrapper, 0o700); err != nil {
		t.Fatal(err)
	}
	foreign, err := os.Lstat(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := g.Remove()
	if err != nil || removed {
		t.Fatalf("Remove of a replaced wrapper: removed=%v err=%v", removed, err)
	}
	if now, err := os.Lstat(wrapper); err != nil || !os.SameFile(foreign, now) {
		t.Fatalf("the directory that took the name was touched: %v", err)
	}
	if _, err := os.Lstat(moved); err != nil {
		t.Fatalf("the moved wrapper was touched: %v", err)
	}
	// A regular file at the name is left as well.
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if removed, err := g.Remove(); err != nil || removed {
		t.Fatalf("Remove with a file at the name: removed=%v err=%v", removed, err)
	}
	// The control: the wrapper itself, back at its name and empty, is removed.
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, wrapper); err != nil {
		t.Fatal(err)
	}
	if removed, err := g.Remove(); err != nil || !removed {
		t.Fatalf("Remove of the empty wrapper: removed=%v err=%v", removed, err)
	}
	if _, err := os.Lstat(wrapper); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the wrapper is still there: %v", err)
	}
}

// Review of SDD-003, third and fourth finding: a staged directory that
// holds a file copied from the original ends with exactly the mode bits of
// the directory of the same path in the original: not wider (a private
// directory stays private under every ancestor) and not narrower (a
// directory that a group may write, with or without set-group-ID, keeps
// that), also when the scaffold created the directory first with the mode
// of init. The bits are applied by Seal; until then the staged vault
// directory is 0700.
func TestStagedDirectoriesFollowTheSourceDirectories(t *testing.T) {
	s, root := initProject(t)
	ctx := context.Background()
	chmod := func(rel string, bits fs.FileMode) {
		t.Helper()
		if err := os.Chmod(filepath.Join(root, filepath.FromSlash(rel)), bits); err != nil {
			t.Fatal(err)
		}
	}
	bitsOf := func(rel string) fs.FileMode {
		t.Helper()
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode() & posixMask
	}
	put(t, root, ".forgia/guardrails/private/deep/secret.md", "secret\n", 0o644)
	put(t, root, ".forgia/guardrails/private/note.md", "note\n", 0o644)
	put(t, root, ".forgia/fd/FD-001-feature.md", "fd\n", 0o664)
	put(t, root, ".forgia/sdd/FD-001/SDD-001-step.md", "sdd\n", 0o664)
	put(t, root, ".forgia/shared/team/plan.md", "plan\n", 0o664)
	put(t, root, ".forgia/readonly/kept.md", "kept\n", 0o444)
	put(t, root, ".forgia/open/a/b/file.md", "open\n", 0o644)
	source := map[string]fs.FileMode{
		".forgia":                         0o750,
		".forgia/guardrails":              0o750,
		".forgia/guardrails/private":      0o700,
		".forgia/guardrails/private/deep": 0o700,
		".forgia/fd":                      0o770,                 // group may write; scaffold creates it first
		".forgia/sdd":                     0o770 | fs.ModeSetgid, // 02770; scaffold creates it first
		".forgia/sdd/FD-001":              0o770 | fs.ModeSetgid,
		".forgia/shared":                  0o775 | fs.ModeSticky, // 01775
		".forgia/shared/team":             0o770,
		".forgia/open":                    0o755,
		".forgia/open/a":                  0o711,
		".forgia/open/a/b":                0o755,
		".forgia/readonly":                0o500,
	}
	for rel, bits := range source {
		if rel != ".forgia" && rel != ".forgia/readonly" {
			chmod(rel, bits)
		}
	}
	chmod(".forgia/readonly", 0o500)
	chmod(".forgia", 0o750)
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, ".forgia", "readonly"), 0o700) })
	for rel, bits := range source {
		if bitsOf(rel) != bits {
			t.Skipf("the file system does not keep the mode bits %s on %s", octal(bits), rel)
		}
	}

	g, err := s.CreateStaging(testStaging)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, testStaging, ".forgia", "readonly"), 0o700) })
	staged := func(rel string) fs.FileMode { return bitsOf(testStaging + "/" + rel) }

	// The scaffold creates some of the paths first, with the mode of init.
	for _, rel := range []string{
		".forgia/guardrails/template.md", ".forgia/guardrails/private/template.md", ".forgia/fd/_templates/t.md",
		".forgia/sdd/_templates/t.md", ".forgia/shared/template.md", ".forgia/scaffold-only/x.md",
	} {
		if err := g.Write(rel, []byte("scaffold\n")); err != nil {
			t.Fatal(err)
		}
	}
	copied := []string{
		".forgia/guardrails/private/deep/secret.md", ".forgia/guardrails/private/note.md", ".forgia/fd/FD-001-feature.md",
		".forgia/sdd/FD-001/SDD-001-step.md", ".forgia/shared/team/plan.md", ".forgia/readonly/kept.md", ".forgia/open/a/b/file.md",
	}
	for _, rel := range copied {
		if _, err := g.CopyFrom(ctx, rel, 1<<20); err != nil {
			t.Fatalf("copy %s: %v", rel, err)
		}
	}
	// Until Seal the staged vault is private and the owner can still write
	// everywhere (a later scaffold file, the record).
	if staged(".forgia") != 0o700 || bitsOf(testStaging) != 0o700 {
		t.Fatalf("the staged vault is not private before Seal: wrapper %s, vault %s", octal(bitsOf(testStaging)), octal(staged(".forgia")))
	}
	for _, rel := range []string{".forgia/readonly/later.md", ".forgia/guardrails/private/later.md"} {
		if err := g.Write(rel, []byte("scaffold\n")); err != nil {
			t.Fatalf("a later scaffold file before Seal: %v", err)
		}
	}
	if err := g.Seal(); err != nil {
		t.Fatal(err)
	}
	for rel, bits := range source {
		if got := staged(rel); got != bits {
			t.Errorf("%s: staged mode bits %s, the original has %s", rel, octal(got), octal(bits))
		}
	}
	// A directory without a counterpart that holds only scaffold files keeps
	// the mode of init; so does a scaffold directory below a followed one.
	for _, rel := range []string{".forgia/scaffold-only", ".forgia/fd/_templates"} {
		if got := staged(rel); got != 0o755 {
			t.Errorf("%s: mode bits %s, want the mode of init", rel, octal(got))
		}
	}
	for _, rel := range copied {
		if staged(rel) != bitsOf(rel) {
			t.Errorf("%s: the copy has mode bits %s, the original %s", rel, octal(staged(rel)), octal(bitsOf(rel)))
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, testStaging, ".forgia", "readonly", "kept.md")); err != nil || string(data) != "kept\n" {
		t.Fatalf("the sealed directory cannot be read by its owner: %v", err)
	}
	// The wrapper stays private, and sealing again changes nothing.
	if err := g.Seal(); err != nil {
		t.Fatal(err)
	}
	if bitsOf(testStaging) != 0o700 || staged(".forgia/sdd") != 0o770|fs.ModeSetgid || staged(".forgia/guardrails/private") != 0o700 {
		t.Fatal("a second Seal changed a mode, or the wrapper is not private")
	}
}

// Review of SDD-003, fourth finding: the owner and the group of every
// copied file and of every directory above it are compared with the
// original before the exchange. Forgia changes no owner and no group: a
// difference is a StagedOriginError that names the entry, and nothing of
// the original is touched. A difference cannot be produced without
// privileges, so the store's owner reader reports another group for one
// entry of the original (the real comparison runs in the test above and in
// every apply: there the owners are equal).
func TestSealRefusesAnotherOwnerOrGroup(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, differs, wantIn string
		dir                   bool
		uid                   bool
	}{
		{name: "a copied file with another group", differs: ".forgia/guardrails/private/note.md", wantIn: ".forgia/guardrails/private/note.md has owner"},
		{name: "a parent directory with another group", differs: ".forgia/guardrails/private", wantIn: ".forgia/guardrails/private has owner", dir: true},
		{name: "the vault directory with another owner", differs: ".forgia", wantIn: ".forgia has owner", dir: true, uid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, root := initProject(t)
			put(t, root, ".forgia/guardrails/private/note.md", "note\n", 0o640)
			if err := os.Chmod(filepath.Join(root, ".forgia", "guardrails", "private"), 0o700); err != nil {
				t.Fatal(err)
			}
			target, err := os.Lstat(filepath.Join(root, filepath.FromSlash(tc.differs)))
			if err != nil {
				t.Fatal(err)
			}
			s := base.WithOwnerReader(func(fi fs.FileInfo) (uint32, uint32, bool) {
				uid, gid, ok := ownerOf(fi)
				if os.SameFile(fi, target) {
					if tc.uid {
						uid++
					} else {
						gid++
					}
				}
				return uid, gid, ok
			})
			before := originListing(t, filepath.Join(root, ".forgia"))
			g, err := s.CreateStaging(testStaging)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			for _, rel := range []string{".forgia/guardrails/private/note.md", ".forgia/constitution.md"} {
				if _, err := g.CopyFrom(ctx, rel, 1<<20); err != nil {
					t.Fatal(err)
				}
			}
			err = g.Seal()
			var origin *StagedOriginError
			if !errors.As(err, &origin) {
				t.Fatalf("Seal with another owner or group: %v", err)
			}
			if len(origin.Findings) != 1 || !strings.Contains(origin.Findings[0], tc.wantIn) || !strings.Contains(origin.Findings[0], "in the original") {
				t.Fatalf("findings: %q", origin.Findings)
			}
			// Nothing was chowned and the original is as it was.
			if after := originListing(t, filepath.Join(root, ".forgia")); after != before {
				t.Fatalf("the original changed:\n%s\n---\n%s", before, after)
			}
			st, err := os.Lstat(filepath.Join(root, testStaging, filepath.FromSlash(tc.differs)))
			if err != nil {
				t.Fatal(err)
			}
			if su, sg, _ := ownerOf(st); func() bool { tu, tg, _ := ownerOf(target); return su != tu || sg != tg }() {
				t.Fatalf("the staged entry was given another owner or group: %d %d", su, sg)
			}
			// The wrapper is still private: nothing became reachable.
			if mode(t, root, testStaging) != 0o700 {
				t.Fatal("the wrapper is not private after the refusal")
			}
		})
	}
	// A platform that reports no owner fails closed.
	base, root := initProject(t)
	s := base.WithOwnerReader(func(fs.FileInfo) (uint32, uint32, bool) { return 0, 0, false })
	g, err := s.CreateStaging(testStaging)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	_ = root
	var origin *StagedOriginError
	if err := g.Seal(); !errors.As(err, &origin) || !strings.Contains(origin.Findings[0], "cannot be read") {
		t.Fatalf("Seal without an owner reader result: %v", err)
	}
}

// originListing lists a tree with type, mode bits, owner, group, size and
// modification time of every entry.
func originListing(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(dir, func(p string, fi fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		uid, gid, _ := ownerOf(fi)
		size := fi.Size()
		if fi.IsDir() {
			size = 0
		}
		fmt.Fprintf(&b, "%s %v %d %d %d %d\n", strings.TrimPrefix(p, dir), fi.Mode(), uid, gid, size, fi.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
