package steering

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
)

// T1: every refusal of ReadPackage has its rule ID.
func TestReadPackageRejects(t *testing.T) {
	fx := fixture(t, "1.0.0")
	good := fx.entries(t)
	with := func(extra ...entry) []byte { return zipOf(t, "", append(append([]entry{}, good...), extra...)...) }
	named := func(name string) []byte { return with(entry{name: name, data: []byte("x")}) }
	fake := func(name string, method uint16, declared, compressed uint64) entry {
		return entry{name: name, data: make([]byte, compressed), hdr: func(h *zip.FileHeader) {
			h.Method, h.UncompressedSize64, h.CompressedSize64 = method, declared, compressed
		}}
	}
	var many, big []entry
	for i := 0; i <= MaxMembers; i++ {
		many = append(many, entry{name: fmt.Sprintf("f%03d.md", i)})
	}
	for i := 0; i < 17; i++ {
		big = append(big, fake(fmt.Sprintf("big%02d.md", i), zip.Deflate, MaxMemberBytes, 4096))
	}
	changed := fixture(t, "1.0.0")
	changed.docs[docPinMap].body += "edited\n"
	swap := func(i int, e entry) []byte {
		es := append([]entry{}, good...)
		es[i] = e
		return zipOf(t, "", es...)
	}
	short := deflated(t, good[1].name, good[1].data[:10])
	short.hdr = func(h *zip.FileHeader) {
		h.Method, h.UncompressedSize64 = zip.Deflate, uint64(len(good[1].data))
	}

	cases := []struct {
		name, rule string
		zip        []byte
		want       string // expected digest; "" means the true one
	}{
		{"archive too large", "steering_archive_size", make([]byte, MaxArchiveBytes+1), ""},
		{"digest differs", "steering_archive_digest", with(), strings.Repeat("0", 64)},
		{"digest empty", "steering_archive_digest", with(), "-"},
		{"digest uppercase", "steering_archive_digest", with(), strings.ToUpper(sum(with()))},
		{"not a zip", "zip_invalid", []byte("not a zip"), ""},
		{"comment", "zip_comment", zipOf(t, "hello", good...), ""},
		{"too many entries", "zip_too_many", zipOf(t, "", many...), ""},
		{"traversal", "zip_name", named("../x.md"), ""},
		{"inner traversal", "zip_name", named("guides/../../x.md"), ""},
		{"absolute", "zip_name", named("/abs.md"), ""},
		{"backslash", "zip_name", named(`a\b.md`), ""},
		{"drive", "zip_name", named("C:/x.md"), ""},
		{"hidden", "zip_name", named(".hidden.md"), ""},
		{"empty segment", "zip_name", named("a//b.md"), ""},
		{"directory entry", "zip_name", with(entry{name: "dir/"}), ""},
		{"device name", "zip_name", named("guides/CON.md"), ""},
		{"trailing dot", "zip_name", named("guides./x.md"), ""},
		{"non-ASCII", "zip_name", named("gu\u00efdes/x.md"), ""},
		{"control character", "zip_name", named("a\x01b.md"), ""},
		{"too deep", "zip_name", named("a/b/c/d/e/f/g/h/i.md"), ""},
		{"too long", "zip_name", named(strings.Repeat("a", 198) + ".md"), ""},
		{"duplicate", "zip_duplicate", with(entry{name: good[1].name, data: good[1].data}), ""},
		{"case collision", "zip_duplicate", named("Guides/cad/layout-rules.md"), ""},
		{"symlink", "zip_non_regular", with(entry{name: "link.md", data: []byte("x"), hdr: func(h *zip.FileHeader) { h.SetMode(fs.ModeSymlink | 0o777) }}), ""},
		{"encrypted", "zip_encrypted", with(entry{name: "enc.md", data: []byte("x"), hdr: func(h *zip.FileHeader) { h.Flags |= 0x1 }}), ""},
		{"method", "zip_method", with(fake("bz.md", 12, 1, 1)), ""},
		{"stored sizes differ", "zip_size_mismatch", with(fake("s.md", zip.Store, 5, 4)), ""},
		{"member too large", "zip_member_size", with(fake("m.md", zip.Deflate, MaxMemberBytes+1, 4096)), ""},
		{"ratio", "zip_ratio", with(fake("r.md", zip.Deflate, 1<<20, 10)), ""},
		{"total too large", "zip_total_size", zipOf(t, "", big...), ""},
		{"no manifest", "steering_manifest_missing", zipOf(t, "", good[1:]...), ""},
		{"manifest invalid", "steering_manifest_invalid", swap(0, entry{name: ManifestName, data: []byte("{}\n")}), ""},
		{"undeclared member", "steering_undeclared_member", named("guides/extra.md"), ""},
		{"member missing", "steering_member_missing", zipOf(t, "", good[:len(good)-1]...), ""},
		{"member digest differs", "steering_member_mismatch", swap(3, changed.entries(t)[3]), ""},
		{"member size differs", "steering_member_mismatch", swap(1, entry{name: good[1].name, data: good[1].data[:20]}), ""},
		{"member yields less than declared", "zip_size_mismatch", swap(1, short), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want := c.want
			if want == "" {
				want = sum(c.zip)
			}
			pkg, err := ReadPackage(c.zip, want)
			if pkg != nil {
				t.Fatal("a refused package was returned")
			}
			wantRule(t, err, c.rule)
		})
	}

	t.Run("deflated members are accepted", func(t *testing.T) {
		es := []entry{good[0]}
		for _, e := range good[1:] {
			es = append(es, deflated(t, e.name, e.data))
		}
		b := zipOf(t, "", es...)
		pkg, err := ReadPackage(b, sum(b))
		if err != nil || pkg.PackageDigest != fixtureDigest || pkg.ArchiveSHA256 != sum(b) {
			t.Fatalf("%v %+v", err, pkg)
		}
	})
}

// T2: the manifest is strict.
func TestParseManifestRules(t *testing.T) {
	fx := fixture(t, "1.0.0")
	raw := fx.manifest(t)
	if m, issues := ParseManifest(raw); len(issues) > 0 || m.ID != "pcb-example" || len(m.Documents) != 4 || len(m.Examples) != 1 || sum(raw) != fixtureDigest {
		t.Fatalf("the fixture manifest is not accepted or not the revision 1 fixture: %v %s", issues, sum(raw))
	}
	// edit applies a change to the generic form of the fixture manifest.
	edit := func(f func(m map[string]any, doc0 map[string]any)) []byte {
		tree, err := contract.ParseStrict(raw)
		if err != nil {
			t.Fatal(err)
		}
		m := toMap(tree).(map[string]any)
		f(m, m["documents"].([]any)[0].(map[string]any))
		b, err := canonicalLine(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	set := func(key string, v any) []byte { return edit(func(m, _ map[string]any) { m[key] = v }) }
	doc := func(key string, v any) []byte { return edit(func(_, d map[string]any) { d[key] = v }) }
	example := func(p string) []byte {
		return edit(func(m, _ map[string]any) {
			m["examples"] = []any{map[string]any{"path": p, "sha256": strings.Repeat("a", 64), "size": 1}}
		})
	}
	bad := map[string][]byte{
		"not canonical":              bytes.ReplaceAll(raw, []byte(`,"id":`), []byte(`, "id":`)),
		"no trailing newline":        bytes.TrimSuffix(raw, []byte("\n")),
		"duplicate key":              bytes.Replace(raw, []byte(`{"description"`), []byte(`{"id":"x","description"`), 1),
		"not JSON":                   []byte("guides\n"),
		"too large":                  append(bytes.Repeat([]byte(" "), MaxManifestBytes), raw...),
		"unknown member":             set("hooks", []any{}),
		"unknown document member":    doc("run", "x"),
		"schema":                     set("schema", "forgia.steering-package/v2"),
		"id uppercase":               set("id", "PCB"),
		"id with dot":                set("id", "pcb.example"),
		"version range":              set("version", "^1.0.0"),
		"version two parts":          set("version", "1.0"),
		"version leading zero":       set("version", "01.0.0"),
		"version suffix":             set("version", "1.0.0-rc1"),
		"title with newline":         set("title", "a\nb"),
		"title missing":              edit(func(m, _ map[string]any) { delete(m, "title") }),
		"no documents":               set("documents", []any{}),
		"documents not a list":       set("documents", "x"),
		"extensions not an object":   set("extensions", "x"),
		"repeated scope":             set("scopes", []any{map[string]any{"id": "cad", "title": "A"}, map[string]any{"id": "cad", "title": "B"}}),
		"repeated document id":       doc("id", "cad-review-checklist"),
		"document not markdown":      doc("path", "guides/cad/layout-rules.txt"),
		"path traversal":             doc("path", "../layout-rules.md"),
		"path repeated without case": doc("path", "Guides/cad/Review-checklist.md"),
		"path below another member":  example("guides/cad/layout-rules.md/x.md"),
		"path is the manifest":       example("Steering.json"),
		"phases out of order":        doc("phases", []any{"implement", "design"}),
		"phase unknown":              doc("phases", []any{"deploy"}),
		"phase repeated":             doc("phases", []any{"design", "design"}),
		"phases joined":              doc("phases", []any{"design,implement"}),
		"phases empty":               doc("phases", []any{}),
		"scope not declared":         doc("scopes", []any{"thermal"}),
		"scope repeated":             doc("scopes", []any{"cad", "cad"}),
		"sha256 uppercase":           doc("sha256", strings.Repeat("A", 64)),
		"size negative":              doc("size", -1),
		"size too large":             doc("size", MaxMemberBytes+1),
		"size not a number":          doc("size", "326"),
	}
	for name, b := range bad {
		t.Run(name, func(t *testing.T) {
			_, issues := ParseManifest(b)
			if len(issues) == 0 {
				t.Fatal("accepted")
			}
			for _, is := range issues {
				if is.Rule != "steering_manifest_invalid" || is.Severity != contract.SeverityError || is.Path != ManifestName {
					t.Fatalf("issue %+v", is)
				}
			}
		})
	}
	good := map[string][]byte{
		"extensions object": set("extensions", map[string]any{"x-proposed": []any{1, "a"}}),
		"no examples":       edit(func(m, _ map[string]any) { delete(m, "examples") }),
		"unscoped document": doc("scopes", []any{}),
	}
	for name, b := range good {
		if _, issues := ParseManifest(b); len(issues) > 0 {
			t.Errorf("%s: %v", name, issues)
		}
	}
}

// toMap converts a strict tree to the generic form of encoding/json.
func toMap(v *contract.Value) any {
	switch v.Kind {
	case contract.KindObject:
		m := map[string]any{}
		for _, mem := range v.Members {
			m[mem.Key] = toMap(mem.Val)
		}
		return m
	case contract.KindArray:
		l := []any{}
		for _, it := range v.Items {
			l = append(l, toMap(it))
		}
		return l
	case contract.KindString:
		return v.Str
	case contract.KindInt:
		return v.Int
	case contract.KindBool:
		return v.Bool
	}
	return nil
}

func TestValidPackagePathAndVersions(t *testing.T) {
	for _, p := range []string{"a.md", "guides/cad/layout-rules.md", "A1/b_c-d.e.md", "a/b/c/d/e/f/g/h.md"} {
		if !ValidPackagePath(p) {
			t.Errorf("%q refused", p)
		}
	}
	for _, p := range []string{"", ".", "a/./b.md", "a/", "-a.md", "_a.md", "a b.md", "aux", "LPT1.txt", "com9.md", "a/nul.tar.gz"} {
		if ValidPackagePath(p) {
			t.Errorf("%q accepted", p)
		}
	}
	order := []string{"0.0.1", "0.1.0", "0.9.9", "0.10.0", "1.0.0", "1.0.10", "1.2.0", "10.0.0", "99999999999999999999.0.0"}
	for i := range order {
		for j := range order {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareVersions(order[i], order[j]); got != want {
				t.Errorf("compare %s %s = %d", order[i], order[j], got)
			}
		}
		if !ValidVersion(order[i]) {
			t.Errorf("%s refused", order[i])
		}
	}
}

// A manifest that lists a file and another file below it (also when the names
// differ only in case) is refused by ReadPackage, so no install can start and
// fail half way at the directory that cannot be created.
func TestFileAncestorConflictRefused(t *testing.T) {
	for _, pair := range [][2]string{
		{"examples/node", "examples/node/data.md"},
		{"examples/node/data.md", "examples/node"},
		{"examples/Node", "EXAMPLES/node/data.md"},
		{"examples/a/b", "examples/a/b/c/d.md"},
		{"guides/cad/layout-rules.md", "guides/cad/layout-rules.md/notes.md"},
	} {
		t.Run(pair[0]+" and "+pair[1], func(t *testing.T) {
			fx := fixture(t, "1.0.0")
			for _, p := range pair {
				if p != fx.docs[docLayout].path {
					fx.examples = append(fx.examples, doc{path: p, body: "x\n"})
				}
			}
			if _, issues := ParseManifest(fx.manifest(t)); len(issues) == 0 {
				t.Fatal("the manifest was accepted")
			}
			b, digest := fx.zip(t)
			pkg, err := ReadPackage(b, digest)
			if pkg != nil {
				t.Fatal("the package was returned")
			}
			wantRule(t, err, "steering_manifest_invalid")
		})
	}
	// Sibling files in one directory are not a conflict.
	fx := fixture(t, "1.0.0")
	fx.examples = append(fx.examples, doc{path: "examples/node/data.md", body: "x\n"}, doc{path: "examples/node/more.md", body: "y\n"})
	s, _ := newVault(t)
	install(t, s, fx)
}
