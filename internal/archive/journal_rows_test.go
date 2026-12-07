package archive

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// rowWorld is a world with the closed legacy FD-0007 (three files) active.
func rowWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.legacyFD("FD-0007", "closed", "done", "cancelled")
	return w
}

func (w *world) wantRow(rep *RecoverReport, from, to, row string) {
	w.t.Helper()
	if len(rep.Journals) != 1 {
		w.t.Fatalf("report %+v", rep.Journals)
	}
	j := rep.Journals[0]
	found := false
	for _, a := range j.Actions {
		if a == row {
			found = true
		}
	}
	if j.From != from || j.To != to || !found {
		w.t.Fatalf("journal report %+v, want %s -> %s with %s", j, from, to, row)
	}
}

func (w *world) wantRolledForward(ref string, sourcesActive bool) {
	w.t.Helper()
	if st := w.journalStates(); st[len(st)-1] != "done" {
		w.t.Fatalf("states %v", st)
	}
	w.mustResolve(ref)
	w.assertClean()
	w.verifyClean(true)
	if got := exists(w.root, ".forgia/fd/FD-0007.md"); got != sourcesActive {
		w.t.Fatalf("sources active=%v, want %v", got, sourcesActive)
	}
}

func (w *world) wantAborted(sourcesIntact bool) {
	w.t.Helper()
	if st := w.journalStates(); st[len(st)-1] != "aborted" {
		w.t.Fatalf("states %v", st)
	}
	w.assertClean()
	if sourcesIntact && (!exists(w.root, ".forgia/fd/FD-0007.md") || !exists(w.root, ".forgia/sdd/FD-0007/SDD-002.md")) {
		w.t.Fatal("an abort lost an active source")
	}
}

func TestJournalRowJP1PlannedIsAborted(t *testing.T) {
	for _, point := range []string{"pack.plan.after_journal", "pack.build.after_pack"} {
		t.Run(point, func(t *testing.T) {
			w := rowWorld(t)
			w.crashedAt(point, 1, true, lgRef("FD-0007"))
			if point == "pack.build.after_pack" {
				w.plantFile(tmpDir+"/"+w.onlyJournalLast().Txn+"/.tmp-0123456789abcdef", []byte("t"))
			}
			ref := w.itemRef(0)
			rep := w.mustRecover()
			w.wantRow(rep, "planned", "aborted", "J-P1")
			w.wantAborted(true)
			if j := w.onlyJournal(); j.AbortReason != "recovered from planned" {
				t.Fatalf("reason %q", j.AbortReason)
			}
			if w.resolves(ref) == nil {
				t.Fatal("an aborted pack resolves")
			}
			res := w.mustPack(true, lgRef("FD-0007"))
			w.mustResolve(w.refOf(res.Items[0]))
		})
	}
}

func TestJournalRowJP2BuiltWithPacksInTmpRollsForward(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.built.after_journal", 1, false, lgRef("FD-0007"))
	if len(w.packNames()) != 0 || len(w.listRel(tmpDir)) != 1 {
		t.Fatalf("setup: packs %v tmp %v", w.packNames(), w.listRel(tmpDir))
	}
	ref := w.itemRef(0)
	rep := w.mustRecover()
	w.wantRow(rep, "built", "done", "J-P2")
	w.wantRolledForward(ref, true)
}

func TestJournalRowJP2FailuresAbort(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		damage       func(w *world)
	}{
		{"source changed", "source_changed", func(w *world) {
			w.plantFile(".forgia/sdd/FD-0007/SDD-001.md", []byte("edited\n"))
		}},
		{"tmp pack damaged", "pack_verification_failed", func(w *world) {
			w.flipByte(tmpDir+"/"+w.onlyJournalLast().Txn+"/"+w.onlyJournalLast().Packs[0].Name+".zip", 30)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := rowWorld(t)
			w.crashedAt("pack.built.after_journal", 1, true, lgRef("FD-0007"))
			tc.damage(w)
			rep := w.mustRecover()
			w.wantRow(rep, "built", "aborted", "J-P2")
			if r := w.onlyJournal().AbortReason; !strings.HasPrefix(r, tc.reason) {
				t.Fatalf("reason %q", r)
			}
			if !exists(w.root, ".forgia/fd/FD-0007.md") || len(w.packNames()) != 0 {
				t.Fatal("an abort touched sources or published")
			}
			w.assertClean()
		})
	}
}

func TestJournalRowJP3BuiltWithPacksInPacks(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.publish.after_rename", 1, false, lgRef("FD-0007"))
	if len(w.packNames()) != 1 || len(w.indexNames()) != 0 {
		t.Fatalf("setup: %v %v", w.packNames(), w.indexNames())
	}
	ref := w.itemRef(0)
	rep := w.mustRecover()
	w.wantRow(rep, "built", "done", "J-P3")
	w.wantRolledForward(ref, true)
}

func twoPackWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.legacyFD("FD-0001", "closed")
	w.legacyFD("FD-0002", "closed")
	w.k.Limits = Limits{MaxMembers: 1}
	return w
}

func TestJournalRowJP3bMixedLocations(t *testing.T) {
	w := twoPackWorld(t)
	w.crashedAt("pack.publish.after_rename", 1, true, lgRef("FD-0001"), lgRef("FD-0002"))
	if len(w.packNames()) != 1 || len(w.listRel(tmpDir)) != 1 {
		t.Fatalf("setup: packs %v tmp %v", w.packNames(), w.listRel(tmpDir))
	}
	rep := w.mustRecover()
	w.wantRow(rep, "built", "done", "J-P3b")
	w.mustResolve(w.itemRef(0))
	w.mustResolve(w.itemRef(1))
	if exists(w.root, ".forgia/fd/FD-0001.md") || exists(w.root, ".forgia/fd/FD-0002.md") {
		t.Fatal("prune did not complete")
	}
	w.assertClean()
	w.verifyClean(true)
}

func TestJournalRowJP3bAnyFailureAbortsAll(t *testing.T) {
	w := twoPackWorld(t)
	w.crashedAt("pack.publish.after_rename", 1, false, lgRef("FD-0001"), lgRef("FD-0002"))
	j := w.onlyJournalLast()
	w.flipByte(tmpDir+"/"+j.Txn+"/"+j.Packs[1].Name+".zip", 30) // the pack still in tmp
	rep := w.mustRecover()
	if rep.Journals[0].To != "aborted" || len(w.packNames()) != 0 || len(w.listRel(quarantine+"/"+j.Txn)) != 1 {
		t.Fatalf("%+v packs %v quarantine %v", rep.Journals, w.packNames(), w.listRel(quarantine))
	}
	w.assertClean()
}

func TestJournalRowJP4PackInPacksFailsVerification(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.publish.after_rename", 1, true, lgRef("FD-0007"))
	j := w.onlyJournalLast()
	w.flipByte(PackRel(j.Packs[0].Name), 30)
	rep := w.mustRecover()
	w.wantRow(rep, "built", "aborted", "J-P4")
	if len(w.packNames()) != 0 || !exists(w.root, quarantine+"/"+j.Txn+"/"+j.Packs[0].Name+".zip") {
		t.Fatalf("packs %v quarantine %v", w.packNames(), w.listRel(quarantine))
	}
	w.wantAborted(true)
	w.mustResolve(w.refOf(w.mustPack(true, lgRef("FD-0007")).Items[0]))
}

func TestJournalRowJP5PackInNeitherPlace(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.built.after_journal", 1, true, lgRef("FD-0007"))
	j := w.onlyJournalLast()
	w.must(os.Remove(w.abs(tmpPackRel(j.Txn, j.Packs[0].Name))))
	rep := w.mustRecover()
	w.wantRow(rep, "built", "aborted", "J-P5")
	if r := w.onlyJournal().AbortReason; !strings.HasPrefix(r, "pack_missing") {
		t.Fatalf("reason %q", r)
	}
	w.wantAborted(true)
}

func TestJournalRowJP8PublishedWithoutIndex(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.published.after_journal", 1, true, lgRef("FD-0007"))
	if len(w.indexNames()) != 0 || len(w.catalogItems(legacyID("FD-0007"))) != 0 {
		t.Fatal("setup")
	}
	ref := w.itemRef(0)
	rep := w.mustRecover()
	w.wantRow(rep, "published", "done", "J-P8")
	w.wantRolledForward(ref, false)
}

func TestJournalRowJP9PartialCommit(t *testing.T) {
	for _, point := range []string{"pack.commit.after_index", "pack.commit.after_item"} {
		t.Run(point, func(t *testing.T) {
			w := rowWorld(t)
			w.crashedAt(point, 1, false, lgRef("FD-0007"))
			ref := w.itemRef(0)
			rep := w.mustRecover()
			w.wantRow(rep, "published", "done", "J-P9")
			w.wantRolledForward(ref, true)
		})
	}
}

// B5: after a crash at every pack.commit.after_item the recovered bytes of the
// catalog and the indexes equal an uninterrupted run's.
func TestJournalCatalogByteIdentityAfterCrashAtEveryItem(t *testing.T) {
	build := func() *world {
		w := newWorld(t)
		for _, id := range []string{"FD-0001", "FD-0002", "FD-0003"} {
			w.legacyFD(id, "closed", "done")
		}
		return w
	}
	ids := []string{lgRef("FD-0001"), lgRef("FD-0002"), lgRef("FD-0003")}
	ref := build()
	ref.mustPack(false, ids...)
	want := ref.catalogBytes()
	if len(want) != 4 {
		t.Fatalf("%d files", len(want))
	}
	for n := 1; n <= 3; n++ {
		t.Run(fmt.Sprint("crash after item ", n), func(t *testing.T) {
			w := build()
			w.crashedAt("pack.commit.after_item", n, false, ids...)
			w.mustRecover()
			if got := w.catalogBytes(); !reflect.DeepEqual(got, want) {
				t.Fatalf("recovered bytes differ from the uninterrupted run:\n%v\n%v", keys(got), keys(want))
			}
			w.verifyClean(true)
		})
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestJournalRowJP9cConflictsAbortAndAreResumable(t *testing.T) {
	for _, kind := range []string{"index", "catalog", "revision"} {
		t.Run(kind, func(t *testing.T) {
			w := rowWorld(t)
			w.crashedAt("pack.published.after_journal", 1, true, lgRef("FD-0007"))
			j := w.onlyJournalLast()
			var foreign string
			switch kind {
			case "index":
				ix, err := NewPackIndex(j.Packs[0].Name, j.Packs[0].PackSHA256, j.Packs[0].Size, j.Txn, "2020-01-01T00:00:00Z",
					[]MemberRef{{Member: hex64('a') + "/fd/FD-0007.md", LogicalPath: "fd/FD-0007.md", SHA256: hex64('b'), Size: 1}})
				w.must(err)
				b, err := MarshalIndex(ix)
				w.must(err)
				foreign = IndexRel(ix.Pack)
				w.plantFile(foreign, b)
			case "catalog":
				ji := j.Items[0]
				id, _ := ParseIdentity(ji.Identity)
				it, err := NewCatalogItem(id, ji.ItemRevision, ji.Sequence, ji.Terminal, "", "2020-01-01T00:00:00Z", j.Txn, filesOfRev(w, j, ji))
				w.must(err)
				b, err := MarshalItem(it)
				w.must(err)
				foreign = ItemRel(id, ji.ItemRevision)
				w.plantFile(foreign, b)
			case "revision":
				// the journaled revision is not the manifest of the members
				bad := cloneJournal(*j)
				bad.Items[0].ItemRevision = hex64('c')
				bad.UpdatedAt = j.UpdatedAt
				b, err := MarshalJournal(bad)
				w.must(err)
				w.plantFileOver(JournalRel(j.Txn), b)
			}
			var before []byte
			if foreign != "" {
				before = readFile(t, w.root, foreign)
			}
			rep := w.mustRecover()
			w.wantRow(rep, "published", "aborted", "J-P9c")
			if foreign != "" {
				// untouched by the journal recovery; the sweep may then quarantine an index
				// whose pack is gone (J-O2), with the same bytes
				kept := foreign
				if !exists(w.root, kept) {
					found := ""
					for _, o := range rep.Orphans {
						if o.Action == "index_without_pack" && o.Path == foreign {
							found = o.To
						}
					}
					if found == "" {
						t.Fatalf("the foreign file vanished without a report: %+v", rep.Orphans)
					}
					kept = found
				}
				if string(readFile(t, w.root, kept)) != string(before) {
					t.Fatal("the foreign file was touched")
				}
			}
			if len(w.listRel(quarantine+"/"+j.Txn)) == 0 {
				t.Fatalf("own files are not in quarantine: %v", w.listRel(quarantine))
			}
			if !exists(w.root, ".forgia/fd/FD-0007.md") {
				t.Fatal("sources touched")
			}
			// a repeated pack then succeeds, and a second recover is a no-op
			if kind != "revision" {
				res := w.mustPack(true, lgRef("FD-0007"))
				w.mustResolve(w.refOf(res.Items[0]))
			}
			rep2 := w.mustRecover()
			if len(rep2.Journals) != 0 {
				t.Fatalf("second recover %+v", rep2.Journals)
			}
		})
	}
}

func TestJournalRowJP14ReverificationFailsAfterPublish(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.published.after_journal", 1, true, lgRef("FD-0007"))
	j := w.onlyJournalLast()
	w.flipByte(PackRel(j.Packs[0].Name), 30)
	rep := w.mustRecover()
	w.wantRow(rep, "published", "aborted", "J-P14")
	if len(w.packNames()) != 0 || len(w.indexNames()) != 0 {
		t.Fatalf("packs %v", w.packNames())
	}
	w.wantAborted(true)
	res := w.mustPack(true, lgRef("FD-0007"))
	w.mustResolve(w.refOf(res.Items[0]))
}

func TestJournalRowJP10CommittedWithoutPrune(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.committed.after_journal", 1, false, lgRef("FD-0007"))
	ref := w.itemRef(0)
	rep := w.mustRecover()
	w.wantRow(rep, "committed", "done", "J-P10")
	w.wantRolledForward(ref, true)
}

func TestJournalRowJP11CommittedWithPruneCompletes(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.committed.after_journal", 1, true, lgRef("FD-0007"))
	ref := w.itemRef(0)
	rep := w.mustRecover()
	w.wantRow(rep, "committed", "done", "J-P11")
	w.wantRolledForward(ref, false)
	if exists(w.root, ".forgia/sdd/FD-0007") {
		t.Fatal("the SDD folder remains")
	}
}

// J-P11 with the order of decision 3: a crash after the first SDD file removal
// and after the FD's first removal converge to the uninterrupted tree.
func TestJournalRowJP11PruneOrderConverges(t *testing.T) {
	build := func() *world {
		w := newWorld(t)
		w.closedFD()
		return w
	}
	ids := []string{fdRef(), sddRef(sdd1), sddRef(sdd2)}
	ref := build()
	ref.mustPack(true, ids...)
	want := ref.listRel(".forgia")
	total := 0
	{
		w := build()
		rc := w.record()
		w.mustPack(true, ids...)
		for _, p := range rc.points {
			if p == "pack.prune.after_file" || p == "pack.prune.after_dir" {
				total++
			}
		}
	}
	if total < 10 {
		t.Fatalf("only %d prune points", total)
	}
	for _, n := range []int{1, total / 2, total - 1, total} {
		for _, point := range []string{"pack.prune.after_file", "pack.prune.after_dir"} {
			w := build()
			count := 0
			w.k.Step = StepFunc(func(p string) error {
				if p == point {
					count++
					if count == n {
						return errCrash
					}
				}
				return nil
			})
			_, err := w.pack(true, ids...)
			w.noHooks()
			if err == nil {
				continue // fewer than n points of this kind
			}
			w.mustRecover()
			if got := w.listRel(".forgia"); !reflect.DeepEqual(got, want) {
				t.Fatalf("crash %s #%d: tree differs:\n%v\n%v", point, n, got, want)
			}
			w.assertClean()
		}
	}
}

func TestJournalRowJP13TerminalJournalsNeedNothing(t *testing.T) {
	w := rowWorld(t)
	w.mustPack(false, lgRef("FD-0007"))
	tree := w.tree()
	rep := w.mustRecover()
	if len(rep.Journals) != 0 || len(rep.Orphans) != 0 || w.tree() != tree {
		t.Fatalf("%+v", rep)
	}
}

func TestIllegalJournalTransitionsAreRefused(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.plan.after_journal", 1, true, lgRef("FD-0007"))
	r := w.runFor(modeRun)
	states := []string{"planned", "built", "published", "committed", "retiring", "done", "aborted"}
	n := 0
	for _, kind := range []string{"pack", "repack"} {
		for _, from := range states {
			for _, to := range states {
				if transitionAllowed(kind, from, to) {
					continue
				}
				rr := *r
				rr.j = cloneJournal(r.j)
				rr.j.Kind, rr.j.State = kind, from
				err := w.lock(func(tx *vault.Tx) error { return rr.replaceIn(ctx(), tx, to, nil) })
				ruleIs(t, err, "journal_state")
				n++
			}
		}
	}
	if n != 2*49-14 || w.onlyJournal().State != "planned" {
		t.Fatalf("%d illegal transitions checked, journal %s", n, w.onlyJournal().State)
	}
}
