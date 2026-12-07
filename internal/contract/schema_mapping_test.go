package contract

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

// customValidator builds a validator whose fd schema is fdSchema and whose
// other schemas accept any object, to exercise the error mapping on keywords
// the shipped schemas do not use.
func customValidator(t *testing.T, fdSchema string) *Validator {
	t.Helper()
	m := fstest.MapFS{}
	for _, n := range []string{"sdd", "lifecycle", "bundle"} {
		m[n+".schema.json"] = &fstest.MapFile{Data: []byte(fmt.Sprintf(`{"$id":"%s%s.schema.json","type":"object"}`, SchemaIDPrefix, n))}
	}
	m["fd.schema.json"] = &fstest.MapFile{Data: []byte(fdSchema)}
	v, err := NewValidator(m)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func renderIssues(is []Issue) []byte {
	var sb strings.Builder
	for _, i := range is {
		fmt.Fprintf(&sb, "%s\t%s\t%q\n", i.Rule, i.Pointer, i.Message)
	}
	return []byte(sb.String())
}

func TestIssueMappingGoldens(t *testing.T) {
	v := testValidator(t)
	fdSch := func(body string) string {
		return `{"$id":"` + SchemaIDPrefix + `fd.schema.json",` + body + `}`
	}
	anyOf := customValidator(t, fdSch(`"anyOf":[{"required":["a"]},{"properties":{"b":{"type":"integer"}},"required":["b"]}]`))
	oneOf := customValidator(t, fdSch(`"oneOf":[{"required":["a"]},{"required":["b"]}]`))
	esc := customValidator(t, fdSch(`"properties":{"a/b~c":{"type":"string"},"~1":{"type":"object","properties":{"x/y":{"type":"integer"}}}}`))

	mut := func(base func() obj, ptr string, val any) func() []byte {
		return func() []byte {
			d := clone(t, base())
			setPtr(t, d, ptr, val)
			return mustJSON(t, d)
		}
	}
	twoAcc := func() obj {
		d := fdDoc()
		d["acceptance"] = list(obj{"id": "AC-1", "text": "t", "verification": "test"}, obj{"id": "AC-2", "text": "t", "verification": "test"})
		return d
	}
	multi := func() []byte {
		d := clone(t, fdDoc())
		setPtr(t, d, "/title", "")
		setPtr(t, d, "/goal", 5)
		setPtr(t, d, "/scope/includes/0", "")
		setPtr(t, d, "/zzz", 1)
		setPtr(t, d, "/interfaces/0/kind", "x")
		return mustJSON(t, d)
	}
	cases := []struct {
		name string
		val  *Validator
		sch  string
		doc  func() []byte
	}{
		{"nested_object", v, SchemaSDD, mut(sddDoc, "/verification/environment/toolchains/0/version", "")},
		{"array_item", v, SchemaFD, mut(twoAcc, "/acceptance/1/verification", "magic")},
		{"additional_property", v, SchemaFD, mut(fdDoc, "/scope/extra", 1)},
		{"several_sorted", v, SchemaFD, multi},
		{"missing_required", v, SchemaFD, func() []byte { return []byte(`{"schema":"forgia.fd/v1"}`) }},
		{"conditional_then", v, SchemaLifecycle, mut(lifecycleDoc, "/status", "ready")},
		{"conditional_not", v, SchemaLifecycle, mut(lifecycleDoc, "/contract_revision", hex64('a'))},
		{"bundle_ref_chain", v, SchemaBundle, mut(bundleDoc, "/contract/limits/max_attempts", 99)},
		{"bundle_conditional", v, SchemaBundle, mut(bundleDoc, "/dependencies/1/item_revision", hex64('4'))},
		{"anyof_causes", anyOf, SchemaFD, func() []byte { return []byte(`{"schema":"forgia.fd/v1","b":"x"}`) }},
		{"oneof_causes", oneOf, SchemaFD, func() []byte { return []byte(`{"schema":"forgia.fd/v1","a":1,"b":2}`) }},
		{"pointer_escaping", esc, SchemaFD, func() []byte { return []byte(`{"schema":"forgia.fd/v1","a/b~c":1,"~1":{"x/y":"s"}}`) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.doc()
			is1 := tc.val.Validate(tc.sch, doc)
			is2 := tc.val.Validate(tc.sch, doc)
			if len(is1) == 0 {
				t.Fatal("expected issues")
			}
			if string(renderIssues(is1)) != string(renderIssues(is2)) {
				t.Fatal("two runs differ")
			}
			golden(t, "schema/"+tc.name+".golden", renderIssues(is1))
		})
	}
	t.Run("pointer escaping is RFC 6901", func(t *testing.T) {
		is := esc.Validate(SchemaFD, []byte(`{"schema":"forgia.fd/v1","a/b~c":1,"~1":{"x/y":"s"}}`))
		var ptrs []string
		for _, i := range is {
			ptrs = append(ptrs, i.Pointer)
		}
		got := strings.Join(ptrs, ",")
		if got != "/a~1b~0c,/~01/x~1y" {
			t.Fatalf("pointers = %s", got)
		}
	})
}

func TestIssueTruncation(t *testing.T) {
	v := testValidator(t)
	d := fdDoc()
	var acc []any
	for i := 0; i < 70; i++ {
		acc = append(acc, obj{"id": fmt.Sprintf("AC-%d", i), "text": "t", "verification": "bad"})
	}
	d["acceptance"] = acc
	raw := mustJSON(t, d)
	is := v.Validate(SchemaFD, raw)
	if len(is) != MaxIssues {
		t.Fatalf("got %d issues, want %d", len(is), MaxIssues)
	}
	last := is[len(is)-1]
	if last.Rule != "schema_truncated" || last.Message != "21 further issues omitted" {
		t.Fatalf("last = %+v", last)
	}
	for _, i := range is[:len(is)-1] {
		if i.Rule != "schema" {
			t.Fatalf("unexpected %+v", i)
		}
	}
	again := v.Validate(SchemaFD, raw)
	if string(renderIssues(is)) != string(renderIssues(again)) {
		t.Fatal("two runs differ")
	}
	// exactly 50 issues are all kept
	d["acceptance"] = acc[:MaxIssues]
	is = v.Validate(SchemaFD, mustJSON(t, d))
	if len(is) != MaxIssues || is[len(is)-1].Rule == "schema_truncated" {
		t.Fatalf("exactly %d issues must not truncate: got %d, last %+v", MaxIssues, len(is), is[len(is)-1])
	}
}

func TestBundleLimits(t *testing.T) {
	v := testValidator(t)
	t.Run("depth: contract at 32 passes, 33 refused, bundle at 41 refused", func(t *testing.T) {
		mk := func(depth int) []byte {
			// bundle(1) > contract(2) > extensions(3) > example.org(4) > nested objects
			inner := "1"
			for i := 0; i < depth-3; i++ {
				inner = `{"k":` + inner + `}`
			}
			d := clone(t, bundleDoc())
			setPtr(t, d, "/contract/extensions", obj{"example.org": 1})
			s := strings.Replace(string(mustJSON(t, d)), `"example.org":1`, `"example.org":`+inner, 1)
			return []byte(s)
		}
		// the embedded contract has depth total-1: the bundle total of 33 holds a contract of depth 32
		if is := v.Validate(SchemaBundle, mk(33)); len(is) != 0 {
			t.Errorf("total depth 33: %+v", is)
		}
		is := v.Validate(SchemaBundle, mk(34))
		if len(is) != 1 || is[0].Pointer != "/contract" || !strings.Contains(is[0].Message, "nesting") {
			t.Errorf("total depth 34: %+v", is)
		}
		if _, err := CanonicalLimit(mk(40), MaxBundleDepth); err != nil {
			t.Errorf("canonical at bundle depth 40: %v", err)
		}
		is = v.Validate(SchemaBundle, mk(41))
		if len(is) != 1 || is[0].Rule != "json_invalid" {
			t.Errorf("total depth 41: %+v", is)
		}
	})
	t.Run("bundle cap is 512 KiB", func(t *testing.T) {
		build := func(size int) []byte {
			d := bundleDoc()
			ext := obj{}
			d["contract"].(obj)["extensions"] = ext
			// two contract-sized halves stay under 256 KiB each for the contract
			cur := len(mustJSON(t, d))
			need := size - cur
			for n := 0; need > 0; n++ {
				key := fmt.Sprintf("pad.k%03d", n)
				ov := len(`,"` + key + `":""`)
				chunk := need - ov
				if chunk > 8000 {
					chunk = 8000
				}
				if rem := need - ov - chunk; rem > 0 && rem <= ov {
					chunk -= ov + 1
				}
				ext[key] = strings.Repeat("p", chunk)
				need -= ov + chunk
				if n == 30 {
					break
				}
			}
			return mustJSON(t, d)
		}
		doc := build(200 << 10)
		if is := v.Validate(SchemaBundle, doc); len(is) != 0 {
			t.Errorf("200 KiB bundle refused: %+v", is)
		}
		over := append(append([]byte(nil), doc...), make([]byte, MaxBundleBytes)...)
		if is := v.Validate(SchemaBundle, over); len(is) != 1 || is[0].Rule != "document_too_large" {
			t.Errorf("oversized bundle accepted: %+v", is)
		}
	})
	t.Run("embedded contract over 256 KiB is refused", func(t *testing.T) {
		d := bundleDoc()
		ext := obj{}
		d["contract"].(obj)["extensions"] = ext
		for n := 0; n < 40; n++ {
			ext[fmt.Sprintf("pad.k%03d", n)] = strings.Repeat("p", 7000)
		}
		raw := mustJSON(t, d)
		if len(raw) > MaxBundleBytes {
			t.Fatal("fixture too big for the bundle cap")
		}
		is := v.Validate(SchemaBundle, raw)
		if len(is) != 1 || is[0].Rule != "document_too_large" || is[0].Pointer != "/contract" {
			t.Errorf("got %+v", is)
		}
	})
}

func TestMaximalBundleValidates(t *testing.T) {
	v := testValidator(t)
	d := bundleDoc()
	ext := obj{}
	d["contract"].(obj)["extensions"] = ext
	cur := len(mustJSON(t, d["contract"]))
	for n := 0; cur < 250<<10; n++ { // a contract close to its 256 KiB limit
		ext[fmt.Sprintf("pad.k%03d", n)] = strings.Repeat("p", 8000)
		cur += 8020
	}
	pat := func(c byte, size, n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = strings.Repeat(string(c), size)
		}
		return out
	}
	d["effective_permissions"] = obj{"write": pat('w', 100, 1000), "forbidden": pat('f', 100, 1000), "deny_write": pat('d', 10, 1000)}
	raw := mustJSON(t, d)
	if len(raw) > MaxBundleBytes || len(raw) < 400<<10 {
		t.Fatalf("fixture size %d is not near the bundle limit", len(raw))
	}
	if is := v.Validate(SchemaBundle, raw); len(is) != 0 {
		t.Fatalf("maximal bundle refused: %+v", is)
	}
	c, err := CanonicalLimit(raw, MaxBundleDepth)
	if err != nil || len(c) > MaxBundleBytes {
		t.Fatalf("canonical: %v %d", err, len(c))
	}
	// the contract alone is within its own cap
	if len(mustJSON(t, d["contract"])) > MaxContractBytes {
		t.Fatal("embedded contract over its cap")
	}
}

func TestIssueLocationAndHelpers(t *testing.T) {
	if (Issue{Path: "a.json"}).Location() != "a.json" || (Issue{Path: "a.json", Pointer: "/x"}).Location() != "a.json#/x" {
		t.Fatal("Location")
	}
	if HasErrors([]Issue{{Severity: SeverityWarning}}) || !HasErrors([]Issue{{Severity: SeverityError}}) {
		t.Fatal("HasErrors")
	}
}
