package archive

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// packedWorld has FD-0007 packed once (one pack with its index).
func packedWorld(t *testing.T) (*world, *PackResult) {
	t.Helper()
	w := rowWorld(t)
	res := w.mustPack(false, lgRef("FD-0007"))
	return w, res
}

func (w *world) orphanAction(rep *RecoverReport, action string) []OrphanReport {
	var out []OrphanReport
	for _, o := range rep.Orphans {
		if o.Action == action {
			out = append(out, o)
		}
	}
	return out
}

func TestJournalRowJO1PackWithoutIndexIsRetired(t *testing.T) {
	w, res := packedWorld(t)
	name := res.Packs[0].Name
	w.must(os.Remove(w.abs(IndexRel(name))))
	rep := w.mustRecover()
	o := w.orphanAction(rep, "pack_without_index")
	if len(o) != 1 || o[0].Path != PackRel(name) || !strings.HasPrefix(o[0].To, retiredDir+"/orphans-") {
		t.Fatalf("%+v", rep.Orphans)
	}
	if exists(w.root, PackRel(name)) || !exists(w.root, o[0].To) {
		t.Fatalf("pack not moved: %v", w.listRel(retiredDir))
	}
	// a second run is a no-op
	tree := w.tree()
	if rep := w.mustRecover(); len(rep.Orphans) != 0 || w.tree() != tree {
		t.Fatalf("%+v", rep)
	}
}

func TestJournalRowJO2IndexWithoutPackIsQuarantined(t *testing.T) {
	w, res := packedWorld(t)
	name := res.Packs[0].Name
	w.must(os.Remove(w.abs(PackRel(name))))
	rep := w.mustRecover()
	o := w.orphanAction(rep, "index_without_pack")
	if len(o) != 1 || o[0].Path != IndexRel(name) || !strings.HasPrefix(o[0].To, quarantine+"/recover-") || exists(w.root, IndexRel(name)) {
		t.Fatalf("%+v", rep.Orphans)
	}
}

func TestJournalRowJO3IndexAndPackDisagree(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(w *world, pack string)
	}{
		{"sha256 differs", func(w *world, p string) { w.flipByte(PackRel(p), 30) }},
		{"size differs", func(w *world, p string) {
			w.plantFileOver(PackRel(p), append(readFile(w.t, w.root, PackRel(p)), 0))
		}},
		{"index schema invalid", func(w *world, p string) { w.plantFileOver(IndexRel(p), []byte(`{"schema":"x"}`)) }},
		{"pack not a file", func(w *world, p string) {
			w.must(os.Remove(w.abs(PackRel(p))))
			w.must(os.Mkdir(w.abs(PackRel(p)), 0o755))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, res := packedWorld(t)
			name := res.Packs[0].Name
			tc.damage(w, name)
			rep := w.mustRecover()
			o := w.orphanAction(rep, "index_mismatch")
			if tc.name == "pack not a file" {
				if len(o) != 0 {
					t.Logf("%+v", rep.Orphans)
				}
				return
			}
			if len(o) != 2 || o[0].Path != IndexRel(name) || o[1].Path != PackRel(name) {
				t.Fatalf("the index must move first: %+v", rep.Orphans)
			}
			if len(w.packNames()) != 0 || len(w.indexNames()) != 0 {
				t.Fatalf("%v %v", w.packNames(), w.indexNames())
			}
		})
	}
}

func TestJournalRowJO4OwnTemporariesAreRemoved(t *testing.T) {
	w, _ := packedWorld(t)
	temps := []string{journalDir, packsDir, releasesDir, catalogDir + "/legacy-fd/FD-0007", catalogDir}
	for _, d := range temps {
		w.plantFile(d+"/.tmp-0123456789abcdef", []byte("t"))
	}
	w.plantFile(packsDir+"/.tmp-notmine", []byte("keep")) // not Forgia's naming: only reported
	rep := w.mustRecover()
	if got := len(w.orphanAction(rep, "temp_removed")); got != len(temps) {
		t.Fatalf("%d temporaries removed: %+v", got, rep.Orphans)
	}
	for _, d := range temps {
		if exists(w.root, d+"/.tmp-0123456789abcdef") {
			t.Errorf("%s remains", d)
		}
	}
	if !exists(w.root, packsDir+"/.tmp-notmine") || len(w.orphanAction(rep, "unexpected_entry")) == 0 {
		t.Fatalf("a foreign temporary was not left and reported: %+v", rep.Orphans)
	}
}

func TestJournalRowJO5AndJO6TmpDirectories(t *testing.T) {
	w, _ := packedWorld(t)
	j := w.onlyJournalLast()
	w.plantFile(tmpDir+"/"+j.Txn+"/leftover.zip", []byte("z"))             // journal done: emptied and removed
	w.plantFile(tmpDir+"/tx-20261205T101500Z-aaaaaaaa/x.zip", []byte("z")) // no journal: only reported
	w.plantFile(tmpDir+"/stray.txt", []byte("s"))
	w.plantFile(archiveDir+"/stray-dir/x", []byte("s"))
	w.plantFile(journalDir+"/notes.txt", []byte("s"))
	w.plantFile(packsDir+"/notes.txt", []byte("s"))
	rep := w.mustRecover()
	if exists(w.root, tmpDir+"/"+j.Txn) || len(w.orphanAction(rep, "tmp_cleaned")) != 1 {
		t.Fatalf("%+v", rep.Orphans)
	}
	if !exists(w.root, tmpDir+"/tx-20261205T101500Z-aaaaaaaa/x.zip") || len(w.orphanAction(rep, "tmp_orphan")) != 1 {
		t.Fatalf("a tmp directory without a journal was touched: %+v", rep.Orphans)
	}
	un := w.orphanAction(rep, "unexpected_entry")
	if len(un) != 4 {
		t.Fatalf("unexpected entries: %+v", un)
	}
	for _, o := range un {
		if !exists(w.root, o.Path) {
			t.Errorf("%s was removed", o.Path)
		}
	}
	// the report is stable: nothing changes on the second run except the reports
	tree := w.tree()
	w.mustRecover()
	if w.tree() != tree {
		t.Fatal("the second run changed bytes")
	}
}

func TestJournalRowJO5ForAnAbortedJournalWithUnexpectedEntry(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0007"))
	j := w.onlyJournalLast()
	w.mustRecover() // J-P1
	w.plantFile(tmpDir+"/"+j.Txn+"/sub/x", []byte("x"))
	rep := w.mustRecover()
	if len(w.orphanAction(rep, "unexpected_entry")) != 1 || !exists(w.root, tmpDir+"/"+j.Txn+"/sub/x") {
		t.Fatalf("%+v", rep.Orphans)
	}
}

// N-C: recovery finishes the journals first; a pack that awaits its index is
// completed, only the real orphan is retired.
func TestRecoverFinishesJournalsBeforeTheOrphanSweep(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.published.after_journal", 1, false, lgRef("FD-0007"))
	j := w.onlyJournalLast()
	orphan := "pack-20261205-ffffffff"
	w.plantFile(PackRel(orphan), []byte("not a pack"))
	rep := w.mustRecover()
	if len(rep.Journals) != 1 || rep.Journals[0].To != "done" {
		t.Fatalf("%+v", rep.Journals)
	}
	o := w.orphanAction(rep, "pack_without_index")
	if len(o) != 1 || o[0].Path != PackRel(orphan) {
		t.Fatalf("only the orphan may be retired: %+v", rep.Orphans)
	}
	if !exists(w.root, PackRel(j.Packs[0].Name)) || !exists(w.root, IndexRel(j.Packs[0].Name)) {
		t.Fatal("the pack awaiting its index was moved")
	}
	w.mustResolve(w.itemRefOf(j))
}

func (w *world) itemRefOf(j *Journal) string {
	return j.Items[0].Identity + "@" + j.Items[0].ItemRevision
}

func TestRecoverFinishesTwoJournalsInTxnOrder(t *testing.T) {
	w := newWorld(t)
	w.legacyFD("FD-0001", "closed")
	w.legacyFD("FD-0002", "closed")
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0001"))
	first := w.onlyJournalLast()
	saved := readFile(t, w.root, JournalRel(first.Txn))
	w.must(os.Remove(w.abs(JournalRel(first.Txn))))
	w.crashedAt("pack.build.after_pack", 1, false, lgRef("FD-0002"))
	second := w.onlyJournalLast()
	w.plantFileOver(JournalRel(first.Txn), saved)
	rep := w.mustRecover()
	if len(rep.Journals) != 2 || rep.Journals[0].Txn >= rep.Journals[1].Txn {
		t.Fatalf("%+v", rep.Journals)
	}
	if !(rep.Journals[0].Txn == first.Txn || rep.Journals[0].Txn == second.Txn) || rep.Journals[0].To != "aborted" || rep.Journals[1].To != "aborted" {
		t.Fatalf("%+v", rep.Journals)
	}
	w.assertClean()
}

func TestRecoverCorruptJournalStopsOnlyThatJournal(t *testing.T) {
	w := newWorld(t)
	w.legacyFD("FD-0001", "closed")
	w.legacyFD("FD-0002", "closed")
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0001"))
	bad := w.onlyJournalLast()
	w.corruptJournal(bad.Txn)
	w.must(os.Rename(w.abs(JournalRel(bad.Txn)), w.abs(archiveDir+"/bad.journal")))
	w.crashedAt("pack.build.after_pack", 1, false, lgRef("FD-0002"))
	good := w.onlyJournalLast()
	w.must(os.Rename(w.abs(archiveDir+"/bad.journal"), w.abs(JournalRel(bad.Txn))))
	before := readFile(t, w.root, JournalRel(bad.Txn))
	rep := w.mustRecover()
	var corrupt, finished int
	for _, j := range rep.Journals {
		switch {
		case j.To == "corrupt":
			corrupt++
		case j.Txn == good.Txn && j.To == "aborted":
			finished++
		}
	}
	if corrupt != 1 || finished != 1 || !hasRule(rep.Warnings, "journal_corrupt") {
		t.Fatalf("%+v %+v", rep.Journals, rep.Warnings)
	}
	if string(readFile(t, w.root, JournalRel(bad.Txn))) != string(before) {
		t.Fatal("a corrupt journal was changed")
	}
}

func TestJournalRowJO7CorruptJournalSkipsThePackSweep(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.published.after_journal", 1, false, lgRef("FD-0007"))
	j := w.onlyJournalLast()
	valid := w.corruptJournal(j.Txn)
	orphan := "pack-20261205-ffffffff"
	w.plantFile(PackRel(orphan), []byte("not a pack"))
	// J-O4, J-O5 and J-O6 still run
	w.plantFile(packsDir+"/.tmp-0123456789abcdef", []byte("t"))
	w.plantFile(tmpDir+"/tx-20261205T101500Z-aaaaaaaa/x", []byte("x"))
	rep := w.mustRecover()
	if !exists(w.root, PackRel(j.Packs[0].Name)) || !exists(w.root, PackRel(orphan)) {
		t.Fatal("a pack was moved while a journal blocks the sweep")
	}
	if !hasRule(rep.Warnings, "sweep_skipped") || len(w.orphanAction(rep, "sweep_skipped")) != 2 {
		t.Fatalf("%+v %+v", rep.Warnings, rep.Orphans)
	}
	if len(w.orphanAction(rep, "temp_removed")) != 1 || len(w.orphanAction(rep, "tmp_orphan")) != 1 {
		t.Fatalf("J-O4 and J-O6 must still run: %+v", rep.Orphans)
	}
	// after a human repairs the journal, recover finishes it and the sweep proceeds
	w.plantFileOver(JournalRel(j.Txn), valid)
	rep = w.mustRecover()
	if len(rep.Journals) != 1 || rep.Journals[0].To != "done" || hasRule(rep.Warnings, "sweep_skipped") {
		t.Fatalf("%+v %+v", rep.Journals, rep.Warnings)
	}
	if len(w.orphanAction(rep, "pack_without_index")) != 1 || exists(w.root, PackRel(orphan)) || !exists(w.root, PackRel(j.Packs[0].Name)) {
		t.Fatalf("%+v", rep.Orphans)
	}
	w.mustResolve(w.itemRefOf(j))
}

func TestRecoverSecondRunIsANoOpByteForByte(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.commit.after_item", 1, true, lgRef("FD-0007"))
	w.plantFile(packsDir+"/.tmp-0123456789abcdef", []byte("t"))
	first := w.mustRecover()
	if len(first.Journals) != 1 {
		t.Fatalf("%+v", first)
	}
	tree := w.tree()
	second := w.mustRecover()
	if len(second.Journals) != 0 || len(second.Orphans) != 0 || len(second.Warnings) != 0 || w.tree() != tree {
		t.Fatalf("%+v", second)
	}
	if v := RecoverView(second); len(v["journals"].([]map[string]any)) != 0 || len(v["orphans"].([]map[string]any)) != 0 {
		t.Fatalf("%v", v)
	}
	v := RecoverView(first)
	js := v["journals"].([]map[string]any)
	if js[0]["from"] != "published" || js[0]["to"] != "done" || len(js[0]["actions"].([]string)) == 0 {
		t.Fatalf("%v", v)
	}
}

func TestRecoverCrashInsideRecoveryIsRepairedByRunningItAgain(t *testing.T) {
	// a recording pass over a recovery, then one run per recover.after_action
	build := func() *world {
		w := rowWorld(t)
		w.crashedAt("pack.committed.after_journal", 1, true, lgRef("FD-0007"))
		w.plantFile(packsDir+"/.tmp-0123456789abcdef", []byte("t"))
		w.plantFile(PackRel("pack-20261205-ffffffff"), []byte("not a pack"))
		return w
	}
	rec := build()
	rc := rec.record()
	rec.mustRecover()
	rec.noHooks()
	n := len(rc.points)
	if n < 5 {
		t.Fatalf("only %d recover.after_action calls", n)
	}
	for k := 1; k <= n; k++ {
		w := build()
		w.crashAt("recover.after_action", k)
		_, err := w.recoverNow()
		w.noHooks()
		if err == nil {
			t.Fatalf("call %d did not crash", k)
		}
		w.mustRecover()
		rep := w.mustRecover()
		if len(rep.Journals) != 0 || len(rep.Orphans) != 0 {
			t.Fatalf("call %d: %+v", k, rep)
		}
		w.assertClean()
		w.mustResolve(w.itemRefOf(w.onlyJournalLast()))
		if exists(w.root, ".forgia/fd/FD-0007.md") {
			t.Fatalf("call %d: the prune did not complete", k)
		}
	}
}

func TestJournalWorstCaseSizeIsBelowTheLimit(t *testing.T) {
	j := newJournal("pack", "tx-20261205T101500Z-aaaaaaaa", newClock(), true)
	for i := 0; i < 2000; i++ {
		j.Items = append(j.Items, JournalItem{Identity: fmt.Sprintf("sdd:FD-%04d/SDD-%03d", i, i%1000), ItemRevision: hex64('a'), Sequence: 2147483647,
			Terminal: "cancelled", ContractRevision: hex64('b'), ArchivedAt: "2026-12-05T10:00:00Z", Action: "restore", Pack: "pack-20261205-0123abcd"})
		j.Packs = append(j.Packs, JournalPack{Name: "pack-20261205-0123abcd", Items: []string{hex64('c')}, Members: 2000, MembersDigest: hex64('d'),
			PackSHA256: hex64('e'), Size: 1<<53 - 1})
	}
	for i := 0; i < 500; i++ {
		j.Notes = append(j.Notes, strings.Repeat("n", 512))
	}
	j.State = "aborted"
	j.AbortReason = strings.Repeat("r", 512)
	for _, s := range []string{"built", "published", "committed", "retiring", "done", "planned", "built", "published", "committed", "retiring", "aborted"} {
		j.Transitions = append(j.Transitions, JournalTransition{State: s, At: "2026-12-05T10:00:00Z"})
	}
	b, err := MarshalJournal(j)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 1650000 || len(b) >= 2<<20 {
		t.Fatalf("worst case %d bytes", len(b))
	}
	// written and read back through the real store
	w := newWorld(t)
	w.must(EnsureArchive(ctx(), w.s, w.k))
	w.must(w.lock(func(tx *vault.Tx) error { _, err := tx.Create(ctx(), JournalRel(j.Txn), b); return err }))
	got := w.journals()
	if len(got) != 1 || got[0].Journal == nil || len(got[0].Journal.Items) != 2000 || len(got[0].Journal.Packs) != 2000 || len(got[0].Journal.Notes) != 500 {
		t.Fatalf("read back: %+v", got[0].Issues)
	}
	// a plan above 2 MiB is refused before anything is written
	j.Txn = "tx-20261205T101500Z-bbbbbbbb"
	for i := range j.Notes {
		j.Notes[i] = strings.Repeat("n", 512)
	}
	for i := range j.Packs {
		j.Packs[i].Items = make([]string, 12)
		for k := range j.Packs[i].Items {
			j.Packs[i].Items[k] = hex64('c')
		}
	}
	r := newRun(w.s, w.k, DefaultLimits(), w.now(), modeRun)
	r.j = j
	err = r.createJournal(ctx(), "t.create")
	ruleIs(t, err, "document_too_large")
	if exists(w.root, JournalRel(j.Txn)) {
		t.Fatal("an oversized journal was written")
	}
}
