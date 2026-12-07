package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func envText(t *testing.T, env map[string]any) (map[string]any, bool) {
	t.Helper()
	text := env["content"].([]map[string]any)[0]["text"].(string)
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatalf("not JSON: %s", text)
	}
	isErr, _ := env["isError"].(bool)
	return m, isErr
}

func TestPreconditionEnvelope(t *testing.T) {
	issues := func(n int) []contract.Issue {
		var out []contract.Issue
		for i := 0; i < n; i++ {
			out = append(out, contract.Issue{Rule: fmt.Sprintf("rule_%02d", i), Severity: contract.SeverityError,
				Path: ".forgia/fd/FD-1/FD-1.json", Pointer: fmt.Sprintf("/p/%d", i), Message: fmt.Sprintf("message %d", i), Repair: "fix it"})
		}
		return out
	}
	t.Run("one detail", func(t *testing.T) {
		m, isErr := envText(t, errorEnvelope(&contract.PreconditionError{Details: issues(1)}))
		e := m["error"].(map[string]any)
		d := e["details"].([]any)[0].(map[string]any)
		if !isErr || e["code"] != "precondition_failed" || e["message"] != "message 0" {
			t.Fatalf("envelope: %v", m)
		}
		if d["rule"] != "rule_00" || d["path"] != ".forgia/fd/FD-1/FD-1.json#/p/0" || d["message"] != "message 0" || d["repair"] != "fix it" || len(d) != 4 {
			t.Fatalf("detail: %v", d)
		}
	})
	t.Run("more", func(t *testing.T) {
		m, _ := envText(t, errorEnvelope(&contract.PreconditionError{Details: issues(3)}))
		e := m["error"].(map[string]any)
		ds := e["details"].([]any)
		if e["message"] != "message 0 (+2 more)" || len(ds) != 3 || ds[2].(map[string]any)["rule"] != "rule_02" {
			t.Fatalf("envelope: %v", m)
		}
	})
	t.Run("cap at 50 and order kept", func(t *testing.T) {
		m, _ := envText(t, errorEnvelope(&contract.PreconditionError{Details: issues(70)}))
		e := m["error"].(map[string]any)
		ds := e["details"].([]any)
		if len(ds) != 50 || ds[49].(map[string]any)["rule"] != "rule_49" || e["message"] != "message 0 (+69 more)" {
			t.Fatalf("cap: %d %v", len(ds), e["message"])
		}
	})
	t.Run("empty repair stays empty and a path without pointer is the path", func(t *testing.T) {
		m, _ := envText(t, errorEnvelope(&contract.PreconditionError{Details: []contract.Issue{{Rule: "r", Path: "p", Message: "m"}}}))
		d := m["error"].(map[string]any)["details"].([]any)[0].(map[string]any)
		if d["repair"] != "" || d["path"] != "p" {
			t.Fatalf("detail: %v", d)
		}
	})
	t.Run("wrapped precondition error is found", func(t *testing.T) {
		wrapped := fmt.Errorf("outer: %w", &contract.PreconditionError{Details: issues(1)})
		m, _ := envText(t, errorEnvelope(wrapped))
		if m["error"].(map[string]any)["code"] != "precondition_failed" {
			t.Fatalf("wrapped: %v", m)
		}
	})
	t.Run("an empty precondition error is a plain classified error", func(t *testing.T) {
		m, _ := envText(t, errorEnvelope(&contract.PreconditionError{}))
		e := m["error"].(map[string]any)
		if e["code"] != "precondition_failed" || e["details"] != nil {
			t.Fatalf("empty: %v", m)
		}
	})
	t.Run("no content leak: only the issue fields are copied", func(t *testing.T) {
		secret := "TOP-SECRET-CONTENT"
		err := &contract.PreconditionError{Details: []contract.Issue{{Rule: "r", Path: ".forgia/fd/FD-1/FD-1.json", Message: "a bounded message"}}}
		raw, _ := json.Marshal(errorEnvelope(fmt.Errorf("%s: %w", secret, err)))
		if strings.Contains(string(raw), secret) {
			t.Fatal("the wrapping text must not reach the client")
		}
	})
}

func TestNonContractErrorsKeepTheV08Envelope(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{vault.Errorf(vault.CodeInvalidInput, "bad %s", "thing"), `{"error":{"code":"invalid_input","message":"bad thing"}}`},
		{vault.Errorf(vault.CodeConflict, "taken"), `{"error":{"code":"conflict","message":"taken"}}`},
		{vault.Errorf(vault.CodePolicyDenied, "denied"), `{"error":{"code":"policy_denied","message":"denied"}}`},
		{fmt.Errorf("boom"), `{"error":{"code":"io_error","message":"internal error"}}`},
	}
	for _, tc := range cases {
		env := errorEnvelope(tc.err)
		text := env["content"].([]map[string]any)[0]["text"].(string)
		if text != tc.want || env["isError"] != true {
			t.Errorf("got %s want %s", text, tc.want)
		}
	}
	code, msg, details, known := ErrorBody(fmt.Errorf("x"))
	if code != vault.CodeIO || msg != "internal error" || details != nil || known {
		t.Fatalf("ErrorBody unclassified: %v %v %v %v", code, msg, details, known)
	}
}

// --- the nine contract tools ---

func kv(pairs ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(pairs); i += 2 {
		m[pairs[i].(string)] = pairs[i+1]
	}
	return m
}

func fdRefArgs(id string) map[string]any { return kv("kind", "fd", "id", id) }
func sddRefArgs(fd, id string) map[string]any {
	return kv("kind", "sdd", "fd", fd, "id", id)
}

func merge(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func errMsg(tr toolResult) string {
	e, _ := tr.data["error"].(map[string]any)
	m, _ := e["message"].(string)
	return m
}

func ruleOf(tr toolResult) []string {
	e, _ := tr.data["error"].(map[string]any)
	var out []string
	for _, d := range e["details"].([]any) {
		out = append(out, d.(map[string]any)["rule"].(string))
	}
	return out
}

func hasRule(tr toolResult, rule string) bool {
	for _, r := range ruleOf(tr) {
		if r == rule {
			return true
		}
	}
	return false
}

// lifecycleRev reads the current lifecycle revision through the tool.
func (w *world) lifecycleRev(ref map[string]any) string {
	w.t.Helper()
	return mustOK(w.t, call(w.t, w.ord, "lifecycle_get", ref))["lifecycle_revision"].(string)
}

func (w *world) contractRev(ref map[string]any) (string, string) {
	w.t.Helper()
	v := mustOK(w.t, call(w.t, w.ord, "contract_get", ref))
	return v["contract_revision"].(string), v["markdown_revision"].(string)
}

func (w *world) readySDD(fd, id string) {
	w.t.Helper()
	ref := sddRefArgs(fd, id)
	mustOK(w.t, call(w.t, w.ord, "lifecycle_set", merge(ref, kv("to", "ready", "expected_revision", w.lifecycleRev(ref), "actor", plannerActor))))
}

// treeUnchanged runs fn and asserts that the project tree did not change.
func (w *world) treeUnchanged(fn func()) {
	w.t.Helper()
	before := treeDigest(w.t, w.root)
	fn()
	if treeDigest(w.t, w.root) != before {
		w.t.Fatal("the tree changed")
	}
}

func createArgs(ref map[string]any, doc map[string]any) map[string]any {
	return merge(ref, kv("contract", doc, "rationale", "Why.", "actor", plannerActor))
}

func TestContractCreate(t *testing.T) {
	t.Run("FD success in both modes", func(t *testing.T) {
		for _, mode := range []string{"ordinary", "authoring"} {
			w := newWorld(t)
			p := w.modes()[mode]
			r := mustOK(t, call(t, p, "contract_create", createArgs(fdRefArgs("FD-ab1"), fdContract("FD-ab1"))))
			if r["written"] != true || r["layout"] != "paired" || r["kind"] != "fd" || r["id"] != "FD-ab1" ||
				r["path"] != ".forgia/fd/FD-ab1/FD-ab1.json" || r["markdown_path"] != ".forgia/fd/FD-ab1/FD-ab1.md" ||
				r["author"] != "planner" || r["status"].(map[string]any)["value"] != "planned" {
				t.Fatalf("%s: %v", mode, r)
			}
			if !strings.Contains(r["markdown"].(string), "Why.") || len(r["issues"].([]any)) != 0 {
				t.Fatalf("%s: %v", mode, r)
			}
		}
	})
	t.Run("SDD success under an approved FD, authoring too", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ab1")
		w.approveFD("FD-ab1")
		r := mustOK(t, call(t, w.auth, "contract_create", createArgs(sddRefArgs("FD-ab1", "SDD-001"), sddContract("FD-ab1", "SDD-001"))))
		if r["kind"] != "sdd" || r["fd"] != "FD-ab1" || r["written"] != true {
			t.Fatalf("%v", r)
		}
	})
	t.Run("idempotent repeat and different input", func(t *testing.T) {
		w := newWorld(t)
		a := createArgs(fdRefArgs("FD-ab1"), fdContract("FD-ab1"))
		first := mustOK(t, call(t, w.ord, "contract_create", a))
		w.treeUnchanged(func() {
			again := mustOK(t, call(t, w.ord, "contract_create", a))
			if again["written"] != false || again["contract_revision"] != first["contract_revision"] {
				t.Fatalf("repeat: %v", again)
			}
			other := fdContract("FD-ab1")
			other["goal"] = "A different goal."
			wantErr(t, call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-ab1"), other)), "conflict")
		})
	})
	t.Run("strict arguments", func(t *testing.T) {
		w := newWorld(t)
		ok := createArgs(fdRefArgs("FD-ab1"), fdContract("FD-ab1"))
		w.treeUnchanged(func() {
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("extra", 1))), "invalid_input")
			for _, k := range []string{"kind", "id", "contract", "rationale", "actor"} {
				bad := merge(ok, nil)
				delete(bad, k)
				wantErr(t, call(t, w.ord, "contract_create", bad), "invalid_input")
			}
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("contract", "text"))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("actor", "me"))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("actor", kv("kind", "robot", "name", "x")))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("actor", kv("kind", "agent")))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("actor", kv("kind", "agent", "name", "x", "uid", "1")))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("actor", kv("kind", "agent", "name", 7)))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("kind", "fd", "fd", "FD-x"))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("kind", "other"))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("rationale", ""))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("id", 5))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", createArgs(kv("kind", "sdd", "id", "SDD-001"), sddContract("FD-ab1", "SDD-001"))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_create", merge(ok, kv("id", "bad id"))), "invalid_input")
		})
	})
	t.Run("number bounds", func(t *testing.T) {
		w := newWorld(t)
		withExt := func(id string, n any) map[string]any {
			d := fdContract(id)
			d["extensions"] = map[string]any{"example.org": map[string]any{"k": n}}
			return d
		}
		w.treeUnchanged(func() {
			for _, bad := range []any{float64(9007199254740992), 1.5, float64(-9007199254740992), float64(1e300)} {
				tr := call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-nb1"), withExt("FD-nb1", bad)))
				wantErr(t, tr, "invalid_input")
				if !strings.Contains(errMsg(tr), "number_not_integer") {
					t.Fatalf("%v: %s", bad, errMsg(tr))
				}
			}
		})
		r := mustOK(t, call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-nb2"), withExt("FD-nb2", float64(9007199254740991)))))
		if !strings.Contains(string(mustJSON(r["contract"])), "9007199254740991") {
			t.Fatalf("exact integer lost: %v", r["contract"])
		}
		mustOK(t, call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-nb3"), withExt("FD-nb3", float64(-3)))))
	})
	t.Run("html is not escaped", func(t *testing.T) {
		w := newWorld(t)
		d := fdContract("FD-ht1")
		d["goal"] = "a < b && c > d"
		r := mustOK(t, call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-ht1"), d)))
		raw, _ := os.ReadFile(filepath.Join(w.root, ".forgia/fd/FD-ht1/FD-ht1.json"))
		if !strings.Contains(string(raw), "a < b && c > d") || r["contract"].(map[string]any)["goal"] != "a < b && c > d" {
			t.Fatalf("stored: %s", raw)
		}
	})
	t.Run("preconditions", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ab1")
		// The parent is not approved.
		tr := call(t, w.ord, "contract_create", createArgs(sddRefArgs("FD-ab1", "SDD-001"), sddContract("FD-ab1", "SDD-001")))
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "fd_not_approved") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
		w.approveFD("FD-ab1")
		// An SDD that the FD does not plan.
		tr = call(t, w.ord, "contract_create", createArgs(sddRefArgs("FD-ab1", "SDD-009"), sddContract("FD-ab1", "SDD-009")))
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "sdd_not_planned") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
		// A schema violation.
		bad := fdContract("FD-ab2")
		delete(bad, "goal")
		tr = call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-ab2"), bad))
		wantErr(t, tr, "precondition_failed")
		if _, err := os.Stat(filepath.Join(w.root, ".forgia/fd/FD-ab2")); err == nil {
			t.Fatal("a refused create must leave no folder")
		}
		// An unreadable guideline.
		g := fdContract("FD-ab3")
		g["guidelines"] = []any{map[string]any{"path": ".forgia/missing.yaml", "applies": "all"}}
		wantErr(t, call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-ab3"), g)), "precondition_failed")
		// The oversize input.
		big := fdContract("FD-ab4")
		big["goal"] = strings.Repeat("x", contract.MaxContractBytes+10)
		wantErr(t, call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-ab4"), big)), "precondition_failed")
	})
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestContractGetValidateAndLifecycleGet(t *testing.T) {
	w := newWorld(t)
	w.createFD("FD-ab1")
	w.approveFD("FD-ab1")
	w.createSDD("FD-ab1", "SDD-001")
	for _, mode := range []string{"ordinary", "authoring"} {
		p := w.modes()[mode]
		g := mustOK(t, call(t, p, "contract_get", fdRefArgs("FD-ab1")))
		if g["status"].(map[string]any)["value"] != "approved" || g["contract"].(map[string]any)["id"] != "FD-ab1" ||
			g["markdown"] == "" || g["lifecycle_revision"] == "" || len(g["warnings"].([]any)) != 0 {
			t.Fatalf("%s: get %v", mode, g)
		}
		s := mustOK(t, call(t, p, "contract_get", sddRefArgs("FD-ab1", "SDD-001")))
		if s["fd"] != "FD-ab1" || s["status"].(map[string]any)["value"] != "planned" {
			t.Fatalf("%s: get SDD %v", mode, s)
		}
		v := mustOK(t, call(t, p, "contract_validate", fdRefArgs("FD-ab1")))
		if v["valid"] != true || v["stale"] != false || len(v["limitations"].([]any)) == 0 {
			t.Fatalf("%s: validate %v", mode, v)
		}
		vs := mustOK(t, call(t, p, "contract_validate", sddRefArgs("FD-ab1", "SDD-001")))
		if vs["valid"] != true {
			t.Fatalf("%s: validate SDD %v", mode, vs)
		}
		lc := mustOK(t, call(t, p, "lifecycle_get", fdRefArgs("FD-ab1")))
		if lc["stored_status"] != "approved" || lc["bound"] != true || len(lc["history"].([]any)) != 2 || lc["author"] != "planner" {
			t.Fatalf("%s: lifecycle %v", mode, lc)
		}
		for _, tool := range []string{"contract_get", "contract_validate", "lifecycle_get"} {
			wantErr(t, call(t, p, tool, merge(fdRefArgs("FD-ab1"), kv("extra", true))), "invalid_input")
			wantErr(t, call(t, p, tool, kv("kind", "fd")), "invalid_input")
			wantErr(t, call(t, p, tool, kv("kind", 5, "id", "FD-ab1")), "invalid_input")
			wantErr(t, call(t, p, tool, kv("kind", "sdd", "id", "SDD-001")), "invalid_input")
		}
		wantErr(t, call(t, p, "contract_get", fdRefArgs("FD-nope")), "invalid_input")
		wantErr(t, call(t, p, "lifecycle_get", fdRefArgs("FD-nope")), "invalid_input")
	}
	t.Run("validate reports a stale pin", func(t *testing.T) {
		write(t, w.root, ".forgia/architecture/constraints.yaml", "rule: changed\n")
		v := mustOK(t, call(t, w.ord, "contract_validate", sddRefArgs("FD-ab1", "SDD-001")))
		if v["valid"] != false || v["stale"] != true {
			t.Fatalf("%v", v)
		}
	})
	t.Run("a missing lifecycle is a read", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-lm1")
		if err := os.Remove(filepath.Join(w.root, ".forgia/fd/FD-lm1/lifecycle.json")); err != nil {
			t.Fatal(err)
		}
		lc := mustOK(t, call(t, w.ord, "lifecycle_get", fdRefArgs("FD-lm1")))
		if v, ok := lc["lifecycle"]; !ok || v != nil || lc["issues"].([]any)[0].(map[string]any)["rule"] != "lifecycle_missing" {
			t.Fatalf("%v", lc)
		}
	})
}

func TestContractUpdate(t *testing.T) {
	setup := func(t *testing.T) (*world, string, string) {
		w := newWorld(t)
		w.createFD("FD-up1")
		jr, mr := w.contractRev(fdRefArgs("FD-up1"))
		return w, jr, mr
	}
	upd := func(jr string, doc map[string]any, extra map[string]any) map[string]any {
		return merge(merge(fdRefArgs("FD-up1"), kv("contract", doc, "expected_revision", jr, "actor", reviewerActor)), extra)
	}
	t.Run("success changes the revision and keeps the rationale", func(t *testing.T) {
		w, jr, _ := setup(t)
		doc := fdContract("FD-up1")
		doc["goal"] = "Changed."
		r := mustOK(t, call(t, w.ord, "contract_update", upd(jr, doc, nil)))
		if r["written"] != true || r["contract_revision"] == jr || !strings.Contains(r["markdown"].(string), "Because.") || r["contract"].(map[string]any)["goal"] != "Changed." {
			t.Fatalf("%v", r)
		}
		// Replacing the rationale.
		jr2 := r["contract_revision"].(string)
		r2 := mustOK(t, call(t, w.auth, "contract_update", upd(jr2, doc, kv("rationale", "New rationale."))))
		if !strings.Contains(r2["markdown"].(string), "New rationale.") || r2["written"] != true {
			t.Fatalf("%v", r2)
		}
	})
	t.Run("no-op", func(t *testing.T) {
		w, jr, _ := setup(t)
		w.treeUnchanged(func() {
			r := mustOK(t, call(t, w.ord, "contract_update", upd(jr, fdContract("FD-up1"), nil)))
			if r["written"] != false || r["contract_revision"] != jr {
				t.Fatalf("%v", r)
			}
		})
	})
	t.Run("stale revision is a conflict", func(t *testing.T) {
		w, jr, _ := setup(t)
		doc := fdContract("FD-up1")
		doc["goal"] = "First."
		mustOK(t, call(t, w.ord, "contract_update", upd(jr, doc, nil)))
		doc["goal"] = "Second."
		w.treeUnchanged(func() { wantErr(t, call(t, w.ord, "contract_update", upd(jr, doc, nil)), "conflict") })
	})
	t.Run("strict arguments", func(t *testing.T) {
		w, jr, _ := setup(t)
		doc := fdContract("FD-up1")
		doc["goal"] = "X."
		w.treeUnchanged(func() {
			wantErr(t, call(t, w.ord, "contract_update", upd(jr, doc, kv("extra", 1))), "invalid_input")
			for _, k := range []string{"kind", "id", "contract", "expected_revision", "actor"} {
				bad := upd(jr, doc, nil)
				delete(bad, k)
				wantErr(t, call(t, w.ord, "contract_update", bad), "invalid_input")
			}
			wantErr(t, call(t, w.ord, "contract_update", upd("absent", doc, nil)), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_update", upd(jr, doc, kv("expected_markdown_revision", "x"))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_update", upd(jr, doc, kv("rationale", 5))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_update", upd(jr, doc, kv("rationale", "---\nx"))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_update", merge(upd(jr, doc, nil), kv("expected_revision", 5))), "invalid_input")
		})
	})
	t.Run("hand-edited Markdown needs an acknowledgment", func(t *testing.T) {
		w, jr, _ := setup(t)
		path := filepath.Join(w.root, ".forgia/fd/FD-up1/FD-up1.md")
		raw, _ := os.ReadFile(path)
		edited := append([]byte(nil), raw...)
		edited = append(edited, []byte("\nhand edit\n")...)
		if err := os.WriteFile(path, edited, 0o644); err != nil {
			t.Fatal(err)
		}
		doc := fdContract("FD-up1")
		doc["goal"] = "After edit."
		w.treeUnchanged(func() {
			wantErr(t, call(t, w.ord, "contract_update", upd(jr, doc, nil)), "conflict")
			tr := call(t, w.ord, "contract_update", upd(jr, doc, kv("expected_markdown_revision", vault.Revision(edited))))
			wantErr(t, tr, "precondition_failed")
			if !hasRule(tr, "rationale_required") {
				t.Fatalf("rules %v", ruleOf(tr))
			}
		})
		r := mustOK(t, call(t, w.ord, "contract_update", upd(jr, doc, kv("expected_markdown_revision", vault.Revision(edited), "rationale", "Acknowledged."))))
		if !strings.Contains(r["markdown"].(string), "Acknowledged.") || strings.Contains(r["markdown"].(string), "hand edit") {
			t.Fatalf("%v", r["markdown"])
		}
	})
	t.Run("terminal state is refused", func(t *testing.T) {
		w, _, _ := setup(t)
		lr := w.lifecycleRev(fdRefArgs("FD-up1"))
		mustOK(t, call(t, w.ord, "lifecycle_set", merge(fdRefArgs("FD-up1"), kv("to", "rejected", "expected_revision", lr, "actor", reviewerActor, "reason", "no"))))
		jr, _ := w.contractRev(fdRefArgs("FD-up1"))
		doc := fdContract("FD-up1")
		doc["goal"] = "Late."
		tr := call(t, w.ord, "contract_update", upd(jr, doc, nil))
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "terminal_state") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
	})
	t.Run("an update after approval makes the approval stale", func(t *testing.T) {
		w, _, _ := setup(t)
		w.approveFD("FD-up1")
		jr, _ := w.contractRev(fdRefArgs("FD-up1"))
		doc := fdContract("FD-up1")
		doc["goal"] = "Changed after approval."
		r := mustOK(t, call(t, w.ord, "contract_update", upd(jr, doc, nil)))
		st := r["status"].(map[string]any)
		if st["value"] != "planned" || st["flags"].([]any)[0] != "approval_stale" {
			t.Fatalf("%v", st)
		}
	})
	t.Run("missing pair", func(t *testing.T) {
		w := newWorld(t)
		wantErr(t, call(t, w.ord, "contract_update", upd(strings.Repeat("a", 64), fdContract("FD-up1"), nil)), "precondition_failed")
	})
}

func TestLifecycleSet(t *testing.T) {
	approve := func(w *world, id string, extra map[string]any) toolResult {
		lr := w.lifecycleRev(fdRefArgs(id))
		return call(t, w.ord, "lifecycle_set", merge(fdRefArgs(id), merge(kv("to", "approved", "expected_revision", lr, "actor", reviewerActor,
			"reviewer", kv("actor", kv("kind", "agent", "name", "gate1"))), extra)))
	}
	t.Run("ordinary only", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		_, err := w.auth.Call(context.Background(), "lifecycle_set", fdRefArgs("FD-ls1"))
		if !errors.Is(err, ErrUnknownTool) {
			t.Fatalf("authoring: %v", err)
		}
	})
	t.Run("approval by a distinct actor with a reviewer", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		r := mustOK(t, approve(w, "FD-ls1", nil))
		if r["stored_status"] != "approved" || r["bound"] != true || r["entry"].(map[string]any)["to"] != "approved" ||
			r["entry"].(map[string]any)["reviewer"].(map[string]any)["actor"].(map[string]any)["name"] != "gate1" {
			t.Fatalf("%v", r)
		}
	})
	t.Run("approval by the author is refused", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		w.treeUnchanged(func() {
			tr := approve(w, "FD-ls1", kv("actor", plannerActor))
			wantErr(t, tr, "precondition_failed")
			if !hasRule(tr, "approval_not_distinct") {
				t.Fatalf("rules %v", ruleOf(tr))
			}
		})
	})
	t.Run("reviewer is required", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		lr := w.lifecycleRev(fdRefArgs("FD-ls1"))
		tr := call(t, w.ord, "lifecycle_set", merge(fdRefArgs("FD-ls1"), kv("to", "approved", "expected_revision", lr, "actor", reviewerActor)))
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "reviewer_required") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
	})
	t.Run("stale revision is a conflict and arguments are strict", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		w.treeUnchanged(func() {
			wantErr(t, approve(w, "FD-ls1", kv("expected_revision", strings.Repeat("0", 64))), "conflict")
			wantErr(t, approve(w, "FD-ls1", kv("expected_revision", "latest")), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("to", "finalized")), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("to", 3)), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("extra", 1)), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("reason", 5)), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("reviewer", "bob")), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("reviewer", kv("actor", kv("kind", "agent", "name", "g"), "extra", 1))), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("reviewer", kv("actor", kv("kind", "agent", "name", "g"), "ref", "x"))), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("reviewer", kv("actor", kv("kind", "agent", "name", "g"), "ref", kv("sha256", "a")))), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("reviewer", kv("actor", kv("kind", "agent", "name", "g"), "ref", kv("path", "p", "extra", 1)))), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", kv("reviewer", kv("actor", kv("kind", "agent", "name", "g"), "ref", kv("path", 4)))), "invalid_input")
		})
	})
	t.Run("reviewer reference is hashed by the server", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		write(t, w.root, ".forgia/reviews/r1.md", "review text\n")
		want := hashOf(t, w.root, ".forgia/reviews/r1.md")
		reviewer := func(ref map[string]any) map[string]any {
			return kv("reviewer", kv("actor", kv("kind", "agent", "name", "gate1"), "ref", ref))
		}
		w.treeUnchanged(func() {
			wantErr(t, approve(w, "FD-ls1", reviewer(kv("path", ".forgia/reviews/r1.md", "sha256", strings.Repeat("e", 64)))), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", reviewer(kv("path", ".forgia/reviews/absent.md"))), "invalid_input")
			wantErr(t, approve(w, "FD-ls1", reviewer(kv("path", "../outside.md"))), "invalid_input")
		})
		r := mustOK(t, approve(w, "FD-ls1", reviewer(kv("path", ".forgia/reviews/r1.md", "sha256", want))))
		ref := r["entry"].(map[string]any)["reviewer"].(map[string]any)["ref"].(map[string]any)
		if ref["sha256"] != want || ref["path"] != ".forgia/reviews/r1.md" {
			t.Fatalf("%v", ref)
		}
	})
	t.Run("reviewer reference bound is 2 MiB and the policy applies", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		write(t, w.root, ".forgia/reviews/big.md", strings.Repeat("x", vault.MaxStoredDocumentBytes+1))
		write(t, w.root, ".forgia/reviews/ok.md", strings.Repeat("x", vault.MaxStoredDocumentBytes))
		write(t, w.root, ".forgia/reviews/secret.md", "secret")
		write(t, w.root, ".forgia/guardrails/deny.toml", "[read]\npatterns = [\".forgia/reviews/secret.md\"]\n")
		reviewer := func(p string) map[string]any {
			return kv("reviewer", kv("actor", kv("kind", "agent", "name", "gate1"), "ref", kv("path", p)))
		}
		wantErr(t, approve(w, "FD-ls1", reviewer(".forgia/reviews/big.md")), "invalid_input")
		tr := approve(w, "FD-ls1", reviewer(".forgia/reviews/secret.md"))
		wantErr(t, tr, "policy_denied")
		if strings.Contains(errMsg(tr), "secret") {
			t.Fatalf("message echoes the path or content: %s", errMsg(tr))
		}
		mustOK(t, approve(w, "FD-ls1", reviewer(".forgia/reviews/ok.md")))
	})
	t.Run("SDD ready and cancel", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-ls1")
		w.approveFD("FD-ls1")
		w.createSDD("FD-ls1", "SDD-001")
		w.readySDD("FD-ls1", "SDD-001")
		lc := mustOK(t, call(t, w.ord, "lifecycle_get", sddRefArgs("FD-ls1", "SDD-001")))
		if lc["stored_status"] != "ready" || lc["bound"] != true {
			t.Fatalf("%v", lc)
		}
		w.createSDD("FD-ls1", "SDD-002")
		ref := sddRefArgs("FD-ls1", "SDD-002")
		tr := call(t, w.ord, "lifecycle_set", merge(ref, kv("to", "cancelled", "expected_revision", w.lifecycleRev(ref), "actor", plannerActor)))
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "reason_required") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
		mustOK(t, call(t, w.ord, "lifecycle_set", merge(ref, kv("to", "cancelled", "expected_revision", w.lifecycleRev(ref), "actor", plannerActor, "reason", "not needed"))))
	})
}

func TestContractExport(t *testing.T) {
	w := newWorld(t)
	w.createFD("FD-ex1")
	w.approveFD("FD-ex1")
	w.createSDD("FD-ex1", "SDD-001")
	exp := kv("fd", "FD-ex1", "id", "SDD-001")
	t.Run("blocked until ready", func(t *testing.T) {
		w.treeUnchanged(func() {
			tr := call(t, w.ord, "contract_export", exp)
			wantErr(t, tr, "precondition_failed")
			if !hasRule(tr, "sdd_not_ready") {
				t.Fatalf("rules %v", ruleOf(tr))
			}
		})
	})
	w.readySDD("FD-ex1", "SDD-001")
	t.Run("ready bundle", func(t *testing.T) {
		r := mustOK(t, call(t, w.ord, "contract_export", exp))
		b := r["bundle_json"].(string)
		if !strings.HasSuffix(b, "\n") || r["bundle_sha256"] != vault.Revision([]byte(b)) || r["fd"] != "FD-ex1" || r["id"] != "SDD-001" {
			t.Fatalf("%v", r)
		}
		sj, _ := w.contractRev(sddRefArgs("FD-ex1", "SDD-001"))
		fj, _ := w.contractRev(fdRefArgs("FD-ex1"))
		if r["contract_revision"] != sj || r["fd_contract_revision"] != fj {
			t.Fatalf("revisions: %v", r)
		}
		again := mustOK(t, call(t, w.ord, "contract_export", exp))
		if again["bundle_json"] != r["bundle_json"] {
			t.Fatal("the bundle must be deterministic")
		}
	})
	t.Run("strict arguments and mode", func(t *testing.T) {
		wantErr(t, call(t, w.ord, "contract_export", merge(exp, kv("extra", 1))), "invalid_input")
		wantErr(t, call(t, w.ord, "contract_export", kv("fd", "FD-ex1")), "invalid_input")
		wantErr(t, call(t, w.ord, "contract_export", kv("id", "SDD-001")), "invalid_input")
		wantErr(t, call(t, w.ord, "contract_export", kv("fd", "FD-ex1", "id", 4)), "invalid_input")
		if _, err := w.auth.Call(context.Background(), "contract_export", exp); !errors.Is(err, ErrUnknownTool) {
			t.Fatalf("authoring: %v", err)
		}
	})
	t.Run("blocked when stale", func(t *testing.T) {
		write(t, w.root, ".forgia/architecture/constraints.yaml", "rule: changed\n")
		tr := call(t, w.ord, "contract_export", exp)
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "pin_stale") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
	})
}

func TestContractRevalidate(t *testing.T) {
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.createFD("FD-rv1")
		w.approveFD("FD-rv1")
		w.createSDD("FD-rv1", "SDD-001")
		return w
	}
	rv := func(w *world, extra map[string]any) toolResult {
		jr, _ := w.contractRev(sddRefArgs("FD-rv1", "SDD-001"))
		return call(t, w.ord, "contract_revalidate", merge(sddRefArgs("FD-rv1", "SDD-001"), merge(kv("expected_revision", jr, "actor", plannerActor), extra)))
	}
	t.Run("nothing stale", func(t *testing.T) {
		w := setup(t)
		w.treeUnchanged(func() {
			r := mustOK(t, rv(w, nil))
			if r["changed"] != false || len(r["changes"].([]any)) != 0 || r["pair"].(map[string]any)["id"] != "SDD-001" {
				t.Fatalf("%v", r)
			}
		})
	})
	t.Run("stale pin is re-pinned", func(t *testing.T) {
		w := setup(t)
		w.readySDD("FD-rv1", "SDD-001")
		write(t, w.root, ".forgia/architecture/constraints.yaml", "rule: changed\n")
		r := mustOK(t, rv(w, nil))
		ch := r["changes"].([]any)
		if r["changed"] != true || len(ch) == 0 || ch[0].(map[string]any)["ref"] == "" {
			t.Fatalf("%v", r)
		}
		// The ready approval is now stale.
		st := r["pair"].(map[string]any)["status"].(map[string]any)
		if st["flags"].([]any)[0] != "approval_stale" {
			t.Fatalf("%v", st)
		}
	})
	t.Run("errors", func(t *testing.T) {
		w := setup(t)
		w.treeUnchanged(func() {
			wantErr(t, rv(w, kv("expected_revision", strings.Repeat("0", 64))), "conflict")
			wantErr(t, rv(w, kv("expected_revision", "x")), "invalid_input")
			wantErr(t, rv(w, kv("extra", 1)), "invalid_input")
			wantErr(t, rv(w, kv("actor", "me")), "invalid_input")
			bad := merge(sddRefArgs("FD-rv1", "SDD-001"), kv("expected_revision", strings.Repeat("0", 64)))
			wantErr(t, call(t, w.ord, "contract_revalidate", bad), "invalid_input")
			if _, err := w.auth.Call(context.Background(), "contract_revalidate", bad); !errors.Is(err, ErrUnknownTool) {
				t.Fatalf("authoring: %v", err)
			}
		})
	})
	t.Run("an exempt contract is refused", func(t *testing.T) {
		w := setup(t)
		ref := sddRefArgs("FD-rv1", "SDD-001")
		mustOK(t, call(t, w.ord, "lifecycle_set", merge(ref, kv("to", "cancelled", "expected_revision", w.lifecycleRev(ref), "actor", plannerActor, "reason", "x"))))
		tr := rv(w, nil)
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "terminal") {
			t.Fatalf("rules %v", ruleOf(tr))
		}
	})
}

func TestContractRepair(t *testing.T) {
	t.Run("a reserved empty folder is seen by ref and removed", func(t *testing.T) {
		w := newWorld(t)
		if err := os.MkdirAll(filepath.Join(w.root, ".forgia/fd/FD-rp1"), 0o755); err != nil {
			t.Fatal(err)
		}
		r := mustOK(t, call(t, w.ord, "contract_repair", fdRefArgs("FD-rp1")))
		if r["ref"] != "FD-rp1" || r["before"] != "D" || len(r["actions"].([]any)) == 0 {
			t.Fatalf("%v", r)
		}
		if _, err := os.Stat(filepath.Join(w.root, ".forgia/fd/FD-rp1")); err == nil {
			t.Fatal("the empty folder must be removed")
		}
		again := mustOK(t, call(t, w.ord, "contract_repair", fdRefArgs("FD-rp1")))
		if again["outcome"] != "absent" {
			t.Fatalf("%v", again)
		}
	})
	t.Run("a planted crash state is rolled back", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-rp2")
		dir := filepath.Join(w.root, ".forgia/fd/FD-rp2")
		if err := os.Remove(filepath.Join(dir, "FD-rp2.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, "FD-rp2.md"), filepath.Join(dir, ".FD-rp2.md.pending")); err != nil {
			t.Fatal(err)
		}
		r := mustOK(t, call(t, w.ord, "contract_repair", fdRefArgs("FD-rp2")))
		if r["outcome"] == "blocked" || r["outcome"] == "absent" || r["before"] == "" {
			t.Fatalf("%v", r)
		}
	})
	t.Run("a committed pair is complete", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-rp3")
		w.treeUnchanged(func() {
			r := mustOK(t, call(t, w.ord, "contract_repair", fdRefArgs("FD-rp3")))
			if r["outcome"] != "complete" || len(r["blockers"].([]any)) != 0 {
				t.Fatalf("%v", r)
			}
		})
	})
	t.Run("no actor, strict arguments, ordinary only", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-rp3")
		w.treeUnchanged(func() {
			wantErr(t, call(t, w.ord, "contract_repair", merge(fdRefArgs("FD-rp3"), kv("actor", plannerActor))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_repair", merge(fdRefArgs("FD-rp3"), kv("extra", 1))), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_repair", kv("kind", "fd")), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_repair", kv("kind", "sdd", "id", "SDD-001")), "invalid_input")
			wantErr(t, call(t, w.ord, "contract_repair", kv("kind", "fd", "id", 3)), "invalid_input")
		})
		if _, err := w.auth.Call(context.Background(), "contract_repair", fdRefArgs("FD-rp3")); !errors.Is(err, ErrUnknownTool) {
			t.Fatalf("authoring: %v", err)
		}
		for _, d := range contractOrdinaryTools() {
			if d.Name == "contract_repair" && !strings.Contains(d.Description, "empty or incomplete") {
				t.Fatalf("description: %s", d.Description)
			}
		}
	})
}

func TestToolsRequireAnInitializedVault(t *testing.T) {
	p, _ := newProvider(t, ModeOrdinary)
	for _, tool := range []string{"contract_get", "contract_validate", "lifecycle_get", "contract_repair"} {
		wantErr(t, call(t, p, tool, fdRefArgs("FD-x1")), "vault_not_initialized")
	}
}

func TestErrorMappingTable(t *testing.T) {
	// One table: the MCP code of a failure and the CLI exit code (exitCodeFor
	// lives in cmd; the numbers are the contract of section 6).
	w := newWorld(t)
	w.createFD("FD-em1")
	cases := []struct {
		name string
		tr   toolResult
		code string
	}{
		{"usage", call(t, w.ord, "contract_get", kv("kind", "fd")), "invalid_input"},
		{"conflict different input", call(t, w.ord, "contract_create", createArgs(fdRefArgs("FD-em1"), merge(fdContract("FD-em1"), kv("goal", "other")))), "conflict"},
		{"precondition", call(t, w.ord, "contract_export", kv("fd", "FD-em1", "id", "SDD-001")), "precondition_failed"},
		{"not initialized", func() toolResult {
			p, _ := newProvider(t, ModeOrdinary)
			return call(t, p, "contract_get", fdRefArgs("FD-x1"))
		}(), "vault_not_initialized"},
	}
	for _, tc := range cases {
		wantErr(t, tc.tr, tc.code)
	}
}

// TestToolArgumentMatrix is one row per (tool, defect): every tool rejects an
// unknown key, a missing required key and a wrongly typed key with
// invalid_input and leaves the tree unchanged.
func TestToolArgumentMatrix(t *testing.T) {
	w := newWorld(t)
	w.createFD("FD-mx1")
	rev := strings.Repeat("a", 64)
	valid := map[string]map[string]any{
		"contract_create":     createArgs(fdRefArgs("FD-mx9"), fdContract("FD-mx9")),
		"contract_get":        fdRefArgs("FD-mx1"),
		"contract_update":     merge(fdRefArgs("FD-mx1"), kv("contract", fdContract("FD-mx1"), "expected_revision", rev, "actor", plannerActor)),
		"contract_validate":   fdRefArgs("FD-mx1"),
		"lifecycle_get":       fdRefArgs("FD-mx1"),
		"lifecycle_set":       merge(fdRefArgs("FD-mx1"), kv("to", "rejected", "expected_revision", rev, "actor", plannerActor)),
		"contract_export":     kv("fd", "FD-mx1", "id", "SDD-001"),
		"contract_revalidate": merge(fdRefArgs("FD-mx1"), kv("expected_revision", rev, "actor", plannerActor)),
		"contract_repair":     fdRefArgs("FD-mx1"),
	}
	required := map[string][]string{
		"contract_create": {"kind", "id", "contract", "rationale", "actor"}, "contract_get": {"kind", "id"},
		"contract_update": {"kind", "id", "contract", "expected_revision", "actor"}, "contract_validate": {"kind", "id"},
		"lifecycle_get": {"kind", "id"}, "lifecycle_set": {"kind", "id", "to", "expected_revision", "actor"},
		"contract_export": {"fd", "id"}, "contract_revalidate": {"kind", "id", "expected_revision", "actor"}, "contract_repair": {"kind", "id"},
	}
	for tool, ok := range valid {
		t.Run(tool+"/unknown key", func(t *testing.T) {
			w.treeUnchanged(func() { wantErr(t, call(t, w.ord, tool, merge(ok, kv("zzz", "x"))), "invalid_input") })
		})
		for _, k := range required[tool] {
			t.Run(tool+"/missing "+k, func(t *testing.T) {
				bad := merge(ok, nil)
				delete(bad, k)
				w.treeUnchanged(func() { wantErr(t, call(t, w.ord, tool, bad), "invalid_input") })
			})
			t.Run(tool+"/wrong type "+k, func(t *testing.T) {
				w.treeUnchanged(func() { wantErr(t, call(t, w.ord, tool, merge(ok, kv(k, []any{1}))), "invalid_input") })
			})
		}
	}
}
