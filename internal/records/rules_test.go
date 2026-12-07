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

// opCase is one row of the operations table in the negative direction.
type opCase struct {
	name  string
	setup func(w *world) obj // returns the payload of the refused call
	op    string             // report, review, decide, finalize
	code  vault.ErrorCode
	rules []string
}

func (w *world) call(op string, p obj) (*Result, error) {
	switch op {
	case "report":
		return w.report(p)
	case "review":
		return w.review(p)
	case "decide":
		return w.decide(p)
	}
	return w.finalize(p)
}

// reported opens a-1 and reports delivered.
func (w *world) reported(attempt, outcome string) (obj, *Result) {
	w.t.Helper()
	if _, err := w.open(attempt, ""); err != nil {
		w.t.Fatal(err)
	}
	rp := w.reportPayload(attempt, outcome)
	res, err := w.report(rp)
	w.must(err)
	return rp, res
}

func TestOperationsNegative(t *testing.T) {
	pre := vault.CodePreconditionFailed
	cases := []opCase{
		// ---- report ----
		{"report: no attempt", func(w *world) obj { return w.reportPayload("zz", "delivered") }, "report", pre, []string{RuleAttemptMissing}},
		{"report: attempt decided (reject without report, then report)", func(w *world) obj {
			w.rejectFlow("a-1", "")
			return w.reportPayload("a-1", "delivered")
		}, "report", pre, []string{RuleAttemptDecided}},
		{"report: consumed revision mismatch", func(w *world) obj {
			_, _ = w.open("a-1", "")
			p := w.reportPayload("a-1", "delivered")
			p["contract_revision"] = hex64('0')
			return p
		}, "report", pre, []string{RuleConsumedMismatch}},
		{"report: delivered misses an acceptance id", func(w *world) obj {
			_, _ = w.open("a-1", "")
			p := w.reportPayload("a-1", "delivered")
			p["criteria"] = list(obj{"id": "AC-1", "claim": "met", "evidence": "e"})
			return p
		}, "report", pre, []string{RuleCriteriaIncomplete}},
		{"report: unknown criterion id", func(w *world) obj {
			_, _ = w.open("a-1", "")
			p := w.reportPayload("a-1", "failed")
			p["criteria"] = list(obj{"id": "AC-9", "claim": "not-met", "evidence": "e"})
			return p
		}, "report", pre, []string{RuleCriteriaIncomplete}},
		{"report: duplicate criterion id", func(w *world) obj {
			_, _ = w.open("a-1", "")
			p := w.reportPayload("a-1", "failed")
			p["criteria"] = list(obj{"id": "AC-1", "claim": "met", "evidence": "e"}, obj{"id": "AC-1", "claim": "met", "evidence": "e"})
			return p
		}, "report", pre, []string{RuleCriteriaIncomplete}},
		{"report: incomplete directory only", func(w *world) obj {
			must(t, os.MkdirAll(filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, "x-1"))), 0o700))
			return w.reportPayload("x-1", "failed")
		}, "report", pre, []string{RuleAttemptIncomplete}},
		{"report: schema violation", func(w *world) obj {
			_, _ = w.open("a-1", "")
			p := w.reportPayload("a-1", "delivered")
			p["outcome"] = "done"
			return p
		}, "report", vault.CodeInvalidInput, []string{RuleRecordSchema}},
		// ---- review ----
		{"review: no report", func(w *world) obj {
			_, _ = w.open("a-1", "")
			return w.reviewPayload("a-1", 1, "accept", hex64('d'), w.reportPayload("a-1", "delivered"))
		}, "review", pre, []string{RuleReportMissing}},
		{"review: attempt decided", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			_, err := w.decide(decisionFor("a-1", "rejected", "no", 0, lead))
			must(t, err)
			return w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
		}, "review", pre, []string{RuleAttemptDecided}},
		{"review: round gap", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			return w.reviewPayload("a-1", 2, "accept", rr.RecordSHA256, rp)
		}, "review", pre, []string{RuleRoundGap}},
		{"review: report digest binding", func(w *world) obj {
			rp, _ := w.reported("a-1", "delivered")
			return w.reviewPayload("a-1", 1, "accept", hex64('0'), rp)
		}, "review", pre, []string{RuleReviewBinding}},
		{"review: contract revision binding", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			p := w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
			p["reviewed"].(obj)["contract_revision"] = hex64('0')
			return p
		}, "review", pre, []string{RuleReviewBinding}},
		{"review: code revision binding", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			p := w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
			p["reviewed"].(obj)["code_revision"] = obj{"vcs": "git", "commit": "ffffff0", "dirty": true}
			return p
		}, "review", pre, []string{RuleReviewBinding}},
		{"review: reviewer is the executor", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			p := w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
			p["actor"] = actorMap(executor)
			return p
		}, "review", pre, []string{RuleReviewerNotIndep}},
		{"review: unknown criterion", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			p := w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
			p["criteria"] = list(obj{"id": "AC-9", "verdict": "met", "evidence": "e"})
			return p
		}, "review", pre, []string{RuleUnknownCriterion}},
		{"review: duplicate criteria", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			p := w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
			p["criteria"] = list(obj{"id": "AC-1", "verdict": "met", "evidence": "e"}, obj{"id": "AC-1", "verdict": "met", "evidence": "e"})
			return p
		}, "review", pre, []string{RuleDuplicateID}},
		{"review: round 100 is invalid input", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			return w.reviewPayload("a-1", 100, "accept", rr.RecordSHA256, rp)
		}, "review", vault.CodeInvalidInput, []string{RuleRecordSchema}},
		{"review: no attempt", func(w *world) obj {
			return w.reviewPayload("zz", 1, "accept", hex64('d'), reportPayload())
		}, "review", pre, []string{RuleAttemptMissing}},
		// ---- decide rejected ----
		{"reject: no reason", func(w *world) obj {
			_, _ = w.open("a-1", "")
			return decisionFor("a-1", "rejected", "", 0, lead)
		}, "decide", pre, []string{RuleReasonRequired}},
		{"reject: blank reason", func(w *world) obj {
			_, _ = w.open("a-1", "")
			return decisionFor("a-1", "rejected", "  \n\t", 0, lead)
		}, "decide", pre, []string{RuleReasonRequired}},
		{"reject: reviews changed", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			_, err := w.review(w.reviewPayload("a-1", 1, "changes-required", rr.RecordSHA256, rp))
			must(t, err)
			return decisionFor("a-1", "rejected", "no", 0, lead)
		}, "decide", pre, []string{RuleReviewsChanged}},
		{"decide: no attempt", func(w *world) obj { return decisionFor("zz", "rejected", "no", 0, lead) }, "decide", pre, []string{RuleAttemptMissing}},
		// ---- decide accepted ----
		{"accept: no report", func(w *world) obj {
			_, _ = w.open("a-1", "")
			return decisionFor("a-1", "accepted", "", 0, lead)
		}, "decide", pre, []string{RuleReportNotDelivered, RuleReviewNotAccept}},
		{"accept: report failed", func(w *world) obj {
			rp, rr := w.reported("a-1", "failed")
			_, err := w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp))
			must(t, err)
			return decisionFor("a-1", "accepted", "", 1, lead)
		}, "decide", pre, []string{RuleReportNotDelivered}},
		{"accept: no review", func(w *world) obj {
			w.reported("a-1", "delivered")
			return decisionFor("a-1", "accepted", "", 0, lead)
		}, "decide", pre, []string{RuleReviewNotAccept}},
		{"accept: latest review changes-required", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			_, err := w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp))
			must(t, err)
			_, err = w.review(w.reviewPayload("a-1", 2, "changes-required", rr.RecordSHA256, rp))
			must(t, err)
			return decisionFor("a-1", "accepted", "", 2, lead)
		}, "decide", pre, []string{RuleReviewNotAccept}},
		{"accept: outdated attempt", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			_, err := w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp))
			must(t, err)
			w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
			return decisionFor("a-1", "accepted", "", 1, lead)
		}, "decide", pre, []string{RuleAttemptOutdated}},
		{"accept: decider is the executor", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			_, err := w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp))
			must(t, err)
			return decisionFor("a-1", "accepted", "", 1, executor)
		}, "decide", pre, []string{RuleDeciderNotIndep}},
		{"accept: reviewed rounds mismatch", func(w *world) obj {
			rp, rr := w.reported("a-1", "delivered")
			_, err := w.review(w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp))
			must(t, err)
			return decisionFor("a-1", "accepted", "", 0, lead)
		}, "decide", pre, []string{RuleReviewsChanged}},
		{"accept: several blockers at once", func(w *world) obj {
			w.reported("a-1", "failed")
			return decisionFor("a-1", "accepted", "", 3, executor)
		}, "decide", pre, []string{RuleReportNotDelivered, RuleReviewNotAccept, RuleDeciderNotIndep, RuleReviewsChanged}},
		// ---- finalize ----
		{"finalize: no attempt", func(w *world) obj { return finalizationFor("zz", hex64('d'), hex64('a')) }, "finalize", pre, []string{RuleDecisionMissing}},
		{"finalize: no decision", func(w *world) obj {
			w.reported("a-1", "delivered")
			return finalizationFor("a-1", hex64('d'), w.contractRev(sdd1))
		}, "finalize", pre, []string{RuleDecisionMissing}},
		{"finalize: decision rejected", func(w *world) obj {
			w.rejectFlow("a-1", "")
			st, _ := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
			return finalizationFor("a-1", st.find("a-1").Decision.SHA, w.contractRev(sdd1))
		}, "finalize", pre, []string{RuleDecisionNotAccepted}},
		{"finalize: decision hash mismatch", func(w *world) obj {
			w.acceptFlow("a-1", "")
			return finalizationFor("a-1", hex64('0'), w.contractRev(sdd1))
		}, "finalize", pre, []string{RuleDecisionHashMismatch}},
		{"finalize: not the latest attempt", func(w *world) obj {
			f := w.acceptFlow("a-1", "")
			w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
			w.readySDD(sdd1)
			_, err := w.open("a-2", "a-1")
			must(t, err)
			return finalizationFor("a-1", f.decision.RecordSHA256, f.open.Record["consumed"].(map[string]any)["contract_revision"].(string))
		}, "finalize", pre, []string{RuleNotLatestAttempt}},
		{"finalize: contract changed after acceptance", func(w *world) obj {
			f := w.acceptFlow("a-1", "")
			old := w.contractRev(sdd1)
			w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
			return finalizationFor("a-1", f.decision.RecordSHA256, old)
		}, "finalize", pre, []string{RuleContractChanged}},
		{"finalize: payload names another revision", func(w *world) obj {
			f := w.acceptFlow("a-1", "")
			return finalizationFor("a-1", f.decision.RecordSHA256, hex64('0'))
		}, "finalize", pre, []string{RuleContractChanged}},
		{"finalize: pin stale after acceptance", func(w *world) obj {
			f := w.acceptFlow("a-1", "")
			writeFile(t, w.root, guidelineRel, "rule: changed\n")
			return finalizationFor("a-1", f.decision.RecordSHA256, w.contractRev(sdd1))
		}, "finalize", pre, []string{RuleSDDStale}},
		{"finalize: SDD cancelled", func(w *world) obj {
			f := w.acceptFlow("a-1", "")
			must(t, w.transition(sdd1, contract.StatusCancelled, "dropped", nil, lead))
			return finalizationFor("a-1", f.decision.RecordSHA256, w.contractRev(sdd1))
		}, "finalize", pre, []string{RuleSDDCancelled}},
		{"finalize: parent FD abandoned", func(w *world) obj {
			f := w.acceptFlow("a-1", "")
			must(t, w.transition("", contract.StatusAbandoned, "stop", nil, lead))
			return finalizationFor("a-1", f.decision.RecordSHA256, w.contractRev(sdd1))
		}, "finalize", pre, []string{RuleFDTerminal}},
		{"finalize: empty retrospective", func(w *world) obj {
			f := w.acceptFlow("a-1", "")
			p := finalizationFor("a-1", f.decision.RecordSHA256, w.contractRev(sdd1))
			p["retrospective"] = obj{"worked": " ", "didnt_work": "", "suggestions": "\n"}
			return p
		}, "finalize", pre, []string{RuleRetrospectiveEmpty}},
	}
	if len(cases) < 38 {
		t.Fatalf("%d cases", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.setup()
			p := tc.setup(w)
			before := treeDigest(t, w.root)
			_, err := w.call(tc.op, p)
			if err == nil {
				t.Fatal("call succeeded")
			}
			if errCode(err) != tc.code {
				t.Errorf("code %s, want %s: %v", errCode(err), tc.code, err)
			}
			for _, r := range tc.rules {
				if !hasRule(err, r) {
					t.Errorf("rule %s missing in %v", r, ruleIDs(err))
				}
			}
			if treeDigest(t, w.root) != before {
				t.Error("a refused call changed the tree")
			}
		})
	}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestOperationsPositive(t *testing.T) {
	w := newWorld(t)
	w.setup()
	// failed attempt: any subset of the criteria
	_, err := w.open("a-1", "")
	must(t, err)
	failed := w.reportPayload("a-1", "failed")
	failed["criteria"] = list(obj{"id": "AC-2", "claim": "not-met", "evidence": "broke"})
	failed["escalations"] = list(obj{"when": "contract unclear", "route": "designer", "status": "raised"})
	rr, err := w.report(failed)
	must(t, err)
	if !rr.Written || rr.File != "executor-report.json" || rr.Kind != "executor-report" {
		t.Fatalf("%+v", rr)
	}
	// review round 1 changes-required, round 2 accept; the reviewer may differ only by case
	p1 := w.reviewPayload("a-1", 1, "changes-required", rr.RecordSHA256, failed)
	r1, err := w.review(p1)
	must(t, err)
	p2 := w.reviewPayload("a-1", 2, "accept", rr.RecordSHA256, failed)
	p2["actor"] = actorMap(contract.Actor{Kind: "agent", Name: "Builder"}) // case differs from "builder": allowed
	r2, err := w.review(p2)
	must(t, err)
	if r1.File != "review-01.json" || r2.File != "review-02.json" {
		t.Errorf("%s %s", r1.File, r2.File)
	}
	// reject with reason and two rounds
	dres, err := w.decide(decisionFor("a-1", "rejected", "tests failing", 2, lead))
	must(t, err)
	var dd DecisionDoc
	mustUnmarshal(t, readFile(t, w.root, dres.Path), &dd)
	if dd.Bindings.ContractRevision != w.contractRev(sdd1) || dd.Bindings.ReportSHA256 != rr.RecordSHA256 || len(dd.Bindings.ReviewSHA256) != 2 ||
		dd.Bindings.ReviewSHA256[0] != r1.RecordSHA256 || dd.Bindings.CodeRevision == nil || dd.Bindings.CodeRevision.Commit != "0123abc" {
		t.Errorf("bindings %+v", dd.Bindings)
	}
	// reject without report: bindings carry no report and no code revision
	_, err = w.open("a-2", "a-1")
	must(t, err)
	d2, err := w.decide(decisionFor("a-2", "rejected", "executor crashed", 0, lead))
	must(t, err)
	dd = DecisionDoc{}
	mustUnmarshal(t, readFile(t, w.root, d2.Path), &dd)
	if dd.Bindings.ReportSHA256 != "" || dd.Bindings.CodeRevision != nil || dd.Bindings.ReviewSHA256 == nil || len(dd.Bindings.ReviewSHA256) != 0 {
		t.Errorf("bindings without report %+v", dd.Bindings)
	}
	// the third attempt is accepted and finalized
	f := w.acceptFlow("a-3", "a-2")
	fin, err := w.finalize(finalizationFor("a-3", f.decision.RecordSHA256, w.contractRev(sdd1)))
	must(t, err)
	if fin.File != "finalization.json" || !fin.Written {
		t.Errorf("%+v", fin)
	}
	if is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1); err != nil || len(is) != 0 {
		t.Errorf("verify %v %+v", err, is)
	}
}

func TestFinalizeIdempotentAndConflict(t *testing.T) {
	w := newWorld(t)
	w.setup()
	f := w.acceptFlow("a-1", "")
	p := finalizationFor("a-1", f.decision.RecordSHA256, w.contractRev(sdd1))
	first, err := w.finalize(p)
	must(t, err)
	before := treeDigest(t, w.root)
	again, err := w.finalize(p)
	must(t, err)
	if again.Written || again.RecordSHA256 != first.RecordSHA256 || again.RecordedAt != first.RecordedAt {
		t.Errorf("%+v", again)
	}
	if treeDigest(t, w.root) != before {
		t.Error("the identical retry wrote")
	}
	p["retrospective"].(obj)["worked"] = "something else"
	if _, err := w.finalize(p); errCode(err) != vault.CodeConflict {
		t.Errorf("%v", err)
	}
	// a second decision and a second report are conflicts too
	if _, err := w.decide(decisionFor("a-1", "rejected", "late", 1, lead)); errCode(err) != vault.CodeConflict {
		t.Errorf("second decision: %v", err)
	}
	rp := w.reportPayload("a-1", "failed")
	if _, err := w.report(rp); errCode(err) != vault.CodeConflict {
		t.Errorf("second report: %v", err)
	}
	// an identical decision repeats
	again2, err := w.decide(decisionFor("a-1", "accepted", "", 1, lead))
	must(t, err)
	if again2.Written {
		t.Error("identical decision rewritten")
	}
}

func TestReviewRoundsAndConflict(t *testing.T) {
	w := newWorld(t)
	w.setup()
	rp, rr := w.reported("a-1", "delivered")
	p := w.reviewPayload("a-1", 1, "changes-required", rr.RecordSHA256, rp)
	first, err := w.review(p)
	must(t, err)
	// the same round with another payload is conflict (not round_gap, not a rule)
	q := w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
	if _, err := w.review(q); errCode(err) != vault.CodeConflict || len(ruleIDs(err)) != 0 {
		t.Errorf("%v", err)
	}
	// identical repeat
	rep, err := w.review(p)
	must(t, err)
	if rep.Written || rep.RecordSHA256 != first.RecordSHA256 {
		t.Error("identical review not returned")
	}
	// round n+1 under the lock
	q["round"] = 2
	if _, err := w.review(q); err != nil {
		t.Fatal(err)
	}
	// the maximum is 99: fill to 99 would be slow; assert the schema bound only
	q["round"] = 100
	if _, err := w.review(q); errCode(err) != vault.CodeInvalidInput {
		t.Errorf("%v", err)
	}
}

func TestPayloadSecretAndPathRulesThroughOperations(t *testing.T) {
	w := newWorld(t)
	w.setup()
	_, err := w.open("a-1", "")
	must(t, err)
	before := treeDigest(t, w.root)
	p := w.reportPayload("a-1", "delivered")
	p["tests"] = list(obj{"id": "T-1", "command": "go test", "result": "pass", "evidence": "log " + tokenSK})
	_, err = w.report(p)
	if errCode(err) != vault.CodePolicyDenied || strings.Contains(err.Error(), tokenSK) || !hasRule(err, RuleSecretDetected) {
		t.Errorf("%v", err)
	}
	p = w.reportPayload("a-1", "delivered")
	p["changes"] = list(obj{"path": "../x", "change": "added"})
	if _, err = w.report(p); errCode(err) != vault.CodeInvalidInput || !hasRule(err, RulePathInvalid) {
		t.Errorf("path: %v", err)
	}
	p = w.reportPayload("a-1", "delivered")
	p["artifacts"] = list(obj{"uri": "http://example.org/x", "sha256": hex64('1'), "description": "d"})
	if _, err = w.report(p); !hasRule(err, RuleURIScheme) {
		t.Errorf("uri: %v", err)
	}
	setReadDeny(t, w.root, "secrets/**")
	before = treeDigest(t, w.root)
	p = w.reportPayload("a-1", "delivered")
	p["changes"] = list(obj{"path": "secrets/x", "change": "added"})
	if _, err = w.report(p); errCode(err) != vault.CodePolicyDenied {
		t.Errorf("denied path: %v", err)
	}
	writeFile(t, w.root, "out/log.txt", "x\n")
	p = w.reportPayload("a-1", "delivered")
	p["artifacts"] = list(obj{"path": "out/log.txt", "sha256": hex64('1'), "description": "d"})
	before = treeDigest(t, w.root)
	if _, err = w.report(p); !hasRule(err, RuleArtifactDigest) {
		t.Errorf("digest: %v", err)
	}
	if treeDigest(t, w.root) != before {
		t.Error("tree changed")
	}
	p["artifacts"].([]any)[0].(obj)["sha256"] = vault.Revision([]byte("x\n"))
	if _, err = w.report(p); err != nil {
		t.Errorf("good artifact: %v", err)
	}
}
