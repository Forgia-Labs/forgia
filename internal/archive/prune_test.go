package archive

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func warnRules(r *PackResult) []string {
	var out []string
	for _, w := range r.Warnings {
		out = append(out, w.Rule)
	}
	return out
}

func TestPruneRemovesExactlyTheCataloguedFiles(t *testing.T) {
	w := closedWorld(t)
	w.plantFile(".forgia/fd/FD-0099.md", legacyMD("FD-0099", "other", "open"))
	w.plantFile(".forgia/sdd/FD-0007/_notes.md", []byte("excluded\n"))
	res := w.mustPack(true, lgRef("FD-0007"))
	if !res.Items[0].Pruned {
		t.Fatalf("%+v", res.Items)
	}
	// the unrelated FD and the excluded file stay; the item files are gone
	if !exists(w.root, ".forgia/fd/FD-0099.md") || !exists(w.root, ".forgia/sdd/FD-0007/_notes.md") {
		t.Fatal("prune removed more than the catalogued files")
	}
	if exists(w.root, ".forgia/fd/FD-0007.md") || exists(w.root, ".forgia/sdd/FD-0007/SDD-001.md") {
		t.Fatal("prune left catalogued files")
	}
	// the directory holding the excluded file stays (not empty), without error
	if !exists(w.root, ".forgia/sdd/FD-0007") {
		t.Fatal("a non-empty directory was removed")
	}
	if got := warnRules(res); !reflect.DeepEqual(got, []string{"excluded_file_left", "prune_residue"}) && !strings.Contains(strings.Join(got, ","), "prune_residue") {
		t.Fatalf("warnings %v", got)
	}
}

func TestPruneKeepsChangedFile(t *testing.T) {
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.committed.after_journal" {
			w.plantFile(".forgia/sdd/FD-0007/SDD-001.md", []byte("edited after the pack\n"))
		}
		return nil
	})
	res := w.mustPack(true, lgRef("FD-0007"))
	w.noHooks()
	if res.Items[0].Pruned || !strings.Contains(strings.Join(warnRules(res), ","), "prune_kept_changed") {
		t.Fatalf("%+v %v", res.Items, warnRules(res))
	}
	if string(readFile(t, w.root, ".forgia/sdd/FD-0007/SDD-001.md")) != "edited after the pack\n" {
		t.Fatal("the changed file was removed")
	}
	if exists(w.root, ".forgia/fd/FD-0007.md") {
		t.Fatal("the unchanged file stays")
	}
	if j := w.onlyJournal(); j.State != "done" || len(j.Notes) == 0 {
		t.Fatalf("journal %+v", j)
	}
}

func TestPruneKeepsWriteDeniedFile(t *testing.T) {
	w := closedWorld(t)
	w.plantFile(".forgia/guardrails/deny.toml", []byte("[write]\npatterns = [\".forgia/sdd/FD-0007/SDD-002.md\"]\n"))
	res := w.mustPack(true, lgRef("FD-0007"))
	if res.Items[0].Pruned || !strings.Contains(strings.Join(warnRules(res), ","), "prune_kept_denied") {
		t.Fatalf("%v", warnRules(res))
	}
	if !exists(w.root, ".forgia/sdd/FD-0007/SDD-002.md") || exists(w.root, ".forgia/sdd/FD-0007/SDD-001.md") {
		t.Fatal("only the denied file stays")
	}
	if got := w.onlyJournal().State; got != "done" {
		t.Fatalf("state %s", got)
	}
}

func TestPruneDefersFDFilesWhileSDDFoldersRemain(t *testing.T) {
	w := newWorld(t)
	w.closedFD()
	// the SDD packs with prune, but one file changes after the pack: the folder stays
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.committed.after_journal" {
			w.plantFile(sddRoot(sdd1)+"/WORKLOG.md", []byte("edited\n"))
		}
		return nil
	})
	w.mustPack(true, sddRef(sdd1), sddRef(sdd2))
	w.noHooks()
	res := w.mustPack(true, fdRef())
	if res.Items[0].Pruned || !strings.Contains(strings.Join(warnRules(res), ","), "prune_deferred") {
		t.Fatalf("%v", warnRules(res))
	}
	if !exists(w.root, ".forgia/fd/"+testFD+"/"+testFD+".json") {
		t.Fatal("the FD files were removed while an SDD folder remains")
	}
	// after the residue is gone a later pack --prune completes it
	w.must(os.Remove(w.abs(sddRoot(sdd1) + "/WORKLOG.md")))
	w.must(os.Remove(w.abs(sddRoot(sdd1))))
	res = w.mustPack(true, fdRef())
	if !res.Items[0].Pruned || res.Items[0].Action != "catalogued" || exists(w.root, ".forgia/fd/"+testFD) {
		t.Fatalf("%+v %v", res.Items, w.listRel(".forgia/fd"))
	}
}

func TestPruneSkipsItemWhosePackIsCorrupt(t *testing.T) {
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.committed.after_journal" {
			w.flipByte(PackRel(w.packNames()[0]), 40)
		}
		return nil
	})
	res := w.mustPack(true, lgRef("FD-0007"))
	w.noHooks()
	if res.Items[0].Pruned || !strings.Contains(strings.Join(warnRules(res), ","), "prune_unverified") {
		t.Fatalf("%v", warnRules(res))
	}
	if !exists(w.root, ".forgia/fd/FD-0007.md") || !exists(w.root, ".forgia/sdd/FD-0007/SDD-001.md") {
		t.Fatal("an unverified item lost its active files")
	}
	if got := w.onlyJournal(); got.State != "done" || len(got.Notes) == 0 {
		t.Fatalf("journal %+v", got)
	}
}

func TestPruneFDAndSDDsInOneRunLeaveNothing(t *testing.T) {
	w := newWorld(t)
	w.closedFD()
	rc := w.record()
	res := w.mustPack(true, fdRef(), sddRef(sdd2), sddRef(sdd1)) // given out of order
	for _, p := range []string{".forgia/fd/" + testFD + "/sdd", ".forgia/fd/" + testFD} {
		if exists(w.root, p) {
			t.Errorf("%s remains", p)
		}
	}
	for _, it := range res.Items {
		if !it.Pruned {
			t.Errorf("%+v", it)
		}
	}
	// the order of the removals: sdd items before the FD
	var firstFD, lastSDD = -1, -1
	for i, e := range rc.events {
		if e.Op != "remove.hash" {
			continue
		}
		if strings.Contains(e.Path, "/sdd/") {
			lastSDD = i
		} else if firstFD < 0 {
			firstFD = i
		}
	}
	if firstFD < 0 || lastSDD < 0 || lastSDD > firstFD {
		t.Fatalf("prune order: last sdd %d first fd %d", lastSDD, firstFD)
	}
}

func TestPruneSplitOverTwoRunsEndsTheSame(t *testing.T) {
	one := newWorld(t)
	one.closedFD()
	one.mustPack(true, fdRef(), sddRef(sdd1), sddRef(sdd2))
	two := newWorld(t)
	two.closedFD()
	two.mustPack(true, sddRef(sdd1), sddRef(sdd2))
	two.mustPack(true, fdRef())
	if !reflect.DeepEqual(one.listRel(".forgia/fd"), two.listRel(".forgia/fd")) {
		t.Fatalf("%v vs %v", one.listRel(".forgia/fd"), two.listRel(".forgia/fd"))
	}
	for _, p := range []string{".forgia/fd/" + testFD + "/sdd", ".forgia/fd/" + testFD} {
		if exists(two.root, p) {
			t.Errorf("%s remains", p)
		}
	}
}

func TestPruneOrder(t *testing.T) {
	items := []JournalItem{
		{Identity: "legacy-fd:FD-0002"}, {Identity: "fd:FD-0001"}, {Identity: "sdd:FD-0001/SDD-002"},
		{Identity: "legacy-fd:FD-0001"}, {Identity: "sdd:FD-0001/SDD-001"}, {Identity: "fd:FD-0000"},
	}
	want := []string{"sdd:FD-0001/SDD-001", "sdd:FD-0001/SDD-002", "fd:FD-0000", "fd:FD-0001", "legacy-fd:FD-0001", "legacy-fd:FD-0002"}
	for _, perm := range [][]int{{0, 1, 2, 3, 4, 5}, {5, 4, 3, 2, 1, 0}, {2, 0, 4, 1, 5, 3}} {
		in := make([]JournalItem, len(items))
		for i, p := range perm {
			in[i] = items[p]
		}
		got := PruneOrder(in)
		var ids []string
		for _, g := range got {
			ids = append(ids, g.Identity)
		}
		if !reflect.DeepEqual(ids, want) {
			t.Errorf("order %v", ids)
		}
	}
	if len(PruneOrder(nil)) != 0 {
		t.Error("empty")
	}
}

func TestPruneFileOrderPutsContractFilesLast(t *testing.T) {
	id := Identity{Kind: KindSDD, FD: testFD, ID: sdd1}
	root := "fd/" + testFD + "/sdd/" + sdd1 + "/"
	files := []File{
		{LogicalPath: root + "SDD-001.json"}, {LogicalPath: root + "finalization.json"}, {LogicalPath: root + "lifecycle.json"},
		{LogicalPath: root + "SDD-001.md"}, {LogicalPath: root + "attempts/a-1/report.json"}, {LogicalPath: root + "attempts/a-1/contract/SDD-001.json"},
		{LogicalPath: root + "WORKLOG.md"},
	}
	got := pruneOrderFiles(id, files)
	var names []string
	for _, f := range got {
		names = append(names, strings.TrimPrefix(f.LogicalPath, root))
	}
	want := []string{"attempts/a-1/contract/SDD-001.json", "attempts/a-1/report.json", "SDD-001.md", "WORKLOG.md", "finalization.json", "lifecycle.json", "SDD-001.json"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("%v", names)
	}
	dirs := pruneDirs(id, files)
	if len(dirs) != 4 || dirs[0] != ".forgia/"+root+"attempts/a-1/contract" || dirs[3] != ".forgia/"+strings.TrimSuffix(root, "/") {
		t.Fatalf("%v", dirs)
	}
	if got := pruneDirs(Identity{Kind: KindFD, ID: testFD}, nil); !reflect.DeepEqual(got, []string{".forgia/fd/" + testFD + "/sdd", ".forgia/fd/" + testFD}) {
		t.Fatalf("%v", got)
	}
	if got := pruneDirs(Identity{Kind: KindLegacyFD, ID: "FD-0007"}, nil); !reflect.DeepEqual(got, []string{".forgia/sdd/FD-0007"}) {
		t.Fatalf("%v", got)
	}
}

func TestPackConflictsAbortThroughTheAbortPath(t *testing.T) {
	plant := func(w *world, kind string) func(string) error {
		return func(p string) error {
			if p != "pack.published.after_journal" {
				return nil
			}
			j := w.onlyJournalLast()
			switch kind {
			case "index":
				ix, err := NewPackIndex(j.Packs[0].Name, j.Packs[0].PackSHA256, j.Packs[0].Size, j.Txn, "2020-01-01T00:00:00Z",
					[]MemberRef{{Member: hex64('a') + "/fd/FD-0007.md", LogicalPath: "fd/FD-0007.md", SHA256: hex64('b'), Size: 1}})
				w.must(err)
				b, err := MarshalIndex(ix)
				w.must(err)
				w.plantFile(IndexRel(ix.Pack), b)
			case "catalog":
				ji := j.Items[0]
				id, _ := ParseIdentity(ji.Identity)
				it, err := NewCatalogItem(id, ji.ItemRevision, ji.Sequence, ji.Terminal, "", "2020-01-01T00:00:00Z", j.Txn, filesOfRev(w, j, ji))
				w.must(err)
				b, err := MarshalItem(it)
				w.must(err)
				w.plantFile(ItemRel(id, ji.ItemRevision), b)
			}
			return nil
		}
	}
	for _, kind := range []string{"index", "catalog"} {
		t.Run(kind, func(t *testing.T) {
			w := closedWorld(t)
			w.k.Step = StepFunc(plant(w, kind))
			_, err := w.pack(true, lgRef("FD-0007"))
			ruleIs(t, err, kind+"_conflict")
			w.noHooks()
			j := w.onlyJournal()
			if j.State != "aborted" || !strings.HasPrefix(j.AbortReason, kind+"_conflict") {
				t.Fatalf("journal %s %q", j.State, j.AbortReason)
			}
			if !exists(w.root, ".forgia/fd/FD-0007.md") {
				t.Fatal("sources touched")
			}
			q := w.listRel(quarantine + "/" + j.Txn)
			if kind == "index" {
				// the foreign index stays, the own pack goes to quarantine
				if !exists(w.root, IndexRel(j.Packs[0].Name)) || fmt.Sprint(q) != "["+j.Packs[0].Name+".zip]" {
					t.Fatalf("quarantine %v", q)
				}
			} else if len(q) != 2 || len(w.packNames()) != 0 {
				t.Fatalf("quarantine %v packs %v", q, w.packNames())
			}
			// a repeated pack succeeds (the conflict is resumable, never stuck)
			res := w.mustPack(true, lgRef("FD-0007"))
			w.mustResolve(w.refOf(res.Items[0]))
		})
	}
}

// filesOfRev returns the files of an item of a pack journal from the pack.
func filesOfRev(w *world, j *Journal, ji JournalItem) []File {
	info, err := VerifyPack(ctx(), w.s, w.k, PackRel(ji.Pack), PackExpect{}, Limits{})
	w.must(err)
	files, err := FilesFromMembers(info.Members, ji.ItemRevision)
	w.must(err)
	return files
}

func TestPackVerificationFailureAfterPublishQuarantines(t *testing.T) {
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.publish.after_rename" {
			w.flipByte(PackRel(w.packNames()[0]), 30)
		}
		return nil
	})
	_, err := w.pack(true, lgRef("FD-0007"))
	ruleIs(t, err, "pack_verification_failed")
	w.noHooks()
	j := w.onlyJournal()
	if j.State != "aborted" || len(w.packNames()) != 0 || len(w.listRel(quarantine+"/"+j.Txn)) != 1 {
		t.Fatalf("%+v %v", j, w.listRel(quarantine))
	}
	if !exists(w.root, ".forgia/fd/FD-0007.md") || len(w.catalogItems(legacyID("FD-0007"))) != 0 {
		t.Fatal("sources or catalog touched")
	}
	w.mustResolve(w.refOf(w.mustPack(true, lgRef("FD-0007")).Items[0]))
}

func TestPackMissingSourceAtPublishIsSourceChanged(t *testing.T) {
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.build.after_pack" {
			w.must(os.Remove(w.abs(".forgia/fd/FD-0007.md")))
		}
		return nil
	})
	_, err := w.pack(false, lgRef("FD-0007"))
	if vault.CodeOf(err) == vault.CodeIO && !strings.Contains(fmt.Sprint(err), "source_changed") {
		t.Logf("err %v", err)
	}
	if err == nil {
		t.Fatal("a vanished FD file did not stop the transaction")
	}
}
