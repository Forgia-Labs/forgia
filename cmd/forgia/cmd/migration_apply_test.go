package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-003: the command `forgia migration apply` (its result and exit
// codes; cases A-01, A-05 to A-07 and A-09 through the command) and `forgia
// init` in an existing vault (the first row of the table of writers that do
// not pass through the store; cases A-13, A-20 and A-25 for that writer).

var applyFlags = []string{"migration", "apply", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering"}

// planDigestOf runs `forgia migration plan --json` in the current directory.
func planDigestOf(t *testing.T) string {
	t.Helper()
	res := runWith(migrationRoot(), "", with(planFlags, "--json")...)
	var out struct {
		Result struct {
			Enable     bool   `json:"enable"`
			PlanDigest string `json:"plan_digest"`
		} `json:"result"`
	}
	if res.exit != 0 || json.Unmarshal([]byte(res.stdout), &out) != nil || out.Result.PlanDigest == "" {
		t.Fatalf("plan: exit %d %q %q", res.exit, res.stdout, res.stderr)
	}
	return out.Result.PlanDigest
}

type applyError struct {
	OK    bool `json:"ok"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details []struct {
			Rule, Path, Message, Repair, State string
		} `json:"details"`
	} `json:"error"`
}

// applyRefused runs apply with --json and returns the exit code and the
// error line.
func applyRefused(t *testing.T, args ...string) (int, applyError) {
	t.Helper()
	res := runWith(migrationRoot(), "", with(with(applyFlags, args...), "--json")...)
	var e applyError
	if err := json.Unmarshal([]byte(res.stdout), &e); err != nil || e.OK || strings.Count(res.stdout, "\n") != 1 {
		t.Fatalf("not one error line: exit %d %q %q", res.exit, res.stdout, res.stderr)
	}
	return res.exit, e
}

func TestMigrationApplyResult(t *testing.T) { // A-01, A-09 through the command
	dir := migrationProject(t)
	digest := planDigestOf(t)
	res := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", digest, "--json")...)
	if res.exit != 0 || res.stderr != "" {
		t.Fatalf("apply: exit %d %q %q", res.exit, res.stdout, res.stderr)
	}
	line, rest, found := strings.Cut(res.stdout, "\n")
	if !found || rest != "" {
		t.Fatalf("--json must print exactly one line: %q", res.stdout)
	}
	if canon, err := contract.Canonical([]byte(line)); err != nil || !bytes.Equal(canon, []byte(line)) {
		t.Fatalf("the line is not canonical JSON: %v", err)
	}
	var out struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &out); err != nil || !out.OK {
		t.Fatalf("%q", line)
	}
	r := out.Result
	if r["written"] != true || r["backup"] != "present" || r["state"] != "completed" || r["plan_digest"] != digest ||
		r["backup_path"] != "forgia" || len(r["source_head"].(string)) != 64 {
		t.Fatalf("result: %v", r)
	}
	if len(r) != 6 {
		t.Fatalf("members of the result without a .git entry: %v", r)
	}
	for _, rel := range []string{".forgia/migration.json", ".forgia/migration-complete.json", ".forgia/steering.toml", "forgia/dev-guide/review-process.md",
		".forgia/fd/FD-001-feature.md", "forgia/fd/FD-001-threat-model.md"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("after apply: %v", err)
		}
	}
	for _, rel := range []string{".forgia/dev-guide", ".forgia/fd/FD-001-threat-model.md"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			t.Errorf("the new vault holds %s", rel)
		}
	}

	// A repeat answers written: false and changes nothing.
	before := projectListing(t, dir)
	again := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", digest, "--json")...)
	if err := json.Unmarshal([]byte(again.stdout), &out); err != nil || again.exit != 0 || out.Result["written"] != false ||
		out.Result["backup"] != "present" || out.Result["state"] != "completed" {
		t.Fatalf("repeat: exit %d %q", again.exit, again.stdout)
	}
	if projectListing(t, dir) != before {
		t.Fatal("the repeated apply changed the project")
	}
	text := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", digest)...)
	if text.exit != 0 || !strings.Contains(text.stdout, "already completed") || !strings.Contains(text.stdout, "backup:       forgia/ (present)") ||
		!strings.Contains(text.stdout, "plan digest:  "+digest) {
		t.Fatalf("text: %+v", text)
	}

	// A clone that holds the record and the completion file and no forgia/.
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
	t.Chdir(clone)
	inClone := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", digest, "--json")...)
	if err := json.Unmarshal([]byte(inClone.stdout), &out); err != nil || inClone.exit != 0 || out.Result["written"] != false || out.Result["backup"] != "absent" {
		t.Fatalf("clone: exit %d %q", inClone.exit, inClone.stdout)
	}
	if _, err := os.Lstat(filepath.Join(clone, ".forgia", ".authoring.lock")); err == nil {
		t.Fatal("a repeated apply created a lock file in the clone")
	}
}

func TestMigrationApplyNamesTheBackupWhenAGitEntryExists(t *testing.T) {
	dir := migrationProject(t)
	testfixture.WriteProjectFile(t, dir, ".git/HEAD", "ref: refs/heads/main\n")
	digest := planDigestOf(t)
	res := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", digest, "--json")...)
	var out struct {
		Result struct {
			Written bool `json:"written"`
			Notice  struct {
				BackupPath       string   `json:"backup_path"`
				GitConfiguration string   `json:"git_configuration"`
				Ways             []string `json:"ways"`
				Limit            string   `json:"limit"`
			} `json:"notice"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &out); err != nil || res.exit != 0 || !out.Result.Written {
		t.Fatalf("exit %d %q %q", res.exit, res.stdout, res.stderr)
	}
	n := out.Result.Notice
	if n.BackupPath != "forgia/" || !strings.Contains(n.GitConfiguration, "changes no Git configuration") || len(n.Ways) != 2 ||
		!strings.Contains(n.Ways[1], "/forgia/") || !strings.Contains(n.Limit, "forgia/private-note.txt") {
		t.Fatalf("notice: %+v", n)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, ".git", "HEAD")); string(data) != "ref: refs/heads/main\n" {
		t.Fatal(".git changed")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, ".git"))
	if len(entries) != 1 {
		t.Fatalf("apply wrote below .git: %v", entries)
	}
	text := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", digest)...)
	if !strings.Contains(text.stdout, "notice:") || !strings.Contains(text.stdout, "git add -- .forgia") {
		t.Fatalf("text: %q", text.stdout)
	}
}

func TestMigrationApplyRefusals(t *testing.T) { // A-05, A-06, A-07 through the command
	t.Run("usage", func(t *testing.T) {
		dir := migrationProject(t)
		before := projectListing(t, dir)
		for name, args := range map[string][]string{
			"no digest":            {},
			"not a digest":         {"--plan-digest", "abc"},
			"an argument":          {"--plan-digest", strings.Repeat("a", 64), "extra"},
			"two source locations": {"--plan-digest", strings.Repeat("a", 64), "--steering-github-repo", "o/r"},
		} {
			exit, e := applyRefused(t, args...)
			if exit != exitUsage || e.Error.Code != "invalid_input" {
				t.Errorf("%s: exit %d %+v", name, exit, e.Error)
			}
		}
		if projectListing(t, dir) != before {
			t.Fatal("a usage error changed the project")
		}
	})
	t.Run("stale plan", func(t *testing.T) {
		dir := migrationProject(t)
		digest := planDigestOf(t)
		exit, e := applyRefused(t, "--plan-digest", strings.Repeat("a", 64))
		if exit != exitConflict || e.Error.Code != "conflict" || len(e.Error.Details) != 1 || e.Error.Details[0].Rule != "migration_plan_stale" {
			t.Fatalf("exit %d %+v", exit, e.Error)
		}
		// Other steering flags than those of the plan.
		res := runWith(migrationRoot(), "", "migration", "apply", "--steering-release", "0.9.3", "--steering-local-directory", "vendor/steering", "--plan-digest", digest, "--json")
		var other applyError
		if json.Unmarshal([]byte(res.stdout), &other) != nil || res.exit != exitConflict || other.Error.Details[0].Rule != "migration_plan_stale" {
			t.Fatalf("other flags: exit %d %q", res.exit, res.stdout)
		}
		text := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", strings.Repeat("a", 64))...)
		if text.exit != exitConflict || !strings.Contains(text.stderr, "[migration_plan_stale]") {
			t.Fatalf("text: %+v", text)
		}
		for _, rel := range []string{"forgia", ".forgia/migration.json"} {
			if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
				t.Fatalf("a refused apply created %s", rel)
			}
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".forgia-") {
				t.Fatalf("a refused apply left %s", e.Name())
			}
		}
	})
	t.Run("the backup name is taken", func(t *testing.T) {
		dir := migrationProject(t)
		testfixture.WriteProjectFile(t, dir, "forgia", "ours\n")
		digest := planDigestOf(t)
		exit, e := applyRefused(t, "--plan-digest", digest)
		if exit != exitConflict || e.Error.Code != "conflict" || e.Error.Details[0].Rule != "migration_backup_exists" {
			t.Fatalf("exit %d %+v", exit, e.Error)
		}
		if data, _ := os.ReadFile(filepath.Join(dir, "forgia")); string(data) != "ours\n" {
			t.Fatal("the entry named forgia was touched")
		}
	})
	t.Run("the plan is not enabled", func(t *testing.T) {
		dir := migrationProject(t)
		if err := os.Remove(filepath.Join(dir, ".forgia", "guardrails", "deny.toml")); err != nil {
			t.Fatal(err)
		}
		digest := planDigestOf(t)
		exit, e := applyRefused(t, "--plan-digest", digest)
		if exit != exitInvalid || e.Error.Code != "precondition_failed" || len(e.Error.Details) == 0 || e.Error.Details[0].Rule != "policy_unusable" {
			t.Fatalf("exit %d %+v", exit, e.Error)
		}
	})
	t.Run("a managed vault", func(t *testing.T) {
		dir := migrationProject(t)
		testfixture.WriteProjectFile(t, dir, ".forgia/steering.toml", "schema = \"x\"\n")
		before := projectListing(t, dir)
		exit, e := applyRefused(t, "--plan-digest", strings.Repeat("a", 64))
		if exit != exitInvalid || e.Error.Code != "precondition_failed" || e.Error.Details[0].Rule != "migration_not_applicable" || e.Error.Details[0].State != "managed" {
			t.Fatalf("exit %d %+v", exit, e.Error)
		}
		if projectListing(t, dir) != before {
			t.Fatal("the refusal changed the project")
		}
	})
	t.Run("no vault", func(t *testing.T) {
		dir, _ := filepath.EvalSymlinks(t.TempDir())
		t.Chdir(dir)
		exit, e := applyRefused(t, "--plan-digest", strings.Repeat("a", 64))
		if exit != exitEnvironment || e.Error.Code != "vault_not_initialized" {
			t.Fatalf("exit %d %+v", exit, e.Error)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("the refused command created %v", entries)
		}
	})
}

func TestMigrationApplyTakesTheSteeringFlagsOfPlan(t *testing.T) {
	apply, plan := newMigrationApplyCmd(), newMigrationPlanCmd()
	for _, name := range []string{"release", "source-name", "github-repo", "local-directory", "https-directory", "catalog-sha256"} {
		mine, theirs := apply.Flags().Lookup("steering-"+name), plan.Flags().Lookup("steering-"+name)
		if mine == nil || theirs == nil || mine.Usage != theirs.Usage || mine.DefValue != theirs.DefValue {
			t.Errorf("--steering-%s differs from forgia migration plan", name)
		}
	}
	if apply.Flags().Lookup("json") == nil || apply.Flags().Lookup("plan-digest") == nil {
		t.Error("no --json or no --plan-digest flag")
	}
}

// runInitIn runs `forgia init --dir dir` in this process with ctx. PATH holds
// no tool, so the optional integrations of init are absent.
func runInitIn(t *testing.T, ctx context.Context, dir string, args ...string) error {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	initCmd.Flags().VisitAll(func(f *pflag.Flag) {
		_ = f.Value.Set(f.DefValue)
		f.Changed = false
	})
	var out, errOut bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(append([]string{"init", "--dir", dir}, args...))
	return rootCmd.ExecuteContext(ctx)
}

const (
	pendingRecord = `{"schema":"forgia.migration/v1","tool":"0.9.2","plan_digest":"1111111111111111111111111111111111111111111111111111111111111111",` +
		`"source_head":"2222222222222222222222222222222222222222222222222222222222222222","staging":".forgia-migration-0123456789abcdef",` +
		`"recovered":[],"manual":[],"inventory":[]}` + "\n"
	authoringLock = ".forgia/.authoring.lock"
)

func TestInitInAnExistingVaultTakesTheVaultLock(t *testing.T) { // A-13, A-20, A-25 for forgia init
	ctx := context.Background()
	lstat := func(dir, rel string) (os.FileInfo, error) {
		return os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	}
	newVault := func(t *testing.T) string {
		t.Helper()
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := runInitIn(t, ctx, dir); err != nil {
			t.Fatalf("init: %v", err)
		}
		return dir
	}
	t.Run("a new vault has no lock file", func(t *testing.T) {
		dir := newVault(t)
		if _, err := lstat(dir, authoringLock); err == nil {
			t.Fatal("init of a new vault created a lock file")
		}
		if _, err := lstat(dir, ".forgia/dev-guide/review-process.md"); err != nil {
			t.Fatal("unmanaged init no longer writes the Dev Guide")
		}
	})
	t.Run("an existing vault is written under its lock", func(t *testing.T) {
		dir := newVault(t)
		if err := os.Remove(filepath.Join(dir, ".forgia", "_dashboard.md")); err != nil {
			t.Fatal(err)
		}
		if err := runInitIn(t, ctx, dir); err != nil {
			t.Fatalf("second init: %v", err)
		}
		if _, err := lstat(dir, ".forgia/_dashboard.md"); err != nil {
			t.Fatal("the second init did not restore the missing scaffold file")
		}
		fi, err := lstat(dir, authoringLock)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("the lock file of the second init: %v %v", fi, err)
		}
	})
	t.Run("a pending vault is refused and gets no lock file", func(t *testing.T) {
		dir := newVault(t)
		testfixture.WriteProjectFile(t, dir, ".forgia/migration.json", pendingRecord)
		if err := os.Remove(filepath.Join(dir, ".forgia", "_dashboard.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(dir, ".forgia", "logs")); err != nil {
			t.Fatal(err)
		}
		before := projectListing(t, dir)
		err := runInitIn(t, ctx, dir)
		if err == nil || vault.CodeOf(err) != vault.CodeConflict || !strings.Contains(err.Error(), "migration_pending") ||
			!strings.Contains(err.Error(), "forgia migration apply") {
			t.Fatalf("init in a pending vault: %v", err)
		}
		if projectListing(t, dir) != before {
			t.Fatal("the refused init changed the vault")
		}
		if _, err := lstat(dir, authoringLock); err == nil {
			t.Fatal("the refused init left a lock file")
		}
		// The same with --steering.
		err = runInitIn(t, ctx, dir, "--steering", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering")
		if err == nil || !strings.Contains(err.Error(), "migration_pending") || projectListing(t, dir) != before {
			t.Fatalf("init --steering in a pending vault: %v", err)
		}
	})
	t.Run("while another writer holds the lock it waits and then fails", func(t *testing.T) {
		dir := newVault(t)
		if err := os.Remove(filepath.Join(dir, ".forgia", "_dashboard.md")); err != nil {
			t.Fatal(err)
		}
		store, err := vault.OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		// The holder stands for a migration that runs: it holds the vault lock.
		holder, err := store.LockVaultForMigration(ctx)
		if err != nil {
			t.Fatal(err)
		}
		before := projectListing(t, dir)
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		start := time.Now()
		err = runInitIn(t, short, dir)
		cancel()
		if err == nil || vault.CodeOf(err) != vault.CodeConflict || !strings.Contains(err.Error(), "locked by another writer") {
			t.Fatalf("init while the lock is held: %v", err)
		}
		if time.Since(start) < 250*time.Millisecond {
			t.Fatal("init did not wait for the lock")
		}
		if projectListing(t, dir) != before {
			t.Fatal("init wrote while the lock was held")
		}
		if err := holder.Release(); err != nil {
			t.Fatal(err)
		}
		if err := runInitIn(t, ctx, dir); err != nil {
			t.Fatalf("init after the lock was released: %v", err)
		}
	})
	t.Run("a lock file that is not owner-only", func(t *testing.T) {
		dir := newVault(t)
		path := filepath.Join(dir, filepath.FromSlash(authoringLock))
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		err := runInitIn(t, ctx, dir)
		if err == nil || vault.CodeOf(err) != vault.CodeConflict || !strings.Contains(err.Error(), "remove it from version control") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("after a migration init works and creates no Dev Guide", func(t *testing.T) {
		dir := migrationProject(t)
		digest := planDigestOf(t)
		if res := runWith(migrationRoot(), "", with(applyFlags, "--plan-digest", digest, "--json")...); res.exit != 0 {
			t.Fatalf("apply: %q %q", res.stdout, res.stderr)
		}
		if err := os.Remove(filepath.Join(dir, ".forgia", "_dashboard.md")); err != nil {
			t.Fatal(err)
		}
		backup := projectListing(t, filepath.Join(dir, "forgia"))
		if err := runInitIn(t, ctx, dir); err != nil {
			t.Fatalf("init after the migration: %v", err)
		}
		if _, err := lstat(dir, ".forgia/dev-guide"); err == nil {
			t.Fatal("init created a Dev Guide in the migrated vault")
		}
		if _, err := lstat(dir, ".forgia/_dashboard.md"); err != nil {
			t.Fatal("init did not restore the scaffold file")
		}
		if projectListing(t, filepath.Join(dir, "forgia")) != backup {
			t.Fatal("init touched forgia/")
		}
	})
}

// Review of SDD-003, first finding: whether the Dev Guide of the template is
// copied is decided inside the vault lock, not before it. An init that
// starts on an unmanaged vault and waits for the lock while the vault
// becomes managed (a migration ran meanwhile) writes no Dev Guide into the
// managed vault, and its closing text follows the same decision.
func TestInitDecidesTheDevGuideUnderTheVaultLock(t *testing.T) {
	ctx := context.Background()
	tempProject := func() string {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	// The manifest of a managed vault, to make the waiting vault managed.
	managed := tempProject()
	if err := runInitIn(t, ctx, managed, "--steering", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering"); err != nil {
		t.Fatalf("managed init: %v", err)
	}
	manifest, err := os.ReadFile(filepath.Join(managed, ".forgia", "steering.toml"))
	if err != nil {
		t.Fatal(err)
	}

	// waitingInit runs init on an existing unmanaged vault without a Dev
	// Guide while its lock is held, lets change run when init waits, releases
	// the lock and returns the vault, the result and what init printed.
	waitingInit := func(t *testing.T, change func(dir string)) (string, error, string) {
		t.Helper()
		dir := tempProject()
		if err := runInitIn(t, ctx, dir); err != nil {
			t.Fatalf("init: %v", err)
		}
		for _, rel := range []string{".forgia/dev-guide", ".forgia/_dashboard.md"} {
			if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
		}
		store, err := vault.OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		held, err := store.LockVault(ctx)
		if err != nil {
			t.Fatal(err)
		}
		initCmd.Flags().VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
		var out, errOut bytes.Buffer
		rootCmd.SetOut(&out)
		rootCmd.SetErr(&errOut)
		rootCmd.SetArgs([]string{"init", "--dir", dir})
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout := os.Stdout
		os.Stdout = w
		printed := make(chan string, 1)
		go func() {
			data, _ := io.ReadAll(r)
			printed <- string(data)
		}()
		done := make(chan error, 1)
		go func() { done <- rootCmd.ExecuteContext(ctx) }()
		// init reads the state of the vault and then waits for the lock.
		select {
		case err := <-done:
			os.Stdout = stdout
			t.Fatalf("init did not wait for the vault lock: %v", err)
		case <-time.After(700 * time.Millisecond):
		}
		change(dir)
		if err := held.Release(); err != nil {
			t.Fatal(err)
		}
		result := <-done
		os.Stdout = stdout
		_ = w.Close()
		text := <-printed
		_ = r.Close()
		return dir, result, text
	}
	t.Run("the vault became managed while init waited", func(t *testing.T) {
		dir, err, text := waitingInit(t, func(dir string) {
			testfixture.WriteProjectFile(t, dir, ".forgia/steering.toml", string(manifest))
		})
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".forgia", "dev-guide")); err == nil {
			t.Fatal("init wrote the Dev Guide into a vault that was managed when it wrote")
		}
		if _, err := os.Lstat(filepath.Join(dir, ".forgia", "_dashboard.md")); err != nil {
			t.Fatal("init did not write the rest of the scaffold")
		}
		if !strings.Contains(text, "forgia steering add") || strings.Contains(text, "dev-guide") {
			t.Fatalf("the closing text does not follow the decision made under the lock:\n%s", text)
		}
	})
	t.Run("an unmanaged vault still gets its Dev Guide", func(t *testing.T) {
		dir, err, text := waitingInit(t, func(string) {})
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".forgia", "dev-guide", "review-process.md")); err != nil {
			t.Fatal("init of an unmanaged vault no longer writes the Dev Guide")
		}
		if !strings.Contains(text, ".forgia/dev-guide/lang/") {
			t.Fatalf("the closing text of an unmanaged vault changed:\n%s", text)
		}
	})
}
