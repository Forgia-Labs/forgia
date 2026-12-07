package contract

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/vault"
)

func (w *lw) items() []Item {
	w.t.Helper()
	its, err := ListFDs(context.Background(), w.s, w.ev)
	if err != nil {
		w.t.Fatalf("ListFDs: %v", err)
	}
	return its
}

func (w *lw) sddItems() []Item {
	w.t.Helper()
	its, err := ListSDDs(context.Background(), w.s, w.ev, "FD-3fa2")
	if err != nil {
		w.t.Fatalf("ListSDDs: %v", err)
	}
	return its
}

func TestSurfaceListFDs(t *testing.T) {
	t.Run("empty vault", func(t *testing.T) {
		w := newLW(t)
		if got := w.items(); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("planned FD", func(t *testing.T) {
		w := newLW(t)
		if _, err := w.createFD(fdInputLC()); err != nil {
			t.Fatal(err)
		}
		it := w.items()[0]
		if it.Ref != fdRef || it.Status.Value != StatusPlanned || it.Stored != StatusPlanned || !it.Valid ||
			it.Author != "planner" || it.Title == "" || it.Path != ".forgia/fd/FD-3fa2/FD-3fa2.json" ||
			it.MarkdownPath != ".forgia/fd/FD-3fa2/FD-3fa2.md" || it.ContractRevision == "" || it.MarkdownRevision == "" {
			t.Fatalf("item %+v", it)
		}
	})
	t.Run("approved bound", func(t *testing.T) {
		w := newLW(t)
		w.world()
		it := w.items()[0]
		if it.Status.Value != StatusApproved || len(it.Status.Flags) != 0 || it.Stored != StatusApproved {
			t.Fatalf("item %+v", it)
		}
	})
	t.Run("stale approval is planned with the flag", func(t *testing.T) {
		w := newLW(t)
		w.world()
		if _, err := w.update(fdRef, tweakGoal(fdInputLC(), "changed goal"), actorA, at(3)); err != nil {
			t.Fatal(err)
		}
		it := w.items()[0]
		if it.Status.Value != StatusPlanned || len(it.Status.Flags) != 1 || it.Status.Flags[0] != FlagApprovalStale || it.Stored != StatusApproved {
			t.Fatalf("item %+v", it)
		}
	})
	t.Run("in progress with a fake Derived", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.d.attempts["FD-3fa2/SDD-001"] = true
		if it := w.items()[0]; it.Status.Value != StatusInProgress {
			t.Fatalf("item %+v", it)
		}
	})
	t.Run("closed only through a fake Derived", func(t *testing.T) {
		w := newLW(t)
		w.world()
		if it := w.items()[0]; it.Status.Value == StatusClosed {
			t.Fatal("stored-only listing must never be closed")
		}
		w.d.archived["fd:FD-3fa2"] = archItem{hex64('1'), StatusClosed}
		if it := w.items()[0]; it.Status.Value != StatusClosed {
			t.Fatalf("item %+v", it)
		}
	})
	t.Run("complete through a fake Derived", func(t *testing.T) {
		w := newLW(t)
		w.world()
		sdd2 := Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-002"}
		w.must(w.trans(sdd2, StatusCancelled, actorA, "unneeded", nil, at(7)))
		w.d.finalized["FD-3fa2/SDD-001"] = true
		if it := w.items()[0]; it.Status.Value != StatusComplete {
			t.Fatalf("item %+v", it)
		}
		if it := w.sddItems()[0]; it.Status.Value != StatusFinalized {
			t.Fatalf("sdd %+v", it)
		}
	})
	t.Run("invalid pairs are listed as unknown", func(t *testing.T) {
		w := newLW(t)
		w.world()
		if err := os.MkdirAll(filepath.Join(w.root, ".forgia/fd/FD-empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		w.writeFile(".forgia/fd/FD-bad/FD-bad.json", "{not json")
		got := w.items()
		if len(got) != 3 {
			t.Fatalf("items: %+v", got)
		}
		for _, it := range got {
			switch it.Ref.FD {
			case "FD-bad", "FD-empty":
				if it.Valid || it.Status.Value != StatusUnknown || len(it.Status.Flags) != 1 || it.Status.Flags[0] != FlagInvalid {
					t.Fatalf("%s: %+v", it.Ref.FD, it)
				}
			default:
				if !it.Valid {
					t.Fatalf("valid pair listed invalid: %+v", it)
				}
			}
		}
		if got[0].Ref.FD != "FD-3fa2" || got[1].Ref.FD != "FD-bad" || got[2].Ref.FD != "FD-empty" {
			t.Fatalf("not sorted: %v %v %v", got[0].Ref, got[1].Ref, got[2].Ref)
		}
	})
	t.Run("missing lifecycle is invalid", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.remove(".forgia/fd/FD-3fa2/lifecycle.json")
		if it := w.items()[0]; it.Valid || it.Status.Value != StatusUnknown {
			t.Fatalf("item %+v", it)
		}
	})
	t.Run("cap", func(t *testing.T) {
		w := newLW(t)
		old := maxPairedFeatures
		maxPairedFeatures = 2
		t.Cleanup(func() { maxPairedFeatures = old })
		for _, id := range []string{"FD-a", "FD-b"} {
			if err := os.MkdirAll(filepath.Join(w.root, ".forgia/fd", id), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if got := w.items(); len(got) != 2 {
			t.Fatalf("at the cap: %v", got)
		}
		if err := os.MkdirAll(filepath.Join(w.root, ".forgia/fd/FD-c"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := ListFDs(context.Background(), w.s, w.ev)
		if vault.CodeOf(err) != vault.CodeInvalidInput || !strings.Contains(err.Error(), "more than 2 paired features") {
			t.Fatalf("over the cap: %v", err)
		}
	})
	t.Run("derived failure fails closed", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.d.fail["Archived"] = errDerived
		if _, err := ListFDs(context.Background(), w.s, w.ev); err == nil {
			t.Fatal("a Derived error must fail the listing")
		}
	})
	t.Run("env without validator", func(t *testing.T) {
		w := newLW(t)
		if _, err := ListFDs(context.Background(), w.s, Env{}); err == nil {
			t.Fatal("env without validator must fail")
		}
		if _, err := ListSDDs(context.Background(), w.s, Env{}, "FD-3fa2"); err == nil {
			t.Fatal("env without validator must fail")
		}
	})
	t.Run("conflict entry fails", func(t *testing.T) {
		w := newLW(t)
		w.writeFile(".forgia/fd/FD-file", "x")
		if _, err := ListFDs(context.Background(), w.s, w.ev); vault.CodeOf(err) != vault.CodeConflict {
			t.Fatalf("got %v", err)
		}
	})
}

func TestSurfaceListSDDs(t *testing.T) {
	t.Run("planned and ready", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.readySDD(sddRef)
		got := w.sddItems()
		if len(got) != 2 || got[0].Ref.SDD != "SDD-001" || got[0].Status.Value != StatusReady || got[1].Status.Value != StatusPlanned {
			t.Fatalf("items %+v", got)
		}
	})
	t.Run("in progress with the flag when the approval is stale", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.readySDD(sddRef)
		w.d.attempts["FD-3fa2/SDD-001"] = true
		in := sdd1Input()
		in["goal"] = "a different goal"
		if _, err := w.update(sddRef, in, actorA, at(8)); err != nil {
			t.Fatal(err)
		}
		it := w.sddItems()[0]
		if it.Status.Value != StatusInProgress || len(it.Status.Flags) != 1 || it.Status.Flags[0] != FlagApprovalStale {
			t.Fatalf("item %+v", it)
		}
	})
	t.Run("invalid SDD pair", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.writeFile(".forgia/fd/FD-3fa2/sdd/SDD-009/SDD-009.json", "[]")
		var bad Item
		for _, it := range w.sddItems() {
			if it.Ref.SDD == "SDD-009" {
				bad = it
			}
		}
		if bad.Valid || bad.Status.Value != StatusUnknown {
			t.Fatalf("item %+v", bad)
		}
	})
	t.Run("no sdd folder", func(t *testing.T) {
		w := newLW(t)
		if _, err := w.createFD(fdInputLC()); err != nil {
			t.Fatal(err)
		}
		if got := w.sddItems(); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("bad fd id", func(t *testing.T) {
		w := newLW(t)
		if _, err := ListSDDs(context.Background(), w.s, w.ev, "bad"); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Fatalf("got %v", err)
		}
	})
}

func TestNewEnvAndPairedSource(t *testing.T) {
	env, err := NewEnv(forgia.SchemasFS(), nil)
	if err != nil || env.Validator == nil || env.Derived == nil || env.Checks == nil {
		t.Fatalf("NewEnv: %+v %v", env, err)
	}
	if _, err := NewEnv(fstest.MapFS{}, nil); err == nil {
		t.Fatal("an empty schema set must fail")
	}
	if _, err := NewEnv(fstest.MapFS{"x.schema.json": {Data: []byte("{")}}, nil); err == nil {
		t.Fatal("an invalid schema must fail")
	}

	w := newLW(t)
	w.world()
	src := NewPairedSource(w.s, w.ev)
	fds, err := src.PairedFDs(context.Background())
	if err != nil || len(fds) != 1 || fds[0].ID != "FD-3fa2" || fds[0].Status != vault.FDApproved ||
		fds[0].Author != "planner" || !filepath.IsAbs(fds[0].FilePath) || vault.LayoutOf(fds[0].FilePath) != vault.LayoutPaired {
		t.Fatalf("PairedFDs: %+v %v", fds, err)
	}
	sdds, err := src.PairedSDDs(context.Background(), "FD-3fa2")
	if err != nil || len(sdds) != 2 || sdds[0].FD != "FD-3fa2" || sdds[0].Status != vault.SDDPlanned || vault.LayoutOf(sdds[0].FilePath) != vault.LayoutPaired {
		t.Fatalf("PairedSDDs: %+v %v", sdds, err)
	}
	bad := NewPairedSource(w.s, Env{})
	if _, err := bad.PairedFDs(context.Background()); err == nil {
		t.Fatal("source without validator must fail")
	}
	if _, err := bad.PairedSDDs(context.Background(), "FD-3fa2"); err == nil {
		t.Fatal("source without validator must fail")
	}
	// The vault of this project works through OpenWithPaired.
	v, err := vault.OpenWithPaired(w.root, src)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v.ListFDs(context.Background()); err != nil || len(got) != 1 {
		t.Fatalf("vault listing: %v %v", got, err)
	}
}
