package archive

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
)

// R1: an unparsable unrelated legacy FD file must not make duplicate_id fail
// open; the unknown is a blocker.
func TestCollectFDUnparsableLegacyFileBlocks(t *testing.T) {
	build := func() *world {
		w := newWorld(t)
		w.setup()
		w.finalized(sdd1)
		w.cancelSDD(sdd2)
		w.closeFD()
		return w
	}
	sel := func(w *world) Selection { return NewSelection(w.idSDD(sdd1), w.idSDD(sdd2)) }

	w := build()
	wantPackable(t, w.collect(w.idFD(), sel(w)))

	w = build()
	writeFile(t, w.root, ".forgia/fd/FD-bad1.md", []byte("---\nid: [unclosed\n---\n"))
	before := w.tree()
	c := w.collect(w.idFD(), sel(w))
	if !hasRule(c.Blockers, "legacy_unreadable") {
		t.Fatalf("an unparsable legacy file did not block, blockers %v", rulesOf(c.Blockers))
	}
	if w.tree() != before {
		t.Error("Collect wrote")
	}

	// the duplicate_id case still holds
	w = build()
	writeFile(t, w.root, ".forgia/fd/FD-zzzz.md", legacyMD(testFD, "dup", "closed"))
	if c := w.collect(w.idFD(), sel(w)); !hasRule(c.Blockers, "duplicate_id") {
		t.Errorf("duplicate_id lost, blockers %v", rulesOf(c.Blockers))
	}
	// and both together
	writeFile(t, w.root, ".forgia/fd/FD-bad1.md", []byte("---\nid: [unclosed\n---\n"))
	if c := w.collect(w.idFD(), sel(w)); len(c.Blockers) == 0 {
		t.Error("packable")
	}
}

// N1: a deny policy on the lifecycle of an SDD slot under a rejected or
// abandoned FD is a read_denied blocker, not an error.
func TestCollectFDDeniedSlotLifecycleIsABlocker(t *testing.T) {
	for _, term := range []string{contract.StatusRejected, contract.StatusAbandoned} {
		w := newWorld(t)
		w.createFD()
		w.approveFD()
		w.createSDD(sdd1)
		w.cancelSDD(sdd1)
		w.cancelSDD(sdd2)
		w.must(w.transition("", term, "not pursued", nil, lead))
		setReadDeny(t, w.root, "**/sdd/SDD-001/lifecycle.json")
		c, err := Collect(ctx(), w.s, w.s, w.k, w.idFD(), NewSelection(w.idSDD(sdd1), w.idSDD(sdd2)))
		if err != nil {
			t.Fatalf("%s: error instead of a blocker: %v", term, err)
		}
		if len(c.Blockers) != 1 || c.Blockers[0].Rule != "read_denied" || filepath.Base(c.Blockers[0].Path) != "lifecycle.json" {
			t.Errorf("%s: blockers %+v", term, c.Blockers)
		}
	}
}

// N2: non-ASCII member names carry the UTF-8 flag (bit 11); ASCII names do not.
func TestWritePackSetsUTF8FlagForNonASCIINames(t *testing.T) {
	r := hex64('7')
	ms := []PackWriteMember{
		mkMember(t, r, "plain.md", []byte("a")),
		mkMember(t, r, "relazione-è.md", []byte("b")),
	}
	data, _ := writePack(t, ms, Limits{})
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		ascii := f.Name == r+"/plain.md"
		if got := f.Flags&0x800 != 0; got == ascii {
			t.Errorf("%q: flags %#x, ascii=%v", f.Name, f.Flags, ascii)
		}
		if !ascii && f.NonUTF8 {
			t.Errorf("%q: NonUTF8=%v", f.Name, f.NonUTF8)
		}
	}
}

// N3: a symlinked pack file is reported by Verify, not an aborting error.
func TestVerifySymlinkedPackIsReported(t *testing.T) {
	for _, deep := range []bool{false, true} {
		w, res := archivedWorld(t, Limits{}, true)
		p := res.Packs[0]
		b := readFile(t, w.root, PackRel(p))
		other := filepath.Join(t.TempDir(), "copy.zip")
		w.must(os.WriteFile(other, b, 0o644))
		w.must(os.Remove(w.abs(PackRel(p))))
		w.must(os.Symlink(other, w.abs(PackRel(p))))
		rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: deep})
		if err != nil {
			t.Fatalf("deep=%v: Verify aborted: %v", deep, err)
		}
		if rep.Verified {
			t.Errorf("deep=%v: verified with a symlinked pack: %+v", deep, rep.Issues)
		}
		if !hasRule(rep.Issues, "item_unresolved") {
			t.Errorf("deep=%v: issues %v", deep, rulesOf(rep.Issues))
		}
	}
}
