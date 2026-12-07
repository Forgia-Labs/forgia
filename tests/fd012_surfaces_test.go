package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
)

// FD-012 surface end to end tests: the built binary only, an isolated
// environment, sentinel executables on PATH for the authoring path and a Go
// stand-in harness (tests/testdata/gateharness) for the planning gate. No model,
// network or tracker is involved.

type surfaceRun struct {
	stdout, stderr string
	code           int
}

// runBin runs the built binary in dir with env and optional stdin.
func runBin(t *testing.T, env []string, dir, stdin string, args ...string) surfaceRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %v: %v", args, err)
		}
		code = ee.ExitCode()
	}
	return surfaceRun{so.String(), se.String(), code}
}

func (r surfaceRun) result(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(r.stdout)), &m); err != nil || strings.Contains(strings.TrimSpace(r.stdout), "\n") {
		t.Fatalf("stdout is not one JSON line: %q (%v)", r.stdout, err)
	}
	if m["ok"] != true {
		t.Fatalf("not ok: %s | %s", r.stdout, r.stderr)
	}
	return m["result"].(map[string]any)
}

func surfaceFD(id string) map[string]any {
	return map[string]any{
		"schema": "forgia.fd/v1", "id": id, "title": "Surface feature", "goal": "Exercise the surfaces.",
		"scope":        map[string]any{"includes": []any{"surfaces"}, "excludes": []any{"everything else"}},
		"permissions":  map[string]any{"write": []any{"internal/surface/**"}, "forbidden": []any{"internal/surface/secret/**"}},
		"guidelines":   []any{map[string]any{"path": ".forgia/constitution.md", "applies": "all"}},
		"interfaces":   []any{map[string]any{"name": "surface.Thing", "kind": "provides", "description": "A thing."}},
		"planned_sdds": []any{map[string]any{"id": "SDD-001", "title": "Thing"}},
		"acceptance":   []any{map[string]any{"id": "AC-1", "text": "It works.", "verification": "test"}},
	}
}

func surfaceSDD(fd, id string) map[string]any {
	return map[string]any{
		"schema": "forgia.sdd/v1", "id": id, "fd": fd, "title": "Thing", "goal": "Build the thing.",
		"scope":        map[string]any{"includes": []any{"thing"}, "excludes": []any{"other"}},
		"permissions":  map[string]any{"write": []any{"internal/surface/**"}, "forbidden": []any{"internal/surface/secret/**"}},
		"guidelines":   []any{map[string]any{"path": ".forgia/constitution.md", "applies": "all"}},
		"interfaces":   []any{map[string]any{"name": "surface.Thing", "kind": "provides", "description": "A thing."}},
		"dependencies": []any{},
		"acceptance":   []any{map[string]any{"id": "AC-1", "text": "It works.", "verification": "test"}},
		"verification": map[string]any{
			"environment":    map[string]any{"os": []any{"linux", "darwin"}, "toolchains": []any{map[string]any{"name": "go", "version": "1.25.14"}}, "notes": ""},
			"commands":       []any{map[string]any{"id": "unit", "run": "go test ./internal/surface/...", "expect": "exit 0"}},
			"required_tests": []any{map[string]any{"id": "T-1", "level": "unit", "what": "Works."}},
		},
		"escalation": []any{map[string]any{"when": "a file outside permissions.write must change", "route": "designer", "action": "stop and report"}},
		"limits":     map[string]any{"max_attempts": float64(3)},
	}
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(b))
}

var surfaceActor = map[string]any{"kind": "agent", "name": "planner"}

func toolNames(t *testing.T, c *fd011Client) []string {
	t.Helper()
	var names []string
	for _, x := range c.rpc("tools/list", nil)["result"].(map[string]any)["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	return names
}

func TestFD012SurfacesEndToEnd(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	cwd := t.TempDir()
	c := startAuthoring(t, env, cwd, "--project-root", project, "--authoring")
	if init := c.rpc("initialize", nil); init["error"] != nil {
		t.Fatalf("initialize: %v", init)
	}
	names := toolNames(t, c)
	if len(names) != 20 {
		t.Fatalf("authoring catalog has %d tools: %v", len(names), names)
	}
	for _, want := range []string{"contract_create", "contract_get", "contract_update", "contract_validate", "lifecycle_get"} {
		if !strings.Contains(strings.Join(names, " "), "forgia_vault_"+want) {
			t.Errorf("catalog lacks %s", want)
		}
	}
	for _, banned := range []string{"lifecycle_set", "contract_export", "contract_revalidate", "contract_repair"} {
		if strings.Contains(strings.Join(names, " "), banned) {
			t.Errorf("authoring catalog must not carry %s", banned)
		}
	}
	if resp := c.rpc("tools/call", map[string]any{"name": "forgia_vault_lifecycle_set", "arguments": map[string]any{}}); resp["error"] == nil {
		t.Fatalf("lifecycle_set served in authoring mode: %v", resp)
	}
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Surface", "document_language": "en"})
	ctxDocs := c.mustTool("forgia_vault_authoring_context", map[string]any{"kind": "contract"})
	gotSchemas := map[string]bool{}
	for _, d := range ctxDocs["documents"].([]any) {
		if p := d.(map[string]any)["path"].(string); strings.HasPrefix(p, "schemas/v1/") {
			gotSchemas[strings.TrimSuffix(strings.TrimPrefix(p, "schemas/v1/"), ".schema.json")] = true
		}
	}
	// Names, not a count (SDD-004 C grant): the five contract schemas are
	// present and the set equals the embedded v1 listing.
	for _, n := range []string{"common", "fd", "sdd", "lifecycle", "bundle"} {
		if !gotSchemas[n] {
			t.Fatalf("authoring_context contract lacks schema %s: %v", n, gotSchemas)
		}
	}
	entries, err := fs.ReadDir(forgia.SchemasFS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	wantN := 0
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".schema.json"); ok {
			wantN++
			if !gotSchemas[n] {
				t.Fatalf("embedded schema %s missing from authoring_context", n)
			}
		}
	}
	if len(gotSchemas) != wantN {
		t.Fatalf("authoring_context carries %v, embedded %d", gotSchemas, wantN)
	}

	// A planner creates the FD pair through the authoring tools.
	fd := c.mustTool("forgia_vault_contract_create", map[string]any{"kind": "fd", "id": "FD-e2e", "contract": surfaceFD("FD-e2e"),
		"rationale": "End to end.", "actor": surfaceActor})
	if fd["written"] != true || fd["status"].(map[string]any)["value"] != "planned" {
		t.Fatalf("create: %v", fd)
	}

	// The CLI approves with a distinct reviewer; the planner cannot approve its own FD.
	cliEnv := fd010Env(t, t.TempDir())
	lr := c.mustTool("forgia_vault_lifecycle_get", map[string]any{"kind": "fd", "id": "FD-e2e"})["lifecycle_revision"].(string)
	self := runBin(t, cliEnv, project, "", "lifecycle", "set", "FD-e2e", "--to", "approved", "--expected-revision", lr, "--actor", "planner", "--actor-kind", "agent", "--reviewer", "gate1", "--reviewer-kind", "agent", "--json")
	if self.code != 1 {
		t.Fatalf("self approval: exit %d %s", self.code, self.stdout)
	}
	ok := runBin(t, cliEnv, project, "", "lifecycle", "set", "FD-e2e", "--to", "approved", "--expected-revision", lr, "--actor", "coordinator", "--reviewer", "gate1", "--reviewer-kind", "agent", "--json")
	if ok.code != 0 || ok.result(t)["stored_status"] != "approved" {
		t.Fatalf("approval: %v", ok)
	}

	// The authoring tools create the SDD; the CLI marks it ready.
	c.mustTool("forgia_vault_contract_create", map[string]any{"kind": "sdd", "fd": "FD-e2e", "id": "SDD-001",
		"contract": surfaceSDD("FD-e2e", "SDD-001"), "rationale": "SDD.", "actor": surfaceActor})
	slr := c.mustTool("forgia_vault_lifecycle_get", map[string]any{"kind": "sdd", "fd": "FD-e2e", "id": "SDD-001"})["lifecycle_revision"].(string)
	ready := runBin(t, cliEnv, project, "", "lifecycle", "set", "FD-e2e", "SDD-001", "--to", "ready", "--expected-revision", slr, "--actor", "planner", "--actor-kind", "agent", "--json")
	if ready.code != 0 || ready.result(t)["stored_status"] != "ready" {
		t.Fatalf("ready: %v", ready)
	}
	c.close()
	assertNoSentinelCalls(t, marker)

	// export: the CLI bytes equal the ordinary MCP bundle_json.
	exp := runBin(t, cliEnv, project, "", "contract", "export", "FD-e2e", "SDD-001")
	if exp.code != 0 || !strings.HasSuffix(exp.stdout, "\n") || !strings.Contains(exp.stderr, "bundle_sha256: ") {
		t.Fatalf("export: %v", exp)
	}
	ord := startAuthoring(t, cliEnv, project, "")
	ord.rpc("initialize", nil)
	via := ord.mustTool("forgia_vault_contract_export", map[string]any{"fd": "FD-e2e", "id": "SDD-001"})
	if via["bundle_json"] != exp.stdout {
		t.Fatalf("bundle bytes differ\ncli %q\nmcp %q", exp.stdout, via["bundle_json"])
	}
	if got := strings.TrimSpace(strings.TrimPrefix(exp.stderr, "bundle_sha256: ")); got != via["bundle_sha256"] {
		t.Fatalf("digest %q vs %q", got, via["bundle_sha256"])
	}
	list := ord.mustTool("forgia_vault_fd_list", map[string]any{})
	if first := list["fds"].([]any)[0].(map[string]any); first["layout"] != "paired" || first["id"] != "FD-e2e" {
		t.Fatalf("fd_list: %v", list)
	}
	ord.close()

	// forgia validate on the paired FD: text and --json.
	vt := runBin(t, cliEnv, project, "", "validate", "FD-e2e")
	if vt.code != 0 || !strings.Contains(vt.stdout, "✓ FD-e2e — valid") || !strings.Contains(vt.stdout, "✓ SDD-001 — valid") {
		t.Fatalf("validate text: %v", vt)
	}
	vj := runBin(t, cliEnv, project, "", "validate", "FD-e2e", "--json")
	if files := vj.result(t)["files"].([]any); vj.code != 0 || len(files) != 2 {
		t.Fatalf("validate json: %v", vj)
	}
	st := runBin(t, cliEnv, project, "", "status")
	if st.code != 0 || !strings.Contains(st.stdout, "FD-e2e") || !strings.Contains(st.stdout, "SDD-001") {
		t.Fatalf("status: %v", st)
	}
}

// --- (b) the planning gate through the stand-in harness -----------------------

func gateHarness(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gateharness")
	cmd := exec.Command("go", "build", "-o", path, "./tests/testdata/gateharness")
	cmd.Dir = findProjectRoot()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build gate harness: %v\n%s", err, out)
	}
	return path
}

type gateReport struct {
	Outcome      string   `json:"outcome"`
	Warnings     []string `json:"warnings"`
	VaultChanges []struct {
		Path   string `json:"path"`
		Change string `json:"change"`
	} `json:"vault_changes"`
}

func gateRun(t *testing.T, env []string, project string, vars ...string) gateReport {
	t.Helper()
	r := fd010Run(t, append(append([]string{}, env...), vars...), project, 2*time.Minute, "skill", "fd-new", "--json", "--timeout", "60s", "--", "gate brief")
	if r.code != 0 {
		t.Fatalf("skill exit %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	var rep gateReport
	if err := json.Unmarshal([]byte(r.stdout), &rep); err != nil {
		t.Fatalf("report: %v\n%s", err, r.stdout)
	}
	return rep
}

func gateLinesOf(ws []string) []string {
	var out []string
	for _, w := range ws {
		if strings.HasPrefix(w, "gate change: ") {
			out = append(out, w)
		}
	}
	return out
}

func containsWarning(ws []string, want string) bool {
	for _, w := range ws {
		if w == want {
			return true
		}
	}
	return false
}

func TestFD012PlanningGateEndToEnd(t *testing.T) {
	home := t.TempDir()
	harness := gateHarness(t)
	fd010CommandProfile(t, home, harness)
	evidence := t.TempDir()
	env := fd010Env(t, home, "GATE_OUT="+evidence)
	project := fd010Project(t, env)

	// An approved FD made with the CLI (outside any planning run).
	cli := fd010Env(t, t.TempDir())
	writeJSONFile(t, filepath.Join(project, "fd-g1.json"), surfaceFD("FD-g1"))
	if r := runBin(t, cli, project, "", "contract", "create", "FD-g1", "--contract", "fd-g1.json", "--rationale", "Gate.", "--actor", "planner", "--actor-kind", "agent"); r.code != 0 {
		t.Fatalf("create: %v", r)
	}
	lr := runBin(t, cli, project, "", "lifecycle", "show", "FD-g1", "--json").result(t)["lifecycle_revision"].(string)
	if r := runBin(t, cli, project, "", "lifecycle", "set", "FD-g1", "--to", "approved", "--expected-revision", lr, "--actor", "coordinator", "--reviewer", "gate1"); r.code != 0 {
		t.Fatalf("approve: %v", r)
	}

	t.Run("a direct lifecycle write is flagged", func(t *testing.T) {
		rep := gateRun(t, env, project, "GATE_MODE=lifecycle", "GATE_FD=FD-g9", "GATE_STATUS=approved")
		lines := gateLinesOf(rep.Warnings)
		if len(lines) != 1 || lines[0] != "gate change: .forgia/fd/FD-g9/lifecycle.json: lifecycle added" || !containsWarning(rep.Warnings, "gate_fields_changed_by_non_review_method") {
			t.Fatalf("warnings: %q", rep.Warnings)
		}
	})
	t.Run("an approved FD updated through authoring contract_update is flagged", func(t *testing.T) {
		rep := gateRun(t, env, project, "GATE_MODE=update", "GATE_FD=FD-g1", "GATE_GOAL=A changed goal.")
		want := []string{
			"gate change: .forgia/fd/FD-g1/FD-g1.json: contract modified",
			"gate change: .forgia/fd/FD-g1/FD-g1.md: contract modified",
		}
		if got := gateLinesOf(rep.Warnings); strings.Join(got, "|") != strings.Join(want, "|") || !containsWarning(rep.Warnings, "gate_fields_changed_by_non_review_method") {
			t.Fatalf("warnings: %q", rep.Warnings)
		}
		// Nothing is hidden: the vault changes are exactly the two contract files.
		var paths []string
		for _, c := range rep.VaultChanges {
			paths = append(paths, c.Path)
		}
		if strings.Join(paths, "|") != ".forgia/fd/FD-g1/FD-g1.json|.forgia/fd/FD-g1/FD-g1.md" {
			t.Fatalf("vault changes: %v", paths)
		}
		tools := fd010Read(t, filepath.Join(evidence, "tools"))
		if len(strings.Fields(tools)) != 20 {
			t.Fatalf("the harness saw %d tools", len(strings.Fields(tools)))
		}
	})
	t.Run("a run that creates a new pair shows no gate lines", func(t *testing.T) {
		contractFile := filepath.Join(t.TempDir(), "new.json")
		writeJSONFile(t, contractFile, surfaceFD("FD-g2"))
		rep := gateRun(t, env, project, "GATE_MODE=create", "GATE_FD=FD-g2", "GATE_CONTRACT="+contractFile)
		if len(gateLinesOf(rep.Warnings)) != 0 || containsWarning(rep.Warnings, "gate_fields_changed_by_non_review_method") {
			t.Fatalf("warnings: %q", rep.Warnings)
		}
		if len(rep.VaultChanges) != 3 {
			t.Fatalf("vault changes: %+v", rep.VaultChanges)
		}
	})
}

// --- (c) exit codes ------------------------------------------------------------

func TestFD012ExitCodeTable(t *testing.T) {
	env := fd010Env(t, t.TempDir())
	project := fd010Project(t, env)
	empty := t.TempDir()
	writeJSONFile(t, filepath.Join(project, "fd.json"), surfaceFD("FD-x1"))
	other := surfaceFD("FD-x1")
	other["goal"] = "Different."
	writeJSONFile(t, filepath.Join(project, "other.json"), other)
	writeFile(t, filepath.Join(project, "broken.json"), "{")
	planner := []string{"--actor", "planner", "--actor-kind", "agent"}
	create := append([]string{"contract", "create", "FD-x1", "--contract", "fd.json", "--rationale", "r"}, planner...)
	if r := runBin(t, env, project, "", create...); r.code != 0 {
		t.Fatalf("seed: %v", r)
	}
	rev := runBin(t, env, project, "", "contract", "show", "FD-x1", "--json").result(t)["contract_revision"].(string)
	lrev := runBin(t, env, project, "", "lifecycle", "show", "FD-x1", "--json").result(t)["lifecycle_revision"].(string)
	zero := strings.Repeat("0", 64)

	cases := []struct {
		name string
		dir  string
		args []string
		want int
	}{
		{"success", project, []string{"contract", "show", "FD-x1"}, 0},
		{"validation ok", project, []string{"contract", "validate", "FD-x1"}, 0},
		{"idempotent create", project, create, 0},
		{"no vault", empty, []string{"contract", "show", "FD-x1"}, 4},
		{"missing flags", project, []string{"contract", "create", "FD-x1"}, 2},
		{"unknown flag", project, []string{"contract", "show", "FD-x1", "--nope"}, 2},
		{"bad reference", project, []string{"contract", "show", "bad"}, 2},
		{"unknown pair", project, []string{"contract", "show", "FD-none"}, 2},
		{"broken input", project, append([]string{"contract", "create", "FD-x2", "--contract", "broken.json", "--rationale", "r"}, planner...), 2},
		{"different input conflicts", project, append([]string{"contract", "create", "FD-x1", "--contract", "other.json", "--rationale", "r"}, planner...), 3},
		{"stale contract revision", project, append([]string{"contract", "update", "FD-x1", "--contract", "other.json", "--expected-revision", zero}, planner...), 3},
		{"stale lifecycle revision", project, []string{"lifecycle", "set", "FD-x1", "--to", "approved", "--expected-revision", zero, "--actor", "boss", "--reviewer", "g"}, 3},
		{"approval by the author", project, []string{"lifecycle", "set", "FD-x1", "--to", "approved", "--expected-revision", lrev, "--actor", "planner", "--reviewer", "g"}, 1},
		{"export before ready", project, []string{"contract", "export", "FD-x1", "SDD-001"}, 1},
		{"update works", project, append([]string{"contract", "update", "FD-x1", "--contract", "other.json", "--expected-revision", rev}, planner...), 0},
		{"validation invalid", project, nil, 1},
		{"review reference outside the project", project, []string{"lifecycle", "set", "FD-x1", "--to", "approved", "--expected-revision", lrev, "--actor", "boss", "--reviewer", "g", "--review-ref", "../outside.md"}, 2},
		{"legacy validate of a missing FD", project, []string{"validate", "FD-none"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if tc.name == "validation invalid" {
				writeFile(t, filepath.Join(project, ".forgia/constitution.md"), "# changed constitution\n")
				args = []string{"contract", "validate", "FD-x1"}
			}
			r := runBin(t, env, tc.dir, "", args...)
			if r.code != tc.want {
				t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", r.code, tc.want, r.stdout, r.stderr)
			}
			if tc.want != 0 && !strings.Contains(r.stderr, "Error:") && tc.name != "validation invalid" {
				t.Fatalf("the failure must be reported once on stderr: %q", r.stderr)
			}
		})
	}
	// --json: the error line goes to stdout, nothing else, exit code unchanged.
	j := runBin(t, env, project, "", "contract", "show", "FD-none", "--json")
	var m map[string]any
	if j.code != 2 || json.Unmarshal([]byte(strings.TrimSpace(j.stdout)), &m) != nil || m["ok"] != false || j.stderr != "" {
		t.Fatalf("json error: %v", j)
	}
}
