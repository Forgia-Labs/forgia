package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/testfixture"
)

// FD-017 SDD-005: ignore patterns that released versions of Git read in two
// ways are never evaluated. With Git up to 2.50 the line "a**/b" excludes
// "ax/y/b"; with Git 2.56.1 it does not. A plan that took either reading
// could treat a file as excluded that a clone made with the other Git
// exposes, so the line is reported as gitignore_unsupported, with its number
// and text, and the migration does not run. The class and its neighbours are
// tested pattern by pattern in internal/steering; here the built binary shows
// the refusal on plan and apply, the neighbours on a real apply, and that a
// vault that is not migrated is not affected.

const fd017LockLines = "/.authoring.lock\n/archive/.archive.lock\n/logs/\n"

// fd017StagingEntries lists the staging directories at the project root.
func fd017StagingEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".forgia-migration-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestFD017SDD005AmbiguousStarsBlockThePlanWithTheBinary(t *testing.T) {
	const lock = ".forgia/.authoring.lock"
	for _, line := range []string{"notes/a**/b", "!notes/a**/b", "/a**/b", "a***\\/b", "cache/x**"} {
		t.Run(line, func(t *testing.T) {
			dir := fd017MigrationFixture(t)
			ignore := fd017LockLines + line + "\n"
			testfixture.WriteProjectFile(t, dir, ".forgia/.gitignore", ignore)
			env := fd017Env(t)
			before := fd017Listing(t, dir)

			// The plan is printed, is not enabled, and names the rule and the
			// line. It reads only: no entry of the project changes, and no
			// lock file is created.
			plan := fd010Run(t, env, dir, time.Minute, append(fd017PlanArgs, "--json")...)
			if plan.code != 0 {
				t.Fatalf("plan: exit %d\n%s%s", plan.code, plan.stdout, plan.stderr)
			}
			result := fd017Result(t, plan.stdout)
			if result["enable"] != false {
				t.Fatalf("the plan is enabled: %s", plan.stdout)
			}
			found := false
			for _, b := range result["blocked_by"].([]any) {
				block := b.(map[string]any)
				if block["rule"] != "gitignore_unsupported" {
					continue
				}
				lines, _ := block["lines"].([]any)
				if block["path"] != ".forgia/.gitignore" || len(lines) != 1 {
					t.Fatalf("the block does not name the file and one line: %v", block)
				}
				l := lines[0].(map[string]any)
				if l["number"] != float64(4) || l["text"] != line {
					t.Fatalf("the block names line %v %q, want line 4 %q", l["number"], l["text"], line)
				}
				found = true
			}
			if !found {
				t.Fatalf("no gitignore_unsupported in blocked_by: %s", plan.stdout)
			}
			if g := result["gitignore"].(map[string]any); g["action"] != "blocked" || g["kind"] != "custom" {
				t.Fatalf("gitignore: %v", g)
			}
			text := fd010Run(t, env, dir, time.Minute, fd017PlanArgs...)
			quoted := strings.ReplaceAll(line, `\`, `\\`) // the text plan prints the line as a quoted string
			if text.code != 0 || !strings.Contains(text.stdout, "gitignore_unsupported") || !strings.Contains(text.stdout, line) && !strings.Contains(text.stdout, quoted) {
				t.Fatalf("the text plan does not show the rule and the line: exit %d\n%s", text.code, text.stdout)
			}
			if after := fd017Listing(t, dir); after != before {
				t.Fatalf("the plan changed the project:\n--- before\n%s\n--- after\n%s", before, after)
			}

			// Apply refuses with the same rule. It writes no content: every
			// file of the original is as it was, there is no backup and no
			// staging directory. The one entry it may create is the runtime
			// lock file of the vault, empty and owner-only, because the plan
			// is recomputed under the vault lock.
			content := fd017Content(t, dir, lock)
			digest, _ := result["plan_digest"].(string)
			apply := fd010Run(t, env, dir, time.Minute, append(fd017ApplyArgs, "--plan-digest", digest, "--json")...)
			code, rule, _ := fd017ErrorRule(t, apply.stdout)
			if apply.code != 1 || code != "precondition_failed" || rule != "gitignore_unsupported" {
				t.Fatalf("apply: exit %d code %s rule %s\n%s%s", apply.code, code, rule, apply.stdout, apply.stderr)
			}
			if !strings.Contains(apply.stdout, line) && !strings.Contains(apply.stdout, quoted) && !strings.Contains(apply.stdout, strings.ReplaceAll(quoted, `\`, `\\`)) {
				t.Fatalf("the refusal of apply does not show the line: %s", apply.stdout)
			}
			if after := fd017Content(t, dir, lock); after != content {
				t.Fatalf("the refused apply changed the project:\n--- before\n%s\n--- after\n%s", content, after)
			}
			if fd017Exists(dir, "forgia") || len(fd017StagingEntries(t, dir)) != 0 || fd017Exists(dir, ".forgia/steering.toml") || fd017Exists(dir, ".forgia/migration.json") {
				t.Fatal("the refused apply left a backup, a staging directory or a file of the new vault")
			}
			if data, err := os.ReadFile(filepath.Join(dir, ".forgia", ".gitignore")); err != nil || string(data) != ignore {
				t.Fatalf("the ignore file was changed: %v", err)
			}
			if fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(lock))); err == nil && (fi.Mode().Perm() != 0o600 || fi.Size() != 0 || !fi.Mode().IsRegular()) {
				t.Fatalf("the lock file is not the empty owner-only runtime lock: %v %d", fi.Mode(), fi.Size())
			}
		})
	}
}

// The neighbouring patterns, which every Git reads alike, stay evaluated: a
// custom ignore file with them is carried byte-identical by a real apply.
func TestFD017SDD005StandardGlobsStayEvaluatedWithTheBinary(t *testing.T) {
	dir := fd017MigrationFixture(t)
	ignore := fd017LockLines + "notes/**/b\n/tmp/**\nscratch*/b\n**/cache\na/***/b\na**x/b\nfoo**bar\ntmp**/\n!notes/**/keep\n!/a/**/b\n"
	testfixture.WriteProjectFile(t, dir, ".forgia/.gitignore", ignore)
	env := fd017Env(t)
	plan := fd010Run(t, env, dir, time.Minute, append(fd017PlanArgs, "--json")...)
	if plan.code != 0 {
		t.Fatalf("plan: exit %d\n%s%s", plan.code, plan.stdout, plan.stderr)
	}
	result := fd017Result(t, plan.stdout)
	if g := result["gitignore"].(map[string]any); result["enable"] != true || g["action"] != "carry" || g["kind"] != "custom" {
		t.Fatalf("a custom ignore file with standard globs is not carried: enable %v, gitignore %v, blocked_by %v", result["enable"], g, result["blocked_by"])
	}
	apply := fd010Run(t, env, dir, time.Minute, append(fd017ApplyArgs, "--plan-digest", result["plan_digest"].(string), "--json")...)
	if apply.code != 0 || fd017Result(t, apply.stdout)["written"] != true {
		t.Fatalf("apply: exit %d\n%s%s", apply.code, apply.stdout, apply.stderr)
	}
	for _, rel := range []string{".forgia/.gitignore", "forgia/.gitignore"} {
		if data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel))); err != nil || string(data) != ignore {
			t.Fatalf("%s is not the custom ignore file, byte for byte: %v", rel, err)
		}
	}
}

// A vault that is not migrated is not affected: the evaluator is consulted
// only by the migration and by the clone-resume check of a managed vault.
// With an ambiguous line in its ignore file the unmanaged vault answers the
// read commands and a repeated init as before, and no ignore file is edited.
// `forgia steering init`, which makes the vault managed, reports the line
// and edits nothing either.
func TestFD017SDD005UnmanagedVaultIsNotAffected(t *testing.T) {
	const lock = ".forgia/.authoring.lock"
	dir := fd017MigrationFixture(t)
	ignore := fd017LockLines + "notes/a**/b\n"
	testfixture.WriteProjectFile(t, dir, ".forgia/.gitignore", ignore)
	env := fd017Env(t)
	before := fd017Listing(t, dir)
	for _, args := range [][]string{{"status"}, {"doctor"}} {
		if r := fd010Run(t, env, dir, time.Minute, args...); r.code != 0 {
			t.Fatalf("%v: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
		}
	}
	if after := fd017Listing(t, dir); after != before {
		t.Fatal("a read command changed the unmanaged vault")
	}
	content := fd017Content(t, dir, lock)
	if r := fd010Run(t, env, dir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("init: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if after := fd017Content(t, dir, lock); after != content {
		t.Fatalf("a repeated init changed the unmanaged vault:\n--- before\n%s\n--- after\n%s", content, after)
	}
	r := fd010Run(t, env, dir, time.Minute, "steering", "init", "--release", "0.9.2", "--local-directory", "vendor/steering")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, `line 4 "notes/a**/b" cannot be evaluated`) {
		t.Fatalf("steering init does not report the line: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if data, err := os.ReadFile(filepath.Join(dir, ".forgia", ".gitignore")); err != nil || string(data) != ignore {
		t.Fatalf("the ignore file was edited: %v", err)
	}
}
