package contract

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func keys(m map[string]any) string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sortStrings(ks)
	return strings.Join(ks, ",")
}

func sortStrings(s []string) {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

func TestPairViewShape(t *testing.T) {
	w := newLW(t)
	w.world()
	ctx := context.Background()
	v, err := PairView(ctx, w.s, w.ev, fdRef)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keys(v), "author,contract,contract_revision,id,issues,kind,layout,lifecycle_revision,markdown,markdown_path,markdown_revision,path,status,warnings"; got != want {
		t.Fatalf("keys\n got %s\nwant %s", got, want)
	}
	p := w.load(fdRef)
	if v["layout"] != "paired" || v["kind"] != "fd" || v["id"] != "FD-3fa2" || v["path"] != p.Paths.JSON ||
		v["markdown"] != string(p.Markdown) || v["contract_revision"] != p.ContractRevision ||
		v["lifecycle_revision"] != w.lcRev(fdRef) || v["author"] != "planner" {
		t.Fatalf("values: %v", v)
	}
	st := v["status"].(map[string]any)
	if st["value"] != "approved" || len(st["flags"].([]string)) != 0 {
		t.Fatalf("status %v", st)
	}
	if _, ok := v["fd"]; ok {
		t.Fatal("an FD view has no fd key")
	}
	// The contract is the stored object with exact numbers.
	raw, _ := json.Marshal(v["contract"])
	if !strings.Contains(string(raw), `"id":"FD-3fa2"`) {
		t.Fatalf("contract %s", raw)
	}

	sv, err := PairView(ctx, w.s, w.ev, sddRef)
	if err != nil || sv["fd"] != "FD-3fa2" || sv["kind"] != "sdd" || sv["id"] != "SDD-001" {
		t.Fatalf("SDD view: %v %v", sv, err)
	}
	if _, ok := sv["contract"].(map[string]any)["limits"].(map[string]any)["max_attempts"].(json.Number); !ok {
		t.Fatalf("numbers must stay exact: %v", sv["contract"])
	}
}

func TestPairViewProblems(t *testing.T) {
	ctx := context.Background()
	t.Run("not found", func(t *testing.T) {
		w := newLW(t)
		_, err := PairView(ctx, w.s, w.ev, fdRef)
		if vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("bad ref", func(t *testing.T) {
		w := newLW(t)
		if _, err := PairView(ctx, w.s, w.ev, Ref{Kind: vault.DocFD, FD: "x"}); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Fatalf("got %v", err)
		}
		if _, err := PairView(ctx, w.s, Env{}, fdRef); err == nil {
			t.Fatal("no validator")
		}
	})
	t.Run("invalid pair is viewed with issues", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.writeFile(".forgia/fd/FD-3fa2/FD-3fa2.md", "hand edited\n")
		v, err := PairView(ctx, w.s, w.ev, fdRef)
		if err != nil {
			t.Fatal(err)
		}
		if len(v["issues"].([]map[string]any)) == 0 || v["status"].(map[string]any)["value"] != StatusUnknown {
			t.Fatalf("view: %v", v)
		}
	})
	t.Run("empty folder is viewed", func(t *testing.T) {
		w := newLW(t)
		w.writeFile(".forgia/fd/FD-3fa2/.keep", "")
		w.remove(".forgia/fd/FD-3fa2/.keep")
		v, err := PairView(ctx, w.s, w.ev, fdRef)
		if err != nil || len(v["issues"].([]map[string]any)) == 0 {
			t.Fatalf("view: %v %v", v, err)
		}
	})
	t.Run("missing lifecycle is an issue, not an error", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.remove(".forgia/fd/FD-3fa2/lifecycle.json")
		v, err := PairView(ctx, w.s, w.ev, fdRef)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, i := range v["issues"].([]map[string]any) {
			found = found || i["rule"] == "lifecycle_missing"
		}
		if !found || v["author"] != "" {
			t.Fatalf("view: %v", v)
		}
	})
}

func TestLifecycleView(t *testing.T) {
	ctx := context.Background()
	w := newLW(t)
	w.world()
	v, err := LifecycleView(ctx, w.s, w.ev, fdRef)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keys(v), "author,bound,contract_revision,history,id,kind,lifecycle_revision,status,stored_status"; got != want {
		t.Fatalf("keys\n got %s\nwant %s", got, want)
	}
	if v["stored_status"] != "approved" || v["bound"] != true || v["author"] != "planner" || v["contract_revision"] != w.load(fdRef).ContractRevision {
		t.Fatalf("values %v", v)
	}
	h := v["history"].([]any)
	if len(h) != 2 || h[1].(map[string]any)["to"] != "approved" || h[0].(map[string]any)["from"] != nil {
		t.Fatalf("history %v", h)
	}
	// Planned SDD: no binding.
	sv, err := LifecycleView(ctx, w.s, w.ev, sddRef)
	if err != nil || sv["bound"] != false || sv["fd"] != "FD-3fa2" {
		t.Fatalf("SDD lifecycle: %v %v", sv, err)
	}
	if _, ok := sv["contract_revision"]; ok {
		t.Fatal("a planned lifecycle has no contract_revision")
	}
	// A stale approval is not bound.
	if _, err := w.update(fdRef, tweakGoal(fdInputLC(), "later"), actorA, at(3)); err != nil {
		t.Fatal(err)
	}
	v, _ = LifecycleView(ctx, w.s, w.ev, fdRef)
	if v["bound"] != false || v["status"].(map[string]any)["flags"].([]string)[0] != FlagApprovalStale {
		t.Fatalf("stale: %v", v)
	}
	t.Run("missing lifecycle", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.remove(".forgia/fd/FD-3fa2/lifecycle.json")
		v, err := LifecycleView(ctx, w.s, w.ev, fdRef)
		if err != nil {
			t.Fatal(err)
		}
		if lc, ok := v["lifecycle"]; !ok || lc != nil {
			t.Fatalf("lifecycle must be null: %v", v)
		}
		if is := v["issues"].([]map[string]any); len(is) != 1 || is[0]["rule"] != "lifecycle_missing" {
			t.Fatalf("issues %v", is)
		}
	})
	t.Run("corrupt history", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.setLifecycleText(fdRef, `"to":"approved"`, `"to":"planned"`)
		v, err := LifecycleView(ctx, w.s, w.ev, fdRef)
		if err != nil || v["lifecycle"] != nil || v["status"].(map[string]any)["value"] != StatusUnknown {
			t.Fatalf("view %v %v", v, err)
		}
	})
	t.Run("absent folder", func(t *testing.T) {
		w := newLW(t)
		if _, err := LifecycleView(ctx, w.s, w.ev, fdRef); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Fatalf("got %v", err)
		}
		if _, err := LifecycleView(ctx, w.s, Env{}, fdRef); err == nil {
			t.Fatal("no validator")
		}
		if _, err := LifecycleView(ctx, w.s, w.ev, Ref{Kind: vault.DocFD, FD: "x"}); err == nil {
			t.Fatal("bad ref")
		}
	})
	t.Run("pair without lifecycle reads as planned", func(t *testing.T) {
		w := newLW(t)
		w.world()
		w.remove(".forgia/fd/FD-3fa2/sdd/SDD-001/lifecycle.json")
		v, err := LifecycleView(ctx, w.s, w.ev, sddRef)
		if err != nil || v["status"].(map[string]any)["value"] != StatusPlanned || v["lifecycle"] != nil {
			t.Fatalf("view %v %v", v, err)
		}
	})
}

func TestSmallViews(t *testing.T) {
	is := []Issue{{Rule: "r", Severity: SeverityError, Path: "p", Pointer: "/x", Message: "m", Repair: "fix"}, {Rule: "w", Severity: SeverityWarning}}
	got := IssuesView(is)
	if len(got) != 2 || keys(got[0]) != "message,path,pointer,repair,rule,severity" || got[0]["repair"] != "fix" || got[1]["repair"] != "" {
		t.Fatalf("IssuesView %v", got)
	}
	if v := IssuesView(nil); v == nil || len(v) != 0 {
		t.Fatal("IssuesView(nil) must be an empty non-nil list")
	}
	r := ReportView(Report{Valid: true, Status: Status{Value: "planned"}, ContractRevision: "abc"})
	if keys(r) != "contract_revision,issues,limitations,stale,status,valid" || len(r["limitations"].([]string)) != 0 {
		t.Fatalf("ReportView %v", r)
	}
	r = ReportView(Report{Limitations: []string{LimitationProse}, Issues: is[:1]})
	if len(r["limitations"].([]string)) != 1 || len(r["issues"].([]map[string]any)) != 1 {
		t.Fatalf("ReportView %v", r)
	}
	rep := RepairView(RepairReport{Ref: sddRef, Before: "L+J", Outcome: OutcomeRolledBack,
		Actions: []RepairAction{{Action: "remove", Path: "p"}}, Blockers: is[:1], ReplacedMarkdownSHA256: "d"})
	if keys(rep) != "actions,before,blockers,outcome,ref,replaced_markdown_sha256" || rep["ref"] != "FD-3fa2/SDD-001" ||
		rep["actions"].([]map[string]any)[0]["action"] != "remove" {
		t.Fatalf("RepairView %v", rep)
	}
	ch := ChangesView([]PinChange{{Ref: "file:x", Recorded: "a", Current: "b", Reason: "changed"}})
	if len(ch) != 1 || keys(ch[0]) != "current,reason,recorded,ref" {
		t.Fatalf("ChangesView %v", ch)
	}
	if v := ChangesView(nil); v == nil || len(v) != 0 {
		t.Fatal("ChangesView(nil) must be empty non-nil")
	}
	if treeOf(nil) != nil || treeOf([]byte("{")) != nil {
		t.Fatal("treeOf must return nil for missing or broken JSON")
	}
}
