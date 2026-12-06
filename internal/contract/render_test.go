package contract

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func fdFromDoc(t testing.TB, d obj) *FD {
	t.Helper()
	var f FD
	if err := json.Unmarshal(mustJSON(t, d), &f); err != nil {
		t.Fatal(err)
	}
	return &f
}

func sddFromDoc(t testing.TB, d obj) *SDD {
	t.Helper()
	var f SDD
	if err := json.Unmarshal(mustJSON(t, d), &f); err != nil {
		t.Fatal(err)
	}
	return &f
}

func fdEmptyDoc() obj {
	d := fdDoc()
	d["scope"] = obj{"includes": list(), "excludes": list()}
	d["permissions"] = obj{"write": list(), "forbidden": list()}
	d["guidelines"], d["interfaces"], d["planned_sdds"], d["acceptance"] = list(), list(), list(), list()
	delete(d, "extensions")
	return d
}

func sddEmptyDoc() obj {
	d := sddDoc()
	d["scope"] = obj{"includes": list(), "excludes": list()}
	d["permissions"] = obj{"write": list(), "forbidden": list()}
	d["guidelines"], d["interfaces"], d["dependencies"], d["acceptance"], d["escalation"] = list(), list(), list(), list(), list()
	d["verification"] = obj{"environment": obj{"os": list(), "toolchains": list(), "notes": ""}, "commands": list(), "required_tests": list()}
	delete(d, "extensions")
	return d
}

func TestRenderGoldens(t *testing.T) {
	v := testValidator(t)
	for _, tc := range []struct {
		name   string
		render func() ([]byte, error)
	}{
		{"fd_full", func() ([]byte, error) { return RenderFD(fdFromDoc(t, fdDoc()), testRationale) }},
		{"fd_empty", func() ([]byte, error) { return RenderFD(fdFromDoc(t, fdEmptyDoc()), testRationale) }},
		{"sdd_full", func() ([]byte, error) { return RenderSDD(sddFromDoc(t, sddDoc()), testRationale) }},
		{"sdd_empty", func() ([]byte, error) { return RenderSDD(sddFromDoc(t, sddEmptyDoc()), testRationale) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md, err := tc.render()
			if err != nil {
				t.Fatal(err)
			}
			golden(t, "render/"+tc.name+".md.golden", md)
		})
	}
	// the documents behind the goldens are valid stored forms
	for _, d := range []struct {
		schema string
		doc    obj
	}{{SchemaFD, fdEmptyDoc()}, {SchemaSDD, sddEmptyDoc()}} {
		if is := v.Validate(d.schema, mustJSON(t, d.doc)); len(is) != 0 {
			t.Errorf("%s empty fixture invalid: %+v", d.schema, is)
		}
	}
}

func TestNormativeBlockExamples(t *testing.T) {
	fd := fdFromDoc(t, fdDoc())
	fd.Guidelines[0].SHA256 = hex64('b')
	fd.Inputs = []Pin{{Ref: "file:.forgia/constitution.md", SHA256: hex64('c')}}
	by := map[string]string{}
	for _, b := range fdBlocks(fd) {
		by[b.Name] = b.Text
	}
	wantPerm := "<!-- forgia:generated permissions -->\n## Permissions\n\nWrite:\n- `internal/tasks/**`\n\nForbidden:\n- `internal/tasks/testdata/golden/**`\n<!-- forgia:end permissions -->\n"
	wantGuide := "<!-- forgia:generated guidelines -->\n## Guidelines\n\n- `.forgia/architecture/constraints.yaml`: applies `all`, sha256 `" + hex64('b') + "`\n<!-- forgia:end guidelines -->\n"
	wantInputs := "<!-- forgia:generated inputs -->\n## Pinned inputs\n\n- `file:.forgia/constitution.md`: sha256 `" + hex64('c') + "`\n<!-- forgia:end inputs -->\n"
	for name, want := range map[string]string{"permissions": wantPerm, "guidelines": wantGuide, "inputs": wantInputs} {
		if by[name] != want {
			t.Errorf("%s block\n got %q\nwant %q", name, by[name], want)
		}
	}
	// an empty sub-list renders its label followed by None.
	fd.Permissions.Forbidden = nil
	for _, b := range fdBlocks(fd) {
		if b.Name == "permissions" && !strings.Contains(b.Text, "Forbidden:\nNone.\n<!-- forgia:end") {
			t.Errorf("empty sub-list: %q", b.Text)
		}
	}
	// SDD blocks in the documented order and with entries
	sdd := sddFromDoc(t, sddDoc())
	var names []string
	for _, b := range sddBlocks(sdd) {
		names = append(names, b.Name)
	}
	if strings.Join(names, ",") != "goal,scope,permissions,interfaces,dependencies,guidelines,inputs,acceptance,verification,escalation,limits" {
		t.Errorf("sdd order: %v", names)
	}
	names = nil
	for _, b := range fdBlocks(fd) {
		names = append(names, b.Name)
	}
	if strings.Join(names, ",") != "goal,scope,permissions,guidelines,inputs,interfaces,planned_sdds,acceptance" {
		t.Errorf("fd order: %v", names)
	}
}

func TestRationaleRoundTrips(t *testing.T) {
	fd := fdFromDoc(t, fdDoc())
	sdd := sddFromDoc(t, sddDoc())
	rationales := []string{
		"simple",
		"\nleading newline\n",
		"\n\n\nmany leading and trailing\n\n\n",
		"\r\nCRLF edges\r\n",
		"line one\r\nline two\r\n\r\nline four",
		"has a --- line\n---\nafter",
		"```\ncode fence\n# not a heading\n```",
		"# looks like a heading\n\n## and another",
		"  indented start and trailing spaces  ",
		"text with <!-- a normal comment --> inside",
		"unicode: 😀 דּ é",
		"trailing blank lines kept inside\n\n\nthird",
		"- list\n- items\n\n> quote",
	}
	for i, r := range rationales {
		for kind, render := range map[string]func() ([]byte, error){
			"fd":  func() ([]byte, error) { return RenderFD(fd, r) },
			"sdd": func() ([]byte, error) { return RenderSDD(sdd, r) },
		} {
			md, err := render()
			if err != nil {
				t.Fatalf("%d %s: %v", i, kind, err)
			}
			got, err := ExtractRationale(md)
			if err != nil {
				t.Fatalf("%d %s: extract: %v", i, kind, err)
			}
			if got != Rationale(r) {
				t.Errorf("%d %s: extract = %q, want %q", i, kind, got, Rationale(r))
			}
			var md2 []byte
			if kind == "fd" {
				md2, _ = RenderFD(fd, got)
			} else {
				md2, _ = RenderSDD(sdd, got)
			}
			if string(md2) != string(md) {
				t.Errorf("%d %s: Render(Extract(m)) != m", i, kind)
			}
			// the frontmatter is exactly the identity keys
			fm, err := vault.FrontmatterOf(md)
			if err != nil || (kind == "fd" && len(fm) != 3) || (kind == "sdd" && len(fm) != 4) {
				t.Errorf("%d %s: frontmatter %v %v", i, kind, fm, err)
			}
		}
	}
}

func TestExtractRationaleErrors(t *testing.T) {
	for name, md := range map[string]string{
		"no frontmatter":        "# x\n\nr\n\n<!-- forgia:generated goal -->\n",
		"unclosed":              "---\nid: x\n",
		"no heading":            "---\nid: x\n---\nplain\n",
		"no blank line":         "---\nid: x\n---\n# H\nR\n\n<!-- forgia:generated goal -->\n",
		"no block":              "---\nid: x\n---\n# H\n\nrationale only\n",
		"no blank before block": "---\nid: x\n---\n# H\n\nR\n<!-- forgia:generated goal -->\n",
	} {
		if _, err := ExtractRationale([]byte(md)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if r, err := ExtractRationale([]byte("\xef\xbb\xbf---\nid: x\n---\n# H\n\nR\n\n<!-- forgia:generated goal -->\n")); err != nil || r != "R" {
		t.Errorf("BOM: %q %v", r, err)
	}
}

func TestCodeSpan(t *testing.T) {
	for in, want := range map[string]string{
		"plain":    "`plain`",
		"a`b":      "``a`b``",
		"a``b":     "```a``b```",
		"`edge":    "`` `edge ``",
		"edge`":    "`` edge` ``",
		" spaced ": "`  spaced  `",
		"":         "``",
	} {
		if got := codeSpan(in); got != want {
			t.Errorf("codeSpan(%q) = %q, want %q", in, got, want)
		}
	}
	if item("a\nb\n\nc") != "- a\n  b\n  \n  c" {
		t.Errorf("item continuation: %q", item("a\nb\n\nc"))
	}
}

func TestHasMarkerLine(t *testing.T) {
	yes := []string{"<!-- forgia:end x -->", "text\n  <!-- forgia:generated x -->", "a\r<!-- forgia:x", "\t<!-- forgia:", "x\n\u00a0<!-- forgia:end"}
	no := []string{"", "plain", "text <!-- forgia:end x --> inside a line", "<!-- other:end -->", "<!--forgia:end"}
	for _, s := range yes {
		if !hasMarkerLine(s) {
			t.Errorf("%q not detected", s)
		}
	}
	for _, s := range no {
		if hasMarkerLine(s) {
			t.Errorf("%q wrongly detected", s)
		}
	}
}
