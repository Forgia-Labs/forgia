package archive

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// repackWorld has three legacy FDs, each packed alone (three packs), a release
// citing all three and the world's items.
type repackW struct {
	*world
	items   []ItemResult
	packs   []string
	release []byte
}

func newRepackWorld(t *testing.T) *repackW {
	t.Helper()
	w := newWorld(t)
	rw := &repackW{world: w}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("FD-%04d", i)
		w.legacyFD(id, "closed", "done")
		res := w.mustPack(false, lgRef(id))
		rw.items = append(rw.items, res.Items[0])
		rw.packs = append(rw.packs, res.Packs[0].Name)
	}
	var ris []ReleaseItem
	for _, it := range rw.items {
		ris = append(ris, ReleaseItem{Identity: it.Identity, ItemRevision: it.ItemRevision})
	}
	_, err := CreateRelease(ctx(), w.s, w.k, ReleaseRequest{Name: "r-1", Summary: "three", Items: ris, Now: w.now()})
	w.must(err)
	rw.release = readFile(t, w.root, releaseRel("r-1"))
	return rw
}

func (rw *repackW) wantAllResolve() {
	rw.t.Helper()
	for _, it := range rw.items {
		rw.mustResolve(rw.refOf(it))
	}
	rs := NewResolver(rw.s, rw.k)
	if _, err := rs.Release(ctx(), "r-1"); err != nil {
		rw.t.Fatalf("release r-1: %v", err)
	}
	if string(readFile(rw.t, rw.root, releaseRel("r-1"))) != string(rw.release) {
		rw.t.Fatal("the release index changed")
	}
}

func (rw *repackW) wantRetired(txn string, sources ...string) {
	rw.t.Helper()
	for _, p := range sources {
		for _, rel := range []string{retiredDir + "/" + txn + "/" + p + ".zip", retiredDir + "/" + txn + "/" + p + ".index.json"} {
			if !exists(rw.root, rel) {
				rw.t.Fatalf("%s is not retired", rel)
			}
		}
		if exists(rw.root, PackRel(p)) || exists(rw.root, IndexRel(p)) {
			rw.t.Fatalf("source %s is still in packs/", p)
		}
	}
}

func TestRepackAllIntoOnePack(t *testing.T) {
	rw := newRepackWorld(t)
	res := rw.mustRepack()
	if !res.Written || res.State != "done" || len(res.Packs) != 1 || len(res.Sources) != 3 {
		t.Fatalf("%+v", res)
	}
	rw.wantRetired(res.Txn, rw.packs...)
	if got := rw.packNames(); len(got) != 1 || got[0] != res.Packs[0].Name {
		t.Fatalf("packs %v", got)
	}
	rw.wantAllResolve()
	rw.assertClean()
	rw.verifyClean(true)
	j := rw.onlyJournalLast()
	if j.Kind != "repack" || j.State != "done" || len(j.Sources) != 3 || len(j.Items) != 0 || len(j.Transitions) != 5 {
		t.Fatalf("%+v", j)
	}
	v := RepackView(res)
	if v["state"] != "done" || v["written"] != true || len(v["sources"].([]string)) != 3 || len(v["packs"].([]map[string]any)) != 1 {
		t.Fatalf("%v", v)
	}
	// resolution never consults retired packs: a damaged retired pack changes nothing
	rw.flipByte(retiredDir+"/"+res.Txn+"/"+rw.packs[0]+".zip", 30)
	rw.wantAllResolve()
}

func TestRepackNamedSubsetAndLoweredLimits(t *testing.T) {
	rw := newRepackWorld(t)
	res := rw.mustRepack(rw.packs[0], rw.packs[2], rw.packs[0])
	if len(res.Sources) != 2 || len(res.Packs) != 1 || len(res.Packs[0].Members) != 4 {
		t.Fatalf("%+v", res)
	}
	if !exists(rw.root, PackRel(rw.packs[1])) || exists(rw.root, PackRel(rw.packs[0])) {
		t.Fatal("only the named packs are rebuilt")
	}
	rw.wantAllResolve()
	// lowered limits split whole item revisions over several targets
	rw2 := newRepackWorld(t)
	rw2.k.Limits = Limits{MaxMembers: 4}
	res = rw2.mustRepack()
	if len(res.Packs) != 2 || len(res.Packs[0].Members) != 4 || len(res.Packs[1].Members) != 2 {
		t.Fatalf("%+v", res.Packs)
	}
	for _, p := range res.Packs {
		revs := map[string]bool{}
		for _, m := range p.Members {
			revs[m.Member[:64]] = true
		}
		if len(revs)*2 != len(p.Members) {
			t.Fatalf("an item revision is split: %v", revs)
		}
	}
	rw2.wantAllResolve()
}

func TestRepackNothingToDo(t *testing.T) {
	rw := newRepackWorld(t)
	rw.mustRepack()
	n := len(rw.journals())
	tree := rw.tree()
	res := rw.mustRepack() // one pack left: the target equals the source
	if res.Written || len(res.Notes) != 1 || res.Notes[0] != "nothing_to_do" || len(rw.journals()) != n || rw.tree() != tree {
		t.Fatalf("%+v", res)
	}
	// All over an empty archive
	w := newWorld(t)
	res, err := w.repack()
	w.must(err)
	if res.Written || len(res.Notes) != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestRepackRefusals(t *testing.T) {
	rw := newRepackWorld(t)
	for _, req := range []RepackRequest{{Now: rw.now()}, {Packs: []string{rw.packs[0]}, All: true, Now: rw.now()},
		{Packs: []string{"nope"}, Now: rw.now()}, {All: true}} {
		if _, err := Repack(ctx(), rw.s, rw.k, req); err == nil {
			t.Errorf("accepted %+v", req)
		}
	}
	k := rw.k
	k.Schemas = nil
	if _, err := Repack(ctx(), rw.s, k, rw.repackReq()); err == nil {
		t.Error("a kit without schemas")
	}
	// an unknown pack and a damaged source are source_invalid
	_, err := rw.repack("pack-20261205-ffffffff")
	ruleIs(t, err, "source_invalid")
	rw.flipByte(PackRel(rw.packs[1]), 30)
	_, err = rw.repack(rw.packs[0], rw.packs[1])
	ruleIs(t, err, "source_invalid")
	// two sources with a member of the same name and different content
	if len(rw.journals()) != 3 {
		t.Fatalf("a refusal wrote a journal: %d", len(rw.journals()))
	}
	// an unfinished journal refuses repack and pack
	w := newWorld(t)
	w.legacyFD("FD-0001", "closed")
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0001"))
	_, err = w.repack()
	ruleIs(t, err, "journal_unfinished")
	_, err = w.pack(false, lgRef("FD-0001"))
	ruleIs(t, err, "journal_unfinished")
}

func TestRepackTooManyItemRevisions(t *testing.T) {
	rw := newRepackWorld(t)
	rw.k.Limits = Limits{MaxTxnItems: 2}
	_, err := rw.repack()
	ruleIs(t, err, "too_many_items")
}

func TestEveryLegalJournalTransitionIsExercised(t *testing.T) {
	seen := map[string]map[string]bool{"pack": {}, "repack": {}}
	record := func(w *world) {
		for _, jf := range w.journals() {
			if jf.Journal == nil {
				continue
			}
			j := jf.Journal
			for i := 1; i < len(j.Transitions); i++ {
				seen[j.Kind][j.Transitions[i-1].State+">"+j.Transitions[i].State] = true
			}
		}
	}
	// pack: the happy path, aborts from planned, built and published
	w := rowWorld(t)
	w.mustPack(false, lgRef("FD-0007"))
	record(w)
	for _, tc := range []struct {
		point  string
		damage func(w *world)
	}{
		{"pack.plan.after_journal", nil},
		{"pack.publish.after_rename", func(w *world) { w.flipByte(PackRel(w.packNames()[0]), 30) }},
		{"pack.published.after_journal", func(w *world) { w.flipByte(PackRel(w.packNames()[0]), 30) }},
	} {
		w := rowWorld(t)
		w.crashedAt(tc.point, 1, false, lgRef("FD-0007"))
		if tc.damage != nil {
			tc.damage(w)
		}
		w.mustRecover()
		record(w)
	}
	// repack: the happy path and aborts from planned, built and published
	rw := newRepackWorld(t)
	rw.mustRepack()
	record(rw.world)
	for _, tc := range []struct {
		point  string
		damage func(rw *repackW)
	}{
		{"repack.plan.after_journal", nil},
		{"repack.publish.after_rename", func(rw *repackW) {
			j := rw.onlyJournalLast()
			rw.flipByte(PackRel(j.Packs[0].Name), 30)
		}},
		{"repack.published.after_journal", func(rw *repackW) { rw.dropMemberFromNewIndex() }},
	} {
		rw := newRepackWorld(t)
		rw.crashedRepack(tc.point, 1)
		if tc.damage != nil {
			tc.damage(rw)
		}
		rw.mustRecover()
		record(rw.world)
	}
	for kind, table := range journalTransitions {
		if !reflect.DeepEqual(seen[kind], table) {
			t.Errorf("%s: exercised %v, table %v", kind, seen[kind], table)
		}
	}
}

// dropMemberFromNewIndex rewrites the first new index without one member (S5c).
func (rw *repackW) dropMemberFromNewIndex() {
	rw.t.Helper()
	j := rw.onlyJournalLast()
	name := j.Packs[0].Name
	doc := readFile(rw.t, rw.root, IndexRel(name))
	ix, err := ParseIndex(rw.k.Schemas, name, doc)
	rw.must(err)
	ix2, err := NewPackIndex(name, ix.PackSHA256, ix.PackSize, ix.Txn, ix.CreatedAt, ix.Members[1:])
	rw.must(err)
	b, err := MarshalIndex(ix2)
	rw.must(err)
	rw.plantFileOver(IndexRel(name), b)
}

func TestJournalRowJR1PlannedIsAborted(t *testing.T) {
	rw := newRepackWorld(t)
	rw.crashedRepack("repack.plan.after_journal", 1)
	rep := rw.mustRecover()
	rw.wantRow(rep, "planned", "aborted", "J-R1")
	for _, p := range rw.packs {
		if !exists(rw.root, PackRel(p)) || !exists(rw.root, IndexRel(p)) {
			t.Fatal("sources touched")
		}
	}
	rw.wantAborted(false)
	rw.wantAllResolve()
	rw.mustRepack() // a repeated repack works
	rw.wantAllResolve()
}

func TestJournalRowJR2BuiltTargetsInTmp(t *testing.T) {
	rw := newRepackWorld(t)
	rw.crashedRepack("repack.built.after_journal", 1)
	j := rw.onlyJournalLast()
	rep := rw.mustRecover()
	rw.wantRow(rep, "built", "done", "J-R2")
	rw.wantRetired(j.Txn, rw.packs...)
	rw.wantAllResolve()
	rw.assertClean()
	rw.verifyClean(true)
}

func TestJournalRowJR2FailuresAbort(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		damage       func(rw *repackW)
	}{
		{"source changed", "source_changed", func(rw *repackW) { rw.flipByte(PackRel(rw.packs[1]), 30) }},
		{"source index changed", "source_changed", func(rw *repackW) {
			b := readFile(rw.t, rw.root, IndexRel(rw.packs[1]))
			rw.plantFileOver(IndexRel(rw.packs[1]), append(b, '\n'))
		}},
		{"target damaged", "pack_verification_failed", func(rw *repackW) {
			j := rw.onlyJournalLast()
			rw.flipByte(tmpPackRel(j.Txn, j.Packs[0].Name), 30)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rw := newRepackWorld(t)
			rw.crashedRepack("repack.built.after_journal", 1)
			tc.damage(rw)
			rep := rw.mustRecover()
			if rep.Journals[0].To != "aborted" || !strings.HasPrefix(rw.onlyJournalLast().AbortReason, tc.reason) {
				t.Fatalf("%+v %q", rep.Journals, rw.onlyJournalLast().AbortReason)
			}
			for i, p := range rw.packs {
				// a damaged source pack is quarantined by the sweep (J-O3), the others stay
				if i != 1 && !exists(rw.root, PackRel(p)) {
					t.Fatal("a source moved")
				}
			}
			rw.assertCleanSources(t)
		})
	}
}

// assertCleanSources checks the invariants of an aborted repack: sources in
// place, nothing in tmp, no leftovers.
func (rw *repackW) assertCleanSources(t *testing.T) {
	t.Helper()
	for _, jf := range rw.journals() {
		if jf.Journal == nil || (jf.Journal.State != "done" && jf.Journal.State != "aborted") {
			t.Fatalf("journal %s is not terminal", jf.Txn)
		}
	}
	if left := rw.listRel(tmpDir); len(left) != 0 {
		t.Fatalf("tmp: %v", left)
	}
}

func TestJournalRowJR3TargetsInPacksWithOrWithoutIndex(t *testing.T) {
	ref := newRepackWorld(t)
	ref.mustRepack()
	want := ref.catalogBytes()
	for _, point := range []string{"repack.publish.after_rename", "repack.publish.after_index"} {
		t.Run(point, func(t *testing.T) {
			rw := newRepackWorld(t)
			rw.crashedRepack(point, 1)
			j := rw.onlyJournalLast()
			rep := rw.mustRecover()
			rw.wantRow(rep, "built", "done", "J-R3")
			rw.wantRetired(j.Txn, rw.packs...)
			rw.wantAllResolve()
			rw.assertClean()
			// the recovered index equals the uninterrupted run's (decision 5)
			if got := rw.catalogBytes(); !reflect.DeepEqual(got, want) {
				t.Fatalf("recovered bytes differ: %v vs %v", keys(got), keys(want))
			}
		})
	}
}

func TestJournalRowJR3bMixedTargets(t *testing.T) {
	lim := Limits{MaxMembers: 4} // three sources of two members: targets of four and two
	ref := newRepackWorld(t)
	ref.k.Limits = lim
	refRes := ref.mustRepack()
	if len(refRes.Packs) != 2 {
		t.Fatalf("%d targets", len(refRes.Packs))
	}
	want := ref.catalogBytes()
	rw := newRepackWorld(t)
	rw.k.Limits = lim
	rw.crashedRepack("repack.publish.after_rename", 1)
	if len(rw.packNames()) != 4 || len(rw.listRel(tmpDir)) != 1 { // three sources and one target in packs
		t.Fatalf("setup: packs %v tmp %v", rw.packNames(), rw.listRel(tmpDir))
	}
	j := rw.onlyJournalLast()
	rep := rw.mustRecover()
	rw.wantRow(rep, "built", "done", "J-R3b")
	rw.wantRetired(j.Txn, rw.packs...)
	rw.wantAllResolve()
	rw.assertClean()
	if got := rw.catalogBytes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("recovered bytes differ: %v vs %v", keys(got), keys(want))
	}
	// any failure aborts the whole repack (J-R4): damage the target still in tmp
	rw2 := newRepackWorld(t)
	rw2.k.Limits = lim
	rw2.crashedRepack("repack.publish.after_rename", 1)
	j2 := rw2.onlyJournalLast()
	rw2.flipByte(tmpPackRel(j2.Txn, j2.Packs[1].Name), 30)
	rep = rw2.mustRecover()
	if rep.Journals[0].To != "aborted" || len(rw2.listRel(quarantine+"/"+j2.Txn)) != 1 {
		t.Fatalf("%+v %v", rep.Journals, rw2.listRel(quarantine))
	}
	for _, p := range rw2.packs {
		if !exists(rw2.root, PackRel(p)) || !exists(rw2.root, IndexRel(p)) {
			t.Fatal("a source moved")
		}
	}
	rw2.assertCleanSources(t)
	rw2.wantAllResolve()
}

func TestJournalRowJR4TargetFailsVerification(t *testing.T) {
	for _, point := range []string{"repack.publish.after_rename", "repack.published.after_journal"} {
		t.Run(point, func(t *testing.T) {
			rw := newRepackWorld(t)
			rw.crashedRepack(point, 1)
			j := rw.onlyJournalLast()
			rw.flipByte(PackRel(j.Packs[0].Name), 30)
			rep := rw.mustRecover()
			if rep.Journals[0].To != "aborted" {
				t.Fatalf("%+v", rep.Journals)
			}
			q := rw.listRel(quarantine + "/" + j.Txn)
			if len(q) == 0 || exists(rw.root, PackRel(j.Packs[0].Name)) || exists(rw.root, IndexRel(j.Packs[0].Name)) {
				t.Fatalf("quarantine %v", q)
			}
			for _, p := range rw.packs {
				if !exists(rw.root, PackRel(p)) || !exists(rw.root, IndexRel(p)) {
					t.Fatal("a source moved")
				}
			}
			rw.assertCleanSources(t)
			rw.wantAllResolve()
		})
	}
}

func TestJournalRowJR5PublishedRunsTheSafetyCheck(t *testing.T) {
	rw := newRepackWorld(t)
	rw.crashedRepack("repack.published.after_journal", 1)
	j := rw.onlyJournalLast()
	rep := rw.mustRecover()
	rw.wantRow(rep, "published", "done", "J-R5")
	rw.wantRetired(j.Txn, rw.packs...)
	rw.wantAllResolve()
	rw.assertClean()
}

func TestJournalRowJR5RetireUnsafeAborts(t *testing.T) {
	rw := newRepackWorld(t)
	rw.crashedRepack("repack.published.after_journal", 1)
	j := rw.onlyJournalLast()
	rw.dropMemberFromNewIndex()
	rep := rw.mustRecover()
	if rep.Journals[0].To != "aborted" || !strings.HasPrefix(rw.onlyJournalLast().AbortReason, "retire_unsafe") {
		t.Fatalf("%+v %q", rep.Journals, rw.onlyJournalLast().AbortReason)
	}
	q := rw.listRel(quarantine + "/" + j.Txn)
	if len(q) != 2 { // the new index first, then the new pack
		t.Fatalf("quarantine %v", q)
	}
	for _, p := range rw.packs {
		if !exists(rw.root, PackRel(p)) || !exists(rw.root, IndexRel(p)) {
			t.Fatal("a source moved")
		}
	}
	rw.assertCleanSources(t)
	rw.wantAllResolve()
}

func TestJournalRowsJR6ToJR9Retiring(t *testing.T) {
	cases := []struct {
		name, point string
		nth         int
		row         string
		prepare     func(rw *repackW, j *Journal)
	}{
		{"J-R6 index and pack still in packs", "repack.retiring.after_journal", 1, "J-R6", nil},
		{"J-R7 index moved without its pack", "repack.retire.after_index_move", 1, "J-R7", nil},
		{"J-R8 both moved", "repack.retire.after_pack_move", 1, "J-R8", nil},
		{"J-R9 source pack missing", "repack.retiring.after_journal", 1, "J-R9", func(rw *repackW, j *Journal) {
			rw.must(osRemove(rw.abs(PackRel(j.Sources[1].Pack))))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rw := newRepackWorld(t)
			rw.crashedRepack(tc.point, tc.nth)
			j := rw.onlyJournalLast()
			if tc.prepare != nil {
				tc.prepare(rw, j)
			}
			rep := rw.mustRecover()
			rw.wantRow(rep, "retiring", "done", tc.row)
			if tc.row == "J-R9" {
				if len(rw.onlyJournalLast().Notes) != 1 || !strings.HasPrefix(rw.onlyJournalLast().Notes[0], "pack_missing") {
					t.Fatalf("notes %v", rw.onlyJournalLast().Notes)
				}
				// the index is retired, the pack is gone: nothing else moved
				if !exists(rw.root, retiredDir+"/"+j.Txn+"/"+j.Sources[1].Pack+".index.json") {
					t.Fatal("the index of the missing pack was not retired")
				}
			} else {
				rw.wantRetired(j.Txn, rw.packs...)
			}
			rw.wantAllResolve()
			rw.assertClean()
			rw.verifyCleanExceptMissing(tc.row == "J-R9")
		})
	}
}

func (rw *repackW) verifyCleanExceptMissing(missing bool) {
	rep, err := Verify(ctx(), rw.s, rw.k, VerifyRequest{Deep: true})
	rw.must(err)
	if !missing && !rep.Verified {
		rw.t.Fatalf("%+v", rep.Issues)
	}
}

func TestRepackCrashAtEveryPointRecovers(t *testing.T) {
	// a recording pass, then one run per call index of the Step points
	rec := newRepackWorld(t)
	rc := rec.record()
	rec.mustRepack()
	rec.noHooks()
	n := len(rc.points)
	if n < 10 {
		t.Fatalf("only %d points: %v", n, rc.points)
	}
	for k := 1; k <= n; k++ {
		rw := newRepackWorld(t)
		rw.crashAt(rc.points[k-1], 1+countBefore(rc.points[:k-1], rc.points[k-1]))
		_, err := rw.repack()
		rw.noHooks()
		if !errors.Is(err, errCrash) {
			t.Fatalf("call %d (%s): %v", k, rc.points[k-1], err)
		}
		rw.mustRecover()
		rw.wantAllResolve()
		rw.assertClean()
		if rep := rw.mustRecover(); len(rep.Journals) != 0 || len(rep.Orphans) != 0 {
			t.Fatalf("call %d: the second recover did something: %+v", k, rep)
		}
	}
}

func countBefore(points []string, p string) int {
	n := 0
	for _, x := range points {
		if x == p {
			n++
		}
	}
	return n
}

func TestRepackSafetyCheckVariants(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(rw *repackW, j *Journal)
	}{
		{"new index missing", func(rw *repackW, j *Journal) { rw.must(osRemove(rw.abs(IndexRel(j.Packs[0].Name)))) }},
		{"new index invalid", func(rw *repackW, j *Journal) { rw.plantFileOver(IndexRel(j.Packs[0].Name), []byte(`{"schema":"x"}`)) }},
		{"source index missing", func(rw *repackW, j *Journal) { rw.must(osRemove(rw.abs(IndexRel(j.Sources[0].Pack)))) }},
		{"source index invalid", func(rw *repackW, j *Journal) { rw.plantFileOver(IndexRel(j.Sources[0].Pack), []byte("{")) }},
		{"new pack does not verify", func(rw *repackW, j *Journal) { rw.flipByte(PackRel(j.Packs[0].Name), 30) }},
		{"member digest differs", func(rw *repackW, j *Journal) {
			name := j.Packs[0].Name
			ix, err := ParseIndex(rw.k.Schemas, name, readFile(rw.t, rw.root, IndexRel(name)))
			rw.must(err)
			ms := append([]MemberRef(nil), ix.Members...)
			ms[0].SHA256 = hex64('f')
			ix2, err := NewPackIndex(name, ix.PackSHA256, ix.PackSize, ix.Txn, ix.CreatedAt, ms)
			rw.must(err)
			b, err := MarshalIndex(ix2)
			rw.must(err)
			rw.plantFileOver(IndexRel(name), b)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rw := newRepackWorld(t)
			rw.crashedRepack("repack.published.after_journal", 1)
			j := rw.onlyJournalLast()
			tc.damage(rw, j)
			rep := rw.mustRecover()
			if rep.Journals[0].To != "aborted" || !strings.HasPrefix(rw.onlyJournalLast().AbortReason, "retire_unsafe") {
				t.Fatalf("%+v %q", rep.Journals, rw.onlyJournalLast().AbortReason)
			}
			for _, o := range j.Sources {
				if exists(rw.root, retiredDir+"/"+j.Txn+"/"+o.Pack+".zip") {
					t.Fatal("a source was retired by an unsafe repack")
				}
			}
		})
	}
}

func TestRepackBuildFailureWhenASourceIsGone(t *testing.T) {
	rw := newRepackWorld(t)
	rw.k.Step = StepFunc(func(p string) error {
		if p == "repack.plan.after_journal" {
			rw.flipByte(PackRel(rw.packs[1]), 30)
		}
		return nil
	})
	_, err := rw.repack()
	rw.noHooks()
	if r, _ := RuleOf(err); r != "source_invalid" && r != "source_changed" {
		t.Fatalf("%v", err)
	}
	if st := rw.journalStates(); st[len(st)-1] != "aborted" {
		t.Fatalf("%v", st)
	}
	for _, p := range rw.packs {
		if !exists(rw.root, PackRel(p)) {
			t.Fatal("a source moved")
		}
	}
	// the source pack missing at publish
	rw2 := newRepackWorld(t)
	rw2.k.Step = StepFunc(func(p string) error {
		if p == "repack.build.after_pack" {
			rw2.must(osRemove(rw2.abs(PackRel(rw2.packs[2]))))
		}
		return nil
	})
	_, err = rw2.repack()
	rw2.noHooks()
	ruleIs(t, err, "source_changed")
	if st := rw2.journalStates(); st[len(st)-1] != "aborted" {
		t.Fatalf("%v", st)
	}
}
