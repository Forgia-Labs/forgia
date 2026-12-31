package e2e

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var updateRecordsGolden = flag.Bool("update-records", false, "rewrite the FD-012 records goldens")

// FD-012 records end to end (SDD-004 checkpoint C): the built binary only, an
// isolated environment with sentinel executables on PATH, CLI and MCP mixed.
// No model, network or tracker is involved.

func recFD(id string) map[string]any {
	fd := surfaceFD(id)
	fd["planned_sdds"] = []any{map[string]any{"id": "SDD-001", "title": "Thing"}, map[string]any{"id": "SDD-002", "title": "Other"}}
	return fd
}

type recEnv struct {
	t       *testing.T
	env     []string
	project string
	marker  string
}

func (r *recEnv) cli(stdin string, args ...string) surfaceRun {
	r.t.Helper()
	return runBin(r.t, r.env, r.project, stdin, args...)
}

func (r *recEnv) cliOK(stdin string, args ...string) map[string]any {
	r.t.Helper()
	res := r.cli(stdin, args...)
	if res.code != 0 {
		r.t.Fatalf("forgia %v: exit %d\n%s\n%s", args, res.code, res.stdout, res.stderr)
	}
	return res.result(r.t)
}

// cliErr runs a command that must fail and returns its error body.
func (r *recEnv) cliErr(code int, stdin string, args ...string) map[string]any {
	r.t.Helper()
	res := r.cli(stdin, args...)
	if res.code != code {
		r.t.Fatalf("forgia %v: exit %d, want %d\n%s\n%s", args, res.code, code, res.stdout, res.stderr)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(res.stdout)), &m); err != nil || m["ok"] != false {
		r.t.Fatalf("not an error line: %q", res.stdout)
	}
	return m["error"].(map[string]any)
}

func ruleIDsOf(errBody map[string]any) []string {
	var out []string
	ds, _ := errBody["details"].([]any)
	for _, d := range ds {
		out = append(out, d.(map[string]any)["rule"].(string))
	}
	return out
}

func hasRuleID(errBody map[string]any, rule string) bool {
	for _, r := range ruleIDsOf(errBody) {
		if r == rule {
			return true
		}
	}
	return false
}

func jsonArg(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var recActor = map[string]any{"kind": "agent", "name": "builder", "model": "m1", "harness": "h1", "session": "s1"}

func recReport(attempt, rev, outcome string, escalate bool) map[string]any {
	esc := []any{}
	if escalate {
		esc = []any{map[string]any{"when": "the contract forbids a file the change needs", "route": "designer", "status": "raised"}}
	}
	criteria := []any{map[string]any{"id": "AC-1", "claim": "met", "evidence": "see tests"}}
	if outcome != "delivered" {
		criteria = []any{map[string]any{"id": "AC-1", "claim": "not-met", "evidence": "blocked by the contract"}}
	}
	return map[string]any{
		"attempt": attempt, "contract_revision": rev, "actor": recActor, "outcome": outcome,
		"code_revision":    map[string]any{"vcs": "none", "commit": "", "dirty": false},
		"changes":          []any{map[string]any{"path": "internal/surface/thing.go", "change": "added"}},
		"environment":      map[string]any{"os": "darwin", "arch": "arm64", "toolchains": []any{map[string]any{"name": "go", "version": "1.25.14"}}},
		"tests":            []any{map[string]any{"id": "T-1", "command": "go test ./internal/surface/...", "result": "pass", "evidence": "all green"}},
		"criteria":         criteria,
		"decisions":        []any{map[string]any{"what": "stored tasks in a map", "why": "simple"}},
		"missing_evidence": []any{}, "deviations": []any{}, "problems": []any{},
		"escalations": esc, "artifacts": []any{},
	}
}

func recReview(attempt, rev string, round int, verdict, reportSHA string) map[string]any {
	return map[string]any{
		"attempt": attempt, "round": round, "actor": map[string]any{"kind": "agent", "name": "reviewer"},
		"reviewed": map[string]any{"contract_revision": rev, "code_revision": map[string]any{"vcs": "none", "commit": "", "dirty": false}, "report_sha256": reportSHA},
		"verdict":  verdict, "criteria": []any{map[string]any{"id": "AC-1", "verdict": "met", "evidence": "checked"}},
		"tests_rerun": []any{}, "findings": []any{map[string]any{"severity": "note", "text": "looks fine"}},
		"independence": map[string]any{"statement": "I did not write or run the change."},
	}
}

func recDecision(attempt, decision, reason string, rounds int) map[string]any {
	return map[string]any{"attempt": attempt, "decision": decision, "actor": map[string]any{"kind": "human", "name": "lead"},
		"human_approval": false, "reason": reason, "reviewed_rounds": rounds}
}

var (
	reHex  = regexp.MustCompile(`[0-9a-f]{64}`)
	reTime = regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z`)
)

// normalizeView replaces the digests and times of a generated view.
func normalizeView(s string) string {
	return reTime.ReplaceAllString(reHex.ReplaceAllString(s, "<sha256>"), "<time>")
}

func goldenCompare(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "fd012-records", name)
	if *updateRecordsGolden {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden %s: %v (run with -update-records)", name, err)
	}
	if string(want) != got {
		t.Fatalf("golden %s differs\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func keysOf(m map[string]any) string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return strings.Join(ks, ",")
}

func TestFD012RecordsEndToEnd(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	r := &recEnv{t: t, env: env, project: project, marker: marker}

	// Planner (authoring server): init, FD with two planned SDDs, both SDDs.
	c := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Records", "document_language": "en"})
	c.mustTool("forgia_vault_contract_create", map[string]any{"kind": "fd", "id": "FD-rec", "contract": recFD("FD-rec"), "rationale": "Records.", "actor": surfaceActor})
	lr := c.mustTool("forgia_vault_lifecycle_get", map[string]any{"kind": "fd", "id": "FD-rec"})["lifecycle_revision"].(string)
	if res := r.cli("", "lifecycle", "set", "FD-rec", "--to", "approved", "--expected-revision", lr, "--actor", "coordinator", "--reviewer", "gate1", "--reviewer-kind", "agent", "--json"); res.code != 0 {
		t.Fatalf("approve: %v", res)
	}
	for _, id := range []string{"SDD-001", "SDD-002"} {
		c.mustTool("forgia_vault_contract_create", map[string]any{"kind": "sdd", "fd": "FD-rec", "id": id, "contract": surfaceSDD("FD-rec", id), "rationale": "SDD.", "actor": surfaceActor})
	}
	c.close()

	setReady := func(sdd string) {
		t.Helper()
		lrev := r.cliOK("", "lifecycle", "show", "FD-rec", sdd, "--json")["lifecycle_revision"].(string)
		r.cliOK("", "lifecycle", "set", "FD-rec", sdd, "--to", "ready", "--expected-revision", lrev, "--actor", "planner", "--actor-kind", "agent", "--json")
	}
	setReady("SDD-001")
	setReady("SDD-002")

	// The coordinator MCP server (ordinary mode, --role coordinator).
	ord := startAuthoring(t, env, project, "--role", "coordinator")
	ord.rpc("initialize", nil)
	contractRev := func(sdd string) string {
		return ord.mustTool("forgia_vault_contract_get", map[string]any{"kind": "sdd", "fd": "FD-rec", "id": sdd})["contract_revision"].(string)
	}
	updateSDD := func(sdd, goal string) {
		t.Helper()
		cur := ord.mustTool("forgia_vault_contract_get", map[string]any{"kind": "sdd", "fd": "FD-rec", "id": sdd})
		doc := surfaceSDD("FD-rec", sdd)
		doc["goal"] = goal
		ord.mustTool("forgia_vault_contract_update", map[string]any{"kind": "sdd", "fd": "FD-rec", "id": sdd, "contract": doc,
			"expected_revision": cur["contract_revision"], "actor": surfaceActor})
	}
	open := func(attempt, rev, supersedes string) surfaceRun {
		args := []string{"attempt", "open", "FD-rec", "SDD-001", "--attempt", attempt, "--contract-revision", rev, "--actor", "builder", "--actor-kind", "agent",
			"--model", "m1", "--harness", "h1", "--session", "s1", "--json"}
		if supersedes != "" {
			args = append(args, "--supersedes", supersedes)
		}
		return r.cli("", args...)
	}
	send := func(group, verb string, payload map[string]any) map[string]any {
		t.Helper()
		return r.cliOK(jsonArg(t, payload), group, verb, "FD-rec", "SDD-001", "--payload", "-", "--json")
	}

	// a-1 through the MCP server; the CLI reports failed with a designer escalation.
	rev1 := contractRev("SDD-001")
	op := ord.mustTool("forgia_vault_attempt_open", map[string]any{"fd": "FD-rec", "sdd": "SDD-001", "attempt_id": "a-1", "contract_revision": rev1, "actor": recActor})
	if op["written"] != true || op["sequence"] != float64(1) {
		t.Fatalf("open a-1: %v", op)
	}
	rep1 := send("attempt", "report", recReport("a-1", rev1, "failed", true))
	if rep1["written"] != true {
		t.Fatalf("report: %v", rep1)
	}
	send("attempt", "decide", recDecision("a-1", "rejected", "the contract forbids a needed file", 0))

	// The designer fixes the contract; open is refused until the SDD is ready again.
	updateSDD("SDD-001", "Build the thing, with the missing permission.")
	rev2 := contractRev("SDD-001")
	eb := r.cliErr(1, "", "attempt", "open", "FD-rec", "SDD-001", "--attempt", "a-2", "--contract-revision", rev2, "--actor", "builder", "--supersedes", "a-1", "--json")
	// FD-012 bound approvals: the effective status of an updated ready SDD is
	// planned with approval_stale, so that is the only blocker.
	if got := ruleIDsOf(eb); len(got) != 1 || got[0] != "approval_stale" {
		t.Fatalf("a-2 before ready must be refused with exactly [approval_stale]: %v", got)
	}
	setReady("SDD-001")
	if res := open("a-2", rev2, "a-1"); res.code != 0 {
		t.Fatalf("open a-2: %v", res)
	}
	rep2 := send("attempt", "report", recReport("a-2", rev2, "delivered", false))
	send("attempt", "review", recReview("a-2", rev2, 1, "accept", rep2["record_sha256"].(string)))
	dec2 := send("attempt", "decide", recDecision("a-2", "accepted", "", 1))

	// A further contract update: finalize is refused with contract_changed.
	updateSDD("SDD-001", "Build the thing, revised again.")
	rev3 := contractRev("SDD-001")
	fin := func(attempt, decisionSHA, rev string) map[string]any {
		return map[string]any{"attempt": attempt, "decision_sha256": decisionSHA, "contract_revision": rev, "actor": map[string]any{"kind": "human", "name": "lead"},
			"retrospective": map[string]any{"worked": "the loop held", "didnt_work": "the first contract", "suggestions": "plan permissions earlier"}}
	}
	ef := r.cliErr(1, jsonArg(t, fin("a-2", dec2["record_sha256"].(string), rev2)), "sdd", "finalize", "FD-rec", "SDD-001", "--payload", "-", "--json")
	if !hasRuleID(ef, "contract_changed") {
		t.Fatalf("finalize after a contract change: %v", ef)
	}
	setReady("SDD-001")
	if res := open("a-3", rev3, "a-2"); res.code != 0 {
		t.Fatalf("open a-3: %v", res)
	}
	rep3 := send("attempt", "report", recReport("a-3", rev3, "delivered", false))
	send("attempt", "review", recReview("a-3", rev3, 1, "accept", rep3["record_sha256"].(string)))
	dec3 := send("attempt", "decide", recDecision("a-3", "accepted", "", 1))
	fr := send("sdd", "finalize", fin("a-3", dec3["record_sha256"].(string), rev3))
	if fr["written"] != true || fr["file"] != "finalization.json" {
		t.Fatalf("finalize: %v", fr)
	}
	// an identical finalize repeat is not an error
	if again := send("sdd", "finalize", fin("a-3", dec3["record_sha256"].(string), rev3)); again["written"] != false {
		t.Fatalf("finalize repeat: %v", again)
	}

	// FD closed once the second SDD is cancelled (finalized or cancelled count).
	slr := r.cliOK("", "lifecycle", "show", "FD-rec", "SDD-002", "--json")["lifecycle_revision"].(string)
	r.cliOK("", "lifecycle", "set", "FD-rec", "SDD-002", "--to", "cancelled", "--expected-revision", slr, "--actor", "planner", "--actor-kind", "agent", "--reason", "folded into SDD-001", "--json")
	flr := r.cliOK("", "lifecycle", "show", "FD-rec", "--json")
	if st := flr["status"].(map[string]any)["value"]; st != "complete" {
		t.Fatalf("FD status %v", st)
	}
	r.cliOK("", "lifecycle", "set", "FD-rec", "--to", "closed", "--expected-revision", flr["lifecycle_revision"].(string), "--actor", "coordinator", "--json")

	// WORKLOG.md golden (digests and times normalized).
	wl, err := os.ReadFile(filepath.Join(project, ".forgia/fd/FD-rec/sdd/SDD-001/WORKLOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	goldenCompare(t, "WORKLOG.golden", normalizeView(string(wl)))

	// attempt list from a new process: everything verified; key set equal to the MCP tool.
	list := r.cliOK("", "attempt", "list", "FD-rec", "SDD-001", "--json")
	if list["verified"] != true || len(list["attempts"].([]any)) != 3 || list["finalization"] == nil || list["view_stale"] != false {
		t.Fatalf("list: %v", list)
	}
	viaMCP := ord.mustTool("forgia_vault_attempt_list", map[string]any{"fd": "FD-rec", "sdd": "SDD-001"})
	if keysOf(list) != keysOf(viaMCP) {
		t.Fatalf("attempt_list keys: CLI %s, MCP %s", keysOf(list), keysOf(viaMCP))
	}
	if keysOf(list) != "attempts,fd,finalization,incomplete,issues,sdd,verified,view_stale" {
		t.Fatalf("attempt_list key set: %s", keysOf(list))
	}
	got := r.cliOK("", "attempt", "show", "FD-rec", "SDD-001", "a-2", "--json")
	viaGet := ord.mustTool("forgia_vault_attempt_get", map[string]any{"fd": "FD-rec", "sdd": "SDD-001", "attempt_id": "a-2"})
	if keysOf(got) != keysOf(viaGet) || got["state"] != "accepted" {
		t.Fatalf("attempt_get: %v vs %v", keysOf(got), keysOf(viaGet))
	}
	ord.close()

	// A tampered consumed copy makes show exit 1.
	copyPath := filepath.Join(project, ".forgia/fd/FD-rec/sdd/SDD-001/attempts/a-1/contract/SDD-001.md")
	orig, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, append(orig, []byte("tampered\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := r.cli("", "attempt", "show", "FD-rec", "SDD-001", "a-1", "--json"); res.code != 1 {
		t.Fatalf("tampered show: exit %d %s", res.code, res.stdout)
	}
	if res := r.cli("", "attempt", "list", "FD-rec", "SDD-001"); res.code != 1 {
		t.Fatalf("tampered list: exit %d", res.code)
	}
	if err := os.WriteFile(copyPath, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := r.cli("", "attempt", "show", "FD-rec", "SDD-001", "a-1", "--json"); res.code != 0 {
		t.Fatalf("restored show: exit %d", res.code)
	}
	assertNoSentinelCalls(t, marker)
}

// Roles: the executor server serves only the read tools and attempt_report.
func TestFD012RecordsRoleServers(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	c := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Roles", "document_language": "en"})
	c.close()
	for role, want := range map[string]struct{ has, lacks []string }{
		"executor":    {[]string{"forgia_vault_attempt_report", "forgia_vault_attempt_get", "forgia_vault_contract_export"}, []string{"forgia_vault_attempt_decide", "forgia_vault_attempt_review", "forgia_vault_attempt_steering_recheck", "forgia_vault_attempt_open", "forgia_vault_lifecycle_set"}},
		"reviewer":    {[]string{"forgia_vault_attempt_review", "forgia_vault_attempt_steering_recheck", "forgia_vault_attempt_list"}, []string{"forgia_vault_attempt_report", "forgia_vault_contract_export", "forgia_vault_sdd_finalize"}},
		"coordinator": {[]string{"forgia_vault_attempt_open", "forgia_vault_attempt_decide", "forgia_vault_attempt_steering_recheck", "forgia_vault_sdd_finalize", "forgia_vault_lifecycle_set"}, nil},
	} {
		s := startAuthoring(t, env, project, "--role", role)
		s.rpc("initialize", nil)
		names := toolNames(t, s)
		set := map[string]bool{}
		for _, n := range names {
			set[n] = true
		}
		for _, n := range want.has {
			if !set[n] {
				t.Errorf("%s lacks %s", role, n)
			}
		}
		for _, n := range want.lacks {
			if set[n] {
				t.Errorf("%s sees %s", role, n)
			}
		}
		if role != "coordinator" {
			s.rpcSend("tools/call", map[string]any{"name": "forgia_vault_attempt_decide", "arguments": map[string]any{}})
			if resp := s.readFrame(); resp["error"] == nil {
				t.Errorf("%s: a hidden tool must be a protocol error: %v", role, resp)
			}
		}
		s.close()
	}
	// invalid role values are usage errors before any file access
	for _, args := range [][]string{{"--role", "admin"}, {"--role", ""}, {"--project-root", project, "--authoring", "--role", "executor"}} {
		res := runBin(t, env, t.TempDir(), "", append([]string{"mcp", "serve"}, args...)...)
		if res.code == 0 || !strings.Contains(res.stderr, "--role") {
			t.Errorf("%v: exit %d stderr %q", args, res.code, res.stderr)
		}
	}
	assertNoSentinelCalls(t, marker)
}

// The authoring server cannot list or call record tools and the tree is unchanged.
func TestFD012AuthoringServerHasNoRecordTools(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	c := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Plan", "document_language": "en"})
	before := treeSnapshot(t, project)
	banned := []string{"attempt_open", "attempt_report", "attempt_review", "attempt_decide", "sdd_finalize", "attempt_steering_recheck", "attempt_get", "attempt_list"}
	for _, n := range toolNames(t, c) {
		for _, b := range banned {
			if n == "forgia_vault_"+b {
				t.Errorf("the authoring catalog lists %s", n)
			}
		}
	}
	for _, b := range banned {
		c.rpcSend("tools/call", map[string]any{"name": "forgia_vault_" + b, "arguments": map[string]any{}})
		if resp := c.readFrame(); resp["error"] == nil {
			t.Errorf("%s was callable in authoring mode: %v", b, resp)
		}
	}
	c.close()
	if after := treeSnapshot(t, project); after != before {
		t.Fatalf("the tree changed:\n%s\n--\n%s", before, after)
	}
	assertNoSentinelCalls(t, marker)
}

func treeSnapshot(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		sum := ""
		if info.Mode().IsRegular() {
			sum = fileHash(t, p)
		}
		lines = append(lines, rel+" "+info.Mode().String()+" "+sum)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
