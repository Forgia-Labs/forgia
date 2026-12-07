package archive

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// treeWithoutLockFile digests the tree ignoring the one empty .archive.lock
// that the first locked run creates (N-A5, stated here on purpose); the file
// must be empty when present.
func treeWithoutLockFile(t *testing.T, w *world) string {
	t.Helper()
	if fi, err := os.Lstat(w.abs(archiveLock)); err == nil && fi.Size() != 0 {
		t.Fatal("the lock file is not empty")
	}
	return treeDigestSkip(t, w.root, archiveLock)
}

func TestVerifyCleanShallowAndDeep(t *testing.T) {
	w, res := archivedWorld(t, Limits{MaxMembers: 20}, true)
	if _, err := mkRelease(t, w, "r-v", "s", riOf(res.Items[0])...); err != nil {
		t.Fatal(err)
	}
	before := treeWithoutLockFile(t, w)
	for _, deep := range []bool{false, true} {
		rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: deep})
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Verified || len(rep.Issues) != 0 {
			t.Fatalf("deep=%v: %+v", deep, rep.Issues)
		}
		if rep.Counts.Packs != len(res.Packs) || rep.Counts.Indexes != len(res.Packs) || rep.Counts.Items != 4 || rep.Counts.Releases != 1 ||
			rep.Counts.JournalsUnfinished != 0 || rep.Counts.Quarantined != 0 || rep.Counts.Retired != 0 {
			t.Errorf("counts %+v", rep.Counts)
		}
		v := VerifyView(rep)
		if v["verified"] != true || v["counts"].(map[string]any)["items"] != 4 || len(v["issues"].([]map[string]any)) != 0 {
			t.Errorf("view %v", v)
		}
	}
	if treeWithoutLockFile(t, w) != before {
		t.Error("Verify wrote")
	}
}

func TestVerifyAbsentArchiveIsCleanAndCreatesNothing(t *testing.T) {
	w := newWorld(t)
	w.closedFD()
	before := w.tree()
	rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true})
	if err != nil || !rep.Verified || len(rep.Issues) != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if w.tree() != before || exists(w.root, archiveDir) {
		t.Error("an absent archive must stay absent")
	}
}

func TestVerifyFirstRunCreatesOnlyTheEmptyLockFile(t *testing.T) {
	w := newWorld(t)
	w.must(w.lock(func(tx *vault.Tx) error { return tx.Mkdir(ctx(), archiveDir) }))
	if exists(w.root, archiveLock) {
		t.Fatal("the lock file exists before the first run")
	}
	before := w.tree()
	if _, err := Verify(ctx(), w.s, w.k, VerifyRequest{}); err != nil {
		t.Fatal(err)
	}
	if !exists(w.root, archiveLock) || len(readFile(t, w.root, archiveLock)) != 0 {
		t.Error("the empty lock file was not created")
	}
	if treeWithoutLockFile(t, w) != treeDigestSkip(t, w.root, archiveLock) || w.tree() == before {
		t.Error("exactly the lock file must be new")
	}
}

type verifyCase struct {
	name     string
	setup    func(t *testing.T, w *world, res archiveResult)
	rules    []string
	severity string
	deepOnly bool
	count    func(c VerifyCounts) bool
}

func TestVerifyReportsEveryRule(t *testing.T) {
	cases := []verifyCase{
		{name: "unfinished journal", setup: func(t *testing.T, w *world, res archiveResult) {
			b, err := MarshalJournal(sampleJournal("pack"))
			w.must(err)
			writeFile(t, w.root, JournalRel(txn1), b)
		}, rules: []string{"journal_unfinished"}, severity: "error", count: func(c VerifyCounts) bool { return c.JournalsUnfinished == 1 }},
		{name: "finished journals are fine", setup: func(t *testing.T, w *world, res archiveResult) {
			j := sampleJournal("pack")
			j.State = "done"
			j.Transitions = append(j.Transitions, JournalTransition{"done", tm})
			b, err := MarshalJournal(j)
			w.must(err)
			writeFile(t, w.root, JournalRel(txn1), b)
		}, count: func(c VerifyCounts) bool { return c.JournalsUnfinished == 0 }},
		{name: "corrupt journal", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, JournalRel(txn1), []byte("{bad"))
		}, rules: []string{"json_invalid"}, severity: "error"},
		{name: "pack without index", setup: func(t *testing.T, w *world, res archiveResult) {
			plantPackFile(t, w, "pack-20261205-0000ffff", readFile(t, w.root, PackRel(res.Packs[0])))
		}, rules: []string{"pack_without_index"}, severity: "error"},
		{name: "index without pack", setup: func(t *testing.T, w *world, res archiveResult) {
			w.must(os.Remove(w.abs(PackRel(res.Packs[0]))))
		}, rules: []string{"index_without_pack", "item_unresolved"}, severity: "error"},
		{name: "pack size differs", setup: func(t *testing.T, w *world, res archiveResult) {
			w.must(os.WriteFile(w.abs(PackRel(res.Packs[0])), append(readFile(t, w.root, PackRel(res.Packs[0])), 0), 0o644))
		}, rules: []string{"pack_mismatch"}, severity: "error"},
		{name: "pack digest differs (deep)", deepOnly: true, setup: func(t *testing.T, w *world, res archiveResult) {
			w.flipByte(PackRel(res.Packs[0]), 50)
		}, rules: []string{"pack_mismatch"}, severity: "error"},
		{name: "member does not decode (deep)", deepOnly: true, setup: func(t *testing.T, w *world, res archiveResult) {
			w.flipByte(PackRel(res.Packs[0]), int(dataOffset(w, res.Packs[0], 4))+1)
			data := readFile(t, w.root, PackRel(res.Packs[0]))
			tamperIndex(t, w, res.Packs[0], func(d map[string]any) { d["pack_sha256"] = sha(data) })
		}, rules: []string{"member_mismatch"}, severity: "error"},
		{name: "catalog item unresolvable", setup: func(t *testing.T, w *world, res archiveResult) {
			w.must(os.Remove(w.abs(PackRel(res.Packs[0]))))
			w.must(os.Remove(w.abs(IndexRel(res.Packs[0]))))
		}, rules: []string{"item_unresolved"}, severity: "error"},
		{name: "catalog corrupt", setup: func(t *testing.T, w *world, res archiveResult) {
			rawItem(t, w, ItemRel(idSDD, hex64('7')), func(d map[string]any) { delete(d, "files") })
		}, rules: []string{"catalog_corrupt"}, severity: "error"},
		{name: "duplicate catalog sequence", setup: func(t *testing.T, w *world, res archiveResult) {
			plantItem(t, w, synth(t, idLeg, 1, "closed", 'a'))
			plantItem(t, w, synth(t, idLeg, 1, "rejected", 'b'))
			plantItem(t, w, synth(t, idLeg, 1, "abandoned", 'c'))
		}, rules: []string{"catalog_corrupt"}, severity: "error"},
		{name: "release item unresolvable", setup: func(t *testing.T, w *world, res archiveResult) {
			if _, err := mkRelease(t, w, "r-u", "s", riOf(res.Items[0])...); err != nil {
				t.Fatal(err)
			}
			w.must(os.Remove(w.abs(ItemRel(Identity{Kind: KindSDD, FD: testFD, ID: sdd1}, res.Items[0].ItemRevision))))
		}, rules: []string{"release_item_unresolved"}, severity: "error"},
		{name: "release corrupt", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, releaseRel("r-bad"), []byte("{"))
		}, rules: []string{"release_corrupt"}, severity: "error"},
		{name: "release view stale", setup: func(t *testing.T, w *world, res archiveResult) {
			if _, err := mkRelease(t, w, "r-s", "s", riOf(res.Items[0])...); err != nil {
				t.Fatal(err)
			}
			writeFile(t, w.root, releaseViewRel("r-s"), []byte("stale\n"))
		}, rules: []string{"release_view_stale"}, severity: "warning"},
		{name: "release view without index", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, releaseViewRel("orphan"), []byte("x\n"))
		}, rules: []string{"unexpected_entry"}, severity: "warning"},
		{name: "temp leftover in packs", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, packsDir+"/.tmp-0123456789abcdef", []byte("x"))
		}, rules: []string{"temp_leftover"}, severity: "warning"},
		{name: "temp leftover in the catalog", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, catalogDir+"/fd/"+testFD+"/.tmp-0123456789abcdef", []byte("x"))
		}, rules: []string{"temp_leftover"}, severity: "warning"},
		{name: "temp leftover in journal and releases", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, journalDir+"/.tmp-0123456789abcdef", []byte("x"))
			writeFile(t, w.root, releasesDir+"/.tmp-0123456789abcdef", []byte("x"))
		}, rules: []string{"temp_leftover"}, severity: "warning"},
		{name: "unexpected entries", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, archiveDir+"/stray.txt", []byte("x"))
			writeFile(t, w.root, packsDir+"/readme.txt", []byte("x"))
			writeFile(t, w.root, catalogDir+"/fd/stray.txt", []byte("x"))
			writeFile(t, w.root, catalogDir+"/sdd/FD-3fa2/SDD-001/notes.txt", []byte("x"))
			writeFile(t, w.root, journalDir+"/notes.txt", []byte("x"))
			writeFile(t, w.root, releasesDir+"/notes.txt", []byte("x"))
		}, rules: []string{"unexpected_entry"}, severity: "warning"},
		{name: "tmp orphan", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, tmpDir+"/"+txn1+"/pack.zip", []byte("x"))
		}, rules: []string{"tmp_orphan"}, severity: "error"},
		{name: "tmp of an unfinished journal is not an orphan", setup: func(t *testing.T, w *world, res archiveResult) {
			b, err := MarshalJournal(sampleJournal("pack"))
			w.must(err)
			writeFile(t, w.root, JournalRel(txn1), b)
			writeFile(t, w.root, tmpDir+"/"+txn1+"/pack.zip", []byte("x"))
		}, rules: []string{"journal_unfinished"}, severity: "error"},
		{name: "quarantine and retired are counted", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, quarantine+"/tx-a/x.zip", []byte("x"))
			writeFile(t, w.root, retiredDir+"/tx-b/y.zip", []byte("y"))
			writeFile(t, w.root, retiredDir+"/tx-c/z.zip", []byte("z"))
		}, count: func(c VerifyCounts) bool { return c.Quarantined == 1 && c.Retired == 2 }},
		{name: "invalid index", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, IndexRel(res.Packs[0]), []byte("{broken"))
		}, rules: []string{"index_invalid"}, severity: "error"},
		{name: "index named after no pack", setup: func(t *testing.T, w *world, res archiveResult) {
			writeFile(t, w.root, packsDir+"/pack-1.index.json", []byte("{}"))
		}, rules: []string{"unexpected_entry"}, severity: "warning"},
	}
	for _, c := range cases {
		c := c
		modes := []bool{false, true}
		if c.deepOnly {
			modes = []bool{true}
		}
		for _, deep := range modes {
			deep := deep
			name := c.name
			if deep {
				name += "/deep"
			}
			t.Run(name, func(t *testing.T) {
				w, res := archivedWorld(t, Limits{}, true)
				c.setup(t, w, res)
				before := treeWithoutLockFile(t, w)
				rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: deep})
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range c.rules {
					found := false
					for _, is := range rep.Issues {
						if is.Rule == r {
							found = true
							if c.severity != "" && is.Severity != c.severity && len(c.rules) == 1 {
								t.Errorf("%s has severity %s, want %s", r, is.Severity, c.severity)
							}
						}
					}
					if !found {
						t.Errorf("rule %s missing: %+v", r, rep.Issues)
					}
				}
				wantVerified := true
				for _, is := range rep.Issues {
					if is.Severity == contract.SeverityError {
						wantVerified = false
					}
				}
				if rep.Verified != wantVerified {
					t.Errorf("verified=%v with %+v", rep.Verified, rep.Issues)
				}
				if c.count != nil && !c.count(rep.Counts) {
					t.Errorf("counts %+v", rep.Counts)
				}
				if treeWithoutLockFile(t, w) != before {
					t.Error("Verify wrote")
				}
			})
		}
	}
	// the member mismatch is a deep-only finding
	w, res := archivedWorld(t, Limits{}, true)
	w.flipByte(PackRel(res.Packs[0]), int(dataOffset(w, res.Packs[0], 4))+1)
	data := readFile(t, w.root, PackRel(res.Packs[0]))
	tamperIndex(t, w, res.Packs[0], func(d map[string]any) { d["pack_sha256"] = sha(data) })
	rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{})
	if err != nil || !rep.Verified {
		t.Errorf("shallow verify must not read members: %v %+v", err, rep)
	}
}

func TestVerifyUnlockedPlatformPath(t *testing.T) {
	w, _ := archivedWorld(t, Limits{}, true)
	rep, err := verify(ctx(), w.s, w.k, VerifyRequest{}, false)
	if err != nil || !rep.Verified {
		t.Fatalf("%+v %v", rep, err)
	}
	found := false
	for _, is := range rep.Issues {
		found = found || (is.Rule == "verify_unlocked" && is.Severity == "info")
	}
	if !found {
		t.Errorf("no verify_unlocked info: %+v", rep.Issues)
	}
	if _, err := Verify(ctx(), w.s, Kit{}, VerifyRequest{}); err == nil {
		t.Error("a kit without schemas accepted")
	}
	k := w.k
	k.Limits.MaxMembers = 5000
	if _, err := Verify(ctx(), w.s, k, VerifyRequest{}); err == nil {
		t.Error("a raised limit accepted")
	}
	// a cancelled context stops the run
	cctx, cancel := context.WithCancel(ctx())
	cancel()
	if _, err := Verify(cctx, w.s, w.k, VerifyRequest{}); err == nil {
		t.Error("a cancelled context accepted")
	}
}

// ---- Verify takes the archive lock (decision 16) ----

func TestVerifyWaitsForTheArchiveLockAndConflictsAtTheDeadline(t *testing.T) {
	w, _ := archivedWorld(t, Limits{}, true)
	hold, started, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	s2, err := vault.OpenStore(w.root)
	w.must(err)
	defer s2.Close()
	go func() {
		done <- WithArchive(ctx(), s2, w.k, func(ctx context.Context) error {
			close(started)
			<-hold
			return nil
		})
	}()
	<-started
	short, cancel := context.WithTimeout(ctx(), 50*time.Millisecond)
	defer cancel()
	_, err = Verify(short, w.s, w.k, VerifyRequest{})
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("want conflict, got %v", err)
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{}); err != nil || !rep.Verified {
		t.Errorf("after the release: %+v %v", rep, err)
	}
}

const verifyHelperEnv = "FORGIA_ARCHIVE_VERIFY_HELPER"

// The helper child holds the archive lock with a pack in tmp/ and removes it
// before it releases the lock, as a finishing transaction does.
func TestHelperProcessHoldsArchive(t *testing.T) {
	if os.Getenv(verifyHelperEnv) != "1" {
		t.Skip("helper child")
	}
	root, locked, release := os.Getenv("HELPER_ROOT"), os.Getenv("HELPER_LOCKED"), os.Getenv("HELPER_RELEASE")
	s, err := vault.OpenStore(root)
	if err != nil {
		os.Exit(3)
	}
	k := Kit{Schemas: testSchemas(t)}
	err = WithArchive(ctx(), s, k, func(ctx context.Context) error {
		tmp := filepath.Join(root, filepath.FromSlash(tmpDir), "tx-20261207T000000Z-aaaaaaaa")
		if err := os.MkdirAll(tmp, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, "p.zip"), []byte("partial"), 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(locked, []byte("1"), 0o600); err != nil {
			return err
		}
		for {
			if _, err := os.Stat(release); err == nil {
				break
			}
			runtime.Gosched()
		}
		return os.RemoveAll(tmp)
	})
	if err != nil {
		os.Exit(4)
	}
}

func TestVerifyNeverReportsTheTransientStateOfARunningTransaction(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a process")
	}
	w, _ := archivedWorld(t, Limits{}, true)
	dir := t.TempDir()
	locked, release := filepath.Join(dir, "locked"), filepath.Join(dir, "release")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcessHoldsArchive$")
	cmd.Env = append(os.Environ(), verifyHelperEnv+"=1", "HELPER_ROOT="+w.root, "HELPER_LOCKED="+locked, "HELPER_RELEASE="+release)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	w.must(cmd.Start())
	for {
		if _, err := os.Stat(locked); err == nil {
			break
		}
		runtime.Gosched()
	}
	if !exists(w.root, tmpDir+"/tx-20261207T000000Z-aaaaaaaa/p.zip") {
		t.Fatal("the transaction state is not on disk")
	}
	short, cancel := context.WithTimeout(ctx(), 50*time.Millisecond)
	_, err := Verify(short, w.s, w.k, VerifyRequest{})
	cancel()
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("a Verify during the transaction must wait or conflict: %v", err)
	}
	// a Verify that starts now waits for the lock; the transaction finishes and releases it
	type result struct {
		rep *VerifyReport
		err error
	}
	ch := make(chan result, 1)
	go func() {
		rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{})
		ch <- result{rep, err}
	}()
	w.must(os.WriteFile(release, []byte("1"), 0o600))
	r := <-ch
	if r.err != nil {
		t.Fatal(r.err)
	}
	if hasRule(r.rep.Issues, "tmp_orphan") || !r.rep.Verified {
		t.Errorf("the finished run reports a transient state: %+v", r.rep.Issues)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child: %v\n%s", err, out.String())
	}
}

func TestSortedVerifyIssuesAreDeterministic(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	writeFile(t, w.root, packsDir+"/.tmp-0123456789abcdef", []byte("x"))
	writeFile(t, w.root, archiveDir+"/stray.txt", []byte("x"))
	w.must(os.Remove(w.abs(PackRel(res.Packs[0]))))
	a, err := Verify(ctx(), w.s, w.k, VerifyRequest{})
	w.must(err)
	b, err := Verify(ctx(), w.s, w.k, VerifyRequest{})
	w.must(err)
	if len(a.Issues) < 3 || len(a.Issues) != len(b.Issues) {
		t.Fatalf("%d / %d issues", len(a.Issues), len(b.Issues))
	}
	for i := range a.Issues {
		if a.Issues[i] != b.Issues[i] {
			t.Errorf("issue %d differs", i)
		}
		if i > 0 && a.Issues[i-1].Path > a.Issues[i].Path {
			t.Errorf("not sorted by path at %d", i)
		}
	}
	_ = strings.Contains
}
