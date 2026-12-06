package records

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func TestOperationsRefuseAnEmptyKitAndBadInput(t *testing.T) {
	w := newWorld(t)
	w.setup()
	ctx := context.Background()
	must(t, w.lock(func(tx *vault.Tx) error {
		for name, err := range map[string]error{
			"report": func() error { _, e := Report(ctx, tx, Kit{}, PayloadRequest{}); return e }(),
			"repair": func() error { _, e := RepairAttempts(ctx, tx, Kit{}, testFD, sdd1); return e }(),
			"verify": func() error { _, e := Verify(ctx, w.s, Kit{}, testFD, sdd1); return e }(),
			"bad fd": func() error { _, e := Report(ctx, tx, w.k, PayloadRequest{FD: "x", SDD: sdd1}); return e }(),
			"zero now": func() error {
				_, e := Report(ctx, tx, w.k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: mustMarshal(t, reportPayload())})
				return e
			}(),
			"bad json": func() error {
				_, e := Review(ctx, tx, w.k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: []byte("{"), Now: w.now()})
				return e
			}(),
		} {
			if errCode(err) != vault.CodeInvalidInput {
				t.Errorf("%s: %v", name, err)
			}
		}
		return nil
	}))
}

func TestStoredRecordProblemsAreReportedNotGuessed(t *testing.T) {
	w := newWorld(t)
	w.setup()
	rp, _ := w.reported("a-1", "delivered")
	rel := w.attemptFile("a-1", "executor-report.json")
	good := readFile(t, w.root, rel)
	for name, content := range map[string]string{
		"unparsable": "{not json",
		"too large":  strings.Repeat(" ", MaxRecordBytes+10),
	} {
		writeFile(t, w.root, rel, content)
		_, err := w.report(rp)
		if errCode(err) != vault.CodePreconditionFailed || len(ruleIDs(err)) == 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a stored record that names another sdd is not an identical answer
	writeFile(t, w.root, rel, strings.Replace(string(good), `"sdd":"SDD-001"`, `"sdd":"SDD-002"`, 1))
	if _, err := w.report(rp); errCode(err) != vault.CodeConflict {
		t.Errorf("wrong sdd: %v", err)
	}
	writeFile(t, w.root, rel, strings.Replace(string(good), `"fd":"FD-3fa2"`, `"fd":"FD-9"`, 1))
	if _, err := w.report(rp); errCode(err) != vault.CodeConflict {
		t.Errorf("wrong fd: %v", err)
	}
	// a read denied by policy is an error, never a guess
	writeFile(t, w.root, rel, string(good))
	setReadDeny(t, w.root, "**/executor-report.json")
	if _, err := w.report(rp); errCode(err) != vault.CodePolicyDenied {
		t.Errorf("denied: %v", err)
	}
}

func TestOpenCompletionRefusesADifferentFileInTheIncompleteDirectory(t *testing.T) {
	w := newWorld(t)
	w.setup()
	rev := w.contractRev(sdd1)
	_, err := w.openHooked(&faultPlan{failAt: 5}, "a-1", "", rev)
	if !isCrash(err) {
		t.Fatal(err)
	}
	// a copy written by a crashed open is replaced by different bytes
	writeFile(t, w.root, w.attemptFile("a-1", "contract/"+sdd1+".json"), "different")
	before := treeDigest(t, w.root)
	_, err = w.open("a-1", "")
	if errCode(err) != vault.CodeConflict {
		t.Fatalf("%v", err)
	}
	if treeDigest(t, w.root) != before {
		t.Error("tree changed")
	}
	// repair removes the incomplete directory and frees the id
	w.repair()
	if _, err := w.open("a-1", ""); err != nil {
		t.Errorf("after repair: %v", err)
	}
}

func isCrash(err error) bool { return err != nil && strings.Contains(err.Error(), "injected crash") }

func TestDuplicateSequenceAndStructureProblemsAreFindings(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.rejectFlow("a-1", "")
	w.rejectFlow("a-2", "a-1")
	corruptFile(t, w, w.attemptFile("a-2", "attempt.json"), func(s string) string { return strings.Replace(s, `"sequence":2`, `"sequence":1`, 1) })
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	found := false
	for _, i := range is {
		if i.Rule == RuleRecordBinding && strings.Contains(i.Message, "sequence") {
			found = true
		}
	}
	if !found {
		t.Errorf("%+v", is)
	}
	// attempts is a file, not a directory
	w2 := newWorld(t)
	w2.setup()
	writeFile(t, w2.root, attemptsDir(testFD, sdd1), "x")
	is, err = Verify(context.Background(), w2.s, w2.k, testFD, sdd1)
	must(t, err)
	if len(is) != 1 || is[0].Rule != RuleAttemptCorrupt {
		t.Errorf("%+v", is)
	}
	// unexpected entries of attempts/ are warnings
	w3 := newWorld(t)
	w3.setup()
	w3.rejectFlow("a-1", "")
	writeFile(t, w3.root, attemptsDir(testFD, sdd1)+"/note.txt", "x")
	must(t, os.MkdirAll(filepath.Join(w3.root, filepath.FromSlash(attemptsDir(testFD, sdd1)), "Bad_Dir"), 0o700))
	is, _ = Verify(context.Background(), w3.s, w3.k, testFD, sdd1)
	n := 0
	for _, i := range is {
		if i.Rule == RuleUnexpectedEntry && i.Severity == contract.SeverityWarning {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%+v", is)
	}
}

func TestChainFindings(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.acceptFlow("a-1", "")
	// decision without a report binding although a report exists, code revision, rounds
	corruptFile(t, w, w.attemptFile("a-1", "decision.json"), func(s string) string {
		s = strings.Replace(s, `"reviewed_rounds":1`, `"reviewed_rounds":0`, 1)
		return strings.Replace(s, `"code_revision":{"commit":"0123abc","dirty":false,"vcs":"git"}`, `"code_revision":{"commit":"0123abd","dirty":false,"vcs":"git"}`, 1)
	})
	is, _ := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	var ptrs []string
	for _, i := range is {
		ptrs = append(ptrs, i.Pointer)
	}
	joined := strings.Join(ptrs, " ")
	if !strings.Contains(joined, "/payload/reviewed_rounds") || !strings.Contains(joined, "/bindings/code_revision") {
		t.Errorf("%v", ptrs)
	}
	// a decision that binds a report that does not exist, and a review without a report
	w2 := newWorld(t)
	w2.setup()
	w2.rejectFlow("a-1", "")
	corruptFile(t, w2, w2.attemptFile("a-1", "decision.json"), func(s string) string {
		return strings.Replace(s, `"review_sha256":[]`, `"review_sha256":[],"report_sha256":"`+hex64('1')+`","code_revision":{"commit":"","dirty":false,"vcs":"none"}`, 1)
	})
	is, _ = Verify(context.Background(), w2.s, w2.k, testFD, sdd1)
	if len(is) < 2 {
		t.Errorf("%+v", is)
	}
	w3 := newWorld(t)
	w3.setup()
	_, err := w3.open("a-1", "")
	must(t, err)
	src := w3.reviewPayload("a-1", 1, "accept", hex64('d'), reportPayload())
	writeFile(t, w3.root, w3.attemptFile("a-1", "review-01.json"), string(mustMarshal(t, validRecordFor(src))))
	is, _ = Verify(context.Background(), w3.s, w3.k, testFD, sdd1)
	found := false
	for _, i := range is {
		if strings.Contains(i.Message, "without a report") {
			found = true
		}
	}
	if !found {
		t.Errorf("%+v", is)
	}
}

func validRecordFor(payload obj) obj {
	r := validRecord(KindReview)
	r["payload"] = payload
	return r
}

func TestStateDerivedAndErrors(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.rejectFlow("a-1", "")
	st, err := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
	must(t, err)
	d := stateDerived{st: st, inner: contract.StoredOnly{}}
	if u, _ := d.UndecidedAttempt(testFD, sdd1); u {
		t.Error("decided attempt")
	}
	if p, _ := d.AttemptsPresent(testFD, sdd1); !p {
		t.Error("present")
	}
	if _, _, ok, _ := d.Archived("x"); ok {
		t.Error("archived")
	}
	st.Issues = append(st.Issues, issue("x", "", "", "m", ""))
	if u, _ := d.UndecidedAttempt(testFD, sdd1); !u {
		t.Error("a corrupt state is undecided")
	}
	// I/O and policy errors of the read side propagate
	setReadDeny(t, w.root, "**/finalization.json", "**/decision.json")
	if _, err := w.d.UndecidedAttempt(testFD, sdd1); errCode(err) != vault.CodePolicyDenied {
		t.Errorf("%v", err)
	}
	if _, err := w.d.Finalized(testFD, sdd1); errCode(err) != vault.CodePolicyDenied {
		t.Errorf("%v", err)
	}
	if _, err := effectiveStatus(context.Background(), w.s, w.k, testFD, sdd1); err == nil {
		t.Error("effective status swallowed an error")
	}
	if _, err := Render(context.Background(), w.s, w.k, testFD, sdd1); err == nil {
		t.Error("render swallowed an error")
	}
	if _, err := List(context.Background(), w.s, w.k, testFD, sdd1); err == nil {
		t.Error("list swallowed an error")
	}
	if _, err := Show(context.Background(), w.s, w.k, testFD, sdd1, "a-1"); err == nil {
		t.Error("show swallowed an error")
	}
	must(t, w.lock(func(tx *vault.Tx) error {
		if _, err := RepairAttempts(context.Background(), tx, w.k, testFD, sdd1); err == nil {
			t.Error("repair swallowed an error")
		}
		if _, err := RenderWrite(context.Background(), tx, w.k, testFD, sdd1); err == nil {
			t.Error("render write swallowed an error")
		}
		return nil
	}))
	// the sort helper orders by rule, path, pointer and message
	is := []contract.Issue{{Rule: "b", Path: "1"}, {Rule: "a", Path: "2"}, {Rule: "a", Path: "1", Pointer: "/z"}, {Rule: "a", Path: "1", Pointer: "/a"}, {Rule: "a", Path: "1", Pointer: "/a", Message: "m"}}
	sortIssues(is)
	if is[0].Path != "1" || is[0].Pointer != "/a" || is[len(is)-1].Rule != "b" {
		t.Errorf("%+v", is)
	}
	var pe *contract.PreconditionError
	if asPrecondition(vault.Errorf(vault.CodeConflict, "x"), &pe) {
		t.Error("a vault error is not a precondition error")
	}
	if !asPrecondition(&IssueError{Code: vault.CodeConflict}, &pe) && pe != nil {
		t.Error("issue error")
	}
	ie := &IssueError{Code: vault.CodeConflict}
	if ie.Error() != "conflict" || errCode(ie) != vault.CodeConflict {
		t.Errorf("%v", ie)
	}
}
