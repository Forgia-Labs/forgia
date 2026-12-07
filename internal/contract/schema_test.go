package contract

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

type docCase struct {
	name   string
	schema string
	doc    func() obj
}

var validDocs = []docCase{
	{"fd", SchemaFD, fdDoc},
	{"sdd", SchemaSDD, sddDoc},
	{"lifecycle planned", SchemaLifecycle, lifecycleDoc},
	{"lifecycle approved", SchemaLifecycle, lifecycleApprovedDoc},
	{"lifecycle sdd ready", SchemaLifecycle, lifecycleSDDReadyDoc},
	{"lifecycle rejected", SchemaLifecycle, lifecycleRejectedDoc},
	{"bundle", SchemaBundle, bundleDoc},
}

func TestValidFixturesPassAndRoundTrip(t *testing.T) {
	v := testValidator(t)
	for _, tc := range validDocs {
		t.Run(tc.name, func(t *testing.T) {
			raw := mustJSON(t, tc.doc())
			if is := v.Validate(tc.schema, raw); len(is) != 0 {
				t.Fatalf("valid fixture rejected: %+v", is)
			}
			c1, err := Canonical(raw)
			if err != nil {
				t.Fatal(err)
			}
			if is := v.Validate(tc.schema, c1); len(is) != 0 {
				t.Fatalf("canonical form rejected: %+v", is)
			}
			c2, _ := Canonical(c1)
			if string(c1) != string(c2) {
				t.Fatal("canonical form is not stable")
			}
		})
	}
}

// requiredSite is one (object pointer, required property) pair of a fixture.
type requiredSite struct{ ptr, prop string }

type schemaSet struct {
	docs map[string]map[string]any // file name -> parsed schema
}

func loadSchemaSet(t testing.TB) *schemaSet {
	t.Helper()
	ents, err := os.ReadDir("../../schemas/v1")
	if err != nil {
		t.Fatal(err)
	}
	s := &schemaSet{docs: map[string]map[string]any{}}
	for _, e := range ents {
		raw, err := os.ReadFile("../../schemas/v1/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		s.docs[e.Name()] = m
	}
	return s
}

// resolve follows a $ref (relative file and/or #/$defs/name) from file.
func (s *schemaSet) resolve(file string, ref string) (string, map[string]any) {
	f, frag, _ := strings.Cut(ref, "#")
	if f == "" {
		f = file
	}
	node := any(s.docs[f])
	if frag != "" {
		for _, tok := range strings.Split(strings.TrimPrefix(frag, "/"), "/") {
			node = node.(map[string]any)[tok]
		}
	}
	return f, node.(map[string]any)
}

// collect walks instance and schema in parallel and records every required
// property that is present in the instance.
func (s *schemaSet) collect(file string, sch map[string]any, inst any, ptr string, out *[]requiredSite) {
	if ref, ok := sch["$ref"].(string); ok {
		f, n := s.resolve(file, ref)
		s.collect(f, n, inst, ptr, out)
		return
	}
	for _, kw := range []string{"allOf"} {
		if arr, ok := sch[kw].([]any); ok {
			for _, b := range arr {
				s.collect(file, b.(map[string]any), inst, ptr, out)
			}
		}
	}
	for _, kw := range []string{"then", "else"} {
		if b, ok := sch[kw].(map[string]any); ok {
			s.collect(file, b, inst, ptr, out)
		}
	}
	switch in := inst.(type) {
	case map[string]any:
		if req, ok := sch["required"].([]any); ok {
			for _, r := range req {
				if _, present := in[r.(string)]; present {
					*out = append(*out, requiredSite{ptr, r.(string)})
				}
			}
		}
		if props, ok := sch["properties"].(map[string]any); ok {
			for name, sub := range props {
				if child, present := in[name]; present {
					s.collect(file, sub.(map[string]any), child, ptr+"/"+pointerEscape(name), out)
				}
			}
		}
	case []any:
		pre, _ := sch["prefixItems"].([]any)
		for i, el := range in {
			var sub map[string]any
			if i < len(pre) {
				sub = pre[i].(map[string]any)
			} else if it, ok := sch["items"].(map[string]any); ok {
				sub = it
			}
			if sub != nil {
				s.collect(file, sub, el, fmt.Sprintf("%s/%d", ptr, i), out)
			}
		}
	}
}

func TestEveryRequiredPropertyIsEnforced(t *testing.T) {
	v := testValidator(t)
	set := loadSchemaSet(t)
	files := map[string]string{SchemaFD: "fd.schema.json", SchemaSDD: "sdd.schema.json", SchemaLifecycle: "lifecycle.schema.json", SchemaBundle: "bundle.schema.json"}
	total := 0
	for _, tc := range validDocs {
		t.Run(tc.name, func(t *testing.T) {
			var sites []requiredSite
			set.collect(files[tc.schema], set.docs[files[tc.schema]], any(clone(t, tc.doc())), "", &sites)
			if len(sites) == 0 {
				t.Fatal("no required sites found")
			}
			seen := map[requiredSite]bool{}
			for _, st := range sites {
				if seen[st] {
					continue
				}
				seen[st] = true
				total++
				d := clone(t, tc.doc())
				setPtr(t, d, st.ptr+"/"+pointerEscape(st.prop), del)
				issues := v.Validate(tc.schema, mustJSON(t, d))
				found := false
				for _, is := range issues {
					if is.Rule == "schema" && is.Pointer == st.ptr {
						found = true
					}
				}
				if !found {
					t.Errorf("deleting %s/%s: no schema issue at %q: %+v", st.ptr, st.prop, st.ptr, issues)
				}
			}
		})
	}
	if total < 100 {
		t.Errorf("only %d required sites exercised", total)
	}
}

type negCase struct {
	name   string
	schema string
	base   func() obj
	ptr    string
	val    any
	want   string // pointer of the expected schema issue; defaults to ptr
}

func TestNegativeCases(t *testing.T) {
	v := testValidator(t)
	long := func(n int) string { return strings.Repeat("a", n) }
	many := func(n int, item any) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = item
		}
		return out
	}
	cases := []negCase{
		// FD
		{"fd wrong schema type", SchemaFD, fdDoc, "/schema", 5, "unsupported_format@/schema"},
		{"fd id pattern", SchemaFD, fdDoc, "/id", "FD-", ""},
		{"fd id too long", SchemaFD, fdDoc, "/id", "FD-12345678901", ""},
		{"fd id wrong prefix", SchemaFD, fdDoc, "/id", "SDD-001", ""},
		{"fd id with space", SchemaFD, fdDoc, "/id", "FD-1 2", ""},
		{"fd title empty", SchemaFD, fdDoc, "/title", "", ""},
		{"fd title newline", SchemaFD, fdDoc, "/title", "a\nb", ""},
		{"fd title control", SchemaFD, fdDoc, "/title", "a\u0001b", ""},
		{"fd title c1", SchemaFD, fdDoc, "/title", "a\u0085b", ""},
		{"fd title line separator", SchemaFD, fdDoc, "/title", "a b", ""},
		{"fd title 201", SchemaFD, fdDoc, "/title", long(201), ""},
		{"fd markdown path wrong", SchemaFD, fdDoc, "/markdown/path", "other.md", ""},
		{"fd markdown path sdd", SchemaFD, fdDoc, "/markdown/path", "SDD-001.md", ""},
		{"fd markdown sha upper", SchemaFD, fdDoc, "/markdown/sha256", strings.Repeat("A", 64), ""},
		{"fd markdown sha short", SchemaFD, fdDoc, "/markdown/sha256", "abc", ""},
		{"fd markdown extra", SchemaFD, fdDoc, "/markdown/x", 1, "/markdown"},
		{"fd extra top key", SchemaFD, fdDoc, "/bogus", 1, "schema@"},
		{"fd goal empty", SchemaFD, fdDoc, "/goal", "", ""},
		{"fd goal not string", SchemaFD, fdDoc, "/goal", 7, ""},
		{"fd scope extra", SchemaFD, fdDoc, "/scope/other", list(), "/scope"},
		{"fd scope item empty", SchemaFD, fdDoc, "/scope/includes/0", "", ""},
		{"fd scope not array", SchemaFD, fdDoc, "/scope/includes", "x", ""},
		{"fd permission pattern empty", SchemaFD, fdDoc, "/permissions/write/0", "", ""},
		{"fd permission pattern 257", SchemaFD, fdDoc, "/permissions/write/0", long(257), ""},
		{"fd permissions extra", SchemaFD, fdDoc, "/permissions/deny", list(), "/permissions"},
		{"fd guideline sha bad", SchemaFD, fdDoc, "/guidelines/0/sha256", "zz", ""},
		{"fd guideline path empty", SchemaFD, fdDoc, "/guidelines/0/path", "", ""},
		{"fd guideline path 513", SchemaFD, fdDoc, "/guidelines/0/path", long(513), ""},
		{"fd guideline extra", SchemaFD, fdDoc, "/guidelines/0/x", 1, "/guidelines/0"},
		{"fd interface kind enum", SchemaFD, fdDoc, "/interfaces/0/kind", "both", ""},
		{"fd interface ref not allowed", SchemaFD, fdDoc, "/interfaces/0/ref", "SDD-001", "/interfaces/0"},
		{"fd planned id bad", SchemaFD, fdDoc, "/planned_sdds/0/id", "FD-001", ""},
		{"fd planned extra", SchemaFD, fdDoc, "/planned_sdds/0/x", 1, "/planned_sdds/0"},
		{"fd acceptance id bad", SchemaFD, fdDoc, "/acceptance/0/id", "-x", ""},
		{"fd acceptance id long", SchemaFD, fdDoc, "/acceptance/0/id", long(33), ""},
		{"fd acceptance verification enum", SchemaFD, fdDoc, "/acceptance/0/verification", "magic", ""},
		{"fd inputs empty", SchemaFD, fdDoc, "/inputs", list(), ""},
		{"fd inputs wrong ref", SchemaFD, fdDoc, "/inputs/0/ref", "file:other", ""},
		{"fd inputs two", SchemaFD, fdDoc, "/inputs", list(obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')}, obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')}), ""},
		{"fd extensions bad key", SchemaFD, fdDoc, "/extensions", obj{"Bad": 1}, "/extensions"},
		{"fd extensions no dot", SchemaFD, fdDoc, "/extensions", obj{"nodot": 1}, "/extensions"},
		{"fd extensions not object", SchemaFD, fdDoc, "/extensions", list(), ""},
		{"fd maxItems 501", SchemaFD, fdDoc, "/scope/includes", many(501, "x"), ""},
		{"fd planned maxItems 501", SchemaFD, fdDoc, "/planned_sdds", many(501, obj{"id": "SDD-001", "title": "t"}), ""},
		{"fd goal 8193 chars", SchemaFD, fdDoc, "/goal", long(8193), ""},
		// SDD
		{"sdd wrong schema value", SchemaSDD, sddDoc, "/schema", "forgia.fd/v1", "unsupported_format@/schema"},
		{"sdd id fd form", SchemaSDD, sddDoc, "/id", "FD-001", ""},
		{"sdd fd bad", SchemaSDD, sddDoc, "/fd", "SDD-001", ""},
		{"sdd planned_sdds present", SchemaSDD, sddDoc, "/planned_sdds", list(), "schema@"},
		{"sdd markdown path fd form", SchemaSDD, sddDoc, "/markdown/path", "FD-3fa2.md", ""},
		{"sdd interface ref bad", SchemaSDD, sddDoc, "/interfaces/0/ref", "FD-001", ""},
		{"sdd dependency requires", SchemaSDD, sddDoc, "/dependencies/0/requires", "approved", ""},
		{"sdd dependency extra", SchemaSDD, sddDoc, "/dependencies/0/x", 1, "/dependencies/0"},
		{"sdd inputs order swapped", SchemaSDD, sddDoc, "/inputs", list(
			obj{"ref": "fd:/permissions/write#covering", "sha256": hex64('e')},
			obj{"ref": "fd:/permissions/forbidden", "sha256": hex64('d')},
			obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')}), "/inputs/0/ref"},
		{"sdd inputs too few", SchemaSDD, sddDoc, "/inputs", list(obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')}), ""},
		{"sdd inputs four", SchemaSDD, sddDoc, "/inputs", list(
			obj{"ref": "fd:/permissions/forbidden", "sha256": hex64('d')},
			obj{"ref": "fd:/permissions/write#covering", "sha256": hex64('e')},
			obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')},
			obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')}), ""},
		{"sdd os pattern", SchemaSDD, sddDoc, "/verification/environment/os/0", "Linux", ""},
		{"sdd os 33", SchemaSDD, sddDoc, "/verification/environment/os/0", strings.Repeat("a", 33), ""},
		{"sdd toolchain name", SchemaSDD, sddDoc, "/verification/environment/toolchains/0/name", "-go", ""},
		{"sdd toolchain version empty", SchemaSDD, sddDoc, "/verification/environment/toolchains/0/version", "", ""},
		{"sdd notes not string", SchemaSDD, sddDoc, "/verification/environment/notes", 1, ""},
		{"sdd command id bad", SchemaSDD, sddDoc, "/verification/commands/0/id", "a b", ""},
		{"sdd command run empty", SchemaSDD, sddDoc, "/verification/commands/0/run", "", ""},
		{"sdd test level bad", SchemaSDD, sddDoc, "/verification/required_tests/0/level", "a b", ""},
		{"sdd escalation route", SchemaSDD, sddDoc, "/escalation/0/route", "nobody", ""},
		{"sdd limits zero", SchemaSDD, sddDoc, "/limits/max_attempts", 0, ""},
		{"sdd limits 21", SchemaSDD, sddDoc, "/limits/max_attempts", 21, ""},
		{"sdd limits fraction", SchemaSDD, sddDoc, "/limits/max_attempts", 1.5, "json_invalid@"},
		{"sdd limits string", SchemaSDD, sddDoc, "/limits/max_attempts", "3", ""},
		{"sdd limits extra", SchemaSDD, sddDoc, "/limits/other", 1, "/limits"},
		{"sdd verification extra", SchemaSDD, sddDoc, "/verification/other", 1, "/verification"},
		{"sdd environment extra", SchemaSDD, sddDoc, "/verification/environment/other", 1, "/verification/environment"},
		// lifecycle
		{"lc kind enum", SchemaLifecycle, lifecycleDoc, "/kind", "adr", ""},
		{"lc fd sdd-form", SchemaLifecycle, lifecycleDoc, "/fd", "SDD-001", ""},
		{"lc fd kind with sdd member", SchemaLifecycle, lifecycleDoc, "/sdd", "SDD-001", "schema@"},
		{"lc fd status ready", SchemaLifecycle, lifecycleDoc, "/status", "ready", "/status"},
		{"lc sdd status approved", SchemaLifecycle, lifecycleSDDReadyDoc, "/status", "approved", "/status"},
		{"lc sdd kind without sdd", SchemaLifecycle, lifecycleSDDReadyDoc, "/sdd", del, "schema@"},
		{"lc contract_revision on planned", SchemaLifecycle, lifecycleDoc, "/contract_revision", hex64('a'), "schema@"},
		{"lc approved without revision", SchemaLifecycle, lifecycleApprovedDoc, "/contract_revision", del, "schema@"},
		{"lc history empty", SchemaLifecycle, lifecycleDoc, "/history", list(), ""},
		{"lc history 501", SchemaLifecycle, lifecycleDoc, "/history", many(501, lifecycleDoc()["history"].([]any)[0]), ""},
		{"lc at format", SchemaLifecycle, lifecycleDoc, "/history/0/at", "2026-12-05 10:00:00", ""},
		{"lc at offset", SchemaLifecycle, lifecycleDoc, "/history/0/at", "2026-12-05T10:00:00+01:00", ""},
		{"lc at fraction", SchemaLifecycle, lifecycleDoc, "/history/0/at", "2026-12-05T10:00:00.5Z", ""},
		{"lc from bad", SchemaLifecycle, lifecycleDoc, "/history/0/from", "weird", ""},
		{"lc to bad", SchemaLifecycle, lifecycleDoc, "/history/0/to", "weird", ""},
		{"lc actor kind", SchemaLifecycle, lifecycleDoc, "/history/0/actor/kind", "robot", ""},
		{"lc actor name leading space", SchemaLifecycle, lifecycleDoc, "/history/0/actor/name", " x", ""},
		{"lc actor name trailing space", SchemaLifecycle, lifecycleDoc, "/history/0/actor/name", "x ", ""},
		{"lc actor name control", SchemaLifecycle, lifecycleDoc, "/history/0/actor/name", "x\ty", ""},
		{"lc actor name empty", SchemaLifecycle, lifecycleDoc, "/history/0/actor/name", "", ""},
		{"lc actor name 129", SchemaLifecycle, lifecycleDoc, "/history/0/actor/name", long(129), ""},
		{"lc actor extra", SchemaLifecycle, lifecycleDoc, "/history/0/actor/x", "y", "/history/0/actor"},
		{"lc rejected without reason", SchemaLifecycle, lifecycleRejectedDoc, "/history/1/reason", del, "/history/1"},
		{"lc reason 2049", SchemaLifecycle, lifecycleRejectedDoc, "/history/1/reason", long(2049), ""},
		{"lc reviewer ref sha", SchemaLifecycle, lifecycleApprovedDoc, "/history/1/reviewer/ref/sha256", "x", ""},
		{"lc reviewer extra", SchemaLifecycle, lifecycleApprovedDoc, "/history/1/reviewer/x", 1, "/history/1/reviewer"},
		// bundle
		{"bundle contract invalid", SchemaBundle, bundleDoc, "/contract/limits/max_attempts", 99, ""},
		{"bundle contract extra", SchemaBundle, bundleDoc, "/contract/zzz", 1, "/contract"},
		{"bundle deny_write 1001", SchemaBundle, bundleDoc, "/effective_permissions/deny_write", many(1001, "*.pem"), ""},
		{"bundle write 1001", SchemaBundle, bundleDoc, "/effective_permissions/write", many(1001, "a"), ""},
		{"bundle permissions extra", SchemaBundle, bundleDoc, "/effective_permissions/other", list(), "/effective_permissions"},
		{"bundle dependency state", SchemaBundle, bundleDoc, "/dependencies/0/state", "done", ""},
		{"bundle archive without revision", SchemaBundle, bundleDoc, "/dependencies/0/item_revision", del, "/dependencies/0"},
		{"bundle active with revision", SchemaBundle, bundleDoc, "/dependencies/1/item_revision", hex64('4'), "/dependencies/1"},
		{"bundle missing with active", SchemaBundle, bundleDoc, "/dependencies/2/source", "active", "/dependencies/2/source"},
		{"bundle finalized with none", SchemaBundle, bundleDoc, "/dependencies/1/source", "none", "/dependencies/1/source"},
		{"bundle requires", SchemaBundle, bundleDoc, "/dependencies/0/requires", "approved", ""},
		{"bundle pin extra", SchemaBundle, bundleDoc, "/pins/0/x", 1, "/pins/0"},
		{"bundle revision bad", SchemaBundle, bundleDoc, "/contract_revision", "nope", ""},
		{"bundle schema value", SchemaBundle, bundleDoc, "/schema", "forgia.bundle/v2", "unsupported_format@/schema"},
	}
	if len(cases) < 60 {
		t.Fatalf("only %d negative cases", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := clone(t, tc.base())
			setPtr(t, d, tc.ptr, tc.val)
			issues := v.Validate(tc.schema, mustJSON(t, d))
			if len(issues) == 0 {
				t.Fatal("document accepted")
			}
			rule, want := "schema", tc.want
			if want == "" {
				want = tc.ptr
			}
			if r, p, ok := strings.Cut(want, "@"); ok {
				if r != "" {
					rule = r
				}
				want = p
			}
			for _, is := range issues {
				if is.Rule == rule && is.Pointer == want {
					return
				}
			}
			t.Fatalf("no %s issue at %q: %+v", rule, want, issues)
		})
	}
}

func TestSchemaValueAndSizeLimits(t *testing.T) {
	v := testValidator(t)
	t.Run("wrong schema value is a single unsupported_format", func(t *testing.T) {
		d := fdDoc()
		d["schema"] = "forgia.sdd/v1"
		d["id"] = "bad"
		is := v.Validate(SchemaFD, mustJSON(t, d))
		if len(is) != 1 || is[0].Rule != "unsupported_format" {
			t.Fatalf("got %+v", is)
		}
	})
	t.Run("unknown schema requested", func(t *testing.T) {
		if is := v.Validate("forgia.nope/v1", []byte(`{}`)); len(is) != 1 || is[0].Rule != "unsupported_format" {
			t.Fatalf("got %+v", is)
		}
		if is := v.ValidateTree("forgia.nope/v1", &Value{Kind: KindObject}); len(is) != 1 {
			t.Fatalf("got %+v", is)
		}
	})
	t.Run("missing schema member is a required issue", func(t *testing.T) {
		d := fdDoc()
		delete(d, "schema")
		is := v.Validate(SchemaFD, mustJSON(t, d))
		if len(is) == 0 || is[0].Rule != "schema" || is[0].Pointer != "" {
			t.Fatalf("got %+v", is)
		}
	})
	t.Run("maxItems 500 passes, 501 fails", func(t *testing.T) {
		for _, n := range []int{500, 501} {
			d := fdDoc()
			items := make([]any, n)
			for i := range items {
				items[i] = "x"
			}
			d["scope"].(obj)["includes"] = items
			is := v.Validate(SchemaFD, mustJSON(t, d))
			if (n == 500) != (len(is) == 0) {
				t.Errorf("n=%d issues=%+v", n, is)
			}
		}
	})
	t.Run("document cap", func(t *testing.T) {
		for _, tc := range []struct {
			size int
			ok   bool
		}{{MaxContractBytes, true}, {MaxContractBytes + 1, false}} {
			doc := padTo(t, fdDoc(), tc.size)
			if len(doc) != tc.size {
				t.Fatalf("pad produced %d bytes, want %d", len(doc), tc.size)
			}
			is := v.Validate(SchemaFD, doc)
			if tc.ok && len(is) != 0 {
				t.Errorf("exact limit refused: %+v", is)
			}
			if !tc.ok && (len(is) != 1 || is[0].Rule != "document_too_large") {
				t.Errorf("limit+1 not refused: %+v", is)
			}
		}
	})
	t.Run("string bytes", func(t *testing.T) {
		d := fdDoc()
		d["goal"] = strings.Repeat("a", 8192)
		if is := v.Validate(SchemaFD, mustJSON(t, d)); len(is) != 0 {
			t.Errorf("8192 bytes refused: %+v", is)
		}
		d["goal"] = strings.Repeat("a", 8193)
		is := v.Validate(SchemaFD, mustJSON(t, d))
		if !hasRule(is, "string_too_long") {
			t.Errorf("8193 bytes accepted: %+v", is)
		}
	})
	t.Run("code points count in schema, bytes in Go", func(t *testing.T) {
		d := fdDoc()
		d["goal"] = strings.Repeat("😀", 8192) // 8192 code points, 32768 bytes
		is := v.Validate(SchemaFD, mustJSON(t, d))
		if len(is) != 1 || is[0].Rule != "string_too_long" || is[0].Pointer != "/goal" {
			t.Errorf("want only string_too_long at /goal, got %+v", is)
		}
		d["goal"] = strings.Repeat("😀", 8193)
		is = v.Validate(SchemaFD, mustJSON(t, d))
		if !hasRule(is, "schema") || !hasRule(is, "string_too_long") {
			t.Errorf("want schema and string_too_long, got %+v", is)
		}
	})
	t.Run("member name bytes", func(t *testing.T) {
		d := fdDoc()
		d["extensions"] = obj{"a." + strings.Repeat("b", 8192): 1}
		is := v.Validate(SchemaFD, mustJSON(t, d))
		if !hasRule(is, "string_too_long") {
			t.Errorf("long member name accepted: %+v", is)
		}
	})
	t.Run("depth", func(t *testing.T) {
		deepExt := func(depth int) []byte {
			// top object is depth 1, extensions depth 2; build to the requested total depth
			inner := "1"
			for i := 0; i < depth-2; i++ {
				inner = `{"k":` + inner + `}`
			}
			d := mustJSON(t, fdDoc())
			s := strings.Replace(string(d), `"extensions":{"example.org":{"k":1}}`, `"extensions":{"example.org":`+inner+`}`, 1)
			return []byte(s)
		}
		if is := v.Validate(SchemaFD, deepExt(33)); len(is) != 1 || is[0].Rule != "json_invalid" {
			t.Errorf("depth 33: %+v", is)
		}
		if is := v.Validate(SchemaFD, deepExt(32)); len(is) != 0 {
			t.Errorf("depth 32: %+v", is)
		}
	})
	t.Run("extension values obey strict parsing", func(t *testing.T) {
		raw := strings.Replace(string(mustJSON(t, fdDoc())), `"k":1`, `"k":1.5`, 1)
		if is := v.Validate(SchemaFD, []byte(raw)); len(is) != 1 || is[0].Rule != "json_invalid" {
			t.Errorf("got %+v", is)
		}
	})
}

func hasRule(is []Issue, rule string) bool {
	for _, i := range is {
		if i.Rule == rule {
			return true
		}
	}
	return false
}

// padTo returns the compact JSON of doc grown with extension strings to
// exactly size bytes.
func padTo(t testing.TB, doc obj, size int) []byte {
	t.Helper()
	ext := doc["extensions"].(obj)
	cur := len(mustJSON(t, doc))
	need := size - cur
	for n := 0; need > 0; n++ {
		key := fmt.Sprintf("pad.k%02d", n)
		ov := len(`,"` + key + `":""`)
		chunk := need - ov
		if chunk > 8000 {
			chunk = 8000
		}
		if rem := need - ov - chunk; rem > 0 && rem <= ov {
			chunk -= ov + 1
		}
		if chunk < 0 {
			t.Fatalf("cannot pad by %d", need)
		}
		ext[key] = strings.Repeat("p", chunk)
		need -= ov + chunk
	}
	return mustJSON(t, doc)
}

func TestMetaSchemas(t *testing.T) {
	set := loadSchemaSet(t)
	ids := map[string]string{}
	for name, doc := range set.docs {
		id, _ := doc["$id"].(string)
		if id != SchemaIDPrefix+name {
			t.Errorf("%s: $id %q does not match the file name", name, id)
		}
		if prev, dup := ids[id]; dup {
			t.Errorf("$id %q used by %s and %s", id, prev, name)
		}
		ids[id] = name
		walkSchema(doc, "", func(ptr string, n map[string]any) {
			if _, ok := n["format"]; ok && !strings.HasSuffix(ptr, "/properties/format") {
				t.Errorf("%s%s: format keyword is forbidden", name, ptr)
			}
			switch n["type"] {
			case "number":
				t.Errorf("%s%s: type number is forbidden", name, ptr)
			case "integer":
				if !intWithin(n["minimum"]) || !intWithin(n["maximum"]) {
					t.Errorf("%s%s: integer without min/max within 2^53-1", name, ptr)
				}
			case "array":
				limit := 500
				if name == "bundle.schema.json" && strings.Contains(ptr, "effective_permissions") {
					limit = 1000
				}
				switch name {
				case "catalog-item.schema.json", "pack-index.schema.json", "release-index.schema.json", "journal.schema.json":
					limit = 2000
				}
				if m, ok := n["maxItems"].(float64); !ok || int(m) > limit {
					t.Errorf("%s%s: array without maxItems <= %d", name, ptr, limit)
				}
			case "string":
				if m, ok := n["maxLength"].(float64); !ok || m > 8192 {
					if _, isConst := n["const"]; !isConst {
						// strings bounded only by a pattern are the fixed-shape identifiers
						if _, hasPattern := n["pattern"]; !hasPattern {
							t.Errorf("%s%s: string without maxLength <= 8192 or pattern", name, ptr)
						}
					}
				}
			}
			if inCondition(ptr) {
				return
			}
			if _, hasProps := n["properties"]; hasProps {
				if ap, ok := n["additionalProperties"]; !ok || ap != false {
					t.Errorf("%s%s: object with properties lacks additionalProperties:false", name, ptr)
				}
			}
		})
	}
	for _, name := range []string{"bundle.schema.json", "common.schema.json", "fd.schema.json", "lifecycle.schema.json", "sdd.schema.json"} {
		if _, ok := set.docs[name]; !ok {
			t.Errorf("contract schema %s is missing", name)
		}
	}
}

// inCondition reports whether ptr lies inside an if/then/else/not subschema,
// which only constrains properties declared by the enclosing object schema.
func inCondition(ptr string) bool {
	for _, seg := range strings.Split(ptr, "/") {
		switch seg {
		case "if", "then", "else", "not":
			return true
		}
	}
	return false
}

func intWithin(v any) bool {
	f, ok := v.(float64)
	return ok && f >= -(1<<53-1) && f <= 1<<53-1
}

func walkSchema(n any, ptr string, fn func(ptr string, n map[string]any)) {
	switch m := n.(type) {
	case map[string]any:
		fn(ptr, m)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walkSchema(m[k], ptr+"/"+k, fn)
		}
	case []any:
		for i, e := range m {
			walkSchema(e, fmt.Sprintf("%s/%d", ptr, i), fn)
		}
	}
}

func TestOffline(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile("../../schemas/v1/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	base := func() fstest.MapFS {
		m := fstest.MapFS{}
		for _, n := range []string{"common", "fd", "sdd", "lifecycle", "bundle"} {
			m[n+".schema.json"] = &fstest.MapFile{Data: read(n + ".schema.json")}
		}
		return m
	}
	t.Run("cross-file refs work and the loader is never needed", func(t *testing.T) {
		calls := 0
		v, err := newValidator(base(), func(string) { calls++ })
		if err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Errorf("loader called %d times for a self-contained set", calls)
		}
		// fd -> common and bundle -> sdd are exercised by the valid fixtures
		for _, tc := range validDocs {
			if is := v.Validate(tc.schema, mustJSON(t, tc.doc())); len(is) != 0 {
				t.Errorf("%s: %+v", tc.name, is)
			}
		}
	})
	t.Run("external https ref fails compilation through the failing loader", func(t *testing.T) {
		m := base()
		bad := strings.Replace(string(read("fd.schema.json")), `"goal": {"$ref": "common.schema.json#/$defs/text"}`, `"goal": {"$ref": "https://example.invalid/evil.schema.json"}`, 1)
		if bad == string(read("fd.schema.json")) {
			t.Fatal("replacement did not apply")
		}
		m["fd.schema.json"] = &fstest.MapFile{Data: []byte(bad)}
		var urls []string
		_, err := newValidator(m, func(u string) { urls = append(urls, u) })
		if err == nil {
			t.Fatal("NewValidator accepted an external reference")
		}
		if len(urls) == 0 || !strings.Contains(urls[0], "example.invalid") {
			t.Errorf("loader was not consulted for the external URL: %v", urls)
		}
	})
	t.Run("missing resource", func(t *testing.T) {
		m := base()
		delete(m, "common.schema.json")
		if _, err := NewValidator(m); err == nil {
			t.Fatal("expected failure without common.schema.json")
		}
	})
	t.Run("missing schema file", func(t *testing.T) {
		m := base()
		delete(m, "lifecycle.schema.json")
		if _, err := NewValidator(m); err == nil {
			t.Fatal("expected failure without lifecycle.schema.json")
		}
	})
	t.Run("id must match file name", func(t *testing.T) {
		m := base()
		m["fd.schema.json"] = &fstest.MapFile{Data: []byte(strings.Replace(string(read("fd.schema.json")), "/v1/fd.schema.json", "/v1/other.schema.json", 1))}
		if _, err := NewValidator(m); err == nil {
			t.Fatal("expected $id mismatch")
		}
	})
	t.Run("id required and under prefix", func(t *testing.T) {
		for _, mut := range []func(string) string{
			func(s string) string { return strings.Replace(s, `"$id"`, `"$idx"`, 1) },
			func(s string) string {
				return strings.Replace(s, "https://forgia-labs.github.io/forgia/schemas/v1/", "https://example.invalid/", 1)
			},
			func(s string) string {
				return strings.Replace(s, `"$id": "https://forgia-labs.github.io/forgia/schemas/v1/fd.schema.json"`, `"$id": 5`, 1)
			},
		} {
			m := base()
			m["fd.schema.json"] = &fstest.MapFile{Data: []byte(mut(string(read("fd.schema.json"))))}
			if _, err := NewValidator(m); err == nil {
				t.Fatal("expected an $id error")
			}
		}
	})
	t.Run("unparsable and non-strict schema", func(t *testing.T) {
		for _, content := range []string{`{`, `{"$id":"x","maximum":1.5}`} {
			m := base()
			m["fd.schema.json"] = &fstest.MapFile{Data: []byte(content)}
			if _, err := NewValidator(m); err == nil {
				t.Fatalf("expected an error for %q", content)
			}
		}
	})
	t.Run("uncompilable schema", func(t *testing.T) {
		m := base()
		m["fd.schema.json"] = &fstest.MapFile{Data: []byte(strings.Replace(string(read("fd.schema.json")), `"type": "object",`, `"type": 5,`, 1))}
		if _, err := NewValidator(m); err == nil {
			t.Fatal("expected a compile error")
		}
	})
	t.Run("unreadable fs", func(t *testing.T) {
		if _, err := NewValidator(errFS{}); err == nil {
			t.Fatal("expected an error")
		}
		m := base()
		m["fd.schema.json"] = &fstest.MapFile{Mode: fs.ModeDir}
		if _, err := NewValidator(m); err == nil {
			t.Fatal("expected a read error")
		}
	})
}

type errFS struct{}

func (errFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }
