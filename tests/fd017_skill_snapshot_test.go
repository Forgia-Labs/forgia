package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-001, `forgia skill` as one process: the composition and the two
// snapshots around the harness. In a managed vault the command opens no file
// of a leftover Dev Guide, opens an indexed guide once (the resolver's
// integrity read) and a named guide twice (integrity and content); changes a
// harness makes under .forgia/steering/ and .forgia/dev-guide/ are still
// reported. The opens are counted by the kernel (steeringtest.WatchOpens,
// Linux only): they include every open by the command and by the harness.

type fd017Report struct {
	Outcome      string   `json:"outcome"`
	Method       string   `json:"method"`
	Profile      string   `json:"profile"`
	Message      string   `json:"message"`
	VaultChanges []fd017C `json:"vault_changes"`
	Warnings     []string `json:"warnings"`
}

type fd017C struct {
	Path     string `json:"path"`
	Change   string `json:"change"`
	Revision string `json:"revision,omitempty"`
}

// fd017SkillJSON runs `forgia skill fd-review --json` and returns the one
// report object of stdout.
func fd017SkillJSON(t *testing.T, env []string, dir string, want int, args ...string) fd017Report {
	t.Helper()
	r := fd010Run(t, env, dir, time.Minute, append([]string{"skill", "fd-review", "--json"}, args...)...)
	if r.code != want {
		t.Fatalf("skill %v: exit %d, want %d\n%s%s", args, r.code, want, r.stdout, r.stderr)
	}
	var report fd017Report
	if err := json.Unmarshal([]byte(r.stdout), &report); err != nil || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("skill %v: stdout is not one JSON object: %q", args, r.stdout)
	}
	return report
}

const fd017DevGuideWarning = "the managed vault still holds .forgia/dev-guide/, which is not read or listed; run `forgia migration plan`"

var fd017LeftoverDevGuide = []string{
	".forgia/dev-guide/coding-conventions.md", ".forgia/dev-guide/principles/solid.md", ".forgia/dev-guide/lang/go.md",
}

// fd017ManagedWithLeftover is a managed vault with two installed packages
// (four indexed guides) and a leftover Dev Guide.
func fd017ManagedWithLeftover(t *testing.T, env []string) (dir string, alpha, beta steeringtest.Package) {
	t.Helper()
	dir, _ = fd017ManagedProject(t, env)
	alpha, beta = fd017Pair(t)
	fd017Add(t, env, dir, alpha, beta)
	for _, rel := range fd017LeftoverDevGuide {
		fd017WriteAt(t, dir, rel, "DEV-GUIDE-MARKER\n")
	}
	return dir, alpha, beta
}

// K-02 and K-03 for the whole command: composition and both snapshots.
func TestFD017SkillWholeCommandReadsInAManagedVault(t *testing.T) {
	env, home := fd017EnvHome(t)
	fd017Harness(t, home, "") // a harness that does nothing
	dir, alpha, beta := fd017ManagedWithLeftover(t, env)

	abs := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	guides := []string{alpha.Path("one"), alpha.Path("two"), beta.Path("one"), beta.Path("two")}
	devGuideDirs := []string{".forgia/dev-guide", ".forgia/dev-guide/principles", ".forgia/dev-guide/lang"}
	var watched []string
	for _, rel := range append(append(append([]string{}, guides...), fd017LeftoverDevGuide...), devGuideDirs...) {
		watched = append(watched, abs(rel))
	}
	opens := steeringtest.WatchOpens(t, watched...)
	if opens == nil {
		t.Skip("no kernel open counter on this system")
	}
	last := map[string]int{}
	// since returns the opens since the previous call, by project path. A
	// directory is opened to be listed; only files are returned.
	since := func() map[string]int {
		now, out := opens.Counts(), map[string]int{}
		for p, n := range now {
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				t.Fatal(err)
			}
			if info, err := os.Lstat(p); err == nil && info.IsDir() {
				continue
			}
			if d := n - last[p]; d != 0 {
				out[filepath.ToSlash(rel)] = d
			}
		}
		last = now
		return out
	}

	// without --guide: one open of every indexed guide, none of the Dev Guide
	report := fd017SkillJSON(t, env, dir, 0, "FD-001")
	if report.Outcome != "completed" || len(report.VaultChanges) != 0 || !reflect.DeepEqual(report.Warnings, []string{fd017DevGuideWarning}) {
		t.Fatalf("report: %+v", report)
	}
	want := map[string]int{}
	for _, g := range guides {
		want[g] = 1
	}
	if got := since(); !reflect.DeepEqual(got, want) {
		t.Fatalf("opens of the whole command without --guide:\n got %v\nwant %v", got, want)
	}

	// with --guide: the named guide has one more open, its content read
	report = fd017SkillJSON(t, env, dir, 0, "--guide", beta.Ref("two"), "FD-001")
	if report.Outcome != "completed" || len(report.VaultChanges) != 0 || !reflect.DeepEqual(report.Warnings, []string{fd017DevGuideWarning}) {
		t.Fatalf("report with --guide: %+v", report)
	}
	want[beta.Path("two")] = 2
	if got := since(); !reflect.DeepEqual(got, want) {
		t.Fatalf("opens of the whole command with --guide:\n got %v\nwant %v", got, want)
	}
}

// The write observation is kept: a harness that modifies, adds and removes a
// file under .forgia/steering/ and under .forgia/dev-guide/ of a managed vault
// gets every one of those paths in the change report. The entries of the two
// trees carry no revision (the files are compared by size and time, not
// opened); .forgia/steering.toml is hashed, so a rewrite that keeps its size
// and time is reported with its SHA-256.
func TestFD017SkillReportsHarnessWritesBelowGuidesAndDevGuide(t *testing.T) {
	env, home := fd017EnvHome(t)
	dir, alpha, beta := fd017ManagedWithLeftover(t, env)
	manifestPath := filepath.Join(dir, ".forgia", "steering.toml")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	rewritten := strings.Replace(string(manifest), "0.9.2", "0.9.3", 1)
	if rewritten == string(manifest) || len(rewritten) != len(manifest) {
		t.Fatalf("steering.toml does not name the release:\n%s", manifest)
	}
	if err := os.Chtimes(manifestPath, fd017At, fd017At); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(t.TempDir(), "steering.toml")
	if err := os.WriteFile(next, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}
	fd017ScriptHarness(t, home, strings.Join([]string{
		"printf 'appended by the harness\\n' >> .forgia/dev-guide/lang/go.md",
		"printf 'added by the harness\\n' > .forgia/dev-guide/lang/added.md",
		"rm .forgia/dev-guide/principles/solid.md",
		"TZ=UTC touch -t 200102030405.06 .forgia/dev-guide/coding-conventions.md",
		"printf 'appended by the harness\\n' >> " + beta.Path("two"),
		"printf 'added by the harness\\n' > .forgia/steering/alpha-guides/added.md",
		"rm " + alpha.Path("two"),
		"TZ=UTC touch -t 200102030405.06 " + alpha.Path("one"),
		"cat '" + next + "' > .forgia/steering.toml",
		fd017KeepTime + ".forgia/steering.toml",
	}, "\n"))

	report := fd017SkillJSON(t, env, dir, 0, "FD-001")
	if info, err := os.Stat(manifestPath); err != nil || !info.ModTime().Equal(fd017At) || info.Size() != int64(len(manifest)) {
		t.Fatalf("the harness did not keep size and time of steering.toml: %v %v", info, err)
	}
	want := []fd017C{
		{Path: ".forgia/dev-guide/coding-conventions.md", Change: "modified"},
		{Path: ".forgia/dev-guide/lang/added.md", Change: "added"},
		{Path: ".forgia/dev-guide/lang/go.md", Change: "modified"},
		{Path: ".forgia/dev-guide/principles/solid.md", Change: "deleted"},
		{Path: ".forgia/steering.toml", Change: "modified", Revision: vault.Revision([]byte(rewritten))},
		{Path: alpha.Path("one"), Change: "modified"},
		{Path: alpha.Path("two"), Change: "deleted"},
		{Path: ".forgia/steering/alpha-guides/added.md", Change: "added"},
		{Path: beta.Path("two"), Change: "modified"},
	}
	if report.Outcome != "completed" || !reflect.DeepEqual(report.VaultChanges, want) {
		t.Fatalf("change report:\n got %+v\nwant %+v", report.VaultChanges, want)
	}
	if !reflect.DeepEqual(report.Warnings, []string{fd017DevGuideWarning}) {
		t.Fatalf("warnings: %q", report.Warnings)
	}
}

// K-01 for the whole command, the reads: in an unmanaged vault every file
// under .forgia/dev-guide/ is opened as often as by the base, which was
// measured with the base binary: twice by the snapshots, and once more where
// the composed context includes the file (principles and language files).
// The change report of an unmanaged vault is compared with the base in
// TestFD017BaseUnmanagedSkillReport.
func TestFD017SkillUnmanagedReadsAsAtTheBase(t *testing.T) {
	env, home := fd017EnvHome(t)
	fd017Harness(t, home, "")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if r := fd010Run(t, env, dir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("init: exit %d: %s", r.code, r.stderr)
	}
	want := map[string]int{
		".forgia/dev-guide/coding-conventions.md": 2,
		".forgia/dev-guide/principles/solid.md":   3,
		".forgia/dev-guide/lang/go.md":            3,
	}
	var watched []string
	for rel := range want {
		watched = append(watched, filepath.Join(dir, filepath.FromSlash(rel)))
	}
	opens := steeringtest.WatchOpens(t, watched...)
	if opens == nil {
		t.Skip("no kernel open counter on this system")
	}
	report := fd017SkillJSON(t, env, dir, 0, "FD-001")
	if report.Outcome != "completed" || len(report.VaultChanges) != 0 || len(report.Warnings) != 0 {
		t.Fatalf("report: %+v", report)
	}
	got := map[string]int{}
	for p, n := range opens.Counts() {
		rel, _ := filepath.Rel(dir, p)
		got[filepath.ToSlash(rel)] = n
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("opens of the Dev Guide in an unmanaged vault:\n got %v\nwant %v", got, want)
	}
}

// K-04 with --json: a ref that the resolved index does not hold is a usage
// error. The process exits 2, stdout carries exactly one report object with
// outcome failed and the usage message, and the harness is not started.
func TestFD017SkillUnknownGuideJSON(t *testing.T) {
	env, home := fd017EnvHome(t)
	record := filepath.Join(t.TempDir(), "prompt")
	fd017Harness(t, home, record)
	dir, _ := fd017ManagedProject(t, env)
	alpha, beta := fd017Pair(t)
	fd017Add(t, env, dir, alpha, beta)

	const ref = "steering:alpha-guides@1.0.0#three"
	report := fd017SkillJSON(t, env, dir, 2, "--guide", ref, "FD-001")
	const message = "compose context: invalid_input: the guide " + ref + " is not in the resolved steering index"
	if report.Outcome != "failed" || report.Method != "fd-review" || report.Profile != "fake" || report.Message != message ||
		len(report.VaultChanges) != 0 || len(report.Warnings) != 0 {
		t.Fatalf("report: %+v", report)
	}
	if fd010Exists(record) {
		t.Fatal("the harness ran")
	}
	if got := fd017Markers(report.Message, alpha, beta); len(got) != 0 {
		t.Fatalf("the message holds guide text: %v", got)
	}
}
