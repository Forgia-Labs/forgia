package migration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-002: head, applicability and output (cases P-01 to P-10).

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// legacyFamily adds a recoverable legacy family to a scaffold.
func legacyFamily(t *testing.T, root, fd string) {
	t.Helper()
	write(t, root, ".forgia/fd/"+fd+"-feature.md", testfixture.LegacyFD(fd, "closed"))
	write(t, root, ".forgia/sdd/"+fd+"/SDD-001-step.md", testfixture.LegacySDD(fd, "SDD-001", "done", "Body."))
}

// pairedFamily adds a recoverable paired family with a finalized SDD.
func pairedFamily(t *testing.T, root, fd string) *testfixture.Paired {
	t.Helper()
	p := testfixture.NewPaired(t, root)
	p.Family(fd, nil, nil, nil)
	p.Deliver(fd, "SDD-001", "a-1", nil)
	return p
}

func TestPlanIsByteStableAndBoundToTheSteeringOptions(t *testing.T) { // P-01
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	first := mustPlan(t, root)
	second := mustPlan(t, root)
	a, err := first.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) || first.PlanDigest != second.PlanDigest {
		t.Fatalf("two runs differ:\n%s\n%s", a, b)
	}
	if !hex64.MatchString(first.PlanDigest) || !hex64.MatchString(first.SourceHead) {
		t.Fatalf("digest %q head %q", first.PlanDigest, first.SourceHead)
	}
	// The digest is the SHA-256 of the canonical plan without plan_digest.
	m, err := first.Map()
	if err != nil {
		t.Fatal(err)
	}
	delete(m, "plan_digest")
	canon, err := contract.CanonicalOf(m)
	if err != nil {
		t.Fatal(err)
	}
	if got := vault.Revision(canon); got != first.PlanDigest {
		t.Fatalf("plan_digest %s, recomputed %s", first.PlanDigest, got)
	}
	if first.Schema != SchemaPlan || first.Tool != "0.9.2-test" {
		t.Fatalf("schema %q tool %q", first.Schema, first.Tool)
	}

	// Other steering options: the same head, another digest.
	for name, other := range map[string]steering.ProjectInitOptions{
		"release":   {Release: "0.9.3", SourceName: "project", Source: defaultSteering.Source},
		"directory": {Release: "0.9.2", SourceName: "project", Source: steering.ProjectSource{Kind: "local-directory", Path: "vendor/other"}},
		"source":    {Release: "0.9.2"},
		"catalogue": {Release: "0.9.2", SourceName: "project", Source: defaultSteering.Source, CatalogSHA256: strings.Repeat("a", 64)},
	} {
		p, err := buildWith(t, root, Options{Steering: other})
		if err != nil {
			t.Fatal(err)
		}
		if p.SourceHead != first.SourceHead || p.PlanDigest == first.PlanDigest {
			t.Fatalf("%s: head %s digest %s; base head %s digest %s", name, p.SourceHead, p.PlanDigest, first.SourceHead, first.PlanDigest)
		}
	}
	if got := first.Steering; got.Release != "0.9.2" || got.SourceName != "project" || got.Source.Kind != "local-directory" || got.Source.Path != "vendor/steering" {
		t.Fatalf("recorded steering options: %+v", got)
	}
	// Another binary version: another digest.
	p, err := buildWith(t, root, Options{Tool: "0.9.9"})
	if err != nil || p.PlanDigest == first.PlanDigest {
		t.Fatalf("tool version is not part of the digest: %v", err)
	}
}

func TestPlanChangesNothingInTheProject(t *testing.T) { // P-02
	fixtures := map[string]func(t *testing.T, root string){
		"scaffold": func(t *testing.T, root string) {},
		"legacy and paired families": func(t *testing.T, root string) {
			legacyFamily(t, root, "FD-001")
			pairedFamily(t, root, "FD-002")
			// The fixture writers created the lock; the plan must not create one.
			remove(t, root, ".forgia/.authoring.lock")
		},
		"blocked by the policy": func(t *testing.T, root string) {
			write(t, root, ".forgia/guardrails/deny.toml", "[read]\npatterns = [\".forgia/private/**\"]\n[write]\npatterns = [\".forgia/steering.toml\"]\n")
			write(t, root, ".forgia/private/note.md", "private\n")
		},
		"unusable policy": func(t *testing.T, root string) {
			write(t, root, ".forgia/guardrails/deny.toml", "[read\npatterns = ")
		},
		"managed": func(t *testing.T, root string) {
			write(t, root, ".forgia/steering.toml", "schema = \"x\"\n")
		},
		"a lock file is present": func(t *testing.T, root string) {
			write(t, root, ".forgia/.authoring.lock", "")
			if err := os.Chmod(filepath.Join(root, ".forgia", ".authoring.lock"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, build := range fixtures {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			write(t, root, "vendor/steering/readme.md", "packages\n")
			write(t, root, ".git/HEAD", "ref: refs/heads/main\n")
			build(t, root)
			before := projectTree(t, root)
			_, _ = buildWith(t, root, Options{})
			_, _ = buildWith(t, root, Options{})
			if after := projectTree(t, root); after != before {
				t.Fatalf("the plan changed the project:\n--- before\n%s\n--- after\n%s", before, after)
			}
			if name != "a lock file is present" {
				if _, err := os.Lstat(filepath.Join(root, ".forgia", ".authoring.lock")); err == nil {
					t.Fatal("the plan created the lock file")
				}
			}
		})
	}
}

func TestSourceHeadFollowsEveryHashedByte(t *testing.T) { // P-03
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	base := mustPlan(t, root)
	for _, rel := range []string{
		".forgia/constitution.md", ".forgia/dev-guide/lang/go.md", ".forgia/sdd/FD-001/SDD-001-step.md",
		".forgia/guardrails/ignore", ".forgia/_dashboard.md", ".forgia/ops/_templates/ops-task.md",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		original, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		changed := append([]byte{}, original...)
		changed[len(changed)/2] ^= 0x01
		if err := os.WriteFile(full, changed, 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := buildWith(t, root, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if p.SourceHead == base.SourceHead || p.PlanDigest == base.PlanDigest {
			t.Fatalf("%s: one changed byte left the head or the digest unchanged", rel)
		}
		if err := os.WriteFile(full, original, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// An added empty directory and a renamed file change the head as well.
	if err := os.Mkdir(filepath.Join(root, ".forgia", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p := mustPlan(t, root); p.SourceHead == base.SourceHead {
		t.Fatal("a new directory left the head unchanged")
	}
	remove(t, root, ".forgia/empty")
	if p := mustPlan(t, root); p.SourceHead != base.SourceHead || p.PlanDigest != base.PlanDigest {
		t.Fatal("the restored vault has another head")
	}
}

func TestSourceHeadExcludesExactlyFourPaths(t *testing.T) { // P-04, P-05
	root := newScaffold(t)
	pairedFamily(t, root, "FD-001")
	remove(t, root, ".forgia/.authoring.lock")
	if err := os.MkdirAll(filepath.Join(root, ".forgia", "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	remove(t, root, ".forgia/logs")
	base, err := buildWith(t, root, Options{})
	if err != nil {
		t.Fatal(err)
	}

	// P-04: logs/, run/ and the two lock files are outside the head, and
	// outside the plan digest.
	outside := []string{
		".forgia/logs/session.log", ".forgia/logs/deep/older.log", ".forgia/run/forgia.pid", ".forgia/run/x/state.json",
		".forgia/.authoring.lock", ".forgia/archive/.archive.lock",
	}
	for _, rel := range outside {
		write(t, root, rel, "transient\n")
		p, err := buildWith(t, root, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if p.SourceHead != base.SourceHead || p.PlanDigest != base.PlanDigest {
			t.Fatalf("P-04 %s: head %s digest %s, base head %s digest %s", rel, p.SourceHead, p.PlanDigest, base.SourceHead, base.PlanDigest)
		}
	}
	for _, name := range []string{CategoryLogs, CategoryRun} {
		c := category(base, name)
		if c == nil || !c.OutsideHead || c.Count != nil || len(c.Paths) != 0 {
			t.Fatalf("category %s: %+v", name, c)
		}
	}
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	head, err := SourceHead(context.Background(), store)
	_ = store.Close()
	if err != nil || head != base.SourceHead {
		t.Fatalf("SourceHead: %s %v, plan %s", head, err, base.SourceHead)
	}

	// P-05: a directory named run or logs at any other depth is inside.
	inside := []string{
		".forgia/fd/FD-001/sdd/SDD-001/run/output.txt", ".forgia/fd/FD-001/logs/build.log",
		".forgia/ops/logs/ops.log", ".forgia/archive/run/x", ".forgia/archive/other.lock", ".forgia/sub/.authoring.lock",
	}
	for _, rel := range inside {
		write(t, root, rel, "one\n")
		added, err := buildWith(t, root, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if added.SourceHead == base.SourceHead {
			t.Fatalf("P-05 %s: a new file inside the head left it unchanged", rel)
		}
		write(t, root, rel, "two\n")
		changed, err := buildWith(t, root, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if changed.SourceHead == added.SourceHead || changed.PlanDigest == added.PlanDigest {
			t.Fatalf("P-05 %s: a changed file inside the head left it unchanged", rel)
		}
		remove(t, root, rel)
	}
}

func notApplicable(t *testing.T, root string) *NotApplicableError {
	t.Helper()
	_, err := buildWith(t, root, Options{})
	var na *NotApplicableError
	if !errors.As(err, &na) {
		t.Fatalf("want migration_not_applicable, got %v", err)
	}
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) || len(pe.Details) != 1 || pe.Details[0].Rule != RuleNotApplicable {
		t.Fatalf("the refusal is not a precondition failure with the rule: %v", err)
	}
	if vault.CodeOf(err) != vault.CodePreconditionFailed {
		t.Fatalf("code %s", vault.CodeOf(err))
	}
	return na
}

func TestPlanNeedsAnUnmanagedVault(t *testing.T) { // P-06
	t.Run("steering manifest", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/steering.toml", "schema = \"forgia.steering-project/v1\"\n")
		na := notApplicable(t, root)
		if na.State.Value != StateManaged || !na.State.Manifest || na.State.Details()["state"] != "managed" {
			t.Fatalf("%+v", na.State)
		}
	})
	t.Run("steering directory", func(t *testing.T) {
		root := newScaffold(t)
		if err := os.MkdirAll(filepath.Join(root, ".forgia", "steering"), 0o755); err != nil {
			t.Fatal(err)
		}
		na := notApplicable(t, root)
		if na.State.Value != StateManaged || !na.State.SteeringDir {
			t.Fatalf("%+v", na.State)
		}
	})
	t.Run("completion file without a record", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, CompletionPath, "{}\n")
		if na := notApplicable(t, root); na.State.Value != StateCompletionWithoutRecord {
			t.Fatalf("%+v", na.State)
		}
	})
	t.Run("no vault", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, err = buildWith(t, root, Options{})
		var ve *vault.Error
		if !errors.As(err, &ve) || ve.Code != vault.CodeNotInitialized || ve.Message != "vault is not initialized; run forgia init" {
			t.Fatalf("want the existing no-vault error, got %v", err)
		}
		if st, err := StateOf(context.Background(), root); err != nil || st.Value != StateNoVault {
			t.Fatalf("state %+v %v", st, err)
		}
		entries, _ := os.ReadDir(root)
		if len(entries) != 0 {
			t.Fatalf("the refused plan created %v", entries)
		}
	})
	t.Run("unmanaged", func(t *testing.T) {
		root := newScaffold(t)
		if st, err := StateOf(context.Background(), root); err != nil || st.Value != StateUnmanaged {
			t.Fatalf("state %+v %v", st, err)
		}
	})
}

const stagingName = StagingPrefix + "0123456789abcdef"

var (
	recordPlanDigest = strings.Repeat("1", 64)
	recordSourceHead = strings.Repeat("2", 64)
)

// recordDoc returns the bytes of a valid migration record, after edit changed
// its members.
func recordDoc(t *testing.T, edit func(m map[string]any)) []byte {
	t.Helper()
	m := map[string]any{"schema": SchemaRecord, "tool": "0.9.2", "plan_digest": recordPlanDigest, "source_head": recordSourceHead,
		"staging": stagingName, "recovered": []any{}, "manual": []any{}, "inventory": []any{}}
	if edit != nil {
		edit(m)
	}
	record, err := contract.CanonicalOf(m)
	if err != nil {
		t.Fatal(err)
	}
	return append(record, '\n')
}

// migratedVault writes the record of a migration into a scaffold and returns
// the bytes of the record.
func migratedVault(t *testing.T, root string) []byte {
	t.Helper()
	record := recordDoc(t, nil)
	// The record that the fixture writes is the one the Record type encodes.
	typed, err := contract.CanonicalOf(Record{Schema: SchemaRecord, Tool: "0.9.2", PlanDigest: recordPlanDigest,
		SourceHead: recordSourceHead, Staging: stagingName, Recovered: []Recovered{}, Manual: []ManualItem{}, Inventory: []FileRef{}})
	if err != nil || string(typed)+"\n" != string(record) {
		t.Fatalf("the fixture record differs from the Record type: %v\n%s\n%s", err, typed, record)
	}
	write(t, root, ".forgia/steering.toml", "schema = \"forgia.steering-project/v1\"\n")
	write(t, root, RecordPath, string(record))
	return record
}

// completionDoc returns a completion file that equals the record with the
// given bytes on all four binding values, after edit changed its members.
func completionDoc(t *testing.T, record []byte, edit func(m map[string]any)) string {
	t.Helper()
	m := map[string]any{"schema": SchemaCompletion, "record_sha256": vault.Revision(record),
		"plan_digest": recordPlanDigest, "source_head": recordSourceHead, "backup": BackupName}
	if edit != nil {
		edit(m)
	}
	c, err := contract.CanonicalOf(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(c) + "\n"
}

func completionFor(t *testing.T, record []byte) string {
	t.Helper()
	want, err := contract.CanonicalOf(Completion{Schema: SchemaCompletion, RecordSHA256: vault.Revision(record),
		PlanDigest: recordPlanDigest, SourceHead: recordSourceHead, Backup: BackupName})
	got := completionDoc(t, record, nil)
	if err != nil || string(want)+"\n" != got {
		t.Fatalf("the fixture completion differs from the Completion type: %v", err)
	}
	return got
}

// stateWant is the expected migration state of a refused plan.
type stateWant struct {
	value                               StateValue
	record, backup, completion, staging string
	parked                              bool
}

// refusedState computes the plan of a migrated vault, which must be refused
// with migration_not_applicable, and checks the reported state, the detail
// members, and that the state was computed with Lstat and two reads only: no
// .git path was read, the backup and the staging directory were never opened,
// and nothing in the project changed.
func refusedState(t *testing.T, root string, want stateWant) State {
	t.Helper()
	before := projectTree(t, root)
	opens := steeringtest.WatchOpens(t, filepath.Join(root, ".git"), filepath.Join(root, ".git", "HEAD"), filepath.Join(root, ".git", "config"))
	var seen reads
	_, err := buildWith(t, root, Options{trace: seen.record})
	var na *NotApplicableError
	if !errors.As(err, &na) {
		t.Fatalf("want migration_not_applicable, got %v", err)
	}
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) || len(pe.Details) != 1 || pe.Details[0].Rule != RuleNotApplicable {
		t.Fatalf("the refusal is not a precondition failure with the rule: %v", err)
	}
	st := na.State
	if st.Value != want.value || st.Backup != want.backup || st.Completion != want.completion || st.Staging != want.staging || st.Parked != want.parked {
		t.Fatalf("state %s backup %s completion %s staging %q parked %v; want %+v", st.Value, st.Backup, st.Completion, st.Staging, st.Parked, want)
	}
	if (st.Record != nil) != (want.record == RecordValid) || !st.RecordFound {
		t.Fatalf("record %+v found %v; want %s", st.Record, st.RecordFound, want.record)
	}
	details := st.Details()
	wantDetails := map[string]any{"state": string(want.value), "record": want.record, "backup": want.backup, "completion": want.completion}
	if want.staging != "" {
		wantDetails["staging"] = want.staging
	}
	if fmt.Sprint(details) != fmt.Sprint(wantDetails) {
		t.Fatalf("details %v, want %v", details, wantDetails)
	}
	if want.value == StateOriginalMissing && details["state"] != RuleOriginalMissing {
		t.Fatalf("details %v", details)
	}
	if want.value == StateRecordInvalid && (!strings.Contains(err.Error(), "record that is not valid") || !strings.Contains(pe.Details[0].Message, "record that is not valid")) {
		t.Fatalf("the refusal does not say that the record is invalid: %v", err)
	}
	// The same state from the exported function.
	direct, err := StateOf(context.Background(), root)
	if err != nil || direct.Value != st.Value || direct.Backup != st.Backup || direct.Parked != st.Parked || direct.Completion != st.Completion {
		t.Fatalf("StateOf: %+v %v", direct, err)
	}
	if got := seen.touched(".git"); len(got) != 0 {
		t.Fatalf("the plan touched Git paths: %v", got)
	}
	for _, e := range seen.events {
		op, rel, _ := strings.Cut(e, " ")
		if op != "lstat" && rel != RecordPath && rel != CompletionPath {
			t.Fatalf("the state was computed with a read of %s", e)
		}
		if op != "lstat" && (rel == BackupName || strings.HasPrefix(rel, BackupName+"/") || strings.HasPrefix(rel, StagingPrefix)) {
			t.Fatalf("the plan read %s", e)
		}
	}
	if opens != nil {
		if counts := opens.Counts(); len(counts) != 0 {
			t.Fatalf("Git paths were opened: %v", counts)
		}
	}
	if after := projectTree(t, root); after != before {
		t.Fatalf("the refused plan changed the project")
	}
	return st
}

// migratedScaffold is a scaffold with a .git directory, as the state tests
// use it.
func migratedScaffold(t *testing.T) string {
	t.Helper()
	root := newScaffold(t)
	write(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	write(t, root, ".git/config", "[core]\n")
	return root
}

func TestPlanReportsEveryMigrationState(t *testing.T) { // P-10
	// No Git command can run: PATH holds no git.
	t.Setenv("PATH", t.TempDir())

	parkOriginal := func(t *testing.T, root string) {
		write(t, root, stagingName+"/.forgia/constitution.md", "original\n")
	}
	cases := []struct {
		name  string
		build func(t *testing.T, root string)
		want  stateWant
	}{
		{"completed with the backup", func(t *testing.T, root string) {
			write(t, root, CompletionPath, completionFor(t, migratedVault(t, root)))
			write(t, root, "forgia/constitution.md", "original\n")
		}, stateWant{StateCompleted, RecordValid, Present, Present, stagingName, false}},
		// The positive control of the contract: a clone holds the valid record
		// and the completion that equals it on all four values, and neither
		// forgia/ nor the parked original.
		{"completed without the backup (a clone)", func(t *testing.T, root string) {
			write(t, root, CompletionPath, completionFor(t, migratedVault(t, root)))
		}, stateWant{StateCompleted, RecordValid, Absent, Present, stagingName, false}},
		{"pending with the parked original", func(t *testing.T, root string) {
			migratedVault(t, root)
			parkOriginal(t, root)
		}, stateWant{StatePending, RecordValid, Absent, Absent, stagingName, true}},
		{"pending and a foreign forgia", func(t *testing.T, root string) {
			migratedVault(t, root)
			parkOriginal(t, root)
			write(t, root, "forgia", "a foreign file\n")
		}, stateWant{StatePending, RecordValid, Present, Absent, stagingName, true}},
		{"interrupted after the rename", func(t *testing.T, root string) {
			migratedVault(t, root)
			write(t, root, "forgia/constitution.md", "original\n")
		}, stateWant{StateInterruptedAfterRename, RecordValid, Present, Absent, stagingName, false}},
		{"neither the parked original nor the backup", func(t *testing.T, root string) {
			migratedVault(t, root)
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Absent, stagingName, false}},

		// The completion counts only when it is valid and equals the record on
		// all four values. Each value differs on its own here.
		{"completion bound to another record", func(t *testing.T, root string) {
			migratedVault(t, root)
			write(t, root, CompletionPath, completionFor(t, []byte("another record\n")))
			write(t, root, "forgia/constitution.md", "original\n")
		}, stateWant{StateInterruptedAfterRename, RecordValid, Present, Invalid, stagingName, false}},
		{"completion with another plan digest", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, CompletionPath, completionDoc(t, record, func(m map[string]any) { m["plan_digest"] = strings.Repeat("3", 64) }))
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Invalid, stagingName, false}},
		{"completion with another source head", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, CompletionPath, completionDoc(t, record, func(m map[string]any) { m["source_head"] = strings.Repeat("3", 64) }))
			write(t, root, "forgia/constitution.md", "original\n")
		}, stateWant{StateInterruptedAfterRename, RecordValid, Present, Invalid, stagingName, false}},
		{"completion with another backup name", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, CompletionPath, completionDoc(t, record, func(m map[string]any) { m["backup"] = "forgia-old" }))
			parkOriginal(t, root)
		}, stateWant{StatePending, RecordValid, Absent, Invalid, stagingName, true}},
		{"completion with only the schema and the record digest", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, CompletionPath, completionDoc(t, record, func(m map[string]any) {
				delete(m, "plan_digest")
				delete(m, "source_head")
				delete(m, "backup")
			}))
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Invalid, stagingName, false}},
		{"completion of another schema", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, CompletionPath, completionDoc(t, record, func(m map[string]any) { m["schema"] = "forgia.migration-completion/v2" }))
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Invalid, stagingName, false}},
		{"completion whose backup name is not a string", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, CompletionPath, completionDoc(t, record, func(m map[string]any) { m["backup"] = []any{BackupName} }))
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Invalid, stagingName, false}},
		{"completion that is not JSON", func(t *testing.T, root string) {
			migratedVault(t, root)
			write(t, root, CompletionPath, "not json")
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Invalid, stagingName, false}},
		{"completion that is a JSON array", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, CompletionPath, "["+strings.TrimSpace(completionFor(t, record))+"]\n")
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Invalid, stagingName, false}},
		{"a directory in place of the completion file", func(t *testing.T, root string) {
			migratedVault(t, root)
			write(t, root, CompletionPath+"/x", "x")
			parkOriginal(t, root)
		}, stateWant{StatePending, RecordValid, Absent, Invalid, stagingName, true}},
		{"a symbolic link in place of the completion file", func(t *testing.T, root string) {
			record := migratedVault(t, root)
			write(t, root, "elsewhere/migration-complete.json", completionFor(t, record))
			if err := os.Symlink(filepath.Join(root, "elsewhere", "migration-complete.json"), filepath.Join(root, filepath.FromSlash(CompletionPath))); err != nil {
				t.Fatal(err)
			}
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Invalid, stagingName, false}},

		// The parked original is the directory <staging>/.forgia and nothing
		// else at that path.
		{"a regular file at the path of the parked original", func(t *testing.T, root string) {
			migratedVault(t, root)
			write(t, root, stagingName+"/.forgia", "not a vault\n")
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Absent, stagingName, false}},
		{"a symbolic link at the path of the parked original", func(t *testing.T, root string) {
			migratedVault(t, root)
			write(t, root, "elsewhere/.forgia/constitution.md", "original\n")
			write(t, root, stagingName+"/keep", "x\n")
			if err := os.Symlink(filepath.Join(root, "elsewhere", ".forgia"), filepath.Join(root, stagingName, ".forgia")); err != nil {
				t.Fatal(err)
			}
			write(t, root, "forgia/constitution.md", "original\n")
		}, stateWant{StateInterruptedAfterRename, RecordValid, Present, Absent, stagingName, false}},
		{"a staging name that is a symbolic link", func(t *testing.T, root string) {
			migratedVault(t, root)
			write(t, root, "elsewhere/.forgia/constitution.md", "original\n")
			if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, stagingName)); err != nil {
				t.Fatal(err)
			}
		}, stateWant{StateOriginalMissing, RecordValid, Absent, Absent, stagingName, false}},

		// A record that is not valid never leads to completed, and no staging
		// name is taken from it. The first case is the one of the independent
		// review: a record of another schema and a completion that holds only
		// the schema and the digest of the record bytes.
		{"an invalid record and a completion bound to its bytes only", func(t *testing.T, root string) {
			record := []byte(`{"schema":"test-invalid-record"}` + "\n")
			write(t, root, RecordPath, string(record))
			write(t, root, CompletionPath, `{"schema":"`+SchemaCompletion+`","record_sha256":"`+vault.Revision(record)+`"}`+"\n")
		}, stateWant{StateRecordInvalid, RecordInvalid, Absent, Invalid, "", false}},
		{"a record that names no valid staging directory", func(t *testing.T, root string) {
			write(t, root, RecordPath, string(recordDoc(t, func(m map[string]any) { m["staging"] = "../outside" })))
			write(t, root, "outside/.forgia/x", "x")
		}, stateWant{StateRecordInvalid, RecordInvalid, Absent, Absent, "", false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := migratedScaffold(t)
			tc.build(t, root)
			refusedState(t, root, tc.want)
		})
	}
}

func TestMigrationRecordMustBeValid(t *testing.T) { // P-10: the record
	t.Setenv("PATH", t.TempDir())
	edit := func(change func(m map[string]any)) func(t *testing.T) string {
		return func(t *testing.T) string { return string(recordDoc(t, change)) }
	}
	text := func(s string) func(t *testing.T) string { return func(*testing.T) string { return s } }
	set := func(name string, value any) func(t *testing.T) string {
		return edit(func(m map[string]any) { m[name] = value })
	}
	records := map[string]func(t *testing.T) string{
		"not JSON":                      text("not json\n"),
		"empty":                         text(""),
		"a JSON array":                  text("[" + strings.TrimSpace(string(recordDoc(t, nil))) + "]\n"),
		"JSON null":                     text("null\n"),
		"another schema":                set("schema", "test-invalid-record"),
		"the completion schema":         set("schema", SchemaCompletion),
		"schema is not a string":        set("schema", 1),
		"tool is not a string":          set("tool", 92),
		"tool is empty":                 set("tool", ""),
		"plan digest too short":         set("plan_digest", strings.Repeat("1", 63)),
		"plan digest in upper case":     set("plan_digest", strings.Repeat("A", 64)),
		"plan digest is not a string":   set("plan_digest", 1),
		"source head is not hex":        set("source_head", strings.Repeat("g", 64)),
		"source head too long":          set("source_head", strings.Repeat("2", 65)),
		"staging outside the root":      set("staging", "../outside"),
		"staging without the prefix":    set("staging", "0123456789abcdef"),
		"staging with a path":           set("staging", stagingName+"/x"),
		"staging is not a string":       set("staging", []any{stagingName}),
		"recovered is null":             set("recovered", nil),
		"recovered is an object":        set("recovered", map[string]any{}),
		"recovered holds a string":      set("recovered", []any{"FD-001"}),
		"manual is a string":            set("manual", "none"),
		"inventory is an object":        set("inventory", map[string]any{}),
		"inventory holds a number":      set("inventory", []any{1}),
		"inventory entry of wrong kind": set("inventory", []any{map[string]any{"path": 1, "sha256": "x"}}),
	}
	for _, name := range []string{"schema", "tool", "plan_digest", "source_head", "staging", "recovered", "manual", "inventory"} {
		records["without "+name] = edit(func(m map[string]any) { delete(m, name) })
	}
	for name, record := range records {
		t.Run(name, func(t *testing.T) {
			root := migratedScaffold(t)
			data := record(t)
			write(t, root, ".forgia/steering.toml", "schema = \"forgia.steering-project/v1\"\n")
			write(t, root, RecordPath, data)
			// Everything else says "completed": a completion that equals the
			// file on every value it can, the backup, and a parked original
			// under the staging name of the fixture.
			write(t, root, CompletionPath, completionFor(t, []byte(data)))
			write(t, root, "forgia/constitution.md", "original\n")
			write(t, root, stagingName+"/.forgia/constitution.md", "original\n")
			st := refusedState(t, root, stateWant{StateRecordInvalid, RecordInvalid, Present, Invalid, "", false})
			if st.Record != nil || st.Staging != "" || st.Parked {
				t.Fatalf("an invalid record was trusted: %+v", st)
			}
		})
	}
	t.Run("a directory at the record path", func(t *testing.T) {
		root := migratedScaffold(t)
		write(t, root, RecordPath+"/x", "x")
		refusedState(t, root, stateWant{StateRecordInvalid, RecordInvalid, Absent, Absent, "", false})
	})
	t.Run("a symbolic link at the record path", func(t *testing.T) {
		root := migratedScaffold(t)
		record := recordDoc(t, nil)
		write(t, root, "elsewhere/migration.json", string(record))
		if err := os.Symlink(filepath.Join(root, "elsewhere", "migration.json"), filepath.Join(root, filepath.FromSlash(RecordPath))); err != nil {
			t.Fatal(err)
		}
		write(t, root, CompletionPath, completionFor(t, record))
		refusedState(t, root, stateWant{StateRecordInvalid, RecordInvalid, Absent, Invalid, "", false})
	})
	// The control: the same fixture with the valid record is completed.
	t.Run("the valid record", func(t *testing.T) {
		root := migratedScaffold(t)
		write(t, root, CompletionPath, completionFor(t, migratedVault(t, root)))
		write(t, root, "forgia/constitution.md", "original\n")
		write(t, root, stagingName+"/.forgia/constitution.md", "original\n")
		st := refusedState(t, root, stateWant{StateCompleted, RecordValid, Present, Present, stagingName, true})
		if st.Record == nil || st.Record.PlanDigest != recordPlanDigest || st.Record.SourceHead != recordSourceHead || st.Record.Staging != stagingName {
			t.Fatalf("record %+v", st.Record)
		}
	})
	// A valid record may hold entries in its three lists.
	t.Run("a valid record with entries", func(t *testing.T) {
		root := migratedScaffold(t)
		record := recordDoc(t, func(m map[string]any) {
			m["inventory"] = []any{map[string]any{"path": ".forgia/constitution.md", "sha256": strings.Repeat("4", 64)}}
			m["recovered"] = []any{map[string]any{"kind": "fd-family", "id": "FD-001", "layout": "legacy", "files": []any{}}}
			m["manual"] = []any{map[string]any{"path": ".forgia/x", "kind": "file", "form": "denied-path", "reason": ReasonPolicyDenied, "backup_path": "forgia/x"}}
		})
		write(t, root, RecordPath, string(record))
		write(t, root, CompletionPath, completionDoc(t, record, nil))
		st := refusedState(t, root, stateWant{StateCompleted, RecordValid, Absent, Present, stagingName, false})
		if len(st.Record.Inventory) != 1 || len(st.Record.Recovered) != 1 || len(st.Record.Manual) != 1 {
			t.Fatalf("record %+v", st.Record)
		}
	})
}

func TestPlanTextListsCountsReasonsAndTheDigest(t *testing.T) { // P-07 (text rendering; the command is tested in cmd/forgia/cmd)
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	write(t, root, ".forgia/fd/FD-001-threat-model.md", "# Threat model\n")
	write(t, root, ".forgia/sdd/SDD-009-loose.md", testfixture.LegacySDD("FD-001", "SDD-009", "done", "Loose."))
	write(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	p := mustPlan(t, root)
	var out bytes.Buffer
	p.WriteText(&out)
	text := out.String()
	for _, want := range []string{
		"enable:       true", "backup:       forgia/ (free)", "gitignore:    template (generated v0.8.0..v0.9.1)",
		"carry:        4 base file(s)", "recover:      1 item(s), 2 file(s) (fd-family 1)", "manual:       2 item(s)",
		ReasonThreatModel, ReasonLayoutWithoutReader, "dev-guide", "plan digest:  " + p.PlanDigest, "source head:  " + p.SourceHead,
		"notice:", "[threat_model_not_imported] .forgia/fd/FD-001-threat-model.md -> forgia/fd/FD-001-threat-model.md",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the text output lacks %q:\n%s", want, text)
		}
	}
	// The canonical form is one line of JSON.
	canon, err := p.Canonical()
	if err != nil || bytes.ContainsAny(canon, "\n\r") || !bytes.HasPrefix(canon, []byte(`{"backup":`)) {
		t.Fatalf("canonical plan: %v %s", err, canon)
	}
}

func TestPlanReportsABlockedBackupNameWithoutOpeningIt(t *testing.T) { // P-08
	kinds := map[string]func(t *testing.T, root string) []string{
		"file": func(t *testing.T, root string) []string {
			write(t, root, "forgia", "a file named forgia\n")
			return []string{filepath.Join(root, "forgia")}
		},
		"directory": func(t *testing.T, root string) []string {
			write(t, root, "forgia/inner/file.txt", "content\n")
			return []string{filepath.Join(root, "forgia"), filepath.Join(root, "forgia", "inner")}
		},
		"dangling symbolic link": func(t *testing.T, root string) []string {
			if err := os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "forgia")); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"symbolic link to a directory": func(t *testing.T, root string) []string {
			write(t, root, "elsewhere/file.txt", "content\n")
			if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, "forgia")); err != nil {
				t.Fatal(err)
			}
			return []string{filepath.Join(root, "elsewhere")}
		},
		// The form of the independent review: a relative target that does not
		// exist.
		"dangling symbolic link with a relative target": func(t *testing.T, root string) []string {
			if err := os.Symlink("nonexistent-local-backup", filepath.Join(root, "forgia")); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"symbolic link to a file": func(t *testing.T, root string) []string {
			write(t, root, "elsewhere.txt", "content\n")
			if err := os.Symlink("elsewhere.txt", filepath.Join(root, "forgia")); err != nil {
				t.Fatal(err)
			}
			return []string{filepath.Join(root, "elsewhere.txt")}
		},
		"symbolic link to the vault": func(t *testing.T, root string) []string {
			if err := os.Symlink(".forgia", filepath.Join(root, "forgia")); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"empty directory": func(t *testing.T, root string) []string {
			if err := os.Mkdir(filepath.Join(root, "forgia"), 0o755); err != nil {
				t.Fatal(err)
			}
			return []string{filepath.Join(root, "forgia")}
		},
		"named pipe": func(t *testing.T, root string) []string {
			makeFIFO(t, filepath.Join(root, "forgia"))
			return []string{filepath.Join(root, "forgia")}
		},
	}
	for name, build := range kinds {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			free := mustPlan(t, root)
			if free.Backup != (Backup{Path: "forgia", State: "free"}) {
				t.Fatalf("free: %+v", free.Backup)
			}
			watch := build(t, root)
			before := projectTree(t, root)
			opens := steeringtest.WatchOpens(t, watch...)
			var seen reads
			p, err := buildWith(t, root, Options{trace: seen.record})
			if err != nil {
				t.Fatal(err)
			}
			if p.Backup != (Backup{Path: "forgia", State: "blocked"}) {
				t.Fatalf("backup: %+v", p.Backup)
			}
			// The state of the backup name is reported; it does not decide
			// enable.
			if !p.Enable || len(p.BlockedBy) != 0 || p.Enable != free.Enable {
				t.Fatalf("enable %v blocked by %+v with a taken backup name", p.Enable, p.BlockedBy)
			}
			checkPlan(t, root, p)
			if p.SourceHead != free.SourceHead || p.PlanDigest == free.PlanDigest {
				t.Fatalf("the backup state must be in the digest and outside the head")
			}
			for _, e := range seen.touched("forgia") {
				if e != "lstat forgia" {
					t.Fatalf("the plan did more than lstat the backup name: %s", e)
				}
			}
			if opens != nil {
				if counts := opens.Counts(); len(counts) != 0 {
					t.Fatalf("the entry named forgia was opened: %v", counts)
				}
			}
			if after := projectTree(t, root); after != before {
				t.Fatal("the plan changed the project")
			}
		})
	}
}

func TestPlanNoticeOnTheBackupAndVersionControl(t *testing.T) { // P-09
	t.Setenv("PATH", t.TempDir()) // no git on PATH
	check := func(t *testing.T, root string, watch ...string) *Plan {
		t.Helper()
		opens := steeringtest.WatchOpens(t, watch...)
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range seen.touched(".git") {
			if e != "lstat .git" {
				t.Fatalf("the plan did more than lstat .git: %s", e)
			}
		}
		if opens != nil {
			if counts := opens.Counts(); len(counts) != 0 {
				t.Fatalf("Git paths were opened: %v", counts)
			}
		}
		return p
	}
	wantNotice := func(t *testing.T, p *Plan) {
		t.Helper()
		n := p.Notice
		if n == nil {
			t.Fatal("no notice")
		}
		all := n.BackupPath + "\n" + n.GitConfiguration + "\n" + strings.Join(n.Ways, "\n") + "\n" + n.Limit
		for _, want := range []string{
			"forgia/", "changes no Git configuration", "git add -- .forgia", "/forgia/", ".git/info/exclude",
			"/.forgia/private-note.txt", "forgia/private-note.txt",
		} {
			if !strings.Contains(all, want) {
				t.Errorf("the notice lacks %q: %s", want, all)
			}
		}
		if n.BackupPath != "forgia/" || len(n.Ways) != 2 {
			t.Fatalf("notice %+v", n)
		}
	}
	t.Run("a .git directory", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".git/HEAD", "ref: refs/heads/main\n")
		write(t, root, ".git/info/exclude", "/forgia/\n")
		p := check(t, root, filepath.Join(root, ".git"), filepath.Join(root, ".git", "HEAD"), filepath.Join(root, ".git", "info"), filepath.Join(root, ".git", "info", "exclude"))
		wantNotice(t, p)
	})
	t.Run("a .git file, as in a worktree", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".git", "gitdir: /somewhere/else/.git/worktrees/x\n")
		p := check(t, root, filepath.Join(root, ".git"))
		wantNotice(t, p)
	})
	t.Run("a dangling .git symbolic link", func(t *testing.T) {
		root := newScaffold(t)
		if err := os.Symlink("nowhere/.git", filepath.Join(root, ".git")); err != nil {
			t.Fatal(err)
		}
		wantNotice(t, check(t, root))
	})
	t.Run("a .git symbolic link to a directory", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, "elsewhere/gitdir/HEAD", "ref: refs/heads/main\n")
		write(t, root, "elsewhere/gitdir/info/exclude", "/forgia/\n")
		if err := os.Symlink(filepath.Join("elsewhere", "gitdir"), filepath.Join(root, ".git")); err != nil {
			t.Fatal(err)
		}
		gitdir := filepath.Join(root, "elsewhere", "gitdir")
		p := check(t, root, gitdir, filepath.Join(gitdir, "HEAD"), filepath.Join(gitdir, "info"), filepath.Join(gitdir, "info", "exclude"))
		wantNotice(t, p)
	})
	t.Run("a .git named pipe", func(t *testing.T) {
		root := newScaffold(t)
		makeFIFO(t, filepath.Join(root, ".git"))
		wantNotice(t, check(t, root, filepath.Join(root, ".git")))
	})
	t.Run("the notice is the same for every kind of entry", func(t *testing.T) {
		digests := map[string]bool{}
		for _, build := range []func(root string){
			func(root string) { write(t, root, ".git/HEAD", "x\n") },
			func(root string) { write(t, root, ".git", "gitdir: /somewhere\n") },
			func(root string) {
				if err := os.Symlink("nowhere", filepath.Join(root, ".git")); err != nil {
					t.Fatal(err)
				}
			},
		} {
			root := newScaffold(t)
			build(root)
			digests[check(t, root).PlanDigest] = true
		}
		if len(digests) != 1 {
			t.Fatalf("the kind of the .git entry changed the plan: %d digests", len(digests))
		}
	})
	t.Run("no .git entry", func(t *testing.T) {
		root := newScaffold(t)
		with := func() string {
			other := newScaffold(t)
			write(t, other, ".git/HEAD", "x\n")
			return mustPlan(t, other).PlanDigest
		}()
		p := check(t, root)
		if p.Notice != nil {
			t.Fatalf("a notice without a .git entry: %+v", p.Notice)
		}
		m, err := p.Map()
		if err != nil {
			t.Fatal(err)
		}
		if _, has := m["notice"]; has {
			t.Fatal("the notice member is present without a .git entry")
		}
		if p.PlanDigest == with {
			t.Fatal("the notice is not part of the digest")
		}
	})
}
