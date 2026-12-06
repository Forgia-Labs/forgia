package contract

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCanonicalVectors(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"empty object", `{}`, `{}`},
		{"whitespace", " {\n \"b\" : 1 ,\t\"a\" : [ 1 , 2 ] }\r\n", `{"a":[1,2],"b":1}`},
		{"rfc 3.2.1 integers", `{"x":[56,{"d":true,"10":null,"1":[]}]}`, `{"x":[56,{"1":[],"10":null,"d":true}]}`},
		{"rfc 3.2.2 strings", `{"s":"\u20ac$\u000F\u000aA'\u0042\u0022\u005c\\\"\/"}`, "{\"s\":\"€$\\u000f\\nA'B\\\"\\\\\\\\\\\"/\"}"},
		{"rfc 3.2.3 sorting",
			`{"\u20ac":"Euro Sign","\r":"Carriage Return","\ufb33":"Hebrew Letter Dalet With Dagesh","1":"One","\ud83d\ude00":"Emoji: Grinning Face","\u0080":"Control","\u00f6":"Latin Small Letter O With Diaeresis"}`,
			"{\"\\r\":\"Carriage Return\",\"1\":\"One\",\"\u0080\":\"Control\",\"ö\":\"Latin Small Letter O With Diaeresis\",\"€\":\"Euro Sign\",\"😀\":\"Emoji: Grinning Face\",\"\ufb33\":\"Hebrew Letter Dalet With Dagesh\"}"},
		{"escapes", `{"a":"\b\t\n\f\r\"\\\u0001\u001f\u007f\u2028"}`, "{\"a\":\"\\b\\t\\n\\f\\r\\\"\\\\\\u0001\\u001f\u007f\u2028\"}"},
		{"escaped key sorted after unescape", `{"b":1,"\u0061":2}`, `{"a":2,"b":1}`},
		{"integers", `{"a":-5,"b":0,"c":9007199254740991,"d":-9007199254740991}`, `{"a":-5,"b":0,"c":9007199254740991,"d":-9007199254740991}`},
		{"literals", `{"t":true,"f":false,"n":null}`, `{"f":false,"n":null,"t":true}`},
		{"prefix key order", `{"ab":1,"a":2}`, `{"a":2,"ab":1}`},
		{"surrogate pair escape equals raw", `{"k":"\ud83d\ude00"}`, `{"k":"😀"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Canonical([]byte(tc.in))
			if err != nil {
				t.Fatalf("Canonical: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestCanonicalUTF16Order(t *testing.T) {
	got, err := Canonical([]byte(`{"\ufb33":1,"😀":2,"€":3}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"€\":3,\"😀\":2,\"\ufb33\":1}"
	if string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestDigestAndCanonicalOf(t *testing.T) {
	d1, err := Digest([]byte(`{"b":1,"a":2}`))
	if err != nil {
		t.Fatal(err)
	}
	d2, _ := Digest([]byte(`{ "a" : 2, "b" : 1 }`))
	if d1 != d2 || len(d1) != 64 {
		t.Fatalf("digests differ or malformed: %s %s", d1, d2)
	}
	if _, err := Digest([]byte(`[1]`)); err == nil {
		t.Fatal("Digest accepted a non-object")
	}
	c, err := CanonicalOf(map[string]any{"b": 1, "a": "<&>"})
	if err != nil {
		t.Fatal(err)
	}
	if string(c) != `{"a":"<&>","b":1}` {
		t.Fatalf("CanonicalOf = %s", c)
	}
	if _, err := CanonicalOf(map[string]any{"f": 1.5}); err == nil {
		t.Fatal("CanonicalOf accepted a fraction")
	}
	if _, err := CanonicalOf(func() {}); err == nil {
		t.Fatal("CanonicalOf accepted an unmarshalable value")
	}
}

func nested(n int) string {
	return strings.Repeat(`{"a":`, n) + `1` + strings.Repeat(`}`, n)
}

func TestParseStrictRejections(t *testing.T) {
	deep := func(n int) string { return nested(n) }
	arrDeep := `{"a":` + strings.Repeat("[", 31) + strings.Repeat("]", 31) + `}`
	tests := []struct{ name, in, code string }{
		{"fraction", `{"a":1.0}`, "number_not_integer"},
		{"exponent", `{"a":1e2}`, "number_not_integer"},
		{"exponent upper", `{"a":1E2}`, "number_not_integer"},
		{"minus zero", `{"a":-0}`, "number_not_integer"},
		{"leading zero", `{"a":01}`, "number_not_integer"},
		{"2^53", `{"a":9007199254740992}`, "number_out_of_range"},
		{"-2^53", `{"a":-9007199254740992}`, "number_out_of_range"},
		{"huge", `{"a":123456789012345678901234567890}`, "number_out_of_range"},
		{"bare minus", `{"a":-}`, "syntax"},
		{"number junk", `{"a":1x}`, "syntax"},
		{"lone high surrogate", `{"a":"\ud800"}`, "lone_surrogate"},
		{"lone low surrogate", `{"a":"\udc00"}`, "lone_surrogate"},
		{"reversed pair", `{"a":"\udc00\ud800"}`, "lone_surrogate"},
		{"high then non-low", `{"a":"\ud800\u0041"}`, "lone_surrogate"},
		{"high then text", `{"a":"\ud800x"}`, "lone_surrogate"},
		{"bom", "\xef\xbb\xbf{}", "bom"},
		{"escaped nul", `{"a":"\u0000"}`, "nul"},
		{"raw nul in string", "{\"a\":\"x\x00y\"}", "nul"},
		{"raw nul in key", "{\"\x00\":1}", "nul"},
		{"raw nul value", "{\"a\":\x00}", "nul"},
		{"leading nul", "\x00{}", "nul"},
		{"duplicate keys", `{"a":1,"a":2}`, "duplicate_key"},
		{"duplicate escaped", `{"a":1,"\u0061":2}`, "duplicate_key"},
		{"duplicate nested", `{"o":{"k":1,"k":2}}`, "duplicate_key"},
		{"invalid utf-8", "{\"a\":\"\xff\"}", "invalid_utf8"},
		{"surrogate encoded in utf-8", "{\"a\":\"\xed\xa0\x80\"}", "invalid_utf8"},
		{"depth 33", deep(33), "depth"},
		{"depth by arrays", `{"a":` + strings.Repeat("[", 32) + strings.Repeat("]", 32) + `}`, "depth"},
		{"trailing data", `{} {}`, "trailing_data"},
		{"trailing garbage", `{}x`, "trailing_data"},
		{"empty", ``, "empty"},
		{"only whitespace", "  \n", "empty"},
		{"array top", `[1]`, "not_object"},
		{"string top", `"x"`, "not_object"},
		{"unterminated string", `{"a":"x`, "syntax"},
		{"unterminated object", `{"a":1`, "syntax"},
		{"missing colon", `{"a" 1}`, "syntax"},
		{"missing comma", `{"a":1 "b":2}`, "syntax"},
		{"trailing comma", `{"a":1,}`, "syntax"},
		{"array trailing comma", `{"a":[1,]}`, "syntax"},
		{"unquoted key", `{a:1}`, "syntax"},
		{"bad escape", `{"a":"\x"}`, "syntax"},
		{"short unicode escape", `{"a":"\u12"}`, "syntax"},
		{"raw newline in string", "{\"a\":\"x\ny\"}", "syntax"},
		{"bad literal", `{"a":tru}`, "syntax"},
		{"literal suffix", `{"a":truex}`, "syntax"},
		{"single quotes", `{'a':1}`, "syntax"},
		{"nan", `{"a":NaN}`, "syntax"},
		{"unterminated array", `{"a":[1`, "syntax"},
		{"array missing comma", `{"a":[1 2]}`, "syntax"},
	}
	_ = arrDeep
	v := testValidator(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseStrict([]byte(tc.in))
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("want *ParseError, got %v", err)
			}
			if pe.Code != tc.code {
				t.Fatalf("code %q, want %q (%v)", pe.Code, tc.code, err)
			}
			if _, err := Canonical([]byte(tc.in)); err == nil {
				t.Error("Canonical accepted the document")
			}
			// Validation and canonicalization share the parser: same code.
			issues := v.Validate(SchemaFD, []byte(tc.in))
			if len(issues) != 1 || issues[0].Rule != "json_invalid" || !strings.HasPrefix(issues[0].Message, tc.code+" ") {
				t.Errorf("Validate issues = %+v, want one json_invalid starting with %q", issues, tc.code)
			}
		})
	}
}

func TestParseStrictAccepts(t *testing.T) {
	if _, err := ParseStrict([]byte(nested(32))); err != nil {
		t.Errorf("depth 32 rejected: %v", err)
	}
	if _, err := ParseStrict([]byte(`{"a":` + strings.Repeat("[", 31) + strings.Repeat("]", 31) + `}`)); err != nil {
		t.Errorf("array depth 32 rejected: %v", err)
	}
	for _, in := range []string{`{"a":9007199254740991}`, `{"a":-9007199254740991}`, "{\"a\":\"\\u00e9\\ud83d\\ude00\"}", `{"a":"\u0001"}`} {
		if _, err := ParseStrict([]byte(in)); err != nil {
			t.Errorf("%s rejected: %v", in, err)
		}
	}
	cl, err := CanonicalLimit([]byte(nested(40)), 40)
	if err != nil || len(cl) == 0 {
		t.Errorf("CanonicalLimit depth 40: %v", err)
	}
	if _, err := CanonicalLimit([]byte(nested(41)), 40); err == nil {
		t.Error("CanonicalLimit depth 41 accepted")
	}
	if _, err := CanonicalOfLimit(map[string]any{"a": 1}, 40); err != nil {
		t.Error(err)
	}
}

func TestValueHelpers(t *testing.T) {
	v, err := ParseStrict([]byte(`{"b":[1,{"x":true}],"a":null,"c":"s"}`))
	if err != nil {
		t.Fatal(err)
	}
	if v.Get("a").Kind != KindNull || v.Get("zz") != nil || v.Get("c").Str != "s" {
		t.Fatal("Get misbehaves")
	}
	if (*Value)(nil).Get("a") != nil || v.Get("c").Get("a") != nil {
		t.Fatal("Get on non-objects must return nil")
	}
	if string(v.Serialize()) != `{"a":null,"b":[1,{"x":true}],"c":"s"}` {
		t.Fatalf("Serialize = %s", v.Serialize())
	}
	if d := v.depth(); d != 3 {
		t.Fatalf("depth = %d", d)
	}
	want := map[string]any{"a": nil, "b": []any{json.Number("1"), map[string]any{"x": true}}, "c": "s"}
	if !reflect.DeepEqual(v.toAny(), any(want)) {
		t.Fatalf("toAny = %#v", v.toAny())
	}
}

func FuzzCanonical(f *testing.F) {
	seeds := []string{
		`{}`, `{"a":1}`, `{"b":[1,2,{"c":"d"}],"a":"\u00e9\ud83d\ude00"}`, `{"z":null,"y":true,"x":false}`,
		`{"\u20ac":1,"\r":2,"\ufb33":3,"1":4,"\ud83d\ude00":5}`, `{"a":"\b\t\n\f\r\"\\\u001f"}`,
		`{"a":-9007199254740991}`, `{"a":1.5}`, `[1]`, ``, `{"a":"\ud800"}`, `{"a":1,"a":2}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, doc []byte) {
		c1, err := Canonical(doc)
		if err != nil {
			return
		}
		c2, err := Canonical(c1)
		if err != nil {
			t.Fatalf("canonical output does not parse: %v (%q)", err, c1)
		}
		if string(c1) != string(c2) {
			t.Fatalf("not idempotent: %q vs %q", c1, c2)
		}
		a, err := ParseStrict(doc)
		if err != nil {
			t.Fatal(err)
		}
		b, err := ParseStrict(c1)
		if err != nil {
			t.Fatal(err)
		}
		if !valueEqual(a, b) {
			t.Fatalf("not parse-equal: %q vs %q", doc, c1)
		}
	})
}

// valueEqual compares trees ignoring object member order.
func valueEqual(a, b *Value) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case KindObject:
		if len(a.Members) != len(b.Members) {
			return false
		}
		for _, m := range a.Members {
			o := b.Get(m.Key)
			if o == nil || !valueEqual(m.Val, o) {
				return false
			}
		}
	case KindArray:
		if len(a.Items) != len(b.Items) {
			return false
		}
		for i := range a.Items {
			if !valueEqual(a.Items[i], b.Items[i]) {
				return false
			}
		}
	case KindString:
		return a.Str == b.Str
	case KindInt:
		return a.Int == b.Int
	case KindBool:
		return a.Bool == b.Bool
	}
	return true
}
