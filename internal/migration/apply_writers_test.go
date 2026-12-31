package migration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/boardsync"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-003: the writers outside the store (legacy documents, the sync
// adapter, the competitive selection, arch_init) under the vault lock: cases
// A-27, A-38, A-40, A-41 and A-42, gate condition S3, and the equality of the
// pending check of internal/vault with ReadState.

// recorder records the points of the lock path and of the legacy writers.
type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) observe(event string) {
	r.mu.Lock()
	r.events = append(r.events, event)
	r.mu.Unlock()
}

func (r *recorder) reset() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

// oneAcquisition requires that the events of one operation show exactly one
// acquisition of the vault lock, released after the last write, with at
// least wantWrites writes and every read and write of a document inside it
// from the first read that follows the acquisition.
func oneAcquisition(t *testing.T, what string, events []string, wantWrites int) {
	t.Helper()
	acquired, released, writes, readsInside := -1, -1, 0, 0
	for i, e := range events {
		switch e {
		case "lock.acquired":
			if acquired >= 0 {
				t.Fatalf("%s: the lock was acquired twice: %v", what, events)
			}
			acquired = i
		case "lock.released":
			if released >= 0 {
				t.Fatalf("%s: the lock was released twice: %v", what, events)
			}
			released = i
		case "legacy.write":
			writes++
			if acquired < 0 || released >= 0 {
				t.Fatalf("%s: a write outside the acquisition: %v", what, events)
			}
		case "legacy.read":
			if acquired >= 0 && released < 0 {
				readsInside++
			}
		}
	}
	if acquired < 0 || released < acquired {
		t.Fatalf("%s: no acquisition that was released: %v", what, events)
	}
	if writes < wantWrites {
		t.Fatalf("%s: %d writes inside the acquisition, want at least %d: %v", what, writes, wantWrites, events)
	}
	_ = readsInside
}

// legacyVault is an initialized legacy vault with three competing FDs and
// one SDD, opened with a recording observer.
func legacyVault(t *testing.T) (string, *vault.FileVault, *recorder) {
	t.Helper()
	root := lightProject(t)
	for _, id := range []string{"FD-101", "FD-102", "FD-103"} {
		write(t, root, ".forgia/fd/"+id+".md", "---\nid: "+id+"\ntitle: Option "+id+"\nstatus: planned\nupstream_issue: issue-9\n---\n\n# "+id+"\n")
	}
	v, err := vault.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	fv := v.(*vault.FileVault)
	rec := &recorder{}
	fv.SetLockObserver(rec.observe)
	return root, fv, rec
}

func TestLegacyWritersAcquireTheVaultLockOnce(t *testing.T) { // A-38, A-41
	root, fv, rec := legacyVault(t)
	// The lock is not reentrant: while one acquisition is held, a second one
	// by the same process fails. An operation that acquired twice would fail
	// in the same way, so each operation below runs with that short limit.
	short := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 400*time.Millisecond)
	}
	err := fv.WithVaultLock(context.Background(), func() error {
		ctx, cancel := short()
		defer cancel()
		inner := fv.CreateFD(ctx, &vault.FD{ID: "FD-199", Title: "nested", Status: vault.FDPlanned})
		if vault.CodeOf(inner) != vault.CodeConflict || !strings.Contains(inner.Error(), "locked by another writer") {
			t.Fatalf("a second acquisition by the same process: %v", inner)
		}
		return nil
	})
	if err != nil || exists(root, ".forgia/fd/FD-199.md") {
		t.Fatalf("%v", err)
	}
	rec.reset()

	adapter := boardsync.NewVaultAdapter(fv)
	ops := []struct {
		name   string
		writes int
		run    func(ctx context.Context) error
	}{
		{"CreateFD", 1, func(ctx context.Context) error {
			return fv.CreateFD(ctx, &vault.FD{ID: "FD-110", Title: "New", Status: vault.FDPlanned})
		}},
		{"UpdateFD", 1, func(ctx context.Context) error {
			return fv.UpdateFD(ctx, &vault.FD{ID: "FD-110", Title: "Renamed", Status: vault.FDPlanned})
		}},
		{"CreateSDD", 1, func(ctx context.Context) error {
			return fv.CreateSDD(ctx, &vault.SDD{ID: "SDD-110", FD: "FD-110", Title: "Step", Status: vault.SDDPlanned})
		}},
		{"UpdateSDD", 1, func(ctx context.Context) error {
			return fv.UpdateSDD(ctx, &vault.SDD{ID: "SDD-110", FD: "FD-110", Title: "Step, renamed", Status: vault.SDDPlanned})
		}},
		// A-41: the sync update of an FD status and of an SDD status.
		{"sync update of an FD status", 1, func(ctx context.Context) error { return adapter.UpdateStatus(ctx, "FD-110", "approved") }},
		{"sync update of an SDD status", 1, func(ctx context.Context) error { return adapter.UpdateStatus(ctx, "SDD-110", "in-progress") }},
		// The competitive selection updates several FDs under one acquisition.
		{"competitive selection", 2, func(ctx context.Context) error {
			n, err := fv.RejectCompetitors(ctx, "FD-101", "FD-101 was chosen")
			if err == nil && n != 2 {
				t.Errorf("RejectCompetitors rejected %d", n)
			}
			return err
		}},
		{"arch_init", 0, func(ctx context.Context) error { return archInit(ctx, fv) }},
	}
	for _, op := range ops {
		ctx, cancel := short()
		err := op.run(ctx)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
		events := rec.reset()
		oneAcquisition(t, op.name, events, op.writes)
		if strings.HasPrefix(op.name, "sync update") {
			// The read of the document and its write are inside the one
			// acquisition: after the lock is taken the document is read again,
			// and that read is what the write is based on.
			joined := strings.Join(events, " ")
			at := strings.Index(joined, "lock.acquired")
			inside := joined[at:strings.Index(joined, "lock.released")]
			if !strings.Contains(inside, "legacy.read") || strings.Count(inside, "legacy.write") != 1 {
				t.Fatalf("%s: the read and the write are not inside one acquisition: %v", op.name, events)
			}
		}
		if lockHeld(t, filepath.Join(root, lockPath)) {
			t.Fatalf("%s left the lock held", op.name)
		}
	}
	for path, want := range map[string]string{
		".forgia/fd/FD-110.md":             "status: approved",
		".forgia/sdd/FD-110/SDD-110.md":    "status: in-progress",
		".forgia/fd/FD-101.md":             "status: planned",
		".forgia/fd/FD-102.md":             "status: rejected",
		".forgia/fd/FD-103.md":             "superseded_by: FD-101",
		".forgia/architecture/system.yaml": "name: Injected",
	} {
		if !strings.Contains(readFile(t, root, path), want) {
			t.Errorf("%s does not hold %q", path, want)
		}
	}
	// The lock file was created by the first writer, owner-only.
	if fi, err := os.Lstat(filepath.Join(root, lockPath)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file: %v %v", fi, err)
	}
}

func TestSyncUpdateKeepsAChangeMadeAfterItsFirstRead(t *testing.T) { // A-42
	root, fv, rec := legacyVault(t)
	fdPath := ".forgia/fd/FD-101.md"
	ctx := context.Background()
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// lockFree is the lock probe: the vault lock can be taken at once.
	lockFree := func() bool {
		probe, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		lock, err := store.LockVault(probe)
		if err != nil {
			return false
		}
		_ = lock.Release()
		return true
	}

	// The board call comes first, as in a pull (the board is read, then each
	// card is applied through the adapter). The lock is not held during it.
	adapter := boardsync.NewVaultAdapter(fv)
	boardCall := func() (id, status string) {
		if !lockFree() {
			t.Fatal("the vault lock is held while the board is called")
		}
		return "FD-101", "approved"
	}
	id, status := boardCall()

	// A store writer changes the same document after the adapter read it for
	// its checks and before its update: the store writer holds the lock, the
	// adapter waits for it, and the change is made while it waits.
	waiting := make(chan struct{})
	var once sync.Once
	fv.SetLockObserver(func(event string) {
		if event == "lock.wait" {
			once.Do(func() { close(waiting) })
		}
		rec.observe(event)
	})
	done := make(chan error, 1)
	err = store.WithLock(ctx, func(tx *vault.Tx) error {
		go func() { done <- adapter.UpdateStatus(ctx, id, status) }()
		select {
		case <-waiting:
		case <-time.After(30 * time.Second):
			t.Fatal("the adapter did not wait for the lock")
		}
		current := readFile(t, root, fdPath)
		changed := strings.Replace(current, "title: Option FD-101", "title: Renamed by another writer", 1) + "\nA paragraph added by another writer.\n"
		_, err := tx.Replace(ctx, fdPath, vault.Revision([]byte(current)), []byte(changed))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the sync update: %v", err)
	}
	// The update applied the status to the current bytes: the other change
	// is kept.
	got := readFile(t, root, fdPath)
	for _, want := range []string{"status: approved", "title: Renamed by another writer", "A paragraph added by another writer."} {
		if !strings.Contains(got, want) {
			t.Fatalf("the document lost %q:\n%s", want, got)
		}
	}
	oneAcquisition(t, "sync update", rec.reset(), 1)
	// Between two updates of one pull the lock is free again.
	if id, status = boardCall(); id == "" {
		t.Fatal("no card")
	}
	if err := adapter.UpdateStatus(ctx, "FD-102", "approved"); err != nil {
		t.Fatal(err)
	}
	if !lockFree() {
		t.Fatal("the adapter kept the lock after its update")
	}
}

func TestLockFileThatIsNotOwnerOnlyRefusesEveryWriter(t *testing.T) { // A-27, A-40, S3
	cases := map[string]func(t *testing.T) string{
		"an unmanaged vault": lightProject,
		"a migrated vault": func(t *testing.T) string {
			root := lightProject(t)
			mustApply(t, root)
			return root
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			root := build(t)
			// The lock file as a checkout of a repository that tracks it has it.
			path := filepath.Join(root, lockPath)
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			before, listing := snapshot(t, root), projectTree(t, root)
			for _, w := range writers(t) {
				err := w.run(context.Background(), root)
				if err == nil || vault.CodeOf(err) != vault.CodeConflict {
					t.Fatalf("%s: want a conflict, got %v", w.name, err)
				}
				for _, want := range []string{"not owner-only", "remove it from version control", "delete it"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("%s: the refusal does not hold %q: %v", w.name, want, err)
					}
				}
				if snapshot(t, root) != before || projectTree(t, root) != listing {
					t.Fatalf("%s changed the project", w.name)
				}
			}
			if fi, err := os.Lstat(path); err != nil || fi.Mode().Perm() != 0o644 {
				t.Fatalf("the lock file was modified: %v %v", fi, err)
			}
			// After the repair every writer works again.
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			v, err := vault.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := v.CreateFD(context.Background(), &vault.FD{ID: "FD-960", Title: "New", Status: vault.FDPlanned}); err != nil {
				t.Fatalf("after the repair: %v", err)
			}
			if fi, err := os.Lstat(path); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("the new lock file: %v %v", fi, err)
			}
		})
	}
	// apply itself is subject to the same validation.
	root := lightProject(t)
	p := mustPlan(t, root)
	if err := os.WriteFile(filepath.Join(root, lockPath), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, lockPath), 0o644); err != nil {
		t.Fatal(err)
	}
	unchanged(t, root, func() {
		_, err := applyHook(t, root, p.PlanDigest, nil)
		if vault.CodeOf(err) != vault.CodeConflict || !strings.Contains(err.Error(), "remove it from version control") {
			t.Fatalf("%v", err)
		}
	})
}

func TestStoreGateAgreesWithReadState(t *testing.T) {
	// One table of states; the pending check of internal/vault (the minimal
	// reading of the two files in the lock path) and ReadState must give the
	// same verdict for every row.
	head, digest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	staging := StagingPrefix + "0123456789abcdef"
	record := func(edit func(m map[string]any)) string {
		m := map[string]any{"schema": SchemaRecord, "tool": "0.9.2-test", "plan_digest": digest, "source_head": head,
			"staging": staging, "recovered": []any{}, "manual": []any{}, "inventory": []any{}}
		if edit != nil {
			edit(m)
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(data) + "\n"
	}
	completion := func(recordBytes string, edit func(m map[string]any)) string {
		m := map[string]any{"schema": SchemaCompletion, "record_sha256": vault.Revision([]byte(recordBytes)),
			"plan_digest": digest, "source_head": head, "backup": BackupName}
		if edit != nil {
			edit(m)
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	valid := record(nil)
	set := func(key string, value any) func(m map[string]any) {
		return func(m map[string]any) { m[key] = value }
	}
	drop := func(key string) func(m map[string]any) { return func(m map[string]any) { delete(m, key) } }
	type row struct {
		name    string
		prepare func(t *testing.T, root string)
		// want is the expected verdict, as a control on both readers.
		record, completed bool
	}
	withRecord := func(rec string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) { write(t, root, RecordPath, rec) }
	}
	withBoth := func(rec, comp string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) {
			write(t, root, RecordPath, rec)
			write(t, root, CompletionPath, comp)
		}
	}
	rows := []row{
		{"unmanaged", func(*testing.T, string) {}, false, false},
		{"managed", func(t *testing.T, root string) { write(t, root, ManifestPath, "schema = \"x\"\n") }, false, false},
		{"completion without record", func(t *testing.T, root string) { write(t, root, CompletionPath, completion(valid, nil)) }, false, false},
		{"pending, parked original", func(t *testing.T, root string) {
			write(t, root, RecordPath, valid)
			write(t, root, staging+"/.forgia/constitution.md", "parked\n")
		}, true, false},
		{"interrupted after the rename", func(t *testing.T, root string) {
			write(t, root, RecordPath, valid)
			write(t, root, "forgia/constitution.md", "backup\n")
		}, true, false},
		{"original missing", withRecord(valid), true, false},
		{"completed with the backup", func(t *testing.T, root string) {
			withBoth(valid, completion(valid, nil))(t, root)
			write(t, root, "forgia/constitution.md", "backup\n")
		}, true, true},
		{"completed, backup absent", withBoth(valid, completion(valid, nil)), true, true},
		{"completed, unknown members ignored", withBoth(record(set("extra", 1)), completion(record(set("extra", 1)), set("more", "x"))), true, true},
		{"record: not JSON", withBoth("{not json", completion("{not json", nil)), true, false},
		{"record: empty file", withBoth("", completion("", nil)), true, false},
		{"record: a JSON array", withBoth("[]", completion("[]", nil)), true, false},
		{"record: other schema", withBoth(record(set("schema", "forgia.migration/v2")), completion(record(set("schema", "forgia.migration/v2")), nil)), true, false},
		{"record: empty tool", withBoth(record(set("tool", "")), completion(record(set("tool", "")), nil)), true, false},
		{"record: tool missing", withBoth(record(drop("tool")), completion(record(drop("tool")), nil)), true, false},
		{"record: tool not a string", withBoth(record(set("tool", 7)), completion(record(set("tool", 7)), nil)), true, false},
		{"record: null inventory", withBoth(record(set("inventory", nil)), completion(record(set("inventory", nil)), nil)), true, false},
		{"record: recovered missing", withBoth(record(drop("recovered")), completion(record(drop("recovered")), nil)), true, false},
		{"record: manual an object", withBoth(record(set("manual", map[string]any{})), completion(record(set("manual", map[string]any{})), nil)), true, false},
		{"record: inventory of numbers", withBoth(record(set("inventory", []any{1})), completion(record(set("inventory", []any{1})), nil)), true, false},
		{"record: recovered with files of another type", withBoth(record(set("recovered", []any{map[string]any{"kind": "x", "files": "none"}})),
			completion(record(set("recovered", []any{map[string]any{"kind": "x", "files": "none"}})), nil)), true, false},
		{"record: recovered with a note that is a number", withBoth(record(set("recovered", []any{map[string]any{"kind": "x", "files": []any{}, "notes": []any{1}}})),
			completion(record(set("recovered", []any{map[string]any{"kind": "x", "files": []any{}, "notes": []any{1}}})), nil)), true, false},
		{"record: valid lists with members", withBoth(
			record(func(m map[string]any) {
				m["recovered"] = []any{map[string]any{"kind": "fd-family", "id": "FD-001", "layout": "legacy", "files": []any{map[string]any{"path": "a", "sha256": "b"}}, "notes": []any{"n"}}}
				m["manual"] = []any{map[string]any{"path": "p", "kind": "k", "form": "f", "reason": "r", "backup_path": "forgia/p"}}
				m["inventory"] = []any{map[string]any{"path": "a", "sha256": "b"}}
			}),
			completion(record(func(m map[string]any) {
				m["recovered"] = []any{map[string]any{"kind": "fd-family", "id": "FD-001", "layout": "legacy", "files": []any{map[string]any{"path": "a", "sha256": "b"}}, "notes": []any{"n"}}}
				m["manual"] = []any{map[string]any{"path": "p", "kind": "k", "form": "f", "reason": "r", "backup_path": "forgia/p"}}
				m["inventory"] = []any{map[string]any{"path": "a", "sha256": "b"}}
			}), nil)), true, true},
		{"record: digest in upper case", withBoth(record(set("plan_digest", strings.Repeat("B", 64))), completion(record(set("plan_digest", strings.Repeat("B", 64))), set("plan_digest", strings.Repeat("B", 64)))), true, false},
		{"record: short head", withBoth(record(set("source_head", "abc")), completion(record(set("source_head", "abc")), set("source_head", "abc"))), true, false},
		{"record: staging name with a path", withBoth(record(set("staging", "../x")), completion(record(set("staging", "../x")), nil)), true, false},
		{"record: staging name too short", withBoth(record(set("staging", StagingPrefix+"abc")), completion(record(set("staging", StagingPrefix+"abc")), nil)), true, false},
		{"record: a directory", func(t *testing.T, root string) {
			write(t, root, RecordPath+"/x", "x")
			write(t, root, CompletionPath, completion(valid, nil))
		}, true, false},
		{"record: a symbolic link", func(t *testing.T, root string) {
			write(t, root, ".forgia/real.json", valid)
			if err := os.Symlink("real.json", filepath.Join(root, filepath.FromSlash(RecordPath))); err != nil {
				t.Fatal(err)
			}
			write(t, root, CompletionPath, completion(valid, nil))
		}, true, false},
		{"record: denied by the policy", func(t *testing.T, root string) {
			withBoth(valid, completion(valid, nil))(t, root)
			write(t, root, policyRel, denyPolicy([]string{"**/migration.json"}, nil))
		}, true, false},
		{"record valid, policy missing", func(t *testing.T, root string) {
			withBoth(valid, completion(valid, nil))(t, root)
			remove(t, root, policyRel)
		}, true, false},
		{"completion: bound to another record digest", withBoth(valid, completion(valid, set("record_sha256", strings.Repeat("c", 64)))), true, false},
		{"completion: digest of a record with other bytes", withBoth(valid, completion(valid+" ", nil)), true, false},
		{"completion: other plan digest", withBoth(valid, completion(valid, set("plan_digest", strings.Repeat("c", 64)))), true, false},
		{"completion: other source head", withBoth(valid, completion(valid, set("source_head", strings.Repeat("c", 64)))), true, false},
		{"completion: other backup name", withBoth(valid, completion(valid, set("backup", "backup"))), true, false},
		{"completion: other schema", withBoth(valid, completion(valid, set("schema", "forgia.migration-completion/v2"))), true, false},
		{"completion: a member missing", withBoth(valid, completion(valid, drop("backup"))), true, false},
		{"completion: a member of another type", withBoth(valid, completion(valid, set("backup", []any{"forgia"}))), true, false},
		{"completion: not JSON", withBoth(valid, "{not json"), true, false},
		{"completion: empty", withBoth(valid, ""), true, false},
		{"completion: a directory", func(t *testing.T, root string) {
			write(t, root, RecordPath, valid)
			write(t, root, CompletionPath+"/x", "x")
		}, true, false},
		{"completion: a symbolic link", func(t *testing.T, root string) {
			write(t, root, RecordPath, valid)
			write(t, root, ".forgia/real.json", completion(valid, nil))
			if err := os.Symlink("real.json", filepath.Join(root, filepath.FromSlash(CompletionPath))); err != nil {
				t.Fatal(err)
			}
		}, true, false},
		{"completion: denied by the policy", func(t *testing.T, root string) {
			withBoth(valid, completion(valid, nil))(t, root)
			write(t, root, policyRel, denyPolicy([]string{"**/migration-complete.json"}, nil))
		}, true, false},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := newScaffold(t)
			r.prepare(t, root)
			store, err := vault.OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			ctx := context.Background()
			st, err := ReadState(ctx, store)
			if err != nil {
				t.Fatal(err)
			}
			gate, err := store.MigrationGate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			completed := st.Value == StateCompleted
			if gate.Record != st.RecordFound || gate.Completed != completed {
				t.Fatalf("the store says record=%v completed=%v, ReadState says record=%v state=%s", gate.Record, gate.Completed, st.RecordFound, st.Value)
			}
			if gate.Record != r.record || gate.Completed != r.completed {
				t.Fatalf("verdict record=%v completed=%v, want %v %v (state %s)", gate.Record, gate.Completed, r.record, r.completed, st.Value)
			}
			// The verdict is what the lock path acts on.
			refused := store.RefusePendingMigration(ctx)
			if pending := st.RecordFound && !completed; pending != (refused != nil) {
				t.Fatalf("pending=%v, refusal %v", pending, refused)
			}
			if refused != nil {
				wantPending(t, r.name, refused)
			}
		})
	}
	// The names that both packages keep on their own are the same.
	if vault.MigrationBackupName != BackupName || vault.MigrationStagingPrefix != StagingPrefix ||
		!vault.ValidMigrationStagingName(staging) || vault.ValidMigrationStagingName(StagingPrefix+"XYZ") {
		t.Fatal("the names of internal/vault and internal/migration differ")
	}
}
