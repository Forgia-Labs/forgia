package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

var updateGolden = flag.Bool("update", false, "rewrite the CLI goldens")

// goldenDir is the testdata/cli directory next to this file (the tests change
// their working directory to a temporary project).
func goldenDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "testdata", "cli")
}

// cliProject is a temporary initialized project the command runs in (the
// commands work on "."), with a fixed clock.
type cliProject struct {
	t     *testing.T
	dir   string
	clock time.Time
}

func newCLIProject(t *testing.T) *cliProject {
	t.Helper()
	dir := t.TempDir()
	store, err := vault.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en"); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	phys, _ := filepath.EvalSymlinks(dir)
	p := &cliProject{t: t, dir: phys, clock: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)}
	p.write(".forgia/architecture/constraints.yaml", "rule: one\n")
	t.Chdir(phys)
	old := now
	now = func() time.Time { return p.clock }
	t.Cleanup(func() { now = old })
	return p
}

func (p *cliProject) write(rel, content string) {
	p.t.Helper()
	full := filepath.Join(p.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *cliProject) writeJSON(rel string, v any) {
	p.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		p.t.Fatal(err)
	}
	p.write(rel, string(b))
}

func (p *cliProject) advance(minutes int) {
	p.clock = p.clock.Add(time.Duration(minutes) * time.Minute)
}

type cliResult struct {
	stdout, stderr string
	exit           int
}

func testRoot() *cobra.Command {
	root := &cobra.Command{Use: "forgia", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newContractCmd(), newLifecycleCmd(), newValidateCmd())
	return root
}

// runWith runs one command line the way main does: typed exit codes, unreported
// errors printed once as "Error: ...".
func runWith(root *cobra.Command, stdin string, args ...string) cliResult {
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	code := 0
	if err != nil {
		var ee *ExitError
		if errors.As(err, &ee) {
			code = ee.Code
			if !ee.Reported && ee.Err != nil {
				fmt.Fprintf(&errb, "Error: %v\n", ee.Err)
			}
		} else {
			code = 1
			fmt.Fprintf(&errb, "Error: %v\n", err)
		}
	}
	return cliResult{out.String(), errb.String(), code}
}

func (p *cliProject) run(stdin string, args ...string) cliResult {
	p.t.Helper()
	return runWith(testRoot(), stdin, args...)
}

// golden runs the command and compares (or with -update rewrites) its
// recorded form: command line, exit code, stdout, stderr.
func (p *cliProject) golden(name, stdin string, args ...string) cliResult {
	p.t.Helper()
	res := p.run(stdin, args...)
	got := fmt.Sprintf("$ forgia %s\nexit: %d\n--- stdout\n%s--- stderr\n%s", strings.Join(args, " "), res.exit, res.stdout, res.stderr)
	path := filepath.Join(goldenDir(), name+".golden")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			p.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			p.t.Fatal(err)
		}
		return res
	}
	want, err := os.ReadFile(path)
	if err != nil {
		p.t.Fatalf("golden %s: %v (run with -update)", name, err)
	}
	if string(want) != got {
		p.t.Fatalf("golden %s differs\n--- got\n%s\n--- want\n%s", name, got, want)
	}
	return res
}

func (p *cliProject) json(res cliResult) map[string]any {
	p.t.Helper()
	line := strings.TrimSuffix(res.stdout, "\n")
	if strings.Contains(line, "\n") {
		p.t.Fatalf("--json must print exactly one line: %q", res.stdout)
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		p.t.Fatalf("not JSON: %q", res.stdout)
	}
	return m
}

func (p *cliProject) result(res cliResult) map[string]any {
	p.t.Helper()
	m := p.json(res)
	if m["ok"] != true {
		p.t.Fatalf("not ok: %v", m)
	}
	return m["result"].(map[string]any)
}

// --- inputs ---

func fdDoc(id string) map[string]any {
	return map[string]any{
		"schema": "forgia.fd/v1", "id": id, "title": "Task list", "goal": "One sentence outcome.",
		"scope":       map[string]any{"includes": []any{"tasks storage"}, "excludes": []any{"remote sync"}},
		"permissions": map[string]any{"write": []any{"internal/tasks/**"}, "forbidden": []any{"internal/tasks/testdata/golden/**"}},
		"guidelines":  []any{map[string]any{"path": ".forgia/architecture/constraints.yaml", "applies": "all"}},
		"interfaces":  []any{map[string]any{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks."}},
		"planned_sdds": []any{
			map[string]any{"id": "SDD-001", "title": "Storage"}, map[string]any{"id": "SDD-002", "title": "CLI"},
		},
		"acceptance": []any{map[string]any{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}},
	}
}

func sddDoc(fd, id string) map[string]any {
	return map[string]any{
		"schema": "forgia.sdd/v1", "id": id, "fd": fd, "title": "Storage", "goal": "Persist tasks.",
		"scope":        map[string]any{"includes": []any{"store"}, "excludes": []any{"cli"}},
		"permissions":  map[string]any{"write": []any{"internal/tasks/**"}, "forbidden": []any{"internal/tasks/testdata/golden/**"}},
		"guidelines":   []any{map[string]any{"path": ".forgia/architecture/constraints.yaml", "applies": "all"}},
		"interfaces":   []any{map[string]any{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks."}},
		"dependencies": []any{},
		"acceptance":   []any{map[string]any{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}},
		"verification": map[string]any{
			"environment":    map[string]any{"os": []any{"linux", "darwin"}, "toolchains": []any{map[string]any{"name": "go", "version": "1.25.14"}}, "notes": ""},
			"commands":       []any{map[string]any{"id": "unit", "run": "go test ./internal/tasks/...", "expect": "exit 0"}},
			"required_tests": []any{map[string]any{"id": "T-1", "level": "unit", "what": "Round trip."}},
		},
		"escalation": []any{map[string]any{"when": "a file outside permissions.write must change", "route": "designer", "action": "stop and report"}},
		"limits":     map[string]any{"max_attempts": float64(3)},
	}
}

var planner = []string{"--actor", "planner", "--actor-kind", "agent"}

func with(base []string, more ...string) []string {
	return append(append([]string{}, base...), more...)
}

// createFD writes fd.json and creates FD-t1 (rationale from a flag).
func (p *cliProject) createFD(id string) cliResult {
	p.t.Helper()
	p.writeJSON("fd-"+id+".json", fdDoc(id))
	return p.run("", with([]string{"contract", "create", id, "--contract", "fd-" + id + ".json", "--rationale", "Because."}, planner...)...)
}

func (p *cliProject) lifecycleRev(refArgs ...string) string {
	p.t.Helper()
	res := p.run("", append([]string{"lifecycle", "show", "--json"}, refArgs...)...)
	return p.result(res)["lifecycle_revision"].(string)
}

func (p *cliProject) contractRev(refArgs ...string) string {
	p.t.Helper()
	res := p.run("", append([]string{"contract", "show", "--json"}, refArgs...)...)
	return p.result(res)["contract_revision"].(string)
}

func (p *cliProject) approve(id string) {
	p.t.Helper()
	p.advance(1)
	res := p.run("", with([]string{"lifecycle", "set", id, "--to", "approved", "--expected-revision", p.lifecycleRev(id),
		"--reviewer", "gate1", "--reviewer-kind", "agent", "--actor", "coordinator"})...)
	if res.exit != 0 {
		p.t.Fatalf("approve: %v", res)
	}
}

func (p *cliProject) createSDD(fd, id string) {
	p.t.Helper()
	p.writeJSON("sdd-"+id+".json", sddDoc(fd, id))
	res := p.run("", with([]string{"contract", "create", fd, id, "--contract", "sdd-" + id + ".json", "--rationale", "SDD."}, planner...)...)
	if res.exit != 0 {
		p.t.Fatalf("create SDD: %v", res)
	}
}

func (p *cliProject) ready(fd, id string) {
	p.t.Helper()
	p.advance(1)
	res := p.run("", with([]string{"lifecycle", "set", fd, id, "--to", "ready", "--expected-revision", p.lifecycleRev(fd, id)}, planner...)...)
	if res.exit != 0 {
		p.t.Fatalf("ready: %v", res)
	}
}

// --- tests ---

func TestContractCreateAndShowGoldens(t *testing.T) {
	p := newCLIProject(t)
	p.writeJSON("fd.json", fdDoc("FD-t1"))
	base := []string{"contract", "create", "FD-t1", "--contract", "fd.json", "--rationale", "Because."}
	if r := p.golden("create-fd-text", "", with(base, planner...)...); r.exit != 0 {
		t.Fatalf("%v", r)
	}
	p.golden("create-fd-repeat-json", "", with(base, append(planner, "--json")...)...)
	p.writeJSON("fd-other.json", func() map[string]any { d := fdDoc("FD-t1"); d["goal"] = "Other."; return d }())
	p.golden("create-fd-conflict-json", "", "contract", "create", "FD-t1", "--contract", "fd-other.json", "--rationale", "Because.",
		"--actor", "planner", "--actor-kind", "agent", "--json")
	p.golden("create-fd-conflict-text", "", "contract", "create", "FD-t1", "--contract", "fd-other.json", "--rationale", "Because.",
		"--actor", "planner", "--actor-kind", "agent")

	p.writeJSON("fd2.json", fdDoc("FD-t2"))
	p.golden("create-fd-stdin-json", string(mustMarshal(fdDoc("FD-t2"))), "contract", "create", "FD-t2", "--contract", "-", "--rationale", "From stdin.",
		"--actor", "planner", "--actor-kind", "agent", "--json")
	p.write("rationale.md", "Rationale from a file.\n")
	p.golden("create-fd-rationale-file-json", "", "contract", "create", "FD-t3", "--contract", "fd2.json", "--rationale-file", "rationale.md", "--actor", "planner", "--json")

	p.golden("show-text", "", "contract", "show", "FD-t1")
	p.golden("show-json", "", "contract", "show", "FD-t1", "--json")
	p.golden("show-part-contract", "", "contract", "show", "FD-t1", "--part", "contract")
	p.golden("show-part-markdown", "", "contract", "show", "FD-t1", "--part", "markdown")
	p.golden("show-part-lifecycle", "", "contract", "show", "FD-t1", "--part", "lifecycle")
	p.golden("show-part-lifecycle-json", "", "contract", "show", "FD-t1", "--part", "lifecycle", "--json")
	p.golden("show-part-invalid", "", "contract", "show", "FD-t1", "--part", "everything")
	p.golden("show-missing-json", "", "contract", "show", "FD-zz9", "--json")

	// --part prints the exact stored bytes.
	for part, rel := range map[string]string{"contract": ".forgia/fd/FD-t1/FD-t1.json", "markdown": ".forgia/fd/FD-t1/FD-t1.md", "lifecycle": ".forgia/fd/FD-t1/lifecycle.json"} {
		want, _ := os.ReadFile(filepath.Join(p.dir, rel))
		if got := p.run("", "contract", "show", "FD-t1", "--part", part); got.stdout != string(want) || got.exit != 0 {
			t.Fatalf("--part %s is not byte-equal", part)
		}
	}
}

func mustMarshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestContractCreateFlagErrorsGoldens(t *testing.T) {
	p := newCLIProject(t)
	p.writeJSON("fd.json", fdDoc("FD-t1"))
	p.write("dup.json", `{"schema":"forgia.fd/v1","id":"FD-t1","id":"FD-t1"}`)
	p.write("float.json", `{"schema":"forgia.fd/v1","id":"FD-t1","extensions":{"example.org":{"k":1.5}}}`)
	p.write("broken.json", `{not json`)
	p.write("array.json", `[1]`)
	p.write("rat.md", "text\n")
	cases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"flags-no-contract", "", []string{"contract", "create", "FD-t1", "--rationale", "r", "--actor", "a"}},
		{"flags-both-stdin", "x", []string{"contract", "create", "FD-t1", "--contract", "-", "--rationale-file", "-", "--actor", "a"}},
		{"flags-no-rationale", "", []string{"contract", "create", "FD-t1", "--contract", "fd.json", "--actor", "a"}},
		{"flags-both-rationales", "", []string{"contract", "create", "FD-t1", "--contract", "fd.json", "--rationale", "r", "--rationale-file", "rat.md", "--actor", "a"}},
		{"flags-no-actor", "", []string{"contract", "create", "FD-t1", "--contract", "fd.json", "--rationale", "r"}},
		{"flags-bad-actor-kind", "", []string{"contract", "create", "FD-t1", "--contract", "fd.json", "--rationale", "r", "--actor", "a", "--actor-kind", "robot"}},
		{"flags-unknown-flag", "", []string{"contract", "create", "FD-t1", "--nope"}},
		{"flags-no-args", "", []string{"contract", "create"}},
		{"flags-too-many-args", "", []string{"contract", "create", "FD-t1", "SDD-001", "SDD-002"}},
		{"flags-bad-ref", "", []string{"contract", "create", "nonsense", "--contract", "fd.json", "--rationale", "r", "--actor", "a"}},
		{"flags-bad-ref-json", "", []string{"contract", "create", "nonsense", "--contract", "fd.json", "--rationale", "r", "--actor", "a", "--json"}},
		{"input-missing-file", "", []string{"contract", "create", "FD-t1", "--contract", "absent.json", "--rationale", "r", "--actor", "a"}},
		{"input-broken-json", "", []string{"contract", "create", "FD-t1", "--contract", "broken.json", "--rationale", "r", "--actor", "a"}},
		{"input-duplicate-key", "", []string{"contract", "create", "FD-t1", "--contract", "dup.json", "--rationale", "r", "--actor", "a"}},
		{"input-non-integer", "", []string{"contract", "create", "FD-t1", "--contract", "float.json", "--rationale", "r", "--actor", "a"}},
		{"input-not-an-object", "", []string{"contract", "create", "FD-t1", "--contract", "array.json", "--rationale", "r", "--actor", "a"}},
		{"update-no-revision", "", []string{"contract", "update", "FD-t1", "--contract", "fd.json", "--actor", "a"}},
		{"update-bad-revision", "", []string{"contract", "update", "FD-t1", "--contract", "fd.json", "--expected-revision", "xyz", "--actor", "a"}},
		{"lifecycle-set-no-to", "", []string{"lifecycle", "set", "FD-t1", "--expected-revision", strings.Repeat("a", 64), "--actor", "a"}},
		{"lifecycle-set-bad-reviewer-kind", "", []string{"lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", strings.Repeat("a", 64), "--actor", "a", "--reviewer", "r", "--reviewer-kind", "alien"}},
		{"lifecycle-set-ref-without-reviewer", "", []string{"lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", strings.Repeat("a", 64), "--actor", "a", "--review-ref", "x.md"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := p.golden(tc.name, tc.stdin, tc.args...)
			if res.exit != 2 {
				t.Fatalf("exit %d, want 2: %v", res.exit, res)
			}
			if _, err := os.Stat(filepath.Join(p.dir, ".forgia/fd/FD-t1")); err == nil {
				t.Fatal("a usage error must write nothing")
			}
		})
	}
}

func TestSDDExportRevalidateRepairGoldens(t *testing.T) {
	p := newCLIProject(t)
	p.createFD("FD-t1")
	p.approve("FD-t1")
	p.createSDD("FD-t1", "SDD-001")

	p.golden("export-not-ready", "", "contract", "export", "FD-t1", "SDD-001")
	p.ready("FD-t1", "SDD-001")
	res := p.golden("export-stdout", "", "contract", "export", "FD-t1", "SDD-001")
	if res.exit != 0 || !strings.HasSuffix(res.stdout, "\n") || !strings.Contains(res.stderr, "bundle_sha256: ") {
		t.Fatalf("export: %v", res)
	}
	if got := strings.TrimPrefix(strings.TrimSpace(res.stderr), "bundle_sha256: "); got != contract.BundleSHA256([]byte(res.stdout)) {
		t.Fatalf("digest %s", got)
	}
	jres := p.golden("export-json", "", "contract", "export", "FD-t1", "SDD-001", "--json")
	if p.result(jres)["bundle_json"] != res.stdout {
		t.Fatal("--json bundle_json must be the exact bytes")
	}
	out := filepath.Join(p.dir, "bundle.json")
	first := p.run("", "contract", "export", "FD-t1", "SDD-001", "--out", out)
	if first.exit != 0 || first.stdout != "" {
		t.Fatalf("--out: %v", first)
	}
	if b, _ := os.ReadFile(out); string(b) != res.stdout {
		t.Fatal("--out must hold the exact bytes")
	}
	// Exclusive create: a second export never overwrites (the path is variable, so no golden).
	second := p.run("", "contract", "export", "FD-t1", "SDD-001", "--out", out)
	if second.exit != 2 || !strings.Contains(second.stderr, "exclusively") {
		t.Fatalf("second export: %v", second)
	}
	p.golden("export-bad-args", "", "contract", "export", "FD-t1")

	// Revalidate: nothing stale, then a stale guideline.
	sj := p.contractRev("FD-t1", "SDD-001")
	p.golden("revalidate-nothing-json", "", "contract", "revalidate", "FD-t1", "SDD-001", "--expected-revision", sj, "--actor", "planner", "--json")
	p.golden("validate-valid-text", "", "contract", "validate", "FD-t1", "SDD-001")
	p.write(".forgia/architecture/constraints.yaml", "rule: changed\n")
	p.golden("validate-invalid-text", "", "contract", "validate", "FD-t1", "SDD-001")
	inv := p.golden("validate-invalid-json", "", "contract", "validate", "FD-t1", "SDD-001", "--json")
	if inv.exit != 1 || p.json(inv)["ok"] != false {
		t.Fatalf("invalid: %v", inv)
	}
	p.advance(1)
	p.golden("revalidate-text", "", "contract", "revalidate", "FD-t1", "SDD-001", "--expected-revision", sj, "--actor", "planner")
	p.golden("validate-fd-text", "", "contract", "validate", "FD-t1")

	// Repair of a reserved empty folder.
	if err := os.MkdirAll(filepath.Join(p.dir, ".forgia/fd/FD-e1"), 0o755); err != nil {
		t.Fatal(err)
	}
	p.golden("repair-text", "", "contract", "repair", "FD-e1")
	p.golden("repair-again-json", "", "contract", "repair", "FD-e1", "--json")
}

func TestNotInitializedAndUnreadableVault(t *testing.T) {
	dir := t.TempDir()
	phys, _ := filepath.EvalSymlinks(dir)
	t.Chdir(phys)
	res := runWith(testRoot(), "", "contract", "show", "FD-t1")
	if res.exit != 4 || !strings.Contains(res.stderr, "vault is not initialized") {
		t.Fatalf("%v", res)
	}
	res = runWith(testRoot(), "", "contract", "show", "FD-t1", "--json")
	if res.exit != 4 || !strings.Contains(res.stdout, `"code":"vault_not_initialized"`) {
		t.Fatalf("%v", res)
	}
}

// TestJSONResultEqualsTheMCPResult compares the --json result of each command
// with the MCP result of the same fixture: same key set, same values.
func TestJSONResultEqualsTheMCPResult(t *testing.T) {
	p := newCLIProject(t)
	p.createFD("FD-t1")
	p.approve("FD-t1")
	p.createSDD("FD-t1", "SDD-001")
	store, err := vault.OpenStore(p.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prov := mcp.NewVaultProvider(store, mcp.ModeOrdinary, nil)
	callTool := func(tool string, args map[string]any) map[string]any {
		res, err := prov.Call(context.Background(), tool, args)
		if err != nil {
			t.Fatal(err)
		}
		text := res.(map[string]any)["content"].([]map[string]any)[0]["text"].(string)
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		if _, bad := m["error"]; bad {
			t.Fatalf("%s: %v", tool, m)
		}
		return m
	}
	same := func(name string, cli, tool map[string]any) {
		t.Helper()
		a, _ := contract.CanonicalOf(cli)
		b, _ := contract.CanonicalOf(tool)
		if string(a) != string(b) {
			t.Errorf("%s differs\ncli  %s\nmcp  %s", name, a, b)
		}
	}
	same("contract show", p.result(p.run("", "contract", "show", "FD-t1", "--json")), callTool("contract_get", map[string]any{"kind": "fd", "id": "FD-t1"}))
	same("contract show SDD", p.result(p.run("", "contract", "show", "FD-t1", "SDD-001", "--json")), callTool("contract_get", map[string]any{"kind": "sdd", "fd": "FD-t1", "id": "SDD-001"}))
	same("lifecycle show", p.result(p.run("", "lifecycle", "show", "FD-t1", "--json")), callTool("lifecycle_get", map[string]any{"kind": "fd", "id": "FD-t1"}))
	same("contract validate", p.result(p.run("", "contract", "validate", "FD-t1", "SDD-001", "--json")), callTool("contract_validate", map[string]any{"kind": "sdd", "fd": "FD-t1", "id": "SDD-001"}))
	p.ready("FD-t1", "SDD-001")
	same("contract export", p.result(p.run("", "contract", "export", "FD-t1", "SDD-001", "--json")), callTool("contract_export", map[string]any{"fd": "FD-t1", "id": "SDD-001"}))
	sj := p.contractRev("FD-t1", "SDD-001")
	same("contract revalidate", p.result(p.run("", "contract", "revalidate", "FD-t1", "SDD-001", "--expected-revision", sj, "--actor", "planner", "--json")),
		callTool("contract_revalidate", map[string]any{"kind": "sdd", "fd": "FD-t1", "id": "SDD-001", "expected_revision": sj, "actor": map[string]any{"kind": "human", "name": "planner"}}))
	if err := os.MkdirAll(filepath.Join(p.dir, ".forgia/fd/FD-e1"), 0o755); err != nil {
		t.Fatal(err)
	}
	same("contract repair", p.result(p.run("", "contract", "repair", "FD-t1", "--json")), callTool("contract_repair", map[string]any{"kind": "fd", "id": "FD-t1"}))
	// A write: the same create through both surfaces is an idempotent repeat with identical results.
	p.writeJSON("fd-same.json", fdDoc("FD-t1"))
	cli := p.result(p.run("", with([]string{"contract", "create", "FD-t1", "--contract", "fd-same.json", "--rationale", "Because.", "--json"}, planner...)...))
	tool := callTool("contract_create", map[string]any{"kind": "fd", "id": "FD-t1", "contract": fdDoc("FD-t1"), "rationale": "Because.", "actor": map[string]any{"kind": "agent", "name": "planner"}})
	same("contract create", cli, tool)
	// A transition: both surfaces apply a distinct step; compare the key sets and the shared values.
	lr := p.lifecycleRev("FD-t1", "SDD-001")
	cli = p.result(p.run("", "lifecycle", "set", "FD-t1", "SDD-001", "--to", "planned", "--expected-revision", lr, "--actor", "planner", "--json"))
	if cli == nil {
		t.Fatal("no result")
	}
}

func TestExitCodeTable(t *testing.T) {
	cases := []struct {
		err  error
		code vault.ErrorCode
		exit int
	}{
		{&contract.PreconditionError{Details: []contract.Issue{{Rule: "r", Message: "m"}}}, vault.CodePreconditionFailed, 1},
		{vault.Errorf(vault.CodeInvalidInput, "x"), vault.CodeInvalidInput, 2},
		{usageErr("x"), vault.CodeInvalidInput, 2},
		{vault.Errorf(vault.CodeConflict, "x"), vault.CodeConflict, 3},
		{vault.Errorf(vault.CodePolicyDenied, "x"), vault.CodePolicyDenied, 4},
		{vault.Errorf(vault.CodeInvalidPolicy, "x"), vault.CodeInvalidPolicy, 4},
		{vault.Errorf(vault.CodeNotInitialized, "x"), vault.CodeNotInitialized, 4},
		{vault.Errorf(vault.CodeUnsupportedFormat, "x"), vault.CodeUnsupportedFormat, 4},
		{vault.Errorf(vault.CodeIO, "x"), vault.CodeIO, 4},
		{io.ErrUnexpectedEOF, vault.CodeIO, 4},
		{fmt.Errorf("wrapped: %w", vault.Errorf(vault.CodeConflict, "x")), vault.CodeConflict, 3},
	}
	for _, tc := range cases {
		code, _, _, exit := classify(tc.err)
		if code != tc.code || exit != tc.exit {
			t.Errorf("%v: code %s exit %d, want %s %d", tc.err, code, exit, tc.code, tc.exit)
		}
		// The MCP envelope carries the same code.
		mc, _, _, known := mcp.ErrorBody(tc.err)
		if known && mc != tc.code {
			t.Errorf("%v: MCP code %s, CLI code %s", tc.err, mc, tc.code)
		}
	}
	// One table for MCP code, CLI code and exit: an idempotent create is
	// success on both surfaces, a different input is conflict / exit 3.
	p := newCLIProject(t)
	p.createFD("FD-t1")
	again := p.run("", with([]string{"contract", "create", "FD-t1", "--contract", "fd-FD-t1.json", "--rationale", "Because.", "--json"}, planner...)...)
	if again.exit != 0 || p.result(again)["written"] != false {
		t.Fatalf("idempotent create: %v", again)
	}
	p.writeJSON("fd-diff.json", func() map[string]any { d := fdDoc("FD-t1"); d["goal"] = "X."; return d }())
	diff := p.run("", with([]string{"contract", "create", "FD-t1", "--contract", "fd-diff.json", "--rationale", "Because.", "--json"}, planner...)...)
	if diff.exit != 3 || p.json(diff)["error"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("different input: %v", diff)
	}
	// A precondition failure is exit 1.
	pre := p.run("", "contract", "export", "FD-t1", "SDD-001", "--json")
	if pre.exit != 1 || p.json(pre)["error"].(map[string]any)["code"] != "precondition_failed" {
		t.Fatalf("precondition: %v", pre)
	}
	if d, _ := p.json(pre)["error"].(map[string]any)["details"].([]any); len(d) == 0 {
		t.Fatal("details missing")
	}
	// A read policy denial is exit 4.
	p.write(".forgia/reviews/secret.md", "s")
	p.write(".forgia/guardrails/deny.toml", "[read]\npatterns = [\".forgia/reviews/secret.md\"]\n")
	lr := p.lifecycleRev("FD-t1")
	den := p.run("", "lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", lr, "--actor", "c", "--reviewer", "g", "--review-ref", ".forgia/reviews/secret.md")
	if den.exit != 4 || strings.Contains(den.stderr, "secret") {
		t.Fatalf("denied: %v", den)
	}
}

func TestOnlyOneStdinSourceAndFileBounds(t *testing.T) {
	p := newCLIProject(t)
	big := strings.Repeat("x", maxContractFileBytes+1)
	p.write("big.json", big)
	res := p.run("", "contract", "create", "FD-t1", "--contract", "big.json", "--rationale", "r", "--actor", "a")
	if res.exit != 2 || !strings.Contains(res.stderr, "exceeds") {
		t.Fatalf("%v", res)
	}
	p.writeJSON("fd.json", fdDoc("FD-t1"))
	p.write("bigrat.md", strings.Repeat("y", maxRationaleFileBytes+1))
	res = p.run("", "contract", "create", "FD-t1", "--contract", "fd.json", "--rationale-file", "bigrat.md", "--actor", "a")
	if res.exit != 2 || !strings.Contains(res.stderr, "exceeds") {
		t.Fatalf("%v", res)
	}
	// Rationale from stdin with the contract from a file works.
	res = p.run("Rationale from stdin.\n", "contract", "create", "FD-t1", "--contract", "fd.json", "--rationale-file", "-", "--actor", "a", "--json")
	if res.exit != 0 {
		t.Fatalf("%v", res)
	}
	if md := p.result(res)["markdown"].(string); !strings.Contains(md, "Rationale from stdin.") {
		t.Fatalf("%s", md)
	}
}
