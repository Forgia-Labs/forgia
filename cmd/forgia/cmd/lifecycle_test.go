package cmd

import "strings"
import "testing"

func TestLifecycleAndUpdateGoldens(t *testing.T) {
	p := newCLIProject(t)
	if r := p.createFD("FD-t1"); r.exit != 0 {
		t.Fatalf("%v", r)
	}
	p.golden("lifecycle-show-text", "", "lifecycle", "show", "FD-t1")
	p.golden("lifecycle-show-json", "", "lifecycle", "show", "FD-t1", "--json")
	p.golden("lifecycle-show-missing", "", "lifecycle", "show", "FD-zz9")

	// Approval by the author is refused (exit 1, text and JSON).
	lr := p.lifecycleRev("FD-t1")
	p.advance(1)
	p.golden("lifecycle-set-author-text", "", "lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", lr,
		"--actor", "planner", "--actor-kind", "agent", "--reviewer", "gate1", "--reviewer-kind", "agent")
	p.golden("lifecycle-set-author-json", "", "lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", lr,
		"--actor", "planner", "--actor-kind", "agent", "--reviewer", "gate1", "--reviewer-kind", "agent", "--json")
	p.golden("lifecycle-set-stale-revision", "", "lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", strings.Repeat("0", 64),
		"--actor", "coordinator", "--reviewer", "gate1")

	// Approval with a distinct actor and a review reference.
	p.write(".forgia/reviews/r1.md", "review\n")
	p.golden("lifecycle-set-approve-text", "", "lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", lr,
		"--actor", "coordinator", "--reviewer", "gate1", "--reviewer-kind", "agent", "--review-ref", ".forgia/reviews/r1.md", "--reason", "reviewed")
	p.golden("lifecycle-show-approved-json", "", "lifecycle", "show", "FD-t1", "--json")
	p.golden("lifecycle-set-bad-review-ref", "", "lifecycle", "set", "FD-t1", "--to", "approved", "--expected-revision", p.lifecycleRev("FD-t1"),
		"--actor", "coordinator", "--reviewer", "gate1", "--review-ref", ".forgia/reviews/absent.md")

	// An update after approval makes the approval stale; update goldens.
	p.advance(1)
	doc := fdDoc("FD-t1")
	doc["goal"] = "Changed goal."
	p.writeJSON("fd-changed.json", doc)
	jr := p.contractRev("FD-t1")
	p.golden("update-stale-revision", "", "contract", "update", "FD-t1", "--contract", "fd-changed.json", "--expected-revision", strings.Repeat("1", 64), "--actor", "planner")
	p.golden("update-text", "", "contract", "update", "FD-t1", "--contract", "fd-changed.json", "--expected-revision", jr, "--actor", "planner", "--actor-kind", "agent")
	p.golden("update-noop-json", "", "contract", "update", "FD-t1", "--contract", "fd-changed.json", "--expected-revision", p.contractRev("FD-t1"), "--actor", "planner", "--json")
	p.golden("lifecycle-show-stale-text", "", "lifecycle", "show", "FD-t1")
}
