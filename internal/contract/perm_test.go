package contract

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/guardrails"
)

func mustPat(t testing.TB, s string) Pattern {
	t.Helper()
	p, err := ParsePattern(s)
	if err != nil {
		t.Fatalf("ParsePattern(%q): %v", s, err)
	}
	return p
}

func TestParsePattern(t *testing.T) {
	long := strings.Repeat("a", 256)
	seg16 := strings.TrimSuffix(strings.Repeat("a/", 16), "/")
	seg17 := strings.TrimSuffix(strings.Repeat("a/", 17), "/")
	cases := []struct {
		in     string
		reason string // "" accepted
	}{
		{"a", ""}, {"a/b/c", ""}, {"*", ""}, {"**", ""}, {"a/**", ""}, {"**/a", ""}, {"*.go", ""}, {"internal/**/*.go", ""},
		{"*o", ""}, {".go", ""}, {".hidden/x", ""}, {"a.b", ""}, {"..x", ""}, {"x..", ""}, {"é/ü", ""}, {"a b", ""}, {"*.", ""},
		{"a-b_c+d@e", ""}, {long, ""}, {seg16, ""}, {"**/**", ""}, {"*/*/*", ""},
		{"", "empty"},
		{"/a", "absolute"}, {"/", "absolute"}, {"/**", "absolute"},
		{`a\b`, "backslash"}, {`\`, "backslash"},
		{"a//b", "empty_segment"}, {"a/", "empty_segment"}, {"a/b/", "empty_segment"}, {"**/", "empty_segment"},
		{".", "dot_segment"}, {"a/./b", "dot_segment"}, {"./a", "dot_segment"},
		{"..", "dotdot"}, {"a/../b", "dotdot"}, {"../a", "dotdot"}, {"a/..", "dotdot"},
		{"a?", "forbidden_char"}, {"[a]", "forbidden_char"}, {"a]", "forbidden_char"}, {"{a,b}", "forbidden_char"}, {"a}", "forbidden_char"},
		{"a\x00b", "forbidden_char"}, {"a\tb", "forbidden_char"}, {"a\nb", "forbidden_char"}, {"a\x7fb", "forbidden_char"}, {"a\u0085b", "forbidden_char"},
		{"*?", "forbidden_char"},
		{"a*b", "bad_star"}, {"**x", "bad_star"}, {"***", "bad_star"}, {"*a*", "bad_star"}, {"a**", "bad_star"}, {"x*", "bad_star"}, {"*/a*b", "bad_star"},
		{long + "a", "too_long"},
		{seg17, "too_many_segments"},
		{"a/\xff", "invalid_utf8"}, {"\xc3", "invalid_utf8"},
	}
	for _, c := range cases {
		p, err := ParsePattern(c.in)
		if c.reason == "" {
			if err != nil {
				t.Errorf("%q: %v", c.in, err)
			} else if p.Raw != c.in {
				t.Errorf("%q: Raw = %q", c.in, p.Raw)
			}
			continue
		}
		var pe *PatternError
		if !errors.As(err, &pe) || pe.Reason != c.reason {
			t.Errorf("%q: error %v, want reason %s", c.in, err, c.reason)
		}
	}
	seen := map[string]bool{}
	for _, c := range cases {
		seen[c.reason] = true
	}
	for _, r := range []string{"empty", "absolute", "backslash", "empty_segment", "dot_segment", "dotdot", "forbidden_char", "bad_star", "too_long", "too_many_segments", "invalid_utf8"} {
		if !seen[r] {
			t.Errorf("no case for reason %s", r)
		}
	}
	if n := len(cases); n < 40 {
		t.Errorf("only %d parser cases", n)
	}
	// segment kinds
	p := mustPat(t, "a/*/*.go/**")
	want := []Segment{{SegLiteral, "a"}, {SegStar, ""}, {SegSuffix, ".go"}, {SegDouble, ""}}
	if fmt.Sprint(p.Segs) != fmt.Sprint(want) {
		t.Errorf("segments %v, want %v", p.Segs, want)
	}
	if !mustPat(t, "a/b").Literal() || mustPat(t, "a/*").Literal() || mustPat(t, "**").Literal() {
		t.Error("Literal")
	}
	if e := (&PatternError{Pattern: "x", Reason: "empty"}).Error(); !strings.Contains(e, "empty") {
		t.Errorf("error text %q", e)
	}
}

func TestMatchTable(t *testing.T) {
	cases := []struct {
		pat, path string
		want      bool
	}{
		{"a", "a", true}, {"a", "b", false}, {"a", "", false}, {"a", "a/b", false}, {"a/b", "a", false}, {"a/b", "a/b", true},
		{"a/**", "a", true}, {"a/**", "a/b", true}, {"a/**", "a/b/c", true}, {"a/**", "b", false}, {"a/**", "", false}, {"a/**", "ab", false},
		{"**", "", true}, {"**", "a", true}, {"**", "a/b/c/d", true},
		{"**/a", "a", true}, {"**/a", "x/a", true}, {"**/a", "x/y/a", true}, {"**/a", "a/x", false}, {"**/a", "", false},
		{"**/a/**", "a", true}, {"**/a/**", "x/a/y", true}, {"**/a/**", "x/b/y", false},
		{"*", "a", true}, {"*", "", false}, {"*", "a/b", false}, {"*", ".go", true},
		{"*/*", "a/b", true}, {"*/*", "a", false}, {"*/*", "a/b/c", false},
		{"*.go", "x.go", true}, {"*.go", ".go", false}, {"*.go", "x.go.go", true}, {"*.go", "x.gox", false}, {"*.go", "a/x.go", false}, {"*.go", "", false},
		{"*o", "o", false}, {"*o", ".go", true}, {"*o", "a.go", true}, {"*o", "ab", false},
		{"*b", "ab", true}, {"*b", "b", false}, {"*b", "xb", true},
		{"a/*.go", "a/x.go", true}, {"a/*.go", "a/x/y.go", false}, {"a/*.go", "b/x.go", false},
		{"**/*.go", "x.go", true}, {"**/*.go", "a/b/c.go", true}, {"**/*.go", ".go", false}, {"**/*.go", "a/.go", false},
		{"*/**", "a", true}, {"*/**", "a/b/c", true}, {"*/**", "", false},
		{"**/*", "a", true}, {"**/*", "a/b", true}, {"**/*", "", false},
		{"a/**/b", "a/b", true}, {"a/**/b", "a/x/b", true}, {"a/**/b", "a/x/y/b", true}, {"a/**/b", "a/x", false}, {"a/**/b", "a", false},
		{"a/**/**/b", "a/b", true}, {"**/**", "", true}, {"**/**", "a/b", true},
		{"x/**/y/**/z", "x/y/z", true}, {"x/**/y/**/z", "x/a/y/b/z", true}, {"x/**/y/**/z", "x/a/b/z", false},
		{"é", "é", true}, {"é/*", "é/ü", true},
		{"a", "/a", false}, {"a", "a/", false}, {"**", "a//b", false}, {"**", "/", false}, {"*", "//", false},
	}
	if len(cases) < 60 {
		t.Fatalf("only %d match cases", len(cases))
	}
	for _, c := range cases {
		p := mustPat(t, c.pat)
		if got := p.Match(c.path); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pat, c.path, got, c.want)
		}
		// every valid-path case also agrees with the independent reference
		if validPath(c.path) {
			if r := refMatch(c.pat, c.path); r != c.want {
				t.Errorf("reference Match(%q, %q) = %v, table says %v", c.pat, c.path, r, c.want)
			}
		}
	}
}

func TestMatchDoesNotAllocate(t *testing.T) {
	p := mustPat(t, "a/**/*.go")
	n := testing.AllocsPerRun(100, func() { _ = p.Match("a/b/c/d/x.go") })
	if n != 0 {
		t.Errorf("Match allocates %v times", n)
	}
}

var listedCases = []struct {
	parent, child string
	want          bool
}{
	{"*o", "*.go", true}, {"*.go", "*o", false}, {"*b", "ab", true}, {"ab", "*b", false},
	{"a/**", "a", true}, {"a", "a/**", false}, {"**/x", "x", true}, {"x", "**/x", false},
	{"**", "*", true}, {"*", "**", false}, {"*.go", ".go", false}, {"*", "*.go", true},
	{"*.go", "*.go", true}, {"**/*", "*/**", false},
}

func listedCasesHold(cov func(p, c Pattern) bool) bool {
	for _, c := range listedCases {
		p, err1 := ParsePattern(c.parent)
		ch, err2 := ParsePattern(c.child)
		if err1 != nil || err2 != nil || cov(p, ch) != c.want {
			return false
		}
	}
	return true
}

func TestListedCoverCases(t *testing.T) {
	for _, c := range listedCases {
		if got := Covers(mustPat(t, c.parent), mustPat(t, c.child)); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.parent, c.child, got, c.want)
		}
	}
	// the maximum sizes stay cheap
	big := mustPat(t, strings.TrimSuffix(strings.Repeat("**/", 15), "/")+"/a")
	if !Covers(big, mustPat(t, "a")) {
		t.Error("16-segment parent")
	}
}

func mustPolicy(t *testing.T, toml string) *guardrails.Guardrails {
	t.Helper()
	g, err := guardrails.Parse([]byte(toml))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestEffectiveAndAllows(t *testing.T) {
	ctx := context.Background()
	g := mustPolicy(t, "[write]\npatterns = [\"**/.env\", \"secrets/**\", \"!secrets/public/**\"]\n")
	fd := Permissions{Write: []string{"src/**", "docs/**", "src/**"}, Forbidden: []string{"src/gen/**", "a"}}
	sdd := &Permissions{Write: []string{"src/app/**", "src/gen/x.go"}, Forbidden: []string{"src/app/legacy/**", "a"}}

	e := Effective(fd, nil, g)
	if fmt.Sprint(e.Write) != "[docs/** src/**]" || fmt.Sprint(e.Forbidden) != "[a src/gen/**]" {
		t.Errorf("FD level: %+v", e)
	}
	if fmt.Sprint(e.DenyWrite) != "[**/.env secrets/** !secrets/public/**]" {
		t.Errorf("DenyWrite keeps policy order and exceptions: %v", e.DenyWrite)
	}
	es := Effective(fd, sdd, g)
	if fmt.Sprint(es.Write) != "[src/app/** src/gen/x.go]" {
		t.Errorf("SDD write: %v", es.Write)
	}
	if fmt.Sprint(es.Forbidden) != "[a src/app/legacy/** src/gen/**]" {
		t.Errorf("SDD forbidden is the union of the FD and SDD lists, sorted and unique: %v", es.Forbidden)
	}
	if again := Effective(fd, sdd, g); fmt.Sprint(again) != fmt.Sprint(es) {
		t.Error("not deterministic")
	}
	if ne := Effective(fd, nil, nil); ne.DenyWrite == nil || len(ne.DenyWrite) != 0 {
		t.Errorf("no policy: %#v", ne.DenyWrite)
	}

	for _, c := range []struct {
		eff  EffectivePermissions
		g    *guardrails.Guardrails
		path string
		want bool
	}{
		{es, g, "src/app/main.go", true},
		{es, g, "src/app/legacy/old.go", false}, // SDD forbidden
		{es, g, "src/gen/x.go", false},          // FD forbidden inherited, wins over the write grant
		{es, g, "docs/a.md", false},             // the SDD does not grant docs
		{e, g, "docs/a.md", true},
		{e, g, "src/gen/y.go", false},
		{e, g, "src/.env", false}, // deny policy
		{e, nil, "src/.env", true},
		{es, g, "", false},
		{es, g, "src//x", false},
	} {
		if got := c.eff.Allows(ctx, c.g, c.path); got != c.want {
			t.Errorf("Allows(%q) = %v, want %v", c.path, got, c.want)
		}
	}
	// non-concrete paths are refused outright, whatever the grants
	sec := EffectivePermissions{Write: []string{"a/**"}, Forbidden: []string{"a/secret/**"}}
	if !sec.Allows(ctx, nil, "a/ok") || sec.Allows(ctx, nil, "a/secret/k") {
		t.Error("baseline")
	}
	for _, bad := range []string{"a/../a/secret/k", "a/./secret/k", "a/../../etc/passwd", "/a/x", "a//x", "a\\x", "a/..", "./a/x", "a/x/", "a/x/.", "a\\..\\a\\secret\\k"} {
		if sec.Allows(ctx, nil, bad) {
			t.Errorf("Allows(%q) must be false", bad)
		}
		if mustPat(t, "**").Match(bad) || mustPat(t, "a/**").Match(bad) {
			t.Errorf("Match(%q) must be false", bad)
		}
	}
	if !sec.Allows(ctx, nil, "a/.hidden") || !sec.Allows(ctx, nil, "a/...") || !sec.Allows(ctx, nil, "a/b..c") {
		t.Error("dot-containing names are ordinary segments")
	}
	// the deny exception clears the deny
	g2 := mustPolicy(t, "[write]\npatterns = [\"secrets/**\", \"!secrets/public/**\"]\n")
	eg := Effective(Permissions{Write: []string{"secrets/**"}}, nil, g2)
	if eg.Allows(ctx, g2, "secrets/k") || !eg.Allows(ctx, g2, "secrets/public/k") {
		t.Error("deny and exception")
	}
	// fail closed: an unparsable forbidden pattern forbids everything, an unparsable grant grants nothing
	bad := EffectivePermissions{Write: []string{"a"}, Forbidden: []string{"a//b"}}
	if bad.Allows(ctx, nil, "a") {
		t.Error("unparsable forbidden pattern must forbid")
	}
	bad = EffectivePermissions{Write: []string{"a//b"}}
	if bad.Allows(ctx, nil, "a/b") {
		t.Error("unparsable grant must not grant")
	}
}

func TestNarrowing(t *testing.T) {
	fd := Permissions{Write: []string{"internal/**", "docs/*.md"}, Forbidden: []string{"internal/gen/**"}}
	if is := CheckNarrowing(fd, Permissions{Write: []string{"internal/a/**", "docs/x.md", "internal/b.go"}}); len(is) != 0 {
		t.Errorf("covered patterns: %+v", is)
	}
	is := CheckNarrowing(fd, Permissions{Write: []string{"internal/a/**", "cmd/**", "docs/**"}})
	if len(is) != 2 {
		t.Fatalf("issues: %+v", is)
	}
	if is[0].Rule != "permission_widening" || is[0].Severity != SeverityError || is[0].Pointer != "/permissions/write/1" ||
		!strings.Contains(is[0].Message, `"cmd/**"`) || !strings.Contains(is[0].Message, `"internal/**"`) || !strings.Contains(is[0].Message, `"docs/*.md"`) {
		t.Errorf("first: %+v", is[0])
	}
	if is[1].Pointer != "/permissions/write/2" {
		t.Errorf("second: %+v", is[1])
	}
	// cap of 10 compared patterns
	var many []string
	for i := 0; i < 14; i++ {
		many = append(many, fmt.Sprintf("p%d/**", i))
	}
	is = CheckNarrowing(Permissions{Write: many}, Permissions{Write: []string{"other"}})
	if len(is) != 1 || !strings.Contains(is[0].Message, "and 4 more") || strings.Contains(is[0].Message, `"p10/**"`) {
		t.Errorf("cap: %+v", is)
	}
	// no FD pattern at all
	is = CheckNarrowing(Permissions{}, Permissions{Write: []string{"a"}})
	if len(is) != 1 || is[0].Rule != "permission_widening" {
		t.Errorf("empty FD: %+v", is)
	}
	// invalid patterns
	is = CheckNarrowing(Permissions{Write: []string{"a//b"}, Forbidden: []string{"/x"}}, Permissions{Write: []string{"a*b"}, Forbidden: []string{".."}})
	rules := map[string]int{}
	for _, i := range is {
		rules[i.Rule]++
	}
	if rules["permission_pattern_invalid"] != 4 || len(is) != 4 {
		t.Errorf("invalid patterns: %+v", is)
	}
	// determinism
	again := CheckNarrowing(Permissions{Write: many}, Permissions{Write: []string{"other"}})
	if again[0].Message != CheckNarrowing(Permissions{Write: many}, Permissions{Write: []string{"other"}})[0].Message {
		t.Error("not deterministic")
	}
}

func TestDenyWarnings(t *testing.T) {
	ctx := context.Background()
	g := mustPolicy(t, "[write]\npatterns = [\"**/.env\", \"secrets/**\", \"!secrets/public/**\"]\n")
	perms := Permissions{Write: []string{"app/.env", "secrets/**", "secrets/k.txt", "secrets/public/p.txt", "src/*.go", "bad//x"}}
	is := DenyWarnings(ctx, g, perms)
	if len(is) != 2 {
		t.Fatalf("warnings: %+v", is)
	}
	if is[0].Pointer != "/permissions/write/0" || is[0].Rule != "permission_denied_by_policy" || is[0].Severity != SeverityWarning ||
		!strings.Contains(is[0].Message, `"app/.env"`) || !strings.Contains(is[0].Message, `"**/.env"`) {
		t.Errorf("first: %+v", is[0])
	}
	if is[1].Pointer != "/permissions/write/2" {
		t.Errorf("second (the wildcard secrets/** is not claimed, the exception clears secrets/public): %+v", is[1])
	}
	if got := DenyWarnings(ctx, nil, perms); got != nil {
		t.Errorf("no policy: %+v", got)
	}
}
