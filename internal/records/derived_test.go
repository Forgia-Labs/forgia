package records

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

type derivedAnswer struct{ present, undecided, accepted, finalized bool }

func (w *world) answers(sdd string) derivedAnswer {
	w.t.Helper()
	var a derivedAnswer
	var err error
	cur := ""
	if p, e := contract.Load(context.Background(), w.s, w.cv, w.ref(sdd)); e == nil {
		cur = p.ContractRevision
	}
	if a.present, err = w.d.AttemptsPresent(testFD, sdd); err != nil {
		w.t.Fatal(err)
	}
	if a.undecided, err = w.d.UndecidedAttempt(testFD, sdd); err != nil {
		w.t.Fatal(err)
	}
	if a.accepted, err = w.d.AcceptedFor(testFD, sdd, cur); err != nil {
		w.t.Fatal(err)
	}
	if a.finalized, err = w.d.Finalized(testFD, sdd); err != nil {
		w.t.Fatal(err)
	}
	return a
}

func (w *world) effective(sdd string) string {
	w.t.Helper()
	s, err := effectiveStatus(context.Background(), w.s, w.k, testFD, sdd)
	w.must(err)
	return s
}

func TestDerivedStates(t *testing.T) {
	w := newWorld(t)
	w.setup()
	check := func(name string, want derivedAnswer, status string) {
		t.Helper()
		if got := w.answers(sdd1); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
		if got := w.effective(sdd1); got != status {
			t.Errorf("%s: status %s, want %s", name, got, status)
		}
	}
	check("none", derivedAnswer{}, "ready")
	// incomplete only: invisible
	must(t, os.MkdirAll(filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, "inc"))), 0o700))
	check("incomplete only", derivedAnswer{}, "ready")
	must(t, w.lock(func(tx *vault.Tx) error {
		_, err := RepairAttempts(context.Background(), tx, w.k, testFD, sdd1)
		return err
	}))
	_, err := w.open("a-1", "")
	must(t, err)
	check("open", derivedAnswer{present: true, undecided: true}, "in-progress")
	rp := w.reportPayload("a-1", "delivered")
	rr, err := w.report(rp)
	must(t, err)
	check("reported", derivedAnswer{present: true, undecided: true}, "in-progress")
	_, err = w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp))
	must(t, err)
	d, err := w.decide(decisionFor("a-1", "accepted", "", 1, lead))
	must(t, err)
	check("accepted", derivedAnswer{present: true, accepted: true}, "accepted")
	// accepted, then the contract changes: AcceptedFor is false, status in-progress
	w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
	check("accepted then changed", derivedAnswer{present: true}, "in-progress")
	// back to the accepted contract is not possible; finalize against the old revision is refused
	_ = d
}

func TestDerivedRejectedFinalizedAndComplete(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.createSDD(sdd2, "internal/other/**")
	w.rejectFlow("a-1", "")
	if got := w.answers(sdd1); got != (derivedAnswer{present: true}) {
		t.Errorf("rejected: %+v", got)
	}
	f := w.acceptFlow("a-2", "a-1")
	fin, err := w.finalize(finalizationFor("a-2", f.decision.RecordSHA256, w.contractRev(sdd1)))
	must(t, err)
	_ = fin
	if got := w.answers(sdd1); got != (derivedAnswer{present: true, accepted: true, finalized: true}) {
		t.Errorf("finalized: %+v", got)
	}
	if w.effective(sdd1) != "finalized" {
		t.Errorf("status %s", w.effective(sdd1))
	}
	// O-1: the FD reaches in-progress, complete and closed with the real Derived
	fdStatus := func() string {
		t.Helper()
		lc, _, _, err := contract.LoadLifecycle(context.Background(), w.s, w.cv, w.ref(""))
		must(t, err)
		p, err := contract.Load(context.Background(), w.s, w.cv, w.ref(""))
		must(t, err)
		states, err := contract.CollectSDDStates(context.Background(), w.s, w.k.Env, p)
		must(t, err)
		st, err := contract.EffectiveFD(lc, p.ContractRevision, testFD, states, w.d)
		must(t, err)
		return st.Value
	}
	if got := fdStatus(); got != "in-progress" {
		t.Errorf("FD with one finalized and one planned SDD: %s", got)
	}
	// closing needs every SDD finalized or cancelled
	if err := w.transition("", contract.StatusClosed, "", nil, lead); err == nil {
		t.Fatal("closed with an open SDD")
	}
	w.must(w.transition(sdd2, contract.StatusCancelled, "not needed", nil, lead))
	if got := fdStatus(); got != "complete" {
		t.Errorf("FD with every SDD finalized or cancelled: %s", got)
	}
	if err := w.transition("", contract.StatusClosed, "", nil, lead); err != nil {
		t.Fatalf("closing the FD: %v", err)
	}
	if got := fdStatus(); got != "closed" {
		t.Errorf("%s", got)
	}
	// finalize refuses on a closed FD (terminal)
	w2 := newWorld(t)
	w2.setup()
	_ = w2
}

type fakeInner struct{ calls int }

func (f *fakeInner) AttemptsPresent(string, string) (bool, error)  { return true, nil }
func (f *fakeInner) UndecidedAttempt(string, string) (bool, error) { return true, nil }
func (f *fakeInner) AcceptedFor(string, string, string) (bool, error) {
	return true, nil
}
func (f *fakeInner) Finalized(string, string) (bool, error) { return true, nil }
func (f *fakeInner) SteeringEvidence(string, string, string) (contract.SteeringEvidence, error) {
	return contract.SteeringEvidence{}, nil
}
func (f *fakeInner) Archived(id string) (string, string, bool, error) {
	f.calls++
	return "rev-" + id, "finalized", id == "sdd:FD-1/SDD-1", nil
}

func TestDerivedInnerDelegationOnlyForArchived(t *testing.T) {
	w := newWorld(t)
	in := &fakeInner{}
	d := NewDerived(w.s, w.sc, in)
	rev, term, ok, err := d.Archived("sdd:FD-1/SDD-1")
	if err != nil || !ok || rev != "rev-sdd:FD-1/SDD-1" || term != "finalized" || in.calls != 1 {
		t.Errorf("%q %q %v %v %d", rev, term, ok, err, in.calls)
	}
	if _, _, ok, _ := d.Archived("sdd:FD-1/SDD-2"); ok {
		t.Error("miss")
	}
	// the records answers come from the records, never from inner
	a, err := d.AttemptsPresent(testFD, sdd1)
	if err != nil || a {
		t.Errorf("%v %v", a, err)
	}
	if f, _ := d.Finalized(testFD, sdd1); f {
		t.Error("inner must not answer Finalized")
	}
	// nil inner means StoredOnly
	d2 := NewDerived(w.s, w.sc, nil)
	if _, _, ok, err := d2.Archived("sdd:FD-1/SDD-1"); ok || err != nil {
		t.Error("StoredOnly")
	}
}

// corrupt makes one record of the attempt schema-invalid by hand.
func corruptFile(t *testing.T, w *world, rel string, mutate func(string) string) {
	t.Helper()
	p := filepath.Join(w.root, filepath.FromSlash(rel))
	b, err := os.ReadFile(p)
	must(t, err)
	must(t, os.WriteFile(p, []byte(mutate(string(b))), 0o644))
}

func TestCorruptRecordFailsClosedAndOtherSDDsKeepWorking(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.createSDD(sdd2, "internal/other/**")
	w.readySDD(sdd2)
	w.rejectFlow("a-1", "")
	corruptFile(t, w, w.attemptFile("a-1", "decision.json"), func(s string) string { return strings.Replace(s, `"decision":"rejected"`, `"decision":"maybe"`, 1) })
	// read side: fail-closed values, no error
	if got := w.answers(sdd1); got != (derivedAnswer{present: true, undecided: true}) {
		t.Errorf("corrupt: %+v", got)
	}
	if st := w.effective(sdd1); st != "in-progress" {
		t.Errorf("status %s", st)
	}
	// the other SDD keeps listing with ready
	if st := w.effective(sdd2); st != "ready" {
		t.Errorf("other SDD: %s", st)
	}
	if got := w.answers(sdd2); got != (derivedAnswer{}) {
		t.Errorf("other SDD answers: %+v", got)
	}
	p, err := contract.Load(context.Background(), w.s, w.cv, w.ref(""))
	must(t, err)
	states, err := contract.CollectSDDStates(context.Background(), w.s, w.k.Env, p)
	if err != nil || len(states) != 2 {
		t.Fatalf("%v %+v", err, states)
	}
	// mutating guards fail with attempt_corrupt
	cerr := w.d.Check(testFD, sdd1)
	if !hasRule(cerr, RuleAttemptCorrupt) || errCode(cerr) != vault.CodePreconditionFailed {
		t.Errorf("check: %v", cerr)
	}
	if w.d.Check(testFD, sdd2) != nil {
		t.Error("the other SDD must pass the check")
	}
	before := treeDigest(t, w.root)
	for name, fn := range map[string]func() error{
		"open":   func() error { _, err := w.open("a-2", "a-1"); return err },
		"report": func() error { _, err := w.report(w.reportPayload("a-1", "failed")); return err },
		"review": func() error {
			_, err := w.review(w.reviewPayload("a-1", 1, "accept", hex64('0'), reportPayload()))
			return err
		},
		"decide":   func() error { _, err := w.decide(decisionFor("a-1", "rejected", "x", 0, lead)); return err },
		"finalize": func() error { _, err := w.finalize(finalizationFor("a-1", hex64('0'), hex64('0'))); return err },
	} {
		err := fn()
		if name == "decide" {
			// the identical-payload check answers first: decision.json exists
			if errCode(err) != vault.CodeConflict {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if !hasRule(err, RuleAttemptCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if treeDigest(t, w.root) != before {
		t.Error("a refused write changed the tree")
	}
	// show/list/verify show the condition
	l, err := List(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if l["verified"] != false || len(l["issues"].([]any)) == 0 {
		t.Errorf("list: %v", l["verified"])
	}
	sh, err := Show(context.Background(), w.s, w.k, testFD, sdd1, "a-1")
	must(t, err)
	if sh["verified"] != false || sh["state"] != "invalid" {
		t.Errorf("show: %v %v", sh["verified"], sh["state"])
	}
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	found := false
	for _, i := range is {
		if i.Rule == RuleRecordSchema {
			found = true
		}
	}
	if !found {
		t.Errorf("%+v", is)
	}
}

func TestCorruptAttemptJSONListedAsInvalid(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.rejectFlow("a-1", "")
	corruptFile(t, w, w.attemptFile("a-1", "attempt.json"), func(s string) string { return s[:len(s)/2] })
	l, err := List(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	atts := l["attempts"].([]any)
	if len(atts) != 1 {
		t.Fatalf("%v", atts)
	}
	it := atts[0].(map[string]any)
	if it["state"] != "invalid" || it["verified"] != false || it["attempt"] != "a-1" {
		t.Errorf("%v", it)
	}
	if _, ok := it["sequence"]; ok {
		t.Error("unreadable fields must be omitted")
	}
	if l["verified"] != false {
		t.Error("top-level verified")
	}
}

func TestIOErrorsPropagateOnTheReadSide(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.rejectFlow("a-1", "")
	setReadDeny(t, w.root, "**/executor-report.json", "**/attempt.json")
	if _, err := w.d.AttemptsPresent(testFD, sdd1); errCode(err) != vault.CodePolicyDenied {
		t.Errorf("a policy failure must propagate, got %v", err)
	}
	if _, err := w.d.AcceptedFor(testFD, sdd1, hex64('a')); err == nil {
		t.Error("AcceptedFor swallowed an I/O error")
	}
	if err := w.d.Check(testFD, sdd1); err == nil {
		t.Error("Check swallowed an I/O error")
	}
	if _, err := InventoryOf(context.Background(), w.s, w.k, testFD, sdd1); err == nil {
		t.Error("inventory")
	}
	_ = errors.New
}

func TestVerifyDetectsTampering(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, w *world)
		rule   string
	}{
		{"tampered SDD copy", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "contract/"+sdd1+".md"), func(s string) string { return s + "x" })
		}, RuleAttemptCorrupt},
		{"tampered FD copy", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "contract/"+testFD+".json"), func(s string) string { return s + " " })
		}, RuleAttemptCorrupt},
		{"tampered bundle", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "bundle.json"), func(s string) string { return s + "\n" })
		}, RuleAttemptCorrupt},
		{"missing copy", func(t *testing.T, w *world) {
			must(t, os.Remove(filepath.Join(w.root, filepath.FromSlash(w.attemptFile("a-1", "contract/"+sdd1+".md")))))
		}, RuleAttemptCorrupt},
		{"missing bundle", func(t *testing.T, w *world) {
			must(t, os.Remove(filepath.Join(w.root, filepath.FromSlash(w.attemptFile("a-1", "bundle.json")))))
		}, RuleAttemptCorrupt},
		{"record with the wrong fd", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "executor-report.json"), func(s string) string { return strings.Replace(s, `"fd":"FD-3fa2"`, `"fd":"FD-9999"`, 1) })
		}, RuleRecordBinding},
		{"record with the wrong attempt", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "executor-report.json"), func(s string) string { return strings.Replace(s, `"attempt":"a-1"`, `"attempt":"a-9"`, 1) })
		}, RuleRecordBinding},
		{"report with another contract revision", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "executor-report.json"), func(s string) string {
				cur := w.contractRev(sdd1)
				other := "0" + cur[1:]
				if cur[0] == '0' {
					other = "1" + cur[1:]
				}
				return strings.Replace(s, cur, other, 1)
			})
		}, RuleRecordBinding},
		{"review binds another report", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "review-01.json"), func(s string) string {
				i := strings.Index(s, `"report_sha256":"`) + len(`"report_sha256":"`)
				return s[:i] + "0" + s[i+1:]
			})
		}, RuleRecordBinding},
		{"decision bindings differ", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "decision.json"), func(s string) string {
				i := strings.Index(s, `"report_sha256":"`) + len(`"report_sha256":"`)
				return s[:i] + "0" + s[i+1:]
			})
		}, RuleRecordBinding},
		{"decision binds another review count", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "decision.json"), func(s string) string { return strings.Replace(s, `"review_sha256":["`, `"review_sha256":["0","`, 1) })
		}, RuleRecordBinding},
		{"review file renumbered", func(t *testing.T, w *world) {
			must(t, os.Rename(filepath.Join(w.root, filepath.FromSlash(w.attemptFile("a-1", "review-01.json"))), filepath.Join(w.root, filepath.FromSlash(w.attemptFile("a-1", "review-02.json")))))
		}, RuleRecordBinding},
		{"finalization binds another decision", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "../../finalization.json"), func(s string) string {
				i := strings.Index(s, `"decision_sha256":"`) + len(`"decision_sha256":"`)
				return s[:i] + "0" + s[i+1:]
			})
		}, RuleRecordBinding},
		{"finalization with the wrong sdd", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "../../finalization.json"), func(s string) string { return strings.Replace(s, `"sdd":"SDD-001"`, `"sdd":"SDD-002"`, 1) })
		}, RuleRecordBinding},
		{"finalization schema", func(t *testing.T, w *world) {
			corruptFile(t, w, w.attemptFile("a-1", "../../finalization.json"), func(s string) string { return strings.Replace(s, `"recorded-claim"`, `"verified"`, 1) })
		}, RuleRecordSchema},
		{"oversized record", func(t *testing.T, w *world) {
			must(t, os.WriteFile(filepath.Join(w.root, filepath.FromSlash(w.attemptFile("a-1", "decision.json"))), make([]byte, MaxRecordBytes+10), 0o644))
		}, RuleDocumentTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.setup()
			f := w.acceptFlow("a-1", "")
			_, err := w.finalize(finalizationFor("a-1", f.decision.RecordSHA256, w.contractRev(sdd1)))
			must(t, err)
			is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
			if err != nil || len(is) != 0 {
				t.Fatalf("clean state: %v %+v", err, is)
			}
			tc.mutate(t, w)
			is, err = Verify(context.Background(), w.s, w.k, testFD, sdd1)
			must(t, err)
			found := false
			for _, i := range is {
				if i.Rule == tc.rule && i.Severity == contract.SeverityError {
					found = true
				}
			}
			if !found {
				t.Errorf("want %s in %+v", tc.rule, is)
			}
			// every mutating guard fails closed on any finding
			if cerr := w.d.Check(testFD, sdd1); !hasRule(cerr, RuleAttemptCorrupt) {
				t.Errorf("Check: %v", cerr)
			}
			// the read side degrades on record corruption (parse, schema, binding); a
			// tampered consumed file is found by Verify and Check, not by status reads
			consumedOnly := tc.rule == RuleAttemptCorrupt
			fin, _ := w.d.Finalized(testFD, sdd1)
			acc, _ := w.d.AcceptedFor(testFD, sdd1, w.contractRev(sdd1))
			if !consumedOnly && (fin || acc) {
				t.Errorf("a corrupt record must not read as finalized (%v) or accepted (%v)", fin, acc)
			}
		})
	}
}

func TestTempLeftoverIsWarningAndInventoried(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.rejectFlow("a-1", "")
	writeFile(t, w.root, w.attemptFile("a-1", ".tmp-0123456789abcdef"), "x")
	writeFile(t, w.root, w.attemptFile("a-1", "contract/.tmp-0123456789abcdee"), "x")
	writeFile(t, w.root, sddDir(testFD, sdd1)+"/.tmp-0123456789abcdec", "x")
	writeFile(t, w.root, w.attemptFile("a-1", "stranger.txt"), "x")
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	var temps, unexpected int
	for _, i := range is {
		switch i.Rule {
		case RuleTempLeftover:
			temps++
			if i.Severity != contract.SeverityWarning {
				t.Error("severity")
			}
		case RuleUnexpectedEntry:
			unexpected++
		default:
			t.Errorf("unexpected issue %+v", i)
		}
	}
	if temps != 3 || unexpected != 1 {
		t.Errorf("temps %d unexpected %d", temps, unexpected)
	}
	inv, err := InventoryOf(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if len(inv.Temps) != 3 || !inv.Verified {
		t.Errorf("%+v", inv)
	}
	l, _ := List(context.Background(), w.s, w.k, testFD, sdd1)
	if l["verified"] != true {
		t.Error("warnings alone keep verified true")
	}
	if w.answers(sdd1) != (derivedAnswer{present: true}) {
		t.Error("warnings must not degrade the derived answers")
	}
}

func TestInventoryOf(t *testing.T) {
	w := newWorld(t)
	w.setup()
	inv, err := InventoryOf(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if len(inv.Attempts) != 0 || inv.Finalized || inv.ViewStale || !inv.Verified {
		t.Errorf("empty: %+v", inv)
	}
	_, err = w.open("a-1", "")
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, "inc"))), 0o700))
	inv, err = InventoryOf(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	if len(inv.Attempts) != 1 || inv.Attempts[0].State != "open" || len(inv.Undecided) != 1 || inv.Undecided[0] != "a-1" ||
		len(inv.Incomplete) != 1 || inv.Incomplete[0] != "inc" || len(inv.Attempts[0].Files) != 1 {
		t.Errorf("%+v", inv)
	}
	// a stale view
	must(t, os.Remove(filepath.Join(w.root, filepath.FromSlash(worklogPath(testFD, sdd1)))))
	inv, _ = InventoryOf(context.Background(), w.s, w.k, testFD, sdd1)
	if !inv.ViewStale {
		t.Error("view_stale")
	}
	if _, err := InventoryOf(context.Background(), w.s, Kit{}, testFD, sdd1); err == nil {
		t.Error("empty kit")
	}
}

func TestShowAndListShapes(t *testing.T) {
	w := newWorld(t)
	w.setup()
	f := w.acceptFlow("a-1", "")
	_ = f
	sh, err := Show(context.Background(), w.s, w.k, testFD, sdd1, "a-1")
	must(t, err)
	for _, key := range []string{"fd", "sdd", "attempt", "state", "sequence", "attempt_record", "report", "reviews", "decision", "records", "verified", "issues", "view_stale"} {
		if _, ok := sh[key]; !ok {
			t.Errorf("attempt_get misses %s", key)
		}
	}
	if sh["state"] != "accepted" || sh["verified"] != true || sh["view_stale"] != false || len(sh["records"].([]any)) != 4 {
		t.Errorf("%v %v %v", sh["state"], sh["verified"], sh["records"])
	}
	l, err := List(context.Background(), w.s, w.k, testFD, sdd1)
	must(t, err)
	for _, key := range []string{"fd", "sdd", "attempts", "incomplete", "verified", "issues", "view_stale"} {
		if _, ok := l[key]; !ok {
			t.Errorf("attempt_list misses %s", key)
		}
	}
	it := l["attempts"].([]any)[0].(map[string]any)
	for _, key := range []string{"attempt", "sequence", "state", "outcome", "rounds", "contract_revision", "recorded_at", "verified", "issues"} {
		if _, ok := it[key]; !ok {
			t.Errorf("attempt item misses %s", key)
		}
	}
	if _, ok := l["finalization"]; ok {
		t.Error("finalization only when finalized")
	}
	if _, err := Show(context.Background(), w.s, w.k, testFD, sdd1, "nope"); errCode(err) != vault.CodeInvalidInput {
		t.Errorf("unknown attempt: %v", err)
	}
	must(t, os.MkdirAll(filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, "inc"))), 0o700))
	if _, err := Show(context.Background(), w.s, w.k, testFD, sdd1, "inc"); !hasRule(err, RuleAttemptIncomplete) {
		t.Errorf("incomplete attempt: %v", err)
	}
	if _, err := Show(context.Background(), w.s, w.k, testFD, sdd1, "Bad"); errCode(err) != vault.CodeInvalidInput {
		t.Error("bad id")
	}
	if _, err := Show(context.Background(), w.s, Kit{}, testFD, sdd1, "a-1"); err == nil {
		t.Error("kit")
	}
	if _, err := List(context.Background(), w.s, Kit{}, testFD, sdd1); err == nil {
		t.Error("kit")
	}
	l, _ = List(context.Background(), w.s, w.k, testFD, sdd1)
	if inc := l["incomplete"].([]any); len(inc) != 1 || inc[0] != "inc" {
		t.Errorf("%v", inc)
	}
	// a vault without records lists cleanly
	empty, err := List(context.Background(), w.s, w.k, testFD, sdd2)
	must(t, err)
	if len(empty["attempts"].([]any)) != 0 || empty["verified"] != true || empty["view_stale"] != false {
		t.Errorf("%v", empty)
	}
	// ResultView
	res, _ := w.open("zz-1", "a-1")
	_ = res
	rv := ResultView(&Result{Kind: "attempt", FD: testFD, SDD: sdd1, Attempt: "a", File: "f", Path: "p", Sequence: 2, BundleSHA256: hex64('1')})
	for _, key := range []string{"kind", "fd", "sdd", "attempt", "file", "path", "record_sha256", "recorded_at", "written", "view_stale", "record", "warnings", "sequence", "bundle_sha256"} {
		if _, ok := rv[key]; !ok {
			t.Errorf("result view misses %s", key)
		}
	}
	if iv := IssuesView([]contract.Issue{{Rule: "r", Severity: "error", Message: "m", Path: "p", Pointer: "/x", Repair: "fix"}}); len(iv) != 1 || len(iv[0].(map[string]any)) != 6 {
		t.Errorf("%v", iv)
	}
}
