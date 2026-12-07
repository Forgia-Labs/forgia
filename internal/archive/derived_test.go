package archive

import (
	"strings"
	"testing"
)

// extraItem plants one more catalog revision of an identity with one
// synthetic file (the catalog Derived reads the catalog only).
func extraItem(t *testing.T, w *world, id Identity, seq int, terminal, fill string) CatalogItem {
	t.Helper()
	lp := "fd/" + id.ID + "/" + id.ID + ".md"
	if id.Kind == KindSDD {
		lp = "fd/" + id.FD + "/sdd/" + id.ID + "/" + id.ID + ".json"
	}
	files := []File{{LogicalPath: lp, SHA256: strings.Repeat(fill, 64), Size: 10}}
	rev, err := Manifest{Kind: id.Kind, ID: id.ID, FD: id.FD, Files: files}.Revision()
	if err != nil {
		t.Fatal(err)
	}
	crev := strings.Repeat("c", 64)
	if id.Kind == KindLegacyFD {
		crev = ""
	}
	it, err := NewCatalogItem(id, rev, seq, terminal, crev, "2026-12-05T11:00:00Z", w.nextTxn(), files)
	if err != nil {
		t.Fatal(err)
	}
	plantItem(t, w, it)
	return it
}

func TestCatalogDerivedArchived(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	d := NewCatalogDerived(w.s, w.k.Schemas)
	byID := map[string]CatalogItem{}
	for _, it := range res.Items {
		byID[it.Identity] = it
	}
	cases := []struct {
		identity, terminal string
	}{
		{"sdd:" + testFD + "/" + sdd1, "finalized"},
		{"sdd:" + testFD + "/" + sdd2, "cancelled"},
		{"fd:" + testFD, "closed"},
		{"fd:FD-0007", "closed"}, // a legacy-fd item answers for fd:
	}
	for _, c := range cases {
		it, ok := byID[c.identity]
		if !ok {
			it = byID["legacy-"+c.identity]
		}
		rev, term, found, err := d.Archived(c.identity)
		if err != nil || !found || term != c.terminal || rev != it.ItemRevision {
			t.Errorf("%s: %q %q %v %v (want %s %s)", c.identity, rev, term, found, err, it.ItemRevision, c.terminal)
		}
	}
	// absent identities, including a missing catalog directory
	for _, id := range []string{"sdd:" + testFD + "/SDD-009", "fd:FD-9999", "sdd:FD-9999/SDD-001"} {
		if _, _, ok, err := d.Archived(id); ok || err != nil {
			t.Errorf("%s: ok=%v err=%v", id, ok, err)
		}
	}
	// invalid input
	for _, id := range []string{"", "x", "sdd:" + testFD, "fd:" + testFD + "@" + strings.Repeat("a", 64),
		"sdd:" + testFD + "/" + sdd1 + "@" + strings.Repeat("a", 64), "legacy-fd:FD-0007", "fd:../x", "sdd:FD-1/SDD-1/x"} {
		_, _, ok, err := d.Archived(id)
		if err == nil || ok {
			t.Errorf("%q: want invalid_input, got ok=%v err=%v", id, ok, err)
		}
	}
	// the other four answers are false
	if a, err := d.AttemptsPresent(testFD, sdd1); a || err != nil {
		t.Error("AttemptsPresent")
	}
	if a, err := d.UndecidedAttempt(testFD, sdd1); a || err != nil {
		t.Error("UndecidedAttempt")
	}
	if a, err := d.AcceptedFor(testFD, sdd1, strings.Repeat("a", 64)); a || err != nil {
		t.Error("AcceptedFor")
	}
	if a, err := d.Finalized(testFD, sdd1); a || err != nil {
		t.Error("Finalized")
	}
}

func TestCatalogDerivedSelectionRule(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	d := NewCatalogDerived(w.s, w.k.Schemas)
	first := res.Items[0]
	for _, it := range res.Items {
		if it.Identity == "sdd:"+testFD+"/"+sdd1 {
			first = it
		}
	}
	id := w.idSDD(sdd1)
	// a greater non-finalized sequence does not beat the finalized item
	extraItem(t, w, id, first.Sequence+1, "cancelled", "a")
	if rev, term, ok, err := d.Archived(id.Base()); err != nil || !ok || term != "finalized" || rev != first.ItemRevision {
		t.Fatalf("finalized must win: %q %q %v %v", rev, term, ok, err)
	}
	// among finalized items the greatest sequence wins
	f2 := extraItem(t, w, id, first.Sequence+5, "finalized", "b")
	if rev, term, ok, err := d.Archived(id.Base()); err != nil || !ok || term != "finalized" || rev != f2.ItemRevision {
		t.Fatalf("greatest finalized: %q %q %v %v", rev, term, ok, err)
	}
	// without a finalized item the greatest sequence wins
	other := w.idSDD(sdd2)
	var base CatalogItem
	for _, it := range res.Items {
		if it.Identity == other.Base() {
			base = it
		}
	}
	c2 := extraItem(t, w, other, base.Sequence+3, "cancelled", "d")
	if rev, _, ok, err := d.Archived(other.Base()); err != nil || !ok || rev != c2.ItemRevision {
		t.Fatalf("greatest sequence: %q %v %v", rev, ok, err)
	}
}

func TestCatalogDerivedCorruptItemIsContained(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	d := NewCatalogDerived(w.s, w.k.Schemas)
	for _, it := range res.Items {
		if it.Identity == "sdd:"+testFD+"/"+sdd2 {
			w.flipByte(ItemRel(w.idSDD(sdd2), it.ItemRevision), 20)
		}
	}
	_, _, ok, err := d.Archived("sdd:" + testFD + "/" + sdd2)
	if err == nil || ok {
		t.Fatalf("a corrupt item must fail closed: %v %v", ok, err)
	}
	if rule, _ := RuleOf(err); rule != "catalog_corrupt" {
		t.Fatalf("rule %q (%v)", rule, err)
	}
	if _, _, ok, err := d.Archived("sdd:" + testFD + "/" + sdd1); err != nil || !ok {
		t.Fatalf("another identity keeps working: %v %v", ok, err)
	}
	if _, _, ok, err := d.Archived("fd:" + testFD); err != nil || !ok {
		t.Fatalf("the FD keeps working: %v %v", ok, err)
	}
}
