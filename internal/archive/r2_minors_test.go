package archive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// A refused explicit request lists its blockers grouped by identity, the
// groups in identity order across kinds (fd:, legacy-fd:, sdd:).
func TestPackExplicitBlockersGroupedInIdentityOrder(t *testing.T) {
	w := newWorld(t)
	w.setup() // approved FD and a ready SDD: both blocked
	w.legacyFD("FD-0009", "open")
	before := w.treeSansArchive()
	_, err := w.pack(false, sddRef(sdd1), lgRef("FD-0009"), fdRef())
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) {
		t.Fatalf("want a precondition error, got %v", err)
	}
	type row struct{ rule, path string }
	var got []row
	for _, d := range pe.Details {
		got = append(got, row{d.Rule, d.Path})
	}
	want := []row{
		{"not_terminal", ".forgia/fd/" + testFD},
		{"not_terminal", ".forgia/fd/FD-0009.md"},
		{"not_terminal", ".forgia/fd/" + testFD + "/sdd/" + sdd1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blockers %+v, want %+v", got, want)
	}
	if w.treeSansArchive() != before || len(w.journals()) != 0 {
		t.Fatal("a refusal changed the tree or wrote a journal")
	}
}

// An SDD folder that appears between the prune check and the item lock keeps
// the FD files (prune_deferred).
func TestPruneRechecksSDDFoldersInsideTheItemLock(t *testing.T) {
	w := newWorld(t)
	w.closedFD()
	w.mustPack(true, sddRef(sdd1), sddRef(sdd2))
	w.k.Trace = func(e Event) {
		if e.Op == "vault.begin" && e.Name == "prune.item" {
			w.plantFile(".forgia/fd/"+testFD+"/sdd/SDD-009/new.md", []byte("late\n"))
		}
	}
	res := w.mustPack(true, fdRef())
	w.noHooks()
	if res.Items[0].Pruned || !strings.Contains(strings.Join(warnRules(res), ","), "prune_deferred") {
		t.Fatalf("%+v %v", res.Items, warnRules(res))
	}
	if !exists(w.root, ".forgia/fd/"+testFD+"/"+testFD+".json") || !exists(w.root, ".forgia/fd/"+testFD+"/sdd/SDD-009/new.md") {
		t.Fatalf("FD files were removed: %v", w.listRel(".forgia/fd"))
	}
	if st := w.onlyJournalByKind(); st != "done" {
		t.Fatalf("state %s", st)
	}
}

func TestBuildMissingSourceIsSourceChanged(t *testing.T) {
	w := closedWorld(t)
	w.k.Step = StepFunc(func(p string) error {
		if p == "pack.plan.after_journal" {
			w.must(os.Remove(w.abs(".forgia/sdd/FD-0007/SDD-001.md")))
		}
		return nil
	})
	_, err := w.pack(false, lgRef("FD-0007"))
	w.noHooks()
	ruleIs(t, err, ruleSourceChanged)
}

func TestBuildFailureMapsOnlyASourceProblemToSourceChanged(t *testing.T) {
	var notFound error = fmt.Errorf("open: %w", fs.ErrNotExist)
	var mismatch error = errf(vault.CodeConflict, ruleMemberMismatch, "differs")
	var io error = errf(vault.CodeIO, "x", "disk")
	ruleIs(t, buildFailure(mismatch, false), ruleSourceChanged)
	ruleIs(t, buildFailure(notFound, true), ruleSourceChanged)
	// a NotFound that is not the source (a missing tmp/<txn> parent) surfaces as it is
	if got := buildFailure(notFound, false); got != notFound {
		t.Fatalf("got %v", got)
	}
	if got := buildFailure(io, true); got != io {
		t.Fatalf("got %v", got)
	}
}

func TestRecoverReportsTmpCleanedOnlyWhenTheDirectoryIsGone(t *testing.T) {
	w, _ := packedWorld(t)
	j := w.onlyJournalLast()
	w.plantFile(tmpDir+"/"+j.Txn+"/sub/x", []byte("z")) // a directory entry is never removed
	rep := w.mustRecover()
	if !exists(w.root, tmpDir+"/"+j.Txn+"/sub/x") {
		t.Fatal("an unexpected entry was removed")
	}
	if n := len(w.orphanAction(rep, "tmp_cleaned")); n != 0 {
		t.Fatalf("tmp_cleaned reported for a kept directory: %+v", rep.Orphans)
	}
	var kept bool
	for _, o := range w.orphanAction(rep, "unexpected_entry") {
		kept = kept || strings.HasPrefix(o.Path, tmpDir+"/"+j.Txn)
	}
	if !kept {
		t.Fatalf("the kept entry is not reported: %+v", rep.Orphans)
	}
}
