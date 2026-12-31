package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	forgia "github.com/forgia-labs/forgia"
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

// archiveAndPrune plants the catalog item of the SDD folder and removes the
// folder (the catalog Derived reads the catalog only, no pack is needed).
func (p *cliProject) archiveAndPrune(fd, sdd, terminal string) string {
	p.t.Helper()
	root := filepath.Join(p.dir, ".forgia", "fd", fd, "sdd", sdd)
	var files []archive.File
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(filepath.Join(p.dir, ".forgia"), path)
		h := sha256.Sum256(b)
		files = append(files, archive.File{LogicalPath: filepath.ToSlash(rel), SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))})
		return nil
	})
	if err != nil {
		p.t.Fatal(err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].LogicalPath < files[j].LogicalPath })
	id := archive.Identity{Kind: archive.KindSDD, FD: fd, ID: sdd}
	rev, err := archive.Manifest{Kind: id.Kind, ID: id.ID, FD: id.FD, Files: files}.Revision()
	if err != nil {
		p.t.Fatal(err)
	}
	it, err := archive.NewCatalogItem(id, rev, 1, terminal, strings.Repeat("c", 64), "2026-12-05T10:15:00Z", "tx-20261205T101500Z-00000001", files)
	if err != nil {
		p.t.Fatal(err)
	}
	store, err := vault.OpenStore(p.dir)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.WithLock(context.Background(), func(tx *vault.Tx) error { return archive.CreateItem(tx, it) }); err != nil {
		p.t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		p.t.Fatal(err)
	}
	return rev
}

func (p *cliProject) cancel(fd, sdd string) {
	p.t.Helper()
	p.advance(1)
	res := p.run("", with([]string{"lifecycle", "set", fd, sdd, "--to", "cancelled", "--reason", "not needed", "--expected-revision", p.lifecycleRev(fd, sdd)}, planner...)...)
	if res.exit != 0 {
		p.t.Fatalf("cancel: %v", res)
	}
}

// With the real derived(), archived and pruned SDDs count as finalized and
// cancelled in the effective FD status, the FD closes, and an archived ID stays occupied.
func TestWiringArchivedSDDsLetTheFDClose(t *testing.T) {
	p := newCLIProject(t)
	p.createFD("FD-t1")
	p.approve("FD-t1")
	p.createSDD("FD-t1", "SDD-001")
	p.createSDD("FD-t1", "SDD-002")
	p.cancel("FD-t1", "SDD-002")
	p.archiveAndPrune("FD-t1", "SDD-001", "finalized")
	rev2 := p.archiveAndPrune("FD-t1", "SDD-002", "cancelled")

	d := openDerivedFor(t, p)
	rev, term, ok, err := d.Archived("sdd:FD-t1/SDD-002")
	if err != nil || !ok || term != "cancelled" || rev != rev2 {
		t.Fatalf("Archived: %q %q %v %v", rev, term, ok, err)
	}
	p.advance(1)
	res := p.run("", with([]string{"lifecycle", "set", "FD-t1", "--to", "closed", "--expected-revision", p.lifecycleRev("FD-t1")}, planner...)...)
	if res.exit != 0 {
		t.Fatalf("close FD with archived SDDs: %v", res)
	}
	// the archived ID is occupied
	p.writeJSON("sdd-again.json", sddDoc("FD-t1", "SDD-001"))
	again := p.run("", with([]string{"contract", "create", "FD-t1", "SDD-001", "--contract", "sdd-again.json", "--rationale", "again"}, planner...)...)
	if again.exit == 0 {
		t.Fatalf("an archived SDD id must not be created again: %v", again)
	}
}

func openDerivedFor(t *testing.T, p *cliProject) contract.Derived {
	t.Helper()
	store, err := vault.OpenStore(p.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sc, err := records.NewSchemas(forgia.SchemasFS())
	if err != nil {
		t.Fatal(err)
	}
	return derived(store, sc)
}

// derived() is the records Derived over the catalog Derived (it differs from
// the StoredOnly wiring only by the third argument) and the archive schemas
// compile once per process.
func TestWiringDerivedIsRecordsOverCatalog(t *testing.T) {
	p := newCLIProject(t)
	p.createFD("FD-t1")
	store, err := vault.OpenStore(p.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sc, err := records.NewSchemas(forgia.SchemasFS())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		d := derived(store, sc)
		if _, ok := d.(*records.Derived); !ok {
			t.Fatalf("derived() is %T", d)
		}
	}
	if _, err := newKit(store, nil); err != nil {
		t.Fatal(err)
	}
	if n := archiveSchemasBuilds.Load(); n != 1 {
		t.Fatalf("archive schemas compiled %d times", n)
	}
	plain := records.NewDerived(store, sc, contract.StoredOnly{})
	d := derived(store, sc)
	a1, e1 := plain.AttemptsPresent("FD-t1", "SDD-001")
	a2, e2 := d.AttemptsPresent("FD-t1", "SDD-001")
	if a1 != a2 || (e1 == nil) != (e2 == nil) {
		t.Fatal("records answers differ from the StoredOnly wiring")
	}
	if _, _, ok, err := d.Archived("fd:FD-t1"); err != nil || ok {
		t.Fatalf("empty catalog: %v %v", ok, err)
	}
	if _, _, _, err := d.Archived("bogus"); err == nil {
		t.Fatal("a malformed identity is invalid input")
	}
}
