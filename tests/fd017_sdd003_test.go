package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/migration"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-003: `forgia migration apply` on the built binary (TEST-2 of the
// SDD). The rules of apply, its faults and its concurrent writers are tested
// case by case in internal/migration; here the real wiring of the command is
// shown (A-01 to A-03, A-05, A-09, A-25, A-26), the commands that open a
// vault while a migration is paused at each step (gate condition S4, A-13),
// and a copy of a pending vault (A-36).

var fd017ApplyArgs = []string{"migration", "apply", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering"}

// fd017Content lists every entry below root with its type, permission bits
// and, for a regular file, digest: the content of a tree without its times.
func fd017Content(t *testing.T, root string, skip ...string) string {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(fd017Listing(t, root), "\n") {
		f := strings.Fields(line)
		skipped := false
		for _, s := range skip {
			skipped = skipped || f[0] == s
		}
		if !skipped {
			lines = append(lines, f[0]+" "+f[1]+" "+f[4])
		}
	}
	return strings.Join(lines, "\n")
}

func fd017Exists(dir, rel string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil
}

func fd017Result(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var out struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || !out.OK {
		t.Fatalf("not a result line: %q", stdout)
	}
	return out.Result
}

func fd017ErrorRule(t *testing.T, stdout string) (code, rule, message string) {
	t.Helper()
	var out struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details []struct {
				Rule string `json:"rule"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || out.OK {
		t.Fatalf("not an error line: %q", stdout)
	}
	if len(out.Error.Details) > 0 {
		rule = out.Error.Details[0].Rule
	}
	return out.Error.Code, rule, out.Error.Message
}

func TestFD017MigrationApplyWithTheBinary(t *testing.T) { // A-01, A-02, A-03, A-05, A-09, A-25, A-26
	dir := fd017MigrationFixture(t)
	env, home := fd017EnvHome(t) // PATH holds no tool: no git can run
	fd017Harness(t, home, "")
	original := fd017Content(t, filepath.Join(dir, ".forgia"))

	plan := fd010Run(t, env, dir, time.Minute, append(fd017PlanArgs, "--json")...)
	if plan.code != 0 {
		t.Fatalf("plan: exit %d %s", plan.code, plan.stderr)
	}
	p := fd017Result(t, plan.stdout)
	digest, _ := p["plan_digest"].(string)

	// A-05: a wrong digest is refused and nothing but the lock file appears.
	wrong := fd010Run(t, env, dir, time.Minute, append(fd017ApplyArgs, "--plan-digest", strings.Repeat("0", 64), "--json")...)
	if code, rule, _ := fd017ErrorRule(t, wrong.stdout); wrong.code != 3 || code != "conflict" || rule != "migration_plan_stale" {
		t.Fatalf("wrong digest: exit %d %s", wrong.code, wrong.stdout)
	}
	if fd017Content(t, filepath.Join(dir, ".forgia"), ".authoring.lock") != original || fd017Exists(dir, "forgia") {
		t.Fatal("a refused apply changed the vault")
	}
	usage := fd010Run(t, env, dir, time.Minute, append(fd017ApplyArgs, "--json")...)
	if code, _, _ := fd017ErrorRule(t, usage.stdout); usage.code != 2 || code != "invalid_input" {
		t.Fatalf("no digest: exit %d %s", usage.code, usage.stdout)
	}
	// The original with the lock file that apply created: what forgia/ holds.
	withLock := fd017Content(t, filepath.Join(dir, ".forgia"))

	applied := fd010Run(t, env, dir, time.Minute, append(fd017ApplyArgs, "--plan-digest", digest, "--json")...)
	if applied.code != 0 || applied.stderr != "" {
		t.Fatalf("apply: exit %d\n%s%s", applied.code, applied.stdout, applied.stderr)
	}
	r := fd017Result(t, applied.stdout)
	if r["written"] != true || r["backup"] != "present" || r["state"] != "completed" || r["plan_digest"] != digest ||
		r["source_head"] != p["source_head"] || r["backup_path"] != "forgia" {
		t.Fatalf("result: %v", r)
	}
	notice, _ := r["notice"].(map[string]any)
	if notice == nil || notice["backup_path"] != "forgia/" {
		t.Fatalf("the project holds a .git entry and the result has no notice: %v", r)
	}

	// A-02: the whole original is forgia/, byte for byte.
	if got := fd017Content(t, filepath.Join(dir, "forgia")); got != withLock {
		t.Fatalf("forgia/ is not the original vault:\n%s\n--- original\n%s", got, withLock)
	}
	// A-01: the new vault.
	for _, rel := range []string{
		".forgia/migration.json", ".forgia/migration-complete.json", ".forgia/steering.toml", ".forgia/.gitignore",
		".forgia/fd/FD-003-fd-arch-review.md", ".forgia/sdd/FD-003/SDD-001-fd-arch-review-command.md",
		".forgia/architecture/system-context.yaml", ".forgia/fd/FD-008/FD-008.json",
		".forgia/fd/FD-008/sdd/SDD-001/attempts/a-1/attempt.json", ".forgia/constitution.md", ".forgia/guardrails/deny.toml",
	} {
		if !fd017Exists(dir, rel) {
			t.Errorf("the new vault lacks %s", rel)
		}
	}
	for _, rel := range []string{
		".forgia/dev-guide", ".forgia/fd/FD-003-threat-model.md", ".forgia/fd/FD-005-fd-threat-model.md",
		".forgia/sdd/FD-005", ".forgia/logs",
	} {
		if fd017Exists(dir, rel) {
			t.Errorf("the new vault holds %s", rel)
		}
	}
	fd017IgnoreIsTemplate(t, dir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".forgia-") {
			t.Errorf("%s is left at the project root", e.Name())
		}
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".forgia", ".authoring.lock")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the lock file of the new vault: %v %v", fi, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, ".git", "HEAD")); string(data) != "ref: refs/heads/main\n" {
		t.Fatal(".git changed")
	}

	// A-09: a repeat writes nothing.
	before := fd017Listing(t, dir)
	again := fd010Run(t, env, dir, time.Minute, append(fd017ApplyArgs, "--plan-digest", digest, "--json")...)
	if rr := fd017Result(t, again.stdout); again.code != 0 || rr["written"] != false || rr["backup"] != "present" {
		t.Fatalf("repeat: exit %d %s", again.code, again.stdout)
	}
	if fd017Listing(t, dir) != before {
		t.Fatal("the repeated apply changed the project")
	}
	// The plan now reports the state.
	replan := fd010Run(t, env, dir, time.Minute, append(fd017PlanArgs, "--json")...)
	if code, rule, _ := fd017ErrorRule(t, replan.stdout); replan.code != 1 || code != "precondition_failed" || rule != "migration_not_applicable" ||
		!strings.Contains(replan.stdout, `"state":"completed"`) {
		t.Fatalf("plan after apply: exit %d %s", replan.code, replan.stdout)
	}

	// A-03: the recovered paired members validate and verify as before, and
	// the selection is empty.
	validate := fd017JSON(t, env, dir, 0, "contract", "validate", "FD-008", "SDD-001")
	if validate["valid"] != true || validate["stale"] != false {
		t.Fatalf("contract validate: %v", validate)
	}
	list := fd017JSON(t, env, dir, 0, "attempt", "list", "FD-008", "SDD-001")
	if list["verified"] != true {
		t.Fatalf("attempt list: %v", list)
	}
	show := fd017JSON(t, env, dir, 0, "attempt", "show", "FD-008", "SDD-001", "a-1")
	if show["verified"] != true {
		t.Fatalf("attempt show: %v", show)
	}
	resolved := fd017JSON(t, env, dir, 0, "steering", "resolve")
	if docs, _ := resolved["documents"].([]any); len(docs) != 0 {
		t.Fatalf("steering resolve: %v", resolved)
	}

	// A-25: the commands work on the new vault; init creates no Dev Guide and
	// nothing touches forgia/.
	backup := fd017Listing(t, filepath.Join(dir, "forgia"))
	for _, args := range [][]string{
		{"init"}, {"status"}, {"validate", "FD-003"}, {"doctor"}, {"skill", "fd-new", "x"}, {"mcp", "serve"},
		{"mcp", "serve", "--authoring", "--project-root", dir},
	} {
		res := fd010Run(t, env, dir, time.Minute, args...) // stdin is empty: a server stops at once
		if args[0] != "validate" && args[0] != "doctor" && res.code != 0 {
			t.Fatalf("%v: exit %d: %s", args, res.code, res.stderr)
		}
		// The Dev Guide exists only in the backup.
		if strings.Contains(fd017Content(t, filepath.Join(dir, ".forgia")), "dev-guide") {
			t.Fatalf("%v created a dev-guide entry in the migrated vault", args)
		}
	}
	if fd017Listing(t, filepath.Join(dir, "forgia")) != backup {
		t.Fatal("a command touched forgia/")
	}
	// A write through the CLI store works in the completed vault.
	if err := os.WriteFile(filepath.Join(dir, "fd.json"), mustJSON(t, testfixture.PairedFDDoc("FD-060")), 0o644); err != nil {
		t.Fatal(err)
	}
	create := fd010Run(t, env, dir, time.Minute, "contract", "create", "FD-060", "--contract", "fd.json", "--rationale", "Because.", "--actor", "planner", "--json")
	if create.code != 0 || !fd017Exists(dir, ".forgia/fd/FD-060/FD-060.json") || fd017Exists(dir, "forgia/fd/FD-060") {
		t.Fatalf("contract create after the migration: exit %d %s%s", create.code, create.stdout, create.stderr)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// fd017InProcess applies the migration of dir in this process, with the
// library that the binary is built from, so that a test can hold it at a
// step. It returns the digest of the plan and a function that starts the
// apply with a hook.
func fd017InProcess(t *testing.T, dir string) (string, func(hook vault.FaultHook) (*migration.ApplyResult, error)) {
	t.Helper()
	options := func(store *vault.Store) migration.Options {
		return migration.Options{Tool: "0.9.2-test", Template: forgia.VaultTemplateFS(), Kit: testfixture.MigrationKit(t, store),
			Steering: steering.ProjectInitOptions{Release: "0.9.2", SourceName: "project",
				Source: steering.ProjectSource{Kind: "local-directory", Path: "vendor/steering"}}}
	}
	store, err := vault.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := migration.BuildPlan(context.Background(), store, options(store))
	_ = store.Close()
	if err != nil || !plan.Enable {
		t.Fatalf("plan: %v", err)
	}
	return plan.PlanDigest, func(hook vault.FaultHook) (*migration.ApplyResult, error) {
		store, err := vault.OpenStore(dir)
		if err != nil {
			return nil, err
		}
		defer store.Close()
		return migration.Apply(context.Background(), store.WithFaultHook(hook),
			migration.ApplyOptions{Options: options(store), PlanDigest: plan.PlanDigest, View: steering.View{}})
	}
}

func TestFD017CommandsWhileTheMigrationIsPaused(t *testing.T) { // S4, A-13
	// The callers of vault.Open (status, validate, doctor, skill, mcp serve
	// in both modes, and the paired vault of sync) and the paired read
	// commands, run with the migration held at each step. The migration holds
	// its locks at every one of them, so a command that took a lock would wait
	// for the whole lock timeout: each command must end within a few seconds,
	// and it must leave every entry of the project as it was, with its
	// modification time.
	steps := []struct {
		point   string
		pending bool // the vault holds the record without its completion file
		fail    bool // the decision fails, so the run exchanges back
	}{
		{"migration.after_lock", false, false},
		{"migration.after_plan", false, false},
		{"migration.after_probe", false, false},
		{"migration.stage.after_record", false, false},
		{"migration.stage.after_lock", false, false},
		{"migration.after_stage_verify", false, false},
		{"migration.after_head_check", false, false},
		{"migration.after_exchange", true, false},
		{"migration.after_decision", true, false},
		{"migration.after_rename", true, false},
		{"migration.after_completion", false, false},
		// During an exchange back: before it the vault is still pending,
		// after it the original is in place and the migration still holds
		// both locks.
		{"migration.back.before_exchange", true, true},
		{"migration.back.after_exchange", false, true},
	}
	for _, step := range steps {
		t.Run(step.point, func(t *testing.T) {
			dir := fd017MigrationFixture(t)
			env, home := fd017EnvHome(t)
			fd017Harness(t, home, "")
			if err := os.WriteFile(filepath.Join(dir, "fd.json"), mustJSON(t, testfixture.PairedFDDoc("FD-060")), 0o644); err != nil {
				t.Fatal(err)
			}
			_, start := fd017InProcess(t, dir)
			reached, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var once, release sync.Once
			var applyErr error
			var result *migration.ApplyResult
			go func() {
				defer close(done)
				result, applyErr = start(func(point string) error {
					if point == step.point {
						once.Do(func() {
							close(reached)
							<-resume
						})
					}
					if step.fail && point == "migration.decision.fail" {
						return os.ErrInvalid // stands for a failed decision
					}
					return nil
				})
			}()
			finish := func() { release.Do(func() { close(resume) }); <-done }
			defer finish()
			select {
			case <-reached:
			case <-done:
				t.Fatalf("apply ended before %s: %v", step.point, applyErr)
			case <-time.After(time.Minute):
				t.Fatalf("apply did not reach %s", step.point)
			}

			before := fd017Listing(t, dir)
			unchanged := func(what string) {
				t.Helper()
				if after := fd017Listing(t, dir); after != before {
					t.Fatalf("%s changed the project while the migration was at %s:\n%s\n--- before\n%s", what, step.point, after, before)
				}
			}
			for _, args := range [][]string{
				{"status"}, {"validate", "FD-003"}, {"doctor"}, {"skill", "fd-new", "x"}, {"mcp", "serve"},
				{"mcp", "serve", "--authoring", "--project-root", dir}, {"sync"},
				{"contract", "show", "FD-008", "--json"}, {"contract", "validate", "FD-008", "SDD-001", "--json"},
				{"attempt", "list", "FD-008", "SDD-001", "--json"}, {"migration", "plan", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering", "--json"},
			} {
				// Ten seconds is less than the lock timeout of the binary.
				res := fd010Run(t, env, dir, 10*time.Second, args...)
				unchanged(strings.Join(args, " "))
				switch args[0] {
				case "status", "mcp":
					if res.code != 0 {
						t.Fatalf("%v at %s: exit %d: %s", args, step.point, res.code, res.stderr)
					}
				case "contract", "attempt":
					if res.code != 0 {
						t.Fatalf("%v at %s: exit %d: %s%s", args, step.point, res.code, res.stdout, res.stderr)
					}
				}
			}
			if step.pending {
				// A-13: the writers of the CLI are refused at once, and nothing
				// is written: not in .forgia, not in the staging directory, not
				// in the project.
				init := fd010Run(t, env, dir, 10*time.Second, "init")
				if init.code == 0 || !strings.Contains(init.stderr, "migration_pending") || !strings.Contains(init.stderr, "forgia migration apply") {
					t.Fatalf("init at %s: exit %d: %s", step.point, init.code, init.stderr)
				}
				unchanged("init")
				create := fd010Run(t, env, dir, 10*time.Second, "contract", "create", "FD-060", "--contract", "fd.json", "--rationale", "Because.", "--actor", "planner", "--json")
				if code, _, message := fd017ErrorRule(t, create.stdout); create.code != 3 || code != "conflict" || !strings.Contains(message, "migration_pending") {
					t.Fatalf("contract create at %s: exit %d: %s", step.point, create.code, create.stdout)
				}
				unchanged("contract create")
				steer := fd010Run(t, env, dir, 10*time.Second, "steering", "init", "--release", "0.9.2", "--local-directory", "vendor/steering", "--json")
				if steer.code == 0 {
					t.Fatalf("steering init at %s was accepted: %s", step.point, steer.stdout)
				}
				unchanged("steering init")
				// The plan reports the state.
				plan := fd010Run(t, env, dir, 10*time.Second, append(fd017PlanArgs, "--json")...)
				if _, rule, _ := fd017ErrorRule(t, plan.stdout); plan.code != 1 || rule != "migration_not_applicable" {
					t.Fatalf("plan at %s: exit %d %s", step.point, plan.code, plan.stdout)
				}
			}
			finish()
			if step.fail {
				if applyErr == nil || !strings.Contains(applyErr.Error(), "migration_verify_failed") || fd017Exists(dir, "forgia") ||
					fd017Exists(dir, ".forgia/migration.json") || !fd017Exists(dir, ".forgia/dev-guide") {
					t.Fatalf("the failed decision did not bring the original back: %v", applyErr)
				}
				return
			}
			if applyErr != nil || !result.Written {
				t.Fatalf("the migration did not complete after the pause: %+v %v", result, applyErr)
			}
		})
	}
}

func TestFD017CopyOfAPendingVaultRefusesEveryWriter(t *testing.T) { // A-36
	dir := fd017MigrationFixture(t)
	env := fd017Env(t)
	digest, start := fd017InProcess(t, dir)
	crash := os.ErrDeadlineExceeded
	if _, err := start(func(point string) error {
		if point == "migration.after_exchange" {
			return crash
		}
		return nil
	}); err == nil {
		t.Fatal("the injected crash did not stop the apply")
	}
	// A copy of the pending vault in another directory, without the parked
	// original, without forgia/ and without a lock file: what a clone of a
	// repository that tracks .forgia holds.
	clone, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(clone, ".forgia"), os.DirFS(filepath.Join(dir, ".forgia"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(clone, ".forgia", ".authoring.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "fd.json"), mustJSON(t, testfixture.PairedFDDoc("FD-060")), 0o644); err != nil {
		t.Fatal(err)
	}
	before := fd017Listing(t, clone)
	unchanged := func(what string) {
		t.Helper()
		if after := fd017Listing(t, clone); after != before {
			t.Fatalf("%s changed the copy:\n%s\n--- before\n%s", what, after, before)
		}
	}
	init := fd010Run(t, env, clone, time.Minute, "init")
	if init.code == 0 || !strings.Contains(init.stderr, "migration_pending") {
		t.Fatalf("init: exit %d %s", init.code, init.stderr)
	}
	unchanged("init")
	create := fd010Run(t, env, clone, time.Minute, "contract", "create", "FD-060", "--contract", "fd.json", "--rationale", "Because.", "--actor", "planner", "--json")
	if code, _, message := fd017ErrorRule(t, create.stdout); create.code != 3 || code != "conflict" || !strings.Contains(message, "migration_pending") {
		t.Fatalf("contract create: exit %d %s", create.code, create.stdout)
	}
	unchanged("contract create")
	status := fd010Run(t, env, clone, time.Minute, "status")
	if status.code != 0 {
		t.Fatalf("status: exit %d %s", status.code, status.stderr)
	}
	unchanged("status")
	// The digest of the in-process plan differs from the one the binary would
	// compute (another tool version); the record holds it, and apply refuses
	// by the state, not by the digest.
	apply := fd010Run(t, env, clone, time.Minute, append(fd017ApplyArgs, "--plan-digest", digest, "--json")...)
	if code, rule, message := fd017ErrorRule(t, apply.stdout); apply.code != 3 || code != "conflict" || rule != "migration_original_missing" ||
		!strings.Contains(message, "project that holds the original") {
		t.Fatalf("apply: exit %d %s", apply.code, apply.stdout)
	}
	unchanged("migration apply")
	plan := fd010Run(t, env, clone, time.Minute, append(fd017PlanArgs, "--json")...)
	if _, rule, _ := fd017ErrorRule(t, plan.stdout); plan.code != 1 || rule != "migration_not_applicable" || !strings.Contains(plan.stdout, `"state":"migration_original_missing"`) {
		t.Fatalf("plan: exit %d %s", plan.code, plan.stdout)
	}
	if fd017Exists(clone, ".forgia/.authoring.lock") {
		t.Fatal("a refused command left a lock file in the copy")
	}
}
