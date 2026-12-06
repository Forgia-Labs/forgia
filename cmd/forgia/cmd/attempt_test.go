package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

// recordsRoot is the test command tree of the record commands plus the
// contract commands that build the fixtures.
func recordsRoot() *cobra.Command {
	root := &cobra.Command{Use: "forgia", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newContractCmd(), newLifecycleCmd(), newAttemptCmd(), newSDDCmd())
	return root
}

func attemptGoldenDir() string {
	return filepath.Join(filepath.Dir(goldenDir()), "attempt")
}

// recProject is a project with an approved FD and a ready SDD-001.
type recProject struct {
	*cliProject
	rev string
}

func newRecProject(t *testing.T) *recProject {
	t.Helper()
	p := newCLIProject(t)
	if r := p.createFD("FD-t1"); r.exit != 0 {
		t.Fatalf("createFD: %v", r)
	}
	p.approve("FD-t1")
	p.createSDD("FD-t1", "SDD-001")
	p.ready("FD-t1", "SDD-001")
	rp := &recProject{cliProject: p}
	rp.rev = p.contractRev("FD-t1", "SDD-001")
	return rp
}

func (p *recProject) run(stdin string, args ...string) cliResult {
	p.t.Helper()
	return runWith(recordsRoot(), stdin, args...)
}

func (p *recProject) golden(name, stdin string, args ...string) cliResult {
	p.t.Helper()
	res := p.run(stdin, args...)
	got := fmt.Sprintf("$ forgia %s\nexit: %d\n--- stdout\n%s--- stderr\n%s", strings.Join(args, " "), res.exit, res.stdout, res.stderr)
	path := filepath.Join(attemptGoldenDir(), name+".golden")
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

func (p *recProject) openArgs(attempt string, more ...string) []string {
	return with([]string{"attempt", "open", "FD-t1", "SDD-001", "--attempt", attempt, "--contract-revision", p.rev,
		"--actor", "builder", "--actor-kind", "agent", "--model", "m1"}, more...)
}

func (p *recProject) open(attempt string, more ...string) map[string]any {
	p.t.Helper()
	p.advance(1)
	res := p.run("", p.openArgs(attempt, append(more, "--json")...)...)
	return p.result(res)
}

type obj = map[string]any

func actorObj(name string) obj { return obj{"kind": "agent", "name": name} }

func (p *recProject) reportPayload(attempt, outcome string) obj {
	return obj{
		"attempt": attempt, "contract_revision": p.rev, "actor": actorObj("builder"), "outcome": outcome,
		"code_revision": obj{"vcs": "none", "commit": "", "dirty": false},
		"changes":       []any{obj{"path": "internal/tasks/store.go", "change": "added"}},
		"environment":   obj{"os": "darwin", "arch": "arm64", "toolchains": []any{obj{"name": "go", "version": "1.25.14"}}},
		"tests":         []any{obj{"id": "T-1", "command": "go test ./...", "result": "pass", "evidence": "all green"}},
		"criteria":      []any{obj{"id": "AC-1", "claim": "met", "evidence": "see tests"}},
		"decisions":     []any{}, "missing_evidence": []any{}, "deviations": []any{}, "problems": []any{},
		"escalations": []any{}, "artifacts": []any{},
	}
}

func (p *recProject) reviewPayload(attempt string, round int, verdict, reportSHA string) obj {
	return obj{
		"attempt": attempt, "round": round, "actor": actorObj("reviewer"),
		"reviewed": obj{"contract_revision": p.rev, "code_revision": obj{"vcs": "none", "commit": "", "dirty": false}, "report_sha256": reportSHA},
		"verdict":  verdict, "criteria": []any{obj{"id": "AC-1", "verdict": "met", "evidence": "checked"}},
		"tests_rerun": []any{}, "findings": []any{},
		"independence": obj{"statement": "I did not write the change."},
	}
}

func decisionPayload(attempt, decision, reason string, rounds int) obj {
	return obj{"attempt": attempt, "decision": decision, "actor": actorObj("lead"), "human_approval": false, "reason": reason, "reviewed_rounds": rounds}
}

func finalizePayload(attempt, decisionSHA, rev, worked string) obj {
	return obj{"attempt": attempt, "decision_sha256": decisionSHA, "contract_revision": rev, "actor": actorObj("lead"),
		"retrospective": obj{"worked": worked, "didnt_work": "", "suggestions": ""}}
}

func (p *recProject) send(stdin obj, args ...string) cliResult {
	p.t.Helper()
	p.advance(1)
	return p.run(string(mustMarshal(stdin)), args...)
}

// flow drives a-1 to an accepted decision and returns the record digests.
type recFlow struct{ report, review, decision string }

func (p *recProject) acceptFlow(attempt string, more ...string) recFlow {
	p.t.Helper()
	p.open(attempt, more...)
	var f recFlow
	r := p.result(p.send(p.reportPayload(attempt, "delivered"), "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	f.report = r["record_sha256"].(string)
	r = p.result(p.send(p.reviewPayload(attempt, 1, "accept", f.report), "attempt", "review", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	f.review = r["record_sha256"].(string)
	r = p.result(p.send(decisionPayload(attempt, "accepted", "", 1), "attempt", "decide", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	f.decision = r["record_sha256"].(string)
	return f
}

func TestAttemptWriteGoldens(t *testing.T) {
	p := newRecProject(t)
	p.advance(1)
	if r := p.golden("open-text", "", p.openArgs("a-1")...); r.exit != 0 {
		t.Fatalf("%v", r)
	}
	p.golden("open-repeat-json", "", p.openArgs("a-1", "--json")...)
	p.golden("open-missing-attempt", "", "attempt", "open", "FD-t1", "SDD-001", "--contract-revision", p.rev, "--actor", "b")
	p.golden("open-missing-revision", "", "attempt", "open", "FD-t1", "SDD-001", "--attempt", "a-2", "--actor", "b")
	p.golden("open-missing-actor", "", "attempt", "open", "FD-t1", "SDD-001", "--attempt", "a-2", "--contract-revision", p.rev)
	p.golden("open-bad-actor-kind", "", "attempt", "open", "FD-t1", "SDD-001", "--attempt", "a-2", "--contract-revision", p.rev, "--actor", "b", "--actor-kind", "robot", "--json")
	p.golden("open-undecided-json", "", p.openArgs("a-2", "--supersedes", "a-1", "--json")...)
	p.golden("open-undecided-text", "", p.openArgs("a-2", "--supersedes", "a-1")...)
	p.golden("open-bad-id-json", "", p.openArgs("A!", "--json")...)

	rep := p.reportPayload("a-1", "delivered")
	body := string(mustMarshal(rep))
	p.advance(1)
	if r := p.golden("report-stdin-json", body, "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"); r.exit != 0 {
		t.Fatalf("%v", r)
	}
	p.golden("report-repeat-text", body, "attempt", "report", "FD-t1", "SDD-001", "--payload", "-")
	other := p.reportPayload("a-1", "failed")
	p.golden("report-conflict-json", string(mustMarshal(other)), "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json")
	p.golden("report-conflict-text", string(mustMarshal(other)), "attempt", "report", "FD-t1", "SDD-001", "--payload", "-")
	p.golden("report-no-payload-flag", "", "attempt", "report", "FD-t1", "SDD-001")
	p.golden("report-not-json", "{nope", "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json")
	p.golden("report-array", "[1]", "attempt", "report", "FD-t1", "SDD-001", "--payload", "-")
	p.golden("report-duplicate-key", `{"attempt":"a-1","attempt":"a-1"}`, "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json")
	bad := p.reportPayload("a-1", "delivered")
	bad["outcome"] = "done"
	p.golden("report-schema-invalid-json", string(mustMarshal(bad)), "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json")
	p.write("missing-payload.txt", "")
	p.golden("report-file-missing", "", "attempt", "report", "FD-t1", "SDD-001", "--payload", "nope.json")

	rr := p.result(p.run("", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json"))
	var reportSHA string
	for _, r := range rr["records"].([]any) {
		if m := r.(map[string]any); m["file"] == "executor-report.json" {
			reportSHA = m["sha256"].(string)
		}
	}
	same := p.reviewPayload("a-1", 1, "accept", reportSHA)
	same["actor"] = actorObj("builder")
	p.golden("review-not-independent-json", string(mustMarshal(same)), "attempt", "review", "FD-t1", "SDD-001", "--payload", "-", "--json")
	p.golden("review-not-independent-text", string(mustMarshal(same)), "attempt", "review", "FD-t1", "SDD-001", "--payload", "-")
	p.advance(1)
	p.golden("review-json", string(mustMarshal(p.reviewPayload("a-1", 1, "accept", reportSHA))), "attempt", "review", "FD-t1", "SDD-001", "--payload", "-", "--json")
	p.golden("decide-reviews-changed", string(mustMarshal(decisionPayload("a-1", "accepted", "", 0))), "attempt", "decide", "FD-t1", "SDD-001", "--payload", "-")
	p.advance(1)
	p.golden("decide-json", string(mustMarshal(decisionPayload("a-1", "accepted", "", 1))), "attempt", "decide", "FD-t1", "SDD-001", "--payload", "-", "--json")
	p.golden("open-already-accepted", "", p.openArgs("a-2", "--supersedes", "a-1")...)
}

func TestAttemptReadGoldensAndFinalize(t *testing.T) {
	p := newRecProject(t)
	f := p.acceptFlow("a-1")
	p.golden("show-text", "", "attempt", "show", "FD-t1", "SDD-001", "a-1")
	p.golden("show-json", "", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json")
	p.golden("show-missing", "", "attempt", "show", "FD-t1", "SDD-001", "zz", "--json")
	p.golden("show-part-invalid", "", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--part", "everything")
	// --part prints stored bytes: with --json it is a usage error, not ignored
	if r := p.golden("show-part-json", "", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--part", "report", "--json"); r.exit != 2 {
		t.Fatalf("--part with --json: exit %d, want 2", r.exit)
	}
	p.golden("list-text", "", "attempt", "list", "FD-t1", "SDD-001")
	p.golden("list-json", "", "attempt", "list", "FD-t1", "SDD-001", "--json")
	p.golden("render-text", "", "attempt", "render", "FD-t1", "SDD-001")
	p.golden("render-json", "", "attempt", "render", "FD-t1", "SDD-001", "--json")
	p.golden("repair-text", "", "attempt", "repair", "FD-t1", "SDD-001")
	p.golden("repair-json", "", "attempt", "repair", "FD-t1", "SDD-001", "--json")

	// --part prints the exact stored bytes
	dir := filepath.Join(p.dir, ".forgia/fd/FD-t1/sdd/SDD-001/attempts/a-1")
	for part, file := range map[string]string{"attempt": "attempt.json", "report": "executor-report.json", "review-01": "review-01.json", "decision": "decision.json", "bundle": "bundle.json"} {
		want, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		got := p.run("", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--part", part)
		if got.exit != 0 || got.stdout != string(want) {
			t.Fatalf("--part %s is not byte-equal (exit %d)", part, got.exit)
		}
	}

	// finalize
	empty := finalizePayload("a-1", f.decision, p.rev, "   ")
	p.golden("finalize-empty-json", string(mustMarshal(empty)), "sdd", "finalize", "FD-t1", "SDD-001", "--payload", "-", "--json")
	wrong := finalizePayload("a-1", strings.Repeat("0", 64), p.rev, "tests first")
	p.golden("finalize-hash-mismatch-text", string(mustMarshal(wrong)), "sdd", "finalize", "FD-t1", "SDD-001", "--payload", "-")
	good := finalizePayload("a-1", f.decision, p.rev, "tests first")
	p.advance(1)
	if r := p.golden("finalize-json", string(mustMarshal(good)), "sdd", "finalize", "FD-t1", "SDD-001", "--payload", "-", "--json"); r.exit != 0 {
		t.Fatalf("%v", r)
	}
	p.golden("finalize-repeat-text", string(mustMarshal(good)), "sdd", "finalize", "FD-t1", "SDD-001", "--payload", "-")
	p.golden("list-finalized-json", "", "attempt", "list", "FD-t1", "SDD-001", "--json")
	if wl, err := os.ReadFile(filepath.Join(p.dir, ".forgia/fd/FD-t1/sdd/SDD-001/WORKLOG.md")); err != nil || !strings.Contains(string(wl), "### Retrospective") {
		t.Fatalf("WORKLOG.md: %v", err)
	}
}

// Exit codes: 0 success, 1 precondition or unverified, 2 usage or invalid
// input, 3 conflict, 4 policy; each matches the MCP code of the same failure.
func TestAttemptExitCodes(t *testing.T) {
	p := newRecProject(t)
	p.open("a-1")
	rep := p.reportPayload("a-1", "delivered")
	secret := p.reportPayload("a-1", "delivered")
	secret["problems"] = []any{"key " + "sk-" + "abcdefghijklmnopqrstuvwx" + " leaked"}
	differing := p.reportPayload("a-1", "failed")
	p.advance(1)
	cases := []struct {
		name  string
		stdin string
		args  []string
		exit  int
		code  string
	}{
		{"policy denied", string(mustMarshal(secret)), []string{"attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"}, 4, "policy_denied"},
		{"report ok", string(mustMarshal(rep)), []string{"attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"}, 0, ""},
		{"report repeat", string(mustMarshal(rep)), []string{"attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"}, 0, ""},
		{"conflict", string(mustMarshal(differing)), []string{"attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"}, 3, "conflict"},
		{"precondition", "", p.openArgs("a-2", "--supersedes", "a-1", "--json"), 1, "precondition_failed"},
		{"invalid input", "{x", []string{"attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"}, 2, "invalid_input"},
		{"usage flag", "", []string{"attempt", "report", "FD-t1", "SDD-001", "--json"}, 2, "invalid_input"},
		{"unknown flag", "", []string{"attempt", "list", "FD-t1", "SDD-001", "--json", "--nope"}, 2, "invalid_input"},
		{"wrong arg count", "", []string{"attempt", "list", "FD-t1", "--json"}, 2, "invalid_input"},
		{"unknown attempt", "", []string{"attempt", "show", "FD-t1", "SDD-001", "zz", "--json"}, 2, "invalid_input"},
		{"stale revision conflict", "", with([]string{"attempt", "open", "FD-t1", "SDD-001", "--attempt", "a-9", "--contract-revision", strings.Repeat("0", 64), "--actor", "b", "--json"}), 1, "precondition_failed"},
		{"not initialized", "", nil, 4, "vault_not_initialized"},
	}
	for _, tc := range cases {
		if tc.args == nil {
			continue
		}
		res := p.run(tc.stdin, tc.args...)
		if res.exit != tc.exit {
			t.Errorf("%s: exit %d, want %d: %s %s", tc.name, res.exit, tc.exit, res.stdout, res.stderr)
			continue
		}
		if tc.code != "" {
			e := p.json(res)["error"].(map[string]any)
			if e["code"] != tc.code {
				t.Errorf("%s: code %v, want %s", tc.name, e["code"], tc.code)
			}
		}
	}
	// the same failure through MCP carries the same code (conflict; the policy
	// case was run through the CLI before the report existed)
	prov := mcp.NewVaultProvider(mustStore(t, p.dir), mcp.ModeOrdinary, nil)
	for name, want := range map[string]string{"conflict": "conflict"} {
		payload := differing
		if name == "policy" {
			payload = secret
		}
		res, err := prov.Call(context.Background(), "attempt_report", map[string]any{"fd": "FD-t1", "sdd": "SDD-001", "payload": map[string]any(payload)})
		if err != nil {
			t.Fatal(err)
		}
		text := res.(map[string]any)["content"].([]map[string]any)[0]["text"].(string)
		var m map[string]any
		_ = json.Unmarshal([]byte(text), &m)
		if m["error"].(map[string]any)["code"] != want {
			t.Errorf("mcp %s: %v", name, m)
		}
	}
	// not initialized project: a fresh temp dir
	t.Chdir(t.TempDir())
	if r := runWith(recordsRoot(), "", "attempt", "list", "FD-t1", "SDD-001", "--json"); r.exit != 4 {
		t.Errorf("uninitialized: exit %d %s", r.exit, r.stdout)
	}
}

// TestAttemptOpenAfterContractUpdateIsApprovalStale pins the exact blocker of
// the refused open after an SDD contract update.
func TestAttemptOpenAfterContractUpdateIsApprovalStale(t *testing.T) {
	p := newRecProject(t)
	p.advance(1)
	doc := sddDoc("FD-t1", "SDD-001")
	doc["goal"] = "Changed after ready."
	p.writeJSON("sdd-changed.json", doc)
	if r := p.run("", with([]string{"contract", "update", "FD-t1", "SDD-001", "--contract", "sdd-changed.json", "--expected-revision", p.rev}, planner...)...); r.exit != 0 {
		t.Fatalf("update: %v", r)
	}
	p.rev = p.contractRev("FD-t1", "SDD-001")
	res := p.run("", p.openArgs("a-1", "--json")...)
	if res.exit != 1 {
		t.Fatalf("open: exit %d %s", res.exit, res.stdout)
	}
	e := p.json(res)["error"].(map[string]any)
	var rules []string
	for _, d := range e["details"].([]any) {
		rules = append(rules, d.(map[string]any)["rule"].(string))
	}
	if e["code"] != "precondition_failed" || len(rules) != 1 || rules[0] != "approval_stale" {
		t.Fatalf("code %v rules %v, want precondition_failed [approval_stale]", e["code"], rules)
	}
}

func mustStore(t *testing.T, dir string) *vault.Store {
	t.Helper()
	s, err := vault.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func keySet(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The --json result of every command has the key set of the MCP result of the
// same fixture.
func TestAttemptJSONParityWithMCP(t *testing.T) {
	p := newRecProject(t)
	prov := mcp.NewVaultProvider(mustStore(t, p.dir), mcp.ModeOrdinary, nil)
	call := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		res, err := prov.Call(context.Background(), tool, args)
		if err != nil {
			t.Fatal(err)
		}
		env := res.(map[string]any)
		if env["isError"] == true {
			t.Fatalf("%s: %v", tool, env)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(env["content"].([]map[string]any)[0]["text"].(string)), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	eq := func(name string, a, b map[string]any) {
		t.Helper()
		if strings.Join(keySet(a), ",") != strings.Join(keySet(b), ",") {
			t.Errorf("%s: CLI keys %v, MCP keys %v", name, keySet(a), keySet(b))
		}
	}
	cliOpen := p.open("a-1")
	mcpOpenTwin := call("attempt_open", map[string]any{"fd": "FD-t1", "sdd": "SDD-001", "attempt_id": "a-1", "contract_revision": p.rev,
		"actor": map[string]any{"kind": "agent", "name": "builder", "model": "m1"}})
	eq("attempt_open", cliOpen, mcpOpenTwin)
	if mcpOpenTwin["written"] != false {
		t.Errorf("the MCP repeat of the CLI open must be an identical repeat: %v", mcpOpenTwin["written"])
	}
	cliReport := p.result(p.send(p.reportPayload("a-1", "delivered"), "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	mcpReport := call("attempt_report", map[string]any{"fd": "FD-t1", "sdd": "SDD-001", "payload": map[string]any(p.reportPayload("a-1", "delivered"))})
	eq("attempt_report", cliReport, mcpReport)
	if mcpReport["record_sha256"] != cliReport["record_sha256"] {
		t.Error("the same payload must be the same stored record")
	}
	eq("attempt_get", p.result(p.run("", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json")),
		call("attempt_get", map[string]any{"fd": "FD-t1", "sdd": "SDD-001", "attempt_id": "a-1"}))
	cliList := p.result(p.run("", "attempt", "list", "FD-t1", "SDD-001", "--json"))
	eq("attempt_list", cliList, call("attempt_list", map[string]any{"fd": "FD-t1", "sdd": "SDD-001"}))
	for _, k := range []string{"verified", "issues", "attempts", "incomplete", "view_stale"} {
		if _, ok := cliList[k]; !ok {
			t.Errorf("attempt list lacks %s", k)
		}
	}
}

// A tampered consumed copy makes show and list exit 1.
func TestAttemptShowTamperedExitsOne(t *testing.T) {
	p := newRecProject(t)
	p.open("a-1")
	bundle := filepath.Join(p.dir, ".forgia/fd/FD-t1/sdd/SDD-001/attempts/a-1/bundle.json")
	b, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundle, append(b, ' '), 0o644); err != nil {
		t.Fatal(err)
	}
	p.golden("show-tampered-text", "", "attempt", "show", "FD-t1", "SDD-001", "a-1")
	r := p.golden("show-tampered-json", "", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json")
	if r.exit != 1 || p.json(r)["ok"] != false || p.json(r)["result"] == nil {
		t.Fatalf("%v", r)
	}
	if l := p.run("", "attempt", "list", "FD-t1", "SDD-001", "--json"); l.exit != 1 {
		t.Fatalf("list exit %d", l.exit)
	}
}

// A repair of an incomplete directory leaves a no-op second run.
func TestAttemptRepairCLI(t *testing.T) {
	p := newRecProject(t)
	dir := filepath.Join(p.dir, ".forgia/fd/FD-t1/sdd/SDD-001/attempts/a-1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	first := p.result(p.run("", "attempt", "repair", "FD-t1", "SDD-001", "--json"))
	if len(first["removed"].([]any)) != 1 {
		t.Fatalf("%v", first)
	}
	second := p.result(p.run("", "attempt", "repair", "FD-t1", "SDD-001", "--json"))
	if len(second["removed"].([]any)) != 0 {
		t.Fatalf("second run must be a no-op: %v", second)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("the empty directory must be removed")
	}
}

// AC-7: human_approval is only ever a recorded claim, never an attribution.
func TestHumanApprovalIsOnlyAClaim(t *testing.T) {
	p := newRecProject(t)
	p.open("a-1")
	rep := p.reportPayload("a-1", "delivered")
	res := p.result(p.send(rep, "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	rsha := res["record_sha256"].(string)
	p.result(p.send(p.reviewPayload("a-1", 1, "accept", rsha), "attempt", "review", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	dec := decisionPayload("a-1", "accepted", "", 1)
	dec["human_approval"] = true
	var all []string
	r := p.send(dec, "attempt", "decide", "FD-t1", "SDD-001", "--payload", "-", "--json")
	all = append(all, r.stdout)
	rec := p.json(r)["result"].(map[string]any)["record"].(map[string]any)
	if rec["attestation"] != "recorded-claim" {
		t.Errorf("attestation: %v", rec["attestation"])
	}
	all = append(all, p.run("", "attempt", "show", "FD-t1", "SDD-001", "a-1").stdout)
	all = append(all, p.run("", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json").stdout)
	all = append(all, p.run("", "attempt", "list", "FD-t1", "SDD-001", "--json").stdout)
	wl, _ := os.ReadFile(filepath.Join(p.dir, ".forgia/fd/FD-t1/sdd/SDD-001/WORKLOG.md"))
	all = append(all, string(wl))
	for _, out := range all {
		low := strings.ToLower(out)
		for _, banned := range []string{"verified human", "signed by", "human_approval\":\"verified", "signature", "approved by human"} {
			if strings.Contains(low, banned) {
				t.Errorf("output attributes human approval (%q): %s", banned, out)
			}
		}
	}
	if !strings.Contains(strings.Join(all, ""), "recorded-claim") {
		t.Error("the claim must be labelled")
	}
}

func TestRecordCommandsAreRegisteredAndPlanningCannotCallRecordTools(t *testing.T) {
	names := map[string]bool{}
	for _, c := range rootCmd.Commands() {
		names[c.Name()] = true
	}
	if !names["attempt"] || !names["sdd"] {
		t.Fatalf("commands: %v", names)
	}
	var sddSubs []string
	for _, c := range rootCmd.Commands() {
		if c.Name() == "sdd" {
			for _, s := range c.Commands() {
				sddSubs = append(sddSubs, s.Name())
			}
		}
	}
	if strings.Join(sddSubs, ",") != "finalize" {
		t.Fatalf("sdd group: %v", sddSubs)
	}
	ord := mcp.NewVaultProvider(nil, mcp.ModeOrdinary, nil)
	auth := authoringToolNames()
	for _, d := range ord.Tools() {
		wire := mcp.ToolName(d.Namespace, d.Name)
		switch d.Name {
		case "attempt_open", "attempt_report", "attempt_review", "attempt_decide", "sdd_finalize", "attempt_get", "attempt_list":
			for _, a := range auth {
				if a == wire {
					t.Errorf("planning run could call %s", wire)
				}
			}
		}
	}
}
