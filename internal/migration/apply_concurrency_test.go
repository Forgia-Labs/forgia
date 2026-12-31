package migration

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-003: real concurrent writers against a migration that is paused
// at a step (cases A-20 to A-23). Every test compares the tree digests of
// .forgia, the staging directory and forgia/.

var errDecision = errors.New("the validator disagrees")

func failDecision(point string) error {
	if point == "migration.decision.fail" {
		return errDecision
	}
	return nil
}

func TestWritersAreRefusedWhileTheMigrationIsPaused(t *testing.T) { // A-20
	cases := []struct {
		name, point string
		fail        bool // the decision fails, so the run exchanges back
		pending     bool // the vault reads as pending at the pause
	}{
		{"at the exchange", "migration.after_exchange", false, true},
		{"at the decision", "migration.after_decision", false, true},
		{"at the rename", "migration.after_rename", false, true},
		{"during an exchange back, before it", "migration.back.before_exchange", true, true},
		{"during an exchange back, after it", "migration.back.after_exchange", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := lightProject(t)
			p := mustPlan(t, root)
			presetLock(t, root)
			original := treeDigest(t, filepath.Join(root, ".forgia"))
			var extra vault.FaultHook
			if tc.fail {
				extra = failDecision
			}
			run := startApply(t, root, p.PlanDigest, tc.point, extra)
			// The migration holds its locks while it is paused.
			if !lockHeld(t, filepath.Join(root, lockPath)) {
				t.Fatal("the lock of the live vault is not held at the pause")
			}
			// Each writer starts now and is refused with a conflict; the three
			// trees are compared before and after each of them.
			refusedWriters(t, root, tc.pending)
			res, err := run.finish()
			if tc.fail {
				wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
				if treeDigest(t, filepath.Join(root, ".forgia")) != original || exists(root, "forgia") {
					t.Fatal("the original vault is not back, byte-identical")
				}
				return
			}
			if err != nil || !res.Written {
				t.Fatalf("%+v %v", res, err)
			}
			if treeDigest(t, filepath.Join(root, "forgia")) != original {
				t.Fatal("forgia/ is not the original vault")
			}
		})
	}
}

// waiter is a writer whose progress through the lock path is observed with
// the lock observer of its store.
type waiter struct {
	mu     sync.Mutex
	events []string
	// waiting is closed when the writer first finds its lock file held.
	waiting chan struct{}
	once    sync.Once
	// gate, when set, is called at lock.before_open.
	gate func()
}

func newWaiter() *waiter { return &waiter{waiting: make(chan struct{})} }

func (w *waiter) observe(event string) {
	w.mu.Lock()
	w.events = append(w.events, event)
	w.mu.Unlock()
	switch event {
	case "lock.before_open":
		if w.gate != nil {
			w.gate()
		}
	case "lock.wait":
		w.once.Do(func() { close(w.waiting) })
	}
}

func (w *waiter) count(point string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, e := range w.events {
		if e == point {
			n++
		}
	}
	return n
}

func (w *waiter) wait(t *testing.T) {
	t.Helper()
	select {
	case <-w.waiting:
	case <-time.After(30 * time.Second):
		t.Fatal("the writer did not start waiting for the lock")
	}
}

// storeWrite is a store writer: one document created in a transaction.
func storeWrite(root string, w *waiter, rel string) error {
	store, err := vault.OpenStore(root)
	if err != nil {
		return err
	}
	defer store.Close()
	ctx := context.Background()
	return store.WithLockObserver(w.observe).WithLock(ctx, func(tx *vault.Tx) error {
		_, err := tx.Create(ctx, rel, []byte("written by a store writer\n"))
		return err
	})
}

// legacyWrite is a legacy document writer: a read-modify-write of FD-001.
func legacyWrite(root string, w *waiter) error {
	v, err := vault.Open(root)
	if err != nil {
		return err
	}
	fv := v.(*vault.FileVault)
	fv.SetLockObserver(w.observe)
	return fv.UpdateFDFunc(context.Background(), "FD-001", func(fd *vault.FD) error {
		fd.Status = vault.FDInProgress
		return nil
	})
}

func TestWriterWaitingOnTheOriginalLockLandsInTheNewVault(t *testing.T) { // A-21
	root := lightProject(t)
	p := mustPlan(t, root)
	presetLock(t, root)
	original := treeDigest(t, filepath.Join(root, ".forgia"))
	run := startApply(t, root, p.PlanDigest, "migration.after_head_check", nil)

	// Both writers pass the pending check (the vault is not migrated yet),
	// open the lock file of the original and wait on it.
	const note = ".forgia/notes/from-store.md"
	storeW, legacyW := newWaiter(), newWaiter()
	var wg sync.WaitGroup
	var storeErr, legacyErr error
	wg.Add(2)
	go func() { defer wg.Done(); storeErr = storeWrite(root, storeW, note) }()
	go func() { defer wg.Done(); legacyErr = legacyWrite(root, legacyW) }()
	storeW.wait(t)
	legacyW.wait(t)
	before := snapshot(t, root)
	if before.backup != "absent" {
		t.Fatal("the migration is not paused before the exchange")
	}

	// The migration completes. Each writer wakes on the lock of what is now
	// forgia/, sees that it is not the lock file of the current .forgia, and
	// takes that one.
	if res, err := run.finish(); err != nil || !res.Written {
		t.Fatalf("%+v %v", res, err)
	}
	wg.Wait()
	if storeErr != nil || legacyErr != nil {
		t.Fatalf("the writers: %v, %v", storeErr, legacyErr)
	}
	for name, w := range map[string]*waiter{"store": storeW, "legacy": legacyW} {
		if w.count("lock.retry") != 1 || w.count("lock.acquired") != 1 {
			t.Fatalf("%s writer: %d retries, %d acquisitions (%v)", name, w.count("lock.retry"), w.count("lock.acquired"), w.events)
		}
	}
	// Each write landed once in the new vault and nowhere else.
	if readFile(t, root, note) != "written by a store writer\n" || exists(root, "forgia/notes") {
		t.Fatal("the store write is not in the new vault only")
	}
	if !strings.Contains(readFile(t, root, recoveredFD), "status: in-progress") {
		t.Fatal("the legacy write is not in the new vault")
	}
	if treeDigest(t, filepath.Join(root, "forgia")) != original {
		t.Fatal("a writer wrote into forgia/")
	}
	if len(stagingDirs(t, root)) != 0 {
		t.Fatal("a staging directory is left")
	}
	wantState(t, root, StateCompleted)
}

func TestWriterWaitingOnTheStagedLockLandsInTheOriginal(t *testing.T) { // A-22
	root := lightProject(t)
	p := mustPlan(t, root)
	presetLock(t, root)
	original := treeDigest(t, filepath.Join(root, ".forgia"))

	// The migration pauses twice: before the exchange and after it.
	beforeExchange, afterExchange := make(chan struct{}), make(chan struct{})
	goExchange, goDecide := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	var applyErr error
	go func() {
		defer close(done)
		_, applyErr = applyHook(t, root, p.PlanDigest, func(point string) error {
			switch point {
			case "migration.after_head_check":
				close(beforeExchange)
				<-goExchange
			case "migration.after_exchange":
				close(afterExchange)
				<-goDecide
			}
			return failDecision(point)
		})
	}()
	<-beforeExchange

	// Both writers pass the pending check now, before the exchange, and are
	// held just before they open the lock file.
	const note = ".forgia/notes/from-store.md"
	storeW, legacyW := newWaiter(), newWaiter()
	open := make(chan struct{})
	var passed sync.WaitGroup
	passed.Add(2)
	for _, w := range []*waiter{storeW, legacyW} {
		var first sync.Once
		w.gate = func() {
			first.Do(func() {
				passed.Done()
				<-open
			})
		}
	}
	var wg sync.WaitGroup
	var storeErr, legacyErr error
	wg.Add(2)
	go func() { defer wg.Done(); storeErr = storeWrite(root, storeW, note) }()
	go func() { defer wg.Done(); legacyErr = legacyWrite(root, legacyW) }()
	passed.Wait()

	// The exchange happens. The lock file of .forgia is now the one of the
	// staged vault, held by the migration; the writers open it and wait.
	close(goExchange)
	<-afterExchange
	staging := stagingDirs(t, root)[0]
	close(open)
	storeW.wait(t)
	legacyW.wait(t)
	staged := treeDigest(t, filepath.Join(root, ".forgia"))

	// The decision fails and the migration exchanges back. Each writer wakes
	// on the lock of the staged vault, which is no longer .forgia, and takes
	// the lock of the original.
	close(goDecide)
	<-done
	wantRefusal(t, applyErr, vault.CodeConflict, RuleVerifyFailed)
	wg.Wait()
	if storeErr != nil || legacyErr != nil {
		t.Fatalf("the writers: %v, %v", storeErr, legacyErr)
	}
	for name, w := range map[string]*waiter{"store": storeW, "legacy": legacyW} {
		if w.count("lock.retry") != 1 || w.count("lock.acquired") != 1 {
			t.Fatalf("%s writer: %d retries, %d acquisitions (%v)", name, w.count("lock.retry"), w.count("lock.acquired"), w.events)
		}
	}
	// Each write landed once in the original vault and nowhere else.
	if readFile(t, root, note) != "written by a store writer\n" || !strings.Contains(readFile(t, root, recoveredFD), "status: in-progress") {
		t.Fatal("the writes are not in the original vault")
	}
	if treeDigest(t, filepath.Join(root, staging, ".forgia")) != staged {
		t.Fatal("a writer wrote into the staged vault")
	}
	if exists(root, "forgia") || exists(root, RecordPath) {
		t.Fatal("the original is not in place")
	}
	// Apart from the two writes the original is what it was.
	remove(t, root, ".forgia/notes")
	write(t, root, recoveredFD, readFile(t, root, staging+"/"+recoveredFD))
	if treeDigest(t, filepath.Join(root, ".forgia")) != original {
		t.Fatal("the original vault holds more than the two writes")
	}
}

func TestTwoConcurrentApplies(t *testing.T) { // A-23
	for round := 0; round < 3; round++ {
		root := lightProject(t)
		p := mustPlan(t, root)
		presetLock(t, root)
		original := treeDigest(t, filepath.Join(root, ".forgia"))
		type outcome struct {
			res *ApplyResult
			err error
		}
		results := make([]outcome, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results[i].res, results[i].err = applyHook(t, root, p.PlanDigest, nil)
			}()
		}
		close(start)
		wg.Wait()
		written := 0
		for _, r := range results {
			switch {
			case r.err == nil && r.res.Written:
				written++
			case r.err == nil && !r.res.Written && r.res.State == string(StateCompleted):
				// The other run answered that the migration is completed.
			case r.err != nil && vault.CodeOf(r.err) == vault.CodeConflict:
				// A clean refusal.
			default:
				t.Fatalf("round %d: %+v %v", round, r.res, r.err)
			}
		}
		if written != 1 {
			t.Fatalf("round %d: %d runs wrote (%+v)", round, written, results)
		}
		wantState(t, root, StateCompleted)
		if treeDigest(t, filepath.Join(root, "forgia")) != original || len(stagingDirs(t, root)) != 0 {
			t.Fatalf("round %d: not one backup that is the original", round)
		}
	}
}
