package archive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func itemFiles(id Identity, tag byte) []File {
	switch id.Kind {
	case KindSDD:
		return []File{
			{LogicalPath: "fd/" + id.FD + "/sdd/" + id.ID + "/" + id.ID + ".json", SHA256: hex64(tag), Size: 10},
			{LogicalPath: "fd/" + id.FD + "/sdd/" + id.ID + "/attempts/a-1/attempt.json", SHA256: hex64(tag + 1), Size: 20},
		}
	case KindFD:
		return []File{{LogicalPath: "fd/" + id.ID + "/" + id.ID + ".json", SHA256: hex64(tag), Size: 10}}
	}
	return []File{
		{LogicalPath: "fd/" + id.ID + ".md", SHA256: hex64(tag), Size: 10},
		{LogicalPath: "fd/" + id.ID + "-threat-model.md", SHA256: hex64(tag + 1), Size: 5},
		{LogicalPath: "sdd/" + id.ID + "/SDD-001.md", SHA256: hex64(tag + 2), Size: 7},
	}
}

func synth(t testing.TB, id Identity, seq int, terminal string, tag byte) CatalogItem {
	t.Helper()
	files := itemFiles(id, tag)
	rev, err := Manifest{Kind: id.Kind, ID: id.ID, FD: id.FD, Files: files}.Revision()
	if err != nil {
		t.Fatal(err)
	}
	contractRev := hex64('c')
	if id.Kind == KindLegacyFD {
		contractRev = ""
	}
	it, err := NewCatalogItem(id, rev, seq, terminal, contractRev, tm, txn1, files)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

var (
	idSDD = Identity{Kind: KindSDD, FD: "FD-3fa2", ID: "SDD-001"}
	idFD  = Identity{Kind: KindFD, ID: "FD-3fa2"}
	idLeg = Identity{Kind: KindLegacyFD, ID: "FD-0007"}
)

func TestNewCatalogItemKindsAndRoundTrip(t *testing.T) {
	sc := testSchemas(t)
	for _, c := range []struct {
		id   Identity
		term string
	}{{idSDD, "finalized"}, {idSDD, "cancelled"}, {idFD, "closed"}, {idFD, "rejected"}, {idFD, "abandoned"}, {idLeg, "closed"}, {idLeg, "rejected"}, {idLeg, "abandoned"}} {
		it := synth(t, c.id, 1, c.term, 'a')
		b, err := MarshalItem(it)
		if err != nil {
			t.Fatal(err)
		}
		if is := sc.Validate(SchemaCatalogItem, b); len(is) != 0 {
			t.Fatalf("%s: marshalled item fails the schema: %+v", c.id.Base(), is)
		}
		got, err := ParseItem(sc, ItemRel(c.id, it.ItemRevision), b)
		if err != nil {
			t.Fatalf("%s: %v", c.id.Base(), err)
		}
		b2, _ := MarshalItem(*got)
		if !bytes.Equal(b, b2) {
			t.Errorf("%s: round trip changes the bytes", c.id.Base())
		}
		if got.Identity != c.id.Base() || ItemIdentity(*got).Revision != it.ItemRevision {
			t.Errorf("identity %+v", got)
		}
	}
	if ItemRel(idSDD, hex64('a')) != ".forgia/archive/catalog/sdd/FD-3fa2/SDD-001/"+hex64('a')+".json" ||
		ItemRel(idFD, hex64('a')) != ".forgia/archive/catalog/fd/FD-3fa2/"+hex64('a')+".json" ||
		ItemRel(idLeg, hex64('a')) != ".forgia/archive/catalog/legacy-fd/FD-0007/"+hex64('a')+".json" {
		t.Error("ItemRel")
	}
}

func TestNewCatalogItemRefusals(t *testing.T) {
	files := itemFiles(idSDD, 'a')
	rev, _ := Manifest{Kind: KindSDD, ID: "SDD-001", FD: "FD-3fa2", Files: files}.Revision()
	mk := func(mut func(*CatalogItem)) error {
		it := synth(t, idSDD, 1, "finalized", 'a')
		mut(&it)
		_, err := MarshalItem(it)
		return err
	}
	cases := []struct {
		name string
		do   func() error
		rule string
	}{
		{"revision is not the manifest digest", func() error {
			_, err := NewCatalogItem(idSDD, hex64('f'), 1, "finalized", hex64('c'), tm, txn1, files)
			return err
		}, "catalog_revision"},
		{"sequence 0", func() error {
			_, err := NewCatalogItem(idSDD, rev, 0, "finalized", hex64('c'), tm, txn1, files)
			return err
		}, "catalog_sequence"},
		{"fd terminal for an sdd", func() error {
			_, err := NewCatalogItem(idSDD, rev, 1, "closed", hex64('c'), tm, txn1, files)
			return err
		}, "catalog_terminal"},
		{"sdd terminal for an fd", func() error {
			_, err := NewCatalogItem(idFD, rev, 1, "finalized", hex64('c'), tm, txn1, itemFiles(idFD, 'a'))
			return err
		}, "catalog_terminal"},
		{"sdd without contract revision", func() error { _, err := NewCatalogItem(idSDD, rev, 1, "finalized", "", tm, txn1, files); return err }, "catalog_identity"},
		{"legacy with contract revision", func() error {
			_, err := NewCatalogItem(idLeg, rev, 1, "closed", hex64('c'), tm, txn1, itemFiles(idLeg, 'a'))
			return err
		}, "catalog_identity"},
		{"bad time", func() error {
			_, err := NewCatalogItem(idSDD, rev, 1, "finalized", hex64('c'), "x", txn1, files)
			return err
		}, "catalog_identity"},
		{"bad txn", func() error {
			_, err := NewCatalogItem(idSDD, rev, 1, "finalized", hex64('c'), tm, "x", files)
			return err
		}, "catalog_identity"},
		{"no files", func() error {
			_, err := NewCatalogItem(idSDD, rev, 1, "finalized", hex64('c'), tm, txn1, nil)
			return err
		}, "catalog_sorted"},
		{"unknown kind", func() error {
			_, err := NewCatalogItem(Identity{Kind: "x", ID: "FD-1"}, rev, 1, "closed", "", tm, txn1, files)
			return err
		}, "catalog_identity"},
		{"invalid id", func() error {
			_, err := NewCatalogItem(Identity{Kind: KindFD, ID: "bad"}, rev, 1, "closed", hex64('c'), tm, txn1, files)
			return err
		}, "catalog_identity"},
		{"path outside the item roots", func() error {
			f := append(append([]File{}, files...), File{LogicalPath: "fd/FD-9999/x.md", SHA256: hex64('a'), Size: 1})
			r, _ := Manifest{Kind: KindSDD, ID: "SDD-001", FD: "FD-3fa2", Files: f}.Revision()
			_, err := NewCatalogItem(idSDD, r, 1, "finalized", hex64('c'), tm, txn1, f)
			return err
		}, "catalog_scope"},
		{"deep fd file", func() error {
			f := []File{{LogicalPath: "fd/FD-3fa2/sub/x.md", SHA256: hex64('a'), Size: 1}}
			r, _ := Manifest{Kind: KindFD, ID: "FD-3fa2", Files: f}.Revision()
			_, err := NewCatalogItem(idFD, r, 1, "closed", hex64('c'), tm, txn1, f)
			return err
		}, "catalog_scope"},
		{"invalid path", func() error {
			f := []File{{LogicalPath: "fd/FD-3fa2/../x.md", SHA256: hex64('a'), Size: 1}}
			r, _ := Manifest{Kind: KindFD, ID: "FD-3fa2", Files: f}.Revision()
			_, err := NewCatalogItem(idFD, r, 1, "closed", hex64('c'), tm, txn1, f)
			return err
		}, "path_invalid"},
		{"case collision", func() error {
			f := []File{{LogicalPath: "fd/FD-3fa2/A.md", SHA256: hex64('a'), Size: 1}, {LogicalPath: "fd/FD-3fa2/a.md", SHA256: hex64('b'), Size: 1}}
			r, _ := Manifest{Kind: KindFD, ID: "FD-3fa2", Files: f}.Revision()
			_, err := NewCatalogItem(idFD, r, 1, "closed", hex64('c'), tm, txn1, f)
			return err
		}, "path_case_collision"},
		{"2001 files", func() error {
			var f []File
			for i := 0; i < 2001; i++ {
				f = append(f, File{LogicalPath: fmt.Sprintf("fd/FD-3fa2/f%04d", i), SHA256: hex64('a'), Size: 1})
			}
			r, _ := Manifest{Kind: KindFD, ID: "FD-3fa2", Files: f}.Revision()
			_, err := NewCatalogItem(idFD, r, 1, "closed", hex64('c'), tm, txn1, f)
			return err
		}, "catalog_sorted"},
		{"marshal refuses a changed identity", func() error { return mk(func(it *CatalogItem) { it.Identity = "fd:FD-1" }) }, "catalog_identity"},
		{"marshal refuses unsorted files", func() error { return mk(func(it *CatalogItem) { it.Files[0], it.Files[1] = it.Files[1], it.Files[0] }) }, "catalog_sorted"},
	}
	for _, c := range cases {
		err := c.do()
		if err == nil {
			t.Errorf("%s accepted", c.name)
			continue
		}
		ruleIs(t, err, c.rule)
		if vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("%s: code %s", c.name, vault.CodeOf(err))
		}
	}
}

func TestWorstCaseCatalogItemAndRelease(t *testing.T) {
	var files []File
	for i := 0; i < 2000; i++ {
		p := "fd/FD-3fa2/" + fmt.Sprintf("%04d", i) + strings.Repeat("x", 240-len("fd/FD-3fa2/")-4)
		files = append(files, File{LogicalPath: p, SHA256: hex64('a'), Size: MaxMemberBytes})
	}
	rev, err := Manifest{Kind: KindFD, ID: "FD-3fa2", Files: files}.Revision()
	if err != nil {
		t.Fatal(err)
	}
	it, err := NewCatalogItem(idFD, rev, 1, "closed", hex64('c'), tm, txn1, files)
	if err != nil {
		t.Fatal(err)
	}
	b, err := MarshalItem(it)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) >= 800_000 || len(b) >= maxStoredDoc {
		t.Errorf("catalog item of 2,000 files: %d bytes", len(b))
	}
	if _, err := ParseItem(testSchemas(t), ItemRel(idFD, rev), b); err != nil {
		t.Errorf("worst-case item does not parse: %v", err)
	}
	var items []ReleaseItem
	for i := 0; i < 2000; i++ {
		items = append(items, ReleaseItem{Identity: fmt.Sprintf("sdd:FD-%010d/SDD-%010d", i, i), ItemRevision: hex64('a')})
	}
	doc := ReleaseDoc{Release: "r", Summary: strings.Repeat("s", 2048), CreatedAt: tm, Items: items}
	rb, err := releaseBytes(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(rb) >= 400_000 {
		t.Errorf("release of 2,000 items: %d bytes", len(rb))
	}
	if _, err := ParseRelease(testSchemas(t), "r", rb); err != nil {
		t.Errorf("worst-case release does not parse: %v", err)
	}
}

func TestCreateItemOnce(t *testing.T) {
	w := newWorld(t)
	it := synth(t, idSDD, 1, "finalized", 'a')
	plantItem(t, w, it)
	plantItem(t, w, it) // identical bytes are accepted
	other := it
	other.Sequence = 2
	err := w.lock(func(tx *vault.Tx) error { return CreateItem(tx, other) })
	ruleIs(t, err, "catalog_conflict")
	if err := w.lock(func(tx *vault.Tx) error { return CreateItem(tx, CatalogItem{}) }); err == nil {
		t.Error("an empty item was created")
	}
}

func TestSelectionRuleAndReadCatalog(t *testing.T) {
	w := newWorld(t)
	fin := synth(t, idSDD, 1, "finalized", 'a')
	can := synth(t, idSDD, 2, "cancelled", 'b')
	can2 := synth(t, idSDD, 3, "cancelled", 'c')
	for _, it := range []CatalogItem{can2, fin, can} {
		plantItem(t, w, it)
	}
	items, err := ReadCatalog(ctx(), w.s, w.k, idSDD)
	if err != nil || len(items) != 3 || items[0].Sequence != 1 || items[2].Sequence != 3 {
		t.Fatalf("%+v %v", items, err)
	}
	// finalized beats a greater non-finalized sequence
	best, ok := selectItem(items)
	if !ok || best.ItemRevision != fin.ItemRevision {
		t.Errorf("finalized must win: %+v", best)
	}
	// without a finalized item the greatest sequence wins
	best, _ = selectItem([]CatalogItem{can, can2})
	if best.ItemRevision != can2.ItemRevision {
		t.Errorf("greatest sequence must win: %+v", best)
	}
	if _, ok := selectItem(nil); ok {
		t.Error("selected from nothing")
	}
	fd1 := synth(t, idFD, 1, "closed", 'd')
	fd2 := synth(t, idFD, 2, "rejected", 'e')
	plantItem(t, w, fd1)
	plantItem(t, w, fd2)
	items, _ = ReadCatalog(ctx(), w.s, w.k, idFD)
	if best, _ := selectItem(items); best.ItemRevision != fd2.ItemRevision {
		t.Errorf("fd selection %+v", best)
	}
	// no items: a missing directory is not an error
	if items, err := ReadCatalog(ctx(), w.s, w.k, idLeg); err != nil || items != nil {
		t.Errorf("%v %v", items, err)
	}
	// leftovers and foreign names are ignored by reads
	writeFile(t, w.root, catalogDirOf(idSDD)+"/.tmp-0123456789abcdef", []byte("x"))
	writeFile(t, w.root, catalogDirOf(idSDD)+"/notes.txt", []byte("x"))
	if items, err := ReadCatalog(ctx(), w.s, w.k, idSDD); err != nil || len(items) != 3 {
		t.Errorf("%v %v", items, err)
	}
}

// rawItem writes an item document without any validation (for tamper rows).
func rawItem(t *testing.T, w *world, rel string, mutate func(d map[string]any)) {
	t.Helper()
	it := synth(t, idSDD, 1, "finalized", 'a')
	b, _ := MarshalItem(it)
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	mutate(d)
	nb, _ := json.Marshal(d)
	writeFile(t, w.root, rel, nb)
}

func TestTamperedCatalogItems(t *testing.T) {
	it := synth(t, idSDD, 1, "finalized", 'a')
	rel := ItemRel(idSDD, it.ItemRevision)
	cases := []struct {
		name   string
		rel    string
		mutate func(d map[string]any)
		inner  string
	}{
		{"file digest changed with the old name", rel, func(d map[string]any) { d["files"].([]any)[0].(map[string]any)["sha256"] = hex64('f') }, "catalog_revision"},
		{"renamed to another revision", ItemRel(idSDD, hex64('e')), func(d map[string]any) {}, "catalog_revision"},
		{"file removed", rel, func(d map[string]any) { d["files"] = d["files"].([]any)[:1] }, "catalog_revision"},
		{"scope violation", rel, func(d map[string]any) {
			files := d["files"].([]any)
			files[0].(map[string]any)["logical_path"] = "fd/FD-9999/x.md"
			// keep the revision consistent with the tampered manifest so only the scope rule fires
			var fl []File
			for _, f := range files {
				m := f.(map[string]any)
				fl = append(fl, File{LogicalPath: m["logical_path"].(string), SHA256: m["sha256"].(string), Size: int64(m["size"].(float64))})
			}
			rev, _ := Manifest{Kind: KindSDD, ID: "SDD-001", FD: "FD-3fa2", Files: fl}.Revision()
			d["item_revision"] = rev
		}, "catalog_scope"},
		{"unsorted files", rel, func(d map[string]any) {
			f := d["files"].([]any)
			f[0], f[1] = f[1], f[0]
		}, "catalog_sorted"},
		{"identity changed", rel, func(d map[string]any) { d["identity"] = "sdd:FD-3fa2/SDD-009" }, "catalog_identity"},
		{"filed under another identity", ItemRel(Identity{Kind: KindSDD, FD: "FD-3fa2", ID: "SDD-002"}, it.ItemRevision), func(d map[string]any) {}, "catalog_identity"},
		{"schema invalid", rel, func(d map[string]any) { delete(d, "txn") }, "schema"},
		{"extra key", rel, func(d map[string]any) { d["zzz"] = 1 }, "schema"},
		{"wrong schema value", rel, func(d map[string]any) { d["schema"] = "forgia.catalog-item/v2" }, "unsupported_format"},
	}
	sc := testSchemas(t)
	for _, c := range cases {
		w := newWorld(t)
		rawItem(t, w, c.rel, c.mutate)
		before := w.tree()
		b := readFile(t, w.root, c.rel)
		_, perr := ParseItem(sc, c.rel, b)
		if perr == nil {
			t.Errorf("%s: ParseItem accepted", c.name)
			continue
		}
		ruleIs(t, perr, c.inner)
		id := idSDD
		if strings.Contains(c.rel, "SDD-002") {
			id = Identity{Kind: KindSDD, FD: "FD-3fa2", ID: "SDD-002"}
		}
		_, err := ReadCatalog(ctx(), w.s, w.k, id)
		if err == nil {
			t.Errorf("%s: ReadCatalog accepted", c.name)
			continue
		}
		ruleIs(t, err, "catalog_corrupt")
		var ae *Error
		if !asError(err, &ae) || len(ae.Issues) == 0 || ae.Issues[0].Path == "" {
			t.Errorf("%s: no detail issues", c.name)
		}
		if w.tree() != before {
			t.Errorf("%s: a read wrote", c.name)
		}
	}
}

func TestCatalogCorruptionContainedToIdentity(t *testing.T) {
	w := newWorld(t)
	good := synth(t, idFD, 1, "closed", 'd')
	plantItem(t, w, good)
	rawItem(t, w, ItemRel(idSDD, hex64('a')), func(d map[string]any) { delete(d, "files") })
	if _, err := ReadCatalog(ctx(), w.s, w.k, idSDD); err == nil {
		t.Fatal("the corrupt identity read")
	}
	if items, err := ReadCatalog(ctx(), w.s, w.k, idFD); err != nil || len(items) != 1 {
		t.Errorf("another identity must keep working: %v %v", items, err)
	}
	// duplicate sequence
	a := synth(t, idLeg, 1, "closed", 'a')
	b := synth(t, idLeg, 1, "rejected", 'b')
	plantItem(t, w, a)
	plantItem(t, w, b)
	_, err := ReadCatalog(ctx(), w.s, w.k, idLeg)
	ruleIs(t, err, "catalog_corrupt")
	// an oversized document and a directory in place of a file
	writeFile(t, w.root, catalogDirOf(idFD)+"/"+hex64('9')+".json", bytes.Repeat([]byte("a"), maxStoredDoc+1))
	_, err = ReadCatalog(ctx(), w.s, w.k, idFD)
	ruleIs(t, err, "catalog_corrupt")
	w2 := newWorld(t)
	w2.must(os.MkdirAll(w2.abs(catalogDirOf(idFD)+"/"+hex64('8')+".json"), 0o755))
	_, err = ReadCatalog(ctx(), w2.s, w2.k, idFD)
	ruleIs(t, err, "catalog_corrupt")
}

func TestListItemsCountsArchivedIssue(t *testing.T) {
	w := newWorld(t)
	if got, err := ListItems(ctx(), w.s, w.k, ListFilter{}); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	if c, err := Counts(ctx(), w.s, w.k); err != nil || c != (CatalogCounts{}) {
		t.Fatalf("empty counts: %+v %v", c, err)
	}
	sdd2id := Identity{Kind: KindSDD, FD: "FD-3fa2", ID: "SDD-002"}
	items := []CatalogItem{
		synth(t, idSDD, 1, "cancelled", 'a'), synth(t, idSDD, 2, "finalized", 'b'), synth(t, sdd2id, 1, "finalized", 'c'),
		synth(t, idFD, 1, "closed", 'd'), synth(t, idLeg, 1, "abandoned", 'c'),
	}
	for _, it := range items {
		plantItem(t, w, it)
	}
	writeFile(t, w.root, catalogDir+"/fd/junk.txt", []byte("x"))
	writeFile(t, w.root, catalogDir+"/sdd/FD-3fa2/notes", []byte("x"))
	writeFile(t, w.root, catalogDir+"/sdd/FD-3fa2/SDD-001/.tmp-0123456789abcdef", []byte("x"))
	all, err := ListItems(ctx(), w.s, w.k, ListFilter{})
	if err != nil || len(all) != 5 {
		t.Fatalf("%+v %v", all, err)
	}
	if all[0].Identity != "fd:FD-3fa2" || all[1].Identity != "legacy-fd:FD-0007" && all[1].Identity != "sdd:FD-3fa2/SDD-001" {
		t.Logf("order %+v", all)
	}
	for i := 1; i < len(all); i++ {
		if all[i-1].Identity > all[i].Identity || (all[i-1].Identity == all[i].Identity && all[i-1].Sequence > all[i].Sequence) {
			t.Errorf("not sorted at %d", i)
		}
	}
	if n := func() int { x, _ := ListItems(ctx(), w.s, w.k, ListFilter{Kind: KindSDD}); return len(x) }(); n != 3 {
		t.Errorf("kind filter: %d", n)
	}
	if x, _ := ListItems(ctx(), w.s, w.k, ListFilter{FD: "FD-3fa2"}); len(x) != 4 {
		t.Errorf("fd filter: %d", len(x))
	}
	if x, _ := ListItems(ctx(), w.s, w.k, ListFilter{FD: "FD-0007", Kind: KindLegacyFD}); len(x) != 1 {
		t.Errorf("legacy filter: %d", len(x))
	}
	c, err := Counts(ctx(), w.s, w.k)
	if err != nil || c != (CatalogCounts{FDs: 1, SDDs: 2, LegacyFDs: 1, Revisions: 5}) {
		t.Errorf("counts %+v %v", c, err)
	}
	sum := (&Item{CatalogItem: items[1]}).Summary()
	if sum.Identity != "sdd:FD-3fa2/SDD-001" || sum.ItemRevision != items[1].ItemRevision || sum.Terminal != "finalized" || sum.Files != 2 || sum.Sequence != 2 || sum.ContractRevision == "" {
		t.Errorf("summary %+v", sum)
	}
	is := ArchivedIssue("sdd:FD-3fa2/SDD-001", sum)
	if is.Rule != "archived" || is.Severity != contract.SeverityError || is.Path != "sdd:FD-3fa2/SDD-001@"+sum.ItemRevision || !strings.Contains(is.Repair, "archive_get") {
		t.Errorf("issue %+v", is)
	}
	// views
	if v := ListView(all); len(v["items"].([]map[string]any)) != 5 {
		t.Error("ListView")
	}
	if v := CountsView(c); v["fds"] != 1 || v["sdds"] != 2 || v["legacy_fds"] != 1 || v["revisions"] != 5 {
		t.Errorf("CountsView %v", v)
	}
	// a corrupt catalog fails closed
	rawItem(t, w, ItemRel(idSDD, hex64('7')), func(d map[string]any) { d["sequence"] = 0 })
	if _, err := ListItems(ctx(), w.s, w.k, ListFilter{}); err == nil {
		t.Error("ListItems accepted a corrupt catalog")
	} else {
		ruleIs(t, err, "catalog_corrupt")
	}
	if _, err := Counts(ctx(), w.s, w.k); err == nil {
		t.Error("Counts accepted a corrupt catalog")
	}
}
