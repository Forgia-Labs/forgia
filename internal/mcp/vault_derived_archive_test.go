package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// plantArchived archives the active folder rel (relative to the project root)
// of an SDD or FD as a catalog item and prunes it: the pack itself is not
// needed, the catalog Derived reads the catalog only.
func plantArchived(t *testing.T, w *recWorld, id archive.Identity, terminal string) string {
	t.Helper()
	var dir string
	var shallow bool
	if id.Kind == archive.KindSDD {
		dir = ".forgia/fd/" + id.FD + "/sdd/" + id.ID
	} else {
		dir, shallow = ".forgia/fd/"+id.ID, true
	}
	var files []archive.File
	err := filepath.WalkDir(filepath.Join(w.root, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if shallow && p != filepath.Join(w.root, dir) {
				return filepath.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(filepath.Join(w.root, ".forgia"), p)
		h := sha256.Sum256(b)
		files = append(files, archive.File{LogicalPath: filepath.ToSlash(rel), SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].LogicalPath < files[j].LogicalPath })
	m := archive.Manifest{Kind: id.Kind, ID: id.ID, FD: id.FD, Files: files}
	rev, err := m.Revision()
	if err != nil {
		t.Fatal(err)
	}
	crev := strings.Repeat("c", 64)
	it, err := archive.NewCatalogItem(id, rev, 1, terminal, crev, "2026-12-05T10:15:00Z", "tx-20261205T101500Z-00000001", files)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ord.store.WithLock(context.Background(), func(tx *vault.Tx) error { return archive.CreateItem(tx, it) }); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(w.root, dir)); err != nil {
		t.Fatal(err)
	}
	return rev
}

// dependentWorld has SDD-001 and SDD-002, SDD-002 requiring SDD-001 finalized.
func dependentWorld(t *testing.T) *recWorld {
	t.Helper()
	w := newWorld(t)
	w.createFD(recFD)
	w.approveFD(recFD)
	w.createSDD(recFD, "SDD-001")
	doc := sddContract(recFD, "SDD-002")
	doc["dependencies"] = []any{map[string]any{"sdd": "SDD-001", "requires": "finalized"}}
	mustOK(t, call(t, w.ord, "contract_create", map[string]any{
		"kind": "sdd", "fd": recFD, "id": "SDD-002", "contract": doc, "rationale": "Because.", "actor": plannerActor}))
	w.readySDD(recFD, "SDD-001")
	w.readySDD(recFD, "SDD-002")
	return &recWorld{w}
}

func (w *recWorld) states(t *testing.T) []contract.SDDState {
	t.Helper()
	env, err := w.ord.env()
	if err != nil {
		t.Fatal(err)
	}
	pair, err := contract.Load(context.Background(), w.ord.store, env.Validator, contract.Ref{Kind: vault.DocFD, FD: recFD})
	if err != nil {
		t.Fatal(err)
	}
	st, err := contract.CollectSDDStates(context.Background(), w.ord.store, env, pair)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestWiringArchivedSDDIsFinalizedAndFDCloses(t *testing.T) {
	w := dependentWorld(t)
	dec := w.accept("SDD-001", "a-1", "")
	mustOK(t, w.finalize("SDD-001", "a-1", dec))
	rev := plantArchived(t, w, archive.Identity{Kind: archive.KindSDD, FD: recFD, ID: "SDD-001"}, "finalized")

	var s1 *contract.SDDState
	st := w.states(t)
	for i := range st {
		if st[i].ID == "SDD-001" {
			s1 = &st[i]
		}
	}
	if s1 == nil || s1.Status.Value != contract.StatusFinalized || s1.ItemRevision != rev || s1.ArchivedTerminal != "finalized" {
		t.Fatalf("archived SDD state: %+v", s1)
	}
	// requires: finalized is resolved from the archive and the bundle shows the item revision
	exp := mustOK(t, call(t, w.ord, "contract_export", kv("fd", recFD, "id", "SDD-002")))
	var bundle struct {
		Dependencies []map[string]any `json:"dependencies"`
	}
	if err := json.Unmarshal([]byte(exp["bundle_json"].(string)), &bundle); err != nil {
		t.Fatal(err)
	}
	if len(bundle.Dependencies) != 1 || bundle.Dependencies[0]["source"] != "archive" ||
		bundle.Dependencies[0]["state"] != "finalized" || bundle.Dependencies[0]["item_revision"] != rev {
		t.Fatalf("bundle dependencies: %v", bundle.Dependencies)
	}
	// the other SDD is cancelled: the FD is complete and closes with SDD-001 archived and pruned
	ref := sddRefArgs(recFD, "SDD-002")
	mustOK(t, call(t, w.ord, "lifecycle_set", merge(ref, kv("to", "cancelled", "expected_revision", w.lifecycleRev(ref), "actor", plannerActor, "reason", "not needed"))))
	got := mustOK(t, call(t, w.ord, "contract_get", fdRefArgs(recFD)))["status"].(map[string]any)["value"]
	if got != "complete" {
		t.Fatalf("FD status %v", got)
	}
	fref := fdRefArgs(recFD)
	mustOK(t, call(t, w.ord, "lifecycle_set", merge(fref, kv("to", "closed", "expected_revision", w.lifecycleRev(fref), "actor", plannerActor))))
	// archived IDs are occupied for allocation
	wantErr(t, call(t, w.ord, "contract_create", map[string]any{
		"kind": "sdd", "fd": recFD, "id": "SDD-001", "contract": sddContract(recFD, "SDD-001"), "rationale": "again", "actor": plannerActor}), "conflict")
	plantArchived(t, w, archive.Identity{Kind: archive.KindFD, ID: recFD}, "closed")
	wantErr(t, call(t, w.ord, "contract_create", map[string]any{
		"kind": "fd", "id": recFD, "contract": fdContract(recFD), "rationale": "again", "actor": plannerActor}), "conflict")
}

func TestWiringArchivedCancelledDoesNotSatisfyRequiresFinalized(t *testing.T) {
	w := dependentWorld(t)
	ref := sddRefArgs(recFD, "SDD-001")
	mustOK(t, call(t, w.ord, "lifecycle_set", merge(ref, kv("to", "cancelled", "expected_revision", w.lifecycleRev(ref), "actor", plannerActor, "reason", "dropped"))))
	rev := plantArchived(t, w, archive.Identity{Kind: archive.KindSDD, FD: recFD, ID: "SDD-001"}, "cancelled")
	tr := call(t, w.ord, "contract_export", kv("fd", recFD, "id", "SDD-002"))
	if tr.isError {
		t.Fatalf("export: %v", tr.data)
	}
	var bundle struct {
		Dependencies []map[string]any `json:"dependencies"`
	}
	if err := json.Unmarshal([]byte(tr.data["bundle_json"].(string)), &bundle); err != nil {
		t.Fatal(err)
	}
	d := bundle.Dependencies[0]
	if d["state"] == "finalized" || d["state"] != "cancelled" || d["source"] != "archive" || d["item_revision"] != rev {
		t.Fatalf("a cancelled archived dependency must not read as finalized: %v", d)
	}
	st := w.states(t)
	for _, s := range st {
		if s.ID == "SDD-001" && s.Status.Value == contract.StatusFinalized {
			t.Fatalf("archived cancelled SDD counts finalized: %+v", s)
		}
	}
}

// The wiring differs from the StoredOnly wiring only by the third argument:
// the records answers are the same and Archived comes from the catalog.
func TestWiringDerivedIsRecordsOverCatalog(t *testing.T) {
	w := dependentWorld(t)
	d, ok := w.ord.derived().(*records.Derived)
	if !ok {
		t.Fatalf("derived() is %T", w.ord.derived())
	}
	plain := records.NewDerived(w.ord.store, mustRecSchemas(t, w.ord), contract.StoredOnly{})
	for _, id := range []string{"SDD-001", "SDD-002"} {
		a1, _ := d.AttemptsPresent(recFD, id)
		a2, _ := plain.AttemptsPresent(recFD, id)
		f1, _ := d.Finalized(recFD, id)
		f2, _ := plain.Finalized(recFD, id)
		if a1 != a2 || f1 != f2 {
			t.Fatalf("%s: records answers differ", id)
		}
	}
	if _, _, ok, err := plain.Archived("sdd:" + recFD + "/SDD-001"); err != nil || ok {
		t.Fatalf("StoredOnly Archived: %v %v", ok, err)
	}
	if _, _, ok, err := d.Archived("sdd:" + recFD + "/SDD-001"); err != nil || ok {
		t.Fatalf("empty catalog Archived: %v %v", ok, err)
	}
	if _, _, _, err := d.Archived("sdd:" + recFD + "/SDD-001@" + strings.Repeat("a", 64)); err == nil {
		t.Fatal("an identity with @ is invalid")
	}
}

func mustRecSchemas(t *testing.T, p *VaultProvider) *records.Schemas {
	t.Helper()
	sc, err := p.recordSchemas()
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// The archive schemas are compiled once per process, however many times
// derived() runs.
func TestWiringArchiveSchemasCompiledOnce(t *testing.T) {
	w := dependentWorld(t)
	for i := 0; i < 5; i++ {
		_ = w.ord.derived()
		_ = w.auth.derived()
	}
	if _, err := archiveSchemas(); err != nil {
		t.Fatal(err)
	}
	if n := archiveSchemasBuilds.Load(); n != 1 {
		t.Fatalf("archive schemas compiled %d times", n)
	}
}
