package mcp

import (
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
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

const recFD = "FD-ab1"

var (
	builderActor  = map[string]any{"kind": "agent", "name": "builder", "model": "m1"}
	reviewerRec   = map[string]any{"kind": "agent", "name": "reviewer"}
	leadActor     = map[string]any{"kind": "human", "name": "lead"}
	codeRevNone   = map[string]any{"vcs": "none", "commit": "", "dirty": false}
	recordToolSet = []string{"attempt_open", "attempt_report", "attempt_review", "attempt_decide", "sdd_finalize", "attempt_steering_recheck", "attempt_get", "attempt_list"}
)

// recWorld is a world with an approved FD and ready SDDs.
type recWorld struct {
	*world
}

func newRecWorld(t *testing.T, sdds ...string) *recWorld {
	t.Helper()
	w := newWorld(t)
	w.createFD(recFD)
	w.approveFD(recFD)
	if len(sdds) == 0 {
		sdds = []string{"SDD-001"}
	}
	for _, id := range sdds {
		w.createSDD(recFD, id)
		w.readySDD(recFD, id)
	}
	return &recWorld{w}
}

func (w *recWorld) rev(sdd string) string {
	r, _ := w.contractRev(sddRefArgs(recFD, sdd))
	return r
}

func (w *recWorld) openArgs(sdd, id string, more map[string]any) map[string]any {
	return merge(kv("fd", recFD, "sdd", sdd, "attempt_id", id, "contract_revision", w.rev(sdd), "actor", builderActor), more)
}

func (w *recWorld) open(sdd, id string, more map[string]any) map[string]any {
	w.t.Helper()
	return mustOK(w.t, call(w.t, w.ord, "attempt_open", w.openArgs(sdd, id, more)))
}

func (w *recWorld) report(sdd, id, outcome string) map[string]any {
	return map[string]any{
		"attempt": id, "contract_revision": w.rev(sdd), "actor": builderActor, "outcome": outcome, "code_revision": codeRevNone,
		"changes":     []any{map[string]any{"path": "internal/tasks/store.go", "change": "added"}},
		"environment": map[string]any{"os": "darwin", "arch": "arm64", "toolchains": []any{map[string]any{"name": "go", "version": "1.25.14"}}},
		"tests":       []any{map[string]any{"id": "T-1", "command": "go test ./...", "result": "pass", "evidence": "all green"}},
		"criteria":    []any{map[string]any{"id": "AC-1", "claim": "met", "evidence": "see tests"}},
		"decisions":   []any{}, "missing_evidence": []any{}, "deviations": []any{}, "problems": []any{},
		"escalations": []any{}, "artifacts": []any{},
	}
}

func (w *recWorld) review(sdd, id string, round int, verdict, reportSHA string) map[string]any {
	return map[string]any{
		"attempt": id, "round": float64(round), "actor": reviewerRec,
		"reviewed": map[string]any{"contract_revision": w.rev(sdd), "code_revision": codeRevNone, "report_sha256": reportSHA},
		"verdict":  verdict, "criteria": []any{map[string]any{"id": "AC-1", "verdict": "met", "evidence": "checked"}},
		"tests_rerun": []any{}, "findings": []any{}, "independence": map[string]any{"statement": "I did not write the change."},
	}
}

func decision(id, dec, reason string, rounds int) map[string]any {
	return map[string]any{"attempt": id, "decision": dec, "actor": leadActor, "human_approval": false, "reason": reason, "reviewed_rounds": float64(rounds)}
}

func (w *recWorld) payloadCall(tool, sdd string, payload map[string]any) toolResult {
	return call(w.t, w.ord, tool, kv("fd", recFD, "sdd", sdd, "payload", payload))
}

// accept drives one attempt of sdd to an accepted decision; it returns the decision digest.
func (w *recWorld) accept(sdd, id, supersedes string) string {
	w.t.Helper()
	more := map[string]any{}
	if supersedes != "" {
		more["supersedes"] = supersedes
	}
	w.open(sdd, id, more)
	rep := mustOK(w.t, w.payloadCall("attempt_report", sdd, w.report(sdd, id, "delivered")))
	mustOK(w.t, w.payloadCall("attempt_review", sdd, w.review(sdd, id, 1, "accept", rep["record_sha256"].(string))))
	dec := mustOK(w.t, w.payloadCall("attempt_decide", sdd, decision(id, "accepted", "", 1)))
	return dec["record_sha256"].(string)
}

func (w *recWorld) finalize(sdd, id, decisionSHA string) toolResult {
	return w.payloadCall("sdd_finalize", sdd, map[string]any{"attempt": id, "decision_sha256": decisionSHA, "contract_revision": w.rev(sdd),
		"actor": leadActor, "retrospective": map[string]any{"worked": "tests first", "didnt_work": "", "suggestions": ""}})
}

func TestRecordCatalog(t *testing.T) {
	t.Parallel()
	ord, _ := newProvider(t, ModeOrdinary)
	auth, _ := newProvider(t, ModeAuthoring)
	if got := names(ord.recordsTools()); !slices.Equal(got, recordToolSet) {
		t.Fatalf("record tools %v", got)
	}
	for _, d := range ord.recordsTools() {
		if d.Parameters["additionalProperties"] != false || d.Namespace != "vault" || strings.TrimSpace(d.Description) == "" {
			t.Errorf("%s: definition %v", d.Name, d.Parameters)
		}
		if slices.Contains(auth.toolNames(), d.Name) {
			t.Errorf("%s is in the authoring catalog", d.Name)
		}
	}
	wantTotal := 11 + len(contractSharedTools()) + len(contractOrdinaryTools()) + len(ord.recordsTools()) + len(ord.archiveTools())
	if got := len(ord.toolNames()); got != wantTotal {
		t.Fatalf("ordinary catalog %d, want %d", got, wantTotal)
	}
	if len(auth.toolNames()) != 20 {
		t.Fatalf("authoring catalog %d", len(auth.toolNames()))
	}
}

func TestRecordToolsAreUnknownInAuthoring(t *testing.T) {
	t.Parallel()
	auth, _ := initAuthoring(t)
	for _, n := range recordToolSet {
		if _, err := auth.Call(context.Background(), n, map[string]any{}); !errors.Is(err, ErrUnknownTool) {
			t.Errorf("%s in authoring: %v", n, err)
		}
		if res, handled, err := auth.dispatchRecords(context.Background(), n, args{}); res != nil || handled || err != nil {
			t.Errorf("%s: dispatchRecords handled in authoring", n)
		}
	}
}

func TestRecordToolSuccessPerTool(t *testing.T) {
	w := newRecWorld(t)
	open := w.open("SDD-001", "a-1", nil)
	if open["written"] != true || open["kind"] != "attempt" || open["sequence"] != float64(1) || open["attempt"] != "a-1" ||
		open["path"] != ".forgia/fd/FD-ab1/sdd/SDD-001/attempts/a-1/attempt.json" || len(open["bundle_sha256"].(string)) != 64 {
		t.Fatalf("open: %v", open)
	}
	rep := mustOK(t, w.payloadCall("attempt_report", "SDD-001", w.report("SDD-001", "a-1", "delivered")))
	if rep["written"] != true || rep["kind"] != "executor-report" || rep["file"] != "executor-report.json" {
		t.Fatalf("report: %v", rep)
	}
	rev := mustOK(t, w.payloadCall("attempt_review", "SDD-001", w.review("SDD-001", "a-1", 1, "accept", rep["record_sha256"].(string))))
	if rev["file"] != "review-01.json" || rev["record"].(map[string]any)["attestation"] != "recorded-claim" {
		t.Fatalf("review: %v", rev)
	}
	dec := mustOK(t, w.payloadCall("attempt_decide", "SDD-001", decision("a-1", "accepted", "", 1)))
	if dec["record"].(map[string]any)["bindings"] == nil {
		t.Fatalf("decide: %v", dec)
	}
	fin := mustOK(t, w.finalize("SDD-001", "a-1", dec["record_sha256"].(string)))
	if fin["file"] != "finalization.json" || fin["written"] != true {
		t.Fatalf("finalize: %v", fin)
	}
	get := mustOK(t, call(t, w.ord, "attempt_get", kv("fd", recFD, "sdd", "SDD-001", "attempt_id", "a-1")))
	if get["state"] != "accepted" || get["verified"] != true || len(get["reviews"].([]any)) != 1 {
		t.Fatalf("get: %v", get)
	}
	list := mustOK(t, call(t, w.ord, "attempt_list", kv("fd", recFD, "sdd", "SDD-001")))
	if list["verified"] != true || len(list["attempts"].([]any)) != 1 || list["finalization"] == nil {
		t.Fatalf("list: %v", list)
	}
}

func TestRecordToolArgumentErrors(t *testing.T) {
	w := newRecWorld(t)
	w.open("SDD-001", "a-1", nil)
	base := map[string]map[string]any{
		"attempt_open":   w.openArgs("SDD-001", "a-2", nil),
		"attempt_report": kv("fd", recFD, "sdd", "SDD-001", "payload", w.report("SDD-001", "a-1", "delivered")),
		"attempt_review": kv("fd", recFD, "sdd", "SDD-001", "payload", w.review("SDD-001", "a-1", 1, "accept", strings.Repeat("a", 64))),
		"attempt_decide": kv("fd", recFD, "sdd", "SDD-001", "payload", decision("a-1", "rejected", "no", 0)),
		"sdd_finalize":   kv("fd", recFD, "sdd", "SDD-001", "payload", map[string]any{"attempt": "a-1"}),
		"attempt_steering_recheck": kv("fd", recFD, "sdd", "SDD-001", "payload", map[string]any{"attempt": "a-1", "actor": reviewerRec,
			"reviewed": map[string]any{"contract_revision": w.rev("SDD-001"), "code_revision": codeRevNone, "report_sha256": strings.Repeat("a", 64)},
			"guides": []any{map[string]any{"package": "pcb-example", "document": "cad-review-checklist",
				"path": ".forgia/steering/pcb-example/1.1.0/guides/cad/review-checklist.md", "sha256": strings.Repeat("b", 64),
				"checks": []any{map[string]any{"id": "CHK-1", "result": "pass", "evidence": "checked"}}}}}),
		"attempt_get":  kv("fd", recFD, "sdd", "SDD-001", "attempt_id", "a-1"),
		"attempt_list": kv("fd", recFD, "sdd", "SDD-001"),
	}
	required := map[string][]string{
		"attempt_open": {"fd", "sdd", "attempt_id", "contract_revision", "actor"}, "attempt_report": {"fd", "sdd", "payload"},
		"attempt_review": {"fd", "sdd", "payload"}, "attempt_decide": {"fd", "sdd", "payload"}, "sdd_finalize": {"fd", "sdd", "payload"},
		"attempt_steering_recheck": {"fd", "sdd", "payload"},
		"attempt_get":              {"fd", "sdd", "attempt_id"}, "attempt_list": {"fd", "sdd"},
	}
	w.treeUnchanged(func() {
		for _, tool := range recordToolSet {
			// unknown key
			wantErr(t, call(t, w.ord, tool, merge(base[tool], kv("extra", 1))), "invalid_input")
			// every required argument missing
			for _, k := range required[tool] {
				bad := merge(base[tool], nil)
				delete(bad, k)
				wantErr(t, call(t, w.ord, tool, bad), "invalid_input")
			}
			// wrong types
			wantErr(t, call(t, w.ord, tool, merge(base[tool], kv("fd", 7))), "invalid_input")
			wantErr(t, call(t, w.ord, tool, merge(base[tool], kv("sdd", []any{}))), "invalid_input")
			wantErr(t, call(t, w.ord, tool, merge(base[tool], kv("fd", "bad id"))), "invalid_input")
		}
		wantErr(t, call(t, w.ord, "attempt_open", merge(base["attempt_open"], kv("actor", "me"))), "invalid_input")
		wantErr(t, call(t, w.ord, "attempt_open", merge(base["attempt_open"], kv("actor", kv("kind", "robot", "name", "x")))), "invalid_input")
		wantErr(t, call(t, w.ord, "attempt_open", merge(base["attempt_open"], kv("contract_revision", "xyz"))), "invalid_input")
		wantErr(t, call(t, w.ord, "attempt_open", merge(base["attempt_open"], kv("attempt_id", "A!"))), "invalid_input")
		wantErr(t, call(t, w.ord, "attempt_open", merge(base["attempt_open"], kv("bundle_sha256", 5))), "invalid_input")
		wantErr(t, call(t, w.ord, "attempt_open", merge(base["attempt_open"], kv("supersedes", 5))), "invalid_input")
		for _, tool := range []string{"attempt_report", "attempt_review", "attempt_decide", "sdd_finalize", "attempt_steering_recheck"} {
			wantErr(t, call(t, w.ord, tool, merge(base[tool], kv("payload", "text"))), "invalid_input")
			wantErr(t, call(t, w.ord, tool, merge(base[tool], kv("payload", map[string]any{}))), "invalid_input")
			wantErr(t, call(t, w.ord, tool, merge(base[tool], kv("actor", builderActor))), "invalid_input") // no top-level actor
		}
		tr := call(t, w.ord, "attempt_report", kv("fd", recFD, "sdd", "SDD-001", "payload", merge(w.report("SDD-001", "a-1", "delivered"), kv("n", 1.5))))
		wantErr(t, tr, "invalid_input")
		if !strings.Contains(errMsg(tr), "number_not_integer") {
			t.Errorf("float: %s", errMsg(tr))
		}
		wantErr(t, call(t, w.ord, "attempt_get", merge(base["attempt_get"], kv("attempt_id", "zz"))), "invalid_input")
		wantErr(t, call(t, w.ord, "attempt_get", merge(base["attempt_get"], kv("attempt_id", ""))), "invalid_input")
	})
}

func TestRecordToolPreconditions(t *testing.T) {
	w := newRecWorld(t, "SDD-001", "SDD-002")
	rule := func(tr toolResult, code, want string) {
		t.Helper()
		wantErr(t, tr, code)
		if !hasRule(tr, want) {
			t.Fatalf("rules %v, want %s", ruleOf(tr), want)
		}
	}
	// open
	w.open("SDD-001", "a-1", nil)
	rule(call(t, w.ord, "attempt_open", w.openArgs("SDD-001", "a-2", kv("supersedes", "a-1"))), "precondition_failed", "attempt_undecided")
	stale := w.openArgs("SDD-002", "b-1", kv("contract_revision", strings.Repeat("0", 64)))
	rule(call(t, w.ord, "attempt_open", stale), "conflict", "contract_revision_stale")
	rule(call(t, w.ord, "attempt_open", w.openArgs("SDD-002", "b-1", kv("bundle_sha256", strings.Repeat("0", 64)))), "conflict", "bundle_mismatch")
	// a not-ready SDD
	nr := newWorld(t)
	nr.createFD(recFD)
	nr.approveFD(recFD)
	nr.createSDD(recFD, "SDD-001")
	cur, _ := nr.contractRev(sddRefArgs(recFD, "SDD-001"))
	tr := call(t, nr.ord, "attempt_open", kv("fd", recFD, "sdd", "SDD-001", "attempt_id", "c-1", "contract_revision", cur, "actor", builderActor))
	wantErr(t, tr, "precondition_failed")
	if !hasRule(tr, "sdd_not_ready") {
		t.Fatalf("rules %v", ruleOf(tr))
	}
	// report
	rule(w.payloadCall("attempt_report", "SDD-002", w.report("SDD-002", "zz-1", "delivered")), "precondition_failed", "attempt_missing")
	incomplete := w.report("SDD-001", "a-1", "delivered")
	incomplete["criteria"] = []any{}
	rule(w.payloadCall("attempt_report", "SDD-001", incomplete), "precondition_failed", "criteria_incomplete")
	// review
	rule(w.payloadCall("attempt_review", "SDD-001", w.review("SDD-001", "a-1", 1, "accept", strings.Repeat("a", 64))), "precondition_failed", "report_missing")
	rep := mustOK(t, w.payloadCall("attempt_report", "SDD-001", w.report("SDD-001", "a-1", "delivered")))
	self := w.review("SDD-001", "a-1", 1, "accept", rep["record_sha256"].(string))
	self["actor"] = builderActor
	rule(w.payloadCall("attempt_review", "SDD-001", self), "precondition_failed", "reviewer_not_independent")
	rule(w.payloadCall("attempt_review", "SDD-001", w.review("SDD-001", "a-1", 3, "accept", rep["record_sha256"].(string))), "precondition_failed", "round_gap")
	// decide
	rule(w.payloadCall("attempt_decide", "SDD-001", decision("a-1", "rejected", "", 0)), "precondition_failed", "reason_required")
	rule(w.payloadCall("attempt_decide", "SDD-001", decision("a-1", "accepted", "", 1)), "precondition_failed", "reviews_changed")
	rule(w.payloadCall("attempt_decide", "SDD-001", decision("a-1", "accepted", "", 0)), "precondition_failed", "review_not_accept")
	// finalize
	rule(w.finalize("SDD-001", "a-1", strings.Repeat("a", 64)), "precondition_failed", "decision_missing")
	// conflict at the identical-payload check: a differing report
	wantErr(t, w.payloadCall("attempt_report", "SDD-001", w.report("SDD-001", "a-1", "failed")), "conflict")
	// invalid payload is invalid_input with details
	bad := w.report("SDD-001", "a-1", "delivered")
	bad["outcome"] = "done"
	wantErr(t, w.payloadCall("attempt_report", "SDD-001", bad), "invalid_input")
}

func TestRecordErrorEnvelopeCarriesIssueDetails(t *testing.T) {
	w := newRecWorld(t)
	w.open("SDD-001", "a-1", nil)
	// policy_denied with details (a secret in free text), never echoing the text
	secret := "sk-" + "abcdefghijklmnopqrstuvwx"
	rep := w.report("SDD-001", "a-1", "delivered")
	rep["problems"] = []any{"the key " + secret + " leaked"}
	w.treeUnchanged(func() {
		tr := w.payloadCall("attempt_report", "SDD-001", rep)
		wantErr(t, tr, "policy_denied")
		if !hasRule(tr, "secret_detected") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
		raw, _ := json.Marshal(tr.data)
		if strings.Contains(string(raw), secret) {
			t.Fatal("the secret was echoed")
		}
		d := tr.data["error"].(map[string]any)["details"].([]any)[0].(map[string]any)
		if d["path"] != "#/problems/0" || d["repair"] == "" || len(d) != 4 {
			t.Fatalf("detail %v", d)
		}
	})
	// an artifact uri carrying a secret is secret_detected (checkpoint C decision 1)
	rep = w.report("SDD-001", "a-1", "delivered")
	rep["artifacts"] = []any{map[string]any{"uri": "https://example.org/log?k=" + secret, "sha256": strings.Repeat("c", 64), "description": "log"}}
	tr := w.payloadCall("attempt_report", "SDD-001", rep)
	wantErr(t, tr, "policy_denied")
	if !hasRule(tr, "secret_detected") || strings.Contains(fmt.Sprint(tr.data), secret) {
		t.Fatalf("uri scan: %v", tr.data)
	}
	// http scheme is invalid_input uri_scheme
	rep["artifacts"] = []any{map[string]any{"uri": "http://example.org/log", "sha256": strings.Repeat("c", 64), "description": "log"}}
	tr = w.payloadCall("attempt_report", "SDD-001", rep)
	wantErr(t, tr, "invalid_input")
	if !hasRule(tr, "uri_scheme") {
		t.Fatalf("rules %v", ruleOf(tr))
	}
	// a conflict-class sole blocker is code conflict with details
	tr = call(t, w.ord, "attempt_open", w.openArgs("SDD-001", "a-1", kv("contract_revision", strings.Repeat("0", 64))))
	// identical payload check cannot match (revision differs): a-1 exists with another payload
	wantErr(t, tr, "conflict")
}

// TestAttemptOpenAfterContractUpdateIsApprovalStale pins the exact blocker: a
// contract update of a ready SDD leaves it planned with approval_stale.
func TestAttemptOpenAfterContractUpdateIsApprovalStale(t *testing.T) {
	w := newRecWorld(t, "SDD-001")
	doc := sddContract(recFD, "SDD-001")
	doc["goal"] = "Changed after ready."
	mustOK(t, call(t, w.ord, "contract_update", merge(sddRefArgs(recFD, "SDD-001"), kv("contract", doc, "expected_revision", w.rev("SDD-001"), "actor", leadActor))))
	tr := call(t, w.ord, "attempt_open", w.openArgs("SDD-001", "a-1", nil))
	wantErr(t, tr, "precondition_failed")
	if got := ruleOf(tr); !slices.Equal(got, []string{"approval_stale"}) {
		t.Fatalf("rules %v, want exactly [approval_stale]", got)
	}
}

func TestErrorBodyMapsIssueErrors(t *testing.T) {
	is := []contract.Issue{
		{Rule: "r1", Severity: contract.SeverityError, Path: "p", Pointer: "/x", Message: "m1", Repair: "fix"},
		{Rule: "r2", Severity: contract.SeverityError, Message: "m2"},
	}
	for _, code := range []vault.ErrorCode{vault.CodeConflict, vault.CodePolicyDenied, vault.CodeInvalidInput, vault.CodePreconditionFailed} {
		c, msg, details, known := ErrorBody(fmt.Errorf("wrapped: %w", &records.IssueError{Code: code, Details: is}))
		if c != code || !known || msg != "m1 (+1 more)" || len(details) != 2 || details[0]["path"] != "p#/x" || details[1]["rule"] != "r2" {
			t.Errorf("%s: %v %q %v", code, c, msg, details)
		}
	}
	// no details: the unwrapped vault error of the same code
	for _, code := range []vault.ErrorCode{vault.CodeConflict, vault.CodePolicyDenied, vault.CodeInvalidInput, vault.CodePreconditionFailed} {
		for _, err := range []error{&records.IssueError{Code: code}, fmt.Errorf("wrapped: %w", &records.IssueError{Code: code})} {
			c, msg, d, known := ErrorBody(err)
			if c != code || msg != string(code) || d != nil || !known {
				t.Errorf("empty %s: %v %q %v %v", code, c, msg, d, known)
			}
		}
	}
	// a PreconditionError still wins as before
	c, _, _, _ := ErrorBody(&contract.PreconditionError{Details: is})
	if c != vault.CodePreconditionFailed {
		t.Errorf("precondition: %v", c)
	}
}

func TestRecordIdenticalRepeatIsStableAndTreeUnchanged(t *testing.T) {
	w := newRecWorld(t)
	first := w.open("SDD-001", "a-1", nil)
	rep := w.report("SDD-001", "a-1", "delivered")
	r1 := mustOK(t, w.payloadCall("attempt_report", "SDD-001", rep))
	w.treeUnchanged(func() {
		again := mustOK(t, call(t, w.ord, "attempt_open", w.openArgs("SDD-001", "a-1", nil)))
		if again["written"] != false || again["record_sha256"] != first["record_sha256"] || again["recorded_at"] != first["recorded_at"] {
			t.Fatalf("open repeat: %v", again)
		}
		r2 := mustOK(t, w.payloadCall("attempt_report", "SDD-001", rep))
		if r2["written"] != false || r2["record_sha256"] != r1["record_sha256"] {
			t.Fatalf("report repeat: %v", r2)
		}
	})
}

// With the wiring the derived statuses become reachable (O-1).
func TestRecordsWiringReachesDerivedStatuses(t *testing.T) {
	w := newRecWorld(t, "SDD-001", "SDD-002")
	status := func(kind, id string, fd string) string {
		ref := fdRefArgs(id)
		if kind == "sdd" {
			ref = sddRefArgs(fd, id)
		}
		return mustOK(t, call(t, w.ord, "contract_get", ref))["status"].(map[string]any)["value"].(string)
	}
	if got := status("sdd", "SDD-001", recFD); got != "ready" {
		t.Fatalf("before: %s", got)
	}
	w.open("SDD-001", "a-1", nil)
	if got := status("sdd", "SDD-001", recFD); got != "in-progress" {
		t.Fatalf("open: %s", got)
	}
	if got := status("fd", recFD, ""); got != "in-progress" {
		t.Fatalf("FD after open: %s", got)
	}
	rep := mustOK(t, w.payloadCall("attempt_report", "SDD-001", w.report("SDD-001", "a-1", "delivered")))
	mustOK(t, w.payloadCall("attempt_review", "SDD-001", w.review("SDD-001", "a-1", 1, "accept", rep["record_sha256"].(string))))
	dec := mustOK(t, w.payloadCall("attempt_decide", "SDD-001", decision("a-1", "accepted", "", 1)))
	if got := status("sdd", "SDD-001", recFD); got != "accepted" {
		t.Fatalf("accepted: %s", got)
	}
	mustOK(t, w.finalize("SDD-001", "a-1", dec["record_sha256"].(string)))
	if got := status("sdd", "SDD-001", recFD); got != "finalized" {
		t.Fatalf("finalized: %s", got)
	}
	// the second SDD
	d2 := w.accept("SDD-002", "b-1", "")
	if got := status("fd", recFD, ""); got == "complete" {
		t.Fatalf("FD complete with SDD-002 not finalized")
	}
	mustOK(t, w.finalize("SDD-002", "b-1", d2))
	if got := status("fd", recFD, ""); got != "complete" {
		t.Fatalf("FD: %s", got)
	}
	// lifecycle_set closed succeeds after all SDDs are finalized
	lr := w.lifecycleRev(fdRefArgs(recFD))
	mustOK(t, call(t, w.ord, "lifecycle_set", merge(fdRefArgs(recFD), kv("to", "closed", "expected_revision", lr, "actor", plannerActor))))
	if got := status("fd", recFD, ""); got != "closed" {
		t.Fatalf("FD closed: %s", got)
	}
}

// A contract change after acceptance leaves the SDD in-progress and finalize
// refuses with contract_changed.
func TestRecordsAcceptedThenContractChanged(t *testing.T) {
	w := newRecWorld(t)
	dsha := w.accept("SDD-001", "a-1", "")
	cur, md := w.contractRev(sddRefArgs(recFD, "SDD-001"))
	changed := sddContract(recFD, "SDD-001")
	changed["goal"] = "Persist tasks, revised."
	mustOK(t, call(t, w.ord, "contract_update", merge(sddRefArgs(recFD, "SDD-001"), kv("contract", changed, "expected_revision", cur,
		"expected_markdown_revision", md, "actor", plannerActor))))
	got := mustOK(t, call(t, w.ord, "contract_get", sddRefArgs(recFD, "SDD-001")))["status"].(map[string]any)["value"]
	if got != "in-progress" {
		t.Fatalf("status %v", got)
	}
	tr := call(t, w.ord, "sdd_finalize", kv("fd", recFD, "sdd", "SDD-001", "payload", map[string]any{
		"attempt": "a-1", "decision_sha256": dsha, "contract_revision": cur, "actor": leadActor,
		"retrospective": map[string]any{"worked": "x", "didnt_work": "", "suggestions": ""}}))
	wantErr(t, tr, "precondition_failed")
	if !hasRule(tr, "contract_changed") {
		t.Fatalf("rules %v", ruleOf(tr))
	}
}

// A corrupt SDD fails closed while the other SDDs keep listing.
func TestRecordsCorruptSDDDoesNotStopListings(t *testing.T) {
	w := newRecWorld(t, "SDD-001", "SDD-002")
	w.open("SDD-001", "a-1", nil)
	w.open("SDD-002", "b-1", nil)
	rel := filepath.Join(w.root, ".forgia/fd/FD-ab1/sdd/SDD-001/attempts/a-1/attempt.json")
	if err := os.WriteFile(rel, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := mustOK(t, call(t, w.ord, "sdd_list", kv("fd", recFD)))
	if n := len(list["sdds"].([]any)); n != 2 {
		t.Fatalf("sdd_list: %v", list)
	}
	st := mustOK(t, call(t, w.ord, "status", kv()))
	if st == nil {
		t.Fatal("status")
	}
	al := mustOK(t, call(t, w.ord, "attempt_list", kv("fd", recFD, "sdd", "SDD-001")))
	if al["verified"] != false || al["attempts"].([]any)[0].(map[string]any)["state"] != "invalid" {
		t.Fatalf("attempt_list: %v", al)
	}
	ok := mustOK(t, call(t, w.ord, "attempt_list", kv("fd", recFD, "sdd", "SDD-002")))
	if ok["verified"] != true {
		t.Fatalf("the other SDD must verify: %v", ok)
	}
	// writes on the corrupt SDD are refused
	tr := w.payloadCall("attempt_report", "SDD-001", w.report("SDD-001", "a-1", "delivered"))
	wantErr(t, tr, "precondition_failed")
}

func TestRecordsProviderKitCompilesOnce(t *testing.T) {
	w := newRecWorld(t)
	a, err := w.ord.recordSchemas()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := w.ord.recordSchemas()
	if a != b {
		t.Fatal("the record schemas are compiled once per provider")
	}
	if _, ok := w.ord.derived().(*records.Derived); !ok {
		t.Fatalf("derived() is %T", w.ord.derived())
	}
	w.ord.dv = newFakeDerivedMCP()
	if _, ok := w.ord.derived().(*fakeDerivedMCP); !ok {
		t.Fatal("the test seam must win")
	}
	bd := brokenDerived{err: errors.New("boom")}
	if _, err := bd.AttemptsPresent("a", "b"); err == nil {
		t.Fatal("broken derived fails closed")
	}
	if _, _, _, err := bd.Archived("x"); err == nil {
		t.Fatal("broken derived fails closed")
	}
	for _, f := range []func() (bool, error){
		func() (bool, error) { return bd.UndecidedAttempt("a", "b") },
		func() (bool, error) { return bd.AcceptedFor("a", "b", "c") },
		func() (bool, error) { return bd.Finalized("a", "b") },
	} {
		if _, err := f(); err == nil {
			t.Fatal("broken derived fails closed")
		}
	}
}

// RecordsOps.Render and Repair are the CLI entry points (no MCP tool).
func TestRecordsOpsRenderAndRepair(t *testing.T) {
	w := newRecWorld(t)
	w.open("SDD-001", "a-1", nil)
	ops, err := w.ord.recordsOps()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r, err := ops.Render(ctx, recFD, "SDD-001")
	if err != nil || r["written"] != false || r["path"] != ".forgia/fd/FD-ab1/sdd/SDD-001/WORKLOG.md" {
		t.Fatalf("render of a current view: %v %v", r, err)
	}
	wl := filepath.Join(w.root, ".forgia/fd/FD-ab1/sdd/SDD-001/WORKLOG.md")
	if err := os.WriteFile(wl, []byte("hand edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err = ops.Render(ctx, recFD, "SDD-001"); err != nil || r["written"] != true || r["replaced_sha256"] == nil {
		t.Fatalf("render of a stale view: %v %v", r, err)
	}
	rep, err := ops.Repair(ctx, recFD, "SDD-001")
	if err != nil || len(rep["removed"].([]any)) != 0 {
		t.Fatalf("repair is a no-op on a clean tree: %v %v", rep, err)
	}
	if _, err := ops.Show(ctx, recFD, "SDD-001", "a-1"); err != nil {
		t.Fatal(err)
	}
}
