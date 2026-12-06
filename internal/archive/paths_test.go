package archive

import (
	"strings"
	"testing"
)

func TestValidLogicalPath(t *testing.T) {
	deepest := "fd/FD-3fa2/sdd/SDD-001/attempts/a-1/contract/SDD-001.json" // the deepest file SDD-004 writes
	good := []string{
		"fd/FD-3fa2/FD-3fa2.md", "fd/FD-3fa2/sdd/SDD-001/finalization.json", "sdd/FD-0007/SDD-001.md", "fd/FD-0007.md",
		"a", "a.b", ".hidden", "a b/c d", "ünï/cödé.md", "日本語/ファイル.md", "fd/FD-1/a-b_c.d", deepest,
		strings.Repeat("a", 240), strings.Repeat("é", 120), strings.Repeat("😀", 60), "a/b/c/d/e/f/g/h",
	}
	for i := 0; i < 12; i++ { // generated accepted paths
		good = append(good, "fd/FD-"+strings.Repeat("a", i+1)+"/sdd/SDD-00"+string(rune('1'+i%9))+"/attempts/a-"+string(rune('a'+i))+"/report.json")
	}
	for _, p := range good {
		if err := ValidLogicalPath(p); err != nil {
			t.Errorf("%q rejected: %v", p, err)
		}
	}
	bad := map[string]string{
		"empty": "", "dot": ".", "dotdot": "..", "parent": "a/../b", "leading dot slash": "./a", "absolute": "/a",
		"trailing slash": "a/", "double slash": "a//b", "backslash": `a\b`, "quote": `a"b`, "colon": "C:/x", "nul": "a\x00b",
		"newline": "a\nb", "tab": "a\tb", "del": "a\x7fb", "c1 control": "a\u0085b", "invalid utf8": "a\xffb",
		"241 bytes": strings.Repeat("a", 241), "multibyte over": strings.Repeat("é", 121), "emoji over": strings.Repeat("😀", 61),
		"depth 9": "a/b/c/d/e/f/g/h/i", "dotdot end": "a/..",
	}
	for name, p := range bad {
		err := ValidLogicalPath(p)
		if err == nil {
			t.Errorf("%s: %q accepted", name, p)
			continue
		}
		ruleIs(t, err, "path_invalid")
	}
	if len(good)+len(bad) < 40 {
		t.Error("fewer than 40 path cases")
	}
	// the deepest SDD-004 file has depth 8 and passes; one more segment is refused (N14)
	if n := strings.Count(deepest, "/") + 1; n != 8 {
		t.Errorf("deepest file has depth %d", n)
	}
	if err := ValidLogicalPath(deepest + "/x"); err == nil {
		t.Error("depth 9 accepted")
	}
	// the 240 byte limit counts bytes
	if ValidLogicalPath(strings.Repeat("a", 240)) != nil || ValidLogicalPath(strings.Repeat("a", 241)) == nil {
		t.Error("240/241 boundary")
	}
}

func TestCaseCollisions(t *testing.T) {
	if err := CheckCaseCollisions([]string{"a/B", "a/b2", "a/c"}); err != nil {
		t.Error(err)
	}
	ruleIs(t, CheckCaseCollisions([]string{"a/B", "a/b"}), "path_case_collision")
	if err := CheckCaseCollisions([]string{"a", "a"}); err != nil {
		t.Errorf("an exact repeat is not a case collision: %v", err)
	}
}

func TestMemberNameRules(t *testing.T) {
	rev := hex64('a')
	if r, l, err := splitMember(rev + "/" + strings.Repeat("a", 240)); err != nil || r != rev || len(l) != 240 {
		t.Errorf("305 byte name: %v", err)
	}
	bad := []string{
		"", rev, rev + "/", "x/" + "a", strings.Repeat("A", 64) + "/a", rev[:63] + "/a", rev + "a", rev + "/../a",
		rev + "/" + strings.Repeat("a", 241), rev + "/a\\b", rev + "/C:/x", rev + "/a/", "/" + rev + "/a", rev + "/a\x00",
	}
	for _, n := range bad {
		if _, _, err := splitMember(n); err == nil {
			t.Errorf("%q accepted", n)
		} else {
			ruleIs(t, err, "zip_name")
		}
	}
	if len(memberName(rev, "a")) != 66 {
		t.Error("memberName")
	}
}
