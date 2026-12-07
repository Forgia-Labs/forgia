package archive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// packReq returns a request with the next world time.
func (w *world) packReq(prune bool, ids ...string) PackRequest {
	return PackRequest{Identities: ids, Prune: prune, Now: w.now()}
}

func (w *world) pack(prune bool, ids ...string) (*PackResult, error) {
	return Pack(ctx(), w.s, w.k, w.packReq(prune, ids...))
}

func (w *world) mustPack(prune bool, ids ...string) *PackResult {
	w.t.Helper()
	r, err := w.pack(prune, ids...)
	if err != nil {
		w.t.Fatalf("pack %v: %v", ids, err)
	}
	return r
}

func (w *world) packAll(prune bool) (*PackResult, error) {
	return Pack(ctx(), w.s, w.k, PackRequest{All: true, Prune: prune, Now: w.now()})
}

// recorder records Step calls and trace events and can crash at one index.
type recorder struct {
	mu     sync.Mutex
	points []string
	events []Event
	crash  int // 1-based index of the call that fails; 0 never
	err    error
	probe  func(point string)
}

var errCrash = errors.New("simulated crash")

func (rc *recorder) Step(point string) error {
	rc.mu.Lock()
	rc.points = append(rc.points, point)
	n := len(rc.points)
	rc.mu.Unlock()
	if rc.probe != nil {
		rc.probe(point)
	}
	if rc.crash > 0 && n == rc.crash {
		return errCrash
	}
	return nil
}

func (rc *recorder) trace(e Event) {
	rc.mu.Lock()
	rc.events = append(rc.events, e)
	rc.mu.Unlock()
}

// record wires a recorder into the world's kit.
func (w *world) record() *recorder {
	rc := &recorder{}
	w.k.Step = rc
	w.k.Trace = rc.trace
	return rc
}

func (w *world) crashAt(point string, nth int) *recorder {
	rc := &recorder{}
	w.k.Step = StepFunc(func(p string) error {
		rc.points = append(rc.points, p)
		if p == point {
			nth--
			if nth == 0 {
				return errCrash
			}
		}
		return nil
	})
	return rc
}

func (w *world) noHooks() { w.k.Step, w.k.Trace = nil, nil }

func (w *world) journals() []JournalFile {
	w.t.Helper()
	js, err := ListJournals(ctx(), w.s, w.k)
	w.must(err)
	return js
}

func (w *world) onlyJournal() *Journal {
	w.t.Helper()
	js := w.journals()
	if len(js) != 1 || js[0].Journal == nil {
		w.t.Fatalf("want exactly one valid journal, got %d", len(js))
	}
	return js[0].Journal
}

func (w *world) journalStates() []string {
	var out []string
	for _, j := range w.journals() {
		if j.Journal == nil {
			out = append(out, j.Txn+":corrupt")
		} else {
			out = append(out, j.Journal.State)
		}
	}
	return out
}

// listRel lists the regular files below rel (project-relative), sorted.
func (w *world) listRel(rel string) []string {
	w.t.Helper()
	var out []string
	base := w.abs(rel)
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		r, _ := filepath.Rel(base, p)
		out = append(out, filepath.ToSlash(r))
		return nil
	})
	sort.Strings(out)
	return out
}

func (w *world) packNames() []string {
	var out []string
	for _, n := range w.listRel(packsDir) {
		if s, ok := strings.CutSuffix(n, ".zip"); ok {
			out = append(out, s)
		}
	}
	return out
}

func (w *world) indexNames() []string {
	var out []string
	for _, n := range w.listRel(packsDir) {
		if s, ok := strings.CutSuffix(n, ".index.json"); ok {
			out = append(out, s)
		}
	}
	return out
}

func (w *world) catalogItems(id Identity) []CatalogItem {
	w.t.Helper()
	items, err := ReadCatalog(ctx(), w.s, w.k, id)
	w.must(err)
	return items
}

// legacyID returns the identity of a legacy FD.
func legacyID(id string) Identity { return Identity{Kind: KindLegacyFD, ID: id} }

// resolves reports whether ref resolves to a located item whose files all read.
func (w *world) resolves(ref string) error {
	rs := NewResolver(w.s, w.k)
	it, err := rs.Item(ctx(), ref)
	if err != nil {
		return err
	}
	l, err := rs.Locate(ctx(), it)
	if err != nil {
		return err
	}
	for _, f := range l.Files {
		b, err := rs.ReadFile(ctx(), l, f.LogicalPath)
		if err != nil {
			return err
		}
		if sha(b) != f.SHA256 {
			return fmt.Errorf("digest of %s differs", f.LogicalPath)
		}
	}
	return nil
}

func (w *world) mustResolve(ref string) {
	w.t.Helper()
	if err := w.resolves(ref); err != nil {
		w.t.Fatalf("%s does not resolve: %v", ref, err)
	}
}

func (w *world) refOf(it ItemResult) string { return it.Identity + "@" + it.ItemRevision }

func (w *world) verifyClean(deep bool) {
	w.t.Helper()
	rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: deep})
	w.must(err)
	if !rep.Verified {
		w.t.Fatalf("verify reports issues: %+v", rep.Issues)
	}
}

func fileExists(p string) bool { _, err := os.Lstat(p); return err == nil }

// freshTmpDir returns a scratch directory outside the vault.
func newClock() time.Time { return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC) }

func (w *world) plantFile(rel string, data []byte) { writeFile(w.t, w.root, rel, data) }

func openSecond(t *testing.T, root string) *vault.Store {
	t.Helper()
	s2, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	return s2
}

// treeSansArchive is the tree digest of everything but the archive directory
// (the archive lock file and its directory are created by any archive call).
func (w *world) treeSansArchive() string {
	skip := []string{".forgia/archive"}
	_ = filepath.WalkDir(w.abs(archiveDir), func(p string, d fs.DirEntry, err error) error {
		if err == nil {
			r, _ := filepath.Rel(w.root, p)
			skip = append(skip, filepath.ToSlash(r))
		}
		return nil
	})
	return treeDigestSkip(w.t, w.root, skip...)
}

// runFor returns a txnRun positioned on the last journal of the world.
func (w *world) runFor(mode string) *txnRun {
	w.t.Helper()
	js := w.journals()
	jf := js[len(js)-1]
	if jf.Journal == nil {
		w.t.Fatal("the last journal is corrupt")
	}
	r := newRun(w.s, w.k, w.k.EffectiveLimits(), w.now(), mode)
	r.j, r.jrev = *jf.Journal, jf.Revision
	return r
}

// crashedAt runs a pack that crashes at the nth call of point and returns
// the crash error check; the hooks are removed afterwards.
func (w *world) crashedAt(point string, nth int, prune bool, ids ...string) {
	w.t.Helper()
	w.crashAt(point, nth)
	_, err := w.pack(prune, ids...)
	w.noHooks()
	if !errors.Is(err, errCrash) {
		w.t.Fatalf("the run did not crash at %s: %v", point, err)
	}
}

func (w *world) recoverNow() (*RecoverReport, error) {
	return Recover(ctx(), w.s, w.k, RecoverRequest{Now: w.now()})
}

func (w *world) mustRecover() *RecoverReport {
	w.t.Helper()
	r, err := w.recoverNow()
	if err != nil {
		w.t.Fatalf("recover: %v", err)
	}
	return r
}

func (w *world) repackReq(packs ...string) RepackRequest {
	return RepackRequest{Packs: packs, All: len(packs) == 0, Now: w.now()}
}

func (w *world) repack(packs ...string) (*RepackResult, error) {
	return Repack(ctx(), w.s, w.k, w.repackReq(packs...))
}

func (w *world) mustRepack(packs ...string) *RepackResult {
	w.t.Helper()
	r, err := w.repack(packs...)
	if err != nil {
		w.t.Fatalf("repack: %v", err)
	}
	return r
}

// crashedRepack runs a repack that crashes at the nth call of point.
func (w *world) crashedRepack(point string, nth int, packs ...string) {
	w.t.Helper()
	w.crashAt(point, nth)
	_, err := w.repack(packs...)
	w.noHooks()
	if !errors.Is(err, errCrash) {
		w.t.Fatalf("the repack did not crash at %s: %v", point, err)
	}
}

// itemRef returns identity@revision of the nth journal item of the last journal.
func (w *world) itemRef(n int) string {
	j := w.onlyJournalLast()
	return j.Items[n].Identity + "@" + j.Items[n].ItemRevision
}

// catalogBytes returns every catalog and index file keyed by path (the bytes
// that must be identical between a recovered and an uninterrupted run).
func (w *world) catalogBytes() map[string]string {
	out := map[string]string{}
	for _, rel := range w.listRel(catalogDir) {
		out[catalogDir+"/"+rel] = string(readFile(w.t, w.root, catalogDir+"/"+rel))
	}
	for _, rel := range w.listRel(packsDir) {
		if strings.HasSuffix(rel, ".index.json") {
			out[packsDir+"/"+rel] = string(readFile(w.t, w.root, packsDir+"/"+rel))
		}
	}
	return out
}

// noTmpLeft asserts the invariants I3 and I7 for terminal journals.
func (w *world) assertClean() {
	w.t.Helper()
	for _, j := range w.journals() {
		if j.Journal == nil || (j.Journal.State != "done" && j.Journal.State != "aborted") {
			w.t.Fatalf("journal %s is not terminal", j.Txn)
		}
	}
	zips, idx := map[string]bool{}, map[string]bool{}
	for _, n := range w.packNames() {
		zips[n] = true
	}
	for _, n := range w.indexNames() {
		idx[n] = true
	}
	if fmt.Sprint(w.packNames()) != fmt.Sprint(w.indexNames()) {
		w.t.Fatalf("packs %v and indexes %v disagree", w.packNames(), w.indexNames())
	}
	for _, rel := range w.listRel(archiveDir) {
		if strings.Contains(rel, "/.tmp-") || strings.HasPrefix(rel, "tmp/") {
			w.t.Fatalf("leftover %s", rel)
		}
	}
}

func (w *world) corruptJournal(txn string) []byte {
	w.t.Helper()
	b := readFile(w.t, w.root, JournalRel(txn))
	w.plantFileOver(JournalRel(txn), []byte("{ not json"))
	return b
}

func (w *world) plantFileOver(rel string, data []byte) {
	w.t.Helper()
	if err := os.WriteFile(w.abs(rel), data, 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func osRemove(p string) error { return os.Remove(p) }
