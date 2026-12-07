package archive

import (
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/vault"
)

// archiveSpec describes a test-only archive build. There is no journal, no
// Pack and no recovery here: only the production functions of the read side
// (Collect, WritePack, VerifyPack, NewPackIndex/CreateIndex, NewCatalogItem/
// CreateItem) run, in a fixed order with fixed txn names and times.
type archiveSpec struct {
	Items []Identity // packed in this order; sequences are assigned in call order
	Lim   Limits     // lowered limits split the packs
	Prune bool       // remove the active files afterwards with a plain Tx.Remove
	At    time.Time  // pack time (zero: the world clock)
}

type archiveResult struct {
	Txn   string
	Packs []string
	Items []CatalogItem
}

func (w *world) nextTxn() string {
	w.txnSeq++
	return fmt.Sprintf("tx-20261205T101500Z-%08x", w.txnSeq)
}

func (w *world) nextPack() string {
	w.packSeq++
	return fmt.Sprintf("pack-20261205-%08x", w.packSeq)
}

// buildArchive packs the given active identities (see archiveSpec).
func buildArchive(t *testing.T, w *world, spec archiveSpec) archiveResult {
	t.Helper()
	lim, err := spec.Lim.resolve()
	if err != nil {
		t.Fatal(err)
	}
	sel := NewSelection(spec.Items...)
	type packed struct {
		c   *Candidate
		rev string
		seq int
	}
	var items []packed
	for _, id := range spec.Items {
		c, err := Collect(ctx(), w.s, w.s, w.k, id, sel)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Blockers) > 0 {
			t.Fatalf("%s is not packable: %+v", id.Base(), c.Blockers)
		}
		rev, err := ManifestOf(c).Revision()
		if err != nil {
			t.Fatal(err)
		}
		prev, err := ReadCatalog(ctx(), w.s, w.k, id)
		if err != nil {
			t.Fatal(err)
		}
		seq := 1
		for _, p := range prev {
			if p.Sequence >= seq {
				seq = p.Sequence + 1
			}
		}
		items = append(items, packed{c, rev, seq})
	}
	at := spec.At
	if at.IsZero() {
		at = modTime
	}
	res := archiveResult{Txn: w.nextTxn()}
	// split into packs: items are never split
	var groups [][]packed
	var cur []packed
	members, bytes := 0, int64(0)
	for _, it := range items {
		var size int64
		for _, f := range it.c.Files {
			size += f.Size
		}
		if len(it.c.Files) > lim.MaxMembers || size > lim.MaxTotalBytes {
			t.Fatalf("%s does not fit one pack", it.c.Identity.Base())
		}
		if len(cur) > 0 && (members+len(it.c.Files) > lim.MaxMembers || bytes+size > lim.MaxTotalBytes) {
			groups = append(groups, cur)
			cur, members, bytes = nil, 0, 0
		}
		cur = append(cur, it)
		members += len(it.c.Files)
		bytes += size
	}
	if len(cur) > 0 {
		groups = append(groups, cur)
	}
	for _, g := range groups {
		name := w.nextPack()
		var ms []PackWriteMember
		for _, it := range g {
			for _, f := range it.c.Files {
				f := f
				ms = append(ms, PackWriteMember{Member: memberName(it.rev, f.LogicalPath), LogicalPath: f.LogicalPath, SHA256: f.SHA256, Size: f.Size,
					Open: func() (io.ReadCloser, error) {
						h, err := openFile(ctx(), w.s, w.k, "builder.open", f.Rel, MaxMemberBytes)
						if err != nil {
							return nil, err
						}
						return io.NopCloser(io.NewSectionReader(h, 0, h.Size())), nil
					}})
			}
		}
		err := w.lock(func(tx *vault.Tx) error {
			if err := tx.Mkdir(ctx(), archiveDir); err != nil {
				return err
			}
			_, err := tx.CreateStream(ctx(), PackRel(name), MaxPackBytes, "", func(wr io.Writer) error {
				_, err := WritePack(wr, ms, at, spec.Lim)
				return err
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		info, err := VerifyPack(ctx(), w.s, w.k, PackRel(name), PackExpect{}, spec.Lim)
		if err != nil {
			t.Fatal(err)
		}
		ix, err := NewPackIndex(name, info.SHA256, info.Size, res.Txn, tm, info.Members)
		if err != nil {
			t.Fatal(err)
		}
		w.must(w.lock(func(tx *vault.Tx) error { return CreateIndex(tx, ix) }))
		res.Packs = append(res.Packs, name)
	}
	for _, it := range items {
		var files []File
		for _, f := range it.c.Files {
			files = append(files, File{LogicalPath: f.LogicalPath, SHA256: f.SHA256, Size: f.Size})
		}
		ci, err := NewCatalogItem(it.c.Identity, it.rev, it.seq, it.c.Terminal, it.c.ContractRevision, tm, res.Txn, files)
		if err != nil {
			t.Fatal(err)
		}
		w.must(w.lock(func(tx *vault.Tx) error { return CreateItem(tx, ci) }))
		res.Items = append(res.Items, ci)
	}
	if spec.Prune {
		for _, it := range items {
			w.removeActive(it.c)
		}
	}
	return res
}

// removeActive removes a candidate's files with a plain Tx.Remove and then the
// directories left empty (the real prune belongs to the transactions).
func (w *world) removeActive(c *Candidate) {
	w.t.Helper()
	w.must(w.lock(func(tx *vault.Tx) error {
		dirs := map[string]bool{}
		for _, f := range c.Files {
			if err := tx.Remove(ctx(), f.Rel, f.SHA256, MaxMemberBytes, false); err != nil {
				return err
			}
			for d := path.Dir(f.Rel); strings.Count(d, "/") >= 2; d = path.Dir(d) {
				dirs[d] = true
			}
		}
		var list []string
		for d := range dirs {
			list = append(list, d)
		}
		// deepest first
		for i := range list {
			for j := i + 1; j < len(list); j++ {
				if len(list[j]) > len(list[i]) {
					list[i], list[j] = list[j], list[i]
				}
			}
		}
		for _, d := range list {
			if err := tx.RemoveEmptyDir(ctx(), d); err != nil && vault.CodeOf(err) != vault.CodeConflict {
				return err
			}
		}
		return nil
	}))
}

// plantPack writes a hostile or arbitrary pack and, when ix is not nil, its
// index (valid or not: raw bytes). The pack bytes are written as given.
func plantPackFile(t *testing.T, w *world, name string, data []byte) {
	t.Helper()
	writeFile(t, w.root, PackRel(name), data)
}

func plantIndex(t *testing.T, w *world, ix PackIndex) {
	t.Helper()
	w.must(w.lock(func(tx *vault.Tx) error { return CreateIndex(tx, ix) }))
}

// plantItem creates a catalog item through the production writer.
func plantItem(t *testing.T, w *world, it CatalogItem) {
	t.Helper()
	w.must(w.lock(func(tx *vault.Tx) error { return CreateItem(tx, it) }))
}

// retireForTest moves a pack's index first and then the pack to retired/<txn>/,
// as the retire step of a repack does (index before pack).
func retireForTest(t *testing.T, w *world, pack string) {
	t.Helper()
	txn := w.nextTxn()
	w.must(w.lock(func(tx *vault.Tx) error {
		if err := tx.RenameNoReplace(ctx(), IndexRel(pack), retiredDir+"/"+txn+"/"+pack+".index.json"); err != nil {
			return err
		}
		return tx.RenameNoReplace(ctx(), PackRel(pack), retiredDir+"/"+txn+"/"+pack+".zip")
	}))
}

// archivedWorld builds the common scenario: a closed paired FD (SDD-001
// finalized, SDD-002 cancelled) and a closed legacy FD with a threat model,
// archived into packs (lowered limits split them), files pruned or kept. The
// scenario is built once per process and copied for every test.
func archivedWorld(t *testing.T, lim Limits, prune bool) (*world, archiveResult) {
	t.Helper()
	key := fmt.Sprintf("%+v/%v", lim, prune)
	cacheMu.Lock()
	cw, ok := cacheMap[key]
	if !ok {
		root, err := os.MkdirTemp("", "archive-world-")
		if err != nil {
			cacheMu.Unlock()
			t.Fatal(err)
		}
		master := newWorldAt(t, root)
		master.closedFD()
		master.legacyFD("FD-0007", "closed", "done", "cancelled")
		writeFile(t, master.root, ".forgia/fd/FD-0007-threat-model.md", legacyMD("FD-0007-tm", "Threat model", "closed"))
		ids := []Identity{master.idSDD(sdd1), master.idSDD(sdd2), master.idFD(), {Kind: KindLegacyFD, ID: "FD-0007"}}
		res := buildArchive(t, master, archiveSpec{Items: ids, Lim: lim, Prune: prune})
		_ = master.s.Close()
		cw = &cachedWorld{dir: root, res: res, clock: master.clock, packSeq: master.packSeq, txnSeq: master.txnSeq}
		cacheMap[key] = cw
	}
	cacheMu.Unlock()
	dst := t.TempDir()
	copyTree(t, cw.dir, dst)
	s, err := vault.OpenStore(dst)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	w := openWorld(t, s, s.RootPath())
	w.clock, w.packSeq, w.txnSeq = cw.clock, cw.packSeq, cw.txnSeq
	return w, cw.res
}

// newWorldAt is newWorld over a given empty directory (not removed by the test).
func newWorldAt(t *testing.T, root string) *world {
	t.Helper()
	s, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.InitVault(ctx(), forgia.VaultTemplateFS(), "Demo", "en")
	if err != nil || !res.Created {
		t.Fatalf("init vault: %+v %v", res, err)
	}
	w := openWorld(t, s, s.RootPath())
	writeFile(t, w.root, guidelineRel, []byte("rule: one\n"))
	writeFile(t, w.root, ".forgia/constitution.md", []byte("Constitution used by the archive tests.\n"))
	writeFile(t, w.root, ".forgia/guardrails/deny.toml", []byte("[write]\npatterns = [\"*.pem\", \"secrets/**\"]\n"))
	return w
}
