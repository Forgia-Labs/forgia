package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-015 SDD-002 Step A: forgia attempt steering-recheck and the read of
// steering_verification through attempt show, with a steering selection
// injected per run through the command context (withSteering). No test
// assigns a package-level variable for the selection.

const rcArtifact = "build/board.bin"

func rcPath(version string) string {
	return ".forgia/steering/pcb-example/" + version + "/guides/cad/review-checklist.md"
}

func rcContent(version string) string { return "Review checklist of " + version + ".\n" }

func rcSHA(s string) string { return vault.Revision([]byte(s)) }

func rcDoc(version string, phases ...string) contract.SteeringDocument {
	if len(phases) == 0 {
		phases = []string{"verify"}
	}
	return contract.SteeringDocument{Document: "cad-review-checklist", Package: "pcb-example", PackageDigest: rcSHA("pkg " + version),
		Path: rcPath(version), Phases: phases, Ref: "steering:pcb-example@" + version + "#cad-review-checklist", Scopes: []string{"cad"},
		SHA256: rcSHA(rcContent(version)), Size: int64(len(rcContent(version))), Title: "CAD review checklist", Version: version}
}

func rcView(version string, phases ...string) contract.StaticSteering {
	return contract.StaticSteering{
		Docs: map[string]contract.SteeringDocument{rcPath("1.0.0"): rcDoc("1.0.0"), rcPath("1.1.0"): rcDoc("1.1.0")},
		List: contract.SteeringResolved{Schema: contract.SchemaSteeringResolved, PinsRevision: rcSHA("pins " + version),
			Packages:  []contract.SteeringPackage{{ID: "pcb-example", PackageDigest: rcSHA("pkg " + version), Scopes: []string{"cad"}, Version: version}},
			Documents: []contract.SteeringDocument{rcDoc(version, phases...)}},
	}
}

// recheckProject is a project whose SDD-001 binds a verify-only guide of
// pcb-example 1.0.0 and has an accepted attempt a-1 with a reported work
// artifact. Versions 1.0.0 and 1.1.0 of the guide are on disk.
type recheckProject struct {
	*recProject
	flow recFlow
}

func newRecheckProject(t *testing.T) *recheckProject {
	t.Helper()
	p := newCLIProject(t)
	for _, v := range []string{"1.0.0", "1.1.0"} {
		p.write(rcPath(v), rcContent(v))
	}
	p.write(rcArtifact, "board build 1\n")
	if r := p.createFD("FD-t1"); r.exit != 0 {
		t.Fatalf("createFD: %v", r)
	}
	p.approve("FD-t1")
	doc := sddDoc("FD-t1", "SDD-001")
	doc["guidelines"] = append(doc["guidelines"].([]any), map[string]any{"path": rcPath("1.0.0"), "applies": "verify"})
	p.writeJSON("sdd-SDD-001.json", doc)
	if res := p.run("", with([]string{"contract", "create", "FD-t1", "SDD-001", "--contract", "sdd-SDD-001.json", "--rationale", "SDD."}, planner...)...); res.exit != 0 {
		t.Fatalf("create SDD: %v", res)
	}
	p.ready("FD-t1", "SDD-001")
	rp := &recheckProject{recProject: &recProject{cliProject: p}}
	rp.rev = p.contractRev("FD-t1", "SDD-001")
	rp.open("a-1")
	rep := rp.reportPayload("a-1", "delivered")
	rep["artifacts"] = []any{obj{"path": rcArtifact, "sha256": rcSHA("board build 1\n"), "description": "board build"}}
	r := rp.result(rp.send(rep, "attempt", "report", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	rp.flow.report = r["record_sha256"].(string)
	r = rp.result(rp.send(rp.reviewPayload("a-1", 1, "accept", rp.flow.report), "attempt", "review", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	rp.flow.review = r["record_sha256"].(string)
	r = rp.result(rp.send(decisionPayload("a-1", "accepted", "", 1), "attempt", "decide", "FD-t1", "SDD-001", "--payload", "-", "--json"))
	rp.flow.decision = r["record_sha256"].(string)
	return rp
}

// payload is a recheck of a-1 against the checklist of version.
func (p *recheckProject) payload(version string) obj {
	return obj{"attempt": "a-1", "actor": actorObj("reviewer"),
		"reviewed": obj{"contract_revision": p.rev, "code_revision": obj{"vcs": "none", "commit": "", "dirty": false}, "report_sha256": p.flow.report},
		"guides": []any{obj{"package": "pcb-example", "document": "cad-review-checklist", "path": rcPath(version), "sha256": rcSHA(rcContent(version)),
			"checks": []any{obj{"id": "CHK-1", "result": "pass", "evidence": "checked the board"}}}}}
}

func rcEvidence(p obj, text string) obj {
	var q obj
	if err := json.Unmarshal(mustMarshal(p), &q); err != nil {
		panic(err)
	}
	q["guides"].([]any)[0].(map[string]any)["checks"].([]any)[0].(map[string]any)["evidence"] = text
	return q
}

// runWithView runs one command line with the steering selection injected in
// the command context, the way a test of the binary's wiring must: per run.
func (p *recheckProject) runWithView(view contract.SteeringView, stdin string, args ...string) cliResult {
	p.t.Helper()
	root := recordsRoot()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err := root.ExecuteContext(withSteering(context.Background(), view))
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

func (p *recheckProject) recheck(view contract.SteeringView, payload obj, more ...string) cliResult {
	p.t.Helper()
	p.advance(1)
	args := append([]string{"attempt", "steering-recheck", "FD-t1", "SDD-001", "--payload", "-"}, more...)
	return p.runWithView(view, string(mustMarshal(payload)), args...)
}

func (p *recheckProject) recheckFiles() []string {
	p.t.Helper()
	ents, err := os.ReadDir(filepath.Join(p.dir, ".forgia/fd/FD-t1/sdd/SDD-001/attempts/a-1"))
	if err != nil {
		p.t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "steering-recheck-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func (p *recheckProject) status(view contract.SteeringView) any {
	p.t.Helper()
	show := p.result(p.runWithView(view, "", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json"))
	sv, ok := show["steering_verification"].(map[string]any)
	if !ok {
		return nil
	}
	return sv["status"]
}

// cliError returns the code and the sorted rule ids of a --json error.
func cliError(t *testing.T, p *cliProject, res cliResult) (string, []string) {
	t.Helper()
	m := p.json(res)
	e, ok := m["error"].(map[string]any)
	if !ok || m["ok"] != false {
		t.Fatalf("not an error result: %s", res.stdout)
	}
	var rules []string
	if ds, ok := e["details"].([]any); ok {
		for _, d := range ds {
			if r, _ := d.(map[string]any)["rule"].(string); r != "" {
				rules = append(rules, r)
			}
		}
	}
	slices.Sort(rules)
	return e["code"].(string), slices.Compact(rules)
}

// mcpCall calls an ordinary provider with view on the project's vault and
// returns the decoded result, the error code and the sorted rule ids.
func (p *recheckProject) mcpCall(view contract.SteeringView, tool string, args map[string]any) (map[string]any, string, []string) {
	p.t.Helper()
	prov := mcp.NewVaultProvider(mustStore(p.t, p.dir), mcp.ModeOrdinary, nil, mcp.WithSteering(view))
	res, err := prov.Call(context.Background(), tool, args)
	if err != nil {
		p.t.Fatalf("%s: %v", tool, err)
	}
	env := res.(map[string]any)
	dec := json.NewDecoder(strings.NewReader(env["content"].([]map[string]any)[0]["text"].(string)))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		p.t.Fatal(err)
	}
	if env["isError"] != true {
		return m, "", nil
	}
	e := m["error"].(map[string]any)
	var rules []string
	if ds, ok := e["details"].([]any); ok {
		for _, d := range ds {
			if r, _ := d.(map[string]any)["rule"].(string); r != "" {
				rules = append(rules, r)
			}
		}
	}
	slices.Sort(rules)
	return m, e["code"].(string), slices.Compact(rules)
}

func (p *recheckProject) mcpRecheck(view contract.SteeringView, payload obj) (map[string]any, string, []string) {
	return p.mcpCall(view, "attempt_steering_recheck", map[string]any{"fd": "FD-t1", "sdd": "SDD-001", "payload": map[string]any(payload)})
}

// A1, A2: the command writes, the same payload through MCP is the same stored
// record, and the result of both surfaces is the same.
func TestSteeringRecheckCommandAndMCPParity(t *testing.T) {
	p := newRecheckProject(t)
	view := rcView("1.1.0")
	if got := p.status(view); got != contract.SteeringRecheckRequired {
		t.Fatalf("before the recheck: %v", got)
	}
	res := p.recheck(view, p.payload("1.1.0"), "--json")
	if res.exit != 0 {
		t.Fatalf("exit %d: %s %s", res.exit, res.stdout, res.stderr)
	}
	cli := p.result(res)
	if cli["written"] != true || cli["kind"] != "steering-recheck" || cli["sequence"].(json.Number).String() != "1" ||
		cli["file"] != "steering-recheck-000001.json" || cli["attempt"] != "a-1" || cli["view_stale"] != false {
		t.Fatalf("result: %v", cli)
	}
	if got := p.recheckFiles(); !slices.Equal(got, []string{"steering-recheck-000001.json"}) {
		t.Fatalf("files %v", got)
	}
	// the same payload through the MCP tool: an exact retry of the same record
	tool, code, _ := p.mcpRecheck(view, p.payload("1.1.0"))
	if code != "" || tool["written"] != false {
		t.Fatalf("MCP repeat: %v %s", tool, code)
	}
	a, _ := contract.CanonicalOf(cli)
	tool["written"] = true
	b, _ := contract.CanonicalOf(tool)
	if string(a) != string(b) {
		t.Fatalf("the surfaces differ beyond written\ncli %s\nmcp %s", a, b)
	}
	// the CLI retry: written false, same sequence, no new file
	again := p.result(p.recheck(view, p.payload("1.1.0"), "--json"))
	if again["written"] != false || again["sequence"].(json.Number).String() != "1" || again["record_sha256"] != cli["record_sha256"] {
		t.Fatalf("retry: %v", again)
	}
	if got := p.recheckFiles(); len(got) != 1 {
		t.Fatalf("files after the retries %v", got)
	}
	// a record written through MCP is read back by the CLI retry
	tool, code, _ = p.mcpRecheck(view, rcEvidence(p.payload("1.1.0"), "a second look"))
	if code != "" || tool["written"] != true || tool["sequence"].(json.Number).String() != "2" {
		t.Fatalf("MCP write: %v %s", tool, code)
	}
	back := p.result(p.recheck(view, rcEvidence(p.payload("1.1.0"), "a second look"), "--json"))
	if back["written"] != false || back["record_sha256"] != tool["record_sha256"] {
		t.Fatalf("CLI repeat of the MCP write: %v", back)
	}
	// the text form exits 0 and names the record
	text := p.recheck(view, rcEvidence(p.payload("1.1.0"), "a third look"))
	if text.exit != 0 || !strings.Contains(text.stdout, "steering-recheck-000003.json") {
		t.Fatalf("text form: %d %q %q", text.exit, text.stdout, text.stderr)
	}
}

// A3: every refusal of the core reaches both surfaces with the same code and
// rules, and the CLI exit code of the existing table.
func TestSteeringRecheckRefusalsAreTheSameOnBothSurfaces(t *testing.T) {
	p := newRecheckProject(t)
	view := rcView("1.1.0")
	abs := func(rel string) string { return filepath.Join(p.dir, filepath.FromSlash(rel)) }
	good := p.payload("1.1.0")
	check := func(name string, v contract.SteeringView, payload obj, exit int, code string, rules ...string) {
		t.Helper()
		res := p.recheck(v, payload, "--json")
		gotCode, gotRules := cliError(t, p.cliProject, res)
		_, mcpCode, mcpRules := p.mcpRecheck(v, payload)
		slices.Sort(rules)
		if res.exit != exit || gotCode != code || !slices.Equal(gotRules, rules) {
			t.Errorf("%s: CLI exit %d code %s rules %v, want %d %s %v", name, res.exit, gotCode, gotRules, exit, code, rules)
		}
		if mcpCode != gotCode || !slices.Equal(mcpRules, gotRules) {
			t.Errorf("%s: MCP %s %v differs from CLI %s %v", name, mcpCode, mcpRules, gotCode, gotRules)
		}
	}
	guide := func(mut func(g map[string]any)) obj {
		q := rcEvidence(good, "checked the board")
		mut(q["guides"].([]any)[0].(map[string]any))
		return q
	}
	before := p.recheckFiles()

	check("no selection", nil, good, 1, "precondition_failed", contract.RuleSteeringUnselected)
	check("failed resolve", contract.StaticSteering{Err: errors.New("resolver down")}, good, 1, "precondition_failed", contract.RuleSteeringUnresolved)
	check("wrong guide digest", view, guide(func(g map[string]any) { g["sha256"] = strings.Repeat("f", 64) }), 1, "precondition_failed", "recheck_guide")
	check("guide whose phases moved", rcView("1.1.0", "implement", "verify"), good, 1, "precondition_failed", "recheck_guide")
	noGuides := rcEvidence(good, "x")
	delete(noGuides, "guides")
	check("schema", view, noGuides, 2, "invalid_input", "record_schema", "schema")
	check("guide path", view, guide(func(g map[string]any) { g["path"] = ".forgia/architecture/constraints.yaml" }), 2, "invalid_input", "path_invalid")
	secret := "sk-" + "abcdefghijklmnopqrstuvwx"
	check("secret", view, rcEvidence(good, "the key "+secret+" was used"), 4, "policy_denied", "secret_detected")
	if res := p.recheck(view, rcEvidence(good, "the key "+secret+" was used"), "--json"); strings.Contains(res.stdout+res.stderr, secret) {
		t.Error("the CLI echoed the secret")
	}

	p.write(rcArtifact, "board build 2\n")
	check("changed artifact", view, good, 1, "precondition_failed", "artifact_digest_mismatch")
	p.write(rcArtifact, "board build 1\n")

	deny := ".forgia/guardrails/deny.toml"
	denyBefore, err := os.ReadFile(abs(deny))
	if err != nil {
		t.Fatal(err)
	}
	p.write(deny, "[read]\npatterns = [\"build/**\"]\n")
	check("denied artifact", view, good, 4, "policy_denied", "policy_denied")
	p.write(deny, string(denyBefore))

	if err := os.Remove(abs(rcArtifact)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(abs(rcArtifact), 0o755); err != nil {
		t.Fatal(err)
	}
	check("artifact that is not a regular file", view, good, 3, "conflict")
	if err := os.Remove(abs(rcArtifact)); err != nil {
		t.Fatal(err)
	}
	p.write(rcArtifact, "board build 1\n")

	if got := p.recheckFiles(); !slices.Equal(got, before) {
		t.Fatalf("a refused recheck was stored: %v", got)
	}

	// an invalid stored recheck refuses further rechecks on both surfaces
	first := p.result(p.recheck(view, good, "--json"))
	rel := first["path"].(string)
	stored, err := os.ReadFile(abs(rel))
	if err != nil {
		t.Fatal(err)
	}
	p.write(rel, "{not json")
	check("invalid stored recheck", view, rcEvidence(good, "another look"), 1, "precondition_failed", "recheck_invalid")
	p.write(rel, string(stored))

	// rechecking ends at finalization; the exact retry is still a read
	fin := p.send(finalizePayload("a-1", p.flow.decision, p.rev, "tests first"), "sdd", "finalize", "FD-t1", "SDD-001", "--payload", "-", "--json")
	if fin.exit != 0 {
		t.Fatalf("finalize: %s %s", fin.stdout, fin.stderr)
	}
	check("finalized", view, rcEvidence(good, "after finalization"), 1, "precondition_failed", "recheck_not_eligible")
	if again := p.result(p.recheck(view, good, "--json")); again["written"] != false {
		t.Fatalf("retry after finalization: %v", again)
	}
}

// Usage errors of the command are those of every payload command.
func TestSteeringRecheckCommandUsage(t *testing.T) {
	p := newRecheckProject(t)
	view := rcView("1.1.0")
	for name, tc := range map[string]struct {
		stdin string
		args  []string
	}{
		"no payload flag": {"", []string{"attempt", "steering-recheck", "FD-t1", "SDD-001", "--json"}},
		"not json":        {"{x", []string{"attempt", "steering-recheck", "FD-t1", "SDD-001", "--payload", "-", "--json"}},
		"array":           {"[]", []string{"attempt", "steering-recheck", "FD-t1", "SDD-001", "--payload", "-", "--json"}},
		"one argument":    {"{}", []string{"attempt", "steering-recheck", "FD-t1", "--payload", "-", "--json"}},
		"record flag":     {"{}", []string{"attempt", "steering-recheck", "FD-t1", "SDD-001", "--json", "--record", "x.json"}},
		"actor flag":      {"{}", []string{"attempt", "steering-recheck", "FD-t1", "SDD-001", "--payload", "-", "--json", "--actor", "me"}},
	} {
		res := p.runWithView(view, tc.stdin, tc.args...)
		if code, _ := cliError(t, p.cliProject, res); res.exit != 2 || code != "invalid_input" {
			t.Errorf("%s: exit %d code %s", name, res.exit, code)
		}
	}
	if len(p.recheckFiles()) != 0 {
		t.Fatal("a usage error stored a record")
	}
	// the command is registered once under attempt, and show has no new part
	var subs []string
	for _, c := range newAttemptCmd().Commands() {
		subs = append(subs, c.Name())
	}
	slices.Sort(subs)
	if !slices.Equal(subs, []string{"decide", "list", "open", "render", "repair", "report", "review", "show", "steering-recheck"}) {
		t.Fatalf("attempt subcommands: %v", subs)
	}
	if res := p.runWithView(view, "", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--part", "steering-recheck-000001"); res.exit != 2 {
		t.Fatalf("a --part selector for rechecks exists: exit %d %q", res.exit, res.stdout)
	}
}

// A6: attempt show carries steering_verification, equal to attempt_get; every
// status is reachable through the surface; attempt list is unchanged.
func TestAttemptShowCarriesSteeringVerification(t *testing.T) {
	p := newRecheckProject(t)
	view := rcView("1.1.0")
	// an SDD without a steering record, for not-applicable
	p.createSDD("FD-t1", "SDD-002")
	p.ready("FD-t1", "SDD-002")
	rev2 := p.contractRev("FD-t1", "SDD-002")
	p.advance(1)
	if res := p.run("", "attempt", "open", "FD-t1", "SDD-002", "--attempt", "b-1", "--contract-revision", rev2, "--actor", "builder", "--actor-kind", "agent", "--json"); res.exit != 0 {
		t.Fatalf("open b-1: %s %s", res.stdout, res.stderr)
	}
	other := p.result(p.runWithView(view, "", "attempt", "show", "FD-t1", "SDD-002", "b-1", "--json"))
	if sv, _ := other["steering_verification"].(map[string]any); sv == nil || sv["status"] != contract.SteeringNotApplicable {
		t.Fatalf("no steering record: %v", other["steering_verification"])
	}

	if got := p.status(nil); got != nil {
		t.Fatalf("no selection: %v", got)
	}
	if got := p.status(view); got != contract.SteeringRecheckRequired {
		t.Fatalf("upgraded verify-only guide: %v", got)
	}
	if got := p.status(rcView("1.1.0", "implement", "verify")); got != contract.SteeringRebindRequired {
		t.Fatalf("phases moved: %v", got)
	}
	if got := p.status(contract.StaticSteering{Err: errors.New("resolver down")}); got != contract.SteeringUnknown {
		t.Fatalf("failed resolve: %v", got)
	}
	if got := p.status(rcView("1.0.0")); got != contract.SteeringCurrent {
		t.Fatalf("bound selection: %v", got)
	}
	res := p.result(p.recheck(view, p.payload("1.1.0"), "--json"))
	if got := p.status(view); got != contract.SteeringCurrent {
		t.Fatalf("after the recheck: %v", got)
	}
	// the JSON view equals attempt_get for the same selection
	show := p.result(p.runWithView(view, "", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json"))
	get, code, _ := p.mcpCall(view, "attempt_get", map[string]any{"fd": "FD-t1", "sdd": "SDD-001", "attempt_id": "a-1"})
	a, _ := contract.CanonicalOf(show)
	b, _ := contract.CanonicalOf(get)
	if code != "" || string(a) != string(b) {
		t.Fatalf("attempt show and attempt_get differ\ncli %s\nmcp %s", a, b)
	}
	sv := show["steering_verification"].(map[string]any)
	rc := sv["rechecks"].([]any)[0].(map[string]any)
	if rc["file"] != res["file"] || rc["sha256"] != res["record_sha256"] || rc["sequence"].(json.Number).String() != "1" {
		t.Fatalf("stored recheck in the view: %v", rc)
	}
	// the text form names the status and lists the record file
	text := p.runWithView(view, "", "attempt", "show", "FD-t1", "SDD-001", "a-1")
	if text.exit != 0 || !strings.Contains(text.stdout, "  steering verification: current\n") || !strings.Contains(text.stdout, "steering-recheck-000001.json") {
		t.Fatalf("text form: %d\n%s", text.exit, text.stdout)
	}
	// attempt list does not depend on the selection
	plain := p.run("", "attempt", "list", "FD-t1", "SDD-001", "--json")
	with := p.runWithView(view, "", "attempt", "list", "FD-t1", "SDD-001", "--json")
	if plain.exit != 0 || plain.stdout != with.stdout {
		t.Fatalf("attempt list depends on the steering selection\n%s\n%s", plain.stdout, with.stdout)
	}
	// historical after finalization
	if fin := p.send(finalizePayload("a-1", p.flow.decision, p.rev, "tests first"), "sdd", "finalize", "FD-t1", "SDD-001", "--payload", "-", "--json"); fin.exit != 0 {
		t.Fatalf("finalize: %s %s", fin.stdout, fin.stderr)
	}
	if got := p.status(view); got != contract.SteeringHistorical {
		t.Fatalf("finalized: %v", got)
	}
}

// A run selects its injected view or the default resolver without sharing state.
func TestSteeringSelectionIsPerRun(t *testing.T) {
	p := newRecheckProject(t)
	view := rcView("1.1.0")
	ctx := withSteering(context.Background(), view)
	if got := steeringFor(ctx); got == nil {
		t.Fatal("the context lost its view")
	}
	if got := steeringFor(context.Background()); got != defaultSteering() {
		t.Fatal("a run without an injected view must use the default resolver")
	}
	if got := steeringFor(withSteering(context.Background(), nil)); got != defaultSteering() {
		t.Fatal("a nil injected view must use the default resolver")
	}
	// a run with a view does not leave it behind for the next run
	if got := p.status(view); got != contract.SteeringRecheckRequired {
		t.Fatalf("with the view: %v", got)
	}
	if got := p.status(nil); got != nil {
		t.Fatalf("the next run inherited the view: %v", got)
	}
}
