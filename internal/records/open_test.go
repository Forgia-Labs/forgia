package records

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func TestOpenWritesCommittedAttemptAndConsumedBytes(t *testing.T) {
	w := newWorld(t)
	w.setup()
	sp, _ := contract.Load(context.Background(), w.s, w.cv, w.ref(sdd1))
	fp, _ := contract.Load(context.Background(), w.s, w.cv, w.ref(""))
	want, err := contract.Bundle(context.Background(), w.s, w.k.Env, testFD, sdd1)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.open("a-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Written || res.Sequence != 1 || res.Kind != "attempt" || res.Attempt != "a-1" || res.ViewStale {
		t.Fatalf("%+v", res)
	}
	dir := attemptDir(testFD, sdd1, "a-1")
	for name, b := range map[string][]byte{
		"contract/" + sdd1 + ".json": sp.JSON, "contract/" + sdd1 + ".md": sp.Markdown,
		"contract/" + testFD + ".json": fp.JSON, "contract/" + testFD + ".md": fp.Markdown, "bundle.json": want,
	} {
		if got := readFile(t, w.root, dir+"/"+name); !bytes.Equal(got, b) {
			t.Errorf("%s differs from the consumed bytes", name)
		}
	}
	raw := readFile(t, w.root, dir+"/attempt.json")
	c, _ := contract.Canonical(raw)
	if string(c)+"\n" != string(raw) {
		t.Error("attempt.json is not Canonical+newline")
	}
	if is := w.sc.ValidateRecord(KindAttempt, raw); len(is) != 0 {
		t.Fatalf("%+v", is)
	}
	var doc AttemptDoc
	mustUnmarshal(t, raw, &doc)
	if doc.Sequence != 1 || doc.Consumed.ContractRevision != sp.ContractRevision || doc.Consumed.FDContractRevision != fp.ContractRevision ||
		doc.Consumed.BundleSHA256 != contract.BundleSHA256(want) || res.BundleSHA256 != doc.Consumed.BundleSHA256 {
		t.Errorf("consumed: %+v", doc.Consumed)
	}
	if len(doc.Consumed.Files) != 5 || doc.Consumed.Files[0].Path != "bundle.json" {
		t.Errorf("files: %+v", doc.Consumed.Files)
	}
	if doc.Attestation != "recorded-claim" || !strings.HasPrefix(doc.RecordedAt, "2026-12-05T10:") || doc.Payload.Supersedes != "" {
		t.Errorf("%+v", doc)
	}
	if res.RecordSHA256 != vault.Revision(raw) || res.Record["schema"] != "forgia.attempt/v1" {
		t.Errorf("result record: %v", res.RecordSHA256)
	}
	if !fileExists(w.root, worklogPath(testFD, sdd1)) {
		t.Error("WORKLOG.md missing")
	}
	if is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1); err != nil || len(is) != 0 {
		t.Errorf("verify: %v %+v", err, is)
	}
}

func mustUnmarshal(t testing.TB, b []byte, v any) {
	t.Helper()
	if err := jsonUnmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSequenceAssignment(t *testing.T) {
	w := newWorld(t)
	w.setup()
	prev := ""
	for i, id := range []string{"a-1", "b-2", "c-3"} {
		res, err := w.open(id, prev)
		if err != nil {
			t.Fatal(err)
		}
		if res.Sequence != i+1 {
			t.Errorf("%s: sequence %d", id, res.Sequence)
		}
		_, err = w.decide(decisionFor(id, "rejected", "no good", 0, lead))
		if err != nil {
			t.Fatal(err)
		}
		prev = id
	}
}

type openCase struct {
	name  string
	setup func(w *world)
	req   func(w *world) (rev, bundle, supersedes, attempt string)
	code  vault.ErrorCode
	rules []string // every rule that must be listed
}

func TestOpenGuards(t *testing.T) {
	cur := func(w *world) string { return w.contractRev(sdd1) }
	std := func(attempt, supersedes string) func(w *world) (string, string, string, string) {
		return func(w *world) (string, string, string, string) { return cur(w), "", supersedes, attempt }
	}
	rejectA1 := func(w *world) { w.rejectFlow("a-1", "") }
	cases := []openCase{
		{"contract revision stale alone is a conflict", func(w *world) {},
			func(w *world) (string, string, string, string) { return hex64('0'), "", "", "a-1" },
			vault.CodeConflict, []string{RuleContractRevisionStale}},
		{"bundle sha stale alone is a conflict", func(w *world) {},
			func(w *world) (string, string, string, string) { return cur(w), hex64('1'), "", "a-1" },
			vault.CodeConflict, []string{RuleBundleMismatch}},
		{"both conflict-class blockers are a conflict", func(w *world) {},
			func(w *world) (string, string, string, string) { return hex64('0'), hex64('1'), "", "a-1" },
			vault.CodeConflict, []string{RuleContractRevisionStale, RuleBundleMismatch}},
		{"undecided attempt", func(w *world) { _, _ = w.open("a-1", "") }, std("a-2", "a-1"), vault.CodePreconditionFailed, []string{RuleAttemptUndecided}},
		{"supersedes required", rejectA1, std("a-2", ""), vault.CodePreconditionFailed, []string{RuleSupersedesRequired}},
		{"supersedes mismatch", rejectA1, std("a-2", "zzz"), vault.CodePreconditionFailed, []string{RuleSupersedesMismatch}},
		{"first attempt supersedes nothing", func(w *world) {}, std("a-1", "a-0"), vault.CodePreconditionFailed, []string{RuleSupersedesMismatch}},
		{"already accepted", func(w *world) { w.acceptFlow("a-1", "") }, std("a-2", "a-1"), vault.CodePreconditionFailed, []string{RuleAlreadyAccepted}},
		{"max attempts", func(w *world) {
			w.updateSDD(sdd1, func(d obj) { d["limits"] = obj{"max_attempts": 1} })
			w.readySDD(sdd1)
			w.rejectFlow("a-1", "")
		}, std("a-2", "a-1"), vault.CodePreconditionFailed, []string{RuleMaxAttempts}},
		{"derived in-progress does not satisfy ready", func(w *world) {
			w.rejectFlow("a-1", "")
			w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
		}, std("a-2", "a-1"), vault.CodePreconditionFailed, []string{"approval_stale"}},
		{"derived accepted does not satisfy ready", func(w *world) {
			w.acceptFlow("a-1", "")
			w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
		}, std("a-2", "a-1"), vault.CodePreconditionFailed, []string{"approval_stale"}},
		{"stored planned", func(w *world) { w.must(w.transition(sdd1, contract.StatusPlanned, "", nil, planner)) },
			std("a-1", ""), vault.CodePreconditionFailed, []string{"sdd_not_ready"}},
		{"FD edit after ready", func(w *world) {
			w.updateFD(func(d obj) { d["goal"] = "Changed FD goal." })
		}, std("a-1", ""), vault.CodePreconditionFailed, []string{"fd_approval_stale"}},
		{"stale pin", func(w *world) { writeFile(t, w.root, guidelineRel, "rule: changed\n") }, std("a-1", ""), vault.CodePreconditionFailed, []string{"pin_stale"}},
		{"unresolved dependency", func(w *world) {
			w.createSDD(sdd2, "internal/other/**")
			w.updateSDD(sdd1, func(d obj) { d["dependencies"] = list(obj{"sdd": sdd2, "requires": "finalized"}) })
			w.readySDD(sdd1)
			if err := os.RemoveAll(filepath.Join(w.root, ".forgia", "fd", testFD, "sdd", sdd2)); err != nil {
				t.Fatal(err)
			}
		}, std("a-1", ""), vault.CodePreconditionFailed, []string{"dependency_unresolved"}},
		{"cancelled SDD is not dispatchable", func(w *world) {
			w.must(w.transition(sdd1, contract.StatusCancelled, "dropped", nil, planner))
		}, std("a-1", ""), vault.CodePreconditionFailed, []string{"not_dispatchable"}},
		{"finalized SDD is not dispatchable", func(w *world) {
			f := w.acceptFlow("a-1", "")
			if _, err := w.finalize(finalizationFor("a-1", f.decision.RecordSHA256, cur(w))); err != nil {
				t.Fatal(err)
			}
		}, std("a-2", "a-1"), vault.CodePreconditionFailed, []string{"not_dispatchable", RuleAlreadyAccepted}},
		{"parent FD not approved", func(w *world) {
			w.must(w.transition("", contract.StatusAbandoned, "stop", nil, lead))
		}, std("a-1", ""), vault.CodePreconditionFailed, []string{"fd_not_approved"}},
		{"another incomplete directory", func(w *world) {
			if err := os.MkdirAll(filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, "stray"))), 0o700); err != nil {
				t.Fatal(err)
			}
		}, std("a-1", ""), vault.CodePreconditionFailed, []string{RuleAttemptIncomplete}},
		{"own incomplete directory with an unknown file", func(w *world) {
			d := filepath.Join(w.root, filepath.FromSlash(attemptDir(testFD, sdd1, "a-1")))
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, "executor-report.json"), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, std("a-1", ""), vault.CodePreconditionFailed, []string{RuleAttemptIncomplete}},
		{"all blockers together", func(w *world) { _, _ = w.open("a-1", "") },
			func(w *world) (string, string, string, string) { return hex64('0'), hex64('1'), "", "a-2" },
			vault.CodePreconditionFailed, []string{RuleAttemptUndecided, RuleBundleMismatch, RuleContractRevisionStale, RuleSupersedesRequired}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.setup()
			tc.setup(w)
			rev, bundle, sup, id := tc.req(w)
			before := treeDigest(t, w.root)
			_, err := w.openAs(id, sup, rev, bundle, executor)
			if err == nil {
				t.Fatal("open succeeded")
			}
			if errCode(err) != tc.code {
				t.Errorf("code %s, want %s: %v", errCode(err), tc.code, err)
			}
			for _, r := range tc.rules {
				if !hasRule(err, r) {
					t.Errorf("rule %s missing in %v", r, ruleIDs(err))
				}
			}
			if after := treeDigest(t, w.root); after != before {
				t.Error("a refused open changed the tree")
			}
		})
	}
}

func TestOpenBlockersAreSortedAndMixedClassKeepsConflictID(t *testing.T) {
	w := newWorld(t)
	w.setup()
	if _, err := w.open("a-1", ""); err != nil {
		t.Fatal(err)
	}
	_, err := w.openAs("a-2", "", hex64('0'), hex64('1'), executor)
	ids := ruleIDs(err)
	if errCode(err) != vault.CodePreconditionFailed || len(ids) < 4 {
		t.Fatalf("%v %v", errCode(err), ids)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i-1] > ids[i] {
			t.Errorf("not sorted: %v", ids)
		}
	}
	var pe *contract.PreconditionError
	if !asPrecondition(err, &pe) {
		t.Fatal("not a precondition error")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Error("message")
	}
}

func TestOpenSuccessWithSupersedesAndMatchingBundle(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.rejectFlow("a-1", "")
	b, err := contract.Bundle(context.Background(), w.s, w.k.Env, testFD, sdd1)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.openAs("a-2", "a-1", w.contractRev(sdd1), contract.BundleSHA256(b), executor)
	if err != nil || res.Sequence != 2 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOpenInputErrors(t *testing.T) {
	w := newWorld(t)
	w.setup()
	cur := w.contractRev(sdd1)
	for name, c := range map[string]struct {
		id, rev string
		actor   contract.Actor
	}{
		"bad id":       {"A", cur, executor},
		"empty id":     {"", cur, executor},
		"bad revision": {"a-1", "abc", executor},
		"bad actor":    {"a-1", cur, contract.Actor{Kind: "robot", Name: "x"}},
		"blank name":   {"a-1", cur, contract.Actor{Kind: "agent", Name: " x"}},
	} {
		_, err := w.openAs(c.id, "", c.rev, "", c.actor)
		if errCode(err) != vault.CodeInvalidInput {
			t.Errorf("%s: %v", name, err)
		}
	}
	var res *Result
	err := w.lock(func(tx *vault.Tx) error {
		var e error
		_, e = Open(context.Background(), tx, w.k, OpenRequest{FD: "bad", SDD: sdd1, Attempt: "a-1", ContractRevision: cur, Actor: executor, Now: w.now()})
		if errCode(e) != vault.CodeInvalidInput {
			t.Errorf("bad fd: %v", e)
		}
		_, e = Open(context.Background(), tx, w.k, OpenRequest{FD: testFD, SDD: sdd1, Attempt: "a-1", ContractRevision: cur, Actor: executor})
		if errCode(e) != vault.CodeInvalidInput {
			t.Errorf("zero now: %v", e)
		}
		_, e = Open(context.Background(), tx, Kit{}, OpenRequest{})
		if errCode(e) != vault.CodeInvalidInput {
			t.Errorf("empty kit: %v", e)
		}
		return nil
	})
	_ = res
	if err != nil {
		t.Fatal(err)
	}
}

func TestOpenDeniesSecretInActor(t *testing.T) {
	w := newWorld(t)
	w.setup()
	a := executor
	a.Session = "token " + tokenSK
	before := treeDigest(t, w.root)
	_, err := w.openAs("a-1", "", w.contractRev(sdd1), "", a)
	if errCode(err) != vault.CodePolicyDenied || strings.Contains(err.Error(), tokenSK) {
		t.Fatalf("%v", err)
	}
	if treeDigest(t, w.root) != before {
		t.Error("tree changed")
	}
}

func TestOpenIdenticalRetryReturnsStoredRecord(t *testing.T) {
	w := newWorld(t)
	w.setup()
	first, err := w.open("a-1", "")
	if err != nil {
		t.Fatal(err)
	}
	before := treeDigest(t, w.root)
	// a contract change between the two calls does not matter
	w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
	mid := treeDigest(t, w.root)
	again, err := w.openAs("a-1", "", first.Record["payload"].(map[string]any)["contract_revision"].(string), "", executor)
	if err != nil {
		t.Fatal(err)
	}
	if again.Written || again.RecordSHA256 != first.RecordSHA256 || again.RecordedAt != first.RecordedAt || again.Sequence != 1 {
		t.Errorf("%+v", again)
	}
	if treeDigest(t, w.root) != mid || mid == before {
		t.Error("a retry wrote")
	}
	// a different payload for the same id is a conflict
	_, err = w.openAs("a-1", "", first.Record["payload"].(map[string]any)["contract_revision"].(string), "", reviewer)
	if errCode(err) != vault.CodeConflict {
		t.Errorf("%v", err)
	}
}
