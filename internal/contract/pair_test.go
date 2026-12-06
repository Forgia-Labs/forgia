package contract

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// wantIssue asserts that issues contain rule with the exact repair text.
func wantIssue(t *testing.T, name string, is []Issue, rule, repair string) *Issue {
	t.Helper()
	i := findRule(is, rule)
	if i == nil {
		t.Errorf("%s: rule %s not reported: %+v", name, rule, is)
		return nil
	}
	if repair != "-" && i.Repair != repair {
		t.Errorf("%s: %s repair = %q, want %q", name, rule, i.Repair, repair)
	}
	if i.Severity != SeverityError && rule != "json_not_canonical" {
		t.Errorf("%s: %s severity %s", name, rule, i.Severity)
	}
	return i
}

func replaceInFile(t *testing.T, e *env, rel, old, repl string) {
	t.Helper()
	b := string(e.readFile(rel))
	if !strings.Contains(b, old) {
		t.Fatalf("%s does not contain %q", rel, old)
	}
	e.writeFile(rel, strings.Replace(b, old, repl, 1))
}

func TestPairRules(t *testing.T) {
	fresh := func(t *testing.T) (*env, *Pair) {
		e := newEnv(t)
		return e, e.createFD()
	}
	t.Run("clean pair has no issues", func(t *testing.T) {
		e, _ := fresh(t)
		e.createSDD()
		for _, r := range []Ref{fdRef, sddRef} {
			if got := e.load(r); len(got.Issues) != 0 || got.Pending || got.Absent() {
				t.Errorf("%v: %+v", r, got.Issues)
			}
		}
	})
	t.Run("pair_missing json and markdown", func(t *testing.T) {
		e, p := fresh(t)
		e.remove(p.Paths.Markdown)
		got := e.load(fdRef)
		i := wantIssue(t, "markdown", got.Issues, "pair_missing", repairRestoreFile)
		if i != nil && i.Path != p.Paths.Markdown {
			t.Errorf("path %s", i.Path)
		}
		e.remove(p.Paths.JSON)
		got = e.load(fdRef)
		n := 0
		for _, is := range got.Issues {
			if is.Rule == "pair_missing" {
				n++
			}
		}
		if n != 2 || got.FD != nil {
			t.Errorf("both missing: %+v", got.Issues)
		}
	})
	t.Run("pair_pending", func(t *testing.T) {
		e, p := fresh(t)
		e.writeFile(p.Paths.Pending, "x")
		got := e.load(fdRef)
		wantIssue(t, "pending", got.Issues, "pair_pending", repairRepairCmd)
		if !got.Pending {
			t.Error("Pending flag")
		}
	})
	t.Run("pair_unbound", func(t *testing.T) {
		e, p := fresh(t)
		e.writeFile(p.Paths.Markdown, string(p.Markdown)+"extra prose\n")
		got := e.load(fdRef)
		wantIssue(t, "unbound", got.Issues, "pair_unbound", repairUnbound)
		// text after the last block is also unknown
		wantIssue(t, "unbound text after", got.Issues, "pair_block_unknown", repairBlock)
	})
	t.Run("hand-edited prose before the blocks is only unbound", func(t *testing.T) {
		e, p := fresh(t)
		replaceInFile(t, e, p.Paths.Markdown, "Why this feature exists.", "Edited rationale.")
		got := e.load(fdRef)
		if r := ruleSet(got.Issues); len(r) != 1 || r[0] != "pair_unbound" {
			t.Errorf("rules: %v", r)
		}
	})
	t.Run("pair_block_drift", func(t *testing.T) {
		e, p := fresh(t)
		replaceInFile(t, e, p.Paths.Markdown, "One sentence outcome.", "A different goal.")
		got := e.load(fdRef)
		i := wantIssue(t, "drift", got.Issues, "pair_block_drift", repairBlock)
		if i != nil && !strings.Contains(i.Message, "goal") {
			t.Errorf("message does not name the block: %q", i.Message)
		}
	})
	t.Run("pair_block_missing", func(t *testing.T) {
		e, p := fresh(t)
		s := string(p.Markdown)
		a := strings.Index(s, "<!-- forgia:generated scope -->")
		b := strings.Index(s, "<!-- forgia:generated permissions -->")
		e.writeFile(p.Paths.Markdown, s[:a]+s[b:])
		wantIssue(t, "missing", e.load(fdRef).Issues, "pair_block_missing", repairBlock)
		// every block removed
		i := strings.Index(s, "<!-- forgia:generated goal -->")
		e.writeFile(p.Paths.Markdown, s[:i])
		n := 0
		for _, is := range e.load(fdRef).Issues {
			if is.Rule == "pair_block_missing" {
				n++
			}
		}
		if n != 8 {
			t.Errorf("want 8 missing blocks, got %d", n)
		}
	})
	t.Run("pair_block_unknown variants", func(t *testing.T) {
		e, p := fresh(t)
		s := string(p.Markdown)
		goal := s[strings.Index(s, "<!-- forgia:generated goal -->") : strings.Index(s, "<!-- forgia:end goal -->")+len("<!-- forgia:end goal -->\n")]
		scope := s[strings.Index(s, "<!-- forgia:generated scope -->") : strings.Index(s, "<!-- forgia:end scope -->")+len("<!-- forgia:end scope -->\n")]
		cases := map[string]string{
			"extra block":       s + "\n<!-- forgia:generated extra -->\n## X\n\ntext\n<!-- forgia:end extra -->\n",
			"duplicate":         s + "\n" + goal,
			"out of order":      strings.Replace(strings.Replace(strings.Replace(s, goal, "@@G@@", 1), scope, goal, 1), "@@G@@", scope, 1),
			"unterminated":      strings.Replace(s, "<!-- forgia:end acceptance -->\n", "", 1),
			"mismatched end":    strings.Replace(s, "<!-- forgia:end acceptance -->", "<!-- forgia:end goal -->", 1),
			"text between":      strings.Replace(s, "<!-- forgia:generated scope -->", "stray text\n\n<!-- forgia:generated scope -->", 1),
			"text after":        s + "trailing text\n",
			"extra blank lines": s + "\n",
			"no separator":      strings.Replace(s, goal+"\n", goal, 1),
			"start in block":    strings.Replace(s, "<!-- forgia:end goal -->\n", "<!-- forgia:generated scope -->\n", 1),
		}
		for name, content := range cases {
			e.writeFile(p.Paths.Markdown, content)
			wantIssue(t, name, e.load(fdRef).Issues, "pair_block_unknown", repairBlock)
		}
	})
	t.Run("pair_identity: frontmatter", func(t *testing.T) {
		e, p := fresh(t)
		replaceInFile(t, e, p.Paths.Markdown, "schema: forgia.fd/v1\n", "schema: forgia.fd/v1\nextra: 1\n")
		i := wantIssue(t, "extra key", e.load(fdRef).Issues, "pair_identity", repairIdentity)
		if i != nil && !strings.Contains(i.Message, "extra") {
			t.Errorf("message: %q", i.Message)
		}
		e.writeFile(p.Paths.Markdown, string(p.Markdown))
		replaceInFile(t, e, p.Paths.Markdown, "title: Task list", "title: Other title")
		wantIssue(t, "title", e.load(fdRef).Issues, "pair_identity", repairIdentity)
		e.writeFile(p.Paths.Markdown, "no frontmatter at all\n")
		wantIssue(t, "no frontmatter", e.load(fdRef).Issues, "pair_identity", repairIdentity)
		e.writeFile(p.Paths.Markdown, string(p.Markdown))
		replaceInFile(t, e, p.Paths.Markdown, "id: FD-3fa2", "id: 7")
		wantIssue(t, "non-string id", e.load(fdRef).Issues, "pair_identity", repairIdentity)
	})
	t.Run("pair_identity: SDD frontmatter has fd", func(t *testing.T) {
		e, _ := fresh(t)
		s := e.createSDD()
		replaceInFile(t, e, s.Paths.Markdown, "fd: FD-3fa2\n", "")
		wantIssue(t, "missing fd key", e.load(sddRef).Issues, "pair_identity", repairIdentity)
		e.writeFile(s.Paths.Markdown, string(s.Markdown))
		replaceInFile(t, e, s.Paths.Markdown, "fd: FD-3fa2", "fd: FD-other")
		wantIssue(t, "wrong fd key", e.load(sddRef).Issues, "pair_identity", repairIdentity)
	})
	t.Run("pair_identity: JSON", func(t *testing.T) {
		e, p := fresh(t)
		replaceInFile(t, e, p.Paths.JSON, `"path":"FD-3fa2.md"`, `"path":"FD-9999.md"`)
		i := wantIssue(t, "markdown.path", e.load(fdRef).Issues, "pair_identity", repairIdentity)
		if i != nil && i.Pointer != "/markdown/path" {
			t.Errorf("pointer %q", i.Pointer)
		}
		e.writeFile(p.Paths.JSON, string(p.JSON))
		replaceInFile(t, e, p.Paths.JSON, `"id":"FD-3fa2"`, `"id":"FD-9999"`)
		i = wantIssue(t, "folder/file vs id", e.load(fdRef).Issues, "pair_identity", repairIdentity)
		if i != nil && i.Pointer != "/id" {
			t.Errorf("pointer %q", i.Pointer)
		}
		e.writeFile(p.Paths.JSON, string(p.JSON))
		s := e.createSDD()
		replaceInFile(t, e, s.Paths.JSON, `"fd":"FD-3fa2"`, `"fd":"FD-0001"`)
		i = wantIssue(t, "sdd fd vs parent folder", e.load(sddRef).Issues, "pair_identity", repairIdentity)
		if i != nil && i.Pointer != "/fd" {
			t.Errorf("pointer %q", i.Pointer)
		}
	})
	t.Run("json_not_canonical is a warning", func(t *testing.T) {
		e, p := fresh(t)
		var pretty strings.Builder
		pretty.WriteString(strings.ReplaceAll(string(p.JSON), ",", ", "))
		e.writeFile(p.Paths.JSON, pretty.String())
		got := e.load(fdRef)
		i := wantIssue(t, "not canonical", got.Issues, "json_not_canonical", repairNotCanonical)
		if i != nil && i.Severity != SeverityWarning {
			t.Errorf("severity %s", i.Severity)
		}
		if HasErrors(got.Issues) || got.FD == nil {
			t.Errorf("a non-canonical valid document must still load: %+v", got.Issues)
		}
		e.writeFile(p.Paths.JSON, strings.TrimSuffix(string(p.JSON), "\n"))
		wantIssue(t, "no newline", e.load(fdRef).Issues, "json_not_canonical", repairNotCanonical)
	})
	t.Run("json_invalid, unsupported_format, schema, string_too_long, document_too_large", func(t *testing.T) {
		e, p := fresh(t)
		e.writeFile(p.Paths.JSON, "{")
		got := e.load(fdRef)
		wantIssue(t, "json_invalid", got.Issues, "json_invalid", "-")
		if got.FD != nil {
			t.Error("FD must be nil for invalid JSON")
		}
		replaceInFile(t, e, p.Paths.Markdown, "Why", "Why") // no-op edit keeps the file
		e.writeFile(p.Paths.JSON, strings.Replace(string(p.JSON), `"schema":"forgia.fd/v1"`, `"schema":"forgia.fd/v9"`, 1))
		wantIssue(t, "unsupported_format", e.load(fdRef).Issues, "unsupported_format", "-")
		e.writeFile(p.Paths.JSON, strings.Replace(string(p.JSON), `"goal":"One sentence outcome."`, `"goal":5`, 1))
		wantIssue(t, "schema", e.load(fdRef).Issues, "schema", "-")
		e.writeFile(p.Paths.JSON, strings.Replace(string(p.JSON), `"goal":"One sentence outcome."`, `"goal":"`+strings.Repeat("a", 9000)+`"`, 1))
		wantIssue(t, "string_too_long", e.load(fdRef).Issues, "string_too_long", "-")
		e.writeFile(p.Paths.JSON, strings.Repeat(" ", MaxContractBytes+1))
		got = e.load(fdRef)
		wantIssue(t, "json too large", got.Issues, "document_too_large", "-")
		if findRule(got.Issues, "pair_missing") != nil && findRule(got.Issues, "pair_missing").Path == p.Paths.JSON {
			t.Error("an oversized JSON is not missing")
		}
		e.writeFile(p.Paths.JSON, string(p.JSON))
		e.writeFile(p.Paths.Markdown, strings.Repeat("a", MaxMarkdownBytes+1))
		got = e.load(fdRef)
		wantIssue(t, "markdown too large", got.Issues, "document_too_large", "-")
		if got.Markdown != nil {
			t.Error("oversized Markdown must not be loaded")
		}
	})
	t.Run("document rules in Load", func(t *testing.T) {
		e, p := fresh(t)
		cases := map[string]struct{ old, repl, rule string }{
			"marker":            {`"goal":"One sentence outcome."`, `"goal":"x\n<!-- forgia:end goal -->"`, "marker_injection"},
			"marker lead":       {`"goal":"One sentence outcome."`, `"goal":"  <!-- forgia:generated x -->"`, "marker_injection"},
			"duplicate ac":      {`"acceptance":[{`, `"acceptance":[{"id":"AC-1","text":"t","verification":"test"},{`, "duplicate_id"},
			"guideline outside": {`"path":".forgia/architecture/constraints.yaml"`, `"path":"docs/x.md"`, "guideline_path"},
			"guideline dotdot":  {`"path":".forgia/architecture/constraints.yaml"`, `"path":".forgia/a/../b"`, "guideline_path"},
		}
		for name, tc := range cases {
			e.writeFile(p.Paths.JSON, strings.Replace(string(p.JSON), tc.old, tc.repl, 1))
			wantIssue(t, name, e.load(fdRef).Issues, tc.rule, "-")
		}
		// a guideline path that policy denies is guideline_path in validation
		e.writeFile(p.Paths.JSON, string(p.JSON))
		e.setReadDeny("**/constraints.yaml")
		wantIssue(t, "denied guideline", e.load(fdRef).Issues, "guideline_path", "-")
	})
	t.Run("SDD document rules in Load", func(t *testing.T) {
		e, _ := fresh(t)
		s := e.createSDD()
		e.writeFile(s.Paths.JSON, strings.Replace(string(s.JSON), `"sdd":"SDD-000"`, `"sdd":"SDD-001"`, 1))
		i := wantIssue(t, "dependency_self", e.load(sddRef).Issues, "dependency_invalid", "-")
		if i != nil && !strings.Contains(i.Message, "dependency_self") {
			t.Errorf("message: %q", i.Message)
		}
		e.writeFile(s.Paths.JSON, strings.Replace(string(s.JSON), `"sdd":"SDD-000"`, `"sdd":"nope"`, 1))
		wantIssue(t, "dependency not an SDD id", e.load(sddRef).Issues, "dependency_invalid", "-")
	})
	t.Run("CheckPair on nil inputs", func(t *testing.T) {
		p := &Pair{Ref: fdRef, Paths: fdRef.Paths()}
		is := CheckPair(nil, nil, p)
		if len(is) != 2 || is[0].Rule != "pair_missing" || is[1].Rule != "pair_missing" {
			t.Errorf("%+v", is)
		}
		// Markdown present but the JSON did not load: no binding or block rules
		is = CheckPair([]byte("x"), []byte("{"), p)
		for _, i := range is {
			if strings.HasPrefix(i.Rule, "pair_block") || i.Rule == "pair_unbound" {
				t.Errorf("must not compare without a loaded contract: %+v", i)
			}
		}
	})
	t.Run("load returns errors for policy and platform failures only", func(t *testing.T) {
		e, p := fresh(t)
		e.setReadDeny("**/*.json")
		if _, err := Load(context.Background(), e.s, e.v, fdRef); vault.CodeOf(err) != vault.CodePolicyDenied {
			t.Errorf("denied JSON: %v", err)
		}
		e.setReadDeny("nothing/**")
		if err := os.Remove(filepath.Join(e.root, p.Paths.JSON)); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(e.root, p.Paths.JSON), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(context.Background(), e.s, e.v, fdRef); vault.CodeOf(err) != vault.CodeConflict {
			t.Errorf("JSON is a directory: %v", err)
		}
		if _, err := Load(context.Background(), e.s, e.v, Ref{Kind: vault.DocFD, FD: "x"}); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("invalid ref: %v", err)
		}
	})
}

func TestLoadLifecycle(t *testing.T) {
	e := newEnv(t)
	lc, rev, is, err := LoadLifecycle(context.Background(), e.s, e.v, fdRef)
	if err != nil || lc != nil || rev != "" || is != nil {
		t.Fatalf("absent: %v %v %q %v", lc, err, rev, is)
	}
	p := e.createFD()
	e.createSDD()
	lc, rev, is, err = LoadLifecycle(context.Background(), e.s, e.v, fdRef)
	if err != nil || lc == nil || len(is) != 0 || rev != vault.Revision(e.readFile(p.Paths.Lifecycle)) {
		t.Fatalf("present: %v %v %q %+v", lc, err, rev, is)
	}
	if lc.Status != StatusPlanned || len(lc.History) != 1 || lc.History[0].From != nil || lc.History[0].Actor.Name != "planner" ||
		lc.History[0].At != "2026-12-05T10:00:00Z" || lc.History[0].ContractRevision != p.ContractRevision {
		t.Errorf("lifecycle content: %+v", lc)
	}
	if lc2, _, _, err := LoadLifecycle(context.Background(), e.s, e.v, sddRef); err != nil || lc2 == nil || lc2.Kind != "sdd" || lc2.SDD != "SDD-001" {
		t.Errorf("sdd lifecycle: %+v %v", lc2, err)
	}
	// invalid, mismatching, non canonical, too large
	e.writeFile(p.Paths.Lifecycle, "{")
	lc, rev, is, err = LoadLifecycle(context.Background(), e.s, e.v, fdRef)
	if err != nil || lc != nil || rev == "" || !hasRule(is, "json_invalid") {
		t.Errorf("invalid: %v %v %+v", lc, err, is)
	}
	good := string(p.JSON) // reuse a valid document body of another schema: wrong schema value
	e.writeFile(p.Paths.Lifecycle, good)
	if _, _, is, _ = LoadLifecycle(context.Background(), e.s, e.v, fdRef); !hasRule(is, "unsupported_format") {
		t.Errorf("wrong schema: %+v", is)
	}
	mism := mustJSON(t, func() obj { d := lifecycleDoc(); d["fd"] = "FD-0001"; return d }())
	e.writeFile(p.Paths.Lifecycle, string(mism))
	if lc, _, is, _ = LoadLifecycle(context.Background(), e.s, e.v, fdRef); lc != nil || !hasRule(is, "pair_identity") {
		t.Errorf("mismatch: %v %+v", lc, is)
	}
	e.writeFile(p.Paths.Lifecycle, string(mustJSON(t, lifecycleDoc())))
	if lc, _, is, _ = LoadLifecycle(context.Background(), e.s, e.v, fdRef); lc == nil || !hasRule(is, "json_not_canonical") {
		t.Errorf("non canonical: %v %+v", lc, is)
	}
	e.writeFile(p.Paths.Lifecycle, strings.Repeat(" ", MaxContractBytes+1))
	if lc, _, is, _ = LoadLifecycle(context.Background(), e.s, e.v, fdRef); lc != nil || !hasRule(is, "document_too_large") {
		t.Errorf("too large: %+v", is)
	}
	if _, _, _, err = LoadLifecycle(context.Background(), e.s, e.v, Ref{Kind: vault.DocFD, FD: "x"}); err == nil {
		t.Error("invalid ref accepted")
	}
	e.setReadDeny("**/lifecycle.json")
	if _, _, _, err = LoadLifecycle(context.Background(), e.s, e.v, fdRef); vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Errorf("denied: %v", err)
	}
}

func TestEnumerateSDDs(t *testing.T) {
	e := newEnv(t)
	fd := e.createFD() // plans SDD-001 and SDD-002
	slots, is, err := EnumerateSDDs(context.Background(), e.s, fd)
	want := "SDD-001:P-,SDD-002:P-"
	if err != nil || len(is) != 0 || fmtSlots(slots) != want {
		t.Fatalf("planned only: %v %+v %s", err, is, fmtSlots(slots))
	}
	e.createSDD()
	e.writeFile(".forgia/fd/FD-3fa2/sdd/SDD-009/x", "x") // on disk, not planned
	e.writeFile(".forgia/fd/FD-3fa2/sdd/not-an-id/x", "x")
	e.writeFile(".forgia/fd/FD-3fa2/sdd/stray.txt", "x")
	if err := os.Symlink("SDD-001", filepath.Join(e.root, ".forgia/fd/FD-3fa2/sdd/SDD-005")); err != nil {
		t.Fatal(err)
	}
	slots, is, err = EnumerateSDDs(context.Background(), e.s, fd)
	if err != nil || fmtSlots(slots) != "SDD-001:PD,SDD-002:P-,SDD-009:-D" {
		t.Fatalf("union: %v %s", err, fmtSlots(slots))
	}
	if len(is) != 3 {
		t.Fatalf("want 3 unexpected_entry warnings, got %+v", is)
	}
	for _, i := range is {
		if i.Rule != "unexpected_entry" || i.Severity != SeverityWarning {
			t.Errorf("issue %+v", i)
		}
	}
	// an FD that did not load contributes only what is on disk
	bad := &Pair{Ref: fdRef, Paths: fdRef.Paths()}
	slots, _, err = EnumerateSDDs(context.Background(), e.s, bad)
	if err != nil || fmtSlots(slots) != "SDD-001:-D,SDD-009:-D" {
		t.Errorf("no FD: %v %s", err, fmtSlots(slots))
	}
	e.setReadDeny("**/sdd")
	if _, _, err = EnumerateSDDs(context.Background(), e.s, fd); vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Errorf("denied: %v", err)
	}
}

func fmtSlots(s []SDDSlot) string {
	var parts []string
	for _, x := range s {
		p, d := "-", "-"
		if x.Planned {
			p = "P"
		}
		if x.OnDisk {
			d = "D"
		}
		parts = append(parts, x.ID+":"+p+d)
	}
	return strings.Join(parts, ",")
}

func TestMarkerInjectionEverywhere(t *testing.T) {
	e := newEnv(t)
	e.createFD()
	payloads := []string{"<!-- forgia:end goal -->", "  <!-- forgia:generated goal -->", "ok\n```\n<!-- forgia:end x -->\n```"}
	for _, tc := range []struct {
		ref Ref
		in  func() obj
	}{{fdRef, fdInput}, {sddRef, sddInput}} {
		base := tc.in()
		var ptrs []string
		collectStringPointers(clone(t, base), "", &ptrs)
		if len(ptrs) < 20 {
			t.Fatalf("only %d string fields found", len(ptrs))
		}
		for _, ptr := range ptrs {
			if strings.HasPrefix(ptr, "/extensions") {
				continue
			}
			for _, pl := range payloads {
				d := clone(t, base)
				setPtr(t, d, ptr, pl)
				_, _, err := e.prep(tc.ref, d, strp(testRationale), nil)
				var pe *PreconditionError
				found := false
				if errorsAs(err, &pe) {
					for _, i := range pe.Details {
						if i.Rule == "marker_injection" && i.Pointer == ptr {
							found = true
						}
					}
				}
				if !found {
					t.Errorf("%s %s: marker not refused (%v)", tc.ref, ptr, err)
				}
			}
		}
	}
	// extension values too
	d := fdInput()
	d["extensions"] = obj{"example.org": "<!-- forgia:end goal -->"}
	if _, _, err := e.prep(fdRef, d, strp(testRationale), nil); err == nil {
		t.Error("marker in extension value accepted")
	}
	// and in the rationale, including inside a code fence
	for _, r := range []string{"<!-- forgia:end goal -->", "text\n```\n   <!-- forgia:generated x -->\n```"} {
		_, _, err := e.prep(fdRef, fdInput(), strp(r), nil)
		if err == nil {
			t.Errorf("rationale %q accepted", r)
		}
	}
}

func collectStringPointers(n any, ptr string, out *[]string) {
	switch x := n.(type) {
	case obj:
		for k, v := range x {
			collectStringPointers(v, ptr+"/"+pointerEscape(k), out)
		}
	case []any:
		for i, v := range x {
			collectStringPointers(v, ptr+"/"+itoa(i), out)
		}
	case string:
		*out = append(*out, ptr)
	}
}
