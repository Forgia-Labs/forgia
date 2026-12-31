package migration

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-002: the ignore file of the new vault (cases N-01 to N-07 and
// N-09). The patterns are judged by the evaluator of internal/steering, which
// SDD-001 owns and tests against git check-ignore (case N-08).

const ignoreRelPath = ".forgia/.gitignore"

func templateIgnore(t *testing.T) string {
	t.Helper()
	data, err := fs.ReadFile(forgia.VaultTemplateFS(), ".gitignore")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAbsentIgnoreFileGetsTheTemplate(t *testing.T) { // N-01
	root := newScaffold(t)
	remove(t, root, ignoreRelPath)
	p := mustPlan(t, root)
	wantEnabled(t, p)
	g := p.Gitignore
	if g.Kind != "absent" || g.Action != "template" || g.Variant != "" || g.SHA256 != "" || len(g.Narrowed) != 0 || len(g.OwnedFiles) != 0 || len(g.Lines) != 0 {
		t.Fatalf("gitignore: %+v", g)
	}
	s := scaffoldAt(p, ignoreRelPath)
	if s == nil || s.Reason != "new" || s.SHA256 != vault.Revision([]byte(templateIgnore(t))) {
		t.Fatalf("the template is not scaffolded as a new file: %+v", s)
	}
	if carried(p, ignoreRelPath) {
		t.Fatal("an absent file is carried")
	}
}

func TestGeneratedIgnoreVariantsGetTheTemplate(t *testing.T) { // N-02
	cases := map[string]struct {
		content, sha256, variant string
		narrowed                 []Narrowed
	}{
		"three lines, v0.7.0": {testfixture.ThreeLineIgnore, "36e87883fac68545b31db95ab0996a9b16e2da7eb9e0e459a757477826780d3d", steering.VaultIgnoreVariantV070,
			[]Narrowed{{"logs/", "/logs/"}, {"run/", "/run/"}}},
		"five lines, v0.8.0 to v0.9.1": {testfixture.FiveLineIgnore, "7c44ce6781e5b2f98e37f5aebb4911d609a9ee449f556377779e4ece1d10f6f6", steering.VaultIgnoreVariantV080,
			[]Narrowed{{"logs/", "/logs/"}, {"run/", "/run/"}, {"*.pid", "/*.pid"}, {".beads/", "/.beads/"}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := vault.Revision([]byte(tc.content)); got != tc.sha256 {
				t.Fatalf("the fixture is not the generated variant: %s", got)
			}
			root := newScaffold(t)
			write(t, root, ignoreRelPath, tc.content)
			p := mustPlan(t, root)
			wantEnabled(t, p)
			g := p.Gitignore
			if g.Kind != "generated" || g.Action != "template" || g.Variant != tc.variant || g.SHA256 != tc.sha256 {
				t.Fatalf("gitignore: %+v", g)
			}
			if fmt.Sprint(g.Narrowed) != fmt.Sprint(tc.narrowed) {
				t.Fatalf("narrowed %+v, want %+v", g.Narrowed, tc.narrowed)
			}
			if s := scaffoldAt(p, ignoreRelPath); s == nil || s.Reason != "replaces_different" || s.SHA256 != vault.Revision([]byte(templateIgnore(t))) {
				t.Fatalf("scaffold %+v", s)
			}
			if carried(p, ignoreRelPath) || len(g.OwnedFiles) != 0 {
				t.Fatalf("a generated file is carried: %+v", g)
			}
		})
	}
	t.Run("the template itself", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ignoreRelPath, templateIgnore(t))
		p := mustPlan(t, root)
		wantEnabled(t, p)
		if g := p.Gitignore; g.Kind != "template" || g.Action != "template" || len(g.Narrowed) != 0 {
			t.Fatalf("gitignore: %+v", g)
		}
		if scaffoldAt(p, ignoreRelPath) != nil || carried(p, ignoreRelPath) {
			t.Fatal("the template is an identity: neither scaffolded nor carried")
		}
	})
}

func TestGeneratedVariantWithOneMoreSpaceIsCustom(t *testing.T) { // N-03
	for name, content := range map[string]string{
		"trailing space on a line":    strings.Replace(testfixture.FiveLineIgnore, "run/\n", "run/ \n", 1),
		"trailing space at the end":   testfixture.FiveLineIgnore + " ",
		"three lines, trailing space": strings.Replace(testfixture.ThreeLineIgnore, "logs/\n", "logs/ \n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			write(t, root, ignoreRelPath, content)
			p := mustPlan(t, root)
			if g := p.Gitignore; g.Kind != "custom" || g.Variant != "" || len(g.Narrowed) != 0 {
				t.Fatalf("gitignore: %+v", g)
			}
			// As a custom file it does not exclude the lock paths, so it is not
			// carried and never replaced.
			wantBlocked(t, p, RuleIgnoreBlocksResume)
			if scaffoldAt(p, ignoreRelPath) != nil || carried(p, ignoreRelPath) {
				t.Fatal("a blocking custom file is neither replaced nor carried")
			}
		})
	}
}

const carriedCustomIgnore = "# Our ignore file\n/.authoring.lock\n/archive/.archive.lock\n*.tmp\nnotes/private/\n"

func TestCustomIgnoreFileIsCarriedWithAnOwnedFile(t *testing.T) { // N-04
	root := newScaffold(t)
	write(t, root, ignoreRelPath, carriedCustomIgnore)
	p := mustPlan(t, root)
	wantEnabled(t, p)
	g := p.Gitignore
	if g.Kind != "custom" || g.Action != "carry" || g.SHA256 != vault.Revision([]byte(carriedCustomIgnore)) || len(g.Lines) != 0 {
		t.Fatalf("gitignore: %+v", g)
	}
	if len(g.OwnedFiles) != 1 || g.OwnedFiles[0] != ".forgia/steering/.gitignore" {
		t.Fatalf("owned files: %v", g.OwnedFiles)
	}
	// N2: below that directory the owned file also re-includes names that the
	// project excluded everywhere, and the directory did not exist before.
	for _, want := range []string{".forgia/steering/.gitignore", "re-includes every path below .forgia/steering/", "excludes everywhere", "did not exist before the migration", "not edited"} {
		if !strings.Contains(g.Statement, want) {
			t.Errorf("the statement lacks %q: %s", want, g.Statement)
		}
	}
	// Carried byte-identical: in carry with the digest of the file, and not
	// replaced by a scaffold file.
	found := false
	for _, c := range p.Carry {
		if c.Path == ignoreRelPath {
			found = c.SHA256 == digestOf(t, root, ignoreRelPath)
		}
	}
	if !found || scaffoldAt(p, ignoreRelPath) != nil {
		t.Fatalf("the custom file is not an identity carry: %+v", p.Carry)
	}
	if s := scaffoldAt(p, ".forgia/steering/.gitignore"); s == nil || s.Reason != "new" {
		t.Fatalf("the owned file is not listed as a new file: %+v", p.Scaffold)
	}
	// Nothing becomes exposed with a carried file: a family below a pattern of
	// the custom file is recovered.
	write(t, root, ".forgia/fd/FD-001-feature.tmp.md", testfixture.LegacyFD("FD-001", "closed"))
	p = mustPlan(t, root)
	wantRecovered(t, p, "fd-family", ".forgia/fd/FD-001-feature.tmp.md")
}

func TestCustomIgnoreFileThatBlocksAResume(t *testing.T) { // N-05
	base := "/.authoring.lock\n/archive/.archive.lock\n"
	cases := map[string]struct {
		content string
		lines   []Line
		detail  string
	}{
		"missing the vault lock":           {"# custom\n/archive/.archive.lock\n", nil, ".authoring.lock is not excluded"},
		"missing the archive lock":         {"/.authoring.lock\n", nil, "archive/.archive.lock is not excluded"},
		"re-including a lock":              {base + "!/.authoring.lock\n", []Line{{3, "!/.authoring.lock"}}, "re-includes it"},
		"excluding steering.toml":          {base + "*.toml\n", []Line{{3, "*.toml"}}, "excludes steering.toml"},
		"excluding migration.json":         {base + "\n/migration.json\n", []Line{{4, "/migration.json"}}, "excludes migration.json"},
		"excluding the completion file":    {base + "migration-complete.json  \n", []Line{{3, "migration-complete.json  "}}, "excludes migration-complete.json"},
		"excluding the steering directory": {base + "# packages\nsteering/\n", []Line{{4, "steering/"}}, "excludes steering/"},
		"excluding both new files":         {base + "migration*.json\n", []Line{{3, "migration*.json"}}, "excludes migration.json"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			write(t, root, ignoreRelPath, tc.content)
			before := projectTree(t, root)
			p := mustPlan(t, root)
			b := wantBlocked(t, p, RuleIgnoreBlocksResume)
			if b.Path != ignoreRelPath || !strings.Contains(b.Detail, tc.detail) || len(p.BlockedBy) != 1 {
				t.Fatalf("blocked by %+v", p.BlockedBy)
			}
			if fmt.Sprint(b.Lines) != fmt.Sprint(tc.lines) || fmt.Sprint(p.Gitignore.Lines) != fmt.Sprint(tc.lines) {
				t.Fatalf("lines %+v / %+v, want %+v", b.Lines, p.Gitignore.Lines, tc.lines)
			}
			if g := p.Gitignore; g.Kind != "custom" || g.Action != "blocked" || len(g.OwnedFiles) != 0 {
				t.Fatalf("gitignore: %+v", g)
			}
			// The custom file is never replaced, merged or edited.
			if scaffoldAt(p, ignoreRelPath) != nil || carried(p, ignoreRelPath) {
				t.Fatal("a blocking custom file is neither replaced nor carried")
			}
			if projectTree(t, root) != before {
				t.Fatal("the plan changed the project")
			}
		})
	}
}

func TestPairedFolderWithRunFilesWouldBeExposed(t *testing.T) { // N-06
	root := newScaffold(t) // the five-line variant: run/ is excluded at any depth
	pairedFamily(t, root, "FD-001")
	clean := mustPlan(t, root)
	wantRecovered(t, clean, "fd-family", ".forgia/fd/FD-001/FD-001.json")

	write(t, root, ".forgia/fd/FD-001/sdd/SDD-001/run/output.txt", "run output\n")
	write(t, root, ".forgia/fd/FD-001/sdd/SDD-001/run/deep/trace.log", "trace\n")
	p := mustPlan(t, root)
	wantEnabled(t, p)
	m := wantManual(t, p, ".forgia/fd/FD-001/sdd/SDD-001", ReasonIgnoreWouldExpose)
	for _, path := range []string{".forgia/fd/FD-001/sdd/SDD-001/run/output.txt", ".forgia/fd/FD-001/sdd/SDD-001/run/deep/trace.log"} {
		if !strings.Contains(m.Detail, path) {
			t.Fatalf("the exposed path %s is not named: %s", path, m.Detail)
		}
	}
	// The whole family is manual, each member with a reason.
	wantManual(t, p, ".forgia/fd/FD-001", ReasonIgnoreWouldExpose)
	if recoveredItem(p, "fd-family", "FD-001") != nil {
		t.Fatal("a family with a newly exposed path is recovered")
	}
	wantNotRecovered(t, p, ".forgia/fd/FD-001/FD-001.json", ".forgia/fd/FD-001/sdd/SDD-001/run/output.txt")

	// With the template already in place the same files were never excluded:
	// nothing becomes exposed. (The family is then judged on its own merits.)
	write(t, root, ignoreRelPath, templateIgnore(t))
	p = mustPlan(t, root)
	for _, m := range p.Manual {
		if m.Reason == ReasonIgnoreWouldExpose {
			t.Fatalf("exposure reported with an unchanged ignore file: %+v", m)
		}
	}

	// A legacy file that the old file excluded by name.
	other := newScaffold(t)
	write(t, other, ".forgia/fd/FD-002-notes.pid.md", testfixture.LegacyFD("FD-002", "closed"))
	write(t, other, ".forgia/sdd/FD-002/SDD-001.pid", "not a candidate\n")
	write(t, other, ".forgia/sdd/FD-002/run/SDD-001-step.md", "not listed by the reader\n")
	p = mustPlan(t, other)
	wantRecovered(t, p, "fd-family", ".forgia/fd/FD-002-notes.pid.md") // "*.pid" does not match a name that ends in .md
	exposed := newScaffold(t)
	write(t, exposed, ignoreRelPath, testfixture.FiveLineIgnore)
	write(t, exposed, ".forgia/guardrails/local.pid", "123\n")
	p = mustPlan(t, exposed)
	wantManual(t, p, ".forgia/guardrails/local.pid", ReasonIgnoreWouldExpose)
	if carried(p, ".forgia/guardrails/local.pid") {
		t.Fatal("a newly exposed base file is carried")
	}
}

func TestNestedIgnoreFileMakesTheItemManual(t *testing.T) { // N-07
	t.Run("inside a paired family folder", func(t *testing.T) {
		root := newScaffold(t)
		pairedFamily(t, root, "FD-001")
		write(t, root, ".forgia/fd/FD-001/sdd/SDD-001/.gitignore", "scratch/\n")
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-001/sdd/SDD-001", ReasonNestedIgnoreFile)
		if !strings.Contains(m.Detail, ".forgia/fd/FD-001/sdd/SDD-001/.gitignore") {
			t.Fatalf("the nested file is not named: %s", m.Detail)
		}
		wantManual(t, p, ".forgia/fd/FD-001", ReasonNestedIgnoreFile)
		wantNotRecovered(t, p, ".forgia/fd/FD-001/FD-001.json", ".forgia/fd/FD-001/sdd/SDD-001/.gitignore")
	})
	t.Run("at the top of a paired family folder", func(t *testing.T) {
		root := newScaffold(t)
		pairedFamily(t, root, "FD-001")
		write(t, root, ".forgia/fd/FD-001/.gitignore", "*.bak\n")
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/fd/FD-001", ReasonNestedIgnoreFile)
		wantManual(t, p, ".forgia/fd/FD-001/sdd/SDD-001", ReasonNestedIgnoreFile)
	})
	t.Run("in the folder of legacy SDDs", func(t *testing.T) {
		root := newScaffold(t)
		legacyFamily(t, root, "FD-001")
		legacyFamily(t, root, "FD-002")
		write(t, root, ".forgia/sdd/FD-001/.gitignore", "drafts/\n")
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/sdd/FD-001/SDD-001-step.md", ReasonNestedIgnoreFile)
		wantManual(t, p, ".forgia/fd/FD-001-feature.md", ReasonNestedIgnoreFile)
		// Another family is not in the scope of that file.
		wantRecovered(t, p, "fd-family", ".forgia/fd/FD-002-feature.md", ".forgia/sdd/FD-002/SDD-001-step.md")
		if c := category(p, CategoryUnrecognised); c == nil || !contains(c.Paths, ".forgia/sdd/FD-001/.gitignore") {
			t.Fatalf("the nested ignore file itself is not accounted for: %+v", c)
		}
	})
	t.Run("in the fd directory, above every family", func(t *testing.T) {
		root := newScaffold(t)
		legacyFamily(t, root, "FD-001")
		write(t, root, ".forgia/fd/.gitignore", "drafts/\n")
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/fd/FD-001-feature.md", ReasonNestedIgnoreFile)
		wantNotRecovered(t, p, ".forgia/sdd/FD-001/SDD-001-step.md")
	})
	t.Run("in the guardrails directory", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/guardrails/.gitignore", "local/\n")
		p := mustPlan(t, root)
		wantEnabled(t, p)
		wantManual(t, p, ".forgia/guardrails/ignore", ReasonNestedIgnoreFile)
		wantManual(t, p, ".forgia/guardrails/.gitignore", ReasonNestedIgnoreFile)
		if !carried(p, ".forgia/guardrails/deny.toml") {
			t.Fatal("the deny policy must always be carried")
		}
	})
}

func TestIgnoreLineThatCannotBeEvaluatedBlocks(t *testing.T) { // N-09
	for name, line := range map[string]string{
		"POSIX character class":       "[[:alpha:]]*.tmp",
		"bracket without its closing": "notes[abc",
		"trailing backslash":          `cache\`,
	} {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			legacyFamily(t, root, "FD-001")
			write(t, root, ignoreRelPath, "/.authoring.lock\n/archive/.archive.lock\n"+line+"\n")
			p := mustPlan(t, root)
			b := wantBlocked(t, p, RuleIgnoreUnsupported)
			want := []Line{{Number: 3, Text: line}}
			if fmt.Sprint(b.Lines) != fmt.Sprint(want) || fmt.Sprint(p.Gitignore.Lines) != fmt.Sprint(want) || b.Path != ignoreRelPath {
				t.Fatalf("lines %+v, want %+v", b.Lines, want)
			}
			if g := p.Gitignore; g.Kind != "custom" || g.Action != "blocked" {
				t.Fatalf("gitignore: %+v", g)
			}
			if len(p.BlockedBy) != 1 || scaffoldAt(p, ignoreRelPath) != nil || carried(p, ignoreRelPath) {
				t.Fatalf("blocked by %+v", p.BlockedBy)
			}
		})
	}
}
