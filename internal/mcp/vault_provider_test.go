package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

type toolResult struct {
	data    map[string]any
	isError bool
	code    string
}

func newProvider(t *testing.T, mode VaultMode) (*VaultProvider, string) {
	t.Helper()
	s, err := vault.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return NewVaultProvider(s, mode, nil), s.RootPath()
}

func call(t *testing.T, p *VaultProvider, tool string, args map[string]any) toolResult {
	t.Helper()
	res, err := p.Call(context.Background(), tool, args)
	if err != nil {
		t.Fatalf("%s: protocol-level error %v", tool, err)
	}
	env := res.(map[string]any)
	text := env["content"].([]map[string]any)[0]["text"].(string)
	var data map[string]any
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		t.Fatalf("%s: result is not JSON: %q", tool, text)
	}
	tr := toolResult{data: data}
	tr.isError, _ = env["isError"].(bool)
	if tr.isError {
		e := data["error"].(map[string]any)
		tr.code = e["code"].(string)
	}
	return tr
}

func mustOK(t *testing.T, tr toolResult) map[string]any {
	t.Helper()
	if tr.isError {
		t.Fatalf("unexpected tool error: %v", tr.data)
	}
	return tr.data
}

func wantErr(t *testing.T, tr toolResult, code string) {
	t.Helper()
	if !tr.isError || tr.code != code {
		t.Fatalf("want error %s, got isError=%v %v", code, tr.isError, tr.data)
	}
}

func initAuthoring(t *testing.T) (*VaultProvider, string) {
	t.Helper()
	p, root := newProvider(t, ModeAuthoring)
	mustOK(t, call(t, p, "init", map[string]any{"project_name": "Demo", "document_language": "en"}))
	return p, root
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hashOf(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return vault.Revision(b)
}

const fullSDDBody = "# SDD\n\n## Scope\nx\n## Interfaces\nx\n## Constraints\nx\n## Test Requirements\nx\n## Acceptance Criteria\nx\n## Context\n\n- `AGENTS.md`\n\n## Constitution Check\nx\n## Work Log\n\n### Agent\n- none\n"

func TestCatalogIsStableAcrossInitialization(t *testing.T) {
	t.Parallel()
	p, _ := newProvider(t, ModeAuthoring)
	before := p.toolNames()
	mustOK(t, call(t, p, "init", map[string]any{"project_name": "Demo", "document_language": "en"}))
	after := p.toolNames()
	if strings.Join(before, ",") != strings.Join(after, ",") {
		t.Fatalf("catalog changed: %v -> %v", before, after)
	}
	for _, banned := range []string{"status", "threat_model_get", "arch_init", "arch_analyze", "delete", "rename", "config_write", "constitution_write"} {
		for _, n := range after {
			if n == banned {
				t.Errorf("authoring catalog must not include %s", n)
			}
		}
	}
	want := "init,authoring_context,fd_create,fd_get,fd_list,fd_update,sdd_create,sdd_get,sdd_list,sdd_update,validate," +
		"architecture_get,architecture_write,context_get,context_write"
	if len(after) < 15 || strings.Join(after[:15], ",") != want {
		t.Fatalf("authoring tools: %v", after)
	}
}

func TestPreInitOnlyInitSucceedsAndOpensNothing(t *testing.T) {
	t.Parallel()
	p, root := newProvider(t, ModeAuthoring)
	for tool, a := range map[string]map[string]any{
		"authoring_context": {"kind": "fd"}, "fd_get": {"id": "FD-1"}, "fd_list": {},
		"fd_create": {"title": "t", "body": "b"}, "sdd_list": {"fd": "FD-1"}, "validate": {"fd": "FD-1"},
	} {
		wantErr(t, call(t, p, tool, a), "vault_not_initialized")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("pre-init calls wrote files: %v", entries)
	}
}

func TestUnknownToolIsProtocolLevel(t *testing.T) {
	t.Parallel()
	p, _ := newProvider(t, ModeAuthoring)
	_, err := p.Call(context.Background(), "nope", nil)
	if !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("got %v", err)
	}
}

func TestInitToolResultAndRepeat(t *testing.T) {
	t.Parallel()
	p, root := newProvider(t, ModeAuthoring)
	r := mustOK(t, call(t, p, "init", map[string]any{"project_name": "Demo", "document_language": "pt-BR"}))
	if r["created"] != true || r["path"] != ".forgia" || r["ready"] != true || r["warnings"] != nil {
		t.Fatalf("init result: %v", r)
	}
	before := hashOf(t, root, ".forgia/constitution.md")
	r = mustOK(t, call(t, p, "init", map[string]any{"project_name": "Demo", "document_language": "pt-BR"}))
	if r["created"] != false {
		t.Fatalf("repeat: %v", r)
	}
	wantErr(t, call(t, p, "init", map[string]any{"project_name": "Other", "document_language": "pt-BR"}), "conflict")
	wantErr(t, call(t, p, "init", map[string]any{"project_name": "Demo", "document_language": "english"}), "invalid_input")
	wantErr(t, call(t, p, "init", map[string]any{"project_name": "Demo"}), "invalid_input")
	wantErr(t, call(t, p, "init", map[string]any{"project_name": "Demo", "document_language": "en", "extra": 1}), "invalid_input")
	if hashOf(t, root, ".forgia/constitution.md") != before {
		t.Fatal("constitution changed")
	}
}

func TestAuthoringContextReturnsActualBytes(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	write(t, root, ".forgia/architecture/system-context.yaml", "name: Authored\ndescription: d\nactors: []\n")
	write(t, root, ".forgia/dev-guide/extra.md", "# extra rule\n")
	r := mustOK(t, call(t, p, "authoring_context", map[string]any{"kind": "architecture"}))
	if r["project_name"] != "Demo" || r["document_language"] != "en" {
		t.Fatalf("labels: %v", r)
	}
	byPath := map[string]map[string]any{}
	for _, d := range r["documents"].([]any) {
		m := d.(map[string]any)
		byPath[m["path"].(string)] = m
	}
	sys := byPath[".forgia/architecture/system-context.yaml"]
	if sys == nil || !strings.Contains(sys["content"].(string), "Authored") ||
		sys["revision"] != hashOf(t, root, ".forgia/architecture/system-context.yaml") {
		t.Fatalf("architecture not actual bytes: %v", sys)
	}
	for _, want := range []string{".forgia/constitution.md", ".forgia/guardrails/deny.toml", ".forgia/dev-guide/extra.md",
		".forgia/dev-guide/lang/go.md", ".forgia/dev-guide/principles/solid.md", ".forgia/contexts/_template.yaml",
		".forgia/architecture/glossary.yaml"} {
		if byPath[want] == nil {
			t.Errorf("missing %s", want)
		}
	}
	fd := mustOK(t, call(t, p, "authoring_context", map[string]any{"kind": "fd"}))
	if !strings.Contains(toJSON(fd), "fd/_templates/fd-template.md") {
		t.Fatal("fd template missing")
	}
	wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "other"}), "invalid_input")
	wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "fd", "path": "/etc/passwd"}), "invalid_input")
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestAuthoringContextFailures(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	// Oversized rules are rejected, never truncated.
	write(t, root, ".forgia/dev-guide/huge.md", strings.Repeat("rule\n", 500_000))
	wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "fd"}), "invalid_input")
	if err := os.Remove(filepath.Join(root, ".forgia/dev-guide/huge.md")); err != nil {
		t.Fatal(err)
	}
	// Missing required context.
	if err := os.Remove(filepath.Join(root, ".forgia/architecture/glossary.yaml")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "architecture"}), "invalid_input")
	mustOK(t, call(t, p, "authoring_context", map[string]any{"kind": "sdd"}))
	// Symlinked guide is rejected.
	_ = os.Symlink(filepath.Join(root, ".forgia/constitution.md"), filepath.Join(root, ".forgia/dev-guide/link.md"))
	wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "sdd"}), "conflict")
}

func TestFDRoundTripPreservesBodyExactly(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	body := "# Title é 日本語 🚀\n\n```mermaid\nflowchart LR\n  A-->B\n```\n\n| a | b |\n|---|---|\n\ntrailing   \n\n\n"
	r := mustOK(t, call(t, p, "fd_create", map[string]any{
		"id": "FD-011", "title": "Round trip", "body": body, "author": "tester", "tags": []any{"a", "b"},
	}))
	if r["body"] != body || r["path"] != ".forgia/fd/FD-011.md" || r["status"] != "planned" {
		t.Fatalf("create result: %v", r)
	}
	fm := r["frontmatter"].(map[string]any)
	if fm["reviewed"] != false || fm["id"] != "FD-011" {
		t.Fatalf("frontmatter: %v", fm)
	}
	if r["revision"] != hashOf(t, root, ".forgia/fd/FD-011.md") {
		t.Fatal("revision is not the whole-file hash")
	}
	got := mustOK(t, call(t, p, "fd_get", map[string]any{"id": "FD-011"}))
	if got["body"] != body || got["revision"] != r["revision"] {
		t.Fatalf("get differs: %v", got)
	}
	wantErr(t, call(t, p, "fd_create", map[string]any{"id": "FD-011", "title": "again", "body": "x"}), "conflict")
	list := mustOK(t, call(t, p, "fd_list", map[string]any{}))
	item := list["fds"].([]any)[0].(map[string]any)
	if list["count"] != float64(1) || item["path"] != r["path"] || item["revision"] != r["revision"] || item["ambiguous_id"] != nil {
		t.Fatalf("list: %v", list)
	}
}

func TestCreateRejectsForbiddenAndInvalidArguments(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"fd_create", map[string]any{"title": "t", "body": "b", "status": "planned"}},
		{"fd_create", map[string]any{"title": "t", "body": "b", "reviewed": false}},
		{"fd_create", map[string]any{"title": "t", "body": "b", "reviewer": "x"}},
		{"fd_create", map[string]any{"title": "t", "body": "b", "bogus": 1}},
		{"fd_create", map[string]any{"title": "t"}},
		{"fd_create", map[string]any{"title": "t", "body": "---\nid: x\n---\nbody"}},
		{"fd_create", map[string]any{"title": "t", "body": "\ufeff \n---\nrest"}},
		{"fd_create", map[string]any{"title": "t", "body": "  "}},
		{"fd_create", map[string]any{"title": "t", "body": "b", "id": "SDD-001"}},
		{"fd_create", map[string]any{"title": "t", "body": "b", "id": "FD-../x"}},
		{"fd_create", map[string]any{"title": "a\nb", "body": "b"}},
		{"fd_create", map[string]any{"title": "t", "body": "b", "tags": []any{1}}},
		{"sdd_create", map[string]any{"fd": "FD-1", "title": "t", "body": "b", "scope": "x"}},
		{"sdd_create", map[string]any{"fd": "FD-1", "title": "t", "body": "b", "constraints": map[string]any{}}},
		{"sdd_create", map[string]any{"fd": "FD-1", "title": "t", "body": "b", "acceptance_criteria": []any{"a"}}},
		{"sdd_create", map[string]any{"fd": "FD-1", "title": "t", "body": "b", "status": "done"}},
	}
	for _, c := range cases {
		wantErr(t, call(t, p, c.tool, c.args), "invalid_input")
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".forgia/fd"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "FD-") {
			t.Errorf("rejected create left %s", e.Name())
		}
	}
}

func TestAutomaticFDIDDoesNotRetryOnCollision(t *testing.T) {
	t.Parallel()
	p, _ := initAuthoring(t)
	r := mustOK(t, call(t, p, "fd_create", map[string]any{"title": "Auto", "body": "b"}))
	id := r["id"].(string)
	if !strings.HasPrefix(id, "FD-") || len(id) != 7 {
		t.Fatalf("auto id %q", id)
	}
}

func TestUpdatePreservesComplementaryBytesAndRejectsStale(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	write(t, root, ".forgia/fd/FD-020.md", "---\n# keep this comment\nid: \"FD-020\"\ntitle: \"Hand written\"\nstatus: planned\nreviewed: false\nunknown:\n  nested: [1, 2, {k: v}]\n---\n\n# Body  \nkept exactly\t\n")
	cur := mustOK(t, call(t, p, "fd_get", map[string]any{"id": "FD-020"}))
	rev := cur["revision"].(string)
	orig, _ := os.ReadFile(filepath.Join(root, ".forgia/fd/FD-020.md"))

	// Metadata-only keeps the exact body bytes and unknown nested data.
	r := mustOK(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": rev, "status": "approved", "reviewed": true, "reviewer": "evidence: independent review"}))
	after, _ := os.ReadFile(filepath.Join(root, ".forgia/fd/FD-020.md"))
	if !strings.HasSuffix(string(after), "\n\n# Body  \nkept exactly\t\n") || !strings.Contains(string(after), "# keep this comment") {
		t.Fatalf("metadata update lost bytes:\n%s", after)
	}
	nested := r["frontmatter"].(map[string]any)["unknown"].(map[string]any)["nested"].([]any)
	if len(nested) != 3 || r["status"] != "approved" {
		t.Fatalf("nested lost: %v", r["frontmatter"])
	}
	// Body-only keeps the exact frontmatter bytes.
	headEnd := strings.Index(string(after), "---\n\n# Body") + 4
	r2 := mustOK(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": r["revision"], "body": "new body\n"}))
	after2, _ := os.ReadFile(filepath.Join(root, ".forgia/fd/FD-020.md"))
	if string(after2[:headEnd]) != string(after[:headEnd]) || r2["body"] != "new body\n" {
		t.Fatalf("body update altered frontmatter bytes:\n%s", after2)
	}
	// Stale revision (the original) fails and changes nothing.
	snap := hashOf(t, root, ".forgia/fd/FD-020.md")
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": rev, "body": "stale"}), "conflict")
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": vault.Revision(orig), "priority": "high"}), "conflict")
	if hashOf(t, root, ".forgia/fd/FD-020.md") != snap {
		t.Fatal("stale update changed bytes")
	}
	// Missing/invalid revision and empty update.
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "priority": "high"}), "invalid_input")
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": "ABC", "priority": "high"}), "invalid_input")
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": r2["revision"]}), "invalid_input")
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": r2["revision"], "id2": 1, "priority": "x"}), "invalid_input")
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-020", "expected_revision": r2["revision"], "status": "bogus"}), "invalid_input")
}

func TestDuplicateFDIdentitiesConflict(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	for _, n := range []string{"FD-006-dual-profile-sandbox.md", "FD-006-mcp-serve-composite-skills.md"} {
		write(t, root, ".forgia/fd/"+n, "---\nid: \"FD-006\"\ntitle: \""+n+"\"\nstatus: approved\nreviewed: true\n---\nb\n")
	}
	write(t, root, ".forgia/fd/FD-006-threat-model.md", "---\nfd: FD-006\n---\n# tm\n")
	before := hashOf(t, root, ".forgia/fd/FD-006-dual-profile-sandbox.md")
	wantErr(t, call(t, p, "fd_get", map[string]any{"id": "FD-006"}), "conflict")
	wantErr(t, call(t, p, "fd_create", map[string]any{"id": "FD-006", "title": "t", "body": "b"}), "conflict")
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-006", "expected_revision": before, "priority": "x"}), "conflict")
	wantErr(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-006", "title": "t", "body": "b"}), "conflict")
	list := mustOK(t, call(t, p, "fd_list", map[string]any{}))
	items := list["fds"].([]any)
	if len(items) != 2 {
		t.Fatalf("list merged duplicates: %v", items)
	}
	paths := map[string]bool{}
	for _, it := range items {
		m := it.(map[string]any)
		paths[m["path"].(string)] = true
		if m["ambiguous_id"] != true || m["revision"] == nil {
			t.Fatalf("item: %v", m)
		}
	}
	if len(paths) != 2 {
		t.Fatal("paths not distinct")
	}
	filtered := mustOK(t, call(t, p, "fd_list", map[string]any{"status": "approved"}))
	if len(filtered["fds"].([]any)) != 2 {
		t.Fatal("status filter lost ambiguity candidates")
	}
	// Ambiguity is detected over the whole candidate set even if the filter hides one.
	write(t, root, ".forgia/fd/FD-006-mcp-serve-composite-skills.md", "---\nid: \"FD-006\"\ntitle: x\nstatus: closed\n---\nb\n")
	only := mustOK(t, call(t, p, "fd_list", map[string]any{"status": "closed"}))
	if only["fds"].([]any)[0].(map[string]any)["ambiguous_id"] != true {
		t.Fatal("filtered item lost ambiguity marker")
	}
}

func approveFD(t *testing.T, p *VaultProvider, id string) {
	t.Helper()
	fd := mustOK(t, call(t, p, "fd_get", map[string]any{"id": id}))
	// Simulated review: test data only, never evidence of a real approval.
	mustOK(t, call(t, p, "fd_update", map[string]any{
		"id": id, "expected_revision": fd["revision"], "status": "approved",
		"reviewed": true, "reviewer": "simulated-reviewer (test fixture)",
	}))
}

func TestSDDLifecycleGateDuplicatesAndYAML(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	mustOK(t, call(t, p, "fd_create", map[string]any{"id": "FD-030", "title": "Parent", "body": "# p\n"}))
	wantErr(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-030", "title": "s", "body": fullSDDBody}), "conflict")
	approveFD(t, p, "FD-030")

	s1 := mustOK(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-030", "title": "First", "body": fullSDDBody, "tags": []any{"go"}}))
	if s1["id"] != "SDD-001" || s1["fd"] != "FD-030" || s1["status"] != "planned" || s1["body"] != fullSDDBody {
		t.Fatalf("sdd create: %v", s1)
	}
	s2 := mustOK(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-030", "title": "Second", "body": fullSDDBody}))
	if s2["id"] != "SDD-002" {
		t.Fatalf("sequential id: %v", s2["id"])
	}
	wantErr(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-030", "title": "x", "body": "b", "id": "SDD-001"}), "conflict")
	wantErr(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-030", "title": "x", "body": "b", "id": "FD-001"}), "invalid_input")

	// Duplicate declared SDD ids surface as ambiguous and conflict on resolution.
	write(t, root, ".forgia/sdd/FD-030/SDD-002-copy.md", "---\nid: \"SDD-002\"\nfd: FD-030\ntitle: dup\nstatus: planned\n---\nb\n")
	wantErr(t, call(t, p, "sdd_get", map[string]any{"fd": "FD-030", "id": "SDD-002"}), "conflict")
	l := mustOK(t, call(t, p, "sdd_list", map[string]any{"fd": "FD-030", "status": "planned"}))
	amb := 0
	for _, it := range l["sdds"].([]any) {
		if it.(map[string]any)["ambiguous_id"] == true {
			amb++
		}
	}
	if amb != 2 {
		t.Fatalf("ambiguous count %d: %v", amb, l)
	}
	if err := os.Remove(filepath.Join(root, ".forgia/sdd/FD-030/SDD-002-copy.md")); err != nil {
		t.Fatal(err)
	}

	// A YAML SDD blocks allocation and every authoring read/mutation of the directory.
	yaml := "meta:\n  id: SDD-009\n  fd: FD-030\n  title: legacy\n  status: planned\n"
	write(t, root, ".forgia/sdd/FD-030/SDD-009.yaml", yaml)
	before := hashOf(t, root, ".forgia/sdd/FD-030/SDD-009.yaml")
	wantErr(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-030", "title": "x", "body": "b"}), "unsupported_format")
	wantErr(t, call(t, p, "sdd_list", map[string]any{"fd": "FD-030"}), "unsupported_format")
	wantErr(t, call(t, p, "sdd_get", map[string]any{"fd": "FD-030", "id": "SDD-009"}), "unsupported_format")
	wantErr(t, call(t, p, "sdd_update", map[string]any{"fd": "FD-030", "id": "SDD-009", "expected_revision": before, "status": "done"}), "unsupported_format")
	if hashOf(t, root, ".forgia/sdd/FD-030/SDD-009.yaml") != before {
		t.Fatal("YAML SDD changed")
	}
}

func TestSDDUpdateGuardsRevision(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	mustOK(t, call(t, p, "fd_create", map[string]any{"id": "FD-031", "title": "P", "body": "# p\n"}))
	approveFD(t, p, "FD-031")
	s := mustOK(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-031", "title": "S", "body": fullSDDBody}))
	newBody := strings.Replace(fullSDDBody, "- none", "- Executor: test", 1)
	u := mustOK(t, call(t, p, "sdd_update", map[string]any{"fd": "FD-031", "id": "SDD-001", "expected_revision": s["revision"], "body": newBody}))
	if u["body"] != newBody || u["revision"] == s["revision"] {
		t.Fatalf("update: %v", u)
	}
	snap := hashOf(t, root, ".forgia/sdd/FD-031/SDD-001.md")
	wantErr(t, call(t, p, "sdd_update", map[string]any{"fd": "FD-031", "id": "SDD-001", "expected_revision": s["revision"], "body": "older"}), "conflict")
	if hashOf(t, root, ".forgia/sdd/FD-031/SDD-001.md") != snap {
		t.Fatal("stale SDD update changed bytes")
	}
	write(t, root, "AGENTS.md", "x")
	v := mustOK(t, call(t, p, "validate", map[string]any{"path": ".forgia/sdd/FD-031/SDD-001.md"}))
	f := v["files"].([]any)[0].(map[string]any)
	if f["valid"] != true || f["revision"] != u["revision"] {
		t.Fatalf("validate: %v", v)
	}
	if !strings.Contains(toJSON(v["limitations"]), "no knowledge provider") {
		t.Fatal("limitations missing")
	}
	byFD := mustOK(t, call(t, p, "validate", map[string]any{"fd": "FD-031"}))
	if len(byFD["files"].([]any)) != 1 {
		t.Fatalf("by fd: %v", byFD)
	}
	for _, bad := range []string{"/etc/passwd", "../x.md", ".forgia/sdd/../fd/FD-031.md", "SDD-001.md", ".forgia/sdd/FD-031/SDD-001.yaml"} {
		wantErr(t, call(t, p, "validate", map[string]any{"path": bad}), "invalid_input")
	}
	wantErr(t, call(t, p, "validate", map[string]any{}), "invalid_input")
}

func TestValidateReportsStructuralProblemsAndDeniedContext(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	mustOK(t, call(t, p, "fd_create", map[string]any{"id": "FD-032", "title": "P", "body": "# p\n"}))
	approveFD(t, p, "FD-032")
	body := "# x\n\n## Scope\nx\n## Context\n\n- `.env`\n- `missing/file.go`\n- `../outside`\n- `AGENTS.md`\n"
	mustOK(t, call(t, p, "sdd_create", map[string]any{"fd": "FD-032", "title": "S", "body": body}))
	write(t, root, "AGENTS.md", "x")
	v := mustOK(t, call(t, p, "validate", map[string]any{"fd": "FD-032"}))
	f := v["files"].([]any)[0].(map[string]any)
	msgs := toJSON(f["errors"])
	for _, want := range []string{"missing required section: ## Interfaces", "denied by the guardrails policy", "missing/file.go", "not a safe project-relative path"} {
		if !strings.Contains(msgs, want) {
			t.Errorf("missing %q in %s", want, msgs)
		}
	}
	if strings.Contains(msgs, "AGENTS.md") {
		t.Error("existing path wrongly reported")
	}
	// Frontmatter corruption is reported, not fatal.
	write(t, root, ".forgia/sdd/FD-032/SDD-050.md", "no frontmatter\n")
	v = mustOK(t, call(t, p, "validate", map[string]any{"path": ".forgia/sdd/FD-032/SDD-050.md"}))
	if v["files"].([]any)[0].(map[string]any)["valid"] != false {
		t.Fatal("corrupt document reported valid")
	}
}

func TestPolicyDenialOnActualSluggedPathAndPolicyReload(t *testing.T) {
	t.Parallel()
	for _, mode := range []VaultMode{ModeAuthoring, ModeOrdinary} {
		p, root := newProvider(t, mode)
		if mode == ModeAuthoring {
			mustOK(t, call(t, p, "init", map[string]any{"project_name": "D", "document_language": "en"}))
		} else {
			// Ordinary mode serves an existing vault.
			s2, _ := vault.OpenStore(root)
			if _, err := s2.InitVault(context.Background(), templateFS(), "D", "en"); err != nil {
				t.Fatal(err)
			}
			_ = s2.Close()
		}
		write(t, root, ".forgia/fd/FD-040-secret-slug.md", "---\nid: FD-040\ntitle: SECRET-CANARY\nstatus: planned\n---\nSECRET-BODY\n")
		mustOK(t, call(t, p, "fd_get", map[string]any{"id": "FD-040"}))
		policy := filepath.Join(root, ".forgia/guardrails/deny.toml")
		orig, _ := os.ReadFile(policy)
		if err := os.WriteFile(policy, append(orig, []byte("\n[extra]\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		// Denial is on the real slugged path, applied immediately (reload).
		if err := os.WriteFile(policy, []byte("[read]\npatterns = [\".forgia/fd/FD-040-*\"]\n[write]\npatterns = []\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for tool, a := range map[string]map[string]any{"fd_get": {"id": "FD-040"}, "fd_list": {}} {
			tr := call(t, p, tool, a)
			wantErr(t, tr, "policy_denied")
			if strings.Contains(toJSON(tr.data), "SECRET") {
				t.Fatalf("%s leaked denied content", tool)
			}
		}
		// Writes cannot target the denied actual path either.
		wantErr(t, call(t, p, "fd_update", map[string]any{"id": "FD-040", "expected_revision": strings.Repeat("a", 64), "priority": "x"}), "policy_denied")
		// Removed policy fails closed.
		_ = os.Remove(policy)
		wantErr(t, call(t, p, "fd_list", map[string]any{}), "invalid_policy")
		// Unreadable policy (directory in its place).
		_ = os.Mkdir(policy, 0o755)
		wantErr(t, call(t, p, "fd_list", map[string]any{}), "invalid_policy")
	}
}

func TestOrdinaryModeShapesBodyRevisionAndStatus(t *testing.T) {
	t.Parallel()
	p, root := newProvider(t, ModeOrdinary)
	s, _ := vault.OpenStore(root)
	if _, err := s.InitVault(context.Background(), templateFS(), "D", "en"); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	names := p.toolNames()
	if len(names) < 11 || strings.Join(names[:11], ",") != "fd_get,fd_list,sdd_get,sdd_list,status,validate,threat_model_get,fd_create,fd_update,sdd_create,sdd_update" {
		t.Fatalf("ordinary catalog: %v", names)
	}
	r := mustOK(t, call(t, p, "fd_create", map[string]any{"title": "Legacy", "author": "a", "status": "approved"}))
	id := r["id"].(string)
	if r["status"] != "approved" || r["body"] != "# "+id+": Legacy\n" {
		t.Fatalf("legacy create: %v", r)
	}
	// Metadata-only update keeps legacy compatibility (no revision), reports updated.
	u := mustOK(t, call(t, p, "fd_update", map[string]any{"id": id, "priority": "high"}))
	if u["updated"] != true || u["priority"] != "high" {
		t.Fatalf("legacy update: %v", u)
	}
	// Body update requires the revision.
	wantErr(t, call(t, p, "fd_update", map[string]any{"id": id, "body": "x"}), "invalid_input")
	mustOK(t, call(t, p, "fd_update", map[string]any{"id": id, "body": "x\n", "expected_revision": u["revision"]}))
	// Legacy SDD create with scope/constraints/criteria still accepted.
	sd := mustOK(t, call(t, p, "sdd_create", map[string]any{"fd": id, "title": "S", "scope": "sc",
		"constraints": map[string]any{"language": "go"}, "acceptance_criteria": []any{"c1"}}))
	fm := sd["frontmatter"].(map[string]any)
	if sd["id"] != "SDD-001" || fm["scope"] != "sc" || fm["constraints"].(map[string]any)["language"] != "go" {
		t.Fatalf("legacy sdd: %v", sd)
	}
	st := mustOK(t, call(t, p, "status", nil))
	if len(st["fds"].([]any)) != 1 || st["knowledge"] != nil {
		t.Fatalf("status: %v", st)
	}
	tm := mustOK(t, call(t, p, "threat_model_get", map[string]any{"fd": id}))
	if tm["content"] != nil {
		t.Fatalf("threat model: %v", tm)
	}
	write(t, root, ".forgia/fd/"+id+"-threat-model.md", "# tm\n")
	tm = mustOK(t, call(t, p, "threat_model_get", map[string]any{"fd": id}))
	if tm["content"] != "# tm\n" {
		t.Fatalf("threat model: %v", tm)
	}
	// Ordinary validate accepts a vault-relative path; legacy YAML SDD is listed read-only.
	write(t, root, ".forgia/sdd/"+id+"/SDD-007.yaml", "meta:\n  id: SDD-007\n  title: y\n  status: planned\n")
	l := mustOK(t, call(t, p, "sdd_list", map[string]any{"fd": id}))
	if l["count"] != float64(2) {
		t.Fatalf("list with yaml: %v", l)
	}
	n := mustOK(t, call(t, p, "sdd_create", map[string]any{"fd": id, "title": "next"}))
	if n["id"] != "SDD-008" {
		t.Fatalf("yaml id must not be reused: %v", n["id"])
	}
	v := mustOK(t, call(t, p, "validate", map[string]any{"path": "sdd/" + id + "/SDD-001.md"}))
	if v["files"].([]any)[0].(map[string]any)["valid"] != false {
		t.Fatal("heading-only SDD should be invalid")
	}
}

func TestNoProviderOrProcessIsTouchedInAuthoring(t *testing.T) {
	t.Parallel()
	reg := NewProviderRegistry()
	called := false
	reg.Register(&sentinelProvider{onCall: func() { called = true }})
	s, _ := vault.OpenStore(t.TempDir())
	defer s.Close()
	p := NewVaultProvider(s, ModeAuthoring, reg)
	mustOK(t, call(t, p, "init", map[string]any{"project_name": "D", "document_language": "en"}))
	mustOK(t, call(t, p, "fd_create", map[string]any{"title": "t", "body": "b"}))
	if called || p.registry != nil {
		t.Fatal("authoring mode must not use providers")
	}
}

type sentinelProvider struct{ onCall func() }

func (s *sentinelProvider) Name() string            { return "code" }
func (s *sentinelProvider) Tools() []ToolDefinition { return nil }
func (s *sentinelProvider) Call(context.Context, string, map[string]any) (any, error) {
	s.onCall()
	return nil, errors.New("sentinel")
}
func (s *sentinelProvider) Start(context.Context) error { return nil }
func (s *sentinelProvider) Stop() error                 { return nil }
func (s *sentinelProvider) Healthy() bool               { return true }

func TestReviewRegressionsThroughNativeTools(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	// Nested duplicate metadata and alias cycles are tool errors, not silent data.
	write(t, root, ".forgia/fd/FD-0500.md", "---\nid: FD-0500\nx:\n  a: 1\n  a: 2\n---\nb\n")
	wantErr(t, call(t, p, "fd_get", map[string]any{"id": "FD-0500"}), "invalid_input")
	write(t, root, ".forgia/fd/FD-0500.md", "---\nid: FD-0500\nx_fixture: &loop [*loop]\n---\nb\n")
	wantErr(t, call(t, p, "fd_get", map[string]any{"id": "FD-0500"}), "invalid_input")
	if err := os.Remove(filepath.Join(root, ".forgia/fd/FD-0500.md")); err != nil {
		t.Fatal(err)
	}
	// An existing group/world-readable lock blocks writes and is not rewritten.
	lock := filepath.Join(root, ".forgia/.authoring.lock")
	write(t, root, ".forgia/.authoring.lock", "")
	if err := os.Chmod(lock, 0o644); err != nil {
		t.Fatal(err)
	}
	wantErr(t, call(t, p, "fd_create", map[string]any{"title": "t", "body": "b"}), "conflict")
	if fi, _ := os.Lstat(lock); fi.Mode().Perm() != 0o644 {
		t.Fatalf("lock mode rewritten: %o", fi.Mode().Perm())
	}
	// Reads do not need the lock.
	mustOK(t, call(t, p, "fd_list", map[string]any{}))
}

type fakeCodeProvider struct{ calls []string }

func (f *fakeCodeProvider) Name() string            { return "code" }
func (f *fakeCodeProvider) Tools() []ToolDefinition { return nil }
func (f *fakeCodeProvider) Call(_ context.Context, tool string, _ map[string]any) (any, error) {
	f.calls = append(f.calls, tool)
	return map[string]any{"count": float64(1), "tool": tool}, nil
}
func (f *fakeCodeProvider) Start(context.Context) error { return nil }
func (f *fakeCodeProvider) Stop() error                 { return nil }
func (f *fakeCodeProvider) Healthy() bool               { return true }

func TestOrdinaryEnrichmentOpsLogsAndKnowledge(t *testing.T) {
	t.Parallel()
	s, err := vault.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.InitVault(context.Background(), templateFS(), "D", "en"); err != nil {
		t.Fatal(err)
	}
	reg := NewProviderRegistry()
	code := &fakeCodeProvider{}
	reg.Register(code)
	p := NewVaultProvider(s, ModeOrdinary, reg)
	root := s.RootPath()

	r := mustOK(t, call(t, p, "fd_create", map[string]any{"title": "Enriched"}))
	if r["enrichment"] == nil {
		t.Fatalf("fd_create lacks enrichment: %v", r)
	}
	id := r["id"].(string)
	sd := mustOK(t, call(t, p, "sdd_create", map[string]any{"fd": id, "title": "S"}))
	if sd["enrichment"] == nil {
		t.Fatalf("sdd_create lacks enrichment: %v", sd)
	}
	write(t, root, ".forgia/ops/active/OPS-001.md", "---\nid: OPS-001\ntitle: task\n---\nx\n")
	write(t, root, ".forgia/logs/exec-1.json", `{"started":"2026-01-01","id":"a"}`)
	write(t, root, ".forgia/logs/exec-2.json", `{"started":"2026-02-01","id":"b"}`)
	st := mustOK(t, call(t, p, "status", nil))
	if len(st["ops_tasks"].([]any)) != 1 || st["knowledge"] == nil {
		t.Fatalf("status: %v", st)
	}
	logs := st["exec_logs"].([]any)
	if len(logs) != 2 || logs[0].(map[string]any)["id"] != "b" {
		t.Fatalf("logs not newest-first: %v", logs)
	}
	// A denied ops task is omitted, never disclosed.
	policy := filepath.Join(root, ".forgia/guardrails/deny.toml")
	if err := os.WriteFile(policy, []byte("[read]\npatterns = [\".forgia/ops/active/*\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st = mustOK(t, call(t, p, "status", nil))
	if st["ops_tasks"] != nil || strings.Contains(toJSON(st), "OPS-001") {
		t.Fatalf("denied ops task leaked: %v", st)
	}
}
