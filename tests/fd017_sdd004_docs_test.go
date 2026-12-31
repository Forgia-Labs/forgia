package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/migration"
	"github.com/forgia-labs/forgia/internal/testfixture"
)

// FD-017 SDD-004: the documentation of the migration (TEST-2 of the SDD;
// cases E-10, E-11 and E-12). The page is checked against the binary and the
// names of the code, not against a copy of its own text:
//
//   - E-11: the walk-through of the page is run command by command on a
//     generated legacy vault, and every exit code and every output line that
//     the page prints is compared with what the binary prints.
//   - E-10 and E-12: the page names every rule, reason, state and result
//     field that the binary has, and holds the required statements; the other
//     pages point at it; the coverage file lists the three command paths.

const (
	fd017MigrationPage = "docs-site/content/docs/2.cli/15.migration.md"
	// fd017TranscriptEnv names a file that the walk-through test writes: the
	// steps of the page with the output of this run, in the form of the page.
	// It is a help for whoever edits the page; the comparison still runs.
	fd017TranscriptEnv = "FORGIA_FD017_SDD004_TRANSCRIPT"
)

// fd017WalkthroughVault generates the project of the documented walk-through
// (case E-11): a Git repository with the legacy vault of case E-01, whose Dev
// Guide is three files written here, so that the counts printed on the page
// do not follow the embedded template.
func fd017WalkthroughVault(t *testing.T, git *fd017Git) string {
	t.Helper()
	dir := fd017Legacy08Vault(t)
	if err := os.RemoveAll(filepath.Join(dir, ".forgia", "dev-guide")); err != nil {
		t.Fatal(err)
	}
	for rel, content := range map[string]string{
		".forgia/dev-guide/coding-conventions.md": "# Coding conventions\n",
		".forgia/dev-guide/lang/go.md":            "# Go, as this project writes it\n",
		".forgia/dev-guide/project-rules.md":      "# Rules of this project\n",
	} {
		testfixture.WriteProjectFile(t, dir, rel, content)
	}
	git.run(dir, "init", "-q")
	return dir
}

// fd017Section returns the lines of the page section that starts with the
// given heading line, up to the next heading of the same level.
func fd017Section(t *testing.T, page, heading string) (lines []string, first int) {
	t.Helper()
	all := strings.Split(readRel(t, page), "\n")
	level := strings.Repeat("#", strings.Index(heading, " ")) + " "
	start := -1
	fenced := false
	for i, line := range all {
		if fenceRe.MatchString(line) {
			fenced = !fenced
		}
		if fenced {
			continue
		}
		if line == heading {
			start = i + 1
			continue
		}
		if start >= 0 && strings.HasPrefix(line, level) {
			return all[start:i], start + 1
		}
	}
	if start < 0 {
		t.Fatalf("%s has no section %q", page, heading)
	}
	return all[start:], start + 1
}

type fd017Step struct {
	line    int // line of the command on the page
	command string
	output  []string
	exit    int
}

var fd017ExitLine = regexp.MustCompile(`^# exit ([0-9]+)$`)

// fd017WalkthroughSteps reads the steps of the walk-through: inside a fenced
// block a line "$ <command>" starts a step, the lines after it are the output
// that the page prints, and "# exit N" ends it.
func fd017WalkthroughSteps(t *testing.T) []fd017Step {
	t.Helper()
	lines, first := fd017Section(t, fd017MigrationPage, "## Walk-through")
	var steps []fd017Step
	var cur *fd017Step
	fenced := false
	for i, line := range lines {
		if fenceRe.MatchString(line) {
			if cur != nil {
				t.Fatalf("%s:%d: the step %q has no \"# exit N\" line", fd017MigrationPage, cur.line, cur.command)
			}
			fenced = !fenced
			continue
		}
		if !fenced {
			continue
		}
		switch m := fd017ExitLine.FindStringSubmatch(line); {
		case strings.HasPrefix(line, "$ "):
			if cur != nil {
				t.Fatalf("%s:%d: the step %q has no \"# exit N\" line", fd017MigrationPage, cur.line, cur.command)
			}
			cur = &fd017Step{line: first + i, command: strings.TrimPrefix(line, "$ ")}
		case cur == nil:
			// A block of the section that is not a step (a listing).
		case m != nil:
			fmt.Sscanf(m[1], "%d", &cur.exit)
			steps = append(steps, *cur)
			cur = nil
		default:
			cur.output = append(cur.output, line)
		}
	}
	return steps
}

var (
	fd017Hex64       = regexp.MustCompile(`\b[0-9a-f]{64}\b`)
	fd017StagingName = regexp.MustCompile(`\.forgia-migration-[0-9a-f]{8,64}`)
	fd017ToolVersion = regexp.MustCompile(`^(Migration plan \([a-z0-9./-]+\), Forgia) \S+$`)
	fd017PlanDigest  = regexp.MustCompile(`(?m)^  plan digest:  ([0-9a-f]{64})$`)
)

// fd017Normal replaces what differs from run to run or from build to build:
// digests, the random staging name and the version of the binary. Spaces at
// the end of a line are not part of what the page shows.
func fd017Normal(line string) string {
	line = fd017Hex64.ReplaceAllString(strings.TrimRight(line, " "), "<sha256>")
	line = fd017StagingName.ReplaceAllString(line, ".forgia-migration-<hex>")
	return fd017ToolVersion.ReplaceAllString(line, "$1 <version>")
}

func TestFD017SDD004DocumentedWalkthrough(t *testing.T) { // E-11
	steps := fd017WalkthroughSteps(t)
	if len(steps) < 5 {
		t.Fatalf("the walk-through of %s has %d steps", fd017MigrationPage, len(steps))
	}
	git := fd017NewGit(t)
	env := fd017Env(t) // PATH holds no tool: Forgia cannot run git
	dir := fd017WalkthroughVault(t, git)
	original := fd017FileDigests(t, filepath.Join(dir, ".forgia"))
	gitFiles := fd017GitFiles(t, dir)

	var transcript strings.Builder
	digest := ""
	seen := map[string]bool{}
	for _, step := range steps {
		where := fmt.Sprintf("%s:%d", fd017MigrationPage, step.line)
		command := step.command
		if strings.Contains(command, "<plan_digest>") {
			if digest == "" {
				t.Fatalf("%s: <plan_digest> is used before a plan printed one", where)
			}
			command = strings.ReplaceAll(command, "<plan_digest>", digest)
		}
		fields := splitArgs(command)
		if len(fields) < 2 || fields[0] != "forgia" {
			t.Fatalf("%s: not a forgia command: %q", where, step.command)
		}
		seen[strings.Join(fields[1:min(3, len(fields))], " ")] = true
		res := fd010Run(t, env, dir, time.Minute, fields[1:]...)
		got := strings.Split(strings.TrimSuffix(res.stdout+res.stderr, "\n"), "\n")
		if res.stdout+res.stderr == "" {
			got = nil
		}
		fmt.Fprintf(&transcript, "$ %s\n", step.command)
		for _, line := range got {
			fmt.Fprintln(&transcript, line)
		}
		fmt.Fprintf(&transcript, "# exit %d\n\n", res.code)

		if res.code != step.exit {
			t.Errorf("%s: `%s` exits %d, the page says %d\n%s%s", where, step.command, res.code, step.exit, res.stdout, res.stderr)
			continue
		}
		if m := fd017PlanDigest.FindStringSubmatch(res.stdout); m != nil && res.code == 0 && fields[1] == "migration" && fields[2] == "plan" {
			digest = m[1]
		}
		// Every line, in order, after the digests, the staging name and the
		// version are set aside.
		var want, have []string
		for _, line := range step.output {
			want = append(want, fd017Normal(line))
		}
		for _, line := range got {
			have = append(have, fd017Normal(line))
		}
		if !reflect.DeepEqual(have, want) {
			t.Errorf("%s: the output of `%s` is not the one on the page\n--- binary\n%s\n--- page\n%s", where, step.command,
				strings.Join(have, "\n"), strings.Join(want, "\n"))
		}
	}
	if path := os.Getenv(fd017TranscriptEnv); path != "" {
		if err := os.WriteFile(path, []byte(transcript.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	// The walk-through shows both commands, the repeat and the state.
	for _, want := range []string{"migration plan", "migration apply", "status", "steering resolve"} {
		if !seen[want] {
			t.Errorf("the walk-through does not run `forgia %s`", want)
		}
	}
	// It ended in a completed migration with the whole original in forgia/,
	// and no Git file of the project changed.
	if state := fd017MigrationState(t, env, dir); state["state"] != "completed" || state["backup"] != "present" {
		t.Fatalf("the walk-through did not complete the migration: %v", state)
	}
	fd017SameFiles(t, "forgia/ after the walk-through", fd017FileDigests(t, filepath.Join(dir, "forgia"), ".authoring.lock"), original)
	if fd017GitFiles(t, dir) != gitFiles {
		t.Fatal("the walk-through changed a Git file of the project")
	}
}

// fd017PageWords fails for every word that the text does not hold.
func fd017PageWords(t *testing.T, where, text string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(text, w) {
			t.Errorf("%s does not state %q", where, w)
		}
	}
}

// fd017Flat is the text with every run of white space as one space, so that
// a statement is found whatever the line breaks of the page.
func fd017Flat(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestFD017SDD004MigrationPageNamesWhatTheBinaryHas(t *testing.T) { // E-10, E-12
	page := readRel(t, fd017MigrationPage)
	if !strings.HasPrefix(page, "---\ntitle: \"forgia migration\"\n") {
		t.Fatalf("%s does not start with its front matter", fd017MigrationPage)
	}

	// Every stable name of the code is on the page: blocking rules, refusals,
	// manual reasons, categories and states.
	t.Run("rules, reasons, categories and states", func(t *testing.T) {
		fd017PageWords(t, "the migration page", page,
			migration.RuleNotApplicable, migration.RulePolicyUnusable, migration.RulePolicyDeniedBase, migration.RulePolicyDeniesWrite,
			migration.RulePolicyAnchoredRead, migration.RuleIgnoreBlocksResume, migration.RuleIgnoreUnsupported,
			migration.RulePlanStale, migration.RuleNotEnabled, migration.RuleBackupExists, migration.RuleStagedInvalid,
			migration.RuleVerifyFailed, migration.RuleOriginalMissing, migration.RuleRecordInvalid, migration.RuleCompletionInvalid,
			"migration_pending", "migration_exchange_unavailable",
			migration.ReasonArchitectureInvalid, migration.ReasonLegacyArchitecture, migration.ReasonContextInvalid,
			migration.ReasonContextUnreferenced, migration.ReasonUnsupportedFormat, migration.ReasonParentMismatch,
			migration.ReasonParentUnreadable, migration.ReasonAmbiguousID, migration.ReasonLayoutWithoutReader,
			migration.ReasonThreatModel, migration.ReasonNameSkippedByReader, migration.ReasonContractInvalid,
			migration.ReasonRecordsUnverified, migration.ReasonPinsToRebuild, migration.ReasonActiveGuideReference,
			migration.ReasonIgnoreWouldExpose, migration.ReasonNestedIgnoreFile, migration.ReasonPolicyDenied, migration.ReasonNotImported,
			"`"+migration.CategoryDevGuide+"`", "`"+migration.CategoryLogs+"`", "`"+migration.CategoryRun+"`", "`"+migration.CategoryOps+"`",
			"`"+migration.CategoryLearnings+"`", "`"+migration.CategoryArchive+"`", "`"+migration.CategoryTemplates+"`",
			"`"+migration.CategoryUnrecognised+"`",
			"`"+string(migration.StateNoVault)+"`", "`"+string(migration.StateUnmanaged)+"`", "`"+string(migration.StateManaged)+"`",
			"`"+string(migration.StateCompletionWithoutRecord)+"`", "`"+string(migration.StateRecordInvalid)+"`",
			"`"+string(migration.StatePending)+"`", "`"+string(migration.StateInterruptedAfterRename)+"`",
			"`"+string(migration.StateOriginalMissing)+"`", "`"+string(migration.StateCompleted)+"`",
			migration.SchemaPlan, migration.SchemaRecord, migration.SchemaCompletion,
			migration.RecordPath, migration.CompletionPath, migration.OwnedSteeringIgnore, migration.StagingPrefix+"<hex>",
		)
	})

	// Every flag of the two commands and every member of both results, read
	// from the binary on the vault of the walk-through.
	t.Run("flags and result fields", func(t *testing.T) {
		tree := fd017CommandTree(t, binaryPath)
		for _, path := range []string{"migration plan", "migration apply"} {
			for _, flag := range tree[path] {
				if strings.HasPrefix(flag, "--") && flag != "--help" && !strings.Contains(page, "`"+flag) {
					t.Errorf("the page does not document the flag %s of forgia %s", flag, path)
				}
			}
		}
		git := fd017NewGit(t)
		env := fd017Env(t)
		dir := fd017WalkthroughVault(t, git)
		plan := fd017JSON(t, env, dir, 0, fd017PlanArgs...)
		fields := func(section string) string {
			lines, _ := fd017Section(t, fd017MigrationPage, section)
			return strings.Join(lines, "\n")
		}
		planFields := fields("### Plan result")
		for key, value := range plan {
			fd017PageWords(t, "the section \"Plan result\"", planFields, "`"+key+"`")
			if m, ok := value.(map[string]any); ok {
				for member := range m {
					fd017PageWords(t, "the section \"Plan result\", member "+key, planFields, "`"+member+"`")
				}
			}
		}
		if len(plan) != 16 {
			t.Errorf("the plan result has %d members; the page section was written for 16: %v", len(plan), keySet(plan))
		}
		applied := fd017ApplyOf(t, env, dir, plan["plan_digest"].(string))
		applyFields := fields("### Apply result")
		for key := range applied {
			fd017PageWords(t, "the section \"Apply result\"", applyFields, "`"+key+"`")
		}
		fd017PageWords(t, "the section \"Apply result\"", applyFields, "`leftover`")
		// The notice printed on the page is the notice of the binary.
		notice := applied["notice"].(map[string]any)
		flat := fd017Flat(page)
		fd017PageWords(t, "the page (notice of the binary)", flat, notice["git_configuration"].(string), notice["limit"].(string))
		for _, way := range notice["ways"].([]any) {
			fd017PageWords(t, "the page (notice of the binary)", flat, way.(string))
		}
		// The exit codes of the help texts.
		for _, path := range [][]string{{"migration", "plan"}, {"migration", "apply"}} {
			help, _, _ := fd017RunBinary(t, binaryPath, dir, nil, append(path, "--help")...)
			if !strings.Contains(help, "Exit codes: 0 ") {
				t.Fatalf("the help of %v has no exit codes", path)
			}
		}
		fd017PageWords(t, "the section \"Exit codes\"", fields("## Exit codes"), "| `0` |", "| `1` |", "| `2` |", "| `3` |", "| `4` |",
			"precondition_failed", "conflict")
	})

	// The statements that cases E-10 and E-12 name. Capitals are not compared:
	// a statement may start a sentence or a table cell.
	t.Run("required statements", func(t *testing.T) {
		flat := strings.ToLower(fd017Flat(page))
		for name, words := range map[string][]string{
			"manual restore by two renames": {"## manual restore", "two renames", "mv .forgia .forgia-managed && mv forgia .forgia", "mv .forgia .forgia-managed && mv \"$staging/.forgia\" .forgia",
				"is not in the original"},
			"limit on ignore rules outside .forgia/":  {"does not read ignore rules outside `.forgia/`", ".git/info/exclude", "root `.gitignore`"},
			"notice with both examples":               {"/.forgia/private-note.txt", "forgia/private-note.txt", "deny rule", "does not cover the same file under `forgia/`"},
			"the two supported ways":                  {"two supported ways", "stage only the new vault and the package directory", "git add -- .forgia", "not `git add -a`", "exclude the backup locally", "/forgia/", "committing the backup is not one of them"},
			"when a staging directory may be removed": {"### staging directories", "the parked original", "`state: pending`", "`migration_backup_exists`", "deletes the original vault", "may be removed only when the vault is not `pending`"},
			"before a manual restore":                 {"stop every writer of the vault", "the destination `.forgia-managed` must be free", "test ! -e .forgia-managed && test ! -l .forgia-managed &&", "staging=.forgia-migration-", "test -d \"$staging/.forgia\" && test ! -l \"$staging/.forgia\" &&", "safe to paste whole"},
			"a failed decision after the rename":      {"nothing is rolled back", "the changed vault stays `.forgia`", "the original stays `forgia/`"},
			"resume from a clone, backup left local":  {"## resume from a clone", "forgia steering restore", "`written: false`", "`backup: absent`", "no lock file"},
			"the seven states": {"## states and resume", "not started", "interrupted before the exchange", "backup name taken", "interrupted after the rename",
				"a copy or clone taken before completion", "never deletes `forgia/`"},
			"threat-model tool answers null":      {"forgia_vault_threat_model_get", "answers `null`", "copies the file back"},
			"window of writers outside the lock":  {"older than 0.9.2", "schedulers", "editors and other tools"},
			"what the migration keeps and leaves": {"byte-identical", "never imported", "dev guide", "`manual`", "`recover`", "`carry`"},
			"platforms":                           {"linux and macos"},
			"the plan digest and the Git entry":   {"`.git` entry", "before `git init`"},
		} {
			for _, w := range words {
				if !strings.Contains(flat, w) {
					t.Errorf("%s: the page does not state %q", name, w)
				}
			}
		}
		// Statements the page must not make: a staging directory is never
		// free to delete on a message alone, and committing the backup is
		// not a supported way.
		for _, w := range []string{"you may delete it once you have read the message", "commit it on purpose", "**track it.**"} {
			if strings.Contains(flat, w) {
				t.Errorf("the page states %q", w)
			}
		}
	})

	// The section "Compatibility and limits".
	t.Run("compatibility and limits", func(t *testing.T) {
		lines, _ := fd017Section(t, fd017MigrationPage, "## Compatibility and limits")
		section := strings.ToLower(fd017Flat(strings.Join(lines, "\n")))
		for name, words := range map[string][]string{
			"symbolic link":             {"symbolic link", "`conflict: vault entry is a symlink`", "0.9.1", "replace the link with the directory"},
			"lock file in legacy vault": {"`.forgia/.authoring.lock`", "re-running `forgia init`", "legacy writes", " /.authoring.lock", " /archive/.archive.lock"},
			"S3, a tracked lock file":   {"0644", "`forgia sync`", "git rm --cached", "delete it", "0600"},
			"a refused apply":           {"writes no content", "empty", "lock file"},
			"permissions":               {"permission bits", "set-group-id", "sticky"},
			"owner and group":           {"owner and group", "never changed", "`migration_staged_invalid`", "effective group"},
			"not copied":                {"access control lists", "extended attributes"},
			"scaffold directories":      {"mode of `forgia init`"},
			"a vault that is read-only": {"0555", "exit `4`", "original is unchanged"},
			"order":                     {"before `forgia steering init`", "`forgia init --steering`", "`migration_not_applicable`", "remove `.forgia/steering.toml`"},
			"older binaries":            {"older than 0.9.2"},
		} {
			for _, w := range words {
				if !strings.Contains(section, w) {
					t.Errorf("%s: the section does not state %q", name, w)
				}
			}
		}
	})
}

// fd017RestoreBlocks returns the two shell blocks of the section "Manual
// restore" of the migration page, in page order: the restore after a
// completed migration and the restore while the migration is pending.
func fd017RestoreBlocks(t *testing.T) (completed, pending string) {
	t.Helper()
	lines, _ := fd017Section(t, fd017MigrationPage, "## Manual restore")
	var blocks []string
	var block []string
	in := false
	for _, line := range lines {
		switch {
		case !in && line == "```bash":
			in, block = true, nil
		case in && line == "```":
			in = false
			blocks = append(blocks, strings.Join(block, "\n")+"\n")
		case in:
			block = append(block, line)
		}
	}
	if len(blocks) != 2 || !strings.Contains(blocks[0], "mv forgia .forgia") || !strings.Contains(blocks[1], "staging=") {
		t.Fatalf("the section \"Manual restore\" does not hold its two shell blocks: %q", blocks)
	}
	return blocks[0], blocks[1]
}

// The two restore blocks of the page are run as they are printed, pasted
// whole into a shell. With every precondition met they perform the two
// renames. When one precondition fails nothing is renamed: a destination
// that exists, also as a dangling symbolic link, a missing original, and an
// original or a vault that is a symbolic link.
func TestFD017SDD004ManualRestoreBlocksAreSafeToPaste(t *testing.T) { // E-10, review of the page
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash is required to run the restore blocks of the page: %v", err)
	}
	completed, pending := fd017RestoreBlocks(t)
	staging := regexp.MustCompile(`(?m)^staging=(\.forgia-migration-[0-9a-f]+)$`).FindStringSubmatch(pending)
	if staging == nil {
		t.Fatalf("the pending block does not set a concrete staging name:\n%s", pending)
	}
	write := func(t *testing.T, dir, rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	listing := func(t *testing.T, dir string) string {
		t.Helper()
		var out []string
		err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			line := filepath.ToSlash(rel) + " " + fi.Mode().Type().String()
			if fi.Mode().IsRegular() {
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				line += " " + string(data)
			}
			out = append(out, line)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, "\n")
	}
	run := func(t *testing.T, dir, block string) error {
		t.Helper()
		cmd := exec.Command(bash, "-c", block)
		cmd.Dir = dir
		return cmd.Run()
	}
	for _, tc := range []struct {
		name, block, original string
	}{
		{"after a completed migration", completed, "forgia"},
		{"while the migration is pending", pending, staging[1] + "/.forgia"},
	} {
		project := func(t *testing.T) string {
			t.Helper()
			dir := t.TempDir()
			write(t, dir, ".forgia/steering.toml", "new vault\n")
			write(t, dir, tc.original+"/constitution.md", "original vault\n")
			return dir
		}
		t.Run(tc.name+": the two renames", func(t *testing.T) {
			dir := project(t)
			if err := run(t, dir, tc.block); err != nil {
				t.Fatalf("the block failed with every precondition met: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(dir, ".forgia", "constitution.md")); err != nil || string(data) != "original vault\n" {
				t.Fatalf("the original is not .forgia: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(dir, ".forgia-managed", "steering.toml")); err != nil || string(data) != "new vault\n" {
				t.Fatalf("the new vault is not .forgia-managed: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(tc.original))); err == nil {
				t.Fatal("the original is still at its old place")
			}
		})
		for _, guard := range []struct {
			name   string
			break_ func(t *testing.T, dir string)
		}{
			{"the destination exists", func(t *testing.T, dir string) { write(t, dir, ".forgia-managed/keep.md", "taken\n") }},
			{"the destination is a dangling symbolic link", func(t *testing.T, dir string) {
				if err := os.Symlink("nowhere", filepath.Join(dir, ".forgia-managed")); err != nil {
					t.Fatal(err)
				}
			}},
			{"the original is missing", func(t *testing.T, dir string) {
				if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(tc.original))); err != nil {
					t.Fatal(err)
				}
			}},
			{"the original is a symbolic link", func(t *testing.T, dir string) {
				full := filepath.Join(dir, filepath.FromSlash(tc.original))
				if err := os.Rename(full, filepath.Join(dir, "elsewhere")); err != nil {
					t.Fatal(err)
				}
				target, err := filepath.Rel(filepath.Dir(full), filepath.Join(dir, "elsewhere"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, full); err != nil {
					t.Fatal(err)
				}
			}},
			{"the vault is a symbolic link", func(t *testing.T, dir string) {
				if err := os.Rename(filepath.Join(dir, ".forgia"), filepath.Join(dir, "vault-elsewhere")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("vault-elsewhere", filepath.Join(dir, ".forgia")); err != nil {
					t.Fatal(err)
				}
			}},
		} {
			t.Run(tc.name+": "+guard.name, func(t *testing.T) {
				dir := project(t)
				guard.break_(t, dir)
				before := listing(t, dir)
				if err := run(t, dir, tc.block); err == nil {
					t.Fatal("the block succeeded although a precondition does not hold")
				}
				if after := listing(t, dir); after != before {
					t.Fatalf("the block renamed something although a precondition does not hold:\n%s\n---\n%s", before, after)
				}
			})
		}
	}
}

func TestFD017SDD004PagesPointAtTheMigrationPage(t *testing.T) { // E-10
	const link = "/docs/cli/migration"
	for page, words := range map[string][]string{
		"docs-site/content/docs/2.cli/index.md":                     {"[`forgia migration`](" + link + ")"},
		"docs-site/content/docs/2.cli/01.init.md":                   {link, "migration_pending", "symbolic link", ".forgia/.authoring.lock"},
		"docs-site/content/docs/2.cli/07.sync.md":                   {link, "0644", "git rm --cached", ".forgia/.authoring.lock", "/.authoring.lock"},
		"docs-site/content/docs/2.cli/05.skill.md":                  {link, "migration_not_applicable"},
		"docs-site/content/docs/2.cli/14.steering.md":               {link, "before"},
		"docs-site/content/docs/3.mcp/1.authoring.md":               {link, "migration_not_applicable"},
		"docs/native-mcp-authoring.md":                              {"docs-site/content/docs/2.cli/15.migration.md", "migration_not_applicable"},
		"docs-site/content/docs/1.getting-started/4.migration.md":   {link, "0.9.2"},
		"docs-site/content/docs/1.getting-started/6.migrate-0-9.md": {link, "0.9.2"},
	} {
		fd017PageWords(t, page, fd017Flat(readRel(t, page)), words...)
	}
	// The coverage file lists the three command paths, each on the page.
	cov := loadCoverage(t)
	for _, path := range []string{"migration", "migration plan", "migration apply"} {
		if !reflect.DeepEqual(cov.Commands[path], []string{fd017MigrationPage}) {
			t.Errorf("coverage.json: %q is covered by %v", path, cov.Commands[path])
		}
	}
	// No tool was added, so the tool half of the coverage file is unchanged
	// in size: 20 authoring tools and the ordinary catalogue.
	var names []string
	for name := range cov.Tools {
		if strings.Contains(name, "migration") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) != 0 {
		t.Errorf("coverage.json lists migration tools, and no MCP tool starts a migration: %v", names)
	}
}

func TestFD017SDD004RemovedCommandsGate(t *testing.T) { // E-10
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash is required by scripts/check-removed-commands.sh: %v", err)
	}
	cmd := exec.Command(bash, filepath.Join(docsRoot(), "scripts", "check-removed-commands.sh"))
	cmd.Dir = docsRoot()
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "removed-commands gate: ok") {
		t.Fatalf("the removed-commands gate fails: %v\n%s", err, out)
	}
}

// The page tells the owner of a managed vault with a leftover Dev Guide that
// `forgia migration plan` refuses there, and gives the way out by hand. This
// test runs what the page says.
func TestFD017SDD004ManagedVaultWithLeftoverDevGuide(t *testing.T) { // E-10, section "Compatibility and limits"
	env := fd017Env(t)
	dir := fd017Legacy08Vault(t)
	// The order the page warns about: steering first.
	steer := fd010Run(t, env, dir, time.Minute, "steering", "init", "--release", "0.9.2", "--local-directory", "vendor/steering")
	if steer.code != 0 || !fd017Exists(dir, ".forgia/steering.toml") || !fd017Exists(dir, ".forgia/dev-guide") {
		t.Fatalf("steering init: exit %d\n%s%s", steer.code, steer.stdout, steer.stderr)
	}
	if !strings.Contains(steer.stdout+steer.stderr, "forgia migration plan") {
		t.Fatalf("steering init in a 0.9.1 vault no longer names forgia migration plan; the page describes that warning:\n%s%s", steer.stdout, steer.stderr)
	}
	if state := fd017MigrationState(t, env, dir); state["state"] != "managed" {
		t.Fatalf("migration plan in the managed vault: %v", state)
	}
	// The way out when no package is installed: remove the manifest, then
	// plan and apply.
	if fd017Exists(dir, ".forgia/steering") {
		t.Fatal("steering init created a steering directory; the way out of the page needs none")
	}
	if err := os.Remove(filepath.Join(dir, ".forgia", "steering.toml")); err != nil {
		t.Fatal(err)
	}
	// forgia steering init took the vault lock; the lock file is outside the
	// plan.
	p := fd017PlanOf(t, env, dir)
	if !p.Enable {
		t.Fatalf("plan after the manifest was removed: %+v", p)
	}
	if r := fd017ApplyOf(t, env, dir, p.PlanDigest); r["written"] != true || fd017Exists(dir, ".forgia/dev-guide") || !fd017Exists(dir, "forgia/dev-guide") {
		t.Fatalf("apply after the manifest was removed: %v", r)
	}
}
