package archive

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func sddRef(id string) string { return "sdd:" + testFD + "/" + id }

func fdRef() string { return "fd:" + testFD }

func lgRef(id string) string { return "legacy-fd:" + id }

// closedWorld is a world with the paired closed FD and one closed legacy FD.
func closedWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.closedFD()
	w.legacyFD("FD-0007", "closed", "done", "cancelled")
	return w
}

func TestPackHappyPathMixed(t *testing.T) {
	w := closedWorld(t)
	before := w.tree()
	res := w.mustPack(true, sddRef(sdd1), sddRef(sdd2), fdRef(), lgRef("FD-0007"))
	if !res.Written || res.State != "done" || len(res.Items) != 4 || len(res.Packs) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	j := w.onlyJournal()
	if j.State != "done" || !j.Prune || j.Kind != "pack" || j.Txn != res.Txn {
		t.Fatalf("journal %+v", j)
	}
	if fmt.Sprint(w.packNames()) != fmt.Sprint(w.indexNames()) || len(w.packNames()) != 1 {
		t.Fatalf("packs %v indexes %v", w.packNames(), w.indexNames())
	}
	if exists(w.root, tmpDir+"/"+res.Txn) {
		t.Fatal("tmp/<txn> remains")
	}
	for _, it := range res.Items {
		if !it.Pruned || it.Action != "new" || it.Sequence != 1 {
			t.Errorf("item %+v", it)
		}
		w.mustResolve(w.refOf(it))
	}
	if exists(w.root, ".forgia/fd/"+testFD) || exists(w.root, ".forgia/fd/FD-0007.md") || exists(w.root, ".forgia/sdd/FD-0007") {
		t.Fatalf("active files remain: %v", w.listRel(".forgia/fd"))
	}
	if w.tree() == before {
		t.Fatal("tree unchanged")
	}
	w.verifyClean(true)
	v := PackView(res)
	if v["state"] != "done" || v["written"] != true || v["kind"] != "pack" || len(v["packs"].([]map[string]any)) != 1 {
		t.Fatalf("view %v", v)
	}
	if p := v["packs"].([]map[string]any)[0]; p["items"] != 4 || p["members"] != len(res.Packs[0].Members) {
		t.Fatalf("pack view %v", p)
	}
}

func TestPackPerKind(t *testing.T) {
	cases := []struct {
		name  string
		ids   func() []string
		files []string // active files that must be gone after prune
	}{
		{"sdd", func() []string { return []string{sddRef(sdd1)} }, []string{sddRoot(sdd1)}},
		{"cancelled sdd", func() []string { return []string{sddRef(sdd2)} }, []string{sddRoot(sdd2)}},
		{"legacy fd", func() []string { return []string{lgRef("FD-0007")} }, []string{".forgia/fd/FD-0007.md", ".forgia/sdd/FD-0007"}},
		{"fd with its sdds", func() []string { return []string{fdRef(), sddRef(sdd1), sddRef(sdd2)} }, []string{".forgia/fd/" + testFD}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := closedWorld(t)
			res := w.mustPack(true, tc.ids()...)
			if res.State != "done" || len(res.Items) != len(tc.ids()) {
				t.Fatalf("%+v", res)
			}
			for _, f := range tc.files {
				if exists(w.root, f) {
					t.Errorf("%s remains", f)
				}
			}
			for _, it := range res.Items {
				w.mustResolve(w.refOf(it))
			}
			w.verifyClean(true)
		})
	}
}

func TestPackIdenticalRerunIsNoop(t *testing.T) {
	w := closedWorld(t)
	w.mustPack(false, lgRef("FD-0007"))
	n := len(w.journals())
	tree := w.tree()
	res := w.mustPack(false, lgRef("FD-0007"))
	if res.Written || res.Txn != "" || len(w.journals()) != n || w.tree() != tree {
		t.Fatalf("identical re-run did something: %+v", res)
	}
	if len(res.Items) != 1 || res.Items[0].Action != "catalogued" {
		t.Fatalf("items %+v", res.Items)
	}
}

func TestPackChangedLegacyFDIsRevision2(t *testing.T) {
	w := closedWorld(t)
	r1 := w.mustPack(false, lgRef("FD-0007"))
	w.plantFile(".forgia/fd/FD-0007.md", append(legacyMD("FD-0007", "Legacy FD-0007", "closed"), []byte("An added line.\n")...))
	r2 := w.mustPack(false, lgRef("FD-0007"))
	if r2.Items[0].Sequence != 2 || r2.Items[0].ItemRevision == r1.Items[0].ItemRevision || r2.Items[0].Action != "new" {
		t.Fatalf("r1 %+v r2 %+v", r1.Items, r2.Items)
	}
	w.mustResolve(w.refOf(r1.Items[0]))
	w.mustResolve(w.refOf(r2.Items[0]))
	if got := len(w.catalogItems(legacyID("FD-0007"))); got != 2 {
		t.Fatalf("%d catalog items", got)
	}
}

func TestPackRestoreAfterLostPack(t *testing.T) {
	w := closedWorld(t)
	r1 := w.mustPack(false, lgRef("FD-0007"))
	name := w.packNames()[0]
	w.must(os.Rename(w.abs(PackRel(name)), w.abs(".forgia/archive/"+name+"-lost")))
	// the pack is gone, the index stays: the item does not resolve
	if err := w.resolves(w.refOf(r1.Items[0])); err == nil {
		t.Fatal("item resolves without its pack")
	}
	r2 := w.mustPack(false, lgRef("FD-0007"))
	it := r2.Items[0]
	if it.Action != "restore" || it.Sequence != 1 || it.ItemRevision != r1.Items[0].ItemRevision || !r2.Written {
		t.Fatalf("%+v", it)
	}
	w.mustResolve(w.refOf(it))
	if got := len(w.catalogItems(legacyID("FD-0007"))); got != 1 {
		t.Fatalf("restore rewrote the catalog: %d items", got)
	}
}

func TestPackCataloguedPlusPrune(t *testing.T) {
	w := closedWorld(t)
	w.mustPack(false, lgRef("FD-0007"))
	res := w.mustPack(true, lgRef("FD-0007"))
	if !res.Written || res.Items[0].Action != "catalogued" || res.Items[0].Pack != "" || !res.Items[0].Pruned {
		t.Fatalf("%+v", res)
	}
	if exists(w.root, ".forgia/fd/FD-0007.md") || len(res.Packs) != 0 || len(w.packNames()) != 1 {
		t.Fatalf("packs %v, files %v", w.packNames(), w.listRel(".forgia/fd"))
	}
	if st := w.onlyJournalByKind(); st != "done" {
		t.Fatalf("state %s", st)
	}
}

func (w *world) onlyJournalByKind() string {
	js := w.journals()
	return js[len(js)-1].Journal.State
}

func TestPackExplicitBlockersRefuseWholeRequest(t *testing.T) {
	w := closedWorld(t)
	w.legacyFD("FD-0009", "open")
	w.plantFile(".forgia/fd/FD-0011.md", legacyMD("FD-0011", "x", "draft"))
	before := w.treeSansArchive()
	_, err := w.pack(true, lgRef("FD-0007"), lgRef("FD-0009"), lgRef("FD-0011"))
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) {
		t.Fatalf("want a precondition error, got %v", err)
	}
	var paths []string
	for _, d := range pe.Details {
		if d.Rule != "not_terminal" {
			t.Errorf("rule %s", d.Rule)
		}
		paths = append(paths, d.Path)
	}
	if len(pe.Details) != 2 || !strings.Contains(strings.Join(paths, " "), "FD-0009") || !strings.Contains(strings.Join(paths, " "), "FD-0011") {
		t.Fatalf("details %+v", pe.Details)
	}
	if w.treeSansArchive() != before || len(w.journals()) != 0 {
		t.Fatal("a refusal changed the tree or wrote a journal")
	}
}

func TestPackAllSkipsBlockedItems(t *testing.T) {
	w := closedWorld(t)
	w.legacyFD("FD-0009", "open")
	res, err := w.packAll(false)
	w.must(err)
	var skipped []string
	for _, s := range res.Skipped {
		skipped = append(skipped, s.Identity)
		if len(s.Blockers) == 0 {
			t.Errorf("%s skipped without blockers", s.Identity)
		}
	}
	if !res.Written || len(res.Items) != 4 || !strings.Contains(strings.Join(skipped, " "), "legacy-fd:FD-0009") {
		t.Fatalf("items %d skipped %v", len(res.Items), skipped)
	}
	if v := PackView(res); len(v["skipped"].([]map[string]any)) != len(res.Skipped) {
		t.Fatal("skipped view")
	}
}

func TestPackAllSkippedSDDDoesNotSatisfyItsFD(t *testing.T) {
	w := newWorld(t)
	w.closedFD()
	w.plantFile(sddRoot(sdd1)+"/.tmp-0123456789abcdef", []byte("x")) // a temp leftover blocks SDD-001
	res, err := w.packAll(false)
	w.must(err)
	var fdSkipped bool
	for _, s := range res.Skipped {
		if s.Identity == fdRef() {
			fdSkipped = hasRule(s.Blockers, "sdd_not_archived")
		}
	}
	if !fdSkipped {
		t.Fatalf("the FD was not skipped for its blocked SDD: %+v", res.Skipped)
	}
}

func TestPackAllNothingToDo(t *testing.T) {
	w := newWorld(t)
	res, err := w.packAll(true)
	w.must(err)
	if res.Written || len(res.Items) != 0 || len(w.journals()) != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestPackRequestValidation(t *testing.T) {
	w := closedWorld(t)
	bad := []PackRequest{
		{Now: w.now()},
		{Identities: []string{lgRef("FD-0007")}, All: true, Now: w.now()},
		{Identities: []string{lgRef("FD-0007")}},
		{Identities: []string{lgRef("FD-0007") + "@" + hex64('a')}, Now: w.now()},
		{Identities: []string{"nonsense"}, Now: w.now()},
	}
	for i, req := range bad {
		if _, err := Pack(ctx(), w.s, w.k, req); err == nil || vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("request %d: %v", i, err)
		}
	}
	k := w.k
	k.Schemas = nil
	if _, err := Pack(ctx(), w.s, k, w.packReq(false, lgRef("FD-0007"))); err == nil {
		t.Error("a kit without schemas was accepted")
	}
	k = w.k
	k.Limits = Limits{MaxMembers: MaxMembers + 1}
	if _, err := Pack(ctx(), w.s, k, w.packReq(false, lgRef("FD-0007"))); err == nil {
		t.Error("a raised limit was accepted")
	}
	if _, err := w.pack(false, lgRef("FD-0777")); vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("an absent legacy FD: %v", err)
	}
	if err := requireUnix(false); err == nil {
		t.Error("unsupported platform accepted")
	} else if r, _ := RuleOf(err); r != ruleUnsupportedPlatfom {
		t.Errorf("rule %s", r)
	}
	if len(w.journals()) != 0 {
		t.Fatal("a refused request wrote a journal")
	}
}

func TestPackTooManyItems(t *testing.T) {
	w := newWorld(t)
	ids := make([]string, MaxTxnItems+1)
	for i := range ids {
		ids[i] = lgRef(fmt.Sprintf("FD-%04d", i+1))
	}
	_, err := Pack(ctx(), w.s, w.k, PackRequest{Identities: ids, Now: w.now()})
	ruleIs(t, err, "too_many_items")
	// lowered limit, All: the packable count is checked too
	w.k.Limits = Limits{MaxTxnItems: 2}
	for i := 1; i <= 3; i++ {
		w.legacyFD(fmt.Sprintf("FD-%04d", i), "closed")
	}
	_, err = w.packAll(false)
	ruleIs(t, err, "too_many_items")
	if len(w.journals()) != 0 {
		t.Fatal("a refused request wrote a journal")
	}
}

func TestPackLoweredLimitsSplitPacksNeverItems(t *testing.T) {
	w := newWorld(t)
	for i := 1; i <= 6; i++ {
		w.legacyFD(fmt.Sprintf("FD-%04d", i), "closed", "done") // two files per item
	}
	w.k.Limits = Limits{MaxMembers: 5}
	res := w.mustPack(false, lgRef("FD-0001"), lgRef("FD-0002"), lgRef("FD-0003"), lgRef("FD-0004"), lgRef("FD-0005"), lgRef("FD-0006"))
	if len(res.Packs) != 3 {
		t.Fatalf("%d packs", len(res.Packs))
	}
	perPack := map[string]map[string]bool{}
	for _, it := range res.Items {
		if perPack[it.Pack] == nil {
			perPack[it.Pack] = map[string]bool{}
		}
		perPack[it.Pack][it.Identity] = true
	}
	for _, p := range res.Packs {
		if len(p.Members) > 5 || len(perPack[p.Name]) != len(p.Members)/2 {
			t.Errorf("pack %s: %d members, items %v", p.Name, len(p.Members), perPack[p.Name])
		}
	}
	// an item larger than the limit cannot be packed
	w.k.Limits = Limits{MaxMembers: 1}
	w.legacyFD("FD-0020", "closed", "done")
	_, err := w.pack(false, lgRef("FD-0020"))
	ruleIs(t, err, "item_too_large")
	w.noHooks()
}

func TestPackUnfinishedJournalRefuses(t *testing.T) {
	w := closedWorld(t)
	w.crashAt("pack.plan.after_journal", 1)
	_, err := w.pack(false, lgRef("FD-0007"))
	if !errors.Is(err, errCrash) {
		t.Fatalf("want the crash, got %v", err)
	}
	w.noHooks()
	_, err = w.pack(false, lgRef("FD-0007"))
	ruleIs(t, err, "journal_unfinished")
	if vault.CodeOf(err) != vault.CodePreconditionFailed {
		t.Fatalf("code %v", vault.CodeOf(err))
	}
	// the same with an unreadable journal
	w2 := closedWorld(t)
	w2.plantFile(JournalRel("tx-20261205T101500Z-00000000"), []byte("{"))
	_, err = w2.pack(false, lgRef("FD-0007"))
	ruleIs(t, err, "journal_unfinished")
}

func TestPackSequenceReusedAfterAbort(t *testing.T) {
	w := closedWorld(t)
	w.crashAt("never", 1)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.plan.after_journal" {
			w.plantFile(".forgia/fd/FD-0007.md", append(legacyMD("FD-0007", "Legacy FD-0007", "closed"), []byte("changed\n")...))
		}
		return nil
	})
	_, err := w.pack(false, lgRef("FD-0007"))
	ruleIs(t, err, "source_changed")
	if st := w.journalStates(); len(st) != 1 || st[0] != "aborted" {
		t.Fatalf("states %v", st)
	}
	w.noHooks()
	r := w.mustPack(false, lgRef("FD-0007"))
	if r.Items[0].Sequence != 1 {
		t.Fatalf("sequence %d, want the number of the aborted run", r.Items[0].Sequence)
	}
	// and with an earlier revision in the catalog the aborted run reuses the next number
	w.plantFile(".forgia/fd/FD-0007.md", append(legacyMD("FD-0007", "Legacy FD-0007", "closed"), []byte("rev two\n")...))
	var seen []int
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.plan.after_journal" {
			seen = append(seen, w.onlyJournalLast().Items[0].Sequence)
			w.plantFile(".forgia/fd/FD-0007.md", append(legacyMD("FD-0007", "Legacy FD-0007", "closed"), []byte("rev three\n")...))
		}
		return nil
	})
	_, err = w.pack(false, lgRef("FD-0007"))
	ruleIs(t, err, "source_changed")
	w.noHooks()
	w.mustPack(false, lgRef("FD-0007"))
	items := w.catalogItems(legacyID("FD-0007"))
	if len(seen) != 1 || seen[0] != 2 || len(items) != 2 || items[1].Sequence != 2 {
		t.Fatalf("seen %v items %+v", seen, items)
	}
}

func (w *world) onlyJournalLast() *Journal {
	js := w.journals()
	return js[len(js)-1].Journal
}

func TestPackSourceChangedAbortsWithSourcesIntact(t *testing.T) {
	for _, point := range []string{"pack.plan.after_journal", "pack.build.after_pack"} {
		t.Run(point, func(t *testing.T) {
			w := closedWorld(t)
			w.k.Step = StepFunc(func(p string) error {
				if p == point {
					w.plantFile(".forgia/sdd/FD-0007/SDD-001.md", append(legacyMD("SDD-001", "Legacy task", "done"), []byte("edited\n")...))
				}
				return nil
			})
			_, err := w.pack(true, lgRef("FD-0007"))
			ruleIs(t, err, "source_changed")
			w.noHooks()
			if st := w.journalStates(); fmt.Sprint(st) != "[aborted]" {
				t.Fatalf("states %v", st)
			}
			if len(w.packNames()) != 0 || len(w.indexNames()) != 0 || exists(w.root, tmpDir+"/"+w.onlyJournal().Txn) {
				t.Fatalf("packs %v tmp %v", w.packNames(), w.listRel(tmpDir))
			}
			if !exists(w.root, ".forgia/fd/FD-0007.md") || len(w.catalogItems(legacyID("FD-0007"))) != 0 {
				t.Fatal("sources or catalog touched")
			}
			if j := w.onlyJournal(); !strings.HasPrefix(j.AbortReason, "source_changed") {
				t.Fatalf("reason %q", j.AbortReason)
			}
			// the same request works afterwards
			res := w.mustPack(true, lgRef("FD-0007"))
			w.mustResolve(w.refOf(res.Items[0]))
		})
	}
}

func TestPackSourceDeletedDuringBuild(t *testing.T) {
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.plan.after_journal" {
			w.must(os.Remove(w.abs(".forgia/sdd/FD-0007/SDD-002.md")))
		}
		return nil
	})
	_, err := w.pack(false, lgRef("FD-0007"))
	ruleIs(t, err, "source_changed")
}

func TestPackTxnNamesAreDeterministic(t *testing.T) {
	w := closedWorld(t)
	now := w.now()
	r1, err := Pack(ctx(), w.s, w.k, PackRequest{Identities: []string{lgRef("FD-0007")}, Now: now})
	w.must(err)
	// the same plan input at the same time gets a suffix
	w.plantFile(".forgia/fd/FD-0007.md", append(legacyMD("FD-0007", "Legacy FD-0007", "closed"), []byte("v2\n")...))
	r2, err := Pack(ctx(), w.s, w.k, PackRequest{Identities: []string{lgRef("FD-0007")}, Now: now})
	w.must(err)
	if !strings.HasPrefix(r1.Txn, "tx-"+compactStamp(now)+"-") || !ValidTxn(r1.Txn) || !ValidTxn(r2.Txn) || r1.Txn == r2.Txn {
		t.Fatalf("%s %s", r1.Txn, r2.Txn)
	}
	// identical plan input, identical time: the suffix path
	name, err := txnName(w.s, now, planInput{Kind: "x"})
	w.must(err)
	w.plantFile(JournalRel(name), []byte("x"))
	name2, err := txnName(w.s, now, planInput{Kind: "x"})
	w.must(err)
	w.plantFile(JournalRel(name2), []byte("x"))
	name3, err := txnName(w.s, now, planInput{Kind: "x"})
	w.must(err)
	if name2 != name+"-2" || name3 != name+"-3" || !ValidTxn(name3) {
		t.Fatalf("%s %s %s", name, name2, name3)
	}
}

func TestPackNamesAvoidUsedNames(t *testing.T) {
	w := newWorld(t)
	w.must(EnsureArchive(ctx(), w.s, w.k))
	now := w.now()
	first, err := packNames(ctx(), w.s, "tx-20261205T101500Z-00000001", now, []string{hex64('a')})
	w.must(err)
	w.plantFile(".forgia/archive/retired/tx-x/"+first[0]+".zip", []byte("z"))
	w.plantFile(".forgia/archive/quarantine/tx-y/"+first[0]+".index.json", []byte("z"))
	second, err := packNames(ctx(), w.s, "tx-20261205T101500Z-00000001", now, []string{hex64('a'), hex64('a')})
	w.must(err)
	if second[0] == first[0] || second[1] == second[0] || !ValidPackName(second[0]) || !ValidPackName(second[1]) {
		t.Fatalf("%v %v", first, second)
	}
}

func TestPackStoreFallbackForZeroFilledFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		lim  Limits
	}{{"default limits", Limits{}}, {"forced store", Limits{MaxRatio: 2}}} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.k.Limits = tc.lim
			big := append(legacyMD("FD-0007", "Legacy FD-0007", "closed"), []byte(strings.Repeat("0", 1<<20+1))...)
			w.plantFile(".forgia/fd/FD-0007.md", big)
			res := w.mustPack(true, lgRef("FD-0007"))
			w.mustResolve(w.refOf(res.Items[0]))
			w.verifyClean(true)
		})
	}
}

// bigPaired creates a closed paired FD whose folder holds two 20 MiB files
// (each below MaxMemberBytes); incompressible, so the pack exceeds 32 MiB.
func bigPaired(t *testing.T, w *world) {
	t.Helper()
	w.closedFD()
	rng := rand.New(rand.NewSource(7))
	for _, n := range []string{"big1.bin", "big2.bin"} {
		b := make([]byte, 20<<20)
		_, _ = rng.Read(b)
		w.plantFile(".forgia/fd/"+testFD+"/"+n, b)
	}
}

func TestPackLargePackUsesPackLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 80 MiB")
	}
	w := newWorld(t)
	bigPaired(t, w)
	ids := []string{sddRef(sdd1), sddRef(sdd2), fdRef()}
	// an induced abort removes the own tmp pack: the one allowed remove.hash
	rc := w.record()
	w.k.Step = StepFunc(func(p string) error {
		_ = rc.Step(p)
		if p == "pack.build.after_pack" {
			w.plantFile(".forgia/fd/"+testFD+"/big1.bin", []byte("changed"))
		}
		return nil
	})
	_, err := w.pack(true, ids...)
	ruleIs(t, err, "source_changed")
	var removes []Event
	for _, e := range rc.events {
		if e.Op == "remove.hash" {
			removes = append(removes, e)
		}
	}
	if len(removes) != 1 || removes[0].Name != "abort.tmp_clean" || !strings.HasPrefix(removes[0].Path, tmpDir+"/") {
		t.Fatalf("remove.hash events: %+v", removes)
	}
	w.noHooks()
	rng := rand.New(rand.NewSource(7))
	for _, n := range []string{"big1.bin", "big2.bin"} {
		b := make([]byte, 20<<20)
		_, _ = rng.Read(b)
		w.plantFile(".forgia/fd/"+testFD+"/"+n, b)
	}
	res := w.mustPack(true, ids...)
	if len(res.Packs) != 1 || res.Packs[0].Size <= 32<<20 {
		t.Fatalf("pack size %d", res.Packs[0].Size)
	}
	for _, it := range res.Items {
		w.mustResolve(w.refOf(it))
	}
	if exists(w.root, ".forgia/fd/"+testFD) {
		t.Fatal("the big files were not pruned")
	}
}
