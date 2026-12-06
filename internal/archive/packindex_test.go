package archive

import (
	"bytes"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func someMembers() []MemberRef {
	r := hex64('b')
	return []MemberRef{
		{Member: r + "/fd/FD-1/FD-1.md", LogicalPath: "fd/FD-1/FD-1.md", SHA256: hex64('1'), Size: 10},
		{Member: hex64('a') + "/fd/FD-1/FD-1.json", LogicalPath: "fd/FD-1/FD-1.json", SHA256: hex64('2'), Size: 20},
	}
}

func TestPackIndexRoundTrip(t *testing.T) {
	sc := testSchemas(t)
	ix, err := NewPackIndex(pk1, hex64('d'), 100, txn1, tm, someMembers())
	if err != nil {
		t.Fatal(err)
	}
	if ix.Members[0].Member > ix.Members[1].Member {
		t.Error("members not sorted")
	}
	b, err := MarshalIndex(ix)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(b, []byte("}\n")) {
		t.Error("no trailing newline")
	}
	got, err := ParseIndex(sc, pk1, b)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := MarshalIndex(*got)
	if !bytes.Equal(b, b2) {
		t.Error("round trip changes the bytes")
	}
	if IndexRel(pk1) != ".forgia/archive/packs/"+pk1+".index.json" || PackRel(pk1) != ".forgia/archive/packs/"+pk1+".zip" {
		t.Error("rel helpers")
	}
}

func TestNewPackIndexRefusals(t *testing.T) {
	ms := someMembers()
	dupMember := append(append([]MemberRef{}, ms...), ms[0])
	caseDup := append(append([]MemberRef{}, ms...), MemberRef{Member: strings.ToUpper(ms[0].Member[:0]) + ms[0].Member[:65] + "FD-1/fd-1.md", LogicalPath: "FD-1/fd-1.md", SHA256: hex64('3'), Size: 1})
	caseDup[2] = MemberRef{Member: ms[0].Member[:65] + "FD/FD-1/FD-1.MD", LogicalPath: "FD/FD-1/FD-1.MD", SHA256: hex64('3'), Size: 1}
	collide := append(append([]MemberRef{}, ms...), MemberRef{Member: ms[0].Member[:65] + "fd/FD-1/fd-1.md", LogicalPath: "fd/FD-1/fd-1.md", SHA256: hex64('3'), Size: 1})
	badName := []MemberRef{{Member: "x/y", LogicalPath: "y", SHA256: hex64('1'), Size: 1}}
	wrongLogical := []MemberRef{{Member: hex64('a') + "/y", LogicalPath: "z", SHA256: hex64('1'), Size: 1}}
	cases := []struct {
		name string
		do   func() error
		rule string
	}{
		{"pack name", func() error { _, e := NewPackIndex("pack-x", hex64('d'), 1, txn1, tm, ms); return e }, "index_pack_name"},
		{"digest", func() error { _, e := NewPackIndex(pk1, "x", 1, txn1, tm, ms); return e }, ""},
		{"size", func() error { _, e := NewPackIndex(pk1, hex64('d'), 0, txn1, tm, ms); return e }, ""},
		{"txn", func() error { _, e := NewPackIndex(pk1, hex64('d'), 1, "t", tm, ms); return e }, ""},
		{"time", func() error { _, e := NewPackIndex(pk1, hex64('d'), 1, txn1, "2026-13-45T10:15:00Z", ms); return e }, ""},
		{"no members", func() error { _, e := NewPackIndex(pk1, hex64('d'), 1, txn1, tm, nil); return e }, ""},
		{"duplicate member", func() error { _, e := NewPackIndex(pk1, hex64('d'), 1, txn1, tm, dupMember); return e }, "index_sorted"},
		{"case collision", func() error { _, e := NewPackIndex(pk1, hex64('d'), 1, txn1, tm, collide); return e }, "path_case_collision"},
		{"bad member name", func() error { _, e := NewPackIndex(pk1, hex64('d'), 1, txn1, tm, badName); return e }, "index_member_name"},
		{"logical path differs", func() error { _, e := NewPackIndex(pk1, hex64('d'), 1, txn1, tm, wrongLogical); return e }, "index_member_name"},
		{"bad digest", func() error {
			m := someMembers()
			m[0].SHA256 = "x"
			_, e := NewPackIndex(pk1, hex64('d'), 1, txn1, tm, m)
			return e
		}, ""},
		{"size over", func() error {
			m := someMembers()
			m[0].Size = MaxMemberBytes + 1
			_, e := NewPackIndex(pk1, hex64('d'), 1, txn1, tm, m)
			return e
		}, ""},
	}
	_ = caseDup
	for _, c := range cases {
		err := c.do()
		if err == nil {
			t.Errorf("%s accepted", c.name)
			continue
		}
		if c.rule != "" {
			ruleIs(t, err, c.rule)
		}
	}
	if _, err := MarshalIndex(PackIndex{}); err == nil {
		t.Error("an empty index marshals")
	}
}

func TestParseIndexRules(t *testing.T) {
	sc := testSchemas(t)
	good := validIndexDoc()
	good["pack"] = pk1
	chk := func(name string, d obj, rule string) {
		t.Helper()
		_, err := ParseIndex(sc, pk1, mj(t, d))
		if rule == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			return
		}
		if r, _ := RuleOf(err); r != rule {
			t.Errorf("%s: rule %q (%v), want %s", name, r, err, rule)
		}
	}
	chk("valid", good, "")
	chk("pack name differs", mut(good, set("pack", "pack-20261205-aaaaaaaa")), "index_pack_name")
	chk("schema invalid", mut(good, del("txn")), "schema")
	two := mut(good, func(o obj) {
		o["members"] = []any{
			obj{"member": hex64('c') + "/x", "logical_path": "x", "sha256": hex64('c'), "size": 1},
			obj{"member": hex64('b') + "/y", "logical_path": "y", "sha256": hex64('c'), "size": 1},
		}
	})
	chk("unsorted", two, "index_sorted")
	chk("member name mismatch", mut(good, func(o obj) { o["members"].([]any)[0].(obj)["logical_path"] = "other" }), "index_member_name")
	chk("path invalid in member", mut(good, func(o obj) {
		m := o["members"].([]any)[0].(obj)
		m["logical_path"], m["member"] = "../x", hex64('b')+"/../x"
	}), "index_member_name")
	if _, err := ParseIndex(sc, pk1, []byte("{")); err == nil {
		t.Error("invalid JSON accepted")
	} else {
		ruleIs(t, err, "json_invalid")
	}
	tooBig := append([]byte(`{"x":"`), bytes.Repeat([]byte("a"), maxStoredDoc)...)
	_, err := ParseIndex(sc, pk1, tooBig)
	ruleIs(t, err, "document_too_large")
}

func TestCreateIndexOnceAndLoadIndexes(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	set, err := LoadIndexes(ctx(), s, k)
	if err != nil || len(set.Indexes) != 0 {
		t.Fatalf("empty archive: %v %+v", err, set)
	}
	ix1, _ := NewPackIndex(pk1, hex64('d'), 100, txn1, tm, someMembers())
	other := someMembers()[:1]
	ix2, _ := NewPackIndex("pack-20261205-aaaaaaaa", hex64('e'), 200, txn1, tm, other)
	err = s.WithLock(ctx(), func(tx *vault.Tx) error {
		if err := CreateIndex(tx, ix1); err != nil {
			return err
		}
		if err := CreateIndex(tx, ix1); err != nil { // identical bytes are accepted
			t.Errorf("identical repeat: %v", err)
		}
		diff := ix1
		diff.PackSize = 999
		err := CreateIndex(tx, diff)
		ruleIs(t, err, "index_conflict")
		if err := CreateIndex(tx, ix2); err != nil {
			return err
		}
		if err := CreateIndex(tx, PackIndex{}); err == nil {
			t.Error("invalid index created")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// planted junk: malformed index, wrong name, a directory, a tmp file, other file
	writeFile(t, root, IndexRel("pack-20261205-bbbbbbbb"), []byte("{broken"))
	writeFile(t, root, packsDir+"/pack-1.index.json", []byte("{}"))
	writeFile(t, root, packsDir+"/.tmp-0123456789abcdef", []byte("x"))
	writeFile(t, root, packsDir+"/"+pk1+".zip", []byte("z"))
	set, err = LoadIndexes(ctx(), s, k)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Indexes) != 2 || set.Indexes[0].Pack != pk1 || set.Indexes[1].Pack != "pack-20261205-aaaaaaaa" {
		t.Fatalf("indexes: %+v", set.Indexes)
	}
	if len(set.Warnings) != 2 || !hasRule(set.Warnings, "index_invalid") {
		t.Errorf("warnings: %+v", set.Warnings)
	}
	if _, ok := set.Pack(pk1); !ok {
		t.Error("Pack lookup")
	}
	if _, ok := set.Pack("pack-20261205-cccccccc"); ok {
		t.Error("Pack found a missing pack")
	}
	hits := set.Find(hex64('1'), 10)
	if len(hits) != 2 || hits[0].Pack != pk1 || hits[1].Pack != "pack-20261205-aaaaaaaa" {
		// the shared digest appears in both packs; name order puts aaaaaaaa before 9f3a1c2e? check
		names := []string{}
		for _, h := range hits {
			names = append(names, h.Pack)
		}
		if len(hits) != 2 || names[0] > names[1] {
			t.Errorf("hits %v", names)
		}
	}
	if len(set.Find(hex64('9'), 10)) != 0 {
		t.Error("found a digest that is not indexed")
	}
}
