package contract

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func TestRevalidate(t *testing.T) {
	t.Run("a stale guideline gives a new revision, a new pin and the same rationale", func(t *testing.T) {
		e := newWorld(t)
		before := e.load(sddRef)
		lcBefore := e.readFile(sddRef.Paths().Lifecycle)
		fdBefore := e.readFile(fdRef.Paths().JSON)
		e.writeFile(guidelinePath, "rule: changed\n")
		res, err := e.revalidate(e.reopen(), sddRef, before.ContractRevision, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Changed || res.Pair == nil || res.Pair.ContractRevision == before.ContractRevision {
			t.Fatalf("result: %+v", res)
		}
		if staleRefs(StaleReport{Changes: res.Changes}) != "file:"+guidelinePath+":changed" {
			t.Errorf("changes: %+v", res.Changes)
		}
		after := e.load(sddRef)
		if after.ContractRevision != res.Pair.ContractRevision {
			t.Error("the returned pair is not the committed one")
		}
		if after.SDD.Guidelines[0].SHA256 != vault.Revision([]byte("rule: changed\n")) || after.SDD.Guidelines[0].SHA256 == before.SDD.Guidelines[0].SHA256 {
			t.Errorf("guideline digest %s", after.SDD.Guidelines[0].SHA256)
		}
		// the other pins are unchanged, only the Markdown guidelines block and binding differ
		for i := range before.SDD.Inputs {
			if before.SDD.Inputs[i] != after.SDD.Inputs[i] {
				t.Errorf("input %d changed: %+v -> %+v", i, before.SDD.Inputs[i], after.SDD.Inputs[i])
			}
		}
		rb, _ := ExtractRationale(before.Markdown)
		ra, err := ExtractRationale(after.Markdown)
		if err != nil || ra != rb {
			t.Errorf("rationale: %q vs %q (%v)", ra, rb, err)
		}
		if bytes.Equal(before.Markdown, after.Markdown) || !strings.Contains(string(after.Markdown), after.SDD.Guidelines[0].SHA256[:12]) && bytes.Contains(before.Markdown, []byte(before.SDD.Guidelines[0].SHA256)) && bytes.Contains(after.Markdown, []byte(before.SDD.Guidelines[0].SHA256)) {
			t.Error("the Markdown guidelines block was not re-rendered")
		}
		if len(after.Issues) != 0 && HasErrors(after.Issues) {
			t.Errorf("issues after: %+v", after.Issues)
		}
		if !bytes.Equal(lcBefore, e.readFile(sddRef.Paths().Lifecycle)) {
			t.Error("lifecycle.json was touched")
		}
		if !bytes.Equal(fdBefore, e.readFile(fdRef.Paths().JSON)) {
			t.Error("the FD was touched")
		}
		if r := e.staleness(sddRef, nil); r.Stale {
			t.Errorf("still stale: %+v", r.Changes)
		}
		// a second call with the new revision changes nothing
		res2, err := e.revalidate(e.reopen(), sddRef, after.ContractRevision, nil)
		if err != nil || res2.Changed {
			t.Errorf("second call: %+v %v", res2, err)
		}
	})
	t.Run("an FD is revalidated when the constitution changed", func(t *testing.T) {
		e := newWorld(t)
		fd := e.load(fdRef)
		e.writeFile(constitution, "a different constitution\n")
		res, err := e.revalidate(e.s, fdRef, fd.ContractRevision, nil)
		if err != nil || !res.Changed || res.Pair.FD.Inputs[0].SHA256 != vault.Revision([]byte("a different constitution\n")) {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("not stale writes nothing", func(t *testing.T) {
		e := newWorld(t)
		p := e.load(sddRef)
		files := []string{p.Paths.JSON, p.Paths.Markdown, p.Paths.Lifecycle}
		m0 := map[string]string{}
		for _, f := range files {
			m0[f] = mtimeOf(t, e, f).String()
		}
		snap := e.snapshot(".forgia/fd")
		res, err := e.revalidate(e.s, sddRef, p.ContractRevision, nil)
		if err != nil || res.Changed || res.Pair == nil || len(res.Changes) != 0 {
			t.Fatalf("%+v %v", res, err)
		}
		for _, f := range files {
			if mtimeOf(t, e, f).String() != m0[f] {
				t.Errorf("mtime of %s changed", f)
			}
		}
		if d := sameSnap(snap, e.snapshot(".forgia/fd")); d != "" {
			t.Errorf("tree changed: %s", d)
		}
	})
	t.Run("a wrong expected revision is a conflict, a malformed one invalid_input", func(t *testing.T) {
		e := newWorld(t)
		e.writeFile(guidelinePath, "rule: changed\n")
		_, err := e.revalidate(e.s, sddRef, hex64('0'), nil)
		if vault.CodeOf(err) != vault.CodeConflict {
			t.Errorf("wrong revision: %v", err)
		}
		_, err = e.revalidate(e.s, sddRef, "nope", nil)
		if vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("malformed: %v", err)
		}
		_, err = e.revalidate(e.s, Ref{Kind: vault.DocSDD, FD: "bad"}, hex64('0'), nil)
		if vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("bad ref: %v", err)
		}
	})
	t.Run("an exempt contract is refused", func(t *testing.T) {
		e := newWorld(t)
		p := e.load(sddRef)
		e.writeFile(guidelinePath, "rule: changed\n")
		ex := &fakeExempt{finalized: map[string]bool{"FD-3fa2/SDD-001": true}}
		_, err := e.revalidate(e.s, sddRef, p.ContractRevision, ex)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "revalidate_exempt" {
			t.Errorf("%+v", is)
		}
		if e.load(sddRef).ContractRevision != p.ContractRevision {
			t.Error("an exempt contract was written")
		}
	})
	t.Run("an unbound pair is refused", func(t *testing.T) {
		e := newWorld(t)
		p := e.load(sddRef)
		e.writeFile(guidelinePath, "rule: changed\n")
		e.writeFile(p.Paths.Markdown, string(p.Markdown)+"\nhand edit\n")
		_, err := e.revalidate(e.s, sddRef, p.ContractRevision, nil)
		is := wantPrecondition(t, err).Details
		if len(is) < 2 || is[0].Rule != "pair_invalid" || !strings.Contains(issueSet(is[1:], SeverityError), "pair_unbound@") {
			t.Errorf("%+v", is)
		}
		if e.load(sddRef).ContractRevision != p.ContractRevision {
			t.Error("an unbound pair was written")
		}
	})
	t.Run("a widening after FD narrowing is refused", func(t *testing.T) {
		e := newWorld(t)
		p := e.load(sdd2Ref)
		if _, _, err := e.real(e.s, fdRef, fdIn([]string{"internal/tasks/**"}, []string{"internal/tasks/testdata/golden/**"}), nil); err != nil {
			t.Fatal(err)
		}
		if r := e.staleness(sdd2Ref, nil); !r.Stale {
			t.Fatal("the narrowing must make SDD-002 stale")
		}
		_, err := e.revalidate(e.s, sdd2Ref, p.ContractRevision, nil)
		is := wantPrecondition(t, err).Details
		if len(is) != 1 || is[0].Rule != "permission_widening" {
			t.Errorf("%+v", is)
		}
		if e.load(sdd2Ref).ContractRevision != p.ContractRevision {
			t.Error("a widening contract was written")
		}
	})
	t.Run("a missing or denied guideline is refused", func(t *testing.T) {
		for name, mutate := range map[string]func(e *env){
			"missing": func(e *env) { e.remove(guidelinePath) },
			"denied":  func(e *env) { e.setReadDeny("**/constraints.yaml") },
		} {
			e := newWorld(t)
			p := e.load(sddRef)
			mutate(e)
			_, err := e.revalidate(e.reopen(), sddRef, p.ContractRevision, nil)
			is := wantPrecondition(t, err).Details
			if len(is) != 1 || is[0].Rule != "guideline_unreadable" {
				t.Errorf("%s: %+v", name, is)
			}
		}
	})
	t.Run("an SDD whose parent is missing is refused", func(t *testing.T) {
		e := newWorld(t)
		p := e.load(sddRef)
		e.remove(fdRef.Paths().JSON)
		_, err := e.revalidate(e.s, sddRef, p.ContractRevision, nil)
		if is := wantPrecondition(t, err).Details; len(is) == 0 || is[0].Rule != "parent_unavailable" {
			t.Errorf("%+v", is)
		}
	})
	t.Run("a blocked recovery refuses", func(t *testing.T) {
		e := newWorld(t)
		p := e.load(sddRef)
		e.remove(sddRef.Paths().Lifecycle)
		_, err := e.revalidate(e.s, sddRef, p.ContractRevision, nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "lifecycle_missing" {
			t.Errorf("%+v", is)
		}
	})
	t.Run("a missing pair is a precondition", func(t *testing.T) {
		e := newWorld(t)
		_, err := e.revalidate(e.s, Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-003"}, hex64('0'), nil)
		if is := wantPrecondition(t, err).Details; len(is) == 0 || is[0].Rule != "pair_missing" {
			t.Errorf("%+v", is)
		}
	})
}

// failAt returns a hook that fails the first time point is reached.
func failAt(point string) vault.FaultHook {
	done := false
	return func(p string) error {
		if p == point && !done {
			done = true
			return errHook
		}
		return nil
	}
}

func TestRevalidateCrash(t *testing.T) {
	t.Run("a fault at replace.after_rename, Repair and a retry converge", func(t *testing.T) {
		e := newWorld(t)
		p := e.load(sddRef)
		e.writeFile(guidelinePath, "rule: changed\n")
		_, err := e.revalidate(e.reopenHooked(failAt("replace.after_rename")), sddRef, p.ContractRevision, nil)
		if !errors.Is(err, errHook) {
			t.Fatalf("want the injected fault, got %v", err)
		}
		if got := e.stateLetters(sddRef); got != "L+P+J+M" {
			t.Fatalf("state after the crash: %s", got)
		}
		rep := e.repair(e.reopen(), sddRef)
		if rep.Row != 10 || rep.Outcome != OutcomeRolledForward {
			t.Fatalf("repair: %+v", rep)
		}
		after := e.load(sddRef)
		if after.ContractRevision == p.ContractRevision || HasErrors(after.Issues) {
			t.Fatalf("after repair: %+v", after.Issues)
		}
		// a retry with the revision seen before the crash conflicts, with the new one it is a no-op
		_, err = e.revalidate(e.reopen(), sddRef, p.ContractRevision, nil)
		if vault.CodeOf(err) != vault.CodeConflict {
			t.Errorf("stale retry: %v", err)
		}
		res, err := e.revalidate(e.reopen(), sddRef, after.ContractRevision, nil)
		if err != nil || res.Changed {
			t.Errorf("retry: %+v %v", res, err)
		}
		if r := e.staleness(sddRef, nil); r.Stale {
			t.Errorf("still stale: %+v", r.Changes)
		}
	})
	// An interrupted earlier update (title change of the SDD) at each update
	// point, then Revalidate with the revision seen before the crash.
	for _, c := range []struct {
		point       string
		rolledFwd   bool
		wantRepair  int
		wantOutcome string
	}{
		{"create.after_link", false, 9, OutcomeRolledBack},
		{"replace.after_rename", true, 10, OutcomeRolledForward},
		{"rename_replace.before_rename", true, 10, OutcomeRolledForward},
		{"rename_replace.after_rename", true, 7, OutcomeComplete},
	} {
		t.Run("earlier interrupted update at "+c.point, func(t *testing.T) {
			e := newWorld(t)
			p := e.load(sddRef)
			e.writeFile(guidelinePath, "rule: changed\n")
			in := sddIn("SDD-001", []string{"internal/tasks/**"}, guidelinePath)
			in["title"] = "Storage renamed"
			_, _, err := e.real(e.reopenHooked(failAt(c.point)), sddRef, in, nil)
			if !errors.Is(err, errHook) {
				t.Fatalf("update: want the injected fault, got %v", err)
			}
			res, err := e.revalidate(e.reopen(), sddRef, p.ContractRevision, nil)
			if c.rolledFwd {
				if vault.CodeOf(err) != vault.CodeConflict {
					t.Fatalf("recovery rolled forward: want conflict, got %+v %v", res, err)
				}
				if e.load(sddRef).SDD.Title != "Storage renamed" || HasErrors(e.load(sddRef).Issues) {
					t.Errorf("the earlier update must stand")
				}
				return
			}
			if err != nil || !res.Changed {
				t.Fatalf("recovery rolled back: want success, got %+v %v", res, err)
			}
			if e.load(sddRef).SDD.Title != "Storage" || e.load(sddRef).SDD.Guidelines[0].SHA256 != vault.Revision([]byte("rule: changed\n")) {
				t.Errorf("revalidated pair: %+v", e.load(sddRef).SDD.Title)
			}
		})
	}
	t.Run("a terminal contract is refused with the terminal rule", func(t *testing.T) {
		for _, c := range []struct {
			ref    Ref
			status string
			want   string
		}{
			{fdRef, StatusClosed, "terminal"}, {fdRef, StatusRejected, "terminal"}, {fdRef, StatusAbandoned, "terminal"},
			{sddRef, StatusCancelled, "terminal"},
			{fdRef, StatusApproved, ""}, {sddRef, StatusReady, ""}, {sddRef, StatusApproved, ""},
		} {
			e := newWorld(t)
			p := e.load(c.ref)
			lc := c.ref.Paths().Lifecycle
			e.writeFile(lc, strings.Replace(string(e.readFile(lc)), `"status":"planned"`, `"status":"`+c.status+`"`, 1))
			e.writeFile(guidelinePath, "rule: changed\n") // stale: a non-terminal item would be rewritten
			e.writeFile(constitution, "changed constitution\n")
			res, err := e.revalidate(e.reopen(), c.ref, p.ContractRevision, nil)
			if c.want == "" {
				if err != nil || !res.Changed {
					t.Errorf("%s %s: %+v %v", c.ref.Kind, c.status, res, err)
				}
				continue
			}
			is := wantPrecondition(t, err).Details
			if len(is) != 1 || is[0].Rule != c.want || is[0].Path != lc {
				t.Errorf("%s %s: %+v", c.ref.Kind, c.status, is)
			}
			if e.load(c.ref).ContractRevision != p.ContractRevision {
				t.Errorf("%s %s: a terminal contract was written", c.ref.Kind, c.status)
			}
		}
	})
}

func TestErrorsOnlyByRuleAndPointer(t *testing.T) {
	gl := []Guideline{{Path: ".forgia/guidelines/a.md"}, {Path: ".forgia/../x"}}
	p := &Pair{SDD: &SDD{Guidelines: gl}}
	same := "the guideline path is not readable under the vault policy"
	issues := []Issue{
		{Rule: "guideline_path", Severity: SeverityError, Pointer: "/guidelines/0/path", Message: "any text at all"},
		{Rule: "guideline_path", Severity: SeverityError, Pointer: "/guidelines/1/path", Message: same},
		{Rule: "guideline_path", Severity: SeverityError, Pointer: "/guidelines/7/path", Message: same},
		{Rule: "guideline_path", Severity: SeverityError, Pointer: "/permissions", Message: same},
		{Rule: "schema", Severity: SeverityError, Pointer: "/guidelines/0/path", Message: same},
		{Rule: "guideline_path", Severity: SeverityWarning, Pointer: "/guidelines/1/path"},
	}
	got := errorsOnly(p, issues)
	if len(got) != 4 || got[0].Pointer != "/guidelines/1/path" || got[3].Rule != "schema" {
		t.Errorf("%+v", got)
	}
	if got := errorsOnly(nil, issues[:1]); len(got) != 1 {
		t.Errorf("no pair: %+v", got)
	}
}
