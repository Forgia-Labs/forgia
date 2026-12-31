package migration

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-003: `forgia migration apply`, cases A-01 to A-19, A-24, A-26,
// A-30 to A-37, A-43 and A-44 of the test plan, and gate conditions S1 and
// S2. The concurrency cases (A-20 to A-23, A-38, A-40 to A-42) are in
// apply_concurrency_test.go and apply_writers_test.go.

// vaultFiles lists the regular files below root/dir, as project paths with
// the prefix as.
func vaultFiles(t *testing.T, root, dir, as string) []string {
	t.Helper()
	var out []string
	base := filepath.Join(root, dir)
	err := filepath.WalkDir(base, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(base, full)
			out = append(out, as+"/"+filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// expectedNewVault computes, from the plan and the template alone, the files
// that the new vault must hold: the scaffold without Dev Guide, the base
// files, the ignore file, the selection, the recovered items, the record, the
// completion file and the lock file.
func expectedNewVault(t *testing.T, p *Plan) []string {
	t.Helper()
	set := map[string]bool{RecordPath: true, CompletionPath: true, ManifestPath: true, lockPath: true, steeringIgnorePath: true}
	tmpl := forgia.VaultTemplateFS()
	err := fs.WalkDir(tmpl, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel == "dev-guide" {
			return fs.SkipDir
		}
		if !d.IsDir() && !isBasePath(".forgia/"+rel) {
			set[".forgia/"+rel] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range p.Carry {
		set[c.Path] = true
	}
	for _, r := range p.Recover {
		for _, f := range r.Files {
			set[f.Path] = true
		}
	}
	for _, owned := range p.Gitignore.OwnedFiles {
		set[owned] = true
	}
	return sortedKeys(set)
}

func TestApplyBuildsTheNewVaultAndKeepsTheOriginal(t *testing.T) { // A-01, A-02, A-03, A-04, A-12, A-33, A-43
	fixtures := map[string]func(t *testing.T) string{
		"F-01 legacy family":                lightProject,
		"F-08 paired family and R-01 files": richProject,
	}
	for name, build := range fixtures {
		t.Run(name, func(t *testing.T) {
			root := build(t)
			// The old lock file, with bytes of its own, so that a copy would show.
			if err := os.WriteFile(filepath.Join(root, lockPath), []byte("old lock\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			oldLock, err := os.Lstat(filepath.Join(root, lockPath))
			if err != nil {
				t.Fatal(err)
			}
			original := treeDigest(t, filepath.Join(root, ".forgia"))
			originalFiles := vaultFiles(t, root, ".forgia", "forgia")

			// A-03: the values of the plan side, taken before the migration.
			paired := exists(root, ".forgia/fd/FD-008")
			var beforeFD, beforeSDD contract.Report
			var beforeInv records.Inventory
			if paired {
				beforeFD, beforeSDD, beforeInv = pairedVerdicts(t, root)
			}

			p, res := mustApply(t, root)
			if res.PlanDigest != p.PlanDigest || res.SourceHead != p.SourceHead || res.BackupPath != "forgia" {
				t.Fatalf("result: %+v", res)
			}

			// A-01: the new vault holds exactly the planned content.
			want := expectedNewVault(t, p)
			got := vaultFiles(t, root, ".forgia", ".forgia")
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("the new vault holds\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if exists(root, ".forgia/dev-guide") {
				t.Fatal("the new vault holds a Dev Guide")
			}
			for _, m := range p.Manual {
				if m.Path != "" && exists(root, m.Path) {
					t.Errorf("the manual item %s is in the new vault", m.Path)
				}
			}
			for _, c := range append(append([]FileRef{}, p.Carry...), recoveredRefs(p)...) {
				if digestOf(t, root, c.Path) != c.SHA256 {
					t.Errorf("%s is not byte-identical in the new vault", c.Path)
				}
			}
			st := wantState(t, root, StateCompleted)
			var completion Completion
			if err := json.Unmarshal([]byte(readFile(t, root, CompletionPath)), &completion); err != nil {
				t.Fatal(err)
			}
			if completion.Schema != SchemaCompletion || completion.RecordSHA256 != digestOf(t, root, RecordPath) ||
				completion.PlanDigest != p.PlanDigest || completion.SourceHead != p.SourceHead || completion.Backup != "forgia" {
				t.Fatalf("the completion file is not bound to the record: %+v", completion)
			}

			// A-43: the record holds the full inventory of the staged vault.
			rec := st.Record
			if rec.Tool == "" || rec.PlanDigest != p.PlanDigest || rec.SourceHead != p.SourceHead || !ValidStagingName(rec.Staging) {
				t.Fatalf("record: %+v", rec)
			}
			inventory := map[string]string{}
			for _, ref := range rec.Inventory {
				inventory[ref.Path] = ref.SHA256
			}
			for _, path := range got {
				if path == RecordPath || path == CompletionPath || path == lockPath {
					if _, listed := inventory[path]; listed {
						t.Errorf("the inventory lists %s", path)
					}
					continue
				}
				if inventory[path] != digestOf(t, root, path) {
					t.Errorf("the inventory does not hold %s with its SHA-256", path)
				}
			}
			if len(inventory) != len(got)-3 {
				t.Fatalf("the inventory has %d entries for %d files", len(inventory), len(got))
			}
			if len(rec.Recovered) != len(p.Recover) || len(rec.Manual) != len(p.Manual) {
				t.Fatalf("the record does not hold the lists of the plan")
			}

			// A-02: every original file is byte-identical under forgia/, at the
			// same relative path, the old lock file and the denied file included.
			if got := treeDigest(t, filepath.Join(root, "forgia")); got != original {
				t.Fatal("forgia/ is not the original vault, byte for byte")
			}
			if got := vaultFiles(t, root, "forgia", "forgia"); strings.Join(got, "\n") != strings.Join(originalFiles, "\n") {
				t.Fatal("forgia/ does not hold the files of the original")
			}
			if readFile(t, root, "forgia/private/cert.pem") != deniedBytes || readFile(t, root, "forgia/logs/run.log") != "a log line\n" ||
				readFile(t, root, "forgia/fd/FD-001-threat-model.md") != threatBytes {
				t.Fatal("a denied file, a log or a manual item is not byte-identical in the backup")
			}
			if exists(root, deniedFile) || exists(root, ".forgia/logs/run.log") || exists(root, threatModel) {
				t.Fatal("a denied file, a log or a manual item is in the new vault")
			}

			// A-12: the lock file of the new vault is its own, created 0600.
			backupLock, err := os.Lstat(filepath.Join(root, "forgia", ".authoring.lock"))
			if err != nil || !os.SameFile(backupLock, oldLock) || readFile(t, root, "forgia/.authoring.lock") != "old lock\n" {
				t.Fatalf("the old lock file is not in the backup as it was: %v", err)
			}
			newLock, err := os.Lstat(filepath.Join(root, lockPath))
			if err != nil || os.SameFile(newLock, oldLock) || newLock.Mode().Perm() != 0o600 || newLock.Size() != 0 {
				t.Fatalf("the lock file of the new vault: %v %v", newLock, err)
			}
			if lockHeld(t, filepath.Join(root, lockPath)) || lockHeld(t, filepath.Join(root, "forgia", ".authoring.lock")) {
				t.Fatal("a lock is still held after the run")
			}

			// A-33: the wrapper was empty and is gone.
			if left := stagingDirs(t, root); len(left) != 0 || len(res.Leftover) != 0 {
				t.Fatalf("staging directories left: %v %v", left, res.Leftover)
			}

			// A-04: the policy and the guardrails files are carried, and a write
			// that the old policy denied is still denied.
			for _, rel := range []string{"guardrails/deny.toml", "guardrails/ignore", "constitution.md", "config.toml"} {
				if readFile(t, root, ".forgia/"+rel) != readFile(t, root, "forgia/"+rel) {
					t.Errorf("%s is not carried byte-identical", rel)
				}
			}
			store, err := vault.OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			ctx := context.Background()
			err = store.WithLock(ctx, func(tx *vault.Tx) error {
				_, err := tx.Replace(ctx, ".forgia/constitution.md", digestOf(t, root, ".forgia/constitution.md"), []byte("changed\n"))
				return err
			})
			if vault.CodeOf(err) != vault.CodePolicyDenied {
				t.Fatalf("a write that the old policy denied: %v", err)
			}

			// A-03: the empty selection, and the paired members as before.
			resolved, err := steering.Resolve(ctx, store, "")
			if err != nil || len(resolved.Packages) != 0 || len(resolved.Documents) != 0 {
				t.Fatalf("steering resolve: %+v %v", resolved, err)
			}
			if paired {
				afterFD, afterSDD, afterInv := pairedVerdicts(t, root)
				if !afterFD.Valid || afterFD.Stale || afterFD.ContractRevision != beforeFD.ContractRevision ||
					!afterSDD.Valid || afterSDD.Stale || afterSDD.ContractRevision != beforeSDD.ContractRevision {
					t.Fatalf("contract validation changed: %+v %+v", afterFD, afterSDD)
				}
				if !afterInv.Verified || afterInv.Finalized != beforeInv.Finalized || len(afterInv.Attempts) != len(beforeInv.Attempts) ||
					afterInv.Attempts[0].ID != beforeInv.Attempts[0].ID {
					t.Fatalf("the records changed: %+v", afterInv)
				}
			}
		})
	}
}

func recoveredRefs(p *Plan) []FileRef {
	var out []FileRef
	for _, r := range p.Recover {
		out = append(out, r.Files...)
	}
	return out
}

// pairedVerdicts returns what `forgia contract validate` and `forgia attempt
// list` say about FD-008 and its SDD-001.
func pairedVerdicts(t *testing.T, root string) (contract.Report, contract.Report, records.Inventory) {
	t.Helper()
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	kit := testfixture.MigrationKit(t, store)
	kit.Env.Steering = steering.View{}
	ctx := context.Background()
	fd, err := contract.ValidateFD(ctx, store, kit.Env, "FD-008")
	if err != nil {
		t.Fatal(err)
	}
	sdd, err := contract.ValidateSDD(ctx, store, kit.Env, "FD-008", "SDD-001")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := records.InventoryOf(ctx, store, kit, "FD-008", "SDD-001")
	if err != nil {
		t.Fatal(err)
	}
	return fd, sdd, inv
}

func TestApplyCarriesACustomIgnoreFileWithTheOwnedFile(t *testing.T) { // A-01 (ignore file by rule, N-04)
	root := lightProject(t)
	custom := "# ours\n/.authoring.lock\n/archive/.archive.lock\nrun/\n"
	write(t, root, ".forgia/.gitignore", custom)
	p, _ := mustApply(t, root)
	if p.Gitignore.Action != ignoreActionCarry {
		t.Fatalf("%+v", p.Gitignore)
	}
	if readFile(t, root, ".forgia/.gitignore") != custom || readFile(t, root, "forgia/.gitignore") != custom {
		t.Fatal("the custom ignore file is not carried byte-identical")
	}
	if got := readFile(t, root, OwnedSteeringIgnore); got != ownedSteeringIgnore || !strings.Contains(got, "\n!*\n") {
		t.Fatalf("the owned ignore file: %q", got)
	}
	// The owned file re-includes a package member that the custom file
	// excludes everywhere, by the rules of the ignore format.
	outer := steering.ParseIgnoreFile([]byte(custom))
	if v, err := outer.Ignored("steering/pkg/1.0.0/run/guide.md", false); err != nil || !v.Ignored {
		t.Fatalf("the control does not hold: %+v %v", v, err)
	}
	inner := steering.ParseIgnoreFile([]byte(ownedSteeringIgnore))
	for _, member := range []string{"pkg/1.0.0/run", "pkg/1.0.0/run/guide.md"} {
		if v, err := inner.Ignored(member, strings.HasSuffix(member, "run")); err != nil || v.Ignored || v.Line.Text != "!*" {
			t.Fatalf("%s is not re-included by the owned file: %+v %v", member, v, err)
		}
	}
	// The same with Git itself, where it is installed: a member below run/ of
	// an installed package is not ignored in the migrated project.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Log("git is not installed: the owned ignore file was checked with the evaluator only")
		return
	}
	member := ".forgia/steering/pkg/1.0.0/run/guide.md"
	write(t, root, member, "a guide\n")
	write(t, root, ".forgia/other/run/x.md", "the control\n")
	run := func(args ...string) (string, error) {
		cmd := exec.Command(git, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("init", "-q"); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if out, err := run("check-ignore", "-q", member); err == nil {
		t.Fatalf("git ignores the package member %s %s", member, out)
	}
	if out, err := run("check-ignore", "-q", ".forgia/other/run/x.md"); err != nil {
		t.Fatalf("the control is not ignored by git: %v %s", err, out)
	}
}

// unchanged runs fn and requires that it left the project as it was: the
// listing with sizes and modification times, and the three tree digests.
func unchanged(t *testing.T, root string, fn func()) {
	t.Helper()
	listing, before := projectTree(t, root), snapshot(t, root)
	fn()
	if after := snapshot(t, root); after != before {
		t.Fatalf("a tree changed: %+v, before %+v", after, before)
	}
	if after := projectTree(t, root); after != listing {
		t.Fatalf("the project changed:\n%s\n--- before\n%s", after, listing)
	}
}

// presetLock creates the lock file of the vault, as any writer does, so that
// a refused apply can be compared with the project byte for byte: the lock
// file is the one entry that apply may create before it recomputes the plan.
func presetLock(t *testing.T, root string) {
	t.Helper()
	path := filepath.Join(root, lockPath)
	if _, err := os.Lstat(path); err == nil {
		return
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestApplyRefusesAStalePlan(t *testing.T) { // A-05
	t.Run("wrong digest", func(t *testing.T) {
		root := lightProject(t)
		mustPlan(t, root)
		presetLock(t, root)
		unchanged(t, root, func() {
			_, err := applyHook(t, root, strings.Repeat("ab", 32), nil)
			wantRefusal(t, err, vault.CodeConflict, RulePlanStale)
		})
		if len(stagingDirs(t, root)) != 0 {
			t.Fatal("a staging directory exists")
		}
	})
	t.Run("the only new entry of a refused apply is the lock file", func(t *testing.T) {
		root := lightProject(t)
		before := treeDigest(t, root, lockPath)
		_, err := applyHook(t, root, strings.Repeat("ab", 32), nil)
		wantRefusal(t, err, vault.CodeConflict, RulePlanStale)
		if treeDigest(t, root, lockPath) != before {
			t.Fatal("a refused apply changed more than the lock file")
		}
		if fi, err := os.Lstat(filepath.Join(root, lockPath)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("lock file: %v %v", fi, err)
		}
	})
	t.Run("digest of an earlier vault state", func(t *testing.T) {
		root := lightProject(t)
		p := mustPlan(t, root)
		write(t, root, ".forgia/fd/FD-003-later.md", testfixture.LegacyFD("FD-003", "closed"))
		presetLock(t, root)
		unchanged(t, root, func() {
			_, err := applyHook(t, root, p.PlanDigest, nil)
			wantRefusal(t, err, vault.CodeConflict, RulePlanStale)
		})
	})
	t.Run("other steering flags than the plan", func(t *testing.T) {
		root := lightProject(t)
		p := mustPlan(t, root)
		presetLock(t, root)
		unchanged(t, root, func() {
			store, err := vault.OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			opts := applyOpts(t, store, p.PlanDigest)
			opts.Steering.Release = "0.9.3"
			_, err = Apply(context.Background(), store, opts)
			wantRefusal(t, err, vault.CodeConflict, RulePlanStale)
		})
		if len(stagingDirs(t, root)) != 0 {
			t.Fatal("a staging directory exists")
		}
	})
	t.Run("a digest that is not a digest", func(t *testing.T) {
		root := lightProject(t)
		unchanged(t, root, func() {
			if _, err := applyHook(t, root, "nonsense", nil); vault.CodeOf(err) != vault.CodeInvalidInput {
				t.Fatalf("%v", err)
			}
		})
	})
}

func TestApplyRefusesAPlanThatIsNotEnabled(t *testing.T) { // A-06
	stock := func(t *testing.T) string {
		data, err := fs.ReadFile(forgia.VaultTemplateFS(), "guardrails/deny.toml")
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	cases := []struct {
		name, rule string
		prepare    func(t *testing.T, root string)
	}{
		{"G-02 policy missing", RulePolicyUnusable, func(t *testing.T, root string) { remove(t, root, policyRel) }},
		{"G-02 policy malformed", RulePolicyUnusable, func(t *testing.T, root string) { write(t, root, policyRel, "[read\n") }},
		{"G-03 write pattern on the record", RulePolicyDeniesWrite, func(t *testing.T, root string) {
			write(t, root, policyRel, denyPolicy(nil, []string{".forgia/migration.json"}))
		}},
		{"G-03 write pattern on the completion file", RulePolicyDeniesWrite, func(t *testing.T, root string) {
			write(t, root, policyRel, denyPolicy(nil, []string{".forgia/migration-complete.json"}))
		}},
		{"G-04 anchored read pattern with a match", RulePolicyAnchoredRead, func(t *testing.T, root string) {
			write(t, root, ".forgia/private/note.md", "private\n")
			write(t, root, policyRel, denyPolicy([]string{".forgia/private/**"}, nil))
		}},
		{"G-05 base file denied to read", RulePolicyDeniedBase, func(t *testing.T, root string) {
			write(t, root, policyRel, stock(t)+"\n")
			write(t, root, policyRel, denyPolicy([]string{"**/config.toml"}, nil))
		}},
		{"N-05 custom ignore file without a lock path", RuleIgnoreBlocksResume, func(t *testing.T, root string) {
			write(t, root, ".forgia/.gitignore", "# ours\n/.authoring.lock\n")
		}},
		{"N-09 ignore line that cannot be evaluated", RuleIgnoreUnsupported, func(t *testing.T, root string) {
			write(t, root, ".forgia/.gitignore", "/.authoring.lock\n/archive/.archive.lock\n[a-\n")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := lightProject(t)
			tc.prepare(t, root)
			p, err := buildWith(t, root, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if p.Enable || len(blocks(p, tc.rule)) == 0 {
				t.Fatalf("the fixture is not blocked by %s: %+v", tc.rule, p.BlockedBy)
			}
			presetLock(t, root)
			unchanged(t, root, func() {
				_, err := applyHook(t, root, p.PlanDigest, nil)
				if code, _ := ruleOf(err); code != vault.CodePreconditionFailed {
					t.Fatalf("want precondition_failed, got %v", err)
				}
				var pe *contract.PreconditionError
				if !errors.As(err, &pe) {
					t.Fatalf("%v", err)
				}
				named := false
				for _, d := range pe.Details {
					named = named || d.Rule == tc.rule
				}
				if !named {
					t.Fatalf("the refusal does not name %s: %+v", tc.rule, pe.Details)
				}
			})
			if len(stagingDirs(t, root)) != 0 || exists(root, "forgia") {
				t.Fatal("something was staged")
			}
		})
	}
}

func TestApplyNeverTouchesAnExistingBackupName(t *testing.T) { // A-07
	kinds := map[string]func(t *testing.T, root string){
		"file":      func(t *testing.T, root string) { write(t, root, "forgia", "a file of the project\n") },
		"directory": func(t *testing.T, root string) { write(t, root, "forgia/keep.txt", "kept\n") },
		"dangling symbolic link": func(t *testing.T, root string) {
			if err := os.Symlink("nowhere", filepath.Join(root, "forgia")); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, make := range kinds {
		t.Run(name, func(t *testing.T) {
			root := lightProject(t)
			free := mustPlan(t, root)
			make(t, root)
			// The plan reports the name as blocked and stays enabled; apply
			// refuses it with its own rule.
			p := mustPlan(t, root)
			if p.Backup.State != "blocked" || !p.Enable || p.PlanDigest == free.PlanDigest {
				t.Fatalf("plan: %+v", p.Backup)
			}
			presetLock(t, root)
			unchanged(t, root, func() {
				_, err := applyHook(t, root, p.PlanDigest, nil)
				wantRefusal(t, err, vault.CodeConflict, RuleBackupExists)
			})
			// With the digest of the plan that saw the name free, the entry that
			// appeared since makes the plan stale; nothing is touched either.
			unchanged(t, root, func() {
				_, err := applyHook(t, root, free.PlanDigest, nil)
				wantRefusal(t, err, vault.CodeConflict, RulePlanStale)
			})
			if len(stagingDirs(t, root)) != 0 {
				t.Fatal("a staging directory exists")
			}
		})
	}
}

func TestApplyFailsAtTheProbeWhenTheExchangeIsUnavailable(t *testing.T) { // A-08
	root := lightProject(t)
	p := mustPlan(t, root)
	presetLock(t, root)
	// The two scratch entries of the probe are created and removed at the
	// project root, so the modification time of the root directory itself is
	// the one thing that may differ; every entry below it is as it was.
	below := func() string {
		_, rest, _ := strings.Cut(projectTree(t, root), "\n")
		return rest
	}
	digest, listing := treeDigest(t, root), below()
	_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if point == "exchange.probe" {
			return errors.New("operation not supported")
		}
		return nil
	})
	if err == nil || vault.CodeOf(err) != vault.CodeIO || !strings.Contains(err.Error(), "migration_exchange_unavailable") {
		t.Fatalf("%v", err)
	}
	if treeDigest(t, root) != digest || below() != listing {
		t.Fatal("the project tree changed")
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".forgia-") {
			t.Fatalf("%s was left at the project root", e.Name())
		}
	}
	wantState(t, root, StateUnmanaged)
}

func TestSecondApplyAfterCompletionWritesNothing(t *testing.T) { // A-09
	root := lightProject(t)
	p, _ := mustApply(t, root)
	unchanged(t, root, func() {
		res, err := applyHook(t, root, p.PlanDigest, nil)
		if err != nil || res.Written || res.State != string(StateCompleted) || res.Backup != Present || res.PlanDigest != p.PlanDigest {
			t.Fatalf("%+v %v", res, err)
		}
	})
	// A clone without the backup: completed, backup absent, and still nothing
	// is written, not even a lock file.
	clone := cloneOf(t, root)
	unchanged(t, clone, func() {
		res, err := applyHook(t, clone, p.PlanDigest, nil)
		if err != nil || res.Written || res.Backup != Absent || res.State != string(StateCompleted) {
			t.Fatalf("%+v %v", res, err)
		}
	})
	if exists(clone, lockPath) {
		t.Fatal("a repeated apply created a lock file")
	}
	// Another digest than the one of the record is not a repeat.
	unchanged(t, root, func() {
		_, err := applyHook(t, root, strings.Repeat("0", 64), nil)
		wantRefusal(t, err, vault.CodeConflict, RulePlanStale)
	})
}

// cloneOf copies only .forgia of root, without its lock file, into a new
// project: what a clone of a repository that tracks .forgia holds.
func cloneOf(t *testing.T, root string) string {
	t.Helper()
	clone, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(clone, ".forgia"), os.DirFS(filepath.Join(root, ".forgia"))); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(clone, lockPath))
	return clone
}

func TestFaultWhileStagingLeavesTheOriginalAndALeftover(t *testing.T) { // A-10
	points := []string{
		"migration.stage.after_wrapper", "migration.stage.after_scaffold", "migration.stage.after_base",
		"migration.stage.after_ignore", "migration.stage.after_selection", "migration.stage.after_recovered",
		"migration.stage.after_record", "migration.stage.after_lock", "migration.after_stage_verify",
		"migration.after_head_check",
	}
	for _, point := range points {
		t.Run(point, func(t *testing.T) {
			root := lightProject(t)
			p := mustPlan(t, root)
			presetLock(t, root)
			original := treeDigest(t, filepath.Join(root, ".forgia"))
			_, err := applyHook(t, root, p.PlanDigest, crashAt(point))
			if !errors.Is(err, errCrash) {
				t.Fatalf("%v", err)
			}
			// The documented state: the original without record, and a leftover.
			if got := treeDigest(t, filepath.Join(root, ".forgia")); got != original {
				t.Fatal("the original vault changed")
			}
			wantState(t, root, StateUnmanaged)
			left := stagingDirs(t, root)
			if len(left) != 1 || exists(root, "forgia") {
				t.Fatalf("leftover: %v", left)
			}
			if !strings.Contains(err.Error(), left[0]) {
				t.Fatalf("the failure does not name the leftover %s: %v", left[0], err)
			}
			leftover := treeDigest(t, filepath.Join(root, left[0]))
			if lockHeld(t, filepath.Join(root, lockPath)) {
				t.Fatal("the lock of the original is still held")
			}
			// Writers are allowed, and the plan is the same.
			if again := mustPlan(t, root); again.PlanDigest != p.PlanDigest {
				t.Fatal("the leftover changed the plan")
			}
			// A re-run reports the leftover by name, never opens or removes it,
			// and completes with a new staging name.
			res, err := applyHook(t, root, p.PlanDigest, nil)
			if err != nil || !res.Written {
				t.Fatalf("re-run: %+v %v", res, err)
			}
			if len(res.Leftover) != 1 || res.Leftover[0] != left[0] {
				t.Fatalf("the leftover is not reported: %+v", res.Leftover)
			}
			if got := treeDigest(t, filepath.Join(root, left[0])); got != leftover {
				t.Fatal("the leftover was changed")
			}
			if rec := wantState(t, root, StateCompleted).Record; rec.Staging == left[0] {
				t.Fatal("the re-run used the staging name of the leftover")
			}
			if got := treeDigest(t, filepath.Join(root, "forgia")); got != original {
				t.Fatal("forgia/ is not the original vault")
			}
		})
	}
}

func TestStagedVerificationRefusesBeforeTheExchange(t *testing.T) { // A-11
	inject := map[string]func(t *testing.T, staged string){
		"an unplanned file": func(t *testing.T, staged string) {
			write(t, staged, ".forgia/fd/FD-777-unplanned.md", "not planned\n")
		},
		"a wrong digest": func(t *testing.T, staged string) {
			write(t, staged, recoveredFD, "changed after the copy\n")
		},
		"a missing file": func(t *testing.T, staged string) {
			remove(t, staged, ".forgia/_dashboard.md")
		},
		"an unplanned directory": func(t *testing.T, staged string) {
			if err := os.MkdirAll(filepath.Join(staged, ".forgia", "extra"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range inject {
		t.Run(name, func(t *testing.T) {
			root := lightProject(t)
			p := mustPlan(t, root)
			presetLock(t, root)
			original := treeDigest(t, filepath.Join(root, ".forgia"))
			_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
				if point == "migration.stage.after_lock" {
					change(t, filepath.Join(root, stagingDirs(t, root)[0]))
				}
				return nil
			})
			wantRefusal(t, err, vault.CodeConflict, RuleStagedInvalid)
			if got := treeDigest(t, filepath.Join(root, ".forgia")); got != original {
				t.Fatal("the original vault changed")
			}
			wantState(t, root, StateUnmanaged)
			if exists(root, "forgia") || len(stagingDirs(t, root)) != 1 {
				t.Fatal("the staged vault was exchanged or removed")
			}
		})
	}
}

// crashedAt applies the plan of a new light project with a crash at point and
// returns the project, the plan and the digest of the original vault.
func crashedAt(t *testing.T, point string) (root string, p *Plan, original string) {
	t.Helper()
	root = lightProject(t)
	p = mustPlan(t, root)
	presetLock(t, root)
	original = treeDigest(t, filepath.Join(root, ".forgia"))
	if _, err := applyHook(t, root, p.PlanDigest, crashAt(point)); !errors.Is(err, errCrash) {
		t.Fatalf("%v", err)
	}
	return root, p, original
}

// wantPlanState requires that `forgia migration plan` refuses with the state.
func wantPlanState(t *testing.T, root string, want StateValue) {
	t.Helper()
	_, err := buildWith(t, root, Options{})
	var na *NotApplicableError
	if !errors.As(err, &na) || na.State.Value != want {
		t.Fatalf("plan: want the state %s, got %v", want, err)
	}
}

func TestInterruptedAfterTheExchangeIsPendingAndARerunCompletes(t *testing.T) { // A-13, A-14
	root, p, original := crashedAt(t, "migration.after_exchange")
	st := wantState(t, root, StatePending)
	wantPlanState(t, root, StatePending)
	parked := filepath.Join(root, st.Staging, ".forgia")
	if treeDigest(t, parked) != original {
		t.Fatal("the parked original is not the original vault")
	}
	if lockHeld(t, filepath.Join(root, lockPath)) || lockHeld(t, filepath.Join(parked, ".authoring.lock")) {
		t.Fatal("a lock is held after the crash")
	}
	// A-13: every writer is refused and no byte is written; opening the
	// vault creates nothing.
	refusedWriters(t, root, true)
	unchanged(t, root, func() {
		v, err := vault.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.ListFDs(context.Background()); err != nil {
			t.Fatal(err)
		}
	})

	// A-14: the re-run decides first, then renames, then writes the
	// completion file.
	var order []string
	res, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if strings.HasPrefix(point, "migration.") {
			order = append(order, strings.TrimPrefix(point, "migration."))
		}
		return nil
	})
	if err != nil || !res.Written || res.State != string(StateCompleted) {
		t.Fatalf("re-run: %+v %v", res, err)
	}
	if got := strings.Join(order, " "); got != "resume.after_lock decision.fail after_decision after_rename after_completion" {
		t.Fatalf("order of the re-run: %s", got)
	}
	wantState(t, root, StateCompleted)
	if treeDigest(t, filepath.Join(root, "forgia")) != original || len(stagingDirs(t, root)) != 0 {
		t.Fatal("the end state is not the completed one")
	}
}

func TestRerunWithAFailedDecisionExchangesBack(t *testing.T) { // A-15
	root, p, original := crashedAt(t, "migration.after_exchange")
	st := wantState(t, root, StatePending)
	staged := treeDigest(t, filepath.Join(root, ".forgia"), ".authoring.lock")
	// The injected difference: a recovered file of the live vault.
	write(t, root, recoveredFD, readFile(t, root, recoveredFD)+"\nchanged in the new vault\n")
	edited := treeDigest(t, filepath.Join(root, ".forgia"))
	_, err := applyHook(t, root, p.PlanDigest, nil)
	wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
	if !strings.Contains(err.Error(), st.Staging) || !strings.Contains(err.Error(), recoveredFD) {
		t.Fatalf("the refusal names neither the staging directory nor the finding: %v", err)
	}
	if treeDigest(t, filepath.Join(root, ".forgia")) != original {
		t.Fatal("the original vault is not back, byte-identical")
	}
	if exists(root, "forgia") {
		t.Fatal("forgia/ exists")
	}
	if got := treeDigest(t, filepath.Join(root, st.Staging, ".forgia")); got != edited || got == staged {
		t.Fatal("the staged vault is not under its staging name as it was")
	}
	wantState(t, root, StateUnmanaged)
	// Writers work again.
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.WithLock(ctx, func(tx *vault.Tx) error {
		_, err := tx.Create(ctx, ".forgia/notes/after.md", []byte("after\n"))
		return err
	}); err != nil {
		t.Fatalf("a writer after the exchange back: %v", err)
	}
}

func TestFaultAfterTheDecisionIsPendingAndARerunCompletes(t *testing.T) { // A-16
	root, p, original := crashedAt(t, "migration.after_decision")
	wantState(t, root, StatePending)
	refusedWriters(t, root, true)
	res, err := applyHook(t, root, p.PlanDigest, nil)
	if err != nil || !res.Written {
		t.Fatalf("re-run: %+v %v", res, err)
	}
	wantState(t, root, StateCompleted)
	if treeDigest(t, filepath.Join(root, "forgia")) != original || !exists(root, CompletionPath) {
		t.Fatal("the re-run did not complete")
	}
}

func TestPendingWithAForeignBackupNameChangesNothing(t *testing.T) { // A-17
	root, p, _ := crashedAt(t, "migration.after_exchange")
	st := wantState(t, root, StatePending)
	write(t, root, "forgia", "a foreign entry\n")
	unchanged(t, root, func() {
		_, err := applyHook(t, root, p.PlanDigest, nil)
		wantRefusal(t, err, vault.CodeConflict, RuleBackupExists)
		if !strings.Contains(err.Error(), st.Staging+"/.forgia") {
			t.Fatalf("the parked directory is not named: %v", err)
		}
	})
	wantState(t, root, StatePending)
	refusedWriters(t, root, true)
	// The foreign entry appears between the decision and the rename: the
	// rename never replaces it, and the state stays "pending, name taken".
	remove(t, root, "forgia")
	_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if point == "migration.after_decision" {
			write(t, root, "forgia", "appeared late\n")
		}
		return nil
	})
	wantRefusal(t, err, vault.CodeConflict, RuleBackupExists)
	if readFile(t, root, "forgia") != "appeared late\n" || !wantState(t, root, StatePending).Parked {
		t.Fatal("the foreign entry or the parked original was touched")
	}
}

func TestPendingWithAnEditedParkedOriginalIsNotRenamed(t *testing.T) { // A-18
	root, p, original := crashedAt(t, "migration.after_exchange")
	st := wantState(t, root, StatePending)
	parkedFD := st.Staging + "/" + recoveredFD
	write(t, root, parkedFD, readFile(t, root, parkedFD)+"\nedited while parked\n")
	edited := treeDigest(t, filepath.Join(root, st.Staging, ".forgia"))
	_, err := applyHook(t, root, p.PlanDigest, nil)
	// The head of the parked original differs from the record: the decision
	// of step 7 fails, nothing is renamed to forgia/, and the original, with
	// its edit, is .forgia again.
	wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
	if !strings.Contains(err.Error(), "parked original changed") {
		t.Fatalf("%v", err)
	}
	if exists(root, "forgia") {
		t.Fatal("the edited original was renamed to forgia/")
	}
	if got := treeDigest(t, filepath.Join(root, ".forgia")); got != edited || got == original {
		t.Fatal("the edited original is not .forgia")
	}
	wantState(t, root, StateUnmanaged)
}

func TestFailedDecisionInOneRunExchangesBack(t *testing.T) { // A-19
	root := lightProject(t)
	p := mustPlan(t, root)
	presetLock(t, root)
	original := treeDigest(t, filepath.Join(root, ".forgia"))
	var heldAtBack, checked bool
	_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		switch point {
		case "migration.decision.fail":
			return errors.New("the validator disagrees")
		case "migration.back.after_exchange":
			// Both locks are released only after the exchange back.
			staging := stagingDirs(t, root)[0]
			heldAtBack = lockHeld(t, filepath.Join(root, lockPath)) && lockHeld(t, filepath.Join(root, staging, lockPath))
			checked = true
		}
		return nil
	})
	wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
	if !checked || !heldAtBack {
		t.Fatal("the locks were not both held until the exchange back was done")
	}
	left := stagingDirs(t, root)
	if len(left) != 1 || exists(root, "forgia") {
		t.Fatalf("end state: %v", left)
	}
	if treeDigest(t, filepath.Join(root, ".forgia")) != original {
		t.Fatal("the original vault is not back, byte-identical")
	}
	if !exists(root, left[0]+"/"+RecordPath) || exists(root, RecordPath) {
		t.Fatal("the staged vault is not under its staging name")
	}
	if lockHeld(t, filepath.Join(root, lockPath)) || lockHeld(t, filepath.Join(root, left[0], lockPath)) {
		t.Fatal("a lock is held after the run")
	}
	wantState(t, root, StateUnmanaged)
}

func TestBackupIsClosedInAMigratedVault(t *testing.T) { // A-24
	root := lightProject(t)
	mustApply(t, root)
	clone := cloneOf(t, root)
	// In the clone another forgia/ is created later.
	write(t, clone, "forgia/constitution.md", "another directory of that name\n")
	write(t, clone, "reviews/gate1.md", "# Gate 1\n")
	for name, project := range map[string]string{"after the migration": root, "a clone with another forgia/": clone} {
		t.Run(name, func(t *testing.T) {
			store, err := vault.OpenStore(project)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			ctx := context.Background()
			denied := func(what string, err error) {
				t.Helper()
				if vault.CodeOf(err) != vault.CodePolicyDenied {
					t.Fatalf("%s: want policy_denied, got %v", what, err)
				}
				if strings.Contains(err.Error(), "another directory") || strings.Contains(err.Error(), "Constitution") {
					t.Fatalf("%s discloses content: %v", what, err)
				}
			}
			_, err = store.ReadFile(ctx, "forgia/constitution.md", 1<<20)
			denied("ReadFile", err)
			_, err = store.HashFile(ctx, "forgia/constitution.md", 1<<20)
			denied("HashFile", err)
			_, err = store.OpenRead(ctx, "forgia/constitution.md", 1<<20)
			denied("OpenRead", err)
			_, err = store.ReadDir(ctx, "forgia")
			denied("ReadDir", err)
			_, err = store.Exists("forgia/constitution.md")
			denied("Exists", err)
			denied("CheckRead", store.CheckRead("forgia/fd"))
			denied("a spelling in another case", store.CheckRead("Forgia/constitution.md"))
			before := treeDigest(t, filepath.Join(project, "forgia"))
			err = store.WithLock(ctx, func(tx *vault.Tx) error {
				_, err := tx.Create(ctx, "forgia/new.md", []byte("x"))
				denied("Create", err)
				_, err = tx.Replace(ctx, "forgia/constitution.md", digestOf(t, project, "forgia/constitution.md"), []byte("x"))
				denied("Replace", err)
				denied("Mkdir", tx.Mkdir(ctx, "forgia/sub"))
				denied("Remove", tx.Remove(ctx, "forgia/constitution.md", digestOf(t, project, "forgia/constitution.md"), 1<<20, false))
				denied("RemoveEmptyDir", tx.RemoveEmptyDir(ctx, "forgia/fd"))
				denied("RenameNoReplace", tx.RenameNoReplace(ctx, "forgia/constitution.md", ".forgia/taken.md"))
				_, err = tx.RemoveTemps(ctx, "forgia")
				denied("RemoveTemps", err)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if treeDigest(t, filepath.Join(project, "forgia")) != before {
				t.Fatal("forgia/ changed")
			}
			// A contract guideline that names a file of the backup. The
			// contract validation (internal/contract, unchanged) refuses a
			// guideline path outside .forgia/ with its own rule before any file
			// is read, so the request never reaches the store; had it reached
			// it, the store would answer policy_denied as shown above. Either
			// way the contract is not created and no content is disclosed.
			fx := testfixture.NewPaired(t, project)
			err = fx.TryCreateFD("FD-070", func(doc map[string]any) {
				doc["guidelines"] = []any{testfixture.Guideline("forgia/constitution.md")}
			})
			code, rule := ruleOf(err)
			if err == nil || !(code == vault.CodePolicyDenied || code == vault.CodePreconditionFailed && rule == "guideline_path") {
				t.Fatalf("a guideline below forgia/: %v", err)
			}
			if strings.Contains(err.Error(), "another directory") || strings.Contains(err.Error(), "Constitution") {
				t.Fatalf("the refusal discloses content: %v", err)
			}
			if exists(project, ".forgia/fd/FD-070") {
				t.Fatal("the contract was created")
			}
			// The control: a path that only starts with the letters is free.
			if err := store.CheckRead("forgia-notes/x.md"); err != nil {
				t.Fatalf("another name is closed as well: %v", err)
			}
		})
	}
	// An unmanaged vault does not close the name.
	plain := lightProject(t)
	write(t, plain, "forgia/readme.md", "ours\n")
	store, err := vault.OpenStore(plain)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if doc, err := store.ReadFile(context.Background(), "forgia/readme.md", 1<<20); err != nil || string(doc.Data) != "ours\n" {
		t.Fatalf("a vault without a record refuses the name: %v", err)
	}
}

// refusingTransport fails every request and counts them.
type refusingTransport struct{ calls *atomic.Int32 }

func (r refusingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return nil, errors.New("the network is not available in this test")
}

func TestApplyRunsWithoutGitAndWithoutTheNetwork(t *testing.T) { // A-26
	root := richProject(t)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := mustPlan(t, root)
	// No git on PATH, and every dial fails.
	t.Setenv("PATH", t.TempDir())
	var requests, dials atomic.Int32
	oldTransport, oldResolver := http.DefaultTransport, net.DefaultResolver
	http.DefaultTransport = refusingTransport{calls: &requests}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("no dial in this test")
	}}
	t.Cleanup(func() { http.DefaultTransport, net.DefaultResolver = oldTransport, oldResolver })
	gitBefore := treeDigest(t, filepath.Join(root, ".git"))
	res, err := applyHook(t, root, p.PlanDigest, nil)
	if err != nil || !res.Written {
		t.Fatalf("%+v %v", res, err)
	}
	if requests.Load() != 0 || dials.Load() != 0 {
		t.Fatalf("apply used the network: %d requests, %d dials", requests.Load(), dials.Load())
	}
	// The notice, because a .git entry exists; nothing below it was touched.
	if res.Notice == nil || res.Notice.BackupPath != "forgia/" || len(res.Notice.Ways) != 2 {
		t.Fatalf("notice: %+v", res.Notice)
	}
	if treeDigest(t, filepath.Join(root, ".git")) != gitBefore {
		t.Fatal(".git changed")
	}
	if _, has := res.Map()["notice"]; !has {
		t.Fatal("the result map has no notice")
	}
	// Without a .git entry there is no notice.
	other := lightProject(t)
	if _, res := mustApply(t, other); res.Notice != nil {
		t.Fatalf("notice without .git: %+v", res.Notice)
	}
}

func TestWriteIntoTheOriginalBeforeTheExchangeMakesThePlanStale(t *testing.T) { // A-30
	root := lightProject(t)
	p := mustPlan(t, root)
	presetLock(t, root)
	late := ".forgia/fd/FD-055-late.md"
	_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if point == "migration.after_plan" {
			// A writer that does not take the lock (another tool, an older
			// binary) writes a legacy document into the original.
			write(t, root, late, testfixture.LegacyFD("FD-055", "planned"))
		}
		return nil
	})
	wantRefusal(t, err, vault.CodeConflict, RulePlanStale)
	if !strings.Contains(err.Error(), "nothing was exchanged") {
		t.Fatalf("%v", err)
	}
	wantState(t, root, StateUnmanaged)
	if !exists(root, late) || exists(root, "forgia") || exists(root, RecordPath) {
		t.Fatal("the write is not in the original .forgia, or something was exchanged")
	}
}

func TestWriteBetweenTheHeadCheckAndTheExchangeIsCaughtByTheDecision(t *testing.T) { // A-31
	root := lightProject(t)
	p := mustPlan(t, root)
	presetLock(t, root)
	late := ".forgia/fd/FD-055-late.md"
	_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if point == "migration.after_head_check" {
			write(t, root, late, testfixture.LegacyFD("FD-055", "planned"))
		}
		return nil
	})
	wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
	if !strings.Contains(err.Error(), "parked original changed") {
		t.Fatalf("%v", err)
	}
	wantState(t, root, StateUnmanaged)
	if !exists(root, late) || exists(root, "forgia") || exists(root, RecordPath) {
		t.Fatal("the write is not in the original .forgia after the exchange back")
	}
	if left := stagingDirs(t, root); len(left) != 1 || exists(root, left[0]+"/"+late) {
		t.Fatalf("the write is in the staged vault: %v", left)
	}
}

func TestDirectoryCreatedByAnOpenerStaysInTheStagedVault(t *testing.T) { // A-32
	root := lightProject(t)
	p := mustPlan(t, root)
	presetLock(t, root)
	original := treeDigest(t, filepath.Join(root, ".forgia"))
	var staged string
	_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		switch point {
		case "migration.after_exchange":
			// An opener that passed its check before the exchange creates a
			// missing directory in what is now the new vault.
			staged = treeDigest(t, filepath.Join(root, ".forgia"))
			if err := os.Mkdir(filepath.Join(root, ".forgia", "logs"), 0o755); err != nil {
				t.Fatal(err)
			}
		case "migration.decision.fail":
			return errors.New("the validator disagrees")
		}
		return nil
	})
	wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
	if treeDigest(t, filepath.Join(root, ".forgia")) != original {
		t.Fatal("the original vault is not byte-identical to its state at the exchange")
	}
	left := stagingDirs(t, root)[0]
	logs := filepath.Join(root, left, ".forgia", "logs")
	if entries, err := os.ReadDir(logs); err != nil || len(entries) != 0 {
		t.Fatalf("the directory of the opener: %v %v", entries, err)
	}
	// Only that empty directory was added to the staged vault.
	if err := os.Remove(logs); err != nil {
		t.Fatal(err)
	}
	if treeDigest(t, filepath.Join(root, left, ".forgia")) != staged {
		t.Fatal("the staged vault holds more than the empty directory")
	}
}

func TestStagingWrapperIsRemovedOnlyWhenEmpty(t *testing.T) { // A-33
	root := lightProject(t)
	p := mustPlan(t, root)
	var wrapper string
	res, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if point == "migration.after_rename" {
			wrapper = stagingDirs(t, root)[0]
			// After the rename the wrapper holds nothing.
			if entries, err := os.ReadDir(filepath.Join(root, wrapper)); err != nil || len(entries) != 0 {
				t.Fatalf("the wrapper after the rename: %v %v", entries, err)
			}
			write(t, root, wrapper+"/note.txt", "put here by someone\n")
		}
		return nil
	})
	if err != nil || !res.Written {
		t.Fatalf("%+v %v", res, err)
	}
	if len(res.Leftover) != 1 || res.Leftover[0] != wrapper || readFile(t, root, wrapper+"/note.txt") != "put here by someone\n" {
		t.Fatalf("a wrapper that is not empty must be left and named: %+v", res.Leftover)
	}
	wantState(t, root, StateCompleted)
}

// Review of SDD-003, second finding: the wrapper is removed only when the
// entry at its name is still the directory of this run. Another directory
// that took the name, also an empty one, is left as it is and named.
func TestReplacedStagingWrapperIsLeftAndNamed(t *testing.T) {
	root := lightProject(t)
	p := mustPlan(t, root)
	var wrapper string
	var foreign os.FileInfo
	res, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if point == "migration.after_completion" {
			wrapper = stagingDirs(t, root)[0]
			if err := os.Rename(filepath.Join(root, wrapper), filepath.Join(root, "moved-away")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, wrapper), 0o700); err != nil {
				t.Fatal(err)
			}
			var err error
			if foreign, err = os.Lstat(filepath.Join(root, wrapper)); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	if err != nil || !res.Written {
		t.Fatalf("%+v %v", res, err)
	}
	now, err := os.Lstat(filepath.Join(root, wrapper))
	if err != nil || !os.SameFile(foreign, now) {
		t.Fatalf("the directory that took the name of the wrapper was removed or replaced: %v", err)
	}
	if len(res.Leftover) != 1 || res.Leftover[0] != wrapper {
		t.Fatalf("a replaced wrapper must be left and named: %+v", res.Leftover)
	}
	if !exists(root, "moved-away") {
		t.Fatal("the moved wrapper was touched")
	}
	wantState(t, root, StateCompleted)
}

// Review of SDD-003, third and fourth finding: a directory of the new vault
// that holds a carried or recovered file has exactly the mode bits of the
// directory of the same path in the original, at every level and also where
// the scaffold creates the directory first: a private directory stays
// private, and a directory that the group may write (0770, and 02770 with
// set-group-ID) stays so.
func TestApplyKeepsTheModeBitsOfSourceDirectories(t *testing.T) {
	root := richProject(t)
	// Carried: every file below guardrails/, here in nested private
	// directories. Recovered: the architecture files and the families, in
	// directories that the scaffold also creates (fd, sdd, architecture).
	write(t, root, ".forgia/guardrails/private/deep/rules.toml", "# private rules\n")
	write(t, root, ".forgia/guardrails/private/note.md", "private note\n")
	const special = os.ModeSetuid | os.ModeSetgid | os.ModeSticky
	modes := map[string]os.FileMode{
		".forgia/guardrails/private/deep": 0o700,
		".forgia/guardrails/private":      0o700,
		".forgia/guardrails":              0o750,
		".forgia/architecture":            0o700,
		".forgia/fd":                      0o770,
		".forgia/fd/FD-008":               0o770 | os.ModeSetgid,
		".forgia/sdd":                     0o770 | os.ModeSetgid,
		".forgia/sdd/FD-001":              0o700,
		".forgia":                         0o770 | os.ModeSetgid,
	}
	bits := func(rel string) os.FileMode {
		t.Helper()
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode() & (os.ModePerm | special)
	}
	for rel, want := range modes {
		if err := os.Chmod(filepath.Join(root, filepath.FromSlash(rel)), want); err != nil {
			t.Fatal(err)
		}
	}
	for rel, want := range modes {
		if bits(rel) != want {
			t.Skipf("the file system does not keep the mode bits %v on %s", want, rel)
		}
	}
	p, _ := mustApply(t, root)
	carried := false
	for _, ref := range p.Carry {
		carried = carried || ref.Path == ".forgia/guardrails/private/deep/rules.toml"
	}
	if !carried || readFile(t, root, ".forgia/guardrails/private/deep/rules.toml") != "# private rules\n" {
		t.Fatal("the private base file was not carried")
	}
	inBackup := func(rel string) string { return "forgia" + strings.TrimPrefix(rel, ".forgia") }
	for rel, want := range modes {
		if got := bits(rel); got != want {
			t.Errorf("%s in the new vault: mode bits %v, the original has %v", rel, got, want)
		}
		if got := bits(inBackup(rel)); got != want {
			t.Errorf("%s in the backup: mode bits %v, want %v", rel, got, want)
		}
	}
	// Every directory above a carried or recovered file, and every such
	// file, has the bits of its counterpart in the backup.
	for _, ref := range append(append([]FileRef{}, p.Carry...), recoveredFiles(p)...) {
		if bits(ref.Path) != bits(inBackup(ref.Path)) {
			t.Errorf("%s: mode bits %v in the new vault, %v in the original", ref.Path, bits(ref.Path), bits(inBackup(ref.Path)))
		}
		for dir := path.Dir(ref.Path); dir != "."; dir = path.Dir(dir) {
			if now, was := bits(dir), bits(inBackup(dir)); now != was {
				t.Errorf("%s: mode bits %v in the new vault, %v in the original", dir, now, was)
			}
		}
	}
	// A directory that holds only new scaffold files has the mode of init.
	if got := bits(".forgia/fd/_templates"); got != 0o755 {
		t.Errorf("a scaffold directory: mode bits %v", got)
	}
	wantState(t, root, StateCompleted)
	if len(stagingDirs(t, root)) != 0 {
		t.Fatal("a staging directory is left")
	}
}

// Review of SDD-003, fourth finding: when a carried or recovered file, or a
// directory above one, would not have the owner and the group of the
// original, apply refuses before the exchange with a message that names the
// entry and both pairs, changes no owner, and leaves the original vault as
// it was. A difference cannot be produced without privileges, so the owner
// reader of the store reports another group for one entry of the original.
func TestApplyRefusesBeforeTheExchangeWhenOwnershipDiffers(t *testing.T) {
	for _, differs := range []string{".forgia/fd/FD-001-feature.md", ".forgia/guardrails", ".forgia"} {
		t.Run(differs, func(t *testing.T) {
			root := lightProject(t)
			p := mustPlan(t, root)
			wantEnabled(t, p)
			target, err := os.Lstat(filepath.Join(root, filepath.FromSlash(differs)))
			if err != nil {
				t.Fatal(err)
			}
			presetLock(t, root)
			before := snapshot(t, root)
			store, err := vault.OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			var exchanged bool
			s := store.WithOwnerReader(func(fi fs.FileInfo) (uint32, uint32, bool) {
				// Every entry has owner 1 and group 1, the chosen entry of
				// the original has group 2.
				if os.SameFile(fi, target) {
					return 1, 2, true
				}
				return 1, 1, true
			}).WithFaultHook(func(point string) error {
				exchanged = exchanged || point == "migration.after_head_check" || point == "migration.after_exchange"
				return nil
			})
			_, err = Apply(context.Background(), s, applyOpts(t, store, p.PlanDigest))
			wantRefusal(t, err, vault.CodeConflict, RuleStagedInvalid)
			for _, want := range []string{differs + " has owner 1 and group 1 in the staged vault, and owner 1 and group 2 in the original", "nothing was exchanged", "never changes an owner"} {
				if !strings.Contains(err.Error(), want) && !strings.Contains(repairOf(err), want) {
					t.Fatalf("the refusal does not say %q: %v / %s", want, err, repairOf(err))
				}
			}
			if exchanged {
				t.Fatal("the run went on to the exchange")
			}
			// The original is .forgia, unchanged; no backup; the staged vault
			// is left under its name, private, and named in the message.
			after := snapshot(t, root)
			if after.vault != before.vault || exists(root, "forgia") {
				t.Fatal("the original vault changed, or a backup appeared")
			}
			left := stagingDirs(t, root)
			if len(left) != 1 || !strings.Contains(err.Error(), left[0]) {
				t.Fatalf("the leftover staging directory is not named: %v in %v", left, err)
			}
			if fi, err := os.Lstat(filepath.Join(root, left[0])); err != nil || fi.Mode().Perm() != 0o700 {
				t.Fatalf("the leftover is not private: %v %v", fi, err)
			}
			wantState(t, root, StateUnmanaged)
			// With the real owners the same plan applies.
			if _, err := applyHook(t, root, p.PlanDigest, nil); err != nil {
				t.Fatalf("apply with equal owners: %v", err)
			}
			wantState(t, root, StateCompleted)
		})
	}
}

// repairOf returns the repair texts of a refusal.
func repairOf(err error) string {
	var ie *records.IssueError
	if !errors.As(err, &ie) {
		return ""
	}
	var out []string
	for _, d := range ie.Details {
		out = append(out, d.Repair)
	}
	return strings.Join(out, " ")
}

// recoveredFiles lists the files of the recovered items of a plan.
func recoveredFiles(p *Plan) []FileRef {
	var out []FileRef
	for _, item := range p.Recover {
		out = append(out, item.Files...)
	}
	return out
}

func TestInterruptedAfterTheRenameIsCompletedByARerun(t *testing.T) { // A-34
	root, p, original := crashedAt(t, "migration.after_rename")
	wantState(t, root, StateInterruptedAfterRename)
	wantPlanState(t, root, StateInterruptedAfterRename)
	if exists(root, CompletionPath) || treeDigest(t, filepath.Join(root, "forgia")) != original {
		t.Fatal("not the state after the rename")
	}
	refusedWriters(t, root, true)
	var order []string
	res, err := applyHook(t, root, p.PlanDigest, func(point string) error {
		if strings.HasPrefix(point, "migration.") {
			order = append(order, strings.TrimPrefix(point, "migration."))
		}
		return nil
	})
	if err != nil || !res.Written {
		t.Fatalf("re-run: %+v %v", res, err)
	}
	if got := strings.Join(order, " "); got != "resume.after_lock decision.fail after_decision after_completion" {
		t.Fatalf("order of the re-run: %s", got)
	}
	wantState(t, root, StateCompleted)
	if treeDigest(t, filepath.Join(root, "forgia")) != original || len(stagingDirs(t, root)) != 0 {
		t.Fatal("the end state is not the completed one")
	}
	// The head of forgia/ is checked: an edited backup is not confirmed.
	root, p, _ = crashedAt(t, "migration.after_rename")
	write(t, root, "forgia/fd/FD-001-feature.md", "edited in the backup\n")
	edited := treeDigest(t, filepath.Join(root, "forgia"))
	_, err = applyHook(t, root, p.PlanDigest, nil)
	wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
	if !strings.Contains(err.Error(), "forgia/ changed") || exists(root, CompletionPath) {
		t.Fatalf("%v", err)
	}
	// The live vault equals the inventory, so the original (as it is now) is
	// brought back by the path of S1.
	if treeDigest(t, filepath.Join(root, ".forgia")) != edited || exists(root, "forgia") {
		t.Fatal("the backup was not brought back")
	}
}

func TestFailedRepeatedDecisionBringsTheOriginalBack(t *testing.T) { // A-35, S1
	root, p, original := crashedAt(t, "migration.after_rename")
	newVault := treeDigest(t, filepath.Join(root, ".forgia"))
	failDecision := func(point string) error {
		if point == "migration.decision.fail" {
			return errors.New("the validator disagrees")
		}
		return nil
	}
	_, err := applyHook(t, root, p.PlanDigest, failDecision)
	wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
	if treeDigest(t, filepath.Join(root, ".forgia")) != original || exists(root, "forgia") {
		t.Fatal("the original vault is not back in place, byte-identical")
	}
	left := stagingDirs(t, root)
	if len(left) != 1 || treeDigest(t, filepath.Join(root, left[0], ".forgia")) != newVault {
		t.Fatalf("the new vault is not parked under the staging name: %v", left)
	}
	wantState(t, root, StateUnmanaged)
	// Writers work.
	v, err := vault.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.CreateFD(context.Background(), &vault.FD{ID: "FD-960", Title: "New", Status: vault.FDPlanned}); err != nil {
		t.Fatalf("a writer after the original came back: %v", err)
	}

	// S1: a fault after each operation of the path leaves a row of the state
	// table, and a re-run continues from it.
	steps := []struct {
		point string
		state StateValue
	}{
		{"migration.restore.after_wrapper", StateInterruptedAfterRename},
		{"migration.restore.after_move", StatePending},
		{"migration.back.before_exchange", StatePending},
		{"migration.back.after_exchange", StateUnmanaged},
	}
	for _, step := range steps {
		t.Run(step.point, func(t *testing.T) {
			root, p, original := crashedAt(t, "migration.after_rename")
			_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
				if point == step.point {
					return errCrash
				}
				return failDecision(point)
			})
			if !errors.Is(err, errCrash) {
				t.Fatalf("%v", err)
			}
			st := wantState(t, root, step.state)
			switch step.state {
			case StateInterruptedAfterRename:
				if treeDigest(t, filepath.Join(root, "forgia")) != original || st.Parked {
					t.Fatal("not the row after the rename")
				}
				refusedWriters(t, root, true)
			case StatePending:
				if treeDigest(t, filepath.Join(root, st.Staging, ".forgia")) != original || exists(root, "forgia") {
					t.Fatal("not the row pending")
				}
				refusedWriters(t, root, true)
			case StateUnmanaged:
				if treeDigest(t, filepath.Join(root, ".forgia")) != original || len(stagingDirs(t, root)) != 1 {
					t.Fatal("not the row with the original and a leftover")
				}
				return
			}
			// A re-run from that row completes the migration (no injected
			// failure this time).
			res, err := applyHook(t, root, p.PlanDigest, nil)
			if err != nil || !res.Written {
				t.Fatalf("re-run: %+v %v", res, err)
			}
			wantState(t, root, StateCompleted)
			if treeDigest(t, filepath.Join(root, "forgia")) != original {
				t.Fatal("forgia/ is not the original")
			}
		})
	}
}

func TestCopyOfAPendingVaultWithoutItsOriginal(t *testing.T) { // A-36
	root, p, _ := crashedAt(t, "migration.after_exchange")
	clone := cloneOf(t, root)
	wantState(t, clone, StateOriginalMissing)
	wantPlanState(t, clone, StateOriginalMissing)
	refusedWriters(t, clone, true)
	unchanged(t, clone, func() {
		_, err := applyHook(t, clone, p.PlanDigest, nil)
		wantRefusal(t, err, vault.CodeConflict, RuleOriginalMissing)
		if !strings.Contains(err.Error(), "project that holds the original") {
			t.Fatalf("%v", err)
		}
	})
	if exists(clone, lockPath) {
		t.Fatal("a refused writer or apply created a lock file")
	}
}

func TestCompletionFileThatIsNotBoundToTheRecord(t *testing.T) { // A-37
	other := `{"backup":"forgia","plan_digest":"` + strings.Repeat("1", 64) + `","record_sha256":"` + strings.Repeat("2", 64) +
		`","schema":"forgia.migration-completion/v1","source_head":"` + strings.Repeat("3", 64) + `"}` + "\n"
	cases := map[string]func(t *testing.T, root string){
		"bound to another record digest": func(t *testing.T, root string) {
			var c map[string]any
			if err := json.Unmarshal([]byte(readFile(t, root, CompletionPath)), &c); err != nil {
				t.Fatal(err)
			}
			c["record_sha256"] = strings.Repeat("2", 64)
			data, _ := json.Marshal(c)
			write(t, root, CompletionPath, string(data))
		},
		"of another migration": func(t *testing.T, root string) { write(t, root, CompletionPath, other) },
		"not valid JSON":       func(t *testing.T, root string) { write(t, root, CompletionPath, "{not json") },
		"a directory in its place": func(t *testing.T, root string) {
			remove(t, root, CompletionPath)
			if err := os.Mkdir(filepath.Join(root, filepath.FromSlash(CompletionPath)), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			root := lightProject(t)
			p, _ := mustApply(t, root)
			spoil(t, root)
			if st := stateOf(t, root); st.Value == StateCompleted || st.Completion != Invalid {
				t.Fatalf("the vault reads as completed: %+v", st)
			}
			refusedWriters(t, root, true)
			unchanged(t, root, func() {
				_, err := applyHook(t, root, p.PlanDigest, nil)
				wantRefusal(t, err, vault.CodeConflict, RuleCompletionInvalid)
			})
		})
	}
	t.Run("a record that is not valid", func(t *testing.T) {
		root := lightProject(t)
		p, _ := mustApply(t, root)
		write(t, root, RecordPath, `{"schema":"forgia.migration/v1","inventory":null}`)
		wantState(t, root, StateRecordInvalid)
		refusedWriters(t, root, true)
		unchanged(t, root, func() {
			_, err := applyHook(t, root, p.PlanDigest, nil)
			wantRefusal(t, err, vault.CodeConflict, RuleRecordInvalid)
		})
	})
}

func TestRemovedCompletionFileNeverRollsBackAChangedVault(t *testing.T) { // A-44, S2
	failDecision := func(point string) error {
		if point == "migration.decision.fail" {
			return errors.New("the validator disagrees")
		}
		return nil
	}
	// A completed vault whose completion file was removed reads as
	// "interrupted after the rename".
	prepare := func(t *testing.T) (string, *Plan, string) {
		root := lightProject(t)
		p, _ := mustApply(t, root)
		original := treeDigest(t, filepath.Join(root, "forgia"))
		remove(t, root, CompletionPath)
		wantState(t, root, StateInterruptedAfterRename)
		return root, p, original
	}
	changes := map[string]func(t *testing.T, root string){
		"a recovered file edited": func(t *testing.T, root string) {
			write(t, root, recoveredFD, readFile(t, root, recoveredFD)+"\nPost-migration note.\n")
		},
		"a scaffold template edited": func(t *testing.T, root string) {
			write(t, root, ".forgia/fd/_templates/fd-template.md", "our own template\n")
		},
		"a base file edited": func(t *testing.T, root string) {
			write(t, root, ".forgia/config.toml", readFile(t, root, ".forgia/config.toml")+"\n# edited\n")
		},
		"an unexpected new file": func(t *testing.T, root string) {
			write(t, root, ".forgia/fd/FD-321-new.md", testfixture.LegacyFD("FD-321", "planned"))
		},
		"an unexpected new directory": func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, ".forgia", "notes"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"the selection edited": func(t *testing.T, root string) {
			write(t, root, ManifestPath, readFile(t, root, ManifestPath)+"\n# edited\n")
		},
		"a scaffold file removed": func(t *testing.T, root string) { remove(t, root, ".forgia/_dashboard.md") },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			root, p, _ := prepare(t)
			change(t, root)
			// The decision is repeated first. For the recovered file it fails
			// by itself; for the others the failure is injected.
			hook := failDecision
			if name == "a recovered file edited" {
				hook = nil
			}
			unchanged(t, root, func() {
				_, err := applyHook(t, root, p.PlanDigest, hook)
				wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
				if !strings.Contains(err.Error(), "nothing was changed") {
					t.Fatalf("%v", err)
				}
			})
			wantState(t, root, StateInterruptedAfterRename)
		})
	}
	t.Run("an edited vault whose decision passes is completed, not rolled back", func(t *testing.T) {
		root, p, _ := prepare(t)
		write(t, root, ".forgia/fd/FD-321-new.md", testfixture.LegacyFD("FD-321", "planned"))
		res, err := applyHook(t, root, p.PlanDigest, nil)
		if err != nil || !res.Written || !exists(root, ".forgia/fd/FD-321-new.md") {
			t.Fatalf("%+v %v", res, err)
		}
		wantState(t, root, StateCompleted)
	})
	t.Run("only a lock file and a log added", func(t *testing.T) {
		root, p, original := prepare(t)
		write(t, root, ".forgia/logs/session.log", "a log\n")
		write(t, root, ".forgia/run/pid", "1\n")
		if err := os.MkdirAll(filepath.Join(root, ".forgia", "archive"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".forgia", "archive", ".archive.lock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		newVault := treeDigest(t, filepath.Join(root, ".forgia"))
		// Full equality holds: the original is brought back by the path of S1,
		// forgia/ first under the staging name, then the exchange.
		var order []string
		_, err := applyHook(t, root, p.PlanDigest, func(point string) error {
			if strings.HasPrefix(point, "migration.restore.") || strings.HasPrefix(point, "migration.back.") {
				order = append(order, strings.TrimPrefix(point, "migration."))
				if point == "migration.restore.after_move" {
					if st := stateOf(t, root); st.Value != StatePending {
						t.Errorf("after the move the state is %s, want pending", st.Value)
					}
				}
			}
			return failDecision(point)
		})
		wantRefusal(t, err, vault.CodeConflict, RuleVerifyFailed)
		if got := strings.Join(order, " "); got != "restore.after_wrapper restore.after_move back.before_exchange back.after_exchange" {
			t.Fatalf("the path of S1: %s", got)
		}
		if treeDigest(t, filepath.Join(root, ".forgia")) != original || exists(root, "forgia") {
			t.Fatal("the original is not back")
		}
		left := stagingDirs(t, root)
		if len(left) != 1 || treeDigest(t, filepath.Join(root, left[0], ".forgia")) != newVault {
			t.Fatal("the new vault is not parked as it was")
		}
		wantState(t, root, StateUnmanaged)
	})
}

func TestThreatModelToolAfterARealApply(t *testing.T) { // F-20 on a real apply
	root := lightProject(t)
	call := func() any {
		t.Helper()
		store, err := vault.OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		res, err := mcp.NewVaultProvider(store, mcp.ModeOrdinary, nil).Call(context.Background(), "threat_model_get", map[string]any{"fd": "FD-001"})
		if err != nil {
			t.Fatal(err)
		}
		env := res.(map[string]any)
		if isErr, _ := env["isError"].(bool); isErr {
			t.Fatalf("tool error: %v", env)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(env["content"].([]map[string]any)[0]["text"].(string)), &out); err != nil {
			t.Fatal(err)
		}
		return out["content"]
	}
	if got := call(); got != threatBytes {
		t.Fatalf("original: %v", got)
	}
	p, _ := mustApply(t, root)
	r := recoveredItem(p, "fd-family", "FD-001")
	if r == nil || r.ThreatModelBackup != "forgia/fd/FD-001-threat-model.md" {
		t.Fatalf("%+v", r)
	}
	var recorded string
	for _, item := range wantState(t, root, StateCompleted).Record.Recovered {
		if item.ID == "FD-001" {
			recorded = item.ThreatModelBackup
		}
	}
	if recorded != r.ThreatModelBackup {
		t.Fatalf("the record names %q", recorded)
	}
	if got := call(); got != nil {
		t.Fatalf("after the migration: %v, want null", got)
	}
	// Copied back by hand from the backup path that the record names.
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(recorded)))
	if err != nil {
		t.Fatal(err)
	}
	before := treeDigest(t, filepath.Join(root, ".forgia"), "fd/FD-001-threat-model.md")
	write(t, root, threatModel, string(data))
	if got := call(); got != threatBytes {
		t.Fatalf("after the copy: %v", got)
	}
	if treeDigest(t, filepath.Join(root, ".forgia"), "fd/FD-001-threat-model.md") != before {
		t.Fatal("the copy and the read changed something else")
	}
	wantState(t, root, StateCompleted)
}
