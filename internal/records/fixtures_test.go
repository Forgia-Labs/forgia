package records

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	testFD       = "FD-3fa2"
	sdd1         = "SDD-001"
	sdd2         = "SDD-002"
	guidelineRel = ".forgia/architecture/constraints.yaml"
	otherRel     = ".forgia/architecture/other.yaml"
)

var (
	executor = contract.Actor{Kind: "agent", Name: "builder", Model: "m1", Harness: "h1", Session: "s1"}
	reviewer = contract.Actor{Kind: "agent", Name: "reviewer"}
	lead     = contract.Actor{Kind: "human", Name: "lead"}
	planner  = contract.Actor{Kind: "agent", Name: "planner"}
	gate1    = contract.Actor{Kind: "agent", Name: "gate1"}
)

// world is a vault with an approved FD and ready SDDs, built through the
// contract library, plus a Kit wired with the records Derived.
type world struct {
	t     *testing.T
	s     *vault.Store
	root  string
	sc    *Schemas
	cv    *contract.Validator
	d     *Derived
	k     Kit
	clock time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s, root := testStore(t)
	w := &world{t: t, s: s, root: root, sc: testSchemas(t), clock: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)}
	var err error
	if w.cv, err = contract.NewValidator(forgia.SchemasFS()); err != nil {
		t.Fatal(err)
	}
	w.d = NewDerived(s, w.sc, nil)
	w.k = Kit{Env: contract.Env{Validator: w.cv, Derived: w.d}, Schemas: w.sc}
	writeFile(t, root, guidelineRel, "rule: one\n")
	writeFile(t, root, otherRel, "rule: two\n")
	// fixed inputs of the contract pins and the bundle: goldens do not depend on the template
	writeFile(t, root, ".forgia/constitution.md", "Constitution used by the records tests.\n")
	writeFile(t, root, ".forgia/guardrails/deny.toml", "[write]\npatterns = [\"*.pem\", \"secrets/**\"]\n")
	return w
}

func (w *world) now() time.Time {
	w.clock = w.clock.Add(time.Minute)
	return w.clock
}

func (w *world) lock(fn func(tx *vault.Tx) error) error {
	return w.s.WithLock(context.Background(), fn)
}

func strs(v ...string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

func fdInputDoc() obj {
	return obj{
		"schema": contract.SchemaFD, "id": testFD, "title": "Task list", "goal": "One sentence outcome.",
		"scope":        obj{"includes": list("tasks storage"), "excludes": list("remote sync")},
		"permissions":  obj{"write": strs("internal/tasks/**", "internal/other/**"), "forbidden": strs("internal/tasks/testdata/golden/**")},
		"guidelines":   list(obj{"path": guidelineRel, "applies": "all"}),
		"interfaces":   list(obj{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks."}),
		"planned_sdds": list(obj{"id": sdd1, "title": "Storage"}, obj{"id": sdd2, "title": "CLI"}),
		"acceptance":   list(obj{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}),
	}
}

func sddInputDoc(id string, write ...string) obj {
	return obj{
		"schema": contract.SchemaSDD, "id": id, "fd": testFD, "title": "Storage", "goal": "Persist tasks.",
		"scope":        obj{"includes": list("store"), "excludes": list("cli")},
		"permissions":  obj{"write": strs(write...), "forbidden": strs("internal/tasks/testdata/golden/**")},
		"guidelines":   list(obj{"path": guidelineRel, "applies": "all"}),
		"interfaces":   list(obj{"name": "x.Y", "kind": "provides", "description": "Y."}),
		"dependencies": list(),
		"acceptance": list(obj{"id": "AC-1", "text": "Tasks persist.", "verification": "test"},
			obj{"id": "AC-2", "text": "Tasks load.", "verification": "test"}),
		"verification": obj{
			"environment":    obj{"os": strs("linux", "darwin"), "toolchains": list(obj{"name": "go", "version": "1.25.14"}), "notes": ""},
			"commands":       list(obj{"id": "unit", "run": "go test ./...", "expect": "exit 0"}),
			"required_tests": list(obj{"id": "T-1", "level": "unit", "what": "Round trip."}),
		},
		"escalation": list(obj{"when": "a file outside permissions.write must change", "route": "designer", "action": "stop and report"}),
		"limits":     obj{"max_attempts": 5},
	}
}

func (w *world) ref(id string) contract.Ref {
	if id == "" {
		return contract.Ref{Kind: vault.DocFD, FD: testFD}
	}
	return contract.Ref{Kind: vault.DocSDD, FD: testFD, SDD: id}
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) createFD() {
	w.t.Helper()
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.CreateFD(context.Background(), tx, w.k.Env, w.ref(""), mustMarshal(w.t, fdInputDoc()), "Why.", planner, w.now())
		return err
	}))
}

func (w *world) lcRev(id string) string {
	return vault.Revision(readFile(w.t, w.root, w.ref(id).Paths().Lifecycle))
}

func (w *world) transition(id, to, reason string, rv *contract.Reviewer, actor contract.Actor) error {
	return w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.Transition(context.Background(), tx, w.k.Env, contract.TransitionRequest{
			Ref: w.ref(id), To: to, Actor: actor, Reason: reason, Reviewer: rv, ExpectedRevision: w.lcRev(id), Now: w.now()})
		return err
	})
}

func (w *world) approveFD() {
	w.t.Helper()
	w.must(w.transition("", contract.StatusApproved, "", &contract.Reviewer{Actor: gate1}, lead))
}

func (w *world) createSDD(id string, write ...string) {
	w.t.Helper()
	if len(write) == 0 {
		write = []string{"internal/tasks/**"}
	}
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.CreateSDD(context.Background(), tx, w.k.Env, w.ref(id), mustMarshal(w.t, sddInputDoc(id, write...)), "Why.", planner, w.now())
		return err
	}))
}

func (w *world) readySDD(id string) {
	w.t.Helper()
	w.must(w.transition(id, contract.StatusReady, "", nil, planner))
}

// setup creates an approved FD and a ready SDD-001.
func (w *world) setup() {
	w.t.Helper()
	w.createFD()
	w.approveFD()
	w.createSDD(sdd1)
	w.readySDD(sdd1)
}

// updateSDD changes the SDD contract (a new contract revision). The SDD stays
// stored ready but its approval is no longer bound.
func (w *world) updateSDD(id string, mutate func(obj)) {
	w.t.Helper()
	in := sddInputDoc(id, "internal/tasks/**")
	mutate(in)
	cur, err := contract.Load(context.Background(), w.s, w.cv, w.ref(id))
	w.must(err)
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.Update(context.Background(), tx, w.k.Env, w.ref(id), mustMarshal(w.t, in), nil,
			cur.ContractRevision, cur.MarkdownRevision, planner, w.now())
		return err
	}))
}

func (w *world) contractRev(id string) string {
	w.t.Helper()
	p, err := contract.Load(context.Background(), w.s, w.cv, w.ref(id))
	w.must(err)
	return p.ContractRevision
}

// ---- operations through the lock ----

func (w *world) open(attempt, supersedes string) (*Result, error) {
	return w.openAs(attempt, supersedes, w.contractRev(sdd1), "", executor)
}

func (w *world) openAs(attempt, supersedes, rev, bundle string, actor contract.Actor) (*Result, error) {
	var res *Result
	err := w.lock(func(tx *vault.Tx) error {
		var err error
		res, err = Open(context.Background(), tx, w.k, OpenRequest{FD: testFD, SDD: sdd1, Attempt: attempt, ContractRevision: rev,
			BundleSHA256: bundle, Supersedes: supersedes, Actor: actor, Now: w.now()})
		return err
	})
	return res, err
}

func (w *world) payloadOp(fn func(context.Context, *vault.Tx, Kit, PayloadRequest) (*Result, error), p obj) (*Result, error) {
	var res *Result
	err := w.lock(func(tx *vault.Tx) error {
		var err error
		res, err = fn(context.Background(), tx, w.k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: mustMarshal(w.t, p), Now: w.now()})
		return err
	})
	return res, err
}

func (w *world) report(p obj) (*Result, error)   { return w.payloadOp(Report, p) }
func (w *world) review(p obj) (*Result, error)   { return w.payloadOp(Review, p) }
func (w *world) decide(p obj) (*Result, error)   { return w.payloadOp(Decide, p) }
func (w *world) finalize(p obj) (*Result, error) { return w.payloadOp(Finalize, p) }

func actorMap(a contract.Actor) obj {
	m := obj{"kind": a.Kind, "name": a.Name}
	if a.Model != "" {
		m["model"] = a.Model
	}
	if a.Harness != "" {
		m["harness"] = a.Harness
	}
	if a.Session != "" {
		m["session"] = a.Session
	}
	return m
}

func (w *world) reportPayload(attempt, outcome string) obj {
	p := reportPayload()
	p["attempt"] = attempt
	p["outcome"] = outcome
	p["contract_revision"] = w.contractRevOf(attempt)
	p["actor"] = actorMap(executor)
	p["criteria"] = list(obj{"id": "AC-1", "claim": "met", "evidence": "see tests"}, obj{"id": "AC-2", "claim": "met", "evidence": "see tests"})
	p["artifacts"] = list()
	p["changes"] = list(obj{"path": "internal/tasks/store.go", "change": "added"})
	return p
}

// contractRevOf returns the contract revision consumed by a committed attempt.
func (w *world) contractRevOf(attempt string) string {
	st, err := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
	w.must(err)
	if a := st.find(attempt); a != nil && a.Doc != nil {
		return a.Doc.Consumed.ContractRevision
	}
	return w.contractRev(sdd1)
}

func (w *world) reviewPayload(attempt string, round int, verdict, reportSHA string, rep obj) obj {
	p := reviewPayload()
	p["attempt"] = attempt
	p["round"] = round
	p["verdict"] = verdict
	p["actor"] = actorMap(reviewer)
	p["reviewed"] = obj{"contract_revision": rep["contract_revision"], "code_revision": rep["code_revision"], "report_sha256": reportSHA}
	p["criteria"] = list(obj{"id": "AC-1", "verdict": "met", "evidence": "checked"})
	return p
}

func decisionFor(attempt, decision, reason string, rounds int, actor contract.Actor) obj {
	return obj{"attempt": attempt, "decision": decision, "actor": actorMap(actor), "human_approval": false, "reason": reason, "reviewed_rounds": rounds}
}

func finalizationFor(attempt, decisionSHA, rev string) obj {
	return obj{"attempt": attempt, "decision_sha256": decisionSHA, "contract_revision": rev, "actor": actorMap(lead),
		"retrospective": obj{"worked": "tests first", "didnt_work": "", "suggestions": "none"}}
}

// accepted drives one attempt to an accepted decision and returns the results.
type flow struct{ open, report, review, decision *Result }

func (w *world) acceptFlow(attempt, supersedes string) flow {
	w.t.Helper()
	var f flow
	var err error
	f.open, err = w.open(attempt, supersedes)
	w.must(err)
	rp := w.reportPayload(attempt, "delivered")
	f.report, err = w.report(rp)
	w.must(err)
	f.review, err = w.review(w.reviewPayload(attempt, 1, "accept", f.report.RecordSHA256, rp))
	w.must(err)
	f.decision, err = w.decide(decisionFor(attempt, "accepted", "", 1, lead))
	w.must(err)
	return f
}

// rejectFlow opens an attempt and rejects it without a report.
func (w *world) rejectFlow(attempt, supersedes string) {
	w.t.Helper()
	_, err := w.open(attempt, supersedes)
	w.must(err)
	_, err = w.decide(decisionFor(attempt, "rejected", "abandoned executor", 0, lead))
	w.must(err)
}

// ---- tree digests ----

// treeDigest hashes every file below root (path, mode, content) in order.
func treeDigest(t testing.TB, root string) string {
	t.Helper()
	h := sha256.New()
	var paths []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	for _, rel := range paths {
		fi, err := os.Lstat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		h.Write([]byte(rel + "|" + fi.Mode().String() + "|"))
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(filepath.Join(root, rel))
			s := sha256.Sum256(b)
			h.Write([]byte(hex.EncodeToString(s[:])))
		}
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// attemptsDigest hashes the committed record files of the SDD (the digest of
// all record files used by the crash tests).
func (w *world) recordFilesDigest() string {
	w.t.Helper()
	h := sha256.New()
	st, err := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
	w.must(err)
	for _, a := range st.Attempts {
		for _, rf := range append(append([]*recFile{a.Rec, a.Report}, a.Reviews...), a.Decision) {
			if rf != nil {
				h.Write([]byte(rf.Rel + ":" + rf.SHA + "\n"))
			}
		}
	}
	if st.Final != nil {
		h.Write([]byte(st.Final.Rel + ":" + st.Final.SHA + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (w *world) attemptFile(attempt, name string) string {
	return filepath.ToSlash(filepath.Join(attemptDir(testFD, sdd1, attempt), name))
}

func ruleIDs(err error) []string {
	var out []string
	var pe *contract.PreconditionError
	var ie *IssueError
	switch {
	case errors.As(err, &pe):
		for _, d := range pe.Details {
			out = append(out, d.Rule)
		}
	case errors.As(err, &ie):
		for _, d := range ie.Details {
			out = append(out, d.Rule)
		}
	}
	return out
}

func hasRule(err error, rule string) bool {
	for _, r := range ruleIDs(err) {
		if r == rule {
			return true
		}
	}
	return false
}

func errCode(err error) vault.ErrorCode {
	if err == nil {
		return ""
	}
	return vault.CodeOf(err)
}

func itoa(i int) string { return strconv.Itoa(i) }

var _ = strings.TrimSpace

func (w *world) updateFD(mutate func(obj)) {
	w.t.Helper()
	in := fdInputDoc()
	mutate(in)
	cur, err := contract.Load(context.Background(), w.s, w.cv, w.ref(""))
	w.must(err)
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.Update(context.Background(), tx, w.k.Env, w.ref(""), mustMarshal(w.t, in), nil,
			cur.ContractRevision, cur.MarkdownRevision, planner, w.now())
		return err
	}))
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
