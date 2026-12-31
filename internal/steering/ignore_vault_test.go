package steering

import (
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-001: classification of the vault ignore file. The cases N-01 to
// N-05 and N-09 of SDD-002 read these results; the warning of `forgia
// steering init` (I-04, I-05) reads them too.

const (
	threeLineIgnore = "# Local-only files\nlogs/\nrun/\n"
	fiveLineIgnore  = "# Local-only files\nlogs/\nrun/\n*.pid\n.beads/\n"
)

func findingTexts(fs []VaultIgnoreFinding) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, string(f.Kind)+"|"+f.Path+"|"+f.Line.Text)
	}
	return out
}

func TestClassifyVaultIgnoreKinds(t *testing.T) {
	template := vaultIgnoreTemplate()
	if got := vault.Revision(template); got != "edb3664272c4cae27214cc366e476ac8088491cd20e7db4bc1606e9dcebfb4c5" {
		t.Fatalf("the embedded template changed: %s", got)
	}
	if got := vault.Revision([]byte(threeLineIgnore)); got != "36e87883fac68545b31db95ab0996a9b16e2da7eb9e0e459a757477826780d3d" {
		t.Fatalf("three-line variant: %s", got)
	}
	if got := vault.Revision([]byte(fiveLineIgnore)); got != "7c44ce6781e5b2f98e37f5aebb4911d609a9ee449f556377779e4ece1d10f6f6" {
		t.Fatalf("five-line variant: %s", got)
	}
	locks := []string{"lock_not_excluded|.authoring.lock|", "lock_not_excluded|archive/.archive.lock|"}

	// the template: nothing blocks, nothing reaches below steering/
	r := ClassifyVaultIgnore(template, true)
	if r.Kind != VaultIgnoreTemplate || r.Variant != "" || len(r.Blocking)+len(r.Narrow)+len(r.Unsupported) != 0 {
		t.Fatalf("template: %+v", r)
	}
	// absent (N-01): both locks are unprotected, no line exists
	r = ClassifyVaultIgnore(nil, false)
	if r.Kind != VaultIgnoreAbsent || r.SHA256 != "" || !reflect.DeepEqual(findingTexts(r.Blocking), locks) || len(r.Narrow) != 0 {
		t.Fatalf("absent: %+v", r)
	}
	// generated variants (N-02): named, with the exclusions that become narrower
	r = ClassifyVaultIgnore([]byte(threeLineIgnore), true)
	if r.Kind != VaultIgnoreGenerated || r.Variant != VaultIgnoreVariantV070 || !reflect.DeepEqual(findingTexts(r.Blocking), locks) ||
		!reflect.DeepEqual(findingTexts(r.Narrow), []string{"narrow_or_reinclude|steering/|logs/", "narrow_or_reinclude|steering/|run/"}) {
		t.Fatalf("three-line variant: %+v", r)
	}
	r = ClassifyVaultIgnore([]byte(fiveLineIgnore), true)
	if r.Kind != VaultIgnoreGenerated || r.Variant != VaultIgnoreVariantV080 || !reflect.DeepEqual(findingTexts(r.Blocking), locks) ||
		!reflect.DeepEqual(findingTexts(r.Narrow), []string{"narrow_or_reinclude|steering/|logs/", "narrow_or_reinclude|steering/|run/",
			"narrow_or_reinclude|steering/|*.pid", "narrow_or_reinclude|steering/|.beads/"}) {
		t.Fatalf("five-line variant: %+v", r)
	}
	if r.Narrow[2].Line != (IgnoreLine{Number: 4, Text: "*.pid"}) {
		t.Fatalf("line of a finding: %+v", r.Narrow[2])
	}
	// one trailing space more is a custom file (N-03)
	r = ClassifyVaultIgnore([]byte(strings.Replace(fiveLineIgnore, "run/\n", "run/ \n", 1)), true)
	if r.Kind != VaultIgnoreCustom || r.Variant != "" {
		t.Fatalf("variant with a trailing space: %+v", r)
	}
}

func TestClassifyVaultIgnoreCustomFiles(t *testing.T) {
	const locks = "/.authoring.lock\n/archive/.archive.lock\n"
	for _, tc := range []struct {
		name, content    string
		blocking, narrow []string
	}{
		// N-04: both locks excluded and nothing needed excluded
		{"clean", "# mine\n/private/\n" + locks, []string{}, []string{}},
		{"unanchored lock names", ".authoring.lock\n.archive.lock\n", []string{},
			[]string{"narrow_or_reinclude|steering/|.authoring.lock", "narrow_or_reinclude|steering/|.archive.lock"}},
		{"unanchored run", "run/\n" + locks, []string{}, []string{"narrow_or_reinclude|steering/|run/"}},
		{"re-included below steering", "*.tmp\n!/steering/**\n" + locks, []string{}, []string{"narrow_or_reinclude|steering/|*.tmp"}},
		{"below steering by name", "/steering/*/cache/\n" + locks, []string{}, []string{"narrow_or_reinclude|steering/|/steering/*/cache/"}},
		{"any directory first", "**/cache/\n/*/tmp/x\n/s[a-z]*/y\n/other/z\n" + locks, []string{},
			[]string{"narrow_or_reinclude|steering/|**/cache/", "narrow_or_reinclude|steering/|/*/tmp/x", "narrow_or_reinclude|steering/|/s[a-z]*/y"}},
		// N-05: a missing lock path, and each excluded file or directory, with the exact line
		{"missing archive lock", "/.authoring.lock\n", []string{"lock_not_excluded|archive/.archive.lock|"}, []string{}},
		{"lock re-included", locks + "!/.authoring.lock\n", []string{"lock_not_excluded|.authoring.lock|!/.authoring.lock"}, []string{}},
		{"excludes the manifest", locks + "/steering.toml  \n", []string{"excludes_required|steering.toml|/steering.toml  "}, []string{}},
		{"excludes the record", locks + "migration.json\n", []string{"excludes_required|migration.json|migration.json"},
			[]string{"narrow_or_reinclude|steering/|migration.json"}},
		{"excludes the completion file", locks + "/migration-*.json\n", []string{"excludes_required|migration-complete.json|/migration-*.json"}, []string{}},
		{"excludes the steering directory", locks + "/steering/\n", []string{"excludes_required|steering/|/steering/"}, []string{}},
		{"excludes everything", "*\n", []string{"excludes_required|steering.toml|*", "excludes_required|migration.json|*",
			"excludes_required|migration-complete.json|*", "excludes_required|steering/|*"}, []string{"narrow_or_reinclude|steering/|*"}},
		{"steering name as a file pattern", locks + "steering*\n", []string{"excludes_required|steering.toml|steering*", "excludes_required|steering/|steering*"},
			[]string{"narrow_or_reinclude|steering/|steering*"}},
	} {
		r := ClassifyVaultIgnore([]byte(tc.content), true)
		if r.Kind != VaultIgnoreCustom || len(r.Unsupported) != 0 {
			t.Errorf("%s: %+v", tc.name, r)
		}
		if got := findingTexts(r.Blocking); !reflect.DeepEqual(got, tc.blocking) {
			t.Errorf("%s: blocking %q, want %q", tc.name, got, tc.blocking)
		}
		if got := findingTexts(r.Narrow); !reflect.DeepEqual(got, tc.narrow) {
			t.Errorf("%s: narrow %q, want %q", tc.name, got, tc.narrow)
		}
	}
	// N-09: an unsupported line is reported and nothing is judged
	r := ClassifyVaultIgnore([]byte("/steering/\n[[:alpha:]]\n"), true)
	if r.Kind != VaultIgnoreCustom || len(r.Blocking)+len(r.Narrow) != 0 ||
		!reflect.DeepEqual(r.Unsupported, []IgnoreLine{{Number: 2, Text: "[[:alpha:]]"}}) {
		t.Fatalf("unsupported: %+v", r)
	}
}

func TestVaultIgnoreTemplateLines(t *testing.T) {
	want := []string{"/logs/", "/run/", "/*.pid", "/.authoring.lock", "/archive/.archive.lock", "/.beads/"}
	if got := VaultIgnoreTemplateLines(); !reflect.DeepEqual(got, want) {
		t.Fatalf("template lines %q", got)
	}
}
