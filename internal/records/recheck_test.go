package records

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// ---- the recheck world: real guide files, a fixed selection ----

const (
	pkgID        = "pcb-example"
	docLayout    = "cad-layout-rules"
	docChecklist = "cad-review-checklist"
	docPinMap    = "firmware-pin-map"
	workArtifact = "build/board.bin"
)

type guideSpec struct {
	doc, file, content string
	phases, scopes     []string
}

func baseGuides() []guideSpec {
	return []guideSpec{
		{docLayout, "cad/layout-rules.md", "Layout rules, revision 0.\n", []string{"design", "implement"}, []string{"cad"}},
		{docChecklist, "cad/review-checklist.md", "Review checklist, revision 0.\n", []string{"verify"}, []string{"cad"}},
		{docPinMap, "firmware/pin-map.md", "Pin map, revision 0.\n", []string{"implement", "verify"}, []string{"firmware"}},
	}
}

func sha(s string) string { return vault.Revision([]byte(s)) }

func steeringRel(version, file string) string {
	return ".forgia/steering/" + pkgID + "/" + version + "/guides/" + file
}

// rworld is a world whose FD and SDD-001 bind the pcb-example guides of
// version 1.0.0, with the package trees written to disk and a StaticSteering
// built from those bytes. Version 1.1.0 changes only the verify-only review
// checklist; 1.2.0 changes it again.
type rworld struct {
	*world
	installed map[string]contract.SteeringDocument
	versions  map[string][]contract.SteeringDocument
}

func (w *rworld) addVersion(version string, mut func(g *guideSpec)) {
	for _, g := range baseGuides() {
		if mut != nil {
			mut(&g)
		}
		rel := steeringRel(version, g.file)
		writeFile(w.t, w.root, rel, g.content)
		d := contract.SteeringDocument{Document: g.doc, Package: pkgID, PackageDigest: sha("pkg " + version), Path: rel,
			Phases: g.phases, Ref: "steering:" + pkgID + "@" + version + "#" + g.doc, Scopes: g.scopes, SHA256: sha(g.content),
			Size: int64(len(g.content)), Title: g.doc, Version: version}
		w.installed[rel] = d
		w.versions[version] = append(w.versions[version], d)
	}
}

func checklistRevision(n string) func(g *guideSpec) {
	return func(g *guideSpec) {
		if g.doc == docChecklist {
			g.content = "Review checklist, revision " + n + ".\n"
		}
	}
}

func (w *rworld) selection(version string) contract.StaticSteering {
	return contract.StaticSteering{Docs: w.installed, List: contract.SteeringResolved{
		Schema: contract.SchemaSteeringResolved, PinsRevision: sha("pins " + version),
		Packages:  []contract.SteeringPackage{{ID: pkgID, PackageDigest: sha("pkg " + version), Scopes: []string{"cad", "firmware"}, Version: version}},
		Documents: w.versions[version]}}
}

func (w *rworld) selectVersion(version string) { w.k.Env.Steering = w.selection(version) }

func (w *rworld) doc(version, doc string) contract.SteeringDocument {
	w.t.Helper()
	for _, d := range w.versions[version] {
		if d.Document == doc {
			return d
		}
	}
	w.t.Fatalf("no document %s in version %s", doc, version)
	return contract.SteeringDocument{}
}

func (w *rworld) gl(version, doc string) obj {
	d := w.doc(version, doc)
	return obj{"path": d.Path, "applies": strings.Join(d.Phases, ",")}
}

func (w *rworld) createSDDWith(id string, write []string, guidelines ...any) {
	w.t.Helper()
	in := sddInputDoc(id, write...)
	in["guidelines"] = list(guidelines...)
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.CreateSDD(context.Background(), tx, w.k.Env, w.ref(id), mustMarshal(w.t, in), "Why.", planner, w.now())
		return err
	}))
}

func newRWorld(t *testing.T) *rworld {
	t.Helper()
	w := &rworld{world: newWorld(t), installed: map[string]contract.SteeringDocument{}, versions: map[string][]contract.SteeringDocument{}}
	w.addVersion("1.0.0", nil)
	w.addVersion("1.1.0", checklistRevision("1"))
	w.addVersion("1.2.0", checklistRevision("2"))
	writeFile(t, w.root, workArtifact, "board build 1\n")
	fd := fdInputDoc()
	fd["guidelines"] = list(obj{"path": guidelineRel, "applies": "all"}, w.gl("1.0.0", docLayout), w.gl("1.0.0", docChecklist), w.gl("1.0.0", docPinMap))
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.CreateFD(context.Background(), tx, w.k.Env, w.ref(""), mustMarshal(t, fd), "Why.", planner, w.now())
		return err
	}))
	w.approveFD()
	w.createSDDWith(sdd1, []string{"internal/tasks/**"}, obj{"path": guidelineRel, "applies": "all"}, w.gl("1.0.0", docLayout), w.gl("1.0.0", docChecklist))
	w.readySDD(sdd1)
	w.selectVersion("1.0.0")
	return w
}

func (w *rworld) artifact(rel, description string) obj {
	return obj{"path": rel, "sha256": vault.Revision(readFile(w.t, w.root, rel)), "description": description}
}

func (w *rworld) workArt() obj { return w.artifact(workArtifact, "board build") }

// deliver opens an attempt on SDD-001 and records a report with the given
// outcome and artifacts (default: the work artifact).
func (w *rworld) deliverAs(attempt, supersedes, outcome string, artifacts ...any) (obj, *Result) {
	w.t.Helper()
	_, err := w.open(attempt, supersedes)
	w.must(err)
	rp := w.reportPayload(attempt, outcome)
	if artifacts == nil {
		artifacts = []any{w.workArt()}
	}
	rp["artifacts"] = list(artifacts...)
	rr, err := w.report(rp)
	w.must(err)
	return rp, rr
}

func (w *rworld) deliver(attempt string, artifacts ...any) (obj, *Result) {
	return w.deliverAs(attempt, "", "delivered", artifacts...)
}

// accept reviews and accepts a delivered attempt; it returns the decision.
func (w *rworld) accept(attempt string, rp obj, rr *Result) *Result {
	w.t.Helper()
	_, err := w.review(w.reviewPayload(attempt, 1, "accept", rr.RecordSHA256, rp))
	w.must(err)
	dec, err := w.decide(decisionFor(attempt, "accepted", "", 1, lead))
	w.must(err)
	return dec
}

// accepted is the common scenario: a-1 delivered and accepted under 1.0.0.
func accepted(t *testing.T) (*rworld, obj, *Result, *Result) {
	t.Helper()
	w := newRWorld(t)
	rp, rr := w.deliver("a-1")
	dec := w.accept("a-1", rp, rr)
	return w, rp, rr, dec
}

// guideEntry names the revision of doc in version, with one check per result
// (default: one pass).
func (w *rworld) guideEntry(version, doc string, results ...string) obj {
	d := w.doc(version, doc)
	if len(results) == 0 {
		results = []string{"pass"}
	}
	checks := []any{}
	for i, r := range results {
		checks = append(checks, obj{"id": "CHK-" + itoa(i+1), "result": r, "evidence": "checked " + doc + " of " + version})
	}
	return obj{"package": d.Package, "document": d.Document, "path": d.Path, "sha256": d.SHA256, "checks": checks}
}

func (w *rworld) recheckFor(attempt string, rp obj, rr *Result, guides ...any) obj {
	return obj{"attempt": attempt, "actor": actorMap(reviewer),
		"reviewed": obj{"contract_revision": rp["contract_revision"], "code_revision": rp["code_revision"], "report_sha256": rr.RecordSHA256},
		"guides":   list(guides...)}
}

func (w *rworld) recheck(p obj) (*Result, error) { return w.payloadOp(SteeringRecheck, p) }

// withEvidence returns a copy of a recheck payload with another evidence text.
func withEvidence(p obj, text string) obj {
	c := clone(p)
	c["guides"].([]any)[0].(obj)["checks"].([]any)[0].(obj)["evidence"] = text
	return c
}

func (w *rworld) show(attempt string) map[string]any {
	w.t.Helper()
	m, err := Show(context.Background(), w.s, w.k, testFD, sdd1, attempt)
	w.must(err)
	return m
}

func (w *rworld) sv(attempt string) map[string]any {
	w.t.Helper()
	v, _ := w.show(attempt)["steering_verification"].(map[string]any)
	return v
}

func (w *rworld) status(attempt string) string {
	w.t.Helper()
	sv := w.sv(attempt)
	if sv == nil {
		return "<absent>"
	}
	return sv["status"].(string)
}

func (w *rworld) wantStatus(attempt, want string) {
	w.t.Helper()
	if got := w.status(attempt); got != want {
		w.t.Fatalf("status of %s: %q, want %q", attempt, got, want)
	}
}

func (w *rworld) recheckFiles(attempt string) []string {
	w.t.Helper()
	ents, err := os.ReadDir(filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, attempt))))
	w.must(err)
	var out []string
	for _, e := range ents {
		if _, ok := parseRecheckFile(e.Name()); ok {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// wantRules asserts the error code and the exact set of rule ids.
func wantRules(t *testing.T, name string, err error, code vault.ErrorCode, rules ...string) {
	t.Helper()
	if errCode(err) != code {
		t.Errorf("%s: code %q (%v), want %q", name, errCode(err), err, code)
		return
	}
	got := map[string]bool{}
	for _, r := range ruleIDs(err) {
		got[r] = true
	}
	want := map[string]bool{}
	for _, r := range rules {
		want[r] = true
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: rules %v, want %v", name, ruleIDs(err), rules)
	}
}

func setDeny(t *testing.T, root string, read ...string) {
	t.Helper()
	quoted := make([]string, len(read))
	for i, r := range read {
		quoted[i] = `"` + r + `"`
	}
	writeFile(t, root, ".forgia/guardrails/deny.toml",
		"[read]\npatterns = ["+strings.Join(quoted, ", ")+"]\n[write]\npatterns = [\"*.pem\", \"secrets/**\"]\n")
}

// historyDigests returns the digest of every file of the FD and SDD folders
// except the recheck records and the generated Work Log.
func (w *rworld) historyDigests() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	for _, dir := range []string{w.ref("").Paths().Dir, sddDir(testFD, sdd1)} {
		base := filepath.Join(w.root, filepath.FromSlash(dir))
		w.must(filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if _, ok := parseRecheckFile(d.Name()); ok || d.Name() == fileWorklog {
				return nil
			}
			// the SDD folder lies below the FD folder in neither layout, but
			// guard against walking it twice
			rel, _ := filepath.Rel(w.root, p)
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[filepath.ToSlash(rel)] = vault.Revision(b)
			return nil
		}))
	}
	return out
}

// ---- S2, S3: secrets and the path rule (G10) ----

func TestRecheckSecretScan(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	p := withEvidence(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)), "the key "+tokenSK+" was used")
	_, err := w.recheck(p)
	wantRules(t, "secret in evidence", err, vault.CodePolicyDenied, RuleSecretDetected)
	if err == nil || strings.Contains(err.Error(), tokenSK) {
		t.Fatalf("the error echoes the secret: %v", err)
	}
	var ie *IssueError
	if !asIssueError(err, &ie) || ie.Details[0].Pointer != "/guides/0/checks/0/evidence" {
		t.Fatalf("pointer: %+v", err)
	}
	if got := w.recheckFiles("a-1"); len(got) != 0 {
		t.Fatalf("a refused payload was stored: %v", got)
	}
	// structural strings are not scanned
	q := recheckPayload()
	g := q["guides"].([]any)[0].(obj)
	g["path"] = ".forgia/steering/" + tokenSK + "/1/x.md"
	g["package"], g["document"] = tokenSK, tokenSK
	g["checks"].([]any)[0].(obj)["id"] = tokenSK
	q["attempt"] = tokenSK
	if hits := ScanPayload(KindSteeringRecheck, tree(t, q)); len(hits) != 0 {
		t.Fatalf("structural fields scanned: %v", hits)
	}
}

func TestRecheckGuidePathRule(t *testing.T) {
	// no FD, no SDD, no attempt: the path rule answers before any state is
	// loaded
	w := newWorld(t)
	k := w.k
	k.Env.Steering = contract.StaticSteering{}
	run := func(path string) error {
		p := recheckPayload()
		p["guides"].([]any)[0].(obj)["path"] = path
		return w.lock(func(tx *vault.Tx) error {
			_, err := SteeringRecheck(context.Background(), tx, k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: mustMarshal(t, p), Now: w.now()})
			return err
		})
	}
	for name, path := range map[string]string{
		"traversal":        ".forgia/steering/pcb-example/1.1.0/../../x.md",
		"dot segment":      ".forgia/steering/./pcb-example/x.md",
		"outside steering": ".forgia/architecture/constraints.yaml",
		"sibling prefix":   ".forgia/steering-other/x.md",
		"absolute":         "/etc/passwd",
		"backslash":        `.forgia/steering/pcb\x.md`,
	} {
		wantRules(t, name, run(path), vault.CodeInvalidInput, RulePathInvalid)
	}
	setDeny(t, w.root, "**/denied-guide.md")
	wantRules(t, "denied", run(".forgia/steering/pcb-example/1.1.0/guides/cad/denied-guide.md"), vault.CodePolicyDenied, "policy_denied")
	// an acceptable path goes on to the state: there is no attempt
	wantRules(t, "acceptable path", run(".forgia/steering/pcb-example/1.1.0/guides/cad/review-checklist.md"), vault.CodePreconditionFailed, RuleAttemptMissing)
}

// ---- E1: eligibility, one clause per case (G1) ----

type archivedInner struct{ contract.StoredOnly }

func (archivedInner) Archived(id string) (string, string, bool, error) {
	return strings.Repeat("c", 64), "finalized", id == "sdd:"+testFD+"/"+sdd1, nil
}

func TestRecheckEligibility(t *testing.T) {
	checklist := func(w *rworld) obj { return w.guideEntry("1.1.0", docChecklist) }

	t.Run("accepted: undecided with a delivered report", func(t *testing.T) {
		w := newRWorld(t)
		rp, rr := w.deliver("a-1")
		w.selectVersion("1.1.0")
		res, err := w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		if err != nil || !res.Written || res.Sequence != 1 {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("accepted: accepted for the current revision", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		res, err := w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		if err != nil || !res.Written {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("no report", func(t *testing.T) {
		w := newRWorld(t)
		_, err := w.open("a-1", "")
		must(t, err)
		w.selectVersion("1.1.0")
		rp := w.reportPayload("a-1", "delivered")
		_, err = w.recheck(w.recheckFor("a-1", rp, &Result{RecordSHA256: hex64('d')}, checklist(w)))
		wantRules(t, "no report", err, vault.CodePreconditionFailed, RuleReportMissing)
	})
	for _, outcome := range []string{"failed", "blocked"} {
		t.Run("outcome "+outcome, func(t *testing.T) {
			w := newRWorld(t)
			rp, rr := w.deliverAs("a-1", "", outcome)
			w.selectVersion("1.1.0")
			_, err := w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
			wantRules(t, outcome, err, vault.CodePreconditionFailed, RuleReportNotDelivered)
		})
	}
	t.Run("consumed revision older than the SDD", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		w.updateSDD(sdd1, func(d obj) { d["goal"] = "Persist tasks, revised." })
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		wantRules(t, "outdated", err, vault.CodePreconditionFailed, RuleAttemptOutdated)
	})
	t.Run("rejected decision", func(t *testing.T) {
		w := newRWorld(t)
		rp, rr := w.deliver("a-1")
		_, err := w.decide(decisionFor("a-1", "rejected", "not good enough", 0, lead))
		must(t, err)
		w.selectVersion("1.1.0")
		_, err = w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		wantRules(t, "rejected", err, vault.CodePreconditionFailed, RuleRecheckNotEligible)
	})
	t.Run("not the highest sequence", func(t *testing.T) {
		// an attempt is superseded only after a rejection, so the clause
		// cannot occur alone: the rejected clause fires with it
		w := newRWorld(t)
		rp, rr := w.deliver("a-1")
		_, err := w.decide(decisionFor("a-1", "rejected", "not good enough", 0, lead))
		must(t, err)
		_, _ = w.deliverAs("a-2", "a-1", "delivered")
		w.selectVersion("1.1.0")
		_, err = w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		wantRules(t, "not latest", err, vault.CodePreconditionFailed, RuleNotLatestAttempt, RuleRecheckNotEligible)
	})
	t.Run("finalized SDD", func(t *testing.T) {
		w, rp, rr, dec := accepted(t)
		_, err := w.finalize(finalizationFor("a-1", dec.RecordSHA256, w.contractRev(sdd1)))
		must(t, err)
		w.selectVersion("1.1.0")
		_, err = w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		wantRules(t, "finalized", err, vault.CodePreconditionFailed, RuleRecheckNotEligible)
	})
	t.Run("archived SDD", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		w.k.Env.Derived = NewDerived(w.s, w.sc, archivedInner{})
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		wantRules(t, "archived", err, vault.CodePreconditionFailed, RuleRecheckNotEligible)
	})
	t.Run("cancelled SDD", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		must(t, w.transition(sdd1, contract.StatusCancelled, "the feature was dropped", nil, lead))
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		wantRules(t, "cancelled", err, vault.CodePreconditionFailed, RuleSDDCancelled)
	})
	t.Run("parent FD terminal", func(t *testing.T) {
		// closing an FD needs every SDD finalized or cancelled, which fires
		// its own clause; abandoned is the terminal FD state that can occur
		// alone
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		must(t, w.transition("", contract.StatusAbandoned, "the feature was dropped", nil, lead))
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, checklist(w)))
		wantRules(t, "fd terminal", err, vault.CodePreconditionFailed, RuleFDTerminal)
	})
	t.Run("unknown attempt", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		_, err := w.recheck(w.recheckFor("a-9", rp, rr, checklist(w)))
		wantRules(t, "unknown attempt", err, vault.CodePreconditionFailed, RuleAttemptMissing)
		// a directory without attempt.json is an incomplete attempt
		must(t, os.MkdirAll(filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, "a-9"))), 0o700))
		_, err = w.recheck(w.recheckFor("a-9", rp, rr, checklist(w)))
		wantRules(t, "incomplete attempt", err, vault.CodePreconditionFailed, RuleAttemptIncomplete)
	})
}

// ---- W1: sequence, file name, bindings, limit (G2) ----

func TestRecheckSequenceAndBindings(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	base := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	res, err := w.recheck(base)
	must(t, err)
	if !res.Written || res.Sequence != 1 || res.File != "steering-recheck-000001.json" || res.Kind != string(KindSteeringRecheck) ||
		res.Path != w.attemptFile("a-1", "steering-recheck-000001.json") || res.Attempt != "a-1" {
		t.Fatalf("first recheck: %+v", res)
	}
	stored := readFile(t, w.root, res.Path)
	if res.RecordSHA256 != vault.Revision(stored) {
		t.Fatal("record_sha256 is not the digest of the stored bytes")
	}
	if c, err := contract.Canonical(stored); err != nil || !bytes.Equal(append(c, '\n'), stored) {
		t.Fatal("the stored record is not canonical JSON plus a newline")
	}
	if is := w.sc.ValidateRecord(KindSteeringRecheck, stored); len(is) != 0 {
		t.Fatalf("the stored record does not satisfy its schema: %+v", is)
	}
	var doc RecheckDoc
	must(t, json.Unmarshal(stored, &doc))
	wantArt := []FileDigest{{Path: workArtifact, SHA256: vault.Revision(readFile(t, w.root, workArtifact))}}
	if doc.Sequence != 1 || doc.Schema != "forgia.steering-recheck/v1" || doc.Attestation != Attestation ||
		!reflect.DeepEqual(doc.Bindings.Artifacts, wantArt) || doc.Payload.Guides[0].Document != docChecklist {
		t.Fatalf("stored envelope: %+v", doc)
	}
	if v := ResultView(res); v["sequence"] != 1 || v["path"] != res.Path || v["record_sha256"] != res.RecordSHA256 {
		t.Fatalf("result view: %v", v)
	}
	res2, err := w.recheck(withEvidence(base, "second look"))
	must(t, err)
	if res2.Sequence != 2 || res2.File != "steering-recheck-000002.json" {
		t.Fatalf("second recheck: %+v", res2)
	}
	// the stored sequence always equals the file name; fill the attempt
	for i := 3; i <= MaxRechecks; i++ {
		r, err := w.recheck(withEvidence(base, "look number "+itoa(i)))
		must(t, err)
		if r.Sequence != i || r.File != RecheckFile(i) {
			t.Fatalf("recheck %d: %+v", i, r)
		}
	}
	files := w.recheckFiles("a-1")
	if len(files) != MaxRechecks || files[MaxRechecks-1] != "steering-recheck-000099.json" {
		t.Fatalf("%d files, last %s", len(files), files[len(files)-1])
	}
	for _, f := range files {
		var d RecheckDoc
		must(t, json.Unmarshal(readFile(t, w.root, w.attemptFile("a-1", f)), &d))
		if n, _ := parseRecheckFile(f); n != d.Sequence {
			t.Fatalf("%s holds sequence %d", f, d.Sequence)
		}
	}
	_, err = w.recheck(withEvidence(base, "one too many"))
	wantRules(t, "limit", err, vault.CodePreconditionFailed, RuleMaxRechecks)
	if len(w.recheckFiles("a-1")) != MaxRechecks {
		t.Fatal("a recheck beyond the limit was stored")
	}
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	if err != nil || len(is) != 0 {
		t.Fatalf("99 rechecks do not verify: %v %+v", err, is)
	}
}

// ---- W2 and the retry constraint (G3) ----

func TestRecheckExactRetry(t *testing.T) {
	w, rp, rr, dec := accepted(t)
	w.selectVersion("1.1.0")
	p1 := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	first, err := w.recheck(p1)
	must(t, err)
	before := treeDigest(t, w.root)
	again, err := w.recheck(p1)
	must(t, err)
	if again.Written || again.Sequence != 1 || again.RecordSHA256 != first.RecordSHA256 || again.Path != first.Path || again.ViewStale {
		t.Fatalf("retry: %+v", again)
	}
	if treeDigest(t, w.root) != before {
		t.Fatal("an exact retry changed the vault")
	}
	// a payload that differs only in evidence text is a new record
	second, err := w.recheck(withEvidence(p1, "a second, different look"))
	must(t, err)
	if !second.Written || second.Sequence != 2 {
		t.Fatalf("second: %+v", second)
	}
	// the first payload again, after a later record exists: still record 1
	again, err = w.recheck(p1)
	must(t, err)
	if again.Written || again.Sequence != 1 || again.RecordSHA256 != first.RecordSHA256 {
		t.Fatalf("retry after a later record: %+v", again)
	}
	if got := w.recheckFiles("a-1"); len(got) != 2 {
		t.Fatalf("files %v", got)
	}
	// key order and whitespace do not make a new payload
	reordered := []byte(`{"guides":` + string(mustMarshal(t, p1["guides"])) + `, "reviewed":` + string(mustMarshal(t, p1["reviewed"])) +
		`,  "actor":` + string(mustMarshal(t, p1["actor"])) + `, "attempt":"a-1"}`)
	var res *Result
	must(t, w.lock(func(tx *vault.Tx) error {
		var e error
		res, e = SteeringRecheck(context.Background(), tx, w.k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: reordered, Now: w.now()})
		return e
	}))
	if res.Written || res.Sequence != 1 {
		t.Fatalf("a reordered identical payload was stored again: %+v", res)
	}

	// after finalization: a new payload is refused, an exact retry of a prior
	// valid payload is still a read of the stored record
	_, err = w.finalize(finalizationFor("a-1", dec.RecordSHA256, w.contractRev(sdd1)))
	must(t, err)
	_, err = w.recheck(withEvidence(p1, "a look after finalization"))
	wantRules(t, "new payload after finalization", err, vault.CodePreconditionFailed, RuleRecheckNotEligible)
	before = treeDigest(t, w.root)
	again, err = w.recheck(p1)
	must(t, err)
	if again.Written || again.Sequence != 1 || again.RecordSHA256 != first.RecordSHA256 {
		t.Fatalf("retry after finalization: %+v", again)
	}
	if treeDigest(t, w.root) != before {
		t.Fatal("a retry after finalization changed the vault")
	}
	// the retry is a read under the vault read policy: a denied record is not
	// read and not returned, and nothing is written in its place
	setDeny(t, w.root, "**/steering-recheck-*.json")
	before = treeDigest(t, w.root)
	res, err = w.recheck(p1)
	if err == nil || res != nil || treeDigest(t, w.root) != before {
		t.Fatalf("a retry returned or replaced a denied record: %+v %v", res, err)
	}
	wantRules(t, "retry of a denied record", err, vault.CodePreconditionFailed, RuleRecheckInvalid, RuleRecheckNotEligible)
}

// ---- W3: bindings and provenance ----

func TestRecheckBindingsAndProvenance(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	good := func() obj { return w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)) }
	cases := map[string]struct {
		mut  func(p obj)
		rule string
	}{
		"report digest":     {func(p obj) { p["reviewed"].(obj)["report_sha256"] = hex64('e') }, RuleReviewBinding},
		"contract revision": {func(p obj) { p["reviewed"].(obj)["contract_revision"] = hex64('e') }, RuleReviewBinding},
		"code revision": {func(p obj) {
			p["reviewed"].(obj)["code_revision"] = obj{"vcs": "git", "commit": "fedcba9", "dirty": false}
		}, RuleReviewBinding},
		"executor as reviewer": {func(p obj) { p["actor"] = actorMap(executor) }, RuleReviewerNotIndep},
		"duplicate guide": {func(p obj) {
			p["guides"] = list(w.guideEntry("1.1.0", docChecklist), w.guideEntry("1.1.0", docChecklist))
		}, RuleDuplicateID},
		"duplicate check": {func(p obj) {
			g := p["guides"].([]any)[0].(obj)
			g["checks"] = list(obj{"id": "CHK-1", "result": "pass", "evidence": "a"}, obj{"id": "CHK-1", "result": "pass", "evidence": "b"})
		}, RuleDuplicateID},
	}
	for name, c := range cases {
		p := clone(good())
		c.mut(p)
		_, err := w.recheck(p)
		wantRules(t, name, err, vault.CodePreconditionFailed, c.rule)
	}
	if got := w.recheckFiles("a-1"); len(got) != 0 {
		t.Fatalf("a refused recheck was stored: %v", got)
	}
	if _, err := w.recheck(good()); err != nil {
		t.Fatal(err)
	}
}

// ---- W4: reported artifacts (G5) ----

func TestRecheckArtifacts(t *testing.T) {
	abs := func(w *rworld) string { return filepath.Join(w.root, filepath.FromSlash(workArtifact)) }
	run := func(w *rworld, rp obj, rr *Result) error {
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)))
		return err
	}
	t.Run("changed", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		writeFile(t, w.root, workArtifact, "board build 2\n")
		wantRules(t, "changed", run(w, rp, rr), vault.CodePreconditionFailed, RuleArtifactDigest)
	})
	t.Run("missing", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		must(t, os.Remove(abs(w)))
		wantRules(t, "missing", run(w, rp, rr), vault.CodePreconditionFailed, RuleArtifactDigest)
	})
	t.Run("oversized", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		must(t, os.Truncate(abs(w), MaxArtifactBytes+1))
		wantRules(t, "oversized", run(w, rp, rr), vault.CodePreconditionFailed, RuleArtifactDigest)
		// exactly at the limit the file is hashed (and differs)
		must(t, os.Truncate(abs(w), MaxArtifactBytes))
		wantRules(t, "at the limit", run(w, rp, rr), vault.CodePreconditionFailed, RuleArtifactDigest)
	})
	t.Run("not a regular file", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		must(t, os.Remove(abs(w)))
		must(t, os.Mkdir(abs(w), 0o755))
		// the report's own check: a path that is not a regular file is the
		// store's conflict, as when a report is recorded
		if err := run(w, rp, rr); errCode(err) != vault.CodeConflict {
			t.Fatalf("directory: %v", err)
		}
		if len(w.recheckFiles("a-1")) != 0 {
			t.Fatal("stored")
		}
		w.wantStatus("a-1", contract.SteeringRecheckRequired)
	})
	t.Run("denied", func(t *testing.T) {
		w, rp, rr, _ := accepted(t)
		w.selectVersion("1.1.0")
		setDeny(t, w.root, "build/**")
		wantRules(t, "denied", run(w, rp, rr), vault.CodePolicyDenied, "policy_denied")
		if len(w.recheckFiles("a-1")) != 0 {
			t.Fatal("stored")
		}
	})
	t.Run("uri and git revision only", func(t *testing.T) {
		w := newRWorld(t)
		rp, rr := w.deliver("a-1", obj{"uri": "https://example.org/board.zip", "sha256": hex64('c'), "description": "board"})
		if rp["code_revision"].(obj)["vcs"] != "git" {
			t.Fatal("the scenario needs a Git code revision")
		}
		w.accept("a-1", rp, rr)
		w.selectVersion("1.1.0")
		wantRules(t, "uri only", run(w, rp, rr), vault.CodePreconditionFailed, RuleRecheckNotEligible)
		w.wantStatus("a-1", contract.SteeringRecheckRequired)
	})
	t.Run("dirty and non-git reports are eligible with a local artifact", func(t *testing.T) {
		for name, cr := range map[string]obj{
			"dirty":  {"vcs": "git", "commit": "0123abc", "dirty": true},
			"no vcs": {"vcs": "none", "commit": "", "dirty": true},
		} {
			w := newRWorld(t)
			_, err := w.open("a-1", "")
			must(t, err)
			rp := w.reportPayload("a-1", "delivered")
			rp["code_revision"] = cr
			rp["artifacts"] = list(w.workArt())
			rr, err := w.report(rp)
			must(t, err)
			w.selectVersion("1.1.0")
			if err := run(w, rp, rr); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}

// ---- W5: reading receipts (X2) ----

func TestRecheckReceipts(t *testing.T) {
	receipt := func(w *rworld, description string) obj {
		return w.artifact(w.doc("1.0.0", docChecklist).Path, description)
	}
	cases := map[string]func(w *rworld) []any{
		"receipt with steering-read":     func(w *rworld) []any { return []any{receipt(w, "steering-read review checklist")} },
		"receipt without the prefix":     func(w *rworld) []any { return []any{receipt(w, "the checklist I used")} },
		"consumed path outside steering": func(w *rworld) []any { return []any{w.artifact(guidelineRel, "constraints")} },
		"two receipts": func(w *rworld) []any {
			return []any{receipt(w, "steering-read a"), w.artifact(w.doc("1.0.0", docLayout).Path, "steering-read b")}
		},
	}
	for name, arts := range cases {
		w := newRWorld(t)
		rp, rr := w.deliver("a-1", arts(w)...)
		w.accept("a-1", rp, rr)
		w.selectVersion("1.1.0")
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)))
		wantRules(t, name, err, vault.CodePreconditionFailed, RuleRecheckNotEligible)
		if len(w.recheckFiles("a-1")) != 0 {
			t.Errorf("%s: stored", name)
		}
		// receipts alone never verify the artifacts of the evidence
		ev, err := w.d.SteeringEvidence(testFD, sdd1, w.contractRev(sdd1))
		must(t, err)
		if ev.ArtifactsVerified || !ev.Eligible {
			t.Errorf("%s: evidence %+v", name, ev)
		}
	}

	// a receipt and a work artifact: accepted, both bound
	w := newRWorld(t)
	rp, rr := w.deliver("a-1", receipt(w, "steering-read review checklist"), w.workArt())
	w.accept("a-1", rp, rr)
	w.selectVersion("1.1.0")
	p := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	res, err := w.recheck(p)
	must(t, err)
	var doc RecheckDoc
	must(t, json.Unmarshal(readFile(t, w.root, res.Path), &doc))
	want := []FileDigest{
		{Path: w.doc("1.0.0", docChecklist).Path, SHA256: w.doc("1.0.0", docChecklist).SHA256},
		{Path: workArtifact, SHA256: vault.Revision(readFile(t, w.root, workArtifact))},
	}
	if !reflect.DeepEqual(doc.Bindings.Artifacts, want) {
		t.Fatalf("bindings %+v, want %+v", doc.Bindings.Artifacts, want)
	}
	w.wantStatus("a-1", contract.SteeringCurrent)
	// a changed receipt file refuses the next write: every reported local
	// artifact is rehashed
	writeFile(t, w.root, w.doc("1.0.0", docChecklist).Path, "Review checklist, edited in place.\n")
	_, err = w.recheck(withEvidence(p, "after the receipt changed"))
	wantRules(t, "changed receipt", err, vault.CodePreconditionFailed, RuleArtifactDigest)
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
}

// ---- W6: selection and guides ----

func TestRecheckSelectionAndGuides(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	// 1.3.0 changes the layout rules (design, implement) and the checklist;
	// 1.4.0 changes the checklist and moves it to implement,verify
	w.addVersion("1.3.0", func(g *guideSpec) {
		checklistRevision("3")(g)
		if g.doc == docLayout {
			g.content = "Layout rules, revision 1.\n"
		}
	})
	w.addVersion("1.4.0", func(g *guideSpec) {
		checklistRevision("4")(g)
		if g.doc == docChecklist {
			g.phases = []string{"implement", "verify"}
		}
	})
	try := func(guides ...any) error {
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, guides...))
		return err
	}
	checklist11 := w.guideEntry("1.1.0", docChecklist)

	w.k.Env.Steering = nil
	wantRules(t, "nil view", try(checklist11), vault.CodePreconditionFailed, contract.RuleSteeringUnselected)
	w.k.Env.Steering = contract.StaticSteering{List: contract.SteeringResolved{Schema: contract.SchemaSteeringResolved}, Docs: w.installed}
	wantRules(t, "empty pins revision", try(checklist11), vault.CodePreconditionFailed, contract.RuleSteeringUnselected)
	w.k.Env.Steering = contract.StaticSteering{Err: errors.New("resolver down"), Docs: w.installed}
	wantRules(t, "failing view", try(checklist11), vault.CodePreconditionFailed, contract.RuleSteeringUnresolved)
	bad := w.selection("1.1.0")
	bad.List.Schema = "forgia.steering-resolved/v9"
	w.k.Env.Steering = bad
	wantRules(t, "inconsistent list", try(checklist11), vault.CodePreconditionFailed, contract.RuleSteeringUnresolved)

	// nothing changed: no guide is a member
	w.selectVersion("1.0.0")
	wantRules(t, "no drift", try(w.guideEntry("1.0.0", docChecklist)), vault.CodePreconditionFailed, RuleRecheckGuide)

	w.selectVersion("1.1.0")
	wantRules(t, "an unchanged guide", try(w.guideEntry("1.1.0", docLayout)), vault.CodePreconditionFailed, RuleRecheckGuide)
	wantRules(t, "a guide the SDD does not bind", try(w.guideEntry("1.1.0", docPinMap)), vault.CodePreconditionFailed, RuleRecheckGuide)
	wantRules(t, "the pinned revision instead of the selected one", try(w.guideEntry("1.0.0", docChecklist)), vault.CodePreconditionFailed, RuleRecheckGuide)
	wrong := clone(checklist11)
	wrong["sha256"] = hex64('f')
	wantRules(t, "a wrong selected digest", try(wrong), vault.CodePreconditionFailed, RuleRecheckGuide)
	other := clone(checklist11)
	other["document"] = "cad-other"
	wantRules(t, "another document identity", try(other), vault.CodePreconditionFailed, RuleRecheckGuide)

	w.selectVersion("1.3.0")
	wantRules(t, "a changed design guide", try(w.guideEntry("1.3.0", docLayout)), vault.CodePreconditionFailed, RuleRecheckGuide)
	w.selectVersion("1.4.0")
	wantRules(t, "a guide whose phases moved", try(w.guideEntry("1.4.0", docChecklist)), vault.CodePreconditionFailed, RuleRecheckGuide)

	// guide bytes edited on disk while the selection still names the old digest
	w.selectVersion("1.1.0")
	selected := w.doc("1.1.0", docChecklist).Path
	original := readFile(t, w.root, selected)
	writeFile(t, w.root, selected, "Review checklist, edited locally.\n")
	wantRules(t, "guide bytes edited", try(checklist11), vault.CodePreconditionFailed, RuleRecheckGuide)
	must(t, os.Remove(filepath.Join(w.root, filepath.FromSlash(selected))))
	wantRules(t, "guide file missing", try(checklist11), vault.CodePreconditionFailed, RuleRecheckGuide)
	if got := w.recheckFiles("a-1"); len(got) != 0 {
		t.Fatalf("a refused recheck was stored: %v", got)
	}
	writeFile(t, w.root, selected, string(original))
	if err := try(checklist11); err != nil {
		t.Fatal(err)
	}
}

// ---- W7: a verify-only recheck beside a rebind ----

func TestRecheckStoredWhileAnotherGuideNeedsRebind(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.addVersion("1.3.0", func(g *guideSpec) {
		checklistRevision("3")(g)
		if g.doc == docLayout {
			g.content = "Layout rules, revision 1.\n"
		}
	})
	w.selectVersion("1.3.0")
	w.wantStatus("a-1", contract.SteeringRebindRequired)
	res, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.3.0", docChecklist)))
	if err != nil || !res.Written || res.Sequence != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	w.wantStatus("a-1", contract.SteeringRebindRequired)
	sv := w.sv("a-1")
	if sv["record"] != nil || len(sv["rechecks"].([]any)) != 1 {
		t.Fatalf("projection: %v", sv)
	}
}

// ---- W8: history is untouched ----

func TestRecheckLeavesHistoryUntouched(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	before := w.historyDigests()
	if len(before) < 12 {
		t.Fatalf("only %d history files", len(before))
	}
	w.selectVersion("1.1.0")
	base := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	for i, p := range []obj{base, withEvidence(base, "again"), w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist, "fail"))} {
		_, err := w.recheck(p)
		must(t, err)
		if after := w.historyDigests(); !reflect.DeepEqual(after, before) {
			t.Fatalf("recheck %d changed a history file", i+1)
		}
	}
	// refused writes change nothing at all
	all := treeDigest(t, w.root)
	_, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docLayout)))
	if err == nil || treeDigest(t, w.root) != all {
		t.Fatalf("a refused recheck changed the vault: %v", err)
	}
}

// ---- W9: failed create, crash after link, concurrent writers (G2) ----

func TestRecheckFailedCreateAndCrash(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	p := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	// a create the write policy refuses leaves no record
	writeFile(t, w.root, ".forgia/guardrails/deny.toml", "[write]\npatterns = [\"*.pem\", \"secrets/**\", \"**/steering-recheck-*.json\"]\n")
	if _, err := w.recheck(p); errCode(err) != vault.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %v", err)
	}
	if got := w.recheckFiles("a-1"); len(got) != 0 {
		t.Fatalf("a failed create left %v", got)
	}
	writeFile(t, w.root, ".forgia/guardrails/deny.toml", "[write]\npatterns = [\"*.pem\", \"secrets/**\"]\n")
	// the next write takes the same sequence; a crash right after the link
	// leaves a whole, valid record
	plan := &faultPlan{}
	if _, err := w.payloadHooked(plan, SteeringRecheck, p); err != nil {
		t.Fatal(err)
	}
	if got := w.recheckFiles("a-1"); !reflect.DeepEqual(got, []string{"steering-recheck-000001.json"}) {
		t.Fatalf("files %v", got)
	}
	link := 0
	for i, pt := range plan.points {
		if pt == "create.after_link" {
			link = i + 1
		}
	}
	if link == 0 {
		t.Fatalf("no create.after_link among %v", plan.points)
	}
	q := withEvidence(p, "the crashing write")
	if _, err := w.payloadHooked(&faultPlan{failAt: link}, SteeringRecheck, q); !errors.Is(err, errCrash) {
		t.Fatalf("want the injected crash, got %v", err)
	}
	if got := w.recheckFiles("a-1"); len(got) != 2 {
		t.Fatalf("files after the crash %v", got)
	}
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	for _, i := range is {
		if i.Rule == RuleRecheckInvalid || i.Severity == contract.SeverityError {
			t.Fatalf("the crash left an invalid record: %+v", i)
		}
	}
	// the retry of the crashed payload reads record 2 and reports the stale view
	res, err := w.recheck(q)
	must(t, err)
	if res.Written || res.Sequence != 2 || !res.ViewStale {
		t.Fatalf("retry after the crash: %+v", res)
	}
	res, err = w.recheck(withEvidence(p, "after the crash"))
	must(t, err)
	if res.Sequence != 3 || res.ViewStale {
		t.Fatalf("next write: %+v", res)
	}
}

func TestRecheckConcurrentWritersGetDistinctSequences(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	base := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	const rounds = 6
	for round := 0; round < rounds; round++ {
		var wg sync.WaitGroup
		seqs := make([]int, 2)
		errs := make([]error, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				// each writer has its own store, like two processes
				s, err := vault.OpenStore(w.root)
				if err != nil {
					errs[i] = err
					return
				}
				defer s.Close()
				k := Kit{Env: contract.Env{Validator: w.cv, Derived: NewDerived(s, w.sc, nil), Steering: w.selection("1.1.0")}, Schemas: w.sc}
				payload := mustMarshal(t, withEvidence(base, "round "+itoa(round)+" writer "+itoa(i)))
				errs[i] = s.WithLock(context.Background(), func(tx *vault.Tx) error {
					res, err := SteeringRecheck(context.Background(), tx, k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: payload, Now: w.clock.Add(1e9)})
					if err == nil {
						seqs[i] = res.Sequence
					}
					return err
				})
			}(i)
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		sort.Ints(seqs)
		if seqs[0] != 2*round+1 || seqs[1] != 2*round+2 {
			t.Fatalf("round %d: sequences %v", round, seqs)
		}
	}
	if got := w.recheckFiles("a-1"); len(got) != 2*rounds {
		t.Fatalf("%d files", len(got))
	}
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	if err != nil || len(is) != 0 {
		t.Fatalf("verify: %v %+v", err, is)
	}
}

// ---- I1, I2: isolation of an invalid recheck (G4) ----

// rewriteRecord rewrites a stored record after a mutation of its parsed form.
func rewriteRecord(t *testing.T, root, rel string, mut func(m obj)) {
	t.Helper()
	var m obj
	must(t, json.Unmarshal(readFile(t, root, rel), &m))
	mut(m)
	c, err := contract.CanonicalOf(m)
	must(t, err)
	writeFile(t, root, rel, string(c)+"\n")
}

func TestInvalidRecheckIsIsolated(t *testing.T) {
	type breaker func(t *testing.T, w *rworld, rel string)
	payloadOf := func(m obj) obj { return m["payload"].(obj) }
	cases := map[string]breaker{
		"L1 not json": func(t *testing.T, w *rworld, rel string) { writeFile(t, w.root, rel, "{not json") },
		"L1 schema": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { delete(m, "bindings") })
		},
		"L1 ref member": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { payloadOf(m)["guides"].([]any)[0].(obj)["ref"] = "x" })
		},
		"L1 too large": func(t *testing.T, w *rworld, rel string) {
			writeFile(t, w.root, rel, strings.Repeat(" ", MaxRecordBytes+10))
		},
		"L2 fd": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { m["fd"] = "FD-other" })
		},
		"L2 attempt": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { payloadOf(m)["attempt"] = "a-7" })
		},
		"L3 sequence": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { m["sequence"] = 2 })
		},
		"L3 gap": func(t *testing.T, w *rworld, rel string) {
			to := strings.Replace(rel, "000001", "000002", 1)
			rewriteRecord(t, w.root, rel, func(m obj) { m["sequence"] = 2 })
			must(t, os.Rename(filepath.Join(w.root, filepath.FromSlash(rel)), filepath.Join(w.root, filepath.FromSlash(to))))
		},
		"L4 report digest": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { payloadOf(m)["reviewed"].(obj)["report_sha256"] = hex64('e') })
		},
		"L4 contract revision": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { payloadOf(m)["reviewed"].(obj)["contract_revision"] = hex64('e') })
		},
		"L4 code revision": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { payloadOf(m)["reviewed"].(obj)["code_revision"].(obj)["commit"] = "fedcba9" })
		},
		"L5 executor": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { payloadOf(m)["actor"] = actorMap(executor) })
		},
		"L6 bindings": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { m["bindings"].(obj)["artifacts"].([]any)[0].(obj)["sha256"] = hex64('e') })
		},
		"L6 bindings path": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { m["bindings"].(obj)["artifacts"].([]any)[0].(obj)["path"] = "build/other.bin" })
		},
		"L7 duplicate guide": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) { gs := payloadOf(m)["guides"].([]any); payloadOf(m)["guides"] = append(gs, gs[0]) })
		},
		"L7 duplicate check": func(t *testing.T, w *rworld, rel string) {
			rewriteRecord(t, w.root, rel, func(m obj) {
				g := payloadOf(m)["guides"].([]any)[0].(obj)
				g["checks"] = append(g["checks"].([]any), g["checks"].([]any)[0])
			})
		},
		// the exact entry is present but cannot be read as a record: it is
		// invalid evidence, never skipped and never opened
		"denied by the read policy": func(t *testing.T, w *rworld, rel string) { setDeny(t, w.root, rel) },
		"a directory at the path": func(t *testing.T, w *rworld, rel string) {
			abs := filepath.Join(w.root, filepath.FromSlash(rel))
			must(t, os.Rename(abs, filepath.Join(w.root, "preserved-recheck.json")))
			must(t, os.Mkdir(abs, 0o700))
		},
		"a symlink at the path": func(t *testing.T, w *rworld, rel string) {
			abs := filepath.Join(w.root, filepath.FromSlash(rel))
			kept := filepath.Join(w.root, "preserved-recheck.json")
			must(t, os.Rename(abs, kept))
			must(t, os.Symlink(kept, abs))
		},
		"L8 beyond the limit": func(t *testing.T, w *rworld, rel string) {
			// the schema caps the stored sequence at 99, so a file numbered
			// 100 fails L1 as well as the count rule
			to := strings.Replace(rel, "000001", "000100", 1)
			writeFile(t, w.root, to, string(readFile(t, w.root, rel)))
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			// an undecided attempt with a delivered report and a passing recheck
			w := newRWorld(t)
			rp, rr := w.deliver("a-1")
			w.selectVersion("1.1.0")
			p := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
			res, err := w.recheck(p)
			must(t, err)
			w.wantStatus("a-1", contract.SteeringCurrent)
			rev := w.contractRev(sdd1)
			undecidedBefore, _ := w.d.UndecidedAttempt(testFD, sdd1)
			acceptedBefore, _ := w.d.AcceptedFor(testFD, sdd1, rev)

			breakIt(t, w, res.Path)

			is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
			must(t, err)
			found := false
			for _, i := range is {
				if i.Rule == RuleRecheckInvalid && i.Severity == contract.SeverityError {
					found = true
				} else if i.Severity == contract.SeverityError {
					t.Fatalf("an invalid recheck produced another error: %+v", i)
				}
			}
			if !found {
				t.Fatalf("Verify does not report recheck_invalid: %+v", is)
			}
			for _, deep := range []bool{true, false} {
				st, err := loadSDDMode(context.Background(), w.s, w.sc, testFD, sdd1, deep)
				must(t, err)
				if st.corrupt() || len(st.RecheckIssues) == 0 {
					t.Fatalf("deep=%v: corrupt %v, recheck issues %d", deep, st.corrupt(), len(st.RecheckIssues))
				}
			}
			if err := w.d.Check(testFD, sdd1); err != nil {
				t.Fatalf("the strict check of the mutating guards fails: %v", err)
			}
			if u, err := w.d.UndecidedAttempt(testFD, sdd1); err != nil || u != undecidedBefore {
				t.Fatalf("UndecidedAttempt changed: %v %v", u, err)
			}
			if a, err := w.d.AcceptedFor(testFD, sdd1, rev); err != nil || a != acceptedBefore {
				t.Fatalf("AcceptedFor changed: %v %v", a, err)
			}
			ev, err := w.d.SteeringEvidence(testFD, sdd1, rev)
			must(t, err)
			if !ev.Invalid {
				t.Fatalf("evidence not invalid: %+v", ev)
			}
			w.wantStatus("a-1", contract.SteeringUnknown)
			view := w.show("a-1")
			if view["verified"] != false || len(w.sv("a-1")["issues"].([]any)) == 0 {
				t.Fatalf("the view hides the invalid recheck: verified %v", view["verified"])
			}
			inv, err := InventoryOf(context.Background(), w.s, w.k, testFD, sdd1)
			must(t, err)
			if inv.Verified || inv.Attempts[0].Verified {
				t.Fatal("the inventory reports the records as verified")
			}
			// a further recheck is refused
			_, err = w.recheck(withEvidence(p, "another look"))
			wantRules(t, "further recheck", err, vault.CodePreconditionFailed, RuleRecheckInvalid)
			// the attempt goes on: review, decision, finalization
			if _, err := w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)); err != nil {
				t.Fatalf("review refused: %v", err)
			}
			dec, err := w.decide(decisionFor("a-1", "accepted", "", 1, lead))
			if err != nil {
				t.Fatalf("decision refused: %v", err)
			}
			if a, err := w.d.AcceptedFor(testFD, sdd1, rev); err != nil || !a {
				t.Fatalf("AcceptedFor after the decision: %v %v", a, err)
			}
			w.wantStatus("a-1", contract.SteeringUnknown)
			if _, err := w.finalize(finalizationFor("a-1", dec.RecordSHA256, rev)); err != nil {
				t.Fatalf("finalization refused: %v", err)
			}
			if fin, err := w.d.Finalized(testFD, sdd1); err != nil || !fin {
				t.Fatalf("Finalized: %v %v", fin, err)
			}
			if got := w.status("a-1"); got == contract.SteeringCurrent {
				t.Fatal("an invalid recheck reads as current")
			}
			w.wantStatus("a-1", contract.SteeringHistorical)
		})
	}
}

func TestRecheckNeverEntersTheReviewChain(t *testing.T) {
	w := newRWorld(t)
	rp, rr := w.deliver("a-1")
	w.selectVersion("1.1.0")
	p := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	_, err := w.recheck(p)
	must(t, err)
	_, err = w.recheck(withEvidence(p, "again"))
	must(t, err)
	rv, err := w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp))
	must(t, err)
	dec, err := w.decide(decisionFor("a-1", "accepted", "", 1, lead))
	must(t, err)
	st, err := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
	must(t, err)
	a := st.find("a-1")
	if len(a.Reviews) != 1 || len(a.Rechecks) != 2 || len(a.Issues) != 0 || len(a.RecheckIssues) != 0 {
		t.Fatalf("reviews %d rechecks %d issues %v %v", len(a.Reviews), len(a.Rechecks), a.Issues, a.RecheckIssues)
	}
	if !reflect.DeepEqual(a.DecisionDoc.Bindings.ReviewSHA256, []string{rv.RecordSHA256}) || a.DecisionDoc.Payload.ReviewedRounds != 1 {
		t.Fatalf("decision bindings %+v", a.DecisionDoc.Bindings)
	}
	// the record files of the attempt, in order: rechecks after the decision
	var names []string
	for _, r := range a.recordsView() {
		names = append(names, r.(map[string]any)["file"].(string))
	}
	want := []string{"attempt.json", "executor-report.json", "review-01.json", "decision.json", "steering-recheck-000001.json", "steering-recheck-000002.json"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("records %v", names)
	}
	// an unrelated file is still an unexpected entry (a warning)
	writeFile(t, w.root, w.attemptFile("a-1", "steering-recheck-1.json"), "{}")
	writeFile(t, w.root, w.attemptFile("a-1", "notes.txt"), "x")
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	unexpected := 0
	for _, i := range is {
		if i.Rule != RuleUnexpectedEntry || i.Severity != contract.SeverityWarning {
			t.Fatalf("issue %+v", i)
		}
		unexpected++
	}
	if unexpected != 2 {
		t.Fatalf("%d unexpected entries", unexpected)
	}
	// a damaged recheck is never a record_binding issue of the chain
	rewriteRecord(t, w.root, w.attemptFile("a-1", "steering-recheck-000002.json"), func(m obj) {
		m["payload"].(obj)["reviewed"].(obj)["report_sha256"] = hex64('e')
	})
	is, err = Verify(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	for _, i := range is {
		if i.Rule == RuleRecordBinding || i.Rule == RuleAttemptCorrupt || i.Rule == RuleRecordSchema {
			t.Fatalf("a recheck finding entered the chain rules: %+v", i)
		}
	}
	if _, err := w.finalize(finalizationFor("a-1", dec.RecordSHA256, w.contractRev(sdd1))); err != nil {
		t.Fatalf("finalization refused: %v", err)
	}
}

// A recheck entry that is present but is not a readable regular file is
// invalid evidence. It is neither skipped (an older pass would stand as the
// latest record) nor allowed to fail the load (one evidence file would block
// the attempt's own records).
func TestUnreadableNewestRecheckWithholdsCurrentAndIsolates(t *testing.T) {
	for _, kind := range []string{"denied", "directory", "symlink", "directory beyond the last record"} {
		t.Run(kind, func(t *testing.T) {
			w, rp, rr, dec := accepted(t)
			w.selectVersion("1.1.0")
			pass := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
			_, err := w.recheck(pass)
			must(t, err)
			w.wantStatus("a-1", contract.SteeringCurrent)
			latest, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist, "fail")))
			must(t, err)
			w.wantStatus("a-1", contract.SteeringRecheckRequired)
			abs := filepath.Join(w.root, filepath.FromSlash(latest.Path))
			kept := filepath.Join(w.root, "preserved-recheck.json")
			bad := latest.Path
			switch kind {
			case "denied":
				setDeny(t, w.root, latest.Path)
			case "directory":
				must(t, os.Rename(abs, kept))
				must(t, os.Mkdir(abs, 0o700))
			case "symlink":
				must(t, os.Rename(abs, kept))
				must(t, os.Symlink(kept, abs))
			case "directory beyond the last record":
				bad = w.attemptFile("a-1", RecheckFile(3))
				must(t, os.Mkdir(filepath.Join(w.root, filepath.FromSlash(bad)), 0o700))
			}
			// the older pass does not become current
			w.wantStatus("a-1", contract.SteeringUnknown)
			rev := w.contractRev(sdd1)
			ev, err := w.d.SteeringEvidence(testFD, sdd1, rev)
			if err != nil || !ev.Invalid {
				t.Fatalf("evidence: %+v %v", ev, err)
			}
			// Verify reports it, on its own, without failing
			is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
			if err != nil {
				t.Fatalf("Verify failed instead of reporting: %v", err)
			}
			found := false
			for _, i := range is {
				switch {
				case i.Rule == RuleRecheckInvalid && i.Severity == contract.SeverityError && i.Path == bad:
					found = true
				case i.Severity == contract.SeverityError && i.Rule != RuleRecheckInvalid:
					t.Fatalf("another error: %+v", i)
				}
			}
			if !found {
				t.Fatalf("no recheck_invalid on %s: %+v", bad, is)
			}
			// the attempt and its decision are as valid as before
			for _, deep := range []bool{true, false} {
				st, err := loadSDDMode(context.Background(), w.s, w.sc, testFD, sdd1, deep)
				if err != nil || st.corrupt() {
					t.Fatalf("deep=%v: %v corrupt=%v", deep, err, st != nil && st.corrupt())
				}
			}
			if err := w.d.Check(testFD, sdd1); err != nil {
				t.Fatal(err)
			}
			if a, err := w.d.AcceptedFor(testFD, sdd1, rev); err != nil || !a {
				t.Fatalf("AcceptedFor: %v %v", a, err)
			}
			if u, err := w.d.UndecidedAttempt(testFD, sdd1); err != nil || u {
				t.Fatalf("UndecidedAttempt: %v %v", u, err)
			}
			view := w.show("a-1")
			if view["state"] != "accepted" || view["verified"] != false {
				t.Fatalf("view: state %v verified %v", view["state"], view["verified"])
			}
			if _, err := List(context.Background(), w.s, w.k, testFD, sdd1); err != nil {
				t.Fatal(err)
			}
			if _, err := Render(context.Background(), w.s, w.k, testFD, sdd1); err != nil {
				t.Fatal(err)
			}
			inv, err := InventoryOf(context.Background(), w.s, w.k, testFD, sdd1)
			if err != nil || inv.Verified {
				t.Fatalf("inventory: verified %v, %v", inv.Verified, err)
			}
			// no new evidence is recorded over bad evidence
			_, err = w.recheck(withEvidence(pass, "a look past the bad entry"))
			wantRules(t, "further recheck", err, vault.CodePreconditionFailed, RuleRecheckInvalid)
			// the historical finalization is not blocked
			if _, err := w.finalize(finalizationFor("a-1", dec.RecordSHA256, rev)); err != nil {
				t.Fatalf("finalization blocked by a bad recheck entry: %v", err)
			}
			w.wantStatus("a-1", contract.SteeringHistorical)
			is, err = Verify(context.Background(), w.s, w.k, testFD, sdd1)
			if err != nil || !contract.HasErrors(is) {
				t.Fatalf("Verify after finalization must still reject the bad evidence: %v %+v", err, is)
			}
		})
	}
}

// ---- F1, F2, F3 and the status constraints ----

func TestRecheckMakesAnUpgradedVerifyGuideCurrent(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.wantStatus("a-1", contract.SteeringCurrent)
	before := w.historyDigests()

	w.selectVersion("1.1.0")
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
	sv := w.sv("a-1")
	var checklist map[string]any
	for _, g := range sv["guides"].([]any) {
		if g.(map[string]any)["document"] == docChecklist {
			checklist = g.(map[string]any)
		}
	}
	pinned, selected := w.doc("1.0.0", docChecklist), w.doc("1.1.0", docChecklist)
	if checklist == nil || checklist["state"] != contract.SteeringVerifyChanged ||
		!reflect.DeepEqual(checklist["pinned"], map[string]any{"path": pinned.Path, "sha256": pinned.SHA256}) ||
		!reflect.DeepEqual(checklist["selected"], map[string]any{"path": selected.Path, "sha256": selected.SHA256}) {
		t.Fatalf("projection of the checklist: %v", checklist)
	}
	if sv["pins_revision"] != sha("pins 1.1.0") || sv["record"] != nil {
		t.Fatalf("projection: %v", sv)
	}

	res, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)))
	must(t, err)
	w.wantStatus("a-1", contract.SteeringCurrent)
	sv = w.sv("a-1")
	if !reflect.DeepEqual(sv["record"], map[string]any{"path": res.Path, "sequence": 1, "sha256": res.RecordSHA256}) {
		t.Fatalf("deciding record: %v", sv["record"])
	}
	if !reflect.DeepEqual(sv["rechecks"], []any{map[string]any{"file": res.File, "sequence": 1, "sha256": res.RecordSHA256}}) {
		t.Fatalf("rechecks: %v", sv["rechecks"])
	}
	// the SDD, the consumed bundle, the report and the decision are byte-identical
	if !reflect.DeepEqual(w.historyDigests(), before) {
		t.Fatal("the recheck changed the history")
	}
	// the attempt, its state and its decision read as before
	view := w.show("a-1")
	if view["state"] != "accepted" || view["verified"] != true || view["view_stale"] != false {
		t.Fatalf("view: %v %v %v", view["state"], view["verified"], view["view_stale"])
	}
}

func TestRecheckStatusAfterLaterEvidenceAndUpgrades(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	pass := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	first, err := w.recheck(pass)
	must(t, err)
	w.wantStatus("a-1", contract.SteeringCurrent)

	// a later failure withholds the status; the earlier record stays readable
	_, err = w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist, "pass", "fail")))
	must(t, err)
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
	_, err = w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist, "not-run")))
	must(t, err)
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
	if got := readFile(t, w.root, first.Path); vault.Revision(got) != first.RecordSHA256 {
		t.Fatal("the earlier record changed")
	}
	// a later pass restores it
	third, err := w.recheck(withEvidence(pass, "all checks again, all pass"))
	must(t, err)
	w.wantStatus("a-1", contract.SteeringCurrent)
	if w.sv("a-1")["record"].(map[string]any)["sequence"] != third.Sequence {
		t.Fatalf("deciding record: %v", w.sv("a-1")["record"])
	}

	// a second upgrade: evidence against 1.1.0 no longer covers the changed set
	w.selectVersion("1.2.0")
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
	_, err = w.recheck(pass)
	must(t, err) // an exact retry: a read, nothing new
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
	_, err = w.recheck(withEvidence(pass, "against the old revision"))
	wantRules(t, "evidence for the previous revision", err, vault.CodePreconditionFailed, RuleRecheckGuide)
	_, err = w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.2.0", docChecklist)))
	must(t, err)
	w.wantStatus("a-1", contract.SteeringCurrent)
	// back to 1.1.0: the latest record compatible with that set is the pass
	w.selectVersion("1.1.0")
	w.wantStatus("a-1", contract.SteeringCurrent)

	// a changed artifact withholds it; the records stay readable
	writeFile(t, w.root, workArtifact, "board build 2\n")
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
	if len(w.sv("a-1")["rechecks"].([]any)) != 5 {
		t.Fatalf("rechecks: %v", w.sv("a-1")["rechecks"])
	}
	writeFile(t, w.root, workArtifact, "board build 1\n")
	w.wantStatus("a-1", contract.SteeringCurrent)

	// selecting the originally bound digest again: current without a recheck
	w.selectVersion("1.0.0")
	w.wantStatus("a-1", contract.SteeringCurrent)
	if w.sv("a-1")["record"] != nil {
		t.Fatal("an unchanged selection names a deciding record")
	}
	// a failed resolve is unknown, never an empty selection
	w.k.Env.Steering = contract.StaticSteering{Err: errors.New("resolver down"), Docs: w.installed}
	w.wantStatus("a-1", contract.SteeringUnknown)
	if w.sv("a-1")["reason"] == nil {
		t.Fatal("unknown without a reason")
	}
}

func TestRecheckPartialEvidenceOverTwoGuides(t *testing.T) {
	// an SDD that binds two verify-only guides: a partial record withholds
	// the status, also after a full pass
	w := newRWorld(t)
	extra := func(n string) func(g *guideSpec) {
		return func(g *guideSpec) {
			checklistRevision(n)(g)
			if g.doc == docPinMap {
				g.doc, g.file, g.phases, g.scopes = "cad-signoff", "cad/signoff.md", []string{"verify"}, []string{"cad"}
				g.content = "Sign-off, revision " + n + ".\n"
			}
		}
	}
	w.addVersion("2.0.0", extra("0"))
	w.addVersion("2.1.0", extra("1"))
	w.createSDDWith(sdd2, []string{"internal/other/**"}, obj{"path": guidelineRel, "applies": "all"},
		w.gl("2.0.0", docLayout), w.gl("2.0.0", docChecklist), w.gl("2.0.0", "cad-signoff"))
	w.readySDD(sdd2)
	on2 := func(fn func(context.Context, *vault.Tx, Kit, PayloadRequest) (*Result, error), p obj) *Result {
		t.Helper()
		var res *Result
		must(t, w.lock(func(tx *vault.Tx) error {
			var err error
			res, err = fn(context.Background(), tx, w.k, PayloadRequest{FD: testFD, SDD: sdd2, Payload: mustMarshal(t, p), Now: w.now()})
			return err
		}))
		return res
	}
	rev2 := w.contractRev(sdd2)
	must(t, w.lock(func(tx *vault.Tx) error {
		_, err := Open(context.Background(), tx, w.k, OpenRequest{FD: testFD, SDD: sdd2, Attempt: "b-1", ContractRevision: rev2, Actor: executor, Now: w.now()})
		return err
	}))
	rp := w.reportPayload("b-1", "delivered")
	rp["contract_revision"] = rev2
	rp["changes"] = list(obj{"path": "internal/other/x.go", "change": "added"})
	rp["artifacts"] = list(w.workArt())
	rr := on2(Report, rp)
	status := func() string {
		t.Helper()
		m, err := Show(context.Background(), w.s, w.k, testFD, sdd2, "b-1")
		must(t, err)
		return m["steering_verification"].(map[string]any)["status"].(string)
	}
	w.selectVersion("2.0.0")
	if got := status(); got != contract.SteeringCurrent {
		t.Fatalf("bound selection: %s", got)
	}
	w.selectVersion("2.1.0")
	if got := status(); got != contract.SteeringRecheckRequired {
		t.Fatalf("after the upgrade: %s", got)
	}
	both := w.recheckFor("b-1", rp, rr, w.guideEntry("2.1.0", docChecklist), w.guideEntry("2.1.0", "cad-signoff"))
	one := w.recheckFor("b-1", rp, rr, w.guideEntry("2.1.0", docChecklist))
	on2(SteeringRecheck, one)
	if got := status(); got != contract.SteeringRecheckRequired {
		t.Fatalf("a partial record covers the set: %s", got)
	}
	on2(SteeringRecheck, both)
	if got := status(); got != contract.SteeringCurrent {
		t.Fatalf("a full pass: %s", got)
	}
	on2(SteeringRecheck, withEvidence(one, "a later, partial look"))
	if got := status(); got != contract.SteeringRecheckRequired {
		t.Fatalf("a later partial record does not withhold: %s", got)
	}
}

func TestRecheckStatusOfOpenRejectedAndFinalizedAttempts(t *testing.T) {
	t.Run("open attempt without a report", func(t *testing.T) {
		w := newRWorld(t)
		_, err := w.open("a-1", "")
		must(t, err)
		// nothing changed and nothing delivered: no evidence to call current
		w.wantStatus("a-1", contract.SteeringNotApplicable)
		w.selectVersion("1.1.0")
		w.wantStatus("a-1", contract.SteeringRebindRequired)
		// once delivered, the same difference asks for a recheck
		rp := w.reportPayload("a-1", "delivered")
		rp["artifacts"] = list(w.workArt())
		_, err = w.report(rp)
		must(t, err)
		w.wantStatus("a-1", contract.SteeringRecheckRequired)
		w.selectVersion("1.0.0")
		w.wantStatus("a-1", contract.SteeringCurrent)
	})
	t.Run("a report that is not delivered certifies nothing", func(t *testing.T) {
		w := newRWorld(t)
		_, _ = w.deliverAs("a-1", "", "failed")
		w.wantStatus("a-1", contract.SteeringNotApplicable)
		w.selectVersion("1.1.0")
		w.wantStatus("a-1", contract.SteeringRebindRequired)
	})
	t.Run("rejected", func(t *testing.T) {
		w := newRWorld(t)
		rp, rr := w.deliver("a-1")
		w.selectVersion("1.1.0")
		p := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
		_, err := w.recheck(p)
		must(t, err)
		w.wantStatus("a-1", contract.SteeringCurrent)
		_, err = w.decide(decisionFor("a-1", "rejected", "not good enough", 0, lead))
		must(t, err)
		w.wantStatus("a-1", contract.SteeringHistorical)
		if len(w.sv("a-1")["rechecks"].([]any)) != 1 {
			t.Fatal("the rejected attempt does not list its recheck")
		}
		_, err = w.recheck(withEvidence(p, "after the rejection"))
		wantRules(t, "write after rejection", err, vault.CodePreconditionFailed, RuleRecheckNotEligible)
	})
	t.Run("finalized", func(t *testing.T) {
		w, rp, rr, dec := accepted(t)
		w.selectVersion("1.1.0")
		p := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
		_, err := w.recheck(p)
		must(t, err)
		_, err = w.finalize(finalizationFor("a-1", dec.RecordSHA256, w.contractRev(sdd1)))
		must(t, err)
		w.wantStatus("a-1", contract.SteeringHistorical)
		w.selectVersion("1.2.0")
		w.wantStatus("a-1", contract.SteeringHistorical)
		if len(w.sv("a-1")["rechecks"].([]any)) != 1 {
			t.Fatal("the finalized attempt does not list its recheck")
		}
		_, err = w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.2.0", docChecklist)))
		wantRules(t, "write after finalization", err, vault.CodePreconditionFailed, RuleRecheckNotEligible)
	})
	t.Run("superseded and outdated attempts are history", func(t *testing.T) {
		w, _, _, _ := accepted(t)
		w.selectVersion("1.1.0")
		w.updateSDD(sdd1, func(d obj) { d["goal"] = "Persist tasks, revised." })
		w.wantStatus("a-1", contract.SteeringHistorical)
	})
	t.Run("an SDD of the same FD that binds other guides is untouched", func(t *testing.T) {
		w := newRWorld(t)
		w.createSDDWith(sdd2, []string{"internal/other/**"}, obj{"path": guidelineRel, "applies": "all"}, w.gl("1.0.0", docPinMap))
		w.readySDD(sdd2)
		rev2 := w.contractRev(sdd2)
		must(t, w.lock(func(tx *vault.Tx) error {
			if _, err := Open(context.Background(), tx, w.k, OpenRequest{FD: testFD, SDD: sdd2, Attempt: "b-1", ContractRevision: rev2, Actor: executor, Now: w.now()}); err != nil {
				return err
			}
			rp := w.reportPayload("b-1", "delivered")
			rp["contract_revision"] = rev2
			rp["changes"] = list(obj{"path": "internal/other/x.go", "change": "added"})
			rp["artifacts"] = list(w.workArt())
			_, err := Report(context.Background(), tx, w.k, PayloadRequest{FD: testFD, SDD: sdd2, Payload: mustMarshal(t, rp), Now: w.now()})
			return err
		}))
		for _, version := range []string{"1.0.0", "1.1.0", "1.2.0"} {
			w.selectVersion(version)
			m, err := Show(context.Background(), w.s, w.k, testFD, sdd2, "b-1")
			must(t, err)
			if got := m["steering_verification"].(map[string]any)["status"]; got != contract.SteeringCurrent {
				t.Fatalf("firmware SDD under %s: %v", version, got)
			}
		}
	})
	t.Run("no steering record in the bundle", func(t *testing.T) {
		w := newWorld(t)
		w.setup()
		r := &rworld{world: w, installed: map[string]contract.SteeringDocument{}, versions: map[string][]contract.SteeringDocument{}}
		r.addVersion("1.0.0", nil)
		writeFile(t, w.root, workArtifact, "board build 1\n")
		r.selectVersion("1.0.0")
		rp, rr := r.deliver("a-1")
		r.wantStatus("a-1", contract.SteeringNotApplicable)
		_, err := r.recheck(r.recheckFor("a-1", rp, rr, r.guideEntry("1.0.0", docChecklist)))
		wantRules(t, "nothing to recheck", err, vault.CodePreconditionFailed, RuleRecheckGuide)
	})
}

// Constraint: a deep read that would claim current from recheck evidence
// verifies the selected guide bytes; stale or denied bytes yield unknown.
func TestRecheckStatusVerifiesSelectedGuideBytes(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	_, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)))
	must(t, err)
	w.wantStatus("a-1", contract.SteeringCurrent)
	selected := w.doc("1.1.0", docChecklist).Path
	original := string(readFile(t, w.root, selected))
	// the injected selection still names the old digest
	writeFile(t, w.root, selected, "Review checklist, edited after the recheck.\n")
	w.wantStatus("a-1", contract.SteeringUnknown)
	must(t, os.Remove(filepath.Join(w.root, filepath.FromSlash(selected))))
	w.wantStatus("a-1", contract.SteeringUnknown)
	writeFile(t, w.root, selected, original)
	w.wantStatus("a-1", contract.SteeringCurrent)
	setDeny(t, w.root, ".forgia/steering/"+pkgID+"/1.1.0/**")
	w.wantStatus("a-1", contract.SteeringUnknown)
	setDeny(t, w.root, "nothing-denied/**")
	w.wantStatus("a-1", contract.SteeringCurrent)
}

// ---- R1, D1: deep and shallow readers, the Derived seam (G7) ----

func TestRecheckArtifactsAreRehashedByDeepReadersOnly(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	_, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)))
	must(t, err)
	rev := w.contractRev(sdd1)
	ctx := context.Background()
	type shallow struct {
		present, undecided, accepted, finalized bool
		list, render                            string
	}
	read := func() shallow {
		t.Helper()
		var s shallow
		var err error
		s.present, err = w.d.AttemptsPresent(testFD, sdd1)
		must(t, err)
		s.undecided, err = w.d.UndecidedAttempt(testFD, sdd1)
		must(t, err)
		s.accepted, err = w.d.AcceptedFor(testFD, sdd1, rev)
		must(t, err)
		s.finalized, err = w.d.Finalized(testFD, sdd1)
		must(t, err)
		l, err := List(ctx, w.s, w.k, testFD, sdd1)
		must(t, err)
		s.list = string(mustMarshal(t, l))
		r, err := Render(ctx, w.s, w.k, testFD, sdd1)
		must(t, err)
		s.render = string(r)
		return s
	}
	before := read()
	evBefore, err := w.d.SteeringEvidence(testFD, sdd1, rev)
	must(t, err)
	if !evBefore.Eligible || !evBefore.ArtifactsVerified || evBefore.Invalid || len(evBefore.Rechecks) != 1 ||
		!evBefore.Rechecks[0].Guides[0].Passed || evBefore.Attempt != "a-1" || evBefore.State != "accepted" || evBefore.ReportSHA256 != rr.RecordSHA256 {
		t.Fatalf("evidence: %+v", evBefore)
	}
	// the work artifact becomes a directory: hashing it now fails
	abs := filepath.Join(w.root, filepath.FromSlash(workArtifact))
	must(t, os.Remove(abs))
	must(t, os.Mkdir(abs, 0o755))
	if after := read(); !reflect.DeepEqual(after, before) {
		t.Fatal("a shallow reader depends on the artifact bytes")
	}
	ev, err := w.d.SteeringEvidence(testFD, sdd1, rev)
	must(t, err)
	if ev.ArtifactsVerified || !ev.Eligible {
		t.Fatalf("the deep reader did not rehash the artifact: %+v", ev)
	}
	w.wantStatus("a-1", contract.SteeringRecheckRequired)
	// both records implementations of Derived give the same evidence
	st, err := loadSDDMode(ctx, w.s, w.sc, testFD, sdd1, false)
	must(t, err)
	sd := stateDerived{st: st, inner: contract.StoredOnly{}, s: w.s, sc: w.sc}
	ev2, err := sd.SteeringEvidence(testFD, sdd1, rev)
	must(t, err)
	if !reflect.DeepEqual(ev, ev2) {
		t.Fatalf("records.Derived %+v, stateDerived %+v", ev, ev2)
	}
	// another revision than the consumed one is not eligible
	other, err := w.d.SteeringEvidence(testFD, sdd1, hex64('e'))
	must(t, err)
	if other.Eligible {
		t.Fatal("eligible for a revision the attempt did not consume")
	}
}

func TestSteeringEvidenceOfEmptyAndCorruptRecords(t *testing.T) {
	w := newRWorld(t)
	rev := w.contractRev(sdd1)
	ev, err := w.d.SteeringEvidence(testFD, sdd1, rev)
	if err != nil || !reflect.DeepEqual(ev, contract.SteeringEvidence{}) {
		t.Fatalf("no attempt: %+v %v", ev, err)
	}
	rp, rr := w.deliver("a-1")
	w.selectVersion("1.1.0")
	_, err = w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)))
	must(t, err)
	// a corrupt attempt record: never eligible, nothing established
	writeFile(t, w.root, w.attemptFile("a-1", "executor-report.json"), "{not json")
	ev, err = w.d.SteeringEvidence(testFD, sdd1, rev)
	must(t, err)
	if ev.Eligible || !ev.Invalid || len(ev.Rechecks) != 0 || ev.ArtifactsVerified {
		t.Fatalf("corrupt records: %+v", ev)
	}
	// corrupt attempt records are not history: the status is unknown
	w.wantStatus("a-1", contract.SteeringUnknown)
	good := readFile(t, w.root, w.attemptFile("a-1", "attempt.json"))
	writeFile(t, w.root, w.attemptFile("a-1", "attempt.json"), "{not json")
	w.wantStatus("a-1", contract.SteeringUnknown)
	if ev, err = w.d.SteeringEvidence(testFD, sdd1, rev); err != nil || ev.Eligible || !ev.Invalid {
		t.Fatalf("corrupt attempt.json: %+v %v", ev, err)
	}
	writeFile(t, w.root, w.attemptFile("a-1", "attempt.json"), string(good))
	// I/O and policy failures are errors, not answers
	setDeny(t, w.root, "**/attempt.json")
	if _, err := w.d.SteeringEvidence(testFD, sdd1, rev); errCode(err) != vault.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %v", err)
	}
}

// ---- N1: no view, no difference (G9) ----

func TestNoSteeringViewNoProjection(t *testing.T) {
	// the same flow with and without steering files and views: the attempt
	// view has no steering_verification key
	w, rp, rr, _ := accepted(t)
	keys := func(m map[string]any) []string {
		var ks []string
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return ks
	}
	want := []string{"attempt", "attempt_record", "decision", "fd", "issues", "records", "report", "reviews", "sdd", "sequence", "state", "verified", "view_stale"}
	for name, view := range map[string]contract.SteeringView{
		"nil view":            nil,
		"empty pins revision": contract.StaticSteering{List: contract.SteeringResolved{Schema: contract.SchemaSteeringResolved}, Docs: w.installed},
	} {
		w.k.Env.Steering = view
		m := w.show("a-1")
		if _, has := m["steering_verification"]; has || !reflect.DeepEqual(keys(m), want) {
			t.Errorf("%s: keys %v", name, keys(m))
		}
		_, err := w.recheck(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist)))
		wantRules(t, name, err, vault.CodePreconditionFailed, contract.RuleSteeringUnselected)
	}
	// the projection does not change List, the record list or the Work Log
	w.k.Env.Steering = nil
	listNil, err := List(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	renderNil, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	showNil := w.show("a-1")
	w.selectVersion("1.1.0")
	listSel, err := List(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	renderSel, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if !reflect.DeepEqual(listNil, listSel) || !bytes.Equal(renderNil, renderSel) {
		t.Fatal("a steering view changed List or the Work Log")
	}
	showSel := w.show("a-1")
	delete(showSel, "steering_verification")
	if !reflect.DeepEqual(showNil, showSel) {
		t.Fatal("a steering view changed another key of the attempt view")
	}
	if strings.Contains(string(renderSel), "Steering recheck") {
		t.Fatal("an attempt without rechecks renders a recheck block")
	}
	st, err := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
	must(t, err)
	if a := st.find("a-1"); len(a.Rechecks) != 0 || a.RecheckIssues != nil || st.RecheckIssues != nil {
		t.Fatal("a vault without recheck files loads recheck state")
	}
}

// ---- V1: the Work Log block ----

func TestRenderRecheckGolden(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	without, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	pass := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	res, err := w.recheck(pass)
	must(t, err)
	if res.ViewStale || len(res.Warnings) != 0 {
		t.Fatalf("view after the write: %+v", res)
	}
	inject := "looks fine\n## Forged heading\n---\nstatus: finalized\n```"
	res, err = w.recheck(withEvidence(w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist, "pass", "fail")), inject))
	must(t, err)
	if res.ViewStale {
		t.Fatal("view stale after the second write")
	}
	got, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if !bytes.Equal(got, readFile(t, w.root, worklogPath(testFD, sdd1))) {
		t.Fatal("the written view differs from Render")
	}
	// the block follows the unchanged rendering of the attempt
	idx := bytes.Index(got, []byte("#### Steering recheck\n"))
	if idx < 0 {
		t.Fatal("no recheck block")
	}
	tail := []byte("### Retrospective\n\nNot finalized.\n")
	if !bytes.HasSuffix(without, tail) || !bytes.Equal(got[:idx], without[:len(without)-len(tail)]) || !bytes.HasSuffix(got, tail) {
		t.Fatal("the recheck block changed the rest of the Work Log")
	}
	for _, line := range strings.Split(string(got), "\n") {
		if strings.HasPrefix(line, "## Forged") || line == "```" || line == "status: finalized" {
			t.Fatalf("evidence text forged a line: %q", line)
		}
	}
	if strings.Count(string(got), "\n## ") != 1 || strings.Count(string(got), "\n---\n") != 1 {
		t.Fatal("evidence text forged a heading or a frontmatter fence")
	}
	for _, status := range []string{contract.SteeringCurrent, contract.SteeringRecheckRequired, contract.SteeringRebindRequired} {
		if strings.Contains(string(got), status) {
			t.Fatalf("the Work Log shows a status: %s", status)
		}
	}
	// deterministic, and independent of the selection
	w.selectVersion("1.2.0")
	again, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if !bytes.Equal(got, again) {
		t.Fatal("the Work Log depends on the selection")
	}
	golden(t, "worklog_recheck.golden.md", got)
	// an invalid recheck is named, not rendered
	writeFile(t, w.root, w.attemptFile("a-1", "steering-recheck-000002.json"), "{not json")
	broken, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if !strings.Contains(string(broken), "- Recheck 2: invalid record, not rendered\n") || strings.Contains(string(broken), "Forged") {
		t.Fatal("an invalid recheck is rendered")
	}
}

// ---- A1 (records part): the inventory (G11) ----

func TestInventoryListsRechecks(t *testing.T) {
	w, rp, rr, _ := accepted(t)
	w.selectVersion("1.1.0")
	p := w.recheckFor("a-1", rp, rr, w.guideEntry("1.1.0", docChecklist))
	r1, err := w.recheck(p)
	must(t, err)
	r2, err := w.recheck(withEvidence(p, "again"))
	must(t, err)
	inv, err := InventoryOf(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if !inv.Verified || inv.ViewStale || len(inv.Attempts) != 1 || !inv.Attempts[0].Verified {
		t.Fatalf("inventory: %+v", inv)
	}
	got := map[string]string{}
	for _, f := range inv.Attempts[0].Files {
		got[f.Path] = f.SHA256
	}
	if got[r1.Path] != r1.RecordSHA256 || got[r2.Path] != r2.RecordSHA256 || len(got) != 6 {
		t.Fatalf("inventory files: %v", got)
	}
}
