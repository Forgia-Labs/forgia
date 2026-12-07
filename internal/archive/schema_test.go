package archive

import (
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
)

const tm = "2026-12-05T10:15:00Z"

var (
	txn1 = "tx-20261205T101500Z-9f3a1c2e"
	pk1  = "pack-20261205-9f3a1c2e"
)

func validCatalog(kind string) obj {
	d := obj{"schema": SchemaCatalogItem, "kind": kind, "item_revision": hex64('a'), "sequence": 1,
		"archived_at": tm, "txn": txn1,
		"files": list(obj{"logical_path": "fd/FD-3fa2/sdd/SDD-001/SDD-001.json", "sha256": hex64('b'), "size": 12})}
	switch kind {
	case "sdd":
		d["id"], d["fd"], d["identity"] = "SDD-001", "FD-3fa2", "sdd:FD-3fa2/SDD-001"
		d["terminal"], d["contract_revision"] = "finalized", hex64('c')
	case "fd":
		d["id"], d["identity"], d["terminal"], d["contract_revision"] = "FD-3fa2", "fd:FD-3fa2", "closed", hex64('c')
	default:
		d["id"], d["identity"], d["terminal"] = "FD-0007", "legacy-fd:FD-0007", "closed"
	}
	return d
}

func validIndexDoc() obj {
	return obj{"schema": SchemaPackIndex, "pack": pk1, "pack_sha256": hex64('a'), "pack_size": 1000, "txn": txn1,
		"created_at": tm, "members": list(obj{"member": hex64('b') + "/fd/FD-1/FD-1.md", "logical_path": "fd/FD-1/FD-1.md", "sha256": hex64('c'), "size": 5})}
}

func validReleaseDoc() obj {
	return obj{"schema": SchemaReleaseIndex, "release": "r-1", "summary": "First release.", "created_at": tm,
		"items": list(obj{"identity": "sdd:FD-3fa2/SDD-001", "item_revision": hex64('a')})}
}

func validJournalDoc(kind string) obj {
	d := obj{"schema": SchemaJournal, "txn": txn1, "kind": kind, "state": "planned", "created_at": tm, "updated_at": tm,
		"prune": false, "items": list(), "packs": list(), "sources": list(),
		"transitions": list(obj{"state": "planned", "at": tm}), "notes": list()}
	if kind == "pack" {
		d["prune"] = true
		d["items"] = list(obj{"identity": "sdd:FD-3fa2/SDD-001", "item_revision": hex64('a'), "sequence": 1, "terminal": "finalized",
			"contract_revision": hex64('c'), "archived_at": tm, "action": "new", "pack": pk1})
		d["packs"] = list(obj{"name": pk1, "items": list(hex64('a')), "members": 3, "members_digest": hex64('d')})
	} else {
		d["sources"] = list(obj{"pack": pk1, "pack_sha256": hex64('a'), "size": 10, "index_sha256": hex64('b')})
	}
	return d
}

type schemaCase struct {
	name   string
	doc    obj
	valid  bool
	ptrSub string // an issue pointer must contain this (invalid cases)
}

func mut(base obj, f func(obj)) obj {
	var out obj
	if err := json.Unmarshal(mjNoT(base), &out); err != nil {
		panic(err)
	}
	// restore integers to float64 -> json numbers are fine for the validator
	f(out)
	return out
}

func mjNoT(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func del(k string) func(obj)        { return func(o obj) { delete(o, k) } }
func set(k string, v any) func(obj) { return func(o obj) { o[k] = v } }

func catalogCases() []schemaCase {
	b := validCatalog("sdd")
	c := []schemaCase{
		{"sdd finalized", b, true, ""},
		{"sdd cancelled", mut(b, set("terminal", "cancelled")), true, ""},
		{"fd closed", validCatalog("fd"), true, ""},
		{"fd rejected", mut(validCatalog("fd"), set("terminal", "rejected")), true, ""},
		{"fd abandoned", mut(validCatalog("fd"), set("terminal", "abandoned")), true, ""},
		{"legacy closed", validCatalog("legacy-fd"), true, ""},
		{"sequence max", mut(b, set("sequence", 2147483647)), true, ""},
		{"extension", mut(b, set("extensions", obj{"x-tool.v1": "y"})), true, ""},
		{"2000 files", mut(b, func(o obj) {
			var fl []any
			for i := 0; i < 2000; i++ {
				fl = append(fl, obj{"logical_path": "fd/FD-1/f" + strings.Repeat("a", 3) + string(rune('a'+i%26)), "sha256": hex64('b'), "size": 0})
			}
			o["files"] = fl
		}), true, ""},
	}
	req := []string{"schema", "kind", "id", "identity", "item_revision", "sequence", "terminal", "archived_at", "txn", "files"}
	for _, k := range req {
		c = append(c, schemaCase{"missing " + k, mut(b, del(k)), false, ""})
	}
	c = append(c,
		schemaCase{"missing fd for sdd", mut(b, del("fd")), false, ""},
		schemaCase{"missing contract_revision for sdd", mut(b, del("contract_revision")), false, ""},
		schemaCase{"contract_revision on legacy", mut(validCatalog("legacy-fd"), set("contract_revision", hex64('c'))), false, ""},
		schemaCase{"fd on fd kind", mut(validCatalog("fd"), set("fd", "FD-1")), false, ""},
		schemaCase{"bad kind", mut(b, set("kind", "x")), false, "/kind"},
		schemaCase{"fd terminal for sdd", mut(b, set("terminal", "closed")), false, "/terminal"},
		schemaCase{"sdd terminal for fd", mut(validCatalog("fd"), set("terminal", "finalized")), false, "/terminal"},
		schemaCase{"sequence zero", mut(b, set("sequence", 0)), false, "/sequence"},
		schemaCase{"sequence over", mut(b, set("sequence", 2147483648)), false, "/sequence"},
		schemaCase{"float sequence", mut(b, set("sequence", 1.5)), false, ""},
		schemaCase{"wrong schema", mut(b, set("schema", "forgia.catalog-item/v2")), false, "/schema"},
		schemaCase{"extra key", mut(b, set("extra", 1)), false, ""},
		schemaCase{"bad extension key", mut(b, set("extensions", obj{"Bad": "y"})), false, ""},
		schemaCase{"non canonical time", mut(b, set("archived_at", "2026-12-05T10:15:00+00:00")), false, "/archived_at"},
		schemaCase{"time with millis", mut(b, set("archived_at", "2026-12-05T10:15:00.5Z")), false, "/archived_at"},
		schemaCase{"short revision", mut(b, set("item_revision", strings.Repeat("a", 63))), false, "/item_revision"},
		schemaCase{"uppercase revision", mut(b, set("item_revision", strings.Repeat("A", 64))), false, "/item_revision"},
		schemaCase{"bad txn", mut(b, set("txn", "tx-1")), false, "/txn"},
		schemaCase{"empty files", mut(b, set("files", list())), false, "/files"},
		schemaCase{"2001 files", mut(b, func(o obj) {
			var fl []any
			for i := 0; i < 2001; i++ {
				fl = append(fl, obj{"logical_path": "a", "sha256": hex64('b'), "size": 0})
			}
			o["files"] = fl
		}), false, "/files"},
		schemaCase{"file size over 32 MiB", mut(b, func(o obj) { o["files"].([]any)[0].(obj)["size"] = 33554433 }), false, "/files/0/size"},
		schemaCase{"negative size", mut(b, func(o obj) { o["files"].([]any)[0].(obj)["size"] = -1 }), false, "/files/0/size"},
		schemaCase{"empty logical path", mut(b, func(o obj) { o["files"].([]any)[0].(obj)["logical_path"] = "" }), false, "/files/0/logical_path"},
		schemaCase{"241 char path", mut(b, func(o obj) { o["files"].([]any)[0].(obj)["logical_path"] = strings.Repeat("a", 241) }), false, "/files/0/logical_path"},
		schemaCase{"identity with revision", mut(b, set("identity", "sdd:FD-3fa2/SDD-001@"+hex64('a'))), false, "/identity"},
		schemaCase{"id wrong family for sdd", mut(b, set("id", "FD-1")), false, "/id"},
		schemaCase{"file extra key", mut(b, func(o obj) { o["files"].([]any)[0].(obj)["mode"] = 1 }), false, ""},
	)
	return c
}

func indexCases() []schemaCase {
	b := validIndexDoc()
	c := []schemaCase{
		{"base", b, true, ""},
		{"extension", mut(b, set("extensions", obj{"x.y": "z"})), true, ""},
		{"max size", mut(b, set("pack_size", 9007199254740991)), true, ""},
		{"member size zero", mut(b, func(o obj) { o["members"].([]any)[0].(obj)["size"] = 0 }), true, ""},
		{"member size 32MiB", mut(b, func(o obj) { o["members"].([]any)[0].(obj)["size"] = 33554432 }), true, ""},
		{"txn with suffix", mut(b, set("txn", "tx-20261205T101500Z-9f3a1c2e-12")), true, ""},
		{"2000 members", mut(b, func(o obj) {
			var ml []any
			for i := 0; i < 2000; i++ {
				ml = append(ml, obj{"member": hex64('b') + "/a", "logical_path": "a", "sha256": hex64('c'), "size": 1})
			}
			o["members"] = ml
		}), true, ""},
		{"two members", mut(b, func(o obj) {
			o["members"] = append(o["members"].([]any), obj{"member": hex64('c') + "/x", "logical_path": "x", "sha256": hex64('c'), "size": 1})
		}), true, ""},
	}
	for _, k := range []string{"schema", "pack", "pack_sha256", "pack_size", "txn", "created_at", "members"} {
		c = append(c, schemaCase{"missing " + k, mut(b, del(k)), false, ""})
	}
	for _, k := range []string{"member", "logical_path", "sha256", "size"} {
		k := k
		c = append(c, schemaCase{"member missing " + k, mut(b, func(o obj) { delete(o["members"].([]any)[0].(obj), k) }), false, "/members/0"})
	}
	c = append(c,
		schemaCase{"bad pack name", mut(b, set("pack", "pack-1")), false, "/pack"},
		schemaCase{"pack size zero", mut(b, set("pack_size", 0)), false, "/pack_size"},
		schemaCase{"pack size over", mut(b, set("pack_size", 9007199254740992)), false, ""},
		schemaCase{"float pack size", mut(b, set("pack_size", 1.5)), false, ""},
		schemaCase{"wrong schema", mut(b, set("schema", "forgia.pack-index/v2")), false, "/schema"},
		schemaCase{"extra key", mut(b, set("zzz", 1)), false, ""},
		schemaCase{"empty members", mut(b, set("members", list())), false, "/members"},
		schemaCase{"2001 members", mut(b, func(o obj) {
			var ml []any
			for i := 0; i < 2001; i++ {
				ml = append(ml, obj{"member": hex64('b') + "/a", "logical_path": "a", "sha256": hex64('c'), "size": 1})
			}
			o["members"] = ml
		}), false, "/members"},
		schemaCase{"non canonical time", mut(b, set("created_at", "2026-12-05 10:15:00")), false, "/created_at"},
		schemaCase{"member size over", mut(b, func(o obj) { o["members"].([]any)[0].(obj)["size"] = 33554433 }), false, "/members/0/size"},
		schemaCase{"member name too long", mut(b, func(o obj) { o["members"].([]any)[0].(obj)["member"] = strings.Repeat("a", 306) }), false, "/members/0/member"},
		schemaCase{"short digest", mut(b, set("pack_sha256", "abc")), false, "/pack_sha256"},
	)
	return c
}

func releaseCases() []schemaCase {
	b := validReleaseDoc()
	c := []schemaCase{
		{"base", b, true, ""},
		{"fd item", mut(b, func(o obj) { o["items"].([]any)[0].(obj)["identity"] = "fd:FD-1" }), true, ""},
		{"legacy item", mut(b, func(o obj) { o["items"].([]any)[0].(obj)["identity"] = "legacy-fd:FD-0007" }), true, ""},
		{"name with dots", mut(b, set("release", "v1.2_rc-1")), true, ""},
		{"64 char name", mut(b, set("release", "a"+strings.Repeat("b", 63))), true, ""},
		{"2048 summary", mut(b, set("summary", strings.Repeat("s", 2048))), true, ""},
		{"extension", mut(b, set("extensions", obj{"x.y": "z"})), true, ""},
		{"2000 items", mut(b, func(o obj) {
			var il []any
			for i := 0; i < 2000; i++ {
				il = append(il, obj{"identity": "fd:FD-1", "item_revision": hex64('a')})
			}
			o["items"] = il
		}), true, ""},
	}
	for _, k := range []string{"schema", "release", "summary", "created_at", "items"} {
		c = append(c, schemaCase{"missing " + k, mut(b, del(k)), false, ""})
	}
	c = append(c,
		schemaCase{"uppercase name", mut(b, set("release", "R1")), false, "/release"},
		schemaCase{"leading dash name", mut(b, set("release", "-r")), false, "/release"},
		schemaCase{"65 char name", mut(b, set("release", "a"+strings.Repeat("b", 64))), false, "/release"},
		schemaCase{"empty summary", mut(b, set("summary", "")), false, "/summary"},
		schemaCase{"2049 summary", mut(b, set("summary", strings.Repeat("s", 2049))), false, "/summary"},
		schemaCase{"empty items", mut(b, set("items", list())), false, "/items"},
		schemaCase{"2001 items", mut(b, func(o obj) {
			var il []any
			for i := 0; i < 2001; i++ {
				il = append(il, obj{"identity": "fd:FD-1", "item_revision": hex64('a')})
			}
			o["items"] = il
		}), false, "/items"},
		schemaCase{"identity with revision", mut(b, func(o obj) { o["items"].([]any)[0].(obj)["identity"] = "fd:FD-1@" + hex64('a') }), false, "/items/0/identity"},
		schemaCase{"item extra key", mut(b, func(o obj) { o["items"].([]any)[0].(obj)["x"] = 1 }), false, ""},
		schemaCase{"wrong schema", mut(b, set("schema", "x")), false, "/schema"},
		schemaCase{"bad time", mut(b, set("created_at", "yesterday")), false, "/created_at"},
		schemaCase{"short revision", mut(b, func(o obj) { o["items"].([]any)[0].(obj)["item_revision"] = "abc" }), false, "/items/0/item_revision"},
		schemaCase{"item missing revision", mut(b, func(o obj) { delete(o["items"].([]any)[0].(obj), "item_revision") }), false, "/items/0"},
		schemaCase{"summary not string", mut(b, set("summary", 5)), false, "/summary"},
		schemaCase{"extension value not string", mut(b, set("extensions", obj{"x.y": 1})), false, "/extensions"},
	)
	return c
}

func journalCases() []schemaCase {
	p, r := validJournalDoc("pack"), validJournalDoc("repack")
	c := []schemaCase{
		{"pack planned", p, true, ""},
		{"repack planned", r, true, ""},
		{"catalogued item without pack", mut(p, func(o obj) {
			it := o["items"].([]any)[0].(obj)
			it["action"], it["pack"] = "catalogued", ""
		}), true, ""},
		{"restore action", mut(p, func(o obj) { o["items"].([]any)[0].(obj)["action"] = "restore" }), true, ""},
		{"built with pack digest", mut(p, func(o obj) {
			o["state"] = "built"
			o["transitions"] = list(obj{"state": "planned", "at": tm}, obj{"state": "built", "at": tm})
			pk := o["packs"].([]any)[0].(obj)
			pk["pack_sha256"], pk["size"] = hex64('e'), 100
		}), true, ""},
		{"aborted with reason", mut(p, func(o obj) {
			o["state"], o["abort_reason"] = "aborted", "operator"
		}), true, ""},
		{"12 transitions", mut(p, func(o obj) {
			var tl []any
			for i := 0; i < 12; i++ {
				tl = append(tl, obj{"state": "planned", "at": tm})
			}
			o["transitions"] = tl
		}), true, ""},
		{"notes", mut(p, set("notes", list("prune_skipped x"))), true, ""},
	}
	for _, k := range []string{"schema", "txn", "kind", "state", "created_at", "updated_at", "prune", "items", "packs", "sources", "transitions", "notes"} {
		c = append(c, schemaCase{"missing " + k, mut(p, del(k)), false, ""})
	}
	c = append(c,
		schemaCase{"bad kind", mut(p, set("kind", "x")), false, "/kind"},
		schemaCase{"bad state", mut(p, set("state", "x")), false, "/state"},
		schemaCase{"13 transitions", mut(p, func(o obj) {
			var tl []any
			for i := 0; i < 13; i++ {
				tl = append(tl, obj{"state": "planned", "at": tm})
			}
			o["transitions"] = tl
		}), false, "/transitions"},
		schemaCase{"no transitions", mut(p, set("transitions", list())), false, "/transitions"},
		schemaCase{"501 notes", mut(p, func(o obj) {
			var nl []any
			for i := 0; i < 501; i++ {
				nl = append(nl, "n")
			}
			o["notes"] = nl
		}), false, "/notes"},
		schemaCase{"long note", mut(p, set("notes", list(strings.Repeat("n", 513)))), false, "/notes/0"},
		schemaCase{"empty abort reason", mut(p, set("abort_reason", "")), false, "/abort_reason"},
		schemaCase{"item bad action", mut(p, func(o obj) { o["items"].([]any)[0].(obj)["action"] = "x" }), false, "/items/0/action"},
		schemaCase{"item bad terminal", mut(p, func(o obj) { o["items"].([]any)[0].(obj)["terminal"] = "x" }), false, "/items/0/terminal"},
		schemaCase{"item bad pack", mut(p, func(o obj) { o["items"].([]any)[0].(obj)["pack"] = "pack-x" }), false, "/items/0/pack"},
		schemaCase{"item sequence zero", mut(p, func(o obj) { o["items"].([]any)[0].(obj)["sequence"] = 0 }), false, "/items/0/sequence"},
		schemaCase{"pack empty items", mut(p, func(o obj) { o["packs"].([]any)[0].(obj)["items"] = list() }), false, "/packs/0/items"},
		schemaCase{"pack members 0", mut(p, func(o obj) { o["packs"].([]any)[0].(obj)["members"] = 0 }), false, "/packs/0/members"},
		schemaCase{"pack members 2001", mut(p, func(o obj) { o["packs"].([]any)[0].(obj)["members"] = 2001 }), false, "/packs/0/members"},
		schemaCase{"source missing index digest", mut(r, func(o obj) { delete(o["sources"].([]any)[0].(obj), "index_sha256") }), false, "/sources/0"},
		schemaCase{"source size zero", mut(r, func(o obj) { o["sources"].([]any)[0].(obj)["size"] = 0 }), false, "/sources/0/size"},
		schemaCase{"prune not bool", mut(p, set("prune", "yes")), false, "/prune"},
		schemaCase{"wrong schema", mut(p, set("schema", "forgia.journal/v2")), false, "/schema"},
		schemaCase{"extra key", mut(p, set("zzz", 1)), false, ""},
		schemaCase{"2001 items", mut(p, func(o obj) {
			var il []any
			for i := 0; i < 2001; i++ {
				il = append(il, o["items"].([]any)[0])
			}
			o["items"] = il
		}), false, "/items"},
	)
	return c
}

func TestSchemasValidAndInvalid(t *testing.T) {
	sc := testSchemas(t)
	sets := []struct {
		schema string
		cases  []schemaCase
	}{
		{SchemaCatalogItem, catalogCases()}, {SchemaPackIndex, indexCases()},
		{SchemaReleaseIndex, releaseCases()}, {SchemaJournal, journalCases()},
	}
	total := 0
	for _, set := range sets {
		valid, invalid := 0, 0
		for _, c := range set.cases {
			total++
			is := sc.Validate(set.schema, mj(t, c.doc))
			if c.valid {
				valid++
				if len(is) != 0 {
					t.Errorf("%s/%s: unexpected issues %+v", set.schema, c.name, is)
				}
				continue
			}
			invalid++
			if !contract.HasErrors(is) {
				t.Errorf("%s/%s: no issue", set.schema, c.name)
				continue
			}
			if c.ptrSub != "" {
				found := false
				for _, i := range is {
					if strings.Contains(i.Pointer, c.ptrSub) {
						found = true
					}
				}
				if !found {
					t.Errorf("%s/%s: no issue at %s: %+v", set.schema, c.name, c.ptrSub, is)
				}
			}
		}
		if valid < 8 || invalid < 20 {
			t.Errorf("%s: %d valid, %d invalid cases, want >= 8 and >= 20", set.schema, valid, invalid)
		}
	}
	if total < 100 {
		t.Errorf("only %d schema cases", total)
	}
}

func TestSchemaDocumentLevelIssues(t *testing.T) {
	sc := testSchemas(t)
	if is := sc.Validate(SchemaCatalogItem, []byte("{")); !hasRule(is, "json_invalid") {
		t.Errorf("%+v", is)
	}
	if is := sc.Validate("nope", []byte("{}")); !hasRule(is, "unsupported_format") {
		t.Errorf("%+v", is)
	}
	d := validCatalog("sdd")
	d["schema"] = SchemaPackIndex
	if is := sc.Validate(SchemaCatalogItem, mj(t, d)); !hasRule(is, "unsupported_format") {
		t.Errorf("%+v", is)
	}
	big := append([]byte(`{"a":"`), make([]byte, maxStoredDoc)...)
	if is := sc.Validate(SchemaCatalogItem, big); !hasRule(is, "document_too_large") {
		t.Errorf("%+v", is)
	}
	d = validCatalog("sdd")
	d["files"].([]any)[0].(obj)["logical_path"] = strings.Repeat("é", 100)
	d["note"] = strings.Repeat("x", 9000)
	if is := sc.Validate(SchemaCatalogItem, mj(t, d)); !hasRule(is, "string_too_long") {
		t.Errorf("%+v", is)
	}
}

func TestSharedDefsAreByteIdentical(t *testing.T) {
	first := map[string]string{}
	first2 := map[string]string{}
	count := map[string]int{}
	for _, file := range archiveSchemaFiles {
		raw, err := os.ReadFile("../../schemas/v1/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if doc["$id"] != contract.SchemaIDPrefix+file {
			t.Errorf("%s: $id %v", file, doc["$id"])
		}
		for name, v := range doc["$defs"].(map[string]any) {
			b, _ := json.Marshal(v)
			count[name]++
			if prev, ok := first[name]; ok && prev != string(b) {
				t.Errorf("def %s differs between %s and %s", name, first2[name], file)
			}
			first[name], first2[name] = string(b), file
		}
	}
	if count["sha256"] != 4 || count["time"] != 4 || count["identity"] < 3 || count["txn"] < 3 {
		t.Errorf("unexpected def usage: %v", count)
	}
}

func TestArchiveSchemasPresentByName(t *testing.T) {
	for _, n := range []string{"catalog-item", "pack-index", "release-index", "journal"} {
		if _, err := fs.Stat(forgia.SchemasFS(), n+".schema.json"); err != nil {
			t.Errorf("%s is not in the embedded FS: %v", n, err)
		}
		if _, err := os.Stat("../../schemas/v1/" + n + ".schema.json"); err != nil {
			t.Errorf("%s is not on disk: %v", n, err)
		}
	}
}

// Precondition (SDD-004's conversion): no test of the touched files asserts a
// count of the schema files.
func TestPreconditionNoSchemaCountAssertion(t *testing.T) {
	for _, f := range []string{"../contract/schema_test.go", "../../embedded_test.go"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		for _, bad := range []string{"len(set.docs) != 5", "len(set.docs) == 5", "len(embeddedNames) != 5", "len(embeddedNames) == 5"} {
			if strings.Contains(src, bad) {
				t.Fatalf("%s still asserts a count of the schema files (%q): SDD-004's conversion to name checks is missing (escalation)", f, bad)
			}
		}
	}
}

// Validator parity: the archive validator and contract.Validator give the same
// issues for 20 shared cases over two contract schemas.
func TestValidatorParityWithContract(t *testing.T) {
	cv, err := contract.NewValidator(forgia.SchemasFS())
	if err != nil {
		t.Fatal(err)
	}
	sc, err := newSchemas(forgia.SchemasFS(), map[string]string{
		contract.SchemaLifecycle: "lifecycle.schema.json", contract.SchemaFD: "fd.schema.json"})
	if err != nil {
		t.Fatal(err)
	}
	lc := func() obj {
		return obj{"schema": contract.SchemaLifecycle, "kind": "fd", "fd": "FD-3fa2", "status": "planned",
			"history": list(obj{"at": tm, "from": nil, "to": "planned", "actor": obj{"kind": "agent", "name": "a"}, "contract_revision": hex64('a')})}
	}
	cases := []obj{lc(), mut(lc(), set("status", "bogus")), mut(lc(), del("history")), mut(lc(), set("extra", 1)),
		mut(lc(), set("kind", "x")), mut(lc(), set("fd", "bad")), mut(lc(), set("schema", "x")),
		mut(lc(), func(o obj) { o["history"].([]any)[0].(obj)["at"] = "nope" }),
		mut(lc(), func(o obj) { o["history"].([]any)[0].(obj)["actor"] = obj{"kind": "robot", "name": "a"} }),
		mut(lc(), func(o obj) { o["history"].([]any)[0].(obj)["actor"] = obj{"kind": "agent"} }),
		mut(lc(), set("history", list())), mut(lc(), set("status", 5)), mut(lc(), set("fd", strings.Repeat("F", 30))),
		mut(lc(), func(o obj) { o["history"].([]any)[0].(obj)["contract_revision"] = "abc" }),
		mut(lc(), set("a~b", 1)), mut(lc(), set("a/b", 1)), mut(lc(), set("zzz", strings.Repeat("é", 5000))),
		mut(lc(), func(o obj) { o["history"].([]any)[0].(obj)["to"] = "approved" }),
		mut(lc(), func(o obj) { o["history"] = []any{o["history"].([]any)[0], 1} }),
		mut(lc(), set("kind", nil)),
	}
	if len(cases) != 20 {
		t.Fatalf("%d cases", len(cases))
	}
	for i, c := range cases {
		doc := mj(t, c)
		want := cv.Validate(contract.SchemaLifecycle, doc)
		got := sc.Validate(contract.SchemaLifecycle, doc)
		if len(want) != len(got) {
			t.Errorf("case %d: %+v vs %+v", i, want, got)
			continue
		}
		for j := range want {
			if want[j] != got[j] {
				t.Errorf("case %d issue %d: %+v vs %+v", i, j, want[j], got[j])
			}
		}
	}
}

func TestCheckHelperRules(t *testing.T) {
	sc := testSchemas(t)
	if err := (*Schemas)(nil).check(SchemaCatalogItem, "x", nil, "schema"); err == nil {
		t.Error("nil schemas accepted")
	}
	err := sc.check(SchemaCatalogItem, "x.json", []byte("{}"), "schema")
	ruleIs(t, err, "schema")
	err = sc.check(SchemaCatalogItem, "x.json", []byte("{"), "schema")
	ruleIs(t, err, "json_invalid")
	var ae *Error
	if !asError(err, &ae) || len(ae.Issues) == 0 {
		t.Errorf("no issues in %v", err)
	}
	if _, err := NewSchemas(os.DirFS("testdata/none")); err == nil {
		t.Error("NewSchemas over a missing directory succeeded")
	}
}
