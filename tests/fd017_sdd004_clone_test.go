package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
	"github.com/forgia-labs/forgia/internal/testfixture"
)

// FD-017 SDD-004: resume from a clone (TEST-2 of the SDD; cases E-04 to E-07
// and E-13). Every repository is built by the test with a real `git clone`.
// Git is run by the test only: the Forgia binary runs with a PATH that holds
// no tool, so it cannot run Git, and the tests compare the Git directory and
// the root ignore file around every Forgia command.
//
// Case E-03, a new managed vault, is TestSteeringVaultGitClone in
// steering_clone_test.go. It is kept as it is and is not repeated here.

// fd017RequireGit returns the path of git. Without Git the gate FAILS: a run
// that cannot build a clone is never reported as passed or skipped (case
// E-07).
func fd017RequireGit(t testing.TB) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is required: the clone cases of FD-017 cannot run without it, and a run without Git is a failed run, not a skipped one (%v)", err)
	}
	return path
}

// fd017Git runs git in dir with a configuration of its own (no system, global
// or inherited GIT_* setting) and returns its standard output.
type fd017Git struct {
	t    *testing.T
	path string
	env  []string
}

func fd017NewGit(t *testing.T) *fd017Git {
	t.Helper()
	return &fd017Git{t: t, path: fd017RequireGit(t), env: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
	}}
}

func (g *fd017Git) run(dir string, args ...string) string {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.path, args...)
	cmd.Dir = dir
	cmd.Env = g.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		g.t.Fatalf("git %v: %v\n%s%s", args, err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

// commit records the index as one commit.
func (g *fd017Git) commit(dir, message string) {
	g.t.Helper()
	g.run(dir, "-c", "user.name=Forgia Test", "-c", "user.email=forgia-test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", message)
}

// clone makes a real clone of origin in a new directory and returns it.
func (g *fd017Git) clone(origin string) string {
	g.t.Helper()
	clone := filepath.Join(fd017Dir(g.t), "clone")
	g.run(origin, "clone", "--quiet", "--no-hardlinks", origin, clone)
	return clone
}

// tracked lists the paths of the commit HEAD.
func (g *fd017Git) tracked(dir string) []string {
	g.t.Helper()
	return strings.Fields(g.run(dir, "ls-tree", "-r", "--name-only", "HEAD"))
}

// fd017GitFiles is the state of every file that belongs to Git in a project:
// the whole Git directory and the root ignore file. Forgia must leave it as
// it is.
func fd017GitFiles(t *testing.T, dir string) string {
	t.Helper()
	state := fd017Listing(t, filepath.Join(dir, ".git"))
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return state + "\n.gitignore absent"
	}
	return state + "\n.gitignore " + sha256Hex(data)
}

func TestFD017SDD004GitPreflight(t *testing.T) { // E-07
	git := fd017RequireGit(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, git, "--version").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "git version ") {
		t.Fatalf("git --version: %v\n%s", err, out)
	}
}

// fd017GateProbe stands for a test in which the Git gate runs: it records
// whether the gate failed or skipped it.
type fd017GateProbe struct {
	testing.TB
	failed, skipped bool
	message         string
}

func (p *fd017GateProbe) Helper() {}
func (p *fd017GateProbe) Fatalf(format string, args ...any) {
	p.failed, p.message = true, fmt.Sprintf(format, args...)
	runtime.Goexit()
}
func (p *fd017GateProbe) Fatal(args ...any) {
	p.failed, p.message = true, fmt.Sprint(args...)
	runtime.Goexit()
}
func (p *fd017GateProbe) FailNow()              { p.failed = true; runtime.Goexit() }
func (p *fd017GateProbe) Skip(args ...any)      { p.skipped = true; runtime.Goexit() }
func (p *fd017GateProbe) Skipf(string, ...any)  { p.skipped = true; runtime.Goexit() }
func (p *fd017GateProbe) SkipNow()              { p.skipped = true; runtime.Goexit() }
func (p *fd017GateProbe) Errorf(string, ...any) { p.failed = true }
func (p *fd017GateProbe) Error(...any)          { p.failed = true }
func (p *fd017GateProbe) Fail()                 { p.failed = true }

// run calls the gate in a goroutine of its own, because a failing or
// skipping gate ends the goroutine it runs in.
func (p *fd017GateProbe) run(gate func(testing.TB)) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		gate(p)
	}()
	<-done
}

func TestFD017SDD004GitMissingFailsTheGate(t *testing.T) { // E-07
	// With Git on PATH the gate passes: nothing fails, nothing is skipped.
	with := &fd017GateProbe{}
	with.run(func(tb testing.TB) { fd017RequireGit(tb) })
	if with.failed || with.skipped {
		t.Fatalf("the gate did not pass with git on PATH: failed %v, skipped %v: %s", with.failed, with.skipped, with.message)
	}
	// Without Git on PATH it fails, and it does not skip.
	t.Setenv("PATH", t.TempDir())
	if _, err := exec.LookPath("git"); err == nil {
		t.Fatal("git is still found on an empty PATH")
	}
	without := &fd017GateProbe{}
	without.run(func(tb testing.TB) { fd017RequireGit(tb) })
	if !without.failed || without.skipped {
		t.Fatalf("without git the gate must fail and must not skip: failed %v, skipped %v", without.failed, without.skipped)
	}
	if !strings.Contains(without.message, "git is required") || !strings.Contains(without.message, "failed run") {
		t.Fatalf("the failure does not say why: %q", without.message)
	}
}

// fd017CustomIgnore is a custom ignore file that the migration carries: it
// excludes both lock paths and none of the files a clone needs, and its other
// patterns are not anchored, so they also match names below a package.
const fd017CustomIgnore = "# Ignore rules of this team\n/.authoring.lock\n/archive/.archive.lock\n*.tmp\nlogs/\nrun/\nscratch/\n"

// fd017ClonePackage is a generated package with members below directories
// named run, logs and scratch, at the top of the package and deeper.
func fd017ClonePackage(t *testing.T) steeringtest.Package {
	t.Helper()
	guide := func(id, path string) steeringtest.Guide {
		return steeringtest.Guide{ID: id, Title: "Guide " + id, Path: path, Body: "# " + id + "\n\n" + steeringtest.Marker("bench-guides", id) + "\n"}
	}
	return steeringtest.Build(t, steeringtest.Spec{ID: "bench-guides", Version: "1.0.0", Guides: []steeringtest.Guide{
		guide("common", "guides/common.md"),
		guide("operate", "run/operate.md"),
		guide("reading", "logs/reading.md"),
		guide("result", "examples/run/logs/result.md"),
		guide("draft", "scratch/draft.md"),
	}})
}

// fd017CloneOrigin builds the source repository of the clone cases: a Git
// repository whose vault was scaffolded by 0.9.1, with a legacy family, a
// paired family with a finalized attempt, a private note inside the vault
// that the root ignore file excludes by its path, and the package directory.
// ignore, when not empty, replaces the generated ignore file of the vault.
func fd017CloneOrigin(t *testing.T, git *fd017Git, ignore string) string {
	t.Helper()
	dir := fd017Dir(t)
	git.run(dir, "init", "-q")
	testfixture.Scaffold091(t, dir)
	w := func(rel, content string) { testfixture.WriteProjectFile(t, dir, rel, content) }
	if ignore != "" {
		w(".forgia/.gitignore", ignore)
	}
	w(".forgia/fd/FD-003-fd-arch-review.md", testfixture.LegacyFD("FD-003", "closed"))
	w(".forgia/sdd/FD-003/SDD-001-fd-arch-review-command.md", testfixture.LegacySDD("FD-003", "SDD-001", "done", "Body."))
	w(".forgia/private-note.txt", "A note that must stay on this machine.\n")
	w(".gitignore", "/.forgia/private-note.txt\n")
	w("vendor/steering/readme.md", "Packages are placed here.\n")
	fx := testfixture.NewPaired(t, dir)
	fx.Family("FD-008", nil, nil, nil)
	fx.Deliver("FD-008", "SDD-001", "a-1", nil)
	// A vault that 0.9.2 never wrote has no lock file.
	if err := os.Remove(filepath.Join(dir, ".forgia", ".authoring.lock")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fd017BackupPaths returns the lines of a `git add -n` listing that name a
// path of the backup.
func fd017BackupPaths(listing string) []string {
	var out []string
	for _, line := range strings.Split(listing, "\n") {
		if strings.Contains(line, "'forgia/") {
			out = append(out, line)
		}
	}
	return out
}

// fd017CloneAfterMigration is cases E-04 (the generated ignore file, replaced
// by the template) and E-05 (a carried custom ignore file).
func fd017CloneAfterMigration(t *testing.T, ignore string) {
	git := fd017NewGit(t)
	env := fd017Env(t) // PATH holds no tool: Forgia cannot run git
	origin := fd017CloneOrigin(t, git, ignore)
	note := sha256Hex([]byte("A note that must stay on this machine.\n"))
	gitFiles := fd017GitFiles(t, origin)
	gitUntouched := func(dir, want, after string) {
		t.Helper()
		if got := fd017GitFiles(t, dir); got != want {
			t.Fatalf("%s changed a Git file of the project:\n%s\n--- before\n%s", after, got, want)
		}
	}

	// Migration in the source project.
	p := fd017PlanOf(t, env, origin)
	if !p.Enable || p.Notice == nil || p.Notice.BackupPath != "forgia/" || len(p.Notice.Ways) != 2 {
		t.Fatalf("plan: enable %v, notice %+v", p.Enable, p.Notice)
	}
	if ignore == "" {
		if p.Gitignore.Kind != "generated" || p.Gitignore.Action != "template" || len(p.Gitignore.OwnedFiles) != 0 {
			t.Fatalf("gitignore: %+v", p.Gitignore)
		}
	} else if p.Gitignore.Kind != "custom" || p.Gitignore.Action != "carry" ||
		len(p.Gitignore.OwnedFiles) != 1 || p.Gitignore.OwnedFiles[0] != ".forgia/steering/.gitignore" {
		t.Fatalf("gitignore: %+v", p.Gitignore)
	}
	r := fd017ApplyOf(t, env, origin, p.PlanDigest)
	if r["written"] != true || r["backup"] != "present" || r["notice"] == nil {
		t.Fatalf("apply: %v", r)
	}
	if ignore == "" {
		fd017IgnoreIsTemplate(t, origin)
	} else {
		// E-05: the custom file is carried byte for byte, and Forgia's own file
		// below steering/ is new.
		if data, err := os.ReadFile(filepath.Join(origin, ".forgia", ".gitignore")); err != nil || string(data) != ignore {
			t.Fatalf("the custom ignore file was not carried as it is: %q %v", data, err)
		}
		if !fd017Exists(origin, ".forgia/steering/.gitignore") {
			t.Fatal("the vault lacks the ignore file that Forgia owns below steering/")
		}
	}
	// The private note is in the backup only, where the root rule written for
	// .forgia/ no longer names it.
	if fd017Exists(origin, ".forgia/private-note.txt") || fd017FileDigests(t, filepath.Join(origin, "forgia"))["private-note.txt"] != note {
		t.Fatal("the private note is not in the backup alone")
	}

	// Work in the new vault: a package with members below run/ and logs/, from
	// the project directory, and one completed write.
	pkg := fd017ClonePackage(t)
	fd017Add(t, env, origin, pkg)
	if err := os.WriteFile(filepath.Join(origin, "fd.json"), mustJSON(t, testfixture.PairedFDDoc("FD-060")), 0o644); err != nil {
		t.Fatal(err)
	}
	fd017JSON(t, env, origin, 0, "contract", "create", "FD-060", "--contract", "fd.json", "--rationale", "Because.", "--actor", "planner")
	sourceResolve := fd010Run(t, env, origin, time.Minute, "steering", "resolve", "--json")
	if sourceResolve.code != 0 || strings.Count(sourceResolve.stdout, `"ref":`) != len(pkg.Spec.Guides) {
		t.Fatalf("steering resolve in the source: exit %d\n%s", sourceResolve.code, sourceResolve.stdout)
	}
	// Plan, apply, steering add and a store write: no Git file changed.
	gitUntouched(origin, gitFiles, "the migration and the work after it")
	steeringFiles := fd017FileDigests(t, filepath.Join(origin, ".forgia", "steering"))
	members := 0
	for rel := range steeringFiles {
		if strings.Contains(rel, "/run/") || strings.Contains(rel, "/logs/") {
			members++
		}
	}
	if members < 3 {
		t.Fatalf("the installed package has %d members below run/ and logs/: %v", members, steeringFiles)
	}

	// The backup stays local: only the vault and the package directory are
	// staged, by name.
	git.run(origin, "add", "--", ".forgia", "vendor")
	if out := git.run(origin, "ls-files", "--", "forgia", ".forgia/.authoring.lock", ".forgia/archive/.archive.lock", ".forgia/private-note.txt"); out != "" {
		t.Fatalf("staging by name tracked local material:\n%s", out)
	}
	// What `git add -A` would do instead: it would add the backup, and with
	// it the private note that the root rule no longer names.
	all := fd017BackupPaths(git.run(origin, "add", "-n", "-A"))
	if len(all) == 0 || !strings.Contains(strings.Join(all, "\n"), "'forgia/private-note.txt'") {
		t.Fatalf("`git add -n -A` does not list the backup and the private note in it:\n%s", strings.Join(all, "\n"))
	}
	// The second supported way: the test, not Forgia, excludes the backup.
	exclude := filepath.Join(origin, ".git", "info", "exclude")
	f, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("/forgia/\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if left := fd017BackupPaths(git.run(origin, "add", "-n", "-A")); len(left) != 0 {
		t.Fatalf("with /forgia/ in .git/info/exclude `git add -n -A` still lists backup paths:\n%s", strings.Join(left, "\n"))
	}
	git.commit(origin, "Snapshot only the migrated vault")
	tracked := git.tracked(origin)
	for _, path := range tracked {
		if strings.HasPrefix(path, "forgia/") || strings.Contains(path, "private-note") || strings.HasSuffix(path, ".lock") {
			t.Errorf("the commit tracks %s", path)
		}
	}
	if len(tracked) < 20 || t.Failed() {
		t.Fatalf("the commit tracks %d paths", len(tracked))
	}

	// The clone.
	clone := git.clone(origin)
	for _, rel := range []string{".forgia/.authoring.lock", ".forgia/archive/.archive.lock", "forgia", ".forgia/private-note.txt", ".gitignore"} {
		if fd017Exists(clone, rel) {
			t.Errorf("the clone holds %s", rel)
		}
	}
	fd017SameFiles(t, "package files in the clone", fd017FileDigests(t, filepath.Join(clone, ".forgia", "steering")), steeringFiles)
	if ignore != "" {
		if data, err := os.ReadFile(filepath.Join(clone, ".forgia", ".gitignore")); err != nil || string(data) != ignore {
			t.Fatalf("the custom ignore file of the clone: %q %v", data, err)
		}
	}
	cloneGitFiles := fd017GitFiles(t, clone)

	// Before any writer: the state of the migration is read without a lock.
	if state := fd017MigrationState(t, env, clone); state["state"] != "completed" || state["backup"] != "absent" || state["completion"] != "present" {
		t.Fatalf("migration plan in the clone: %v", state)
	}
	again := fd010Run(t, env, clone, time.Minute, append(fd017ApplyArgs, "--plan-digest", p.PlanDigest, "--json")...)
	if rr := fd017Result(t, again.stdout); again.code != 0 || rr["written"] != false || rr["backup"] != "absent" || rr["state"] != "completed" {
		t.Fatalf("migration apply in the clone: exit %d %s", again.code, again.stdout)
	}
	if fd017Exists(clone, ".forgia/.authoring.lock") || fd017Exists(clone, "forgia") {
		t.Fatal("reading the migration state in the clone created a lock file or a backup")
	}

	// Offline resume: restore accepts the installed copy, resolve prints the
	// bytes of the source.
	restored := fd017JSON(t, env, clone, 0, "steering", "restore")
	if packages, _ := restored["packages"].([]any); len(packages) != 1 || packages[0].(map[string]any)["from"] != "installed" {
		t.Fatalf("steering restore in the clone: %v", restored)
	}
	cloneResolve := fd010Run(t, env, clone, time.Minute, "steering", "resolve", "--json")
	if cloneResolve.code != 0 || cloneResolve.stdout != sourceResolve.stdout {
		t.Fatalf("steering resolve differs in the clone:\n got %s\nwant %s", cloneResolve.stdout, sourceResolve.stdout)
	}

	// Writers work in the clone, and the lock that the first one needs is
	// owner-only.
	if err := os.WriteFile(filepath.Join(clone, "fd.json"), mustJSON(t, testfixture.PairedFDDoc("FD-061")), 0o644); err != nil {
		t.Fatal(err)
	}
	fd017JSON(t, env, clone, 0, "contract", "create", "FD-061", "--contract", "fd.json", "--rationale", "Because.", "--actor", "planner")
	if fi, err := os.Lstat(filepath.Join(clone, ".forgia", ".authoring.lock")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the lock file of the clone: %v %v", fi, err)
	}
	if init := fd010Run(t, env, clone, time.Minute, "init"); init.code != 0 || fd017Exists(clone, ".forgia/dev-guide") {
		t.Fatalf("init in the clone: exit %d %s", init.code, init.stderr)
	}
	for _, args := range [][]string{{"contract", "validate", "FD-008", "SDD-001"}, {"contract", "validate", "FD-060"}, {"contract", "validate", "FD-061"}} {
		if v := fd017JSON(t, env, clone, 0, args...); v["valid"] != true || v["stale"] != false {
			t.Fatalf("%v in the clone: %v", args, v)
		}
	}
	if l := fd017JSON(t, env, clone, 0, "attempt", "list", "FD-008", "SDD-001"); l["verified"] != true {
		t.Fatalf("attempt list in the clone: %v", l)
	}
	// The name of the backup stays closed in a vault that holds the record,
	// also here, where another directory of that name could appear.
	if state := fd017MigrationState(t, env, clone); state["state"] != "completed" || state["backup"] != "absent" {
		t.Fatalf("migration plan in the clone after the writes: %v", state)
	}
	gitUntouched(clone, cloneGitFiles, "Forgia in the clone")
	// The lock file of the clone is local: Git does not see it.
	if out := git.run(clone, "status", "--porcelain", "--", ".forgia/.authoring.lock"); out != "" {
		t.Fatalf("Git sees the lock file of the clone: %s", out)
	}
}

func TestFD017SDD004CloneAfterMigration(t *testing.T) { // E-04
	fd017CloneAfterMigration(t, "")
}

func TestFD017SDD004CloneAfterMigrationWithCustomIgnore(t *testing.T) { // E-05
	fd017CloneAfterMigration(t, fd017CustomIgnore)
}

func TestFD017SDD004CloneWithATrackedLock(t *testing.T) { // E-06
	git := fd017NewGit(t)
	env := fd017Env(t)
	origin := fd017Dir(t)
	git.run(origin, "init", "-q")
	if r := fd010Run(t, env, origin, time.Minute, fd017ManagedInit...); r.code != 0 {
		t.Fatalf("init --steering: exit %d: %s", r.code, r.stderr)
	}
	pkg := fd017ClonePackage(t)
	fd017Add(t, env, origin, pkg)
	const lock = ".forgia/.authoring.lock"
	if fi, err := os.Lstat(filepath.Join(origin, lock)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the lock file of the source: %v %v", fi, err)
	}
	// The lock file is tracked on purpose: the ignore file excludes it, so it
	// takes --force.
	git.run(origin, "add", "--", ".forgia", "vendor")
	git.run(origin, "add", "--force", "--", lock)
	git.commit(origin, "Snapshot with the lock file")
	clone := git.clone(origin)
	lockPath := filepath.Join(clone, filepath.FromSlash(lock))
	fi, err := os.Lstat(lockPath)
	if err != nil {
		t.Fatalf("the tracked lock file is not in the clone: %v", err)
	}
	if fi.Mode().Perm()&0o077 == 0 {
		// Git writes a tracked file with the bits the umask leaves; with a
		// umask that removes every group and other bit, give the file the mode
		// it has in a clone made under the usual umask.
		if err := os.Chmod(lockPath, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := fd017Listing(t, clone)
	unchanged := func(what string) {
		t.Helper()
		if after := fd017Listing(t, clone); after != before {
			t.Fatalf("%s changed the clone:\n%s\n--- before\n%s", what, after, before)
		}
	}
	const repair = "remove it from version control (git rm --cached) and delete it"
	refused := func(what, code, message string) {
		t.Helper()
		if code != "conflict" || !strings.Contains(message, "lock file is not owner-only") || !strings.Contains(message, repair) {
			t.Fatalf("%s was not refused with conflict and the repair: %s: %s", what, code, message)
		}
		unchanged(what)
	}
	contractFile := filepath.Join(fd017Dir(t), "fd.json")
	if err := os.WriteFile(contractFile, mustJSON(t, testfixture.PairedFDDoc("FD-060")), 0o644); err != nil {
		t.Fatal(err)
	}
	next := steeringtest.Build(t, steeringtest.MarkedSpec("other-guides", "1.0.0", "one"))
	steeringtest.WriteFile(t, clone, steeringtest.SourceDir+"/"+next.Asset(), next.Archive)
	before = fd017Listing(t, clone)

	// Every writer of the CLI store.
	cli := map[string][]string{
		"contract create":  {"contract", "create", "FD-060", "--contract", contractFile, "--rationale", "Because.", "--actor", "planner"},
		"steering add":     {"steering", "add", next.Spec.ID + "@" + next.Spec.Version, "--source", "project", "--asset", next.Asset(), "--sha256", next.ArchiveSHA256, "--package-digest", next.PackageDigest},
		"steering restore": {"steering", "restore"},
	}
	names := make([]string, 0, len(cli))
	for name := range cli {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		res := fd010Run(t, env, clone, time.Minute, append(cli[name], "--json")...)
		code, _, message := fd017ErrorRule(t, res.stdout)
		if res.code != 3 {
			t.Fatalf("%s: exit %d, want 3: %s", name, res.code, res.stdout)
		}
		refused(name, code, message)
	}
	// forgia init in the existing vault takes the same lock.
	init := fd010Run(t, env, clone, time.Minute, "init")
	if init.code == 0 || !strings.Contains(init.stderr, "conflict") {
		t.Fatalf("init: exit %d: %s", init.code, init.stderr)
	}
	refused("init", "conflict", init.stderr)

	// The write tools of both servers: a legacy document, a paired contract,
	// an architecture file.
	for _, mode := range []struct {
		name string
		args []string
	}{{"ordinary", nil}, {"authoring", []string{"--project-root", clone, "--authoring"}}} {
		cwd := clone
		if mode.args != nil {
			cwd = t.TempDir()
		}
		c := startAuthoring(t, env, cwd, mode.args...)
		c.rpc("initialize", nil)
		calls := map[string]map[string]any{
			"forgia_vault_fd_create": {"id": "FD-070", "title": "A legacy feature", "body": fd011FDBody, "author": "fixture"},
			"forgia_vault_contract_create": {"kind": "fd", "id": "FD-071", "contract": testfixture.PairedFDDoc("FD-071"),
				"rationale": "Because.", "actor": map[string]any{"kind": "agent", "name": "planner"}},
		}
		tools := make([]string, 0, len(calls))
		for tool := range calls {
			tools = append(tools, tool)
		}
		sort.Strings(tools)
		for _, tool := range tools {
			got, isErr := c.tool(tool, calls[tool])
			e, _ := got["error"].(map[string]any)
			if !isErr || e == nil {
				t.Fatalf("%s server: %s was accepted: %v", mode.name, tool, got)
			}
			code, _ := e["code"].(string)
			message, _ := e["message"].(string)
			refused(mode.name+" "+tool, code, message)
		}
		c.close()
	}
	// Reads still work, and they do not need the lock.
	if res := fd010Run(t, env, clone, time.Minute, "steering", "resolve", "--json"); res.code != 0 {
		t.Fatalf("steering resolve: exit %d %s", res.code, res.stdout)
	}
	unchanged("steering resolve")

	// The repair that the message names: the file leaves version control and
	// is deleted; the next writer creates it again, owner-only.
	git.run(clone, "rm", "-q", "--cached", "--", lock)
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	fd017JSON(t, env, clone, 0, cli["contract create"]...)
	if fi, err := os.Lstat(lockPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the lock file after the repair: %v %v", fi, err)
	}
	if out := git.run(clone, "status", "--porcelain", "--", lock); strings.TrimSpace(out) != "D  "+lock {
		t.Fatalf("after the repair Git should see only the staged removal of the lock file: %q", out)
	}
}

func TestFD017SDD004CloneOfAPendingVault(t *testing.T) { // E-13
	git := fd017NewGit(t)
	env := fd017Env(t)
	origin := fd017CloneOrigin(t, git, "")
	// The migration stops right after the exchange (the pending state of case
	// A-13): .forgia is the new vault with the record and without a
	// completion file, and the original is parked in the staging directory.
	digest, start := fd017InProcess(t, origin)
	if _, err := start(func(point string) error {
		if point == "migration.after_exchange" {
			return os.ErrDeadlineExceeded // stands for a crash
		}
		return nil
	}); err == nil {
		t.Fatal("the injected crash did not stop the apply")
	}
	if !fd017Exists(origin, ".forgia/migration.json") || fd017Exists(origin, ".forgia/migration-complete.json") || fd017Exists(origin, "forgia") {
		t.Fatal("the source is not a pending vault")
	}
	var staging string
	entries, err := os.ReadDir(origin)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".forgia-migration-") {
			staging = e.Name()
		}
	}
	if staging == "" || !fd017Exists(origin, staging+"/.forgia/dev-guide") {
		t.Fatalf("the original is not parked in a staging directory: %q", staging)
	}

	// Staged the same way as a completed vault: the vault and the package
	// directory by name. The parked original and the lock file stay local.
	git.run(origin, "add", "--", ".forgia", "vendor")
	git.commit(origin, "Snapshot of a vault whose migration is pending")
	for _, path := range git.tracked(origin) {
		if strings.HasPrefix(path, staging) || strings.HasPrefix(path, "forgia/") || strings.HasSuffix(path, ".lock") || path == ".forgia/migration-complete.json" {
			t.Fatalf("the commit tracks %s", path)
		}
	}
	// The clone is taken as it is: no command ran in it before the checks
	// (forgia steering restore would create a lock file).
	clone := git.clone(origin)
	if !fd017Exists(clone, ".forgia/migration.json") || fd017Exists(clone, ".forgia/migration-complete.json") ||
		fd017Exists(clone, "forgia") || fd017Exists(clone, staging) || fd017Exists(clone, ".forgia/.authoring.lock") {
		t.Fatal("the clone is not a pending vault without its original")
	}
	contractFile := filepath.Join(fd017Dir(t), "fd.json")
	if err := os.WriteFile(contractFile, mustJSON(t, testfixture.PairedFDDoc("FD-060")), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := fd017ClonePackage(t)
	steeringtest.WriteFile(t, clone, steeringtest.SourceDir+"/"+pkg.Asset(), pkg.Archive)
	before := fd017Listing(t, clone)
	unchanged := func(what string) {
		t.Helper()
		if after := fd017Listing(t, clone); after != before {
			t.Fatalf("%s changed the clone:\n%s\n--- before\n%s", what, after, before)
		}
	}
	pending := func(what, code, message string) {
		t.Helper()
		if code != "conflict" || !strings.Contains(message, "migration_pending") || !strings.Contains(message, "forgia migration apply") {
			t.Fatalf("%s was not refused with migration_pending: %s: %s", what, code, message)
		}
		unchanged(what)
	}

	// The state, read without a lock.
	if state := fd017MigrationState(t, env, clone); state["state"] != "migration_original_missing" || state["backup"] != "absent" || state["completion"] != "absent" {
		t.Fatalf("migration plan in the clone: %v", state)
	}
	unchanged("migration plan")

	// Every writer of the CLI.
	cli := map[string][]string{
		"contract create": {"contract", "create", "FD-060", "--contract", contractFile, "--rationale", "Because.", "--actor", "planner"},
		"steering add": {"steering", "add", pkg.Spec.ID + "@" + pkg.Spec.Version, "--source", "project", "--asset", pkg.Asset(),
			"--sha256", pkg.ArchiveSHA256, "--package-digest", pkg.PackageDigest},
		"steering restore": {"steering", "restore"},
		"lifecycle set": {"lifecycle", "set", "FD-008", "--to", "closed", "--expected-revision", strings.Repeat("0", 64),
			"--actor", "coordinator", "--reason", "Closed."},
	}
	names := make([]string, 0, len(cli))
	for name := range cli {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		res := fd010Run(t, env, clone, time.Minute, append(cli[name], "--json")...)
		code, _, message := fd017ErrorRule(t, res.stdout)
		if res.code != 3 {
			t.Fatalf("%s: exit %d, want 3: %s", name, res.code, res.stdout)
		}
		pending(name, code, message)
	}
	init := fd010Run(t, env, clone, time.Minute, "init")
	if init.code == 0 {
		t.Fatalf("init was accepted: %s", init.stderr)
	}
	pending("init", "conflict", init.stderr)

	// The write tools of both servers.
	for _, mode := range []struct {
		name string
		args []string
	}{{"ordinary", nil}, {"authoring", []string{"--project-root", clone, "--authoring"}}} {
		cwd := clone
		if mode.args != nil {
			cwd = t.TempDir()
		}
		c := startAuthoring(t, env, cwd, mode.args...)
		c.rpc("initialize", nil)
		calls := map[string]map[string]any{
			"forgia_vault_fd_create": {"id": "FD-070", "title": "A legacy feature", "body": fd011FDBody, "author": "fixture"},
			"forgia_vault_contract_create": {"kind": "fd", "id": "FD-071", "contract": testfixture.PairedFDDoc("FD-071"),
				"rationale": "Because.", "actor": map[string]any{"kind": "agent", "name": "planner"}},
		}
		tools := make([]string, 0, len(calls))
		for tool := range calls {
			tools = append(tools, tool)
		}
		sort.Strings(tools)
		for _, tool := range tools {
			got, isErr := c.tool(tool, calls[tool])
			e, _ := got["error"].(map[string]any)
			if !isErr || e == nil {
				t.Fatalf("%s server: %s was accepted: %v", mode.name, tool, got)
			}
			code, _ := e["code"].(string)
			message, _ := e["message"].(string)
			pending(mode.name+" "+tool, code, message)
		}
		c.close()
	}

	// apply cannot complete here: the original is in another project.
	apply := fd010Run(t, env, clone, time.Minute, append(fd017ApplyArgs, "--plan-digest", digest, "--json")...)
	if code, rule, message := fd017ErrorRule(t, apply.stdout); apply.code != 3 || code != "conflict" || rule != "migration_original_missing" ||
		!strings.Contains(message, "project that holds the original") {
		t.Fatalf("apply in the clone: exit %d %s", apply.code, apply.stdout)
	}
	unchanged("migration apply")
	// Reads work.
	if status := fd010Run(t, env, clone, time.Minute, "status"); status.code != 0 {
		t.Fatalf("status: exit %d %s", status.code, status.stderr)
	}
	unchanged("status")
	if fd017Exists(clone, ".forgia/.authoring.lock") {
		t.Fatal("a refused command left a lock file in the clone")
	}
	// The source project, which holds the original, is still pending and was
	// not touched by anything that ran in the clone.
	if state := fd017MigrationState(t, env, origin); state["state"] != "pending" || state["staging"] != staging {
		t.Fatalf("migration plan in the source: %v", state)
	}
}
