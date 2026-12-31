package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-015 SDD-002 Step A: the ordinary MCP tool attempt_steering_recheck and
// the read of steering_verification through attempt_get, with a steering
// selection injected at construction (WithSteering). No test assigns a
// package-level variable.

const (
	rsChecklistFile = "guides/cad/review-checklist.md"
	rsArtifact      = "build/board.bin"
	rsSDD           = "SDD-001"
)

func rsPath(version string) string {
	return ".forgia/steering/pcb-example/" + version + "/" + rsChecklistFile
}

func rsContent(version string) string { return "Review checklist of " + version + ".\n" }

func rsSHA(s string) string { return vault.Revision([]byte(s)) }

// recheckWorld is a world whose SDD-001 binds a verify-only guide of
// pcb-example 1.0.0 and has an accepted attempt a-1 with a reported work
// artifact. Versions 1.0.0 and 1.1.0 of the guide are on disk.
type recheckWorld struct {
	*recWorld
	report string // digest of the stored report
}

func newRecheckWorld(t *testing.T) *recheckWorld {
	t.Helper()
	w := newWorld(t)
	for _, v := range []string{"1.0.0", "1.1.0"} {
		write(t, w.root, rsPath(v), rsContent(v))
	}
	write(t, w.root, rsArtifact, "board build 1\n")
	w.createFD(recFD)
	w.approveFD(recFD)
	c := sddContract(recFD, rsSDD)
	c["guidelines"] = append(c["guidelines"].([]any), map[string]any{"path": rsPath("1.0.0"), "applies": "verify"})
	mustOK(t, call(t, w.ord, "contract_create", map[string]any{"kind": "sdd", "fd": recFD, "id": rsSDD, "contract": c, "rationale": "Because.", "actor": plannerActor}))
	w.readySDD(recFD, rsSDD)
	rw := &recheckWorld{recWorld: &recWorld{w}}
	rw.open(rsSDD, "a-1", nil)
	rep := rw.recWorld.report(rsSDD, "a-1", "delivered")
	rep["artifacts"] = []any{map[string]any{"path": rsArtifact, "sha256": rsSHA("board build 1\n"), "description": "board build"}}
	rw.report = mustOK(t, rw.payloadCall("attempt_report", rsSDD, rep))["record_sha256"].(string)
	mustOK(t, rw.payloadCall("attempt_review", rsSDD, rw.review(rsSDD, "a-1", 1, "accept", rw.report)))
	mustOK(t, rw.payloadCall("attempt_decide", rsSDD, decision("a-1", "accepted", "", 1)))
	return rw
}

func rsDoc(version string, phases ...string) contract.SteeringDocument {
	if len(phases) == 0 {
		phases = []string{"verify"}
	}
	return contract.SteeringDocument{Document: "cad-review-checklist", Package: "pcb-example", PackageDigest: rsSHA("pkg " + version),
		Path: rsPath(version), Phases: phases, Ref: "steering:pcb-example@" + version + "#cad-review-checklist", Scopes: []string{"cad"},
		SHA256: rsSHA(rsContent(version)), Size: int64(len(rsContent(version))), Title: "CAD review checklist", Version: version}
}

// view is a fixed selection of one version of the package.
func (w *recheckWorld) view(version string, phases ...string) contract.StaticSteering {
	return contract.StaticSteering{
		Docs: map[string]contract.SteeringDocument{rsPath("1.0.0"): rsDoc("1.0.0"), rsPath("1.1.0"): rsDoc("1.1.0")},
		List: contract.SteeringResolved{Schema: contract.SchemaSteeringResolved, PinsRevision: rsSHA("pins " + version),
			Packages:  []contract.SteeringPackage{{ID: "pcb-example", PackageDigest: rsSHA("pkg " + version), Scopes: []string{"cad"}, Version: version}},
			Documents: []contract.SteeringDocument{rsDoc(version, phases...)}},
	}
}

// with returns an ordinary provider on the same vault with the selection.
func (w *recheckWorld) with(view contract.SteeringView) *VaultProvider {
	return NewVaultProvider(w.ord.store, ModeOrdinary, nil, WithSteering(view))
}

// payload is a recheck of a-1 against the checklist of version.
func (w *recheckWorld) payload(version string) map[string]any {
	return map[string]any{"attempt": "a-1", "actor": reviewerRec,
		"reviewed": map[string]any{"contract_revision": w.rev(rsSDD), "code_revision": codeRevNone, "report_sha256": w.report},
		"guides": []any{map[string]any{"package": "pcb-example", "document": "cad-review-checklist", "path": rsPath(version),
			"sha256": rsSHA(rsContent(version)), "checks": []any{map[string]any{"id": "CHK-1", "result": "pass", "evidence": "checked the board"}}}}}
}

func (w *recheckWorld) recheck(p *VaultProvider, payload map[string]any) toolResult {
	return call(w.t, p, "attempt_steering_recheck", kv("fd", recFD, "sdd", rsSDD, "payload", payload))
}

func (w *recheckWorld) status(p *VaultProvider, sdd, attempt string) any {
	w.t.Helper()
	get := mustOK(w.t, call(w.t, p, "attempt_get", kv("fd", recFD, "sdd", sdd, "attempt_id", attempt)))
	sv, ok := get["steering_verification"].(map[string]any)
	if !ok {
		return nil
	}
	return sv["status"]
}

// decodeResult decodes a native MCP tool envelope, like call.
func decodeResult(t *testing.T, res any) toolResult {
	t.Helper()
	env := res.(map[string]any)
	var data map[string]any
	if err := json.Unmarshal([]byte(env["content"].([]map[string]any)[0]["text"].(string)), &data); err != nil {
		t.Fatal(err)
	}
	tr := toolResult{data: data}
	tr.isError, _ = env["isError"].(bool)
	return tr
}

func withEvidence(p map[string]any, text string) map[string]any {
	q := merge(p, nil)
	g := merge(p["guides"].([]any)[0].(map[string]any), nil)
	g["checks"] = []any{map[string]any{"id": "CHK-1", "result": "pass", "evidence": text}}
	q["guides"] = []any{g}
	return q
}

// A1, A2: the write and its exact retry.
func TestSteeringRecheckToolWritesAndRetries(t *testing.T) {
	w := newRecheckWorld(t)
	p := w.with(w.view("1.1.0"))
	if got := w.status(p, rsSDD, "a-1"); got != contract.SteeringRecheckRequired {
		t.Fatalf("before the recheck: %v", got)
	}
	res := mustOK(t, w.recheck(p, w.payload("1.1.0")))
	if res["written"] != true || res["kind"] != "steering-recheck" || res["sequence"] != float64(1) || res["attempt"] != "a-1" ||
		res["file"] != "steering-recheck-000001.json" || res["path"] != ".forgia/fd/"+recFD+"/sdd/"+rsSDD+"/attempts/a-1/steering-recheck-000001.json" ||
		res["record"].(map[string]any)["attestation"] != "recorded-claim" || res["view_stale"] != false {
		t.Fatalf("recheck: %v", res)
	}
	if _, err := os.Stat(filepath.Join(w.root, filepath.FromSlash(res["path"].(string)))); err != nil {
		t.Fatal(err)
	}
	w.treeUnchanged(func() {
		again := mustOK(t, w.recheck(p, w.payload("1.1.0")))
		if again["written"] != false || again["sequence"] != float64(1) || again["record_sha256"] != res["record_sha256"] {
			t.Fatalf("retry: %v", again)
		}
	})
	second := mustOK(t, w.recheck(p, withEvidence(w.payload("1.1.0"), "a second look")))
	if second["written"] != true || second["sequence"] != float64(2) {
		t.Fatalf("second: %v", second)
	}
	if got := w.status(p, rsSDD, "a-1"); got != contract.SteeringCurrent {
		t.Fatalf("after the recheck: %v", got)
	}
}

// A3: every refusal of the core reaches the tool with its code and rules.
func TestSteeringRecheckToolRefusals(t *testing.T) {
	w := newRecheckWorld(t)
	p := w.with(w.view("1.1.0"))
	abs := func(rel string) string { return filepath.Join(w.root, filepath.FromSlash(rel)) }
	denyFile := ".forgia/guardrails/deny.toml"
	denyBefore, err := os.ReadFile(abs(denyFile))
	if err != nil {
		t.Fatal(err)
	}
	want := func(name string, tr toolResult, code string, rules ...string) {
		t.Helper()
		if !tr.isError || tr.code != code {
			t.Fatalf("%s: want %s, got %v", name, code, tr.data)
		}
		got := ruleOf(tr)
		slices.Sort(got)
		slices.Sort(rules)
		if !slices.Equal(slices.Compact(got), rules) {
			t.Fatalf("%s: rules %v, want %v", name, got, rules)
		}
	}
	good := w.payload("1.1.0")

	w.treeUnchanged(func() {
		want("no selection", w.recheck(w.ord, good), "precondition_failed", contract.RuleSteeringUnselected)
		want("failed resolve", w.recheck(w.with(contract.StaticSteering{Err: errors.New("resolver down")}), good), "precondition_failed", contract.RuleSteeringUnresolved)
		wrong := merge(good, nil)
		g := merge(good["guides"].([]any)[0].(map[string]any), kv("sha256", strings.Repeat("f", 64)))
		wrong["guides"] = []any{g}
		want("wrong guide digest", w.recheck(p, wrong), "precondition_failed", "recheck_guide")
		want("guide whose phases moved", w.recheck(w.with(w.view("1.1.0", "implement", "verify")), good), "precondition_failed", "recheck_guide")
		// invalid input: the payload schema and the guide path rule
		bad := merge(good, nil)
		delete(bad, "guides")
		want("schema", w.recheck(p, bad), "invalid_input", "record_schema", "schema")
		outside := merge(good, nil)
		outside["guides"] = []any{merge(g, kv("path", ".forgia/architecture/constraints.yaml", "sha256", g["sha256"]))}
		want("guide path", w.recheck(p, outside), "invalid_input", "path_invalid")
		// policy: a secret in free text, never echoed
		secret := "sk-" + "abcdefghijklmnopqrstuvwx"
		tr := w.recheck(p, withEvidence(good, "the key "+secret+" was used"))
		want("secret", tr, "policy_denied", "secret_detected")
		if strings.Contains(fmt.Sprint(tr.data), secret) {
			t.Fatal("the secret was echoed")
		}
	})

	// artifacts: changed, denied, not a regular file
	write(t, w.root, rsArtifact, "board build 2\n")
	want("changed artifact", w.recheck(p, good), "precondition_failed", "artifact_digest_mismatch")
	write(t, w.root, rsArtifact, "board build 1\n")
	write(t, w.root, denyFile, "[read]\npatterns = [\"build/**\"]\n")
	want("denied artifact", w.recheck(p, good), "policy_denied", "policy_denied")
	if err := os.WriteFile(abs(denyFile), denyBefore, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(abs(rsArtifact)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(abs(rsArtifact), 0o755); err != nil {
		t.Fatal(err)
	}
	if tr := w.recheck(p, good); !tr.isError || tr.code != "conflict" {
		t.Fatalf("artifact that is not a regular file: %v", tr.data)
	}
	if err := os.Remove(abs(rsArtifact)); err != nil {
		t.Fatal(err)
	}
	write(t, w.root, rsArtifact, "board build 1\n")

	// a stored recheck that is damaged refuses further rechecks
	first := mustOK(t, w.recheck(p, good))
	rel := first["path"].(string)
	stored, err := os.ReadFile(abs(rel))
	if err != nil {
		t.Fatal(err)
	}
	write(t, w.root, rel, "{not json")
	want("invalid stored recheck", w.recheck(p, withEvidence(good, "another look")), "precondition_failed", "recheck_invalid")
	if got := w.status(p, rsSDD, "a-1"); got != contract.SteeringUnknown {
		t.Fatalf("status with an invalid recheck: %v", got)
	}
	if err := os.WriteFile(abs(rel), stored, 0o644); err != nil {
		t.Fatal(err)
	}
	// rechecking ends at finalization
	dec := mustOK(t, call(t, w.ord, "attempt_get", kv("fd", recFD, "sdd", rsSDD, "attempt_id", "a-1")))["records"].([]any)
	var decisionSHA string
	for _, r := range dec {
		if m := r.(map[string]any); m["file"] == "decision.json" {
			decisionSHA = m["sha256"].(string)
		}
	}
	mustOK(t, w.finalize(rsSDD, "a-1", decisionSHA))
	want("finalized", w.recheck(p, withEvidence(good, "after finalization")), "precondition_failed", "recheck_not_eligible")
	// the exact retry of the stored payload is still a read
	if again := mustOK(t, w.recheck(p, good)); again["written"] != false || again["sequence"] != float64(1) {
		t.Fatalf("retry after finalization: %v", again)
	}
}

// A4: the reviewer and the coordinator see and call the tool; for the
// executor it is hidden and answers like an unknown tool.
func TestSteeringRecheckToolRoles(t *testing.T) {
	w := newRecheckWorld(t)
	reg := NewProviderRegistry()
	reg.Register(w.with(w.view("1.1.0")))
	name := ToolName("vault", "attempt_steering_recheck")
	args := kv("fd", recFD, "sdd", rsSDD, "payload", w.payload("1.1.0"))

	exec, err := RestrictRole(reg, RoleExecutor)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(sortedWire(exec), name) {
		t.Fatal("the executor sees the tool")
	}
	w.treeUnchanged(func() {
		if _, err := exec.Call(t.Context(), name, args); !errors.Is(err, ErrUnknownTool) {
			t.Fatalf("executor call: %v", err)
		}
	})
	_, _, hidden := exec.Resolve(name)
	_, _, unknown := exec.Resolve(ToolName("vault", "no_such_tool"))
	if hidden == nil || unknown == nil ||
		strings.Replace(hidden.Error(), "attempt_steering_recheck", "X", 1) != strings.Replace(unknown.Error(), "no_such_tool", "X", 1) {
		t.Fatalf("hidden %v, unknown %v", hidden, unknown)
	}

	sequence := 0
	for _, role := range []Role{RoleReviewer, RoleCoordinator} {
		r, err := RestrictRole(reg, role)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(sortedWire(r), name) {
			t.Fatalf("%s does not see the tool", role)
		}
		a := kv("fd", recFD, "sdd", rsSDD, "payload", withEvidence(w.payload("1.1.0"), "checked as "+string(role)))
		res, err := r.Call(t.Context(), name, a)
		if err != nil {
			t.Fatalf("%s call: %v", role, err)
		}
		tr := decodeResult(t, res)
		sequence++
		if tr.isError || tr.data["written"] != true || tr.data["sequence"] != float64(sequence) {
			t.Fatalf("%s: %v", role, tr.data)
		}
	}
}

// A5: the ordinary catalog gains exactly one name; an archived SDD is refused
// like the other record tools.
func TestSteeringRecheckToolCatalog(t *testing.T) {
	w := newRecheckWorld(t)
	ord := w.ord.toolNames()
	if len(ord) != 31 || !slices.Contains(ord, "attempt_steering_recheck") {
		t.Fatalf("ordinary catalog: %d tools", len(ord))
	}
	n := 0
	for _, name := range ord {
		if strings.Contains(name, "recheck") || strings.Contains(name, "steering") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d tools name the recheck", n)
	}
	// a view changes no catalog
	if with := w.with(w.view("1.1.0")).toolNames(); !slices.Equal(with, ord) {
		t.Fatal("a steering view changes the catalog")
	}
	for _, d := range w.ord.Tools() {
		if d.Name == "attempt_steering_recheck" {
			if d.Parameters["additionalProperties"] != false || fmt.Sprint(d.Parameters["required"]) != "[fd sdd payload]" || d.Namespace != "vault" {
				t.Fatalf("definition: %v", d.Parameters)
			}
		}
	}
	// archived: the same answer as attempt_review for the same arguments
	d := newFakeDerivedMCP()
	d.archived["sdd:"+recFD+"/"+rsSDD] = true
	p := w.with(w.view("1.1.0"))
	p.dv = d
	recheck := w.recheck(p, w.payload("1.1.0"))
	review := call(t, p, "attempt_review", kv("fd", recFD, "sdd", rsSDD, "payload", w.review(rsSDD, "a-1", 2, "accept", w.report)))
	if !recheck.isError || !review.isError || recheck.code != review.code {
		t.Fatalf("archived SDD: recheck %v, review %v", recheck.data, review.data)
	}
}

// A6: attempt_get carries steering_verification; every status is reachable
// through the surface; attempt_list is unchanged.
func TestAttemptGetCarriesSteeringVerification(t *testing.T) {
	w := newRecheckWorld(t)
	// an SDD without a steering record, for not-applicable
	w.createSDD(recFD, "SDD-002")
	w.readySDD(recFD, "SDD-002")
	w.open("SDD-002", "b-1", nil)

	p := w.with(w.view("1.1.0"))
	if got := w.status(w.ord, rsSDD, "a-1"); got != nil {
		t.Fatalf("no selection: %v", got)
	}
	if got := w.status(p, "SDD-002", "b-1"); got != contract.SteeringNotApplicable {
		t.Fatalf("no steering record: %v", got)
	}
	if got := w.status(p, rsSDD, "a-1"); got != contract.SteeringRecheckRequired {
		t.Fatalf("upgraded verify-only guide: %v", got)
	}
	if got := w.status(w.with(w.view("1.1.0", "implement", "verify")), rsSDD, "a-1"); got != contract.SteeringRebindRequired {
		t.Fatalf("phases moved: %v", got)
	}
	if got := w.status(w.with(contract.StaticSteering{Err: errors.New("resolver down")}), rsSDD, "a-1"); got != contract.SteeringUnknown {
		t.Fatalf("failed resolve: %v", got)
	}
	if got := w.status(w.with(w.view("1.0.0")), rsSDD, "a-1"); got != contract.SteeringCurrent {
		t.Fatalf("bound selection: %v", got)
	}
	res := mustOK(t, w.recheck(p, w.payload("1.1.0")))
	get := mustOK(t, call(t, p, "attempt_get", kv("fd", recFD, "sdd", rsSDD, "attempt_id", "a-1")))
	sv := get["steering_verification"].(map[string]any)
	rechecks := sv["rechecks"].([]any)
	if sv["status"] != contract.SteeringCurrent || len(rechecks) != 1 {
		t.Fatalf("after the recheck: %v", sv)
	}
	if r := rechecks[0].(map[string]any); r["file"] != res["file"] || r["sequence"] != float64(1) || r["sha256"] != res["record_sha256"] {
		t.Fatalf("stored recheck in the view: %v", r)
	}
	if rec := sv["record"].(map[string]any); rec["path"] != res["path"] || rec["sha256"] != res["record_sha256"] {
		t.Fatalf("deciding record: %v", rec)
	}
	guide := sv["guides"].([]any)[0].(map[string]any)
	if guide["pinned"].(map[string]any)["sha256"] != rsSHA(rsContent("1.0.0")) || guide["selected"].(map[string]any)["sha256"] != rsSHA(rsContent("1.1.0")) {
		t.Fatalf("pinned and selected digests: %v", guide)
	}
	// attempt_list does not depend on the selection
	list := mustOK(t, call(t, w.ord, "attempt_list", kv("fd", recFD, "sdd", rsSDD)))
	listWith := mustOK(t, call(t, p, "attempt_list", kv("fd", recFD, "sdd", rsSDD)))
	a, _ := contract.CanonicalOf(list)
	b, _ := contract.CanonicalOf(listWith)
	if string(a) != string(b) {
		t.Fatal("attempt_list depends on the steering selection")
	}
	// the other keys of attempt_get do not depend on it either
	plain := mustOK(t, call(t, w.ord, "attempt_get", kv("fd", recFD, "sdd", rsSDD, "attempt_id", "a-1")))
	delete(get, "steering_verification")
	a, _ = contract.CanonicalOf(plain)
	b, _ = contract.CanonicalOf(get)
	if string(a) != string(b) {
		t.Fatal("a steering selection changes another key of attempt_get")
	}
	// historical after finalization
	var decisionSHA string
	for _, r := range plain["records"].([]any) {
		if m := r.(map[string]any); m["file"] == "decision.json" {
			decisionSHA = m["sha256"].(string)
		}
	}
	mustOK(t, w.finalize(rsSDD, "a-1", decisionSHA))
	if got := w.status(p, rsSDD, "a-1"); got != contract.SteeringHistorical {
		t.Fatalf("finalized: %v", got)
	}
}

// The selection is fixed at construction: a provider built without one never
// gains one, and options given to an authoring provider are dropped.
func TestSteeringViewIsFixedAtConstruction(t *testing.T) {
	w := newRecheckWorld(t)
	view := w.view("1.1.0")
	p := w.with(view)
	env, err := p.env()
	if err != nil || env.Steering == nil {
		t.Fatalf("the provider lost its view: %v", err)
	}
	ops, err := p.recordsOps()
	if err != nil || ops.Kit.Env.Steering == nil {
		t.Fatalf("the records kit lost the view: %v", err)
	}
	if plain := NewVaultProvider(w.ord.store, ModeOrdinary, nil); plain.steering != nil {
		t.Fatal("a provider without the option holds a view")
	}
	if nilView := NewVaultProvider(w.ord.store, ModeOrdinary, nil, WithSteering(nil)); nilView.steering != nil {
		t.Fatal("WithSteering(nil) is a selection")
	}
}
