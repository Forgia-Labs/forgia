package archive

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// assertTxnTrace applies the trace rules of the transactions on top of 005A's:
// no archive content hash or open under the vault lock, and remove.hash of a
// path in tmp/<txn>/ only inside abort.tmp_clean or recover.tmp_clean.
func assertTxnTrace(t *testing.T, events []Event) (tmpRemoves int) {
	t.Helper()
	assertLockDiscipline(t, events)
	for i, e := range events {
		if e.Op == "remove.hash" && strings.HasPrefix(e.Path, tmpDir+"/") {
			tmpRemoves++
			if e.Name != "abort.tmp_clean" && e.Name != "recover.tmp_clean" {
				t.Errorf("event %d: remove.hash of an own tmp file at %s", i, e.Name)
			}
		}
		if e.Op == "remove.hash" && underArchiveContent(e.Path) && !strings.HasPrefix(e.Path, tmpDir+"/") {
			t.Errorf("event %d: remove.hash of archive content %s", i, e.Path)
		}
	}
	return tmpRemoves
}

func TestPackTraceHappyRunsHaveNoOwnTmpRemoval(t *testing.T) {
	total := 0
	for i := 0; i < 20; i++ {
		w := newWorld(t)
		id := fmt.Sprintf("FD-%04d", i+1)
		w.legacyFD(id, "closed", "done")
		rc := w.record()
		w.mustPack(i%2 == 0, lgRef(id))
		total += assertTxnTrace(t, rc.events)
		for _, e := range rc.events {
			if e.Op == "vault.begin" && e.Name == "" {
				t.Fatalf("unlabelled vault lock")
			}
		}
	}
	if total != 0 {
		t.Fatalf("%d own tmp removals on the happy path", total)
	}
}

func TestPackTraceAbortHashesOnlyInsideTmpClean(t *testing.T) {
	w := closedWorld(t)
	rc := w.record()
	w.k.Step = StepFunc(func(p string) error {
		_ = rc.Step(p)
		if p == "pack.build.after_pack" {
			w.plantFile(".forgia/fd/FD-0007.md", append(legacyMD("FD-0007", "Legacy FD-0007", "closed"), []byte("x\n")...))
		}
		return nil
	})
	_, err := w.pack(true, lgRef("FD-0007"))
	ruleIs(t, err, "source_changed")
	if n := assertTxnTrace(t, rc.events); n != 1 {
		t.Fatalf("own tmp removals: %d", n)
	}
	var labels []string
	for _, e := range rc.events {
		if e.Op == "vault.begin" && strings.HasPrefix(e.Name, "abort.") {
			labels = append(labels, e.Name)
		}
	}
	if fmt.Sprint(labels) != "[abort.tmp_clean abort.tmp_clean abort.journal]" {
		t.Fatalf("abort labels %v", labels)
	}
}

type probeObs struct{ vaultErr, archiveErr error }

// packPoints is the table of section 3 (pack part): is the vault lock held?
var packPoints = map[string]bool{
	"pack.plan.after_journal":      false,
	"pack.build.after_pack":        false,
	"pack.built.after_journal":     false,
	"pack.publish.after_rename":    true,
	"pack.publish.after_verify":    false,
	"pack.published.after_journal": false,
	"pack.commit.after_index":      true,
	"pack.commit.after_item":       true,
	"pack.committed.after_journal": false,
	"pack.prune.after_file":        true,
	"pack.prune.after_dir":         true,
	"pack.done.after_journal":      false,
	"pack.abort.after_action":      true,
}

func checkProbes(t *testing.T, got map[string]probeObs, table map[string]bool, prefix string) {
	t.Helper()
	for point, o := range got {
		if !strings.HasPrefix(point, prefix) {
			continue
		}
		held, ok := table[point]
		if !ok {
			t.Errorf("reported point %s is not in the table", point)
			continue
		}
		if (o.vaultErr != nil) != held || (o.vaultErr != nil && vault.CodeOf(o.vaultErr) != vault.CodeConflict) {
			t.Errorf("%s: vault probe %v, vault lock held=%v", point, o.vaultErr, held)
		}
		if o.archiveErr == nil || vault.CodeOf(o.archiveErr) != vault.CodeConflict {
			t.Errorf("%s: archive lock probe %v, want conflict", point, o.archiveErr)
		}
	}
}

// probeRun runs fn with a probe of a second handle at every step point.
func probeRun(t *testing.T, w *world, also func(point string), fn func()) map[string]probeObs {
	t.Helper()
	s2 := openSecond(t, w.root)
	got := map[string]probeObs{}
	w.k.Step = StepFunc(func(p string) error {
		if _, seen := got[p]; !seen {
			v, a := probe(s2)
			got[p] = probeObs{v, a}
		}
		if also != nil {
			also(p)
		}
		return nil
	})
	fn()
	w.noHooks()
	return got
}

func TestPackLockProbeAtEveryStepPoint(t *testing.T) {
	seen := map[string]bool{}
	w := closedWorld(t)
	got := probeRun(t, w, nil, func() { w.mustPack(true, fdRef(), sddRef(sdd1), sddRef(sdd2), lgRef("FD-0007")) })
	checkProbes(t, got, packPoints, "pack.")
	for p := range got {
		seen[p] = true
	}
	// aborts: a verification failure (moves) and a source change (tmp removal)
	for _, kind := range []string{"flip", "edit"} {
		w2 := closedWorld(t)
		point := "pack.publish.after_rename"
		if kind == "edit" {
			point = "pack.build.after_pack"
		}
		got2 := probeRun(t, w2, func(p string) {
			if p != point {
				return
			}
			if kind == "flip" {
				w2.flipByte(PackRel(w2.packNames()[0]), 30)
			} else {
				w2.plantFile(".forgia/fd/FD-0007.md", []byte("x"))
			}
		}, func() { _, _ = w2.pack(true, lgRef("FD-0007")) })
		checkProbes(t, got2, packPoints, "pack.")
		for p := range got2 {
			seen[p] = true
		}
	}
	for point := range packPoints {
		if !seen[point] {
			t.Errorf("point %s of the table never fired", point)
		}
	}
	s2 := openSecond(t, w.root)
	if v, a := probe(s2); v != nil || a != nil {
		t.Errorf("a lock leaked: %v %v", v, a)
	}
}

func TestPackInverseReadPhasesTakeNoVaultLock(t *testing.T) {
	w := closedWorld(t)
	res := w.mustPack(false, lgRef("FD-0007"))
	h := holdVault(t, w.root)
	c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rs := NewResolver(w.s, w.k)
	it, err := rs.Item(c, w.refOf(res.Items[0]))
	if err != nil {
		t.Fatal(err)
	}
	l, err := rs.Locate(c, it)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.ReadFile(c, l, l.Files[0].LogicalPath); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(c, w.s, w.k, PackRel(res.Packs[0].Name), PackExpect{}, Limits{}); err != nil {
		t.Fatal(err)
	}
	r := newRun(w.s, w.k, w.k.EffectiveLimits(), w.now(), modeRun)
	ci := w.catalogItems(legacyID("FD-0007"))[0]
	ok, err := r.verifyItemInArchive(c, NewResolver(w.s, w.k), &ci, legacyID("FD-0007"))
	if err != nil || !ok {
		t.Fatalf("prune verification: %v %v", ok, err)
	}
	h.release()
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	// with the archive lock held by someone else a pack cannot start
	ha := holdArchive(t, w.root, w.k)
	short, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err = Pack(short, w.s, w.k, w.packReq(false, lgRef("FD-0007")))
	cancel2()
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("pack under a held archive lock: %v", err)
	}
	ha.release()
	if err := <-ha.done; err != nil {
		t.Fatal(err)
	}
}

func TestPackExactVaultLockCount(t *testing.T) {
	type tc struct {
		n     int
		prune bool
		lim   Limits
		packs int
	}
	var cases []tc
	for _, n := range []int{1, 10, 100} {
		for _, prune := range []bool{false, true} {
			cases = append(cases, tc{n, prune, Limits{}, 1})
		}
	}
	cases = append(cases, tc{10, false, Limits{MaxMembers: 4}, 3}, tc{10, true, Limits{MaxMembers: 4}, 3}, tc{100, true, Limits{MaxMembers: 40}, 3})
	for _, c := range cases {
		c := c
		t.Run(fmt.Sprintf("n=%d prune=%v packs=%d", c.n, c.prune, c.packs), func(t *testing.T) {
			w := newWorld(t)
			var ids []string
			for i := 1; i <= c.n; i++ {
				id := fmt.Sprintf("FD-%04d", i)
				w.legacyFD(id, "closed")
				ids = append(ids, lgRef(id))
			}
			w.k.Limits = c.lim
			rc := w.record()
			res, err := Pack(ctx(), w.s, w.k, PackRequest{Identities: ids, Prune: c.prune, Now: w.now()})
			w.must(err)
			if len(res.Packs) != c.packs {
				t.Fatalf("%d packs", len(res.Packs))
			}
			begins, ensure, prune := 0, 0, 0
			for _, e := range rc.events {
				if e.Op == "vault.begin" {
					begins++
					switch e.Name {
					case "archive.ensure":
						ensure++
					case "prune.item":
						prune++
					}
				}
			}
			m := 0
			if c.prune {
				m = c.n
			}
			if ensure != 1 || prune != m || begins != 7+ensure+m {
				t.Fatalf("vault locks %d (ensure %d, prune %d), want %d", begins, ensure, prune, 7+1+m)
			}
			assertTxnTrace(t, rc.events)
		})
	}
}

func TestPackCountWithCataloguedItemsAndNoPack(t *testing.T) {
	w := newWorld(t)
	w.legacyFD("FD-0001", "closed")
	w.mustPack(false, lgRef("FD-0001"))
	rc := w.record()
	w.mustPack(true, lgRef("FD-0001")) // no pack at all, the journal passes through every state
	begins := 0
	for _, e := range rc.events {
		if e.Op == "vault.begin" {
			begins++
		}
	}
	if begins != 7+1 {
		t.Fatalf("%d vault locks", begins)
	}
	if st := w.onlyJournalLast().Transitions; len(st) != 5 {
		t.Fatalf("transitions %v", st)
	}
}

func TestPackEveryVaultBeginIsLabelled(t *testing.T) {
	w := closedWorld(t)
	rc := w.record()
	w.mustPack(true, fdRef(), sddRef(sdd1), sddRef(sdd2))
	want := []string{"archive.ensure", "plan.collect", "plan.journal", "build.journal", "publish.rename", "publish.journal", "commit"}
	var got []string
	for _, e := range rc.events {
		if e.Op == "vault.begin" {
			got = append(got, e.Name)
		}
	}
	if fmt.Sprint(got[:len(want)]) != fmt.Sprint(want) {
		t.Fatalf("labels %v", got)
	}
	if got[len(got)-1] != "done.journal" || got[len(want)] != "prune.item" {
		t.Fatalf("labels %v", got)
	}
}

// repackPoints is the repack part of the table of section 3.
var repackPoints = map[string]bool{
	"repack.plan.after_journal":      false,
	"repack.build.after_pack":        false,
	"repack.built.after_journal":     false,
	"repack.publish.after_rename":    true,
	"repack.publish.after_index":     true,
	"repack.published.after_journal": false,
	"repack.retiring.after_journal":  false,
	"repack.retire.after_index_move": true,
	"repack.retire.after_pack_move":  true,
	"repack.done.after_journal":      false,
	"repack.abort.after_action":      true,
}

func TestRepackLockProbeAtEveryStepPoint(t *testing.T) {
	seen := map[string]bool{}
	rw := newRepackWorld(t)
	rw.k.Limits = Limits{MaxMembers: 4}
	got := probeRun(t, rw.world, nil, func() { rw.mustRepack() })
	checkProbes(t, got, repackPoints, "repack.")
	for p := range got {
		seen[p] = true
	}
	// abort paths: retire_unsafe (moves) and a failed source check (tmp removal)
	for _, kind := range []string{"unsafe", "source"} {
		rw := newRepackWorld(t)
		point := "repack.published.after_journal"
		if kind == "source" {
			point = "repack.build.after_pack"
		}
		got2 := probeRun(t, rw.world, func(p string) {
			if p != point {
				return
			}
			if kind == "unsafe" {
				rw.dropMemberFromNewIndex()
			} else {
				rw.flipByte(PackRel(rw.packs[1]), 30)
			}
		}, func() { _, _ = rw.repack() })
		checkProbes(t, got2, repackPoints, "repack.")
		for p := range got2 {
			seen[p] = true
		}
	}
	for point := range repackPoints {
		if !seen[point] {
			t.Errorf("point %s of the table never fired", point)
		}
	}
}

// vaultHeldAtStep compares the probe of a second handle with the vault lock
// state the trace shows at the same moment (recover.after_action fires inside
// the closure of a file mutation and after the closure of a journal move).
func TestRecoverLockProbeMatchesTheTrace(t *testing.T) {
	w := rowWorld(t)
	w.crashedAt("pack.committed.after_journal", 1, true, lgRef("FD-0007"))
	w.plantFile(PackRel("pack-20261205-ffffffff"), []byte("x"))
	s2 := openSecond(t, w.root)
	depth := 0
	rc := &recorder{}
	var mismatches []string
	calls := 0
	w.k.Trace = func(e Event) {
		switch e.Op {
		case "vault.begin":
			depth++
		case "vault.end":
			depth--
		}
	}
	w.k.Step = StepFunc(func(p string) error {
		calls++
		v, a := probe(s2)
		if (v != nil) != (depth > 0) || a == nil {
			mismatches = append(mismatches, fmt.Sprintf("%s depth %d vault %v archive %v", p, depth, v, a))
		}
		return rc.Step(p)
	})
	w.mustRecover()
	w.noHooks()
	if calls < 5 || len(mismatches) > 0 {
		t.Fatalf("%d calls, mismatches %v", calls, mismatches)
	}
	for _, p := range rc.points {
		if p != "recover.after_action" {
			t.Errorf("recovery reported %s", p)
		}
	}
}

func TestRepackAndRecoverTraceRules(t *testing.T) {
	rw := newRepackWorld(t)
	rc := rw.record()
	rw.mustRepack()
	if n := assertTxnTrace(t, rc.events); n != 0 {
		t.Fatalf("a happy repack removed %d own tmp files", n)
	}
	// recovery with the removal of own tmp packs under the one allowed label
	rw2 := newRepackWorld(t)
	rw2.crashedRepack("repack.built.after_journal", 1)
	j := rw2.onlyJournalLast()
	rw2.flipByte(tmpPackRel(j.Txn, j.Packs[0].Name), 30)
	rc2 := rw2.record()
	rw2.mustRecover()
	if n := assertTxnTrace(t, rc2.events); n != 1 {
		t.Fatalf("recovery removed %d own tmp files", n)
	}
	for _, e := range rc2.events {
		if e.Op == "vault.begin" && e.Name == "" {
			t.Fatal("unlabelled vault lock")
		}
	}
	// a recovery of a rolled-forward pack never removes an own tmp pack
	w := rowWorld(t)
	w.crashedAt("pack.built.after_journal", 1, true, lgRef("FD-0007"))
	rc3 := w.record()
	w.mustRecover()
	if n := assertTxnTrace(t, rc3.events); n != 0 {
		t.Fatalf("a rolled-forward recovery removed %d own tmp files", n)
	}
}

func TestRepackReadPhasesTakeNoVaultLock(t *testing.T) {
	rw := newRepackWorld(t)
	h := holdVault(t, rw.root)
	c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// the source verification and the planning of the targets
	plan, err := planRepack(c, rw.s, rw.k, rw.k.EffectiveLimits(), rw.repackReq())
	if err != nil || len(plan.sources) != 3 || len(plan.targets) != 1 {
		t.Fatalf("%v %+v", err, plan)
	}
	// the target copy: members stream out of the sources into tmp/ with the archive lock only
	err = rw.s.WithNamedLock(c, archiveLock, func(lctx context.Context) error {
		r := newRun(rw.s, rw.k, rw.k.EffectiveLimits(), rw.now(), modeRun)
		r.j = newJournal("repack", "tx-20261205T101500Z-eeeeeeee", r.now, false)
		var ms []PackWriteMember
		for _, ref := range plan.targets[0].refs {
			ref, src := ref, plan.srcOf[ref.Member]
			ms = append(ms, PackWriteMember{Member: ref.Member, LogicalPath: ref.LogicalPath, SHA256: ref.SHA256, Size: ref.Size,
				Open: func() (io.ReadCloser, error) { return OpenPackMember(lctx, rw.s, rw.k, PackRel(src), ref, r.lim) }})
		}
		_, err := rw.s.CreateStreamUnlocked(lctx, tmpPackRel(r.j.Txn, "pack-20261205-eeeeeeee"), MaxPackBytes, "", func(w io.Writer) error {
			_, err := WritePack(w, ms, r.now, r.lim)
			return err
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h.release()
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	// with the archive lock held elsewhere none of it is reachable
	ha := holdArchive(t, rw.root, rw.k)
	short, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err = Repack(short, rw.s, rw.k, rw.repackReq())
	cancel2()
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("repack under a held archive lock: %v", err)
	}
	short, cancel3 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err = Recover(short, rw.s, rw.k, RecoverRequest{Now: rw.now()})
	cancel3()
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("recover under a held archive lock: %v", err)
	}
	ha.release()
	if err := <-ha.done; err != nil {
		t.Fatal(err)
	}
}
