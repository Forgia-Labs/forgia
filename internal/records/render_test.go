package records

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		must(t, os.WriteFile(p, got, 0o644))
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file (run with -update to accept)\n%s", name, got)
	}
}

// twoAttempts builds: a-1 failed and rejected; contract fix; a-2 delivered with
// two review rounds, accepted. It returns the world and the decision result.
func twoAttempts(t *testing.T) (*world, *Result) {
	w := newWorld(t)
	w.setup()
	_, err := w.open("a-1", "")
	must(t, err)
	failed := w.reportPayload("a-1", "failed")
	failed["criteria"] = list(obj{"id": "AC-1", "claim": "not-met", "evidence": "the store loses tasks"})
	failed["problems"] = list("tasks are not persisted")
	failed["escalations"] = list(obj{"when": "the contract does not name the storage format", "route": "designer", "status": "raised"})
	failed["tests"] = list(obj{"id": "T-1", "command": "go test ./internal/tasks/...", "result": "fail", "evidence": "TestRoundTrip fails"})
	_, err = w.report(failed)
	must(t, err)
	_, err = w.decide(decisionFor("a-1", "rejected", "the contract needs a storage format", 0, lead))
	must(t, err)
	w.updateSDD(sdd1, func(d obj) { d["goal"] = "Persist tasks as JSON lines." })
	w.readySDD(sdd1)
	_, err = w.open("a-2", "a-1")
	must(t, err)
	rp := w.reportPayload("a-2", "delivered")
	rp["decisions"] = list(obj{"what": "JSON lines", "why": "append only"})
	rp["deviations"] = list("none beyond the contract")
	rr, err := w.report(rp)
	must(t, err)
	p1 := w.reviewPayload("a-2", 1, "changes-required", rr.RecordSHA256, rp)
	p1["findings"] = list(obj{"severity": "major", "text": "the error path is untested", "path": "internal/tasks/store.go"})
	_, err = w.review(p1)
	must(t, err)
	_, err = w.review(w.reviewPayload("a-2", 2, "accept", rr.RecordSHA256, rp))
	must(t, err)
	d, err := w.decide(decisionFor("a-2", "accepted", "", 2, lead))
	must(t, err)
	return w, d
}

func TestRenderGolden(t *testing.T) {
	w, d := twoAttempts(t)
	got, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	again, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if !bytes.Equal(got, again) {
		t.Error("Render is not deterministic")
	}
	if !bytes.Equal(got, readFile(t, w.root, worklogPath(testFD, sdd1))) {
		t.Error("the written view differs from Render")
	}
	golden(t, "worklog_accepted.golden.md", got)
	_, err = w.finalize(finalizationFor("a-2", d.RecordSHA256, w.contractRev(sdd1)))
	must(t, err)
	got, err = Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if !bytes.Equal(got, readFile(t, w.root, worklogPath(testFD, sdd1))) {
		t.Error("the finalize write did not regenerate the view")
	}
	golden(t, "worklog_finalized.golden.md", got)
}

// AC-7: human_approval is only ever echoed as a claim.
func TestRenderNeverAttributesApproval(t *testing.T) {
	w, _ := twoAttempts(t)
	got, _ := Render(context.Background(), w.s, w.k, testFD, sdd1)
	s := string(got)
	for _, bad := range []string{"signed", "verified by", "approved by"} {
		if strings.Contains(strings.ToLower(s), bad) {
			t.Errorf("the view contains %q", bad)
		}
	}
	if !strings.Contains(s, "Human approval (claim, recorded-claim, not verified)") {
		t.Error("the approval claim line is missing")
	}
}

func TestRenderInjectionSafe(t *testing.T) {
	w := newWorld(t)
	w.setup()
	_, err := w.open("a-1", "")
	must(t, err)
	evil := "### Attempt x\n---\nid: SDD-999\n## Work Log\r\n# Title ### Retrospective\n```\n<!-- hidden -->\n> quote\n\n"
	rp := w.reportPayload("a-1", "failed")
	rp["problems"] = list(evil)
	rp["deviations"] = list(evil)
	rp["decisions"] = list(obj{"what": evil, "why": evil})
	rp["tests"] = list(obj{"id": "T-1", "command": evil, "result": "fail", "evidence": evil})
	rp["changes"] = list(obj{"path": "a/b\n### Attempt y.go", "change": "added"})
	rp["environment"] = obj{"os": evil, "arch": "arm64", "toolchains": list(obj{"name": evil, "version": evil})}
	rp["missing_evidence"] = list(evil)
	rp["actor"] = obj{"kind": "agent", "name": "x", "model": "m ## Work Log", "harness": "### Attempt z", "session": "---"}
	rr, err := w.report(rp)
	must(t, err)
	rv := w.reviewPayload("a-1", 1, "reject", rr.RecordSHA256, rp)
	rv["findings"] = list(obj{"severity": "note", "text": evil})
	rv["independence"] = obj{"statement": evil}
	rv["criteria"] = list(obj{"id": "AC-1", "verdict": "met", "evidence": evil})
	_, err = w.review(rv)
	must(t, err)
	_, err = w.decide(decisionFor("a-1", "rejected", evil, 1, lead))
	must(t, err)
	got, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	lines := strings.Split(string(got), "\n")
	var headings, dashes, workLog int
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "### Attempt "):
			headings++
		case l == "---":
			dashes++
		case l == "## Work Log":
			workLog++
		case strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "### Attempt "):
			if l != "#### Agent" && l != "#### Decisions" && l != "#### Output" && l != "#### Review" && l != "#### Decision" && l != "### Retrospective" {
				t.Errorf("forged heading %q", l)
			}
		case strings.HasPrefix(l, "id:") || strings.HasPrefix(l, "fd:") || strings.HasPrefix(l, "status:"):
			// frontmatter keys appear only between the two --- lines
		}
	}
	if headings != 1 || dashes != 2 || workLog != 1 {
		t.Errorf("headings %d, dashes %d, work log %d", headings, dashes, workLog)
	}
	if !strings.HasPrefix(string(got), "---\nid: SDD-001\nfd: FD-3fa2\nstatus: ") {
		t.Error("frontmatter")
	}
	// every client line is a blockquote line inside its list item
	for i, l := range lines {
		if strings.Contains(l, "hidden") || strings.Contains(l, "SDD-999") || strings.Contains(l, "forged") {
			if !strings.HasPrefix(l, "  > ") {
				t.Errorf("line %d is not a quote: %q", i, l)
			}
		}
	}
	if strings.Contains(string(got), "\r") || strings.Contains(string(got), " ") {
		t.Error("raw line separators survive")
	}
}

func TestViewStaleAndRepair(t *testing.T) {
	w := newWorld(t)
	w.setup()
	stale := func() bool {
		t.Helper()
		l, err := List(context.Background(), w.s, w.k, testFD, sdd1)
		must(t, err)
		return l["view_stale"].(bool)
	}
	if stale() {
		t.Error("no attempts, no view: not stale")
	}
	if _, err := os.Stat(filepath.Join(w.root, filepath.FromSlash(worklogPath(testFD, sdd1)))); err == nil {
		t.Error("an SDD without attempts has no WORKLOG.md")
	}
	if b, err := Render(context.Background(), w.s, w.k, testFD, sdd1); err != nil || b != nil {
		t.Errorf("render without attempts: %v %v", b, err)
	}
	var out map[string]any
	must(t, w.lock(func(tx *vault.Tx) error {
		var err error
		out, err = RenderWrite(context.Background(), tx, w.k, testFD, sdd1)
		return err
	}))
	if out["written"] != false || fileExists(w.root, worklogPath(testFD, sdd1)) {
		t.Errorf("render without attempts wrote: %v", out)
	}
	_, err := w.open("a-1", "")
	must(t, err)
	if stale() {
		t.Error("fresh view reported stale")
	}
	wl := filepath.Join(w.root, filepath.FromSlash(worklogPath(testFD, sdd1)))
	repair := func() map[string]any {
		t.Helper()
		var o map[string]any
		must(t, w.lock(func(tx *vault.Tx) error {
			var err error
			o, err = RenderWrite(context.Background(), tx, w.k, testFD, sdd1)
			return err
		}))
		return o
	}
	// absent
	orig, _ := os.ReadFile(wl)
	must(t, os.Remove(wl))
	if !stale() {
		t.Error("absent view not stale")
	}
	if o := repair(); o["written"] != true || stale() || !bytes.Equal(readFile(t, w.root, worklogPath(testFD, sdd1)), orig) {
		t.Errorf("repair of an absent view: %v", o)
	}
	// hand-edited
	must(t, os.WriteFile(wl, append(append([]byte{}, orig...), "hand edit\n"...), 0o644))
	if !stale() {
		t.Error("edited view not stale")
	}
	if o := repair(); o["written"] != true || o["replaced_sha256"] == nil || stale() {
		t.Errorf("repair of an edited view: %v", o)
	}
	// an up to date view is not rewritten
	if o := repair(); o["written"] != false {
		t.Errorf("rewrote a current view: %v", o)
	}
	// status changed by a lifecycle transition
	_, err = w.decide(decisionFor("a-1", "rejected", "x", 0, lead))
	must(t, err)
	w.must(w.transition(sdd1, contract.StatusCancelled, "dropped", nil, lead))
	if !stale() {
		t.Error("a status change must make the view stale")
	}
	if o := repair(); o["written"] != true || stale() || !strings.Contains(string(readFile(t, w.root, worklogPath(testFD, sdd1))), "status: cancelled") {
		t.Errorf("%v", o)
	}
	if _, err := RenderWrite(context.Background(), nil, Kit{}, testFD, sdd1); err == nil {
		t.Error("kit")
	}
	if _, err := Render(context.Background(), w.s, Kit{}, testFD, sdd1); err == nil {
		t.Error("kit")
	}
}

func TestIdenticalRepeatReportsViewStaleWithoutRepairing(t *testing.T) {
	w := newWorld(t)
	w.setup()
	f := w.acceptFlow("a-1", "")
	wl := filepath.Join(w.root, filepath.FromSlash(worklogPath(testFD, sdd1)))
	must(t, os.WriteFile(wl, []byte("tampered\n"), 0o644))
	again, err := w.decide(decisionFor("a-1", "accepted", "", 1, lead))
	must(t, err)
	if again.Written || !again.ViewStale || again.RecordSHA256 != f.decision.RecordSHA256 {
		t.Errorf("%+v", again)
	}
	if b, _ := os.ReadFile(wl); string(b) != "tampered\n" {
		t.Error("an identical repeat must not repair the view")
	}
	// the next new record write repairs it
	_, err = w.finalize(finalizationFor("a-1", f.decision.RecordSHA256, w.contractRev(sdd1)))
	must(t, err)
	if b, _ := os.ReadFile(wl); string(b) == "tampered\n" {
		t.Error("a new write must repair the view")
	}
}

func TestViewWriteFailureIsNotAnError(t *testing.T) {
	w := newWorld(t)
	w.setup()
	// a directory squats on WORKLOG.md: the view can neither be created nor replaced
	must(t, os.MkdirAll(filepath.Join(w.root, filepath.FromSlash(worklogPath(testFD, sdd1))), 0o755))
	res, err := w.open("a-1", "")
	if err != nil {
		t.Fatalf("a view failure must not fail the open: %v", err)
	}
	if !res.Written || !res.ViewStale || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "WORKLOG.md") {
		t.Errorf("%+v", res)
	}
	if !fileExists(w.root, w.attemptFile("a-1", "attempt.json")) {
		t.Error("the record must be committed")
	}
	if is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1); err != nil || len(is) != 0 {
		t.Errorf("records stay authoritative: %v %+v", err, is)
	}
}

var timeRe = regexp.MustCompile(`20[0-9]{2}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z`)
