package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Scale rows (C3): 2,000 synthetic closed legacy FDs (an FD file and two SDD
// files each, 6,000 members) packed with --prune in one transaction, resolved
// through one Resolver and one 2,000-item release, with heap bounds measured
// through runtime.MemStats; the same with a lowered MaxTotalBytes and a Repack;
// four 32 MiB incompressible members streamed (skipped under -short).

const scaleItems = 2000

// memPeak samples HeapAlloc while a phase runs and reports the growth over the
// heap in use when the phase started (after a collection).
type memPeak struct {
	base uint64
	mu   sync.Mutex
	max  uint64
	stop chan struct{}
	done chan struct{}
}

func startMemPeak() *memPeak {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m := &memPeak{base: ms.HeapAlloc, max: ms.HeapAlloc, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(m.done)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-tick.C:
				m.sample()
			}
		}
	}()
	return m
}

func (m *memPeak) sample() {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m.mu.Lock()
	if ms.HeapAlloc > m.max {
		m.max = ms.HeapAlloc
	}
	m.mu.Unlock()
}

// finish stops the sampler and returns the peak growth in bytes.
func (m *memPeak) finish() uint64 {
	m.sample()
	close(m.stop)
	<-m.done
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.max < m.base {
		return 0
	}
	return m.max - m.base
}

// hashCounter counts the content hashes and opens of paths under the archive
// (through Kit.Trace).
type hashCounter struct {
	mu     sync.Mutex
	hashes map[string]int // path -> hash events
	names  map[string]int // call-site label -> hash events
}

func newHashCounter() *hashCounter {
	return &hashCounter{hashes: map[string]int{}, names: map[string]int{}}
}

func (h *hashCounter) trace(e Event) {
	if e.Op != "hash" {
		return
	}
	h.mu.Lock()
	h.hashes[e.Path]++
	h.names[e.Name]++
	h.mu.Unlock()
}

func (h *hashCounter) packCount(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hashes[PackRel(name)]
}

func buildScale(m *world) {
	for i := 1; i <= scaleItems; i++ {
		id := fmt.Sprintf("FD-%04d", i)
		writeFile(m.t, m.root, ".forgia/fd/"+id+".md", legacyMD(id, "Legacy "+id, "closed"))
		writeFile(m.t, m.root, ".forgia/sdd/"+id+"/SDD-001.md", legacyMD("SDD-001", "Task one of "+id, "done"))
		writeFile(m.t, m.root, ".forgia/sdd/"+id+"/SDD-002.md", legacyMD("SDD-002", "Task two of "+id, "done"))
	}
}

func scaleWorld(t *testing.T) *world { return crashBase(t, "scale/2000", buildScale) }

func statSize(t *testing.T, p string) int64 {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

// scaleReport is what a scale run measured (logged, and asserted against the
// bounds).
type scaleReport struct {
	packs, members                  int
	maxIndex, journal               int64
	packHeap, resolveHeap, relHeap  uint64
	packHashes, resolveHashes       int
	relHashes, releaseHashesPerPack int
}

func runScale(t *testing.T, lim Limits, label string) (*world, *PackResult, scaleReport) {
	t.Helper()
	w := scaleWorld(t)
	w.k.Limits = lim
	hc := newHashCounter()
	w.k.Trace = hc.trace
	var rep scaleReport

	// the pack transaction: everything with --prune in one run
	mp := startMemPeak()
	began := time.Now()
	res, err := Pack(ctx(), w.s, w.k, PackRequest{All: true, Prune: true, Now: w.now()})
	rep.packHeap = mp.finish()
	took := time.Since(began)
	w.must(err)
	if !res.Written || res.State != "done" || len(res.Items) != scaleItems {
		t.Fatalf("%s: %+v", label, res.State)
	}
	rep.packs = len(res.Packs)
	for _, p := range res.Packs {
		rep.members += len(p.Members)
		if len(p.Members) > MaxMembers {
			t.Fatalf("%s: pack %s has %d members", label, p.Name, len(p.Members))
		}
		if sz := statSize(t, w.abs(IndexRel(p.Name))); sz >= 2<<20 {
			t.Fatalf("%s: index %s has %d bytes", label, p.Name, sz)
		} else if sz > rep.maxIndex {
			rep.maxIndex = sz
		}
		if lim.MaxTotalBytes > 0 {
			var total int64
			for _, m := range p.Members {
				total += m.Size
			}
			if total > lim.MaxTotalBytes {
				t.Fatalf("%s: pack %s holds %d bytes, limit %d", label, p.Name, total, lim.MaxTotalBytes)
			}
		}
	}
	if rep.members != 3*scaleItems {
		t.Fatalf("%s: %d members, want %d", label, rep.members, 3*scaleItems)
	}
	rep.journal = statSize(t, w.abs(JournalRel(res.Txn)))
	if rep.journal > 1650000 || rep.journal >= 2<<20 {
		t.Fatalf("%s: journal has %d bytes", label, rep.journal)
	}
	js := w.journals()
	if len(js) != 1 || js[0].Journal.State != "done" || len(js[0].Journal.Items) != scaleItems || len(js[0].Journal.Packs) != rep.packs {
		t.Fatalf("%s: journals %v", label, w.journalStates())
	}
	// the active vault holds no archived file afterwards
	if f := activeFiles(w, ".forgia/fd"); len(f) != 0 {
		t.Fatalf("%s: %d active FD files remain, e.g. %v", label, len(f), f[:min(3, len(f))])
	}
	if f := activeFiles(w, ".forgia/sdd"); len(f) != 0 {
		t.Fatalf("%s: %d active SDD files remain", label, len(f))
	}
	for _, p := range res.Packs {
		rep.packHashes += hc.packCount(p.Name)
	}
	t.Logf("%s pack: %d packs, %d members, max index %d B, journal %d B, heap growth %d MiB, pack hash events %d (per pack %v, by call site %v), took %s",
		label, rep.packs, rep.members, rep.maxIndex, rep.journal, rep.packHeap>>20, rep.packHashes, perPackHashes(hc, res), hc.names, took.Round(time.Second))
	// each pack is hashed once by the publish verification and once by the prune
	// verification (one Resolver for the whole prune); nothing else hashes a pack
	for _, p := range res.Packs {
		if n := hc.packCount(p.Name); n != 2 {
			t.Errorf("%s: pack %s was hashed %d times during the transaction, want 2", label, p.Name, n)
		}
	}
	if hc.names["verify.pack.hash"] != rep.packs || hc.names["resolve.pack.hash"] != rep.packs {
		t.Errorf("%s: pack hashes by call site: %v, want one verify.pack.hash and one resolve.pack.hash per pack (%d)", label, hc.names, rep.packs)
	}
	if rep.packHeap > 128<<20 {
		t.Errorf("%s: heap grew by %d MiB during the pack", label, rep.packHeap>>20)
	}
	return w, res, rep
}

// activeFiles lists the files below rel except the vault templates (_*).
func activeFiles(w *world, rel string) []string {
	var out []string
	for _, f := range w.listRel(rel) {
		if !strings.HasPrefix(f, "_") {
			out = append(out, f)
		}
	}
	return out
}

func perPackHashes(hc *hashCounter, res *PackResult) []int {
	var out []int
	for _, p := range res.Packs {
		out = append(out, hc.packCount(p.Name))
	}
	return out
}

// resolveAll resolves and reads every item through one Resolver and checks the
// counters (one pack hash per pack, one index load).
func resolveAll(t *testing.T, w *world, res *PackResult, label string, rep *scaleReport) {
	t.Helper()
	hc := newHashCounter()
	k := w.k
	k.Trace = hc.trace
	rs := NewResolver(w.s, k)
	mp := startMemPeak()
	files := 0
	for i := 1; i <= scaleItems; i++ {
		it, err := rs.Item(ctx(), fmt.Sprintf("legacy-fd:FD-%04d", i))
		if err != nil {
			t.Fatalf("%s: item %d: %v", label, i, err)
		}
		l, err := rs.Locate(ctx(), it)
		if err != nil {
			t.Fatalf("%s: locate %d: %v", label, i, err)
		}
		for _, f := range l.Files {
			b, err := rs.ReadFile(ctx(), l, f.LogicalPath)
			if err != nil || sha(b) != f.SHA256 {
				t.Fatalf("%s: read %s: %v", label, f.LogicalPath, err)
			}
			files++
		}
	}
	rep.resolveHeap = mp.finish()
	if files != 3*scaleItems {
		t.Fatalf("%s: %d files read", label, files)
	}
	if rs.loads != 1 {
		t.Errorf("%s: the indexes were loaded %d times", label, rs.loads)
	}
	for _, p := range res.Packs {
		if n := hc.packCount(p.Name); n != 1 {
			t.Errorf("%s: pack %s hashed %d times by one Resolver, want once", label, p.Name, n)
		}
		rep.resolveHashes += hc.packCount(p.Name)
	}
	if rep.resolveHashes != len(res.Packs) {
		t.Errorf("%s: %d pack hashes for %d packs", label, rep.resolveHashes, len(res.Packs))
	}
	if rep.resolveHeap > 128<<20 {
		t.Errorf("%s: heap grew by %d MiB during the resolution", label, rep.resolveHeap>>20)
	}
}

// releaseAll creates one release of all 2,000 items and resolves it.
func releaseAll(t *testing.T, w *world, res *PackResult, name, label string, rep *scaleReport) []byte {
	t.Helper()
	var ris []ReleaseItem
	for _, it := range res.Items {
		id, _ := ParseIdentity(it.Identity)
		ris = append(ris, ReleaseItem{Identity: id.Base(), ItemRevision: it.ItemRevision})
	}
	hc := newHashCounter()
	k := w.k
	k.Trace = hc.trace
	mp := startMemPeak()
	if _, err := CreateRelease(ctx(), w.s, k, ReleaseRequest{Name: name, Summary: "all items", Items: ris, Now: w.now()}); err != nil {
		t.Fatalf("%s: release: %v", label, err)
	}
	rs := NewResolver(w.s, k)
	rr, err := rs.Release(ctx(), name)
	rep.relHeap = mp.finish()
	if err != nil || len(rr.Items) != scaleItems {
		t.Fatalf("%s: resolve release: %v", label, err)
	}
	if rs.loads != 1 {
		t.Errorf("%s: the release resolver loaded the indexes %d times", label, rs.loads)
	}
	// every file of the release is read and its digest checked (the pack
	// verification is cached, so the pack hash counts below do not change)
	_, ls, err := rs.releaseLocated(ctx(), name)
	if err != nil || len(ls) != scaleItems {
		t.Fatalf("%s: locate release: %v", label, err)
	}
	relFiles := 0
	for _, l := range ls {
		for _, f := range l.Files {
			b, err := rs.ReadFile(ctx(), l, f.LogicalPath)
			if err != nil || sha(b) != f.SHA256 {
				t.Fatalf("%s: release read %s: %v", label, f.LogicalPath, err)
			}
			relFiles++
		}
	}
	if relFiles != 3*scaleItems {
		t.Fatalf("%s: %d release files read", label, relFiles)
	}
	for _, p := range res.Packs {
		if n := hc.packCount(p.Name); n != 2 { // CreateRelease's Resolver once, the release Resolver once
			t.Errorf("%s: pack %s hashed %d times by CreateRelease and one release Resolver, want 2", label, p.Name, n)
		}
	}
	if rep.relHeap > 128<<20 {
		t.Errorf("%s: heap grew by %d MiB during the release", label, rep.relHeap>>20)
	}
	return readFile(t, w.root, releaseRel(name))
}

func TestScaleTwoThousandItemsDefaultLimits(t *testing.T) {
	t.Parallel()
	w, res, rep := runScale(t, Limits{}, "default limits")
	if rep.packs < 3 {
		t.Fatalf("%d packs, want at least 3", rep.packs)
	}
	resolveAll(t, w, res, "default limits", &rep)
	rel := releaseAll(t, w, res, "r-all", "default limits", &rep)
	w.verifyClean(true)
	t.Logf("default limits: resolve heap growth %d MiB (pack hashes %d for %d packs), release heap growth %d MiB, release %d B",
		rep.resolveHeap>>20, rep.resolveHashes, rep.packs, rep.relHeap>>20, len(rel))
}

func TestScaleTwoThousandItemsLoweredTotalBytesAndRepack(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("a second 2,000-item transaction (about 90 s); the default-limits row runs under -short")
	}
	// 2,000 items of about 330 bytes: a 40 KB total per pack gives about 17 packs
	lim := Limits{MaxTotalBytes: 40000}
	w, res, rep := runScale(t, lim, "lowered MaxTotalBytes")
	if rep.packs < 10 {
		t.Fatalf("%d packs, want the size limit to split into at least 10", rep.packs)
	}
	resolveAll(t, w, res, "lowered MaxTotalBytes", &rep)
	rel := releaseAll(t, w, res, "r-all", "lowered MaxTotalBytes", &rep)
	before := rep.packs

	// repack into fewer packs (default limits): every item stays resolvable and
	// the release index is unchanged
	w.k.Limits = Limits{}
	w.k.Trace = nil
	mp := startMemPeak()
	rr, err := Repack(ctx(), w.s, w.k, RepackRequest{All: true, Now: w.now()})
	heap := mp.finish()
	w.must(err)
	if !rr.Written || rr.State != "done" || len(rr.Sources) != before || len(rr.Packs) >= before || len(rr.Packs) < 1 {
		t.Fatalf("repack: %+v sources=%d packs=%d (before %d)", rr.State, len(rr.Sources), len(rr.Packs), before)
	}
	if heap > 128<<20 {
		t.Errorf("heap grew by %d MiB during the repack", heap>>20)
	}
	if got := w.packNames(); len(got) != len(rr.Packs) {
		t.Fatalf("packs %v", got)
	}
	rs := NewResolver(w.s, w.k)
	if _, err := rs.Release(ctx(), "r-all"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= scaleItems; i++ {
		it, err := rs.Item(ctx(), fmt.Sprintf("legacy-fd:FD-%04d", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rs.Locate(ctx(), it); err != nil {
			t.Fatalf("item %d after the repack: %v", i, err)
		}
	}
	if string(readFile(t, w.root, releaseRel("r-all"))) != string(rel) {
		t.Fatal("the release index changed")
	}
	w.verifyClean(true)
	t.Logf("lowered MaxTotalBytes: %d packs -> %d after repack, repack heap growth %d MiB, journal %d B, max index %d B",
		before, len(rr.Packs), heap>>20, rep.journal, rep.maxIndex)
}

// Four 32 MiB incompressible members (each exactly MaxMemberBytes) are packed
// and read back by streaming; the heap grows by less than 64 MiB.
func TestScaleStreamingFourBigMembers(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 128 MiB of incompressible data")
	}
	w := newWorld(t)
	w.closedFD()
	names := []string{"big1.bin", "big2.bin", "big3.bin", "big4.bin"}
	want := map[string]string{}
	rng := rand.New(rand.NewSource(11))
	for _, n := range names {
		b := make([]byte, MaxMemberBytes)
		_, _ = rng.Read(b)
		w.plantFile(".forgia/fd/"+testFD+"/"+n, b)
		h := sha256.Sum256(b)
		want["fd/"+testFD+"/"+n] = hex.EncodeToString(h[:])
	}
	ids := []string{sddRef(sdd1), sddRef(sdd2), fdRef()}
	mp := startMemPeak()
	res, err := w.pack(true, ids...)
	packHeap := mp.finish()
	w.must(err)
	var packSize int64
	for _, p := range res.Packs {
		packSize += p.Size
	}
	if packSize < 4*MaxMemberBytes {
		t.Fatalf("the packs hold %d bytes: the members were not stored whole", packSize)
	}
	mp = startMemPeak()
	rs := NewResolver(w.s, w.k)
	streamed := 0
	for _, it := range res.Items {
		item, err := rs.Item(ctx(), w.refOf(it))
		if err != nil {
			t.Fatal(err)
		}
		l, err := rs.Locate(ctx(), item)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range l.Files {
			d, ok := want[f.LogicalPath]
			if !ok {
				continue
			}
			rc, lf, err := rs.openLocated(ctx(), l, f.LogicalPath)
			if err != nil {
				t.Fatal(err)
			}
			h := sha256.New()
			n, err := io.Copy(h, rc)
			_ = rc.Close()
			if err != nil || n != lf.Size || hex.EncodeToString(h.Sum(nil)) != d {
				t.Fatalf("streaming %s: %d bytes, %v", f.LogicalPath, n, err)
			}
			streamed++
		}
	}
	readHeap := mp.finish()
	if streamed != len(names) {
		t.Fatalf("%d big members streamed", streamed)
	}
	if exists(w.root, ".forgia/fd/"+testFD) {
		t.Fatal("the big files were not pruned")
	}
	t.Logf("streaming: pack heap growth %d MiB, read heap growth %d MiB, packs %d bytes", packHeap>>20, readHeap>>20, packSize)
	if packHeap > 64<<20 || readHeap > 64<<20 {
		t.Errorf("heap growth pack %d MiB, read %d MiB, want under 64 MiB", packHeap>>20, readHeap>>20)
	}
}
