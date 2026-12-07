package archive

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// probe runs the two lock probes of section 6 through a second Store handle on
// the same root with a 50 ms context.
func probe(s2 *vault.Store) (vaultErr, archiveErr error) {
	c1, cancel1 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel1()
	vaultErr = s2.WithLock(c1, func(tx *vault.Tx) error { return nil })
	c2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	archiveErr = s2.WithNamedLock(c2, archiveLock, func(ctx context.Context) error { return nil })
	return
}

// The step points of 005A fire with the vault lock and the archive lock held
// (the table of section 6); outside the closures both are free.
func TestLockProbeAtEveryStepPoint(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	s2, err := vault.OpenStore(w.root)
	w.must(err)
	defer s2.Close()
	type obs struct{ v, a error }
	got := map[string]obs{}
	w.k.Step = StepFunc(func(point string) error {
		v, a := probe(s2)
		got[point] = obs{v, a}
		return nil
	})
	if v, a := probe(s2); v != nil || a != nil {
		t.Fatalf("locks held before the operation: %v %v", v, a)
	}
	if _, err := mkRelease(t, w, "r-probe", "s", riOf(res.Items[0])...); err != nil {
		t.Fatal(err)
	}
	table := map[string]struct{ vaultHeld, archiveHeld bool }{
		"release.after_json": {true, true},
		"release.after_view": {true, true},
	}
	for point, want := range table {
		o, ok := got[point]
		if !ok {
			t.Errorf("point %s did not fire", point)
			continue
		}
		if (vault.CodeOf(o.v) == vault.CodeConflict) != want.vaultHeld || (o.v != nil) != want.vaultHeld {
			t.Errorf("%s: vault probe %v, vault lock held=%v", point, o.v, want.vaultHeld)
		}
		if (vault.CodeOf(o.a) == vault.CodeConflict) != want.archiveHeld || (o.a != nil) != want.archiveHeld {
			t.Errorf("%s: archive probe %v, archive lock held=%v", point, o.a, want.archiveHeld)
		}
	}
	if len(got) != len(table) {
		t.Errorf("unexpected points: %v", got)
	}
	if v, a := probe(s2); v != nil || a != nil {
		t.Errorf("a lock leaked: %v %v", v, a)
	}
}

type held struct {
	release func()
	done    chan error
}

// holdVault holds the vault lock through a second handle until release.
func holdVault(t *testing.T, root string) held {
	t.Helper()
	s2, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	started, stop, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- s2.WithLock(context.Background(), func(tx *vault.Tx) error {
			close(started)
			<-stop
			return nil
		})
	}()
	<-started
	return held{release: func() { close(stop) }, done: done}
}

// holdArchive holds the archive lock through a second handle until release.
func holdArchive(t *testing.T, root string, k Kit) held {
	t.Helper()
	s2, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	started, stop, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- WithArchive(context.Background(), s2, k, func(ctx context.Context) error {
			close(started)
			<-stop
			return nil
		})
	}()
	<-started
	return held{release: func() { close(stop) }, done: done}
}

// readOnlyPhases runs every read-only phase within 2 s.
func readOnlyPhases(t *testing.T, w *world, res archiveResult, label string) {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rs := NewResolver(w.s, w.k)
	it, err := rs.Item(c, seqRef(res.Items[0]))
	if err != nil {
		t.Fatalf("%s: item: %v", label, err)
	}
	l, err := rs.Locate(c, it)
	if err != nil {
		t.Fatalf("%s: locate: %v", label, err)
	}
	if _, err := rs.ReadFile(c, l, l.Files[0].LogicalPath); err != nil {
		t.Errorf("%s: read: %v", label, err)
	}
	if _, err := VerifyPack(c, w.s, w.k, PackRel(res.Packs[0]), PackExpect{}, Limits{}); err != nil {
		t.Errorf("%s: VerifyPack: %v", label, err)
	}
	if rc, err := OpenPackMember(c, w.s, w.k, PackRel(res.Packs[0]), MemberRef{Member: memberName(it.ItemRevision, l.Files[0].LogicalPath), SHA256: l.Files[0].SHA256, Size: l.Files[0].Size}, Limits{}); err != nil {
		t.Errorf("%s: OpenPackMember: %v", label, err)
	} else {
		_ = rc.Close()
	}
	if _, err := Extract(c, w.s, w.k, ExtractRequest{Ref: seqRef(res.Items[0]), To: filepath.Join(outDir(t), "x")}); err != nil {
		t.Errorf("%s: Extract: %v", label, err)
	}
	if _, err := ListItems(c, w.s, w.k, ListFilter{}); err != nil {
		t.Errorf("%s: ListItems: %v", label, err)
	}
	if _, err := Counts(c, w.s, w.k); err != nil {
		t.Errorf("%s: Counts: %v", label, err)
	}
	if _, err := ListJournals(c, w.s, w.k); err != nil {
		t.Errorf("%s: ListJournals: %v", label, err)
	}
	if _, err := LoadIndexes(c, w.s, w.k); err != nil {
		t.Errorf("%s: LoadIndexes: %v", label, err)
	}
	if _, err := ReadCatalog(c, w.s, w.k, idSDD); err != nil {
		t.Errorf("%s: ReadCatalog: %v", label, err)
	}
	if cand, err := Collect(c, w.s, w.s, w.k, w.idFD(), Selection{}); err != nil || cand == nil {
		t.Errorf("%s: Collect: %v", label, err)
	}
}

func TestInverseReadsTakeNeitherLock(t *testing.T) {
	// the vault lock is held externally
	w, res := archivedWorld(t, Limits{}, true)
	h := holdVault(t, w.root)
	readOnlyPhases(t, w, res, "vault lock held")
	h.release()
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	// only the archive lock is held: reads succeed, CreateRelease and Verify conflict after the deadline
	w2, res2 := archivedWorld(t, Limits{}, true)
	ha := holdArchive(t, w2.root, w2.k)
	readOnlyPhases(t, w2, res2, "archive lock held")
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	_, err := CreateRelease(short, w2.s, w2.k, ReleaseRequest{Name: "r-i", Summary: "s", Items: riOf(res2.Items[0]), Now: w2.now()})
	cancel()
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("CreateRelease under a held archive lock: %v", err)
	}
	short, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	_, err = Verify(short, w2.s, w2.k, VerifyRequest{})
	cancel()
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("Verify under a held archive lock: %v", err)
	}
	if exists(w2.root, releaseRel("r-i")) {
		t.Error("a conflicting CreateRelease wrote")
	}
	// both locks held (archive first, then vault: the lock order): reads still succeed
	hv := holdVault(t, w2.root)
	readOnlyPhases(t, w2, res2, "both locks held")
	hv.release()
	if err := <-hv.done; err != nil {
		t.Fatal(err)
	}
	ha.release()
	if err := <-ha.done; err != nil {
		t.Fatal(err)
	}
}

// Trace assertions of section 6 over CreateRelease, Verify, Extract and a
// resolution of 100 items.
func TestTraceAssertionsOverTheOperations(t *testing.T) {
	r := &rec{}
	w, res := archivedWorld(t, Limits{MaxMembers: 20}, true)
	w.k.Trace = r.trace
	// CreateRelease
	if _, err := mkRelease(t, w, "r-tr", "s", riOf(res.Items...)...); err != nil {
		t.Fatal(err)
	}
	assertLockDiscipline(t, r.events)
	begins := 0
	for _, e := range r.events {
		if e.Op == "archive.begin" {
			begins++
		}
	}
	if begins != 1 {
		t.Errorf("archive.begin %d times", begins)
	}
	// Verify: archive lock, no vault lock (the directory exists)
	r.events = nil
	if _, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true}); err != nil {
		t.Fatal(err)
	}
	assertLockDiscipline(t, r.events)
	for _, e := range r.events {
		if e.Op == "vault.begin" {
			t.Errorf("Verify took the vault lock: %+v", e)
		}
	}
	if r.events[0].Op != "archive.begin" || r.events[len(r.events)-1].Op != "archive.end" {
		t.Errorf("Verify is not bracketed by the archive lock: %v", r.ops())
	}
	// Extract and a resolution of 100 items take no lock at all
	r.events = nil
	if _, err := Extract(ctx(), w.s, w.k, ExtractRequest{Release: "r-tr", To: filepath.Join(outDir(t), "x")}); err != nil {
		t.Fatal(err)
	}
	rs := NewResolver(w.s, w.k)
	for i := 0; i < 100; i++ {
		locate(t, rs, seqRef(res.Items[i%len(res.Items)]))
	}
	for _, e := range r.events {
		if e.Op == "vault.begin" || e.Op == "archive.begin" {
			t.Fatalf("a read took a lock: %+v", e)
		}
	}
	// the directory creation before the lock exists is the only vault.begin outside the archive lock
	w2 := newWorld(t)
	r2 := &rec{}
	w2.k.Trace = r2.trace
	if err := WithArchive(ctx(), w2.s, w2.k, func(ctx context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	assertLockDiscipline(t, r2.events)
	if r2.events[0].Op != "vault.begin" || r2.events[0].Name != "archive.ensure" {
		t.Errorf("events %v", r2.ops())
	}
}

// Kit.Trace == nil changes no behavior: equal trees with and without a recorder.
func TestNilTraceKeepsBehaviorOfTheOperations(t *testing.T) {
	run := func(trace func(Event)) string {
		w, res := archivedWorld(t, Limits{}, true)
		w.k.Trace = trace
		if _, err := mkRelease(t, w, "r-n", "s", riOf(res.Items...)...); err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: seqRef(res.Items[0]), To: filepath.Join(outDir(t), "x")}); err != nil {
			t.Fatal(err)
		}
		return w.tree()
	}
	r := &rec{}
	if run(nil) != run(r.trace) || len(r.events) == 0 {
		t.Error("a trace recorder changes the result")
	}
}
