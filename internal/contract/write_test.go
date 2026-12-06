package contract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// prep runs Prepare under the vault lock without committing.
func (e *env) prep(ref Ref, in any, rationale *string, cur *Pair) (Plan, []Issue, error) {
	e.t.Helper()
	var raw []byte
	switch x := in.(type) {
	case []byte:
		raw = x
	case string:
		raw = []byte(x)
	default:
		raw = mustJSONSilent(x)
	}
	var plan Plan
	var issues []Issue
	err := e.lock(e.s, func(tx *vault.Tx) error {
		var perr error
		plan, issues, perr = Prepare(context.Background(), tx, e.v, e.checks, ref, raw, rationale, cur, actorA, t0)
		return perr
	})
	return plan, issues, err
}

func strp(s string) *string { return &s }

func wantPrecondition(t *testing.T, err error) *PreconditionError {
	t.Helper()
	var pe *PreconditionError
	if !errors.As(err, &pe) {
		t.Fatalf("want *PreconditionError, got %v", err)
	}
	if vault.CodeOf(err) != vault.CodePreconditionFailed {
		t.Fatalf("code = %s", vault.CodeOf(err))
	}
	return pe
}

func TestPrepareStages(t *testing.T) {
	t.Run("stage 1: size and strict parse", func(t *testing.T) {
		e := newEnv(t)
		_, _, err := e.prep(fdRef, bytes.Repeat([]byte(" "), MaxContractBytes+1), strp(testRationale), nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "document_too_large" {
			t.Errorf("size: %+v", is)
		}
		for _, in := range []string{`{`, `{"a":1.5}`, `{"a":1,"a":2}`, "\xef\xbb\xbf{}"} {
			_, _, err = e.prep(fdRef, in, strp(testRationale), nil)
			if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "json_invalid" {
				t.Errorf("%q: %+v", in, is)
			}
		}
		if e.checks.checkCalls != 0 {
			t.Error("Checks must not run when stage 1 fails")
		}
	})

	t.Run("stage 2: wrong-shaped supplied computed values", func(t *testing.T) {
		e := newEnv(t)
		cases := map[string]func(d obj){
			"/markdown":               func(d obj) { d["markdown"] = "x" },
			"/markdown (bad digest)":  func(d obj) { d["markdown"] = obj{"path": "FD-3fa2.md", "sha256": "zz"} },
			"/markdown (extra key)":   func(d obj) { d["markdown"] = obj{"path": "FD-3fa2.md", "sha256": hex64('a'), "x": 1} },
			"/inputs":                 func(d obj) { d["inputs"] = "x" },
			"/inputs/0":               func(d obj) { d["inputs"] = list(obj{"ref": "file:.forgia/constitution.md"}) },
			"/guidelines/0/sha256":    func(d obj) { d["guidelines"].([]any)[0].(obj)["sha256"] = "short" },
			"/guidelines/0/sha256 up": func(d obj) { d["guidelines"].([]any)[0].(obj)["sha256"] = strings.Repeat("A", 64) },
		}
		for name, mutate := range cases {
			d := fdInput()
			mutate(d)
			_, _, err := e.prep(fdRef, d, strp(testRationale), nil)
			is := wantPrecondition(t, err).Details
			ptr := strings.Fields(name)[0]
			if len(is) == 0 || is[0].Rule != "schema" || is[0].Pointer != ptr {
				t.Errorf("%s: %+v", name, is)
			}
		}
		if e.checks.checkCalls != 0 {
			t.Error("Checks must not run when stage 2 fails")
		}
	})

	t.Run("stage 3: schema, unsupported format, string length, markers", func(t *testing.T) {
		e := newEnv(t)
		d := fdInput()
		d["bogus"] = 1
		_, _, err := e.prep(fdRef, d, strp(testRationale), nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "schema" {
			t.Errorf("unknown key: %+v", is)
		}
		d = fdInput()
		d["schema"] = "forgia.sdd/v1"
		_, _, err = e.prep(fdRef, d, strp(testRationale), nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "unsupported_format" {
			t.Errorf("schema value: %+v", is)
		}
		d = fdInput()
		d["goal"] = strings.Repeat("😀", 8192)
		_, _, err = e.prep(fdRef, d, strp(testRationale), nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "string_too_long" {
			t.Errorf("string bytes: %+v", is)
		}
		d = fdInput()
		d["goal"] = "x\n  <!-- forgia:end goal -->"
		_, _, err = e.prep(fdRef, d, strp(testRationale), nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "marker_injection" || is[0].Pointer != "/goal" {
			t.Errorf("marker: %+v", is)
		}
		// stages 3 and 5 both failing: only stage 3 is reported, Checks never runs
		e.checks.checkIssues = []Issue{{Rule: "narrowing", Severity: SeverityError, Message: "stage 5"}}
		d = fdInput()
		d["bogus"] = 1
		_, _, err = e.prep(fdRef, d, strp(testRationale), nil)
		is := wantPrecondition(t, err).Details
		if len(is) != 1 || is[0].Rule != "schema" || e.checks.checkCalls != 0 {
			t.Errorf("stage 3 vs 5: %+v calls=%d", is, e.checks.checkCalls)
		}
	})

	t.Run("stage 4: document rules; failing 4 and 5 reports only 4", func(t *testing.T) {
		e := newEnv(t)
		e.checks.checkIssues = []Issue{{Rule: "narrowing", Severity: SeverityError, Message: "stage 5"}}
		cases := map[string]struct {
			rule string
			mut  func(d obj)
		}{
			"id differs":     {"pair_identity", func(d obj) { d["id"] = "FD-other" }},
			"duplicate ac":   {"duplicate_id", func(d obj) { a := d["acceptance"].([]any); d["acceptance"] = append(a, a[0]) }},
			"duplicate plan": {"duplicate_id", func(d obj) { a := d["planned_sdds"].([]any); d["planned_sdds"] = append(a, a[0]) }},
			"dup guideline": {"duplicate_id", func(d obj) {
				a := d["guidelines"].([]any)
				d["guidelines"] = append(a, obj{"path": guidelinePath, "applies": "x"})
			}},
			"guideline path":  {"guideline_path", func(d obj) { d["guidelines"].([]any)[0].(obj)["path"] = "docs/readme.md" }},
			"guideline dots":  {"guideline_path", func(d obj) { d["guidelines"].([]any)[0].(obj)["path"] = ".forgia/../secret" }},
			"guideline slash": {"guideline_path", func(d obj) { d["guidelines"].([]any)[0].(obj)["path"] = ".forgia//x" }},
			"guideline bksl":  {"guideline_path", func(d obj) { d["guidelines"].([]any)[0].(obj)["path"] = ".forgia\\x" }},
			"guideline bare":  {"guideline_path", func(d obj) { d["guidelines"].([]any)[0].(obj)["path"] = ".forgia/" }},
			"guideline long":  {"guideline_path", func(d obj) { d["guidelines"].([]any)[0].(obj)["path"] = ".forgia/" + strings.Repeat("é", 300) }},
		}
		for name, tc := range cases {
			d := fdInput()
			tc.mut(d)
			_, _, err := e.prep(fdRef, d, strp(testRationale), nil)
			is := wantPrecondition(t, err).Details
			if !hasRule(is, tc.rule) || hasRule(is, "narrowing") {
				t.Errorf("%s: %+v", name, is)
			}
		}
		if e.checks.checkCalls != 0 {
			t.Error("Checks must not run when stage 4 fails")
		}
		// SDD rules (the parent FD must exist and the double must not fail)
		savedIssues := e.checks.checkIssues
		e.checks.checkIssues = nil
		e.createFD()
		e.checks.checkIssues = savedIssues
		for name, tc := range map[string]struct {
			rule string
			mut  func(d obj)
		}{
			"fd differs":  {"pair_identity", func(d obj) { d["fd"] = "FD-other" }},
			"dep self":    {"dependency_invalid", func(d obj) { d["dependencies"] = list(obj{"sdd": "SDD-001", "requires": "finalized"}) }},
			"dep not sdd": {"dependency_invalid", func(d obj) { d["dependencies"] = list(obj{"sdd": "FD-001", "requires": "finalized"}) }},
			"dep dup": {"duplicate_id", func(d obj) {
				d["dependencies"] = list(obj{"sdd": "SDD-000", "requires": "finalized"}, obj{"sdd": "SDD-000", "requires": "finalized"})
			}},
			"dup command": {"duplicate_id", func(d obj) {
				c := d["verification"].(obj)["commands"].([]any)
				d["verification"].(obj)["commands"] = append(c, c[0])
			}},
			"dup test": {"duplicate_id", func(d obj) {
				c := d["verification"].(obj)["required_tests"].([]any)
				d["verification"].(obj)["required_tests"] = append(c, c[0])
			}},
		} {
			d := sddInput()
			tc.mut(d)
			_, _, err := e.prep(sddRef, d, strp(testRationale), nil)
			if !hasRule(wantPrecondition(t, err).Details, tc.rule) {
				t.Errorf("sdd %s: %v", name, err)
			}
		}
	})

	t.Run("stage 5 stops before stage 6", func(t *testing.T) {
		e := newEnv(t)
		e.checks.checkIssues = []Issue{{Rule: "narrowing", Severity: SeverityError, Message: "stage 5"}}
		e.checks.inputIssues = []Issue{{Rule: "input_unreadable", Severity: SeverityError, Message: "stage 6"}}
		e.remove(guidelinePath) // would be guideline_unreadable at stage 6
		_, _, err := e.prep(fdRef, fdInput(), strp(testRationale), nil)
		is := wantPrecondition(t, err).Details
		if len(is) != 1 || is[0].Rule != "narrowing" || e.checks.inputCalls != 0 {
			t.Errorf("got %+v inputCalls=%d", is, e.checks.inputCalls)
		}
		// warnings of stage 5 do not stop the run and are returned
		e.checks.checkIssues = []Issue{{Rule: "deny_overlap", Severity: SeverityWarning, Message: "warn"}}
		e.checks.inputIssues = nil
		e.writeFile(guidelinePath, "x")
		plan, issues, err := e.prep(fdRef, fdInput(), strp(testRationale), nil)
		if err != nil || len(issues) != 1 || issues[0].Rule != "deny_overlap" || len(plan.JSON) == 0 {
			t.Errorf("warnings: %v %+v", err, issues)
		}
	})

	t.Run("stage 6: unreadable guidelines and constitution", func(t *testing.T) {
		e := newEnv(t)
		e.remove(guidelinePath)
		_, _, err := e.prep(fdRef, fdInput(), strp(testRationale), nil)
		is := wantPrecondition(t, err).Details
		if len(is) != 1 || is[0].Rule != "guideline_unreadable" || is[0].Pointer != "/guidelines/0/path" || !strings.Contains(is[0].Message, "does not exist") {
			t.Errorf("missing: %+v", is)
		}
		e.writeFile(guidelinePath, "rule: one\n")
		e.setReadDeny("**/constraints.yaml")
		_, _, err = e.prep(fdRef, fdInput(), strp(testRationale), nil)
		is = wantPrecondition(t, err).Details
		if len(is) != 1 || is[0].Rule != "guideline_unreadable" || !strings.Contains(is[0].Message, "denied") {
			t.Errorf("denied: %+v", is)
		}
		if strings.Contains(is[0].Message, "rule: one") {
			t.Error("message leaks content")
		}
		// too large guideline
		e.writeFile(".forgia/guardrails/deny.toml", "[read]\npatterns = [\"nothing/**\"]\n[write]\npatterns = [\"nothing/**\"]\n")
		e.writeFile(guidelinePath, strings.Repeat("a", maxGuidelineBytes+1))
		_, _, err = e.prep(fdRef, fdInput(), strp(testRationale), nil)
		if is = wantPrecondition(t, err).Details; len(is) != 1 || !strings.Contains(is[0].Message, "too large") {
			t.Errorf("large: %+v", is)
		}
		// a directory in place of the file
		e.remove(guidelinePath)
		e.writeFile(guidelinePath+"/x", "y")
		_, _, err = e.prep(fdRef, fdInput(), strp(testRationale), nil)
		if is = wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "guideline_unreadable" {
			t.Errorf("dir: %+v", is)
		}
		// constitution missing and denied
		e2 := newEnv(t)
		e2.remove(".forgia/constitution.md")
		_, _, err = e2.prep(fdRef, fdInput(), strp(testRationale), nil)
		if is = wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "input_unreadable" {
			t.Errorf("constitution missing: %+v", is)
		}
		e3 := newEnv(t)
		e3.setReadDeny("**/constitution.md")
		_, _, err = e3.prep(fdRef, fdInput(), strp(testRationale), nil)
		if is = wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "input_unreadable" {
			t.Errorf("constitution denied: %+v", is)
		}
	})

	t.Run("stage 6: a misbehaving Checks.Inputs is an error, not a plan", func(t *testing.T) {
		e := newEnv(t)
		bad := &badInputs{}
		for _, pins := range [][]Pin{nil, {{Ref: "file:other", SHA256: hex64('a')}}, {{Ref: "file:.forgia/constitution.md", SHA256: "x"}}} {
			bad.pins = pins
			err := e.lock(e.s, func(tx *vault.Tx) error {
				_, _, err := Prepare(context.Background(), tx, e.v, bad, fdRef, mustJSONSilent(fdInput()), strp(testRationale), nil, actorA, t0)
				return err
			})
			if err == nil || vault.CodeOf(err) != vault.CodeIO {
				t.Errorf("pins %v: %v", pins, err)
			}
		}
	})

	t.Run("stage 7: rendered Markdown over 1 MiB", func(t *testing.T) {
		e := newEnv(t)
		big := strings.Repeat("a", vault.MaxBodyBytes-1) + "b"
		_, _, err := e.prep(fdRef, fdInput(), &big, nil)
		if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "document_too_large" {
			t.Errorf("got %+v", is)
		}
	})

	t.Run("stage 8: supplied values must match the computed ones", func(t *testing.T) {
		e := newEnv(t)
		plan, _, err := e.prep(fdRef, fdInput(), strp(testRationale), nil)
		if err != nil {
			t.Fatal(err)
		}
		// supplying the stored form (every computed field, equal) is accepted and byte-identical
		plan2, _, err := e.prep(fdRef, plan.JSON, strp(testRationale), nil)
		if err != nil || !bytes.Equal(plan.JSON, plan2.JSON) || !bytes.Equal(plan.Markdown, plan2.Markdown) {
			t.Fatalf("stored form as input: %v", err)
		}
		for name, tc := range map[string]struct {
			ptr string
			mut func(d obj)
		}{
			"markdown digest": {"/markdown/sha256", func(d obj) { d["markdown"].(obj)["sha256"] = hex64('9') }},
			"markdown path":   {"/markdown/path", func(d obj) { d["markdown"].(obj)["path"] = "FD-other.md" }},
			"inputs digest":   {"/inputs/0/sha256", func(d obj) { d["inputs"].([]any)[0].(obj)["sha256"] = hex64('9') }},
			"inputs ref":      {"/inputs/0/ref", func(d obj) { d["inputs"].([]any)[0].(obj)["ref"] = "file:other" }},
			"inputs count":    {"/inputs", func(d obj) { d["inputs"] = list() }},
			"guideline":       {"/guidelines/0/sha256", func(d obj) { d["guidelines"].([]any)[0].(obj)["sha256"] = hex64('9') }},
		} {
			d := clone(t, fdFromPlan(t, plan))
			tc.mut(d)
			_, _, err := e.prep(fdRef, d, strp(testRationale), nil)
			is := wantPrecondition(t, err).Details
			if len(is) == 0 || is[0].Rule != "input_mismatch" || is[0].Pointer != tc.ptr || !strings.Contains(is[0].Message, "computed") {
				t.Errorf("%s: %+v", name, is)
			}
		}
	})

	t.Run("placeholders never reach disk or the plan; Prepare writes nothing", func(t *testing.T) {
		e := newEnv(t)
		before := e.snapshot(".forgia/fd")
		plan, _, err := e.prep(fdRef, fdInput(), strp(testRationale), nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(plan.JSON), zeros64) || strings.Contains(string(plan.Markdown), zeros64) || strings.Contains(string(plan.Lifecycle), zeros64) {
			t.Error("a placeholder digest reached the plan")
		}
		after := e.snapshot(".forgia/fd")
		if fmt.Sprint(before) != fmt.Sprint(after) {
			t.Error("Prepare changed the vault")
		}
		_, p, _, err := e.opCreate(e.s, fdRef, fdInput(), testRationale, actorA, t0)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{string(p.JSON), string(p.Markdown), string(e.readFile(p.Paths.Lifecycle))} {
			if strings.Contains(f, zeros64) {
				t.Error("a placeholder digest reached disk")
			}
		}
	})

	t.Run("computed fields are filled and runs are byte-identical", func(t *testing.T) {
		e := newEnv(t)
		p1, _, err := e.prep(fdRef, fdInput(), strp(testRationale), nil)
		if err != nil {
			t.Fatal(err)
		}
		p2, _, _ := e.prep(fdRef, fdInput(), strp(testRationale), nil)
		if !bytes.Equal(p1.JSON, p2.JSON) || !bytes.Equal(p1.Markdown, p2.Markdown) || !bytes.Equal(p1.Lifecycle, p2.Lifecycle) {
			t.Error("two runs differ")
		}
		if !p1.Create || p1.Noop || p1.ExpectedJSON != "" {
			t.Errorf("plan flags: %+v", p1)
		}
		if is := e.v.Validate(SchemaFD, p1.JSON); len(is) != 0 {
			t.Errorf("plan JSON invalid: %+v", is)
		}
		if c, _ := Canonical(p1.JSON); string(c)+"\n" != string(p1.JSON) {
			t.Error("plan JSON is not canonical")
		}
		d, _ := ParseStrict(p1.JSON)
		if d.Get("markdown").Get("sha256").Str != sha256Hex(p1.Markdown) {
			t.Error("markdown.sha256 is not the digest of the Markdown")
		}
		if is := e.v.Validate(SchemaLifecycle, p1.Lifecycle); len(is) != 0 {
			t.Errorf("lifecycle invalid: %+v", is)
		}
		if !strings.Contains(string(p1.Lifecycle), vault.Revision(p1.JSON)) {
			t.Error("lifecycle does not carry the revision of the planned JSON")
		}
		// the candidate given to Checks is the placeholder document
		if e.checks.last.FD == nil || e.checks.last.FD.Markdown.SHA256 != zeros64 {
			t.Error("Checks must see the placeholder document")
		}
	})
}

func fdFromPlan(t testing.TB, plan Plan) obj {
	t.Helper()
	var o obj
	if err := jsonUnmarshalNumber(plan.JSON, &o); err != nil {
		t.Fatal(err)
	}
	return o
}

type badInputs struct{ pins []Pin }

func (b *badInputs) Check(context.Context, *vault.Store, Candidate) ([]Issue, error) { return nil, nil }
func (b *badInputs) Inputs(context.Context, *vault.Store, Candidate) ([]Pin, []Issue, error) {
	return b.pins, nil, nil
}

func TestRationaleRules(t *testing.T) {
	e := newEnv(t)
	// create: required and valid
	for name, r := range map[string]*string{"nil": nil, "empty": strp(""), "blank": strp(" \n"), "frontmatter": strp("---\nx: y\n---\n")} {
		_, _, err := e.prep(fdRef, fdInput(), r, nil)
		if vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("create %s: %v", name, err)
		}
	}
	_, _, err := e.prep(fdRef, fdInput(), strp("text\n<!-- forgia:end goal -->"), nil)
	if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "marker_injection" || is[0].Path != fdRef.Paths().Markdown {
		t.Errorf("rationale marker: %+v", is)
	}
	cur := e.createFD()
	// update with nil keeps the current rationale
	plan, _, err := e.prep(fdRef, fdInput(), nil, cur)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ExtractRationale(plan.Markdown); got != Rationale(testRationale) {
		t.Errorf("kept rationale = %q", got)
	}
	if !plan.Noop || plan.Create || plan.ExpectedJSON != cur.ContractRevision || plan.ExpectedMarkdown != cur.MarkdownRevision {
		t.Errorf("identical update must be a Noop with the current revisions: %+v", plan)
	}
	// a value replaces it
	plan, _, err = e.prep(fdRef, fdInput(), strp("New rationale"), cur)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ExtractRationale(plan.Markdown); got != "New rationale" || plan.Noop {
		t.Errorf("replaced rationale = %q noop=%v", got, plan.Noop)
	}
	if _, _, err = e.prep(fdRef, fdInput(), strp(""), cur); vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("empty replacement: %v", err)
	}
	// nil on an unbound pair is refused
	e.writeFile(cur.Paths.Markdown, string(cur.Markdown)+"\nhand edit\n")
	unbound := e.load(fdRef)
	if !hasRule(unbound.Issues, "pair_unbound") {
		t.Fatalf("expected pair_unbound: %+v", unbound.Issues)
	}
	_, _, err = e.prep(fdRef, fdInput(), nil, unbound)
	if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "rationale_required" {
		t.Errorf("unbound nil: %+v", is)
	}
	// a rationale acknowledges the edit
	plan, _, err = e.prep(fdRef, fdInput(), strp("Replacement"), unbound)
	if err != nil || plan.ExpectedMarkdown != unbound.MarkdownRevision {
		t.Errorf("acknowledged: %v %+v", err, plan)
	}
	// bound markdown whose rationale cannot be extracted (frontmatter intact, structure gone)
	e.writeFile(cur.Paths.Markdown, string(cur.Markdown))
	other := e.load(fdRef)
	other.Markdown = []byte("---\nid: x\n---\nno heading\n")
	other.FD.Markdown.SHA256 = sha256Hex(other.Markdown)
	_, _, err = e.prep(fdRef, fdInput(), nil, other)
	if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "rationale_required" {
		t.Errorf("unextractable: %+v", is)
	}
	// ref mismatch and unloadable current pair
	if _, _, err = e.prep(sddRef, sddInput(), strp("x"), cur); vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("ref mismatch: %v", err)
	}
}

func TestPrepareInvalidArguments(t *testing.T) {
	e := newEnv(t)
	for _, ref := range []Ref{{Kind: vault.DocFD, FD: "bad"}, {Kind: vault.DocSDD, FD: "FD-1"}, {Kind: "x"}} {
		if _, _, err := e.prep(ref, fdInput(), strp("r"), nil); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("%+v: %v", ref, err)
		}
	}
	// actor and time
	bad := Actor{Kind: "robot", Name: "x"}
	err := e.lock(e.s, func(tx *vault.Tx) error {
		_, _, err := Prepare(context.Background(), tx, e.v, e.checks, fdRef, mustJSONSilent(fdInput()), strp("r"), nil, bad, t0)
		return err
	})
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("bad actor: %v", err)
	}
	// a non-UTC time is recorded in UTC
	loc := time.FixedZone("x", 3600)
	plan := Plan{}
	err = e.lock(e.s, func(tx *vault.Tx) error {
		var perr error
		plan, _, perr = Prepare(context.Background(), tx, e.v, e.checks, fdRef, mustJSONSilent(fdInput()), strp("r"), nil, actorA, time.Date(2026, 12, 5, 11, 0, 0, 0, loc))
		return perr
	})
	if err != nil || !strings.Contains(string(plan.Lifecycle), `"at":"2026-12-05T10:00:00Z"`) {
		t.Errorf("time: %v %s", err, plan.Lifecycle)
	}
	// SDD without a loadable parent
	_, _, err = e.prep(sddRef, sddInput(), strp("r"), nil)
	if is := wantPrecondition(t, err).Details; len(is) == 0 || is[0].Rule != "pair_missing" {
		t.Errorf("no parent: %+v", is)
	}
}

func TestCreateExistingAndLegacy(t *testing.T) {
	e := newEnv(t)
	first := e.createFD()
	lcBefore := e.snapshot(first.Paths.Dir)
	// identical create: Noop, existing pair, no byte or mtime change
	infoBefore := mtimes(t, e, first.Paths.Dir)
	plan, pair, _, err := e.opCreate(e.s, fdRef, fdInput(), testRationale, actorB, t1)
	if err != nil || !plan.Noop || !plan.Create || plan.Lifecycle != nil {
		t.Fatalf("identical create: %v %+v", err, plan)
	}
	if !bytes.Equal(pair.JSON, first.JSON) || !bytes.Equal(pair.Markdown, first.Markdown) {
		t.Error("Noop must return the existing pair")
	}
	if fmt.Sprint(lcBefore) != fmt.Sprint(e.snapshot(first.Paths.Dir)) || fmt.Sprint(infoBefore) != fmt.Sprint(mtimes(t, e, first.Paths.Dir)) {
		t.Error("a Noop create changed bytes or mtimes")
	}
	if !strings.Contains(string(e.readFile(first.Paths.Lifecycle)), `"name":"planner"`) {
		t.Error("lifecycle author changed")
	}
	// different input is a conflict
	d := fdInput()
	d["goal"] = "Another goal."
	_, _, _, err = e.opCreate(e.s, fdRef, d, testRationale, actorA, t0)
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("different input: %v", err)
	}
	// different rationale is a conflict
	_, _, _, err = e.opCreate(e.s, fdRef, fdInput(), "different", actorA, t0)
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("different rationale: %v", err)
	}
	// committed pair without lifecycle: refused with lifecycle_missing
	e.remove(first.Paths.Lifecycle)
	_, _, _, err = e.opCreate(e.s, fdRef, fdInput(), testRationale, actorA, t0)
	if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "lifecycle_missing" {
		t.Errorf("lifecycle_missing: %+v", is)
	}
	// Prepare itself reports it too when LoadForWrite was skipped
	_, _, err = e.prep(fdRef, fdInput(), strp(testRationale), nil)
	if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "lifecycle_missing" {
		t.Errorf("Prepare lifecycle_missing: %+v", is)
	}
	// incomplete folder not resolved by recovery
	e2 := newEnv(t)
	e2.writeFile(".forgia/fd/FD-3fa2/stray.txt", "x")
	_, _, err = e2.prep(fdRef, fdInput(), strp(testRationale), nil)
	if vault.CodeOf(err) != vault.CodeConflict || !strings.Contains(err.Error(), repairRepairCmd) {
		t.Errorf("incomplete folder: %v", err)
	}
	// legacy documents
	for _, name := range []string{"FD-3fa2.md", "FD-3fa2-old-title.md"} {
		e3 := newEnv(t)
		e3.writeFile(".forgia/fd/"+name, "---\nid: FD-3fa2\n---\n")
		_, _, err = e3.prep(fdRef, fdInput(), strp(testRationale), nil)
		if vault.CodeOf(err) != vault.CodeConflict {
			t.Errorf("legacy %s: %v", name, err)
		}
	}
	e4 := newEnv(t)
	e4.writeFile(".forgia/fd/FD-3fa20-x.md", "x") // a different FD whose ID merely starts the same
	e4.writeFile(".forgia/fd/FD-3fa2.txt", "x")
	if _, _, err = e4.prep(fdRef, fdInput(), strp(testRationale), nil); err != nil {
		t.Errorf("unrelated files must not conflict: %v", err)
	}
}

func mtimes(t *testing.T, e *env, rel string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for k := range e.snapshot(rel) {
		fi, err := osLstat(e, k)
		if err == nil {
			out[k] = fi.ModTime().String()
		}
	}
	return out
}

func TestUpdate(t *testing.T) {
	e := newEnv(t)
	cur := e.createFD()
	lc := e.readFile(cur.Paths.Lifecycle)
	d := fdInput()
	d["goal"] = "A better goal."
	plan, pair, _, err := e.opUpdate(e.s, fdRef, d, nil, actorB, t1)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Create || plan.Noop || plan.Lifecycle != nil || plan.ExpectedJSON != cur.ContractRevision {
		t.Errorf("plan: %+v", plan)
	}
	if !bytes.Equal(lc, e.readFile(cur.Paths.Lifecycle)) {
		t.Error("update touched lifecycle.json")
	}
	got := e.load(fdRef)
	if len(got.Issues) != 0 || got.FD.Goal != "A better goal." || !bytes.Equal(got.JSON, pair.JSON) || !bytes.Equal(got.Markdown, pair.Markdown) {
		t.Errorf("after update: %+v", got.Issues)
	}
	if got.ContractRevision != pair.ContractRevision || got.MarkdownRevision != pair.MarkdownRevision {
		t.Error("returned revisions differ from disk")
	}
	if e.exists(cur.Paths.Pending) {
		t.Error("pending file left behind")
	}
	// the rationale was kept
	if r, _ := ExtractRationale(got.Markdown); r != Rationale(testRationale) {
		t.Errorf("rationale = %q", r)
	}
	// stale expected revision is a conflict and changes nothing
	snap := e.snapshot(".forgia/fd")
	err = e.lock(e.s, func(tx *vault.Tx) error {
		c, _, err := LoadForWrite(context.Background(), tx, e.v, fdRef)
		if err != nil {
			return err
		}
		pl, _, err := Prepare(context.Background(), tx, e.v, e.checks, fdRef, mustJSONSilent(fdInput()), strp("x"), c, actorA, t0)
		if err != nil {
			return err
		}
		pl.ExpectedJSON = cur.ContractRevision // the revision before the first update
		_, err = Commit(context.Background(), tx, pl)
		return err
	})
	if vault.CodeOf(err) != vault.CodeConflict || fmt.Sprint(snap) != fmt.Sprint(e.snapshot(".forgia/fd")) {
		t.Errorf("stale json: %v", err)
	}
	err = e.lock(e.s, func(tx *vault.Tx) error {
		c, _, _ := LoadForWrite(context.Background(), tx, e.v, fdRef)
		pl, _, err := Prepare(context.Background(), tx, e.v, e.checks, fdRef, mustJSONSilent(fdInput()), strp("x"), c, actorA, t0)
		if err != nil {
			return err
		}
		pl.ExpectedMarkdown = cur.MarkdownRevision
		_, err = Commit(context.Background(), tx, pl)
		return err
	})
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("stale markdown: %v", err)
	}
	// update of a pair that is not loadable
	e.writeFile(cur.Paths.JSON, "{")
	_, _, _, err = e.opUpdate(e.s, fdRef, fdInput(), strp("x"), actorA, t0)
	if is := wantPrecondition(t, err).Details; !hasRule(is, "json_invalid") {
		t.Errorf("not loadable: %+v", is)
	}
	// update of a missing pair
	e2 := newEnv(t)
	_, _, _, err = e2.opUpdate(e2.s, fdRef, fdInput(), strp("x"), actorA, t0)
	if is := wantPrecondition(t, err).Details; !hasRule(is, "pair_missing") {
		t.Errorf("missing: %+v", is)
	}
	// an update while a pending file exists is refused by Prepare itself
	e3 := newEnv(t)
	c3 := e3.createFD()
	c3.Pending = true
	_, _, err = e3.prep(fdRef, fdInput(), strp("x"), c3)
	if is := wantPrecondition(t, err).Details; !hasRule(is, "pair_pending") {
		t.Errorf("pending: %+v", is)
	}
	// SDD update with a changed parent keeps working (the parent is reloaded)
	e3.createSDD()
	ds := sddInput()
	ds["goal"] = "Changed."
	if _, _, _, err = e3.opUpdate(e3.s, sddRef, ds, nil, actorA, t0); err != nil {
		t.Errorf("SDD update: %v", err)
	}
	if e3.checks.last.Parent == nil || e3.checks.last.Parent.FD == nil || e3.checks.last.SDD == nil {
		t.Error("SDD candidate must carry the parent FD pair")
	}
}

func TestCommitValidation(t *testing.T) {
	e := newEnv(t)
	err := e.lock(e.s, func(tx *vault.Tx) error {
		_, err := Commit(context.Background(), tx, Plan{})
		return err
	})
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("zero plan: %v", err)
	}
	plan, _, err := e.prep(fdRef, fdInput(), strp(testRationale), nil)
	if err != nil {
		t.Fatal(err)
	}
	bad := plan
	bad.Lifecycle = nil
	err = e.lock(e.s, func(tx *vault.Tx) error { _, err := Commit(context.Background(), tx, bad); return err })
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("create without lifecycle: %v", err)
	}
	cur := e.createFD()
	upd, _, err := e.prep(fdRef, fdInput(), strp("other"), cur)
	if err != nil {
		t.Fatal(err)
	}
	upd.ExpectedJSON = ""
	err = e.lock(e.s, func(tx *vault.Tx) error { _, err := Commit(context.Background(), tx, upd); return err })
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("update without revisions: %v", err)
	}
	// a create plan against an existing folder
	again, _, err := e.prep(fdRef, fdInput(), strp("different"), nil)
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("setup: %v", err)
	}
	_ = again
	stale := plan
	err = e.lock(e.s, func(tx *vault.Tx) error { _, err := Commit(context.Background(), tx, stale); return err })
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("create over an existing pair: %v", err)
	}
	// a Noop plan whose files changed in the meantime
	noop, _, err := e.prep(fdRef, fdInput(), nil, cur)
	if err != nil || !noop.Noop {
		t.Fatalf("setup noop: %v", err)
	}
	other := fdInput()
	other["goal"] = "moved on"
	if _, _, _, err = e.opUpdate(e.s, fdRef, other, nil, actorA, t0); err != nil {
		t.Fatal(err)
	}
	err = e.lock(e.s, func(tx *vault.Tx) error { _, err := Commit(context.Background(), tx, noop); return err })
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("stale Noop: %v", err)
	}
}

func TestCommitAfterRecoveryIsConflict(t *testing.T) {
	e := newEnv(t)
	cur := e.createFD()
	// a stale plan, computed before a crash
	d := fdInput()
	d["goal"] = "Changed by the crashed update."
	var stale Plan
	err := e.lock(e.s, func(tx *vault.Tx) error {
		var perr error
		stale, _, perr = Prepare(context.Background(), tx, e.v, e.checks, fdRef, mustJSONSilent(d), nil, cur, actorA, t0)
		return perr
	})
	if err != nil {
		t.Fatal(err)
	}
	// the crashed update leaves J new, P present, M old (crash after Replace)
	hit := 0
	hook := func(point string) error {
		if point == "replace.after_rename" {
			hit++
			return errHook
		}
		return nil
	}
	_, _, _, err = e.opUpdate(e.reopenHooked(hook), fdRef, d, nil, actorA, t0)
	if !errors.Is(err, errHook) || hit != 1 {
		t.Fatalf("crash not injected: %v", err)
	}
	// Commit with the stale plan recovers (rolls forward) and refuses to write
	err = e.lock(e.reopen(), func(tx *vault.Tx) error {
		_, err := Commit(context.Background(), tx, stale)
		return err
	})
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("Commit after recovery: %v", err)
	}
	got := e.load(fdRef)
	if len(got.Issues) != 0 || got.FD.Goal != "Changed by the crashed update." || got.Pending {
		t.Errorf("state after recovery: %+v", got.Issues)
	}
}

func (e *env) reopenHooked(h vault.FaultHook) *vault.Store { return e.reopen().WithFaultHook(h) }

func TestConcurrentUpdatesHaveOneWinner(t *testing.T) {
	e := newEnv(t)
	cur := e.createFD()
	stores := []*vault.Store{e.reopen(), e.reopen()}
	var wg sync.WaitGroup
	results := make([]error, len(stores))
	for i := range stores {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := fdInput()
			d["goal"] = fmt.Sprintf("goal from writer %d", i)
			results[i] = stores[i].WithLock(context.Background(), func(tx *vault.Tx) error {
				c, _, err := LoadForWrite(context.Background(), tx, e.v, fdRef)
				if err != nil {
					return err
				}
				// both callers hold the revision they saw before: cur
				if c.ContractRevision != cur.ContractRevision {
					return vault.Errorf(vault.CodeConflict, "revision mismatch")
				}
				pl, _, err := Prepare(context.Background(), tx, e.v, &fakeChecks{}, fdRef, mustJSONSilent(d), nil, c, actorA, t0)
				if err != nil {
					return err
				}
				_, err = Commit(context.Background(), tx, pl)
				return err
			})
		}()
	}
	wg.Wait()
	winners, conflicts := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			winners++
		case vault.CodeOf(err) == vault.CodeConflict:
			conflicts++
		default:
			t.Errorf("unexpected: %v", err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("winners=%d conflicts=%d (%v)", winners, conflicts, results)
	}
	got := e.load(fdRef)
	if len(got.Issues) != 0 {
		t.Errorf("state invalid: %+v", got.Issues)
	}
	// and the plan-level guard: two plans prepared from the same pair, second commit conflicts
	var p1, p2 Plan
	prepare := func(goal string) Plan {
		var pl Plan
		d := fdInput()
		d["goal"] = goal
		err := e.lock(e.s, func(tx *vault.Tx) error {
			c, _, err := LoadForWrite(context.Background(), tx, e.v, fdRef)
			if err != nil {
				return err
			}
			pl, _, err = Prepare(context.Background(), tx, e.v, &fakeChecks{}, fdRef, mustJSONSilent(d), nil, c, actorA, t0)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	p1, p2 = prepare("one"), prepare("two")
	commit := func(pl Plan) error {
		return e.lock(e.reopen(), func(tx *vault.Tx) error { _, err := Commit(context.Background(), tx, pl); return err })
	}
	if err := commit(p1); err != nil {
		t.Fatal(err)
	}
	if err := commit(p2); vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("second commit with the same expected revision: %v", err)
	}
	if got := e.load(fdRef); len(got.Issues) != 0 || got.FD.Goal != "one" {
		t.Errorf("final state: %+v", got.Issues)
	}
}

// TestStage9DocumentTooLarge reaches the final-validation size branch: the
// input is under the limit because it omits the computed fields, and the
// completed document is over it.
func TestStage9DocumentTooLarge(t *testing.T) {
	e := newEnv(t)
	in := fdInput()
	mk := func(pad []string) []byte {
		in["extensions"] = obj{"example.org": obj{"pad": pad}}
		return mustJSONSilent(in)
	}
	var pad []string
	raw := mk(pad)
	for len(raw)+1100 < MaxContractBytes {
		pad = append(pad, strings.Repeat("x", 1000))
		raw = mk(pad)
	}
	// top up to land within 20 bytes of the limit
	last := MaxContractBytes - 20 - len(raw) - 4
	if last > 0 {
		pad = append(pad, strings.Repeat("y", last))
		raw = mk(pad)
	}
	if len(raw) > MaxContractBytes || len(raw) < MaxContractBytes-60 {
		t.Fatalf("input size %d is not just below %d", len(raw), MaxContractBytes)
	}
	_, _, err := e.prep(fdRef, raw, strp(testRationale), nil)
	found := false
	for _, i := range wantPrecondition(t, err).Details {
		if i.Rule == "document_too_large" && i.Path == fdRef.Paths().JSON {
			found = true
		}
	}
	if !found {
		t.Fatalf("want document_too_large at the JSON path: %v", err)
	}
}

func TestActorNameUnicodeWhitespace(t *testing.T) {
	e := newEnv(t)
	prepWith := func(name string) error {
		return e.lock(e.s, func(tx *vault.Tx) error {
			_, _, err := Prepare(context.Background(), tx, e.v, e.checks, fdRef, mustJSONSilent(fdInput()), strp("r"), nil,
				Actor{Kind: "agent", Name: name}, t0)
			return err
		})
	}
	for _, name := range []string{"planner ", " planner", "planner ", "planner　", "planner\u0085"} {
		if err := prepWith(name); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("%q: %v", name, err)
		}
	}
	if err := prepWith("a b c"); err != nil {
		t.Errorf("inner whitespace: %v", err)
	}
}
