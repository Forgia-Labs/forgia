package archive

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// E2E-R: the read half of the release instruction on a real contract and
// records scenario: locate and read by identity and revision and through
// release indexes, extraction, and a new process (a new Store and Resolver).
func TestE2ERReadSideScenario(t *testing.T) {
	w := newWorld(t)
	// (1) approved FD with two SDDs; SDD-001: a rejected attempt, a contract
	// update, ready again, a delivered and accepted attempt, finalization.
	w.setup()
	w.rejectFlow(sdd1, "a-0", "")
	cur, err := contract.Load(ctx(), w.s, w.cv, w.ref(sdd1))
	w.must(err)
	in := w.sddDoc(sdd1)
	in["title"] = "Storage, revised"
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.Update(ctx(), tx, w.k.Records.Env, w.ref(sdd1), mj(t, in), nil, cur.ContractRevision, cur.MarkdownRevision, planner, w.now())
		return err
	}))
	w.readySDD(sdd1)
	w.acceptFlow(sdd1, "a-1", "a-0")
	w.finalize(sdd1, "a-1")
	w.cancelSDD(sdd2)
	w.closeFD()
	w.legacyFD("FD-0007", "closed", "done", "cancelled")
	writeFile(t, w.root, ".forgia/fd/FD-0007-threat-model.md", legacyMD("FD-0007-tm", "Threat model", "closed"))

	// the digests of the files the scenario reads, taken from the active vault
	snapshot := "fd/" + testFD + "/sdd/" + sdd1 + "/attempts/a-0/contract/" + sdd1 + ".json"
	watch := []string{"fd/" + testFD + "/sdd/" + sdd1 + "/finalization.json", "fd/" + testFD + "/" + testFD + ".md",
		"fd/FD-0007.md", "fd/FD-0007-threat-model.md", snapshot}
	want := map[string]string{}
	for _, p := range watch {
		want[p] = sha(readFile(t, w.root, ".forgia/"+p))
	}

	// (2) the test-only builder, two packs, active files removed
	ids := []Identity{w.idSDD(sdd1), w.idSDD(sdd2), w.idFD(), {Kind: KindLegacyFD, ID: "FD-0007"}}
	res := buildArchive(t, w, archiveSpec{Items: ids, Lim: Limits{MaxMembers: 30}, Prune: true})
	if len(res.Packs) < 2 {
		t.Fatalf("the scenario must span two packs: %v", res.Packs)
	}
	if exists(w.root, ".forgia/fd/"+testFD) || exists(w.root, ".forgia/sdd/FD-0007") || exists(w.root, ".forgia/fd/FD-0007.md") {
		t.Fatal("the archived files were not pruned")
	}
	d := NewCatalogDerived(w.s, w.k.Schemas)
	byBase := map[string]CatalogItem{}
	for _, it := range res.Items {
		byBase[it.Identity] = it
	}
	for id, term := range map[string]string{"sdd:" + testFD + "/" + sdd1: "finalized", "sdd:" + testFD + "/" + sdd2: "cancelled", "fd:" + testFD: "closed", "fd:FD-0007": "closed"} {
		key := id
		if id == "fd:FD-0007" {
			key = "legacy-fd:FD-0007"
		}
		rev, got, ok, err := d.Archived(id)
		if err != nil || !ok || got != term || rev != byBase[key].ItemRevision {
			t.Errorf("Archived(%s) = %q %q %v %v", id, rev, got, ok, err)
		}
	}
	list, err := ListItems(ctx(), w.s, w.k, ListFilter{})
	w.must(err)
	counts, err := Counts(ctx(), w.s, w.k)
	w.must(err)
	if len(list) != 4 || counts != (CatalogCounts{FDs: 1, SDDs: 2, LegacyFDs: 1, Revisions: 4}) {
		t.Fatalf("listing %d, counts %+v", len(list), counts)
	}
	// (3) locate and read by identity and revision, and by identity alone
	rs := NewResolver(w.s, w.k)
	sddIt := byBase["sdd:"+testFD+"/"+sdd1]
	for _, ref := range []string{sddIt.Identity + "@" + sddIt.ItemRevision, sddIt.Identity} {
		l := locate(t, rs, ref)
		readAll(t, rs, l)
		for _, p := range []string{watch[0], watch[4]} {
			b, err := rs.ReadFile(ctx(), l, p)
			if err != nil || sha(b) != want[p] {
				t.Errorf("%s via %s: %v", p, ref, err)
			}
		}
	}
	readWatched := func(rs *Resolver, ref string, paths ...string) {
		t.Helper()
		l := locate(t, rs, ref)
		for _, p := range paths {
			b, err := rs.ReadFile(ctx(), l, p)
			if err != nil || sha(b) != want[p] {
				t.Errorf("%s: %v", p, err)
			}
		}
	}
	readWatched(rs, "fd:"+testFD+"@"+byBase["fd:"+testFD].ItemRevision, watch[1])
	readWatched(rs, "legacy-fd:FD-0007", watch[2], watch[3])

	// (4) two releases citing the same item revision
	legIt := byBase["legacy-fd:FD-0007"]
	for _, name := range []string{"r-1", "r-2"} {
		rr, err := mkRelease(t, w, name, "Release "+name, ReleaseItem{Identity: sddIt.Identity, ItemRevision: sddIt.ItemRevision},
			ReleaseItem{Identity: legIt.Identity, ItemRevision: legIt.ItemRevision})
		if err != nil || !rr.Written {
			t.Fatalf("%s: %+v %v", name, rr, err)
		}
		got, err := rs.Release(ctx(), name)
		if err != nil || len(got.Items) != 2 {
			t.Fatalf("resolve %s: %+v %v", name, got, err)
		}
		for _, it := range got.Items {
			l := &Located{Files: it.Files, Item: &Item{CatalogItem: byBase[it.Identity]}}
			readAll(t, rs, l)
		}
	}
	out := outDir(t)
	one := filepath.Join(out, "item")
	if _, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: sddIt.Identity + "@" + sddIt.ItemRevision, To: one}); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join(out, "rel")
	if x, err := Extract(ctx(), w.s, w.k, ExtractRequest{Release: "r-2", To: rel}); err != nil || x.Items != 2 {
		t.Fatalf("%+v %v", x, err)
	}
	if treeSansRoot(t, filepath.Join(one, sddIt.ItemRevision)) != treeSansRoot(t, filepath.Join(rel, sddIt.ItemRevision)) {
		t.Error("the item extraction differs from the release extraction")
	}
	b, err := os.ReadFile(filepath.Join(rel, legIt.ItemRevision, "fd", "FD-0007-threat-model.md"))
	if err != nil || sha(b) != want[watch[3]] {
		t.Errorf("extracted threat model: %v", err)
	}

	// (5) a new Store and Resolver (a new process in effect)
	s2, err := vault.OpenStore(w.root)
	w.must(err)
	t.Cleanup(func() { _ = s2.Close() })
	w2 := openWorld(t, s2, s2.RootPath())
	rs2 := NewResolver(s2, w2.k)
	for _, it := range res.Items {
		readAll(t, rs2, locate(t, rs2, it.Identity+"@"+it.ItemRevision))
	}
	for _, name := range []string{"r-1", "r-2"} {
		got, err := rs2.Release(ctx(), name)
		if err != nil || len(got.Items) != 2 {
			t.Fatalf("%s in the new process: %+v %v", name, got, err)
		}
		for _, it := range got.Items {
			readAll(t, rs2, &Located{Files: it.Files})
		}
	}
	rep, err := Verify(ctx(), s2, w2.k, VerifyRequest{Deep: true})
	if err != nil || !rep.Verified {
		t.Fatalf("deep verify: %+v %v", rep, err)
	}
}

// ---- read-side scale rows (FD acceptance 9, read part) ----

type synthItem struct {
	id    Identity
	rev   string
	files []File
	data  map[string][]byte
}

// synthLegacyItems makes n synthetic closed legacy FDs (an FD file and two SDD
// files each).
func synthLegacyItems(t *testing.T, n int) []synthItem {
	t.Helper()
	out := make([]synthItem, 0, n)
	for i := 0; i < n; i++ {
		id := Identity{Kind: KindLegacyFD, ID: fmt.Sprintf("FD-L%04d", i)}
		si := synthItem{id: id, data: map[string][]byte{}}
		for _, p := range []string{"fd/" + id.ID + ".md", "sdd/" + id.ID + "/SDD-001.md", "sdd/" + id.ID + "/SDD-002.md"} {
			b := legacyMD(strings.TrimSuffix(path.Base(p), ".md")+"-"+id.ID, "Synthetic "+p, "closed")
			b = append(b, []byte(fmt.Sprintf("payload %d %s\n", i, p))...)
			si.data[p] = b
			si.files = append(si.files, File{LogicalPath: p, SHA256: sha(b), Size: int64(len(b))})
		}
		sort.Slice(si.files, func(a, b int) bool { return si.files[a].LogicalPath < si.files[b].LogicalPath })
		rev, err := Manifest{Kind: id.Kind, ID: id.ID, Files: si.files}.Revision()
		if err != nil {
			t.Fatal(err)
		}
		si.rev = rev
		out = append(out, si)
	}
	return out
}

// publishSynthetic writes packs (default limits: at most 2,000 members each,
// items never split), their indexes and the catalog items, only through the
// production writers. Collect is not used: for legacy FDs it lists every FD per
// call, which is quadratic over 2,000 FDs; the packable inputs are in memory.
func publishSynthetic(t *testing.T, w *world, items []synthItem) []string {
	t.Helper()
	var packs []string
	for start := 0; start < len(items); {
		end, members := start, 0
		for end < len(items) && members+len(items[end].files) <= MaxMembers {
			members += len(items[end].files)
			end++
		}
		if end == start {
			t.Fatal("an item does not fit a pack")
		}
		group := items[start:end]
		name := w.nextPack()
		var ms []PackWriteMember
		for _, it := range group {
			for _, f := range it.files {
				b := it.data[f.LogicalPath]
				ms = append(ms, PackWriteMember{Member: memberName(it.rev, f.LogicalPath), LogicalPath: f.LogicalPath, SHA256: f.SHA256, Size: f.Size,
					Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }})
			}
		}
		w.must(w.lock(func(tx *vault.Tx) error {
			if err := tx.Mkdir(ctx(), archiveDir); err != nil {
				return err
			}
			_, err := tx.CreateStream(ctx(), PackRel(name), MaxPackBytes, "", func(wr io.Writer) error {
				_, err := WritePack(wr, ms, modTime, Limits{})
				return err
			})
			return err
		}))
		info, err := VerifyPack(ctx(), w.s, w.k, PackRel(name), PackExpect{}, Limits{})
		w.must(err)
		if len(info.Members) != members {
			t.Fatalf("pack %s holds %d members, want %d", name, len(info.Members), members)
		}
		txn := w.nextTxn()
		ix, err := NewPackIndex(name, info.SHA256, info.Size, txn, tm, info.Members)
		w.must(err)
		raw, err := MarshalIndex(ix)
		w.must(err)
		if len(raw) >= vault.MaxStoredDocumentBytes {
			t.Fatalf("index of %d bytes", len(raw))
		}
		w.must(w.lock(func(tx *vault.Tx) error {
			if err := CreateIndex(tx, ix); err != nil {
				return err
			}
			for _, it := range group {
				ci, err := NewCatalogItem(it.id, it.rev, 1, "closed", "", tm, txn, it.files)
				if err != nil {
					return err
				}
				if err := CreateItem(tx, ci); err != nil {
					return err
				}
			}
			return nil
		}))
		packs = append(packs, name)
		start = end
	}
	return packs
}

type heapWatch struct{ base, peak uint64 }

func newHeapWatch() *heapWatch {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return &heapWatch{base: m.HeapAlloc, peak: m.HeapAlloc}
}

func (h *heapWatch) sample() {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	if m.HeapAlloc > h.peak {
		h.peak = m.HeapAlloc
	}
}

func (h *heapWatch) growth() uint64 {
	h.sample()
	return h.peak - h.base
}

func TestScaleResolve2000Items(t *testing.T) {
	if testing.Short() {
		t.Skip("scale row")
	}
	w := newWorld(t)
	items := synthLegacyItems(t, 2000)
	packs := publishSynthetic(t, w, items)
	if len(packs) < 3 {
		t.Fatalf("2,000 items (6,000 members) must span at least 3 packs, got %d", len(packs))
	}
	r := &rec{}
	k := w.k
	k.Trace = r.trace
	heap := newHeapWatch()
	rs := NewResolver(w.s, k)
	for i, si := range items {
		l := locate(t, rs, si.id.Base()+"@"+si.rev)
		if len(l.Files) != 3 {
			t.Fatalf("%s: %d files", si.id.Base(), len(l.Files))
		}
		for _, f := range l.Files {
			b, err := rs.ReadFile(ctx(), l, f.LogicalPath)
			if err != nil || !bytes.Equal(b, si.data[f.LogicalPath]) {
				t.Fatalf("%s %s: %v", si.id.Base(), f.LogicalPath, err)
			}
		}
		if i%100 == 0 {
			heap.sample()
		}
	}
	// a 2,000-item release resolves through the same Resolver
	var ris []ReleaseItem
	for _, si := range items {
		ris = append(ris, ReleaseItem{Identity: si.id.Base(), ItemRevision: si.rev})
	}
	rr, err := mkRelease(t, w, "big", "All synthetic legacy FDs.", ris...)
	w.must(err)
	if !rr.Written || len(rr.Items) != 2000 {
		t.Fatalf("release: %+v", rr)
	}
	got, err := rs.Release(ctx(), "big")
	w.must(err)
	if len(got.Items) != 2000 {
		t.Fatalf("release resolved %d items", len(got.Items))
	}
	byID := map[string]synthItem{}
	for _, si := range items {
		byID[si.id.Base()] = si
	}
	for i, it := range got.Items {
		l := &Located{Files: it.Files}
		for _, f := range it.Files {
			b, err := rs.ReadFile(ctx(), l, f.LogicalPath)
			if err != nil || !bytes.Equal(b, byID[it.Identity].data[f.LogicalPath]) {
				t.Fatalf("%s %s: %v", it.Identity, f.LogicalPath, err)
			}
		}
		if i%100 == 0 {
			heap.sample()
		}
	}
	if g := heap.growth(); g > 128<<20 {
		t.Errorf("heap grew by %d MiB during resolution", g>>20)
	}
	hashes := map[string]int{}
	for _, e := range r.events {
		switch e.Op {
		case "vault.begin", "archive.begin":
			t.Fatalf("resolution took a lock: %+v", e)
		case "hash":
			hashes[e.Path]++
		}
	}
	for _, p := range packs {
		if hashes[PackRel(p)] != 1 {
			t.Errorf("pack %s hashed %d times through one Resolver", p, hashes[PackRel(p)])
		}
	}
	if rs.loads != 1 {
		t.Errorf("indexes loaded %d times", rs.loads)
	}
	if ws := rs.Warnings(); len(ws) != 0 {
		t.Errorf("warnings %+v", ws)
	}
	rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true})
	if err != nil || !rep.Verified || len(rep.Issues) != 0 {
		t.Fatalf("deep verify: %+v %v", rep, err)
	}
	if rep.Counts.Packs != len(packs) || rep.Counts.Items != 2000 || rep.Counts.Releases != 1 {
		t.Errorf("counts %+v", rep.Counts)
	}
}

// An index of exactly 2,000 maximal members (240-byte paths) verifies: the
// pack, its index and the loaded index set agree.
func TestScaleMaximalIndexVerifies(t *testing.T) {
	w := newWorld(t)
	rev := hex64('a')
	var ms []PackWriteMember
	for i := 0; i < MaxMembers; i++ {
		p := fmt.Sprintf("fd/%s%05d", strings.Repeat("p", 240-3-5), i)
		if len(p) != 240 {
			t.Fatalf("path length %d", len(p))
		}
		b := []byte(fmt.Sprintf("member %d\n", i))
		ms = append(ms, PackWriteMember{Member: memberName(rev, p), LogicalPath: p, SHA256: sha(b), Size: int64(len(b)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }})
		if len(ms[i].Member) != MaxMemberName {
			t.Fatalf("member name length %d", len(ms[i].Member))
		}
	}
	name := w.nextPack()
	w.must(w.lock(func(tx *vault.Tx) error {
		if err := tx.Mkdir(ctx(), archiveDir); err != nil {
			return err
		}
		_, err := tx.CreateStream(ctx(), PackRel(name), MaxPackBytes, "", func(wr io.Writer) error {
			_, err := WritePack(wr, ms, modTime, Limits{})
			return err
		})
		return err
	}))
	info, err := VerifyPack(ctx(), w.s, w.k, PackRel(name), PackExpect{}, Limits{})
	w.must(err)
	if len(info.Members) != MaxMembers {
		t.Fatalf("%d members", len(info.Members))
	}
	ix, err := NewPackIndex(name, info.SHA256, info.Size, w.nextTxn(), tm, info.Members)
	w.must(err)
	raw, err := MarshalIndex(ix)
	w.must(err)
	if len(raw) >= vault.MaxStoredDocumentBytes || len(raw) > 1_340_000 {
		t.Fatalf("index of %d bytes", len(raw))
	}
	w.must(w.lock(func(tx *vault.Tx) error { return CreateIndex(tx, ix) }))
	set, err := LoadIndexes(ctx(), w.s, w.k)
	w.must(err)
	if len(set.Warnings) != 0 || len(set.Indexes) != 1 || len(set.Indexes[0].Members) != MaxMembers {
		t.Fatalf("index set: %+v", set.Warnings)
	}
	if _, err := VerifyPack(ctx(), w.s, w.k, PackRel(name), PackExpect{SHA256: info.SHA256, Size: info.Size, MembersDigest: info.MembersDigest, Members: info.Members}, Limits{}); err != nil {
		t.Fatal(err)
	}
}

// Four incompressible 32 MiB members stream through the writer and the
// reader without holding a member in memory.
func TestScaleStreamingFourLargeMembers(t *testing.T) {
	if testing.Short() {
		t.Skip("streaming row")
	}
	w := newWorld(t)
	const n, size = 4, MaxMemberBytes
	heap := newHeapWatch()
	gen := func(i int) io.Reader {
		var seed [32]byte
		seed[0] = byte(i + 1)
		return &sampled{r: io.LimitReader(rand.NewChaCha8(seed), size), h: heap}
	}
	rev := hex64('b')
	var ms []PackWriteMember
	for i := 0; i < n; i++ {
		h := sha256.New()
		if _, err := io.Copy(h, gen(i)); err != nil {
			t.Fatal(err)
		}
		i := i
		p := fmt.Sprintf("fd/FD-0001/big-%d.bin", i)
		ms = append(ms, PackWriteMember{Member: memberName(rev, p), LogicalPath: p, SHA256: hex.EncodeToString(h.Sum(nil)), Size: size,
			Open: func() (io.ReadCloser, error) { return io.NopCloser(gen(i)), nil }})
	}
	name := w.nextPack()
	w.must(w.lock(func(tx *vault.Tx) error {
		if err := tx.Mkdir(ctx(), archiveDir); err != nil {
			return err
		}
		_, err := tx.CreateStream(ctx(), PackRel(name), MaxPackBytes, "", func(wr io.Writer) error {
			_, err := WritePack(wr, ms, modTime, Limits{})
			return err
		})
		return err
	}))
	info, err := VerifyPack(ctx(), w.s, w.k, PackRel(name), PackExpect{}, Limits{})
	w.must(err)
	heap.sample()
	for _, m := range info.Members {
		rc, err := OpenPackMember(ctx(), w.s, w.k, PackRel(name), m, Limits{})
		w.must(err)
		hh := sha256.New()
		if _, err := io.Copy(hh, &sampled{r: rc, h: heap}); err != nil {
			t.Fatal(err)
		}
		_ = rc.Close()
		if hex.EncodeToString(hh.Sum(nil)) != m.SHA256 {
			t.Fatalf("%s: digest differs", m.Member)
		}
	}
	if g := heap.growth(); g > 64<<20 {
		t.Errorf("heap grew by %d MiB while streaming", g>>20)
	}
}

// sampled samples the heap every 4 MiB read.
type sampled struct {
	r    io.Reader
	h    *heapWatch
	seen int
}

func (s *sampled) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.seen += n
	if s.seen >= 4<<20 {
		s.seen = 0
		s.h.sample()
	}
	return n, err
}
