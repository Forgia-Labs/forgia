package e2e

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/testfixture"
)

// FD-017 SDD-002: `forgia migration plan` on the built binary (TEST-2 of the
// SDD; cases P-01, P-02, P-07, P-08, P-09 and the forms F-01, F-07, F-08,
// F-18 through the real wiring). The rules of the plan are tested case by
// case in internal/migration.

var fd017PlanArgs = []string{"migration", "plan", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering"}

// fd017Listing lists every entry below root with its type, permission bits,
// size, modification time and, for a regular file, digest: any change that a
// command makes shows in it.
func fd017Listing(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		digest := "-"
		if fi.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			digest = contract.BundleSHA256(data)
		}
		lines = append(lines, fmt.Sprintf("%s %s %d %d %s", filepath.ToSlash(rel), fi.Mode(), fi.Size(), fi.ModTime().UnixNano(), digest))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// fd017MigrationFixture builds a vault scaffolded by 0.9.1 with a legacy
// family and its threat model, a paired family with a finalized SDD, an FD
// that the reader skips by name with its SDDs, an authored architecture file
// and a Git entry at the project root.
func fd017MigrationFixture(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testfixture.Scaffold091(t, dir)
	w := func(rel, content string) { testfixture.WriteProjectFile(t, dir, rel, content) }
	w(".forgia/fd/FD-003-fd-arch-review.md", testfixture.LegacyFD("FD-003", "closed"))
	w(".forgia/sdd/FD-003/SDD-001-fd-arch-review-command.md", testfixture.LegacySDD("FD-003", "SDD-001", "done", "Scoring follows `.forgia/dev-guide/principles/solid.md`."))
	w(".forgia/fd/FD-003-threat-model.md", "# Threat model of FD-003\n")
	w(".forgia/fd/FD-005-fd-threat-model.md", testfixture.LegacyFD("FD-005", "closed"))
	w(".forgia/sdd/FD-005/SDD-001-fd-threat-model-command.md", testfixture.LegacySDD("FD-005", "SDD-001", "done", "Body."))
	w(".forgia/architecture/system-context.yaml", "name: Example\ndescription: A demonstration vault.\nactors:\n  - name: Reviewer\n    type: person\n    description: Inspects evidence.\n    interactions:\n      - target: Example\n        protocol: cli\n        description: Reviews the plan.\n")
	w("vendor/steering/readme.md", "Packages are placed here.\n")
	fx := testfixture.NewPaired(t, dir)
	fx.Family("FD-008", nil, nil, nil)
	fx.Deliver("FD-008", "SDD-001", "a-1", nil)
	// The fixture writers took the lock; a vault that was never written by
	// 0.9.2 has none, and the plan must not create one.
	if err := os.Remove(filepath.Join(dir, ".forgia", ".authoring.lock")); err != nil {
		t.Fatal(err)
	}
	w(".git/HEAD", "ref: refs/heads/main\n")
	return dir
}

func TestFD017MigrationPlanWithTheBinary(t *testing.T) {
	dir := fd017MigrationFixture(t)
	env := fd017Env(t) // PATH holds no tool: no git can run
	before := fd017Listing(t, dir)

	first := fd010Run(t, env, dir, time.Minute, append(fd017PlanArgs, "--json")...)
	second := fd010Run(t, env, dir, time.Minute, append(fd017PlanArgs, "--json")...)
	if first.code != 0 || first.stderr != "" {
		t.Fatalf("plan: exit %d\n%s%s", first.code, first.stdout, first.stderr)
	}
	// P-01: byte-equal repeated output.
	if first.stdout != second.stdout {
		t.Fatalf("two runs of the plan differ:\n%s\n%s", first.stdout, second.stdout)
	}
	// P-02: every entry of the project is unchanged, and no lock file exists.
	if after := fd017Listing(t, dir); after != before {
		t.Fatalf("the plan changed the project:\n--- before\n%s\n--- after\n%s", before, after)
	}
	for _, rel := range []string{".forgia/.authoring.lock", ".forgia/archive", "forgia", ".forgia/steering.toml", ".forgia/migration.json"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			t.Fatalf("the plan created %s", rel)
		}
	}
	// P-07: one canonical JSON line.
	line, rest, _ := strings.Cut(first.stdout, "\n")
	if rest != "" {
		t.Fatalf("--json printed more than one line: %q", first.stdout)
	}
	if canon, err := contract.Canonical([]byte(line)); err != nil || string(canon) != line {
		t.Fatalf("the line is not canonical JSON: %v", err)
	}
	var out struct {
		OK     bool `json:"ok"`
		Result struct {
			Schema     string `json:"schema"`
			Enable     bool   `json:"enable"`
			PlanDigest string `json:"plan_digest"`
			Backup     struct{ Path, State string }
			Gitignore  struct{ Kind, Action, Variant string }
			Notice     *struct {
				BackupPath string `json:"backup_path"`
			} `json:"notice"`
			Carry   []struct{ Path, SHA256 string }
			Recover []struct {
				Kind, ID, Layout  string
				Files             []struct{ Path, SHA256 string }
				Notes             []string
				ThreatModelBackup string `json:"threat_model_backup"`
			}
			Manual []struct {
				Path, ID, Kind, Form, Reason string
				BackupPath                   string `json:"backup_path"`
			}
			NotImported []struct {
				Category string
				Count    *int
			} `json:"not_imported"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &out); err != nil {
		t.Fatal(err)
	}
	r := out.Result
	if !out.OK || !r.Enable || r.Schema != "forgia.migration-plan/v1" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(r.PlanDigest) {
		t.Fatalf("result: enable %v schema %q digest %q", r.Enable, r.Schema, r.PlanDigest)
	}
	if r.Backup.Path != "forgia" || r.Backup.State != "free" || r.Gitignore.Kind != "generated" || r.Gitignore.Action != "template" {
		t.Fatalf("backup %+v gitignore %+v", r.Backup, r.Gitignore)
	}
	// P-09: the project root holds a .git entry, so the notice is there.
	if r.Notice == nil || r.Notice.BackupPath != "forgia/" {
		t.Fatalf("notice: %+v", r.Notice)
	}
	recovered := map[string]string{}
	threat := map[string]string{}
	for _, item := range r.Recover {
		for _, f := range item.Files {
			recovered[f.Path] = item.Kind
			data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Path)))
			if err != nil || contract.BundleSHA256(data) != f.SHA256 {
				t.Fatalf("recover %s: the digest is not the file's (%v)", f.Path, err)
			}
		}
		if item.Kind == "fd-family" {
			threat[item.ID] = item.ThreatModelBackup
		}
	}
	for path, kind := range map[string]string{
		".forgia/fd/FD-003-fd-arch-review.md":                     "fd-family",
		".forgia/sdd/FD-003/SDD-001-fd-arch-review-command.md":    "fd-family",
		".forgia/architecture/system-context.yaml":                "architecture",
		".forgia/fd/FD-008/FD-008.json":                           "fd-family",
		".forgia/fd/FD-008/sdd/SDD-001/finalization.json":         "fd-family",
		".forgia/fd/FD-008/sdd/SDD-001/WORKLOG.md":                "fd-family",
		".forgia/fd/FD-008/sdd/SDD-001/attempts/a-1/attempt.json": "fd-family",
	} {
		if recovered[path] != kind {
			t.Errorf("%s: recovered as %q, want %q", path, recovered[path], kind)
		}
	}
	if threat["FD-003"] != "forgia/fd/FD-003-threat-model.md" || threat["FD-008"] != "" {
		t.Fatalf("threat model backups: %v", threat)
	}
	manual := map[string]string{}
	for _, m := range r.Manual {
		manual[m.Path] = m.Reason
		if m.BackupPath != "forgia"+strings.TrimPrefix(m.Path, ".forgia") {
			t.Errorf("manual %s: backup path %s", m.Path, m.BackupPath)
		}
		if recovered[m.Path] != "" {
			t.Errorf("%s is manual and recovered", m.Path)
		}
	}
	wantManual := map[string]string{
		".forgia/fd/FD-003-threat-model.md":                     "threat_model_not_imported",
		".forgia/fd/FD-005-fd-threat-model.md":                  "fd_name_skipped_by_reader",
		".forgia/sdd/FD-005/SDD-001-fd-threat-model-command.md": "parent_unreadable",
	}
	if fmt.Sprint(manual) != fmt.Sprint(wantManual) {
		t.Fatalf("manual %v, want %v", manual, wantManual)
	}
	if len(r.Carry) != 4 {
		t.Fatalf("carry: %+v", r.Carry)
	}
	for _, c := range r.NotImported {
		if c.Category == "dev-guide" && (c.Count == nil || *c.Count == 0) {
			t.Fatalf("the Dev Guide is not counted: %+v", c)
		}
	}

	// Text mode: counts, manual reasons and the digest.
	text := fd010Run(t, env, dir, time.Minute, fd017PlanArgs...)
	for _, want := range []string{"enable:       true", "manual:       3 item(s)", "threat_model_not_imported", "parent_unreadable", "plan digest:  " + r.PlanDigest, "notice:"} {
		if !strings.Contains(text.stdout, want) {
			t.Errorf("the text output lacks %q:\n%s", want, text.stdout)
		}
	}
	if text.code != 0 || fd017Listing(t, dir) != before {
		t.Fatalf("text mode: exit %d, or the project changed", text.code)
	}

	// Other flags give another digest; a changed byte gives another digest.
	other := fd017JSON(t, env, dir, 0, "migration", "plan", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/other")
	if other["plan_digest"] == r.PlanDigest || other["source_head"] != fd017JSON(t, env, dir, 0, fd017PlanArgs...)["source_head"] {
		t.Fatal("the steering flags are not recorded in the plan")
	}

	// P-08: an entry named forgia blocks the backup name and is not touched.
	testfixture.WriteProjectFile(t, dir, "forgia/keep.txt", "foreign content\n")
	withBackup := fd017Listing(t, dir)
	blocked := fd017JSON(t, env, dir, 0, fd017PlanArgs...)
	if b := blocked["backup"].(map[string]any); b["state"] != "blocked" || b["path"] != "forgia" {
		t.Fatalf("backup: %v", b)
	}
	if fd017Listing(t, dir) != withBackup {
		t.Fatal("the plan touched the entry named forgia")
	}
}

func TestFD017MigrationPlanRefusalsWithTheBinary(t *testing.T) { // P-06, P-10
	env := fd017Env(t)
	empty, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if e := fd017JSON(t, env, empty, 4, fd017PlanArgs...); e["code"] != "vault_not_initialized" {
		t.Fatalf("no vault: %v", e)
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Fatalf("the refused plan created %v", entries)
	}

	// A managed vault created by this binary.
	managed, _ := fd017ManagedProject(t, env)
	before := fd017Tree(t, managed)
	e := fd017JSON(t, env, managed, 1, fd017PlanArgs...)
	details := e["details"].([]any)
	d := details[0].(map[string]any)
	if e["code"] != "precondition_failed" || len(details) != 1 || d["rule"] != "migration_not_applicable" || d["state"] != "managed" {
		t.Fatalf("managed: %v", e)
	}
	if fd017Tree(t, managed) != before {
		t.Fatal("the refused plan changed the managed vault")
	}
}
