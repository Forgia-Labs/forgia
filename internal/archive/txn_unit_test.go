package archive

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func TestTruncKeepsRuneBoundaries(t *testing.T) {
	if trunc("abc", 5) != "abc" || trunc("abcdef", 3) != "abc" {
		t.Fatal("ascii")
	}
	s := "aé" // 'é' is two bytes
	if got := trunc(s, 2); got != "a" {
		t.Fatalf("%q", got)
	}
	if got := trunc("a€", 3); got != "a" { // '€' is three bytes
		t.Fatalf("%q", got)
	}
	if got := trunc("€", 3); got != "€" {
		t.Fatalf("%q", got)
	}
	if got := trunc("€x", 1); got != "" {
		t.Fatalf("%q", got)
	}
}

func TestAbortableOnlyForRuleErrors(t *testing.T) {
	if abortable(errors.New("crash")) || abortable(nil) {
		t.Fatal("plain errors abort")
	}
	if abortable(errf(vault.CodeConflict, ruleJournalConflict, "x")) || abortable(errf(vault.CodeConflict, ruleJournalState, "x")) {
		t.Fatal("journal errors abort")
	}
	if !abortable(errSourceChanged("x")) || !abortable(errPackVerification("p")) {
		t.Fatal("a rule failure does not abort")
	}
	if err := errJournalUnfinished([]string{"a", "b"}); !strings.Contains(err.Error(), "a, b") {
		t.Fatal(err)
	}
}

func TestTransitionTableIsExactlySectionTwo(t *testing.T) {
	states := []string{"planned", "built", "published", "committed", "retiring", "done", "aborted"}
	want := map[string]map[string]bool{
		"pack":   {"planned>built": true, "planned>aborted": true, "built>published": true, "built>aborted": true, "published>committed": true, "published>aborted": true, "committed>done": true},
		"repack": {"planned>built": true, "planned>aborted": true, "built>published": true, "built>aborted": true, "published>retiring": true, "published>aborted": true, "retiring>done": true},
	}
	for kind, table := range want {
		for _, from := range states {
			for _, to := range states {
				if got := transitionAllowed(kind, from, to); got != table[from+">"+to] {
					t.Errorf("%s %s>%s: %v", kind, from, to, got)
				}
			}
		}
	}
	if transitionAllowed("nope", "planned", "built") {
		t.Error("an unknown kind has transitions")
	}
}

func TestLabelsAndHooksByMode(t *testing.T) {
	var points []string
	k := Kit{Step: StepFunc(func(p string) error { points = append(points, p); return nil })}
	r := newRun(nil, k, DefaultLimits(), newClock(), modeRun)
	r.j.Kind = "repack"
	if r.label("abort.move") != "abort.move" || r.label("commit") != "commit" {
		t.Fatal("run labels")
	}
	w := newRun(nil, k, DefaultLimits(), newClock(), modeRecover)
	w.j.Kind = "pack"
	if w.label("abort.tmp_clean") != "recover.tmp_clean" || w.label("publish.rename") != "recover.publish.rename" {
		t.Fatalf("recover labels %q %q", w.label("abort.tmp_clean"), w.label("publish.rename"))
	}
	_ = r.hook("retire.after_pack_move")
	_ = w.hook("commit.after_item")
	if strings.Join(points, ",") != "repack.retire.after_pack_move,recover.after_action" {
		t.Fatalf("%v", points)
	}
	if err := (Kit{}).step("x"); err != nil {
		t.Fatal(err)
	}
}

func TestAddNoteIsBounded(t *testing.T) {
	var j Journal
	for i := 0; i < 600; i++ {
		addNote(&j, strings.Repeat("n", 600))
	}
	if len(j.Notes) != 500 || len(j.Notes[0]) != 512 {
		t.Fatalf("%d notes of %d bytes", len(j.Notes), len(j.Notes[0]))
	}
}

func TestJournalWritesFollowTheTableAndRevisions(t *testing.T) {
	w := closedWorld(t)
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0007"))
	r := w.runFor(modeRun)
	err := w.lock(func(tx *vault.Tx) error { return r.replaceIn(ctx(), tx, "committed", nil) })
	ruleIs(t, err, "journal_state")
	// a stale store revision is journal_conflict and the journal is unchanged
	good := r.jrev
	r.jrev = hex64('0')
	err = w.lock(func(tx *vault.Tx) error { return r.replaceIn(ctx(), tx, "built", nil) })
	ruleIs(t, err, "journal_conflict")
	if abortable(err) {
		t.Fatal("a journal conflict must stop the run, not abort")
	}
	if w.onlyJournal().State != "planned" {
		t.Fatal("a refused replace changed the journal")
	}
	r.jrev = good
	w.must(r.transition(ctx(), "t.built", "built", func(j *Journal) { addNote(j, "hello") }))
	if j := w.onlyJournal(); j.State != "built" || len(j.Transitions) != 2 || j.Notes[0] != "hello" || j.UpdatedAt != utcStamp(r.now) {
		t.Fatalf("%+v", j)
	}
	// the in-memory journal is the written one
	if r.j.State != "built" || len(r.j.Notes) != 1 {
		t.Fatalf("%+v", r.j)
	}
	// an oversized journal is refused before anything is written
	big := *r
	big.j = cloneJournal(r.j)
	for i := 0; i < 500; i++ {
		big.j.Notes = append(big.j.Notes, strings.Repeat("x", 512))
	}
	big.j.Items = nil
	err = big.transition(ctx(), "t.big", "published", func(j *Journal) {
		for i := 0; i < 2000; i++ {
			j.Items = append(j.Items, JournalItem{Identity: "legacy-fd:FD-0001", ItemRevision: hex64('a'), Sequence: 1, Terminal: "closed",
				ArchivedAt: "2026-12-05T10:00:00Z", Action: "new", Pack: "pack-20261205-00000000"})
		}
		for i := 0; i < 2000; i++ {
			j.Packs = append(j.Packs, JournalPack{Name: "pack-20261205-00000000", Items: []string{hex64('a'), hex64('b'), hex64('c'), hex64('d')}, Members: 1,
				MembersDigest: hex64('a'), PackSHA256: hex64('b'), Size: 1})
		}
		j.Transitions = append(j.Transitions, JournalTransition{State: "built", At: "2026-12-05T10:00:00Z"})
	})
	if err != nil {
		if r, _ := RuleOf(err); r != "document_too_large" && r != "journal_size" {
			t.Fatalf("%v", err)
		}
	}
}

func TestCreateJournalRefusesAnOversizedPlanBeforeTheLock(t *testing.T) {
	w := closedWorld(t)
	r := newRun(w.s, w.k, DefaultLimits(), w.now(), modeRun)
	r.j = newJournal("pack", "tx-20261205T101500Z-aaaaaaaa", r.now, false)
	for i := 0; i < 500; i++ {
		r.j.Notes = append(r.j.Notes, strings.Repeat("x", 512))
	}
	for i := 0; i < 2000; i++ {
		r.j.Items = append(r.j.Items, JournalItem{Identity: "legacy-fd:FD-0001", ItemRevision: hex64('a'), Sequence: 1, Terminal: "closed",
			ArchivedAt: "2026-12-05T10:00:00Z", Action: "new", Pack: "pack-20261205-00000000"})
		r.j.Packs = append(r.j.Packs, JournalPack{Name: "pack-20261205-00000000", Items: []string{hex64('a'), hex64('b'), hex64('c'), hex64('d'), hex64('e'), hex64('f'), hex64('1'), hex64('2'), hex64('3'), hex64('4'), hex64('5'), hex64('6'), hex64('7'), hex64('8'), hex64('9')},
			Members: 1, MembersDigest: hex64('a'), PackSHA256: hex64('b'), Size: 1})
	}
	err := r.createJournal(ctx(), "t.create")
	ruleIs(t, err, "document_too_large")
	if exists(w.root, JournalRel(r.j.Txn)) {
		t.Fatal("an oversized journal was written")
	}
}

func TestCleanTmpTxnRemovesOnlyOwnContent(t *testing.T) {
	w := closedWorld(t)
	w.must(EnsureArchive(ctx(), w.s, w.k))
	txn := "tx-20261205T101500Z-bbbbbbbb"
	dir := tmpDir + "/" + txn
	w.plantFile(dir+"/pack-20261205-00000001.zip", []byte("zip"))
	w.plantFile(dir+"/.tmp-0123456789abcdef", []byte("temp"))
	w.plantFile(dir+"/.tmp-odd", []byte("odd"))
	var hooks int
	hook := func() error { hooks++; return nil }
	un, err := cleanTmpTxn(ctx(), w.s, w.k, txn, "abort.tmp_clean", hook)
	if err != nil || len(un) != 0 || exists(w.root, dir) || hooks != 3 {
		t.Fatalf("unexpected %v err %v hooks %d left %v", un, err, hooks, w.listRel(tmpDir))
	}
	// an unexpected subdirectory is reported, the files go, the directory stays
	w.plantFile(dir+"/a.zip", []byte("a"))
	w.plantFile(dir+"/sub/x", []byte("x"))
	un, err = cleanTmpTxn(ctx(), w.s, w.k, txn, "abort.tmp_clean", hook)
	if err != nil || len(un) != 1 || !strings.HasSuffix(un[0], "/sub") || exists(w.root, dir+"/a.zip") || !exists(w.root, dir+"/sub/x") {
		t.Fatalf("unexpected %v err %v", un, err)
	}
	// a missing directory is nothing to do
	un, err = cleanTmpTxn(ctx(), w.s, w.k, "tx-20261205T101500Z-cccccccc", "abort.tmp_clean", hook)
	if err != nil || un != nil {
		t.Fatal(un, err)
	}
	// a hook failure stops the removal (a crash)
	w.plantFile(tmpDir+"/tx-20261205T101500Z-dddddddd/p.zip", []byte("p"))
	_, err = cleanTmpTxn(ctx(), w.s, w.k, "tx-20261205T101500Z-dddddddd", "abort.tmp_clean", func() error { return errCrash })
	if !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	// the warning of a run for an unexpected entry
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0007"))
	r := w.runFor(modeRun)
	w.plantFile(tmpDir+"/"+r.j.Txn+"/sub/x", []byte("x"))
	w.must(r.cleanTmp(ctx(), "abort.tmp_clean"))
	if len(r.warnings) != 1 || r.warnings[0].Rule != "unexpected_entry" {
		t.Fatalf("%+v", r.warnings)
	}
}

func TestQuarantineOwnLeavesForeignFiles(t *testing.T) {
	w := closedWorld(t)
	res := w.mustPack(false, lgRef("FD-0007"))
	r := w.runFor(modeRun)
	name := res.Packs[0].Name
	r.foreign[IndexRel(name)] = true
	w.must(r.quarantineOwn(ctx()))
	if !exists(w.root, IndexRel(name)) || exists(w.root, PackRel(name)) || !exists(w.root, quarantine+"/"+r.j.Txn+"/"+name+".zip") {
		t.Fatalf("packs %v quarantine %v", w.listRel(packsDir), w.listRel(quarantine))
	}
	// nothing left to move is not an error
	w.must(r.quarantineOwn(ctx()))
	// a move whose target exists is refused, nothing is overwritten
	delete(r.foreign, IndexRel(name))
	w.plantFile(quarantine+"/"+r.j.Txn+"/"+name+".index.json", []byte("occupied"))
	if err := r.quarantineOwn(ctx()); vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("%v", err)
	}
}

func TestAbortOnOnlyAbortsRuleFailuresOfOpenStates(t *testing.T) {
	w := closedWorld(t)
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0007"))
	r := w.runFor(modeRun)
	crash := errors.New("crash")
	if got := r.abortOn(ctx(), crash); got != crash || w.onlyJournal().State != "planned" {
		t.Fatal("a crash aborted")
	}
	jc := errf(vault.CodeConflict, ruleJournalConflict, "x")
	if got := r.abortOn(ctx(), jc); got != error(jc) || w.onlyJournal().State != "planned" {
		t.Fatal("a journal conflict aborted")
	}
	r.j.State = "committed"
	if got := r.abortOn(ctx(), errSourceChanged("x")); got == nil || w.onlyJournal().State != "planned" {
		t.Fatal("a committed journal aborted")
	}
	r.j.State = "planned"
	cause := errSourceChanged("x")
	if got := r.abortOn(ctx(), cause); got != error(cause) || w.onlyJournal().State != "aborted" {
		t.Fatal("a rule failure did not abort")
	}
}

func TestCommitDerivationErrors(t *testing.T) {
	w := closedWorld(t)
	w.crashedAt("pack.plan.after_journal", 1, false, lgRef("FD-0007"))
	r := w.runFor(modeRun)
	if _, err := r.commitIndex(r.j.Packs[0]); err == nil {
		t.Fatal("an index without a verified pack")
	}
	if _, err := r.commitItem(r.j.Items[0]); err == nil {
		t.Fatal("an item without a verified pack")
	}
	// a pack whose members do not rebuild the journaled revision is catalog_conflict
	r.verified[r.j.Items[0].Pack] = &PackInfo{Members: []MemberRef{{Member: hex64('a') + "/fd/FD-0007.md", LogicalPath: "fd/FD-0007.md", SHA256: hex64('b'), Size: 1}}}
	_, err := r.commitItem(r.j.Items[0])
	ruleIs(t, err, "catalog_conflict")
	r.verified[r.j.Items[0].Pack] = &PackInfo{Members: []MemberRef{{Member: r.j.Items[0].ItemRevision + "/fd/FD-0007.md", LogicalPath: "fd/FD-0007.md", SHA256: hex64('b'), Size: 1}}}
	_, err = r.commitItem(r.j.Items[0])
	ruleIs(t, err, "catalog_conflict")
	bad := r.j.Items[0]
	bad.Identity = "nonsense"
	if _, err := r.commitItem(bad); err == nil {
		t.Fatal("an invalid identity")
	}
	if _, _, err := (&txnRun{j: Journal{Items: []JournalItem{{Identity: "nonsense"}}}}).journalSelection(); err == nil {
		t.Fatal("selection of an invalid identity")
	}
}

func TestVerifyPacksClassifiesFailures(t *testing.T) {
	w := closedWorld(t)
	res := w.mustPack(false, lgRef("FD-0007"))
	r := w.runFor(modeRun)
	name := res.Packs[0].Name
	w.must(r.verifyPacks(ctx(), []string{name}, false))
	if r.verified[name] == nil {
		t.Fatal("not remembered")
	}
	w.must(r.verifyPacks(ctx(), nil, false))
	w.flipByte(PackRel(name), 30)
	ruleIs(t, r.verifyPacks(ctx(), []string{name}, false), "pack_verification_failed")
	w.must(os.Remove(w.abs(PackRel(name))))
	ruleIs(t, r.verifyPacks(ctx(), []string{name}, false), "pack_missing")
	if names := r.allPackNames(); len(names) != 1 || names[0] != name || !contains(names, name) || contains(names, "x") {
		t.Fatal(names)
	}
	k := w.k
	k.Step = StepFunc(func(string) error { return errCrash })
	r2 := newRun(w.s, k, w.k.EffectiveLimits(), w.now(), modeRun)
	r2.j = r.j
	w.must(os.WriteFile(w.abs(PackRel(name)), []byte("x"), 0o644))
	ruleIs(t, r2.verifyPacks(ctx(), []string{name}, true), "pack_verification_failed")
}

func TestCrashInsideTheAbortPathLeavesAResumableJournal(t *testing.T) {
	// a crash after the first abort action (a quarantine move)
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		switch p {
		case "pack.publish.after_rename":
			w.flipByte(PackRel(w.packNames()[0]), 30)
		case "pack.abort.after_action":
			return errCrash
		}
		return nil
	})
	_, err := w.pack(false, lgRef("FD-0007"))
	ruleIs(t, err, "pack_verification_failed")
	w.noHooks()
	if st := w.journalStates(); st[0] != "built" {
		t.Fatalf("states %v", st)
	}
	// a crash while removing own temporaries and own tmp files
	w2 := closedWorld(t)
	w2.k.Step = StepFunc(func(p string) error {
		switch p {
		case "pack.build.after_pack":
			w2.plantFile(".forgia/fd/FD-0007.md", []byte("x"))
			w2.plantFile(tmpDir+"/"+w2.onlyJournalLast().Txn+"/.tmp-0123456789abcdef", []byte("t"))
		case "pack.abort.after_action":
			return errCrash
		}
		return nil
	})
	_, err = w2.pack(false, lgRef("FD-0007"))
	// the abort stopped at its crash: the caller still gets the original failure
	ruleIs(t, err, "source_changed")
	if st := w2.journalStates(); st[0] != "built" {
		t.Fatalf("states %v", st)
	}
}

func TestAbortFailureKeepsTheOriginalError(t *testing.T) {
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.publish.after_rename" {
			w.flipByte(PackRel(w.packNames()[0]), 30)
			// the quarantine target is occupied: the abort itself fails
			j := w.onlyJournalLast()
			w.plantFile(quarantine+"/"+j.Txn+"/"+j.Packs[0].Name+".zip", []byte("occupied"))
		}
		return nil
	})
	_, err := w.pack(false, lgRef("FD-0007"))
	ruleIs(t, err, "pack_verification_failed")
	w.noHooks()
	if st := w.journalStates(); st[0] != "built" {
		t.Fatalf("states %v", st)
	}
}
