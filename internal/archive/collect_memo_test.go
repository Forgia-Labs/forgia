package archive

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// countingReader counts the reads of FD files (one per FD file per listing).
type countingReader struct {
	vault.Reader
	fdReads int
}

func (c *countingReader) ReadFile(ctx context.Context, rel string, max int64) (vault.Document, error) {
	if strings.HasPrefix(rel, ".forgia/fd/FD-") && strings.HasSuffix(rel, ".md") {
		c.fdReads++
	}
	return c.Reader.ReadFile(ctx, rel, max)
}

func collectAll(t *testing.T, w *world, r vault.Reader, cctx context.Context, ids []Identity) []*Candidate {
	t.Helper()
	var out []*Candidate
	for _, id := range ids {
		c, err := Collect(cctx, r, w.s, w.k, id, NewSelection(ids...))
		w.must(err)
		out = append(out, c)
	}
	return out
}

// The legacy listing is memoized per phase (grant of the SDD-005B run): one
// listing for any number of Collect calls, never across contexts or stores,
// and the candidates are identical to the unmemoized path.
func TestLegacyListingIsReadOncePerPhase(t *testing.T) {
	w := newWorld(t)
	var ids []Identity
	for i := 1; i <= 12; i++ {
		id := fmt.Sprintf("FD-%04d", i)
		w.legacyFD(id, "closed", "done")
		ids = append(ids, legacyID(id))
	}
	plain := &countingReader{Reader: w.s}
	want := collectAll(t, w, plain, ctx(), ids)
	if plain.fdReads != 12*12 {
		t.Fatalf("the unmemoized path read %d FD files, expected the quadratic %d", plain.fdReads, 144)
	}
	memo := &countingReader{Reader: w.s}
	mctx := withLegacyCache(ctx(), w.s)
	got := collectAll(t, w, memo, mctx, ids)
	if memo.fdReads != 12 {
		t.Fatalf("the memoized phase read %d FD files, want one listing (12)", memo.fdReads)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("memoized candidates differ from the unmemoized ones")
	}
	// another phase (a new context) lists again: the memo is never carried over
	memo2 := &countingReader{Reader: w.s}
	collectAll(t, w, memo2, withLegacyCache(ctx(), w.s), ids[:2])
	if memo2.fdReads != 12 {
		t.Fatalf("a new phase read %d FD files", memo2.fdReads)
	}
	// a cache of another Store is ignored (never shared across Stores)
	other := openSecond(t, w.root)
	memo3 := &countingReader{Reader: w.s}
	collectAll(t, w, memo3, withLegacyCache(ctx(), other), ids[:2])
	if memo3.fdReads != 24 {
		t.Fatalf("a foreign cache was used: %d reads", memo3.fdReads)
	}
	// a changed file is seen by the next phase
	w.plantFile(".forgia/fd/FD-0001.md", append(legacyMD("FD-0001", "Legacy FD-0001", "closed"), []byte("more\n")...))
	after := collectAll(t, w, w.s, withLegacyCache(ctx(), w.s), ids[:1])
	if reflect.DeepEqual(after[0].Files, want[0].Files) {
		t.Fatal("a new phase reused the old listing")
	}
	// paired FD collection shares the same memo
	w.closedFD()
	cr := &countingReader{Reader: w.s}
	pctx := withLegacyCache(ctx(), w.s)
	for i := 0; i < 3; i++ {
		_, err := Collect(pctx, cr, w.s, w.k, w.idFD(), NewSelection(w.idFD(), w.idSDD(sdd1), w.idSDD(sdd2)))
		w.must(err)
	}
	if cr.fdReads != 12 {
		t.Fatalf("the FD twin check read %d FD files", cr.fdReads)
	}
}

// A pack run lists the legacy FDs once in its plan phase and once in its
// publish compare, however many legacy items it packs.
func TestPackListsLegacyFDsOncePerPhase(t *testing.T) {
	w := newWorld(t)
	var refs []string
	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("FD-%04d", i)
		w.legacyFD(id, "closed")
		refs = append(refs, lgRef(id))
	}
	rc := w.record()
	w.mustPack(false, refs...)
	hashes := 0
	for _, e := range rc.events {
		if e.Op == "hash" && e.Name == "collect.hash" {
			hashes++
		}
	}
	if hashes != 16 { // 8 files in the plan, 8 in the publish compare
		t.Fatalf("collect hashed %d files", hashes)
	}
}
