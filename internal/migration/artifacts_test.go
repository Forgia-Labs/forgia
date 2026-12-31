package migration

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-002: architecture files and contexts (cases R-01 to R-09). Case
// R-10, the equality of the validation-only wrapper with the write methods,
// is in internal/vault/artifacts_validate_test.go.

// authored holds valid authored bytes of the six architecture files.
var authored = map[string]string{
	"architecture/constraints.yaml":          "constraints:\n  - name: budget\n    type: budget\n    description: Fixed budget.\n    impact: Small team.\n",
	"architecture/containers.yaml":           "containers:\n  - name: api\n    technology: Go\n    description: Serves the API.\n    bounded_context: billing\n    ports: [\"8080\"]\n    depends_on: []\n",
	"architecture/glossary.yaml":             "terms:\n  - term: invoice\n    meaning: A request for payment.\n",
	"architecture/quality-attributes.yaml":   "attributes:\n  - name: latency\n    description: Response time.\n    target: p99 < 200ms\n    priority: high\n    rationale: Interactive use.\n",
	"architecture/system-context.yaml":       "name: Billing\ndescription: Sends invoices.\nactors:\n  - name: Clerk\n    type: person\n    description: Issues invoices.\n    interactions:\n      - target: api\n        protocol: http\n        description: creates invoices\n",
	"architecture/technology-decisions.yaml": "decisions:\n  - id: TD-001\n    title: Go\n    status: accepted\n    date: 2026-01-01\n    context: One binary.\n    decision: Use Go.\n    alternatives: []\n    consequences: []\n",
}

func contextDoc(name string) string {
	return "name: " + name + "\nresponsibilities:\n  - issue and track invoices\n"
}

func writeArchitecture(t *testing.T, root string) {
	t.Helper()
	for rel, content := range authored {
		write(t, root, ".forgia/"+rel, content)
	}
}

func placeholder(t *testing.T, rel string) string {
	t.Helper()
	data, err := fs.ReadFile(forgia.VaultTemplateFS(), rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func recoveredKinds(p *Plan, kind string) []string {
	var out []string
	for _, r := range p.Recover {
		if r.Kind == kind {
			for _, f := range r.Files {
				out = append(out, f.Path)
			}
		}
	}
	return out
}

func TestSixValidArchitectureFilesAreRecovered(t *testing.T) { // R-01
	root := newScaffold(t)
	writeArchitecture(t, root)
	p := mustPlan(t, root)
	wantEnabled(t, p)
	var want []string
	for _, rel := range vault.ArchitecturePaths {
		want = append(want, ".forgia/"+rel)
		r := wantRecovered(t, p, "architecture", ".forgia/"+rel)
		if len(r.Files) != 1 || r.Files[0].SHA256 != vault.Revision([]byte(authored[rel])) {
			t.Fatalf("%s: %+v", rel, r)
		}
		if scaffoldAt(p, ".forgia/"+rel) != nil {
			t.Fatalf("%s is recovered and scaffolded", rel)
		}
	}
	if got := recoveredKinds(p, "architecture"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("recovered architecture files %v, want %v", got, want)
	}
	// Each recovered file passes the write validation of architecture_write.
	for _, rel := range vault.ArchitecturePaths {
		if err := vault.ValidateArchitectureContent(rel, []byte(authored[rel])); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
	}
}

func TestEachArchitectureFileIsJudgedOnItsOwn(t *testing.T) { // R-02
	invalid := map[string]string{
		"architecture/constraints.yaml":          "constraints: not-a-sequence\n",
		"architecture/containers.yaml":           "containers:\n  - name: 7\n",
		"architecture/glossary.yaml":             "words: []\n",
		"architecture/quality-attributes.yaml":   "attributes:\n  - name: a\n    name: b\n",
		"architecture/system-context.yaml":       "name: only a name\n",
		"architecture/technology-decisions.yaml": "- not\n- a mapping\n",
	}
	for _, rel := range vault.ArchitecturePaths {
		t.Run("rejected "+rel, func(t *testing.T) {
			root := newScaffold(t)
			writeArchitecture(t, root)
			write(t, root, ".forgia/"+rel, invalid[rel])
			if err := vault.ValidateArchitectureContent(rel, []byte(invalid[rel])); vault.CodeOf(err) != vault.CodeInvalidInput {
				t.Fatalf("the fixture is not rejected by the write validation: %v", err)
			}
			p := mustPlan(t, root)
			wantEnabled(t, p)
			m := wantManual(t, p, ".forgia/"+rel, ReasonArchitectureInvalid)
			if m.Kind != "architecture" || m.Detail == "" {
				t.Fatalf("%+v", m)
			}
			// The new vault holds the scaffold placeholder for that slot.
			if s := scaffoldAt(p, ".forgia/"+rel); s == nil || s.Reason != "replaces_different" || s.SHA256 != vault.Revision([]byte(placeholder(t, rel))) {
				t.Fatalf("placeholder of the rejected slot: %+v", s)
			}
			if got := recoveredKinds(p, "architecture"); len(got) != 5 || contains(got, ".forgia/"+rel) {
				t.Fatalf("recovered %v", got)
			}
		})
	}
	t.Run("one equal to its placeholder", func(t *testing.T) {
		root := newScaffold(t)
		writeArchitecture(t, root)
		write(t, root, ".forgia/architecture/glossary.yaml", placeholder(t, "architecture/glossary.yaml"))
		p := mustPlan(t, root)
		// The placeholder slot needs no recovery: neither recovered, nor
		// manual, nor a new scaffold file.
		if recoveredFile(p, ".forgia/architecture/glossary.yaml") != nil || manualAt(p, ".forgia/architecture/glossary.yaml") != nil || scaffoldAt(p, ".forgia/architecture/glossary.yaml") != nil {
			t.Fatal("a slot equal to its placeholder needs no recovery")
		}
		if got := recoveredKinds(p, "architecture"); len(got) != 5 {
			t.Fatalf("recovered %v", got)
		}
	})
	t.Run("missing, not regular, oversize", func(t *testing.T) {
		root := newScaffold(t)
		writeArchitecture(t, root)
		remove(t, root, ".forgia/architecture/glossary.yaml")
		remove(t, root, ".forgia/architecture/constraints.yaml")
		if err := os.Symlink(filepath.Join(root, ".forgia", "architecture", "containers.yaml"), filepath.Join(root, ".forgia", "architecture", "constraints.yaml")); err != nil {
			t.Fatal(err)
		}
		write(t, root, ".forgia/architecture/quality-attributes.yaml", "# "+strings.Repeat("x", vault.MaxArtifactBytes)+"\n"+authored["architecture/quality-attributes.yaml"])
		p, err := buildWith(t, root, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if s := scaffoldAt(p, ".forgia/architecture/glossary.yaml"); s == nil || s.Reason != "new" {
			t.Fatalf("missing slot: %+v", s)
		}
		wantManual(t, p, ".forgia/architecture/constraints.yaml", ReasonArchitectureInvalid)
		wantManual(t, p, ".forgia/architecture/quality-attributes.yaml", ReasonArchitectureInvalid)
		if got := recoveredKinds(p, "architecture"); len(got) != 3 {
			t.Fatalf("recovered %v", got)
		}
	})
}

func TestLegacyArchitectureIsManualAndChangesNoSlot(t *testing.T) { // R-03
	root := newScaffold(t)
	writeArchitecture(t, root)
	write(t, root, ".forgia/architecture/system.yaml", "system:\n  name: Legacy\n")
	write(t, root, ".forgia/architecture/contexts/billing.yaml", "name: billing\n")
	write(t, root, ".forgia/architecture/contexts/empty.yaml", "  \n")
	p := mustPlan(t, root)
	wantEnabled(t, p)
	m := wantManual(t, p, ".forgia/architecture/system.yaml", ReasonLegacyArchitecture)
	if m.BackupPath != "forgia/architecture/system.yaml" {
		t.Fatalf("%+v", m)
	}
	wantManual(t, p, ".forgia/architecture/contexts/billing.yaml", ReasonLegacyArchitecture)
	if c := category(p, CategoryLegacyArchitecture); c == nil || *c.Count != 1 || c.Paths[0] != ".forgia/architecture/contexts/empty.yaml" {
		t.Fatalf("an empty legacy file is only counted: %+v", c)
	}
	if got := recoveredKinds(p, "architecture"); len(got) != 6 {
		t.Fatalf("the legacy files changed the judgement of the six: %v", got)
	}
	wantNotRecovered(t, p, ".forgia/architecture/system.yaml", ".forgia/architecture/contexts/billing.yaml")
}

func TestContextNamedByTheRecoveredContainers(t *testing.T) { // R-04
	root := newScaffold(t)
	writeArchitecture(t, root) // containers.yaml names the bounded context "billing"
	write(t, root, ".forgia/contexts/billing.yaml", contextDoc("billing"))
	p := mustPlan(t, root)
	r := wantRecovered(t, p, "context", ".forgia/contexts/billing.yaml")
	if r.ID != "billing" || r.Files[0].SHA256 != vault.Revision([]byte(contextDoc("billing"))) {
		t.Fatalf("%+v", r)
	}
	wantRecovered(t, p, "architecture", ".forgia/architecture/containers.yaml")
}

// pinning returns an edit that adds guidelines to a contract input.
func pinning(paths ...string) func(doc map[string]any) {
	return func(doc map[string]any) {
		var list []any
		for _, p := range paths {
			list = append(list, testfixture.Guideline(p))
		}
		doc["guidelines"] = list
	}
}

func TestContextNamedOnlyByARecoveredContract(t *testing.T) { // R-05
	t.Run("guideline path of the FD", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/contexts/billing.yaml", contextDoc("billing"))
		testfixture.NewPaired(t, root).Family("FD-001", pinning(".forgia/contexts/billing.yaml"), nil, nil)
		p := mustPlan(t, root)
		wantRecovered(t, p, "fd-family", ".forgia/fd/FD-001/FD-001.json")
		wantRecovered(t, p, "context", ".forgia/contexts/billing.yaml")
	})
	t.Run("guideline path of an SDD", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/contexts/ledger.yaml", contextDoc("ledger"))
		testfixture.NewPaired(t, root).Family("FD-001", nil, pinning(".forgia/contexts/ledger.yaml"), nil)
		p := mustPlan(t, root)
		wantRecovered(t, p, "fd-family", ".forgia/fd/FD-001/sdd/SDD-001/SDD-001.json")
		wantRecovered(t, p, "context", ".forgia/contexts/ledger.yaml")
	})
	// An input path. The published contract schemas fix the inputs of an FD
	// to the constitution pin and those of an SDD to three pins, so a stored
	// contract that validates cannot hold another file input: the reference
	// rule is exercised directly, and the stored form is shown to be refused
	// by the existing validation in TestInputReferences (case F-10).
	t.Run("input path, by the reference rule", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/contexts/billing.yaml", contextDoc("billing"))
		sum := vault.Revision([]byte(contextDoc("billing")))
		b := ruleBuilder(t, root)
		f := &family{id: "FD-001", layout: layoutPaired, dir: ".forgia/fd/FD-001", contexts: map[string]bool{}}
		m := &member{id: "FD-001", kind: "fd", form: formPairedFD, path: f.dir}
		f.members = []*member{m}
		b.pins(f, m, "contract", nil, []contract.Pin{{Ref: "file:.forgia/contexts/billing.yaml", SHA256: sum}})
		if len(m.faults) != 0 || !f.contexts["billing"] {
			t.Fatalf("an input path on a valid context with the pinned digest must hold and name the context: %+v", m.faults)
		}
		b.settle(f)
		if err := b.recoverContexts(); err != nil {
			t.Fatal(err)
		}
		if r := recoveredFile(b.plan, ".forgia/contexts/billing.yaml"); r == nil || r.Kind != "context" {
			t.Fatalf("the context named by an input path is not recovered: %+v", b.plan.Recover)
		}
	})
}

// ruleBuilder runs the plan steps of root up to the judgement of contexts
// and returns the builder, so that a test can apply one reference rule.
func ruleBuilder(t *testing.T, root string) *builder {
	t.Helper()
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	b := &builder{ctx: context.Background(), s: store, disp: map[string]string{}, present: map[string]string{}, owner: map[string]string{},
		opts: Options{Template: forgia.VaultTemplateFS(), Kit: testfixture.MigrationKit(t, store)},
		plan: &Plan{Schema: SchemaPlan}}
	if b.g, err = store.Policy(); err != nil {
		t.Fatal(err)
	}
	for _, step := range []func() error{b.loadTemplate, b.inventory, b.policyReport, b.ignoreRule, b.baseFiles, b.scaffoldFiles, b.architecture, b.contexts} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	b.fams = familyState{legacy: map[string][]*member{}, paired: map[string]bool{}, nested: map[string][]*member{},
		rootClaims: map[string]map[string]string{}, threat: map[string]string{}, namedContexts: map[string]bool{}, support: map[string]bool{}}
	return b
}

func TestContextThatNothingRecoveredNames(t *testing.T) { // R-06
	root := newScaffold(t)
	write(t, root, ".forgia/contexts/billing.yaml", contextDoc("billing"))
	write(t, root, ".forgia/contexts/orphan.yaml", contextDoc("orphan"))
	// The only family that pins billing is manual: it also pins a Dev Guide file.
	testfixture.NewPaired(t, root).Family("FD-001", pinning(".forgia/contexts/billing.yaml", ".forgia/dev-guide/review-process.md"), nil, nil)
	p := mustPlan(t, root)
	wantManual(t, p, ".forgia/fd/FD-001", ReasonPinsToRebuild)
	m := wantManual(t, p, ".forgia/contexts/billing.yaml", ReasonContextUnreferenced)
	if m.ID != "billing" || m.Kind != "context" {
		t.Fatalf("%+v", m)
	}
	wantManual(t, p, ".forgia/contexts/orphan.yaml", ReasonContextUnreferenced)
	if len(recoveredKinds(p, "context")) != 0 {
		t.Fatalf("recovered contexts: %v", recoveredKinds(p, "context"))
	}
	// The placeholder containers.yaml names no context either.
	if recoveredFile(p, ".forgia/architecture/containers.yaml") != nil {
		t.Fatal("the placeholder containers.yaml is recovered")
	}
}

func TestInvalidContextAndTheFamilyThatPinsIt(t *testing.T) { // R-07
	cases := map[string]struct{ file, content string }{
		"fails the write validation": {"billing.yaml", "name: billing\n"},
		"name differs from the file": {"billing.yaml", contextDoc("ledger")},
		"breaks the name rule":       {"Billing_V2.yaml", contextDoc("Billing_V2")},
		"not UTF-8":                  {"billing.yaml", "name: billing\nresponsibilities: [\"\xff\"]\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			writeArchitecture(t, root) // containers.yaml names billing: a name alone does not recover an invalid context
			path := ".forgia/contexts/" + tc.file
			write(t, root, path, tc.content)
			stem := strings.TrimSuffix(tc.file, ".yaml")
			if err := vault.ValidateContextContent(stem, []byte(tc.content)); vault.CodeOf(err) != vault.CodeInvalidInput {
				t.Fatalf("the fixture is not rejected by the write validation of context_write: %v", err)
			}
			testfixture.NewPaired(t, root).Family("FD-001", pinning(path), nil, nil)
			p := mustPlan(t, root)
			wantManual(t, p, path, ReasonContextInvalid)
			m := wantManual(t, p, ".forgia/fd/FD-001", ReasonPinsToRebuild)
			if !strings.Contains(m.Detail, "guideline "+path) {
				t.Fatalf("the pin is not named: %s", m.Detail)
			}
			wantManual(t, p, ".forgia/fd/FD-001/sdd/SDD-001", ReasonPinsToRebuild)
			wantNotRecovered(t, p, path, ".forgia/fd/FD-001/FD-001.json")
		})
	}
}

func TestContextsNamedOnlyByARejectedContainersFile(t *testing.T) { // R-08
	root := newScaffold(t)
	writeArchitecture(t, root)
	// Rejected: bounded_context must be a string. The name is still there.
	write(t, root, ".forgia/architecture/containers.yaml", "containers:\n  - name: api\n    bounded_context: billing\n    ports: {}\n")
	write(t, root, ".forgia/contexts/billing.yaml", contextDoc("billing"))
	p := mustPlan(t, root)
	wantManual(t, p, ".forgia/architecture/containers.yaml", ReasonArchitectureInvalid)
	wantManual(t, p, ".forgia/contexts/billing.yaml", ReasonContextUnreferenced)
	wantNotRecovered(t, p, ".forgia/contexts/billing.yaml", ".forgia/architecture/containers.yaml")
}

func TestContextThatTheOldIgnoreFileExcluded(t *testing.T) { // R-09
	root := newScaffold(t)
	writeArchitecture(t, root)
	write(t, root, ".forgia/contexts/billing.yaml", contextDoc("billing"))
	write(t, root, ".forgia/contexts/ledger.yaml", contextDoc("ledger"))
	testfixture.NewPaired(t, root).Family("FD-001", pinning(".forgia/contexts/billing.yaml"), nil, nil)
	testfixture.NewPaired(t, root).Family("FD-002", pinning(".forgia/contexts/ledger.yaml"), nil, nil)
	recoverable := mustPlan(t, root)
	wantRecovered(t, recoverable, "context", ".forgia/contexts/billing.yaml")
	wantRecovered(t, recoverable, "fd-family", ".forgia/fd/FD-001/FD-001.json")

	// The old ignore file excludes the context. Only a custom file can do
	// that, and a custom file that is carried exposes nothing; this one is not
	// carried (it lacks the lock paths), so the item is judged against the
	// template, which the repair names.
	write(t, root, ignoreRelPath, "contexts/billing.yaml\n")
	p := mustPlan(t, root)
	wantBlocked(t, p, RuleIgnoreBlocksResume)
	wantManual(t, p, ".forgia/contexts/billing.yaml", ReasonIgnoreWouldExpose)
	m := wantManual(t, p, ".forgia/fd/FD-001", ReasonPinsToRebuild)
	if !strings.Contains(m.Detail, "guideline .forgia/contexts/billing.yaml") {
		t.Fatalf("the pin is not named: %s", m.Detail)
	}
	wantNotRecovered(t, p, ".forgia/contexts/billing.yaml", ".forgia/fd/FD-001/FD-001.json")
	// The rule was applied before references were judged (N4): the other
	// context and the family that pins it are unaffected.
	wantRecovered(t, p, "context", ".forgia/contexts/ledger.yaml")
	wantRecovered(t, p, "fd-family", ".forgia/fd/FD-002/FD-002.json")

	// The same custom file with the lock paths is carried: nothing is exposed.
	write(t, root, ignoreRelPath, "/.authoring.lock\n/archive/.archive.lock\ncontexts/billing.yaml\n")
	p = mustPlan(t, root)
	wantEnabled(t, p)
	wantRecovered(t, p, "context", ".forgia/contexts/billing.yaml")

	// policy_denied and nested_ignore_file are applied before references too.
	denied := newScaffold(t)
	write(t, denied, ".forgia/contexts/billing.yaml", contextDoc("billing"))
	testfixture.NewPaired(t, denied).Family("FD-001", pinning(".forgia/contexts/billing.yaml"), nil, nil)
	write(t, denied, policyRel, denyPolicy([]string{"**/billing.yaml"}, nil))
	p = mustPlan(t, denied)
	wantManual(t, p, ".forgia/contexts/billing.yaml", ReasonPolicyDenied)
	wantNotRecovered(t, p, ".forgia/fd/FD-001/FD-001.json")

	nested := newScaffold(t)
	write(t, nested, ".forgia/contexts/billing.yaml", contextDoc("billing"))
	testfixture.NewPaired(t, nested).Family("FD-001", pinning(".forgia/contexts/billing.yaml"), nil, nil)
	write(t, nested, ".forgia/contexts/.gitignore", "drafts/\n")
	p = mustPlan(t, nested)
	wantManual(t, p, ".forgia/contexts/billing.yaml", ReasonNestedIgnoreFile)
	wantManual(t, p, ".forgia/fd/FD-001", ReasonPinsToRebuild)
}
