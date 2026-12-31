package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/testfixture"
)

// FD-017 SDD-002: the command `forgia migration plan` (case P-07, and the
// command side of P-01, P-02, P-06 and P-10).

func migrationRoot() *cobra.Command {
	root := &cobra.Command{Use: "forgia", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newMigrationCmd())
	return root
}

// migrationProject is a temporary project with a 0.9.1 scaffold; the command
// runs in it.
func migrationProject(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testfixture.Scaffold091(t, dir)
	testfixture.WriteProjectFile(t, dir, ".forgia/fd/FD-001-feature.md", testfixture.LegacyFD("FD-001", "closed"))
	testfixture.WriteProjectFile(t, dir, ".forgia/sdd/FD-001/SDD-001-step.md", testfixture.LegacySDD("FD-001", "SDD-001", "done", "Body."))
	testfixture.WriteProjectFile(t, dir, ".forgia/fd/FD-001-threat-model.md", "# Threat model\n")
	t.Chdir(dir)
	return dir
}

var planFlags = []string{"migration", "plan", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering"}

func projectListing(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		b.WriteString(rel + " " + fi.Mode().String() + " " + fi.ModTime().String() + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestMigrationPlanJSONIsOneCanonicalLine(t *testing.T) { // P-07, P-01, P-02
	dir := migrationProject(t)
	before := projectListing(t, dir)
	first := runWith(migrationRoot(), "", with(planFlags, "--json")...)
	second := runWith(migrationRoot(), "", with(planFlags, "--json")...)
	if first.exit != 0 || first.stderr != "" {
		t.Fatalf("exit %d stderr %q", first.exit, first.stderr)
	}
	if first.stdout != second.stdout {
		t.Fatalf("two runs differ:\n%s\n%s", first.stdout, second.stdout)
	}
	if after := projectListing(t, dir); after != before {
		t.Fatalf("the command changed the project:\n%s\n%s", before, after)
	}
	// Exactly one line, in canonical form.
	line, rest, found := strings.Cut(first.stdout, "\n")
	if !found || rest != "" {
		t.Fatalf("--json must print exactly one line: %q", first.stdout)
	}
	canon, err := contract.Canonical([]byte(line))
	if err != nil || !bytes.Equal(canon, []byte(line)) {
		t.Fatalf("the line is not canonical JSON: %v", err)
	}
	var out struct {
		OK     bool `json:"ok"`
		Result struct {
			Schema     string `json:"schema"`
			Tool       string `json:"tool"`
			Enable     bool   `json:"enable"`
			PlanDigest string `json:"plan_digest"`
			SourceHead string `json:"source_head"`
			Steering   struct {
				Release string `json:"release"`
				Source  struct {
					Kind string `json:"kind"`
					Path string `json:"path"`
				} `json:"source"`
			} `json:"steering"`
			Manual []struct {
				Reason     string `json:"reason"`
				Path       string `json:"path"`
				BackupPath string `json:"backup_path"`
			} `json:"manual"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &out); err != nil {
		t.Fatal(err)
	}
	r := out.Result
	if !out.OK || !r.Enable || r.Schema != "forgia.migration-plan/v1" || r.Tool != Version {
		t.Fatalf("result: %+v", r)
	}
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if !hex.MatchString(r.PlanDigest) || !hex.MatchString(r.SourceHead) {
		t.Fatalf("digest %q head %q", r.PlanDigest, r.SourceHead)
	}
	if r.Steering.Release != "0.9.2" || r.Steering.Source.Kind != "local-directory" || r.Steering.Source.Path != "vendor/steering" {
		t.Fatalf("recorded steering flags: %+v", r.Steering)
	}
	if len(r.Manual) != 1 || r.Manual[0].Reason != "threat_model_not_imported" || r.Manual[0].Path != ".forgia/fd/FD-001-threat-model.md" ||
		r.Manual[0].BackupPath != "forgia/fd/FD-001-threat-model.md" {
		t.Fatalf("manual: %+v", r.Manual)
	}
	// Every member of the plan is present.
	var raw struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{"schema", "tool", "steering", "source_head", "backup", "enable", "blocked_by", "policy", "gitignore",
		"carry", "scaffold", "recover", "manual", "not_imported", "plan_digest"} {
		if _, ok := raw.Result[member]; !ok {
			t.Errorf("the plan lacks the member %q", member)
		}
	}

	// Other steering flags: another digest.
	other := runWith(migrationRoot(), "", "migration", "plan", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/other", "--json")
	var o struct {
		Result struct {
			PlanDigest string `json:"plan_digest"`
			SourceHead string `json:"source_head"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(other.stdout), &o); err != nil || other.exit != 0 {
		t.Fatalf("%v %v", err, other)
	}
	if o.Result.PlanDigest == r.PlanDigest || o.Result.SourceHead != r.SourceHead {
		t.Fatalf("other flags: digest %s head %s", o.Result.PlanDigest, o.Result.SourceHead)
	}

	// Text output: counts, manual reasons and the digest.
	text := runWith(migrationRoot(), "", planFlags...)
	if text.exit != 0 || text.stderr != "" {
		t.Fatalf("text: %+v", text)
	}
	for _, want := range []string{"enable:       true", "carry:        4 base file(s)", "recover:      1 item(s), 2 file(s)", "manual:       1 item(s)",
		"threat_model_not_imported", "dev-guide", "plan digest:  " + r.PlanDigest} {
		if !strings.Contains(text.stdout, want) {
			t.Errorf("the text output lacks %q:\n%s", want, text.stdout)
		}
	}
}

func TestMigrationPlanTakesTheSteeringFlagsOfInit(t *testing.T) {
	plan := newMigrationPlanCmd()
	for _, name := range []string{"release", "source-name", "github-repo", "local-directory", "https-directory", "catalog-sha256"} {
		mine := plan.Flags().Lookup("steering-" + name)
		theirs := initCmd.Flags().Lookup("steering-" + name)
		if mine == nil || theirs == nil || mine.Usage != theirs.Usage || mine.DefValue != theirs.DefValue {
			t.Errorf("--steering-%s differs from forgia init", name)
		}
	}
	if plan.Flags().Lookup("json") == nil {
		t.Error("no --json flag")
	}
	migrationProject(t)
	// Usage errors exit 2 and print one JSON error line with --json.
	for name, args := range map[string][]string{
		"two source locations": {"migration", "plan", "--steering-release", "0.9.2", "--steering-local-directory", "a", "--steering-github-repo", "o/r", "--json"},
		"a bad release":        {"migration", "plan", "--steering-release", "latest", "--json"},
		"an unknown flag":      {"migration", "plan", "--json", "--steering"},
		"an argument":          {"migration", "plan", "extra", "--json"},
	} {
		res := runWith(migrationRoot(), "", args...)
		var e struct {
			OK    bool `json:"ok"`
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if res.exit != exitUsage || json.Unmarshal([]byte(res.stdout), &e) != nil || e.OK || e.Error.Code != "invalid_input" {
			t.Errorf("%s: exit %d stdout %q stderr %q", name, res.exit, res.stdout, res.stderr)
		}
	}
}

func TestMigrationPlanRefusals(t *testing.T) { // P-06, P-10 through the command
	type detail struct {
		Rule, Path, Message, Repair, State, Record, Backup, Completion, Staging string
	}
	run := func(t *testing.T) (cliResult, string, []detail) {
		t.Helper()
		res := runWith(migrationRoot(), "", with(planFlags, "--json")...)
		var e struct {
			OK    bool `json:"ok"`
			Error struct {
				Code    string   `json:"code"`
				Message string   `json:"message"`
				Details []detail `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(res.stdout), &e); err != nil || e.OK {
			t.Fatalf("not an error line: %q", res.stdout)
		}
		if strings.Count(res.stdout, "\n") != 1 {
			t.Fatalf("more than one line: %q", res.stdout)
		}
		return res, e.Error.Code, e.Error.Details
	}
	t.Run("no vault", func(t *testing.T) {
		dir, _ := filepath.EvalSymlinks(t.TempDir())
		t.Chdir(dir)
		res, code, details := run(t)
		if res.exit != exitEnvironment || code != "vault_not_initialized" || len(details) != 0 {
			t.Fatalf("exit %d code %s", res.exit, code)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("the refused command created %v", entries)
		}
		text := runWith(migrationRoot(), "", planFlags...)
		if text.exit != exitEnvironment || !strings.Contains(text.stderr, "vault is not initialized; run forgia init") {
			t.Fatalf("%+v", text)
		}
	})
	t.Run("managed", func(t *testing.T) {
		dir := migrationProject(t)
		testfixture.WriteProjectFile(t, dir, ".forgia/steering.toml", "schema = \"x\"\n")
		res, code, details := run(t)
		if res.exit != exitInvalid || code != "precondition_failed" || len(details) != 1 ||
			details[0].Rule != "migration_not_applicable" || details[0].State != "managed" || details[0].Backup != "" || details[0].Record != "" {
			t.Fatalf("exit %d code %s details %+v", res.exit, code, details)
		}
	})
	const staging = ".forgia-migration-0123456789abcdef"
	planDigest, sourceHead := strings.Repeat("1", 64), strings.Repeat("2", 64)
	// A valid record: every member of forgia.migration/v1.
	record := `{"schema":"forgia.migration/v1","tool":"0.9.2","plan_digest":"` + planDigest + `","source_head":"` + sourceHead +
		`","staging":"` + staging + `","recovered":[],"manual":[],"inventory":[]}` + "\n"
	// The completion that equals a record on all four values.
	completion := func(of string) string {
		return `{"schema":"forgia.migration-completion/v1","record_sha256":"` + sha(of) + `","plan_digest":"` + planDigest +
			`","source_head":"` + sourceHead + `","backup":"forgia"}` + "\n"
	}
	// The record of the independent review: another schema, and a completion
	// that holds only the schema and the digest of the record bytes.
	invalidRecord := `{"schema":"test-invalid-record"}` + "\n"
	states := map[string]struct {
		record string
		build  func(t *testing.T, dir string)
		want   detail
	}{
		"completed with the backup": {record, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, ".forgia/migration-complete.json", completion(record))
			testfixture.WriteProjectFile(t, dir, "forgia/constitution.md", "original\n")
		}, detail{State: "completed", Record: "valid", Backup: "present", Completion: "present", Staging: staging}},
		"completed without the backup": {record, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, ".forgia/migration-complete.json", completion(record))
		}, detail{State: "completed", Record: "valid", Backup: "absent", Completion: "present", Staging: staging}},
		"pending": {record, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, staging+"/.forgia/constitution.md", "original\n")
		}, detail{State: "pending", Record: "valid", Backup: "absent", Completion: "absent", Staging: staging}},
		"interrupted after the rename": {record, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, "forgia/constitution.md", "original\n")
		}, detail{State: "interrupted_after_rename", Record: "valid", Backup: "present", Completion: "absent", Staging: staging}},
		"original missing": {record, func(t *testing.T, dir string) {},
			detail{State: "migration_original_missing", Record: "valid", Backup: "absent", Completion: "absent", Staging: staging}},
		"completion with only the schema and the record digest": {record, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, ".forgia/migration-complete.json", `{"schema":"forgia.migration-completion/v1","record_sha256":"`+sha(record)+`"}`)
		}, detail{State: "migration_original_missing", Record: "valid", Backup: "absent", Completion: "invalid", Staging: staging}},
		"completion with another source head": {record, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, ".forgia/migration-complete.json", strings.Replace(completion(record), sourceHead, strings.Repeat("3", 64), 1))
			testfixture.WriteProjectFile(t, dir, "forgia/constitution.md", "original\n")
		}, detail{State: "interrupted_after_rename", Record: "valid", Backup: "present", Completion: "invalid", Staging: staging}},
		"a regular file at the path of the parked original": {record, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, staging+"/.forgia", "not a vault\n")
		}, detail{State: "migration_original_missing", Record: "valid", Backup: "absent", Completion: "absent", Staging: staging}},
		"invalid record with a completion bound to its bytes": {invalidRecord, func(t *testing.T, dir string) {
			testfixture.WriteProjectFile(t, dir, ".forgia/migration-complete.json", `{"schema":"forgia.migration-completion/v1","record_sha256":"`+sha(invalidRecord)+`"}`)
		}, detail{State: "record_invalid", Record: "invalid", Backup: "absent", Completion: "invalid"}},
		"invalid record, a full completion, the backup and a staging directory": {
			strings.Replace(record, `"inventory":[]`, `"inventory":null`, 1), func(t *testing.T, dir string) {
				testfixture.WriteProjectFile(t, dir, ".forgia/migration-complete.json", completion(strings.Replace(record, `"inventory":[]`, `"inventory":null`, 1)))
				testfixture.WriteProjectFile(t, dir, "forgia/constitution.md", "original\n")
				testfixture.WriteProjectFile(t, dir, staging+"/.forgia/constitution.md", "original\n")
			}, detail{State: "record_invalid", Record: "invalid", Backup: "present", Completion: "invalid"}},
	}
	for name, tc := range states {
		t.Run(name, func(t *testing.T) {
			dir := migrationProject(t)
			testfixture.WriteProjectFile(t, dir, ".forgia/steering.toml", "schema = \"x\"\n")
			testfixture.WriteProjectFile(t, dir, ".forgia/migration.json", tc.record)
			tc.build(t, dir)
			before := projectListing(t, dir)
			res, code, details := run(t)
			if res.exit != exitInvalid || code != "precondition_failed" || len(details) != 1 {
				t.Fatalf("exit %d code %s details %+v", res.exit, code, details)
			}
			d := details[0]
			if d.Rule != "migration_not_applicable" || d.State != tc.want.State || d.Record != tc.want.Record || d.Backup != tc.want.Backup ||
				d.Completion != tc.want.Completion || d.Staging != tc.want.Staging {
				t.Fatalf("details %+v, want %+v", d, tc.want)
			}
			if tc.want.State == "record_invalid" && !strings.Contains(d.Message, "record that is not valid") {
				t.Fatalf("the message does not say that the record is invalid: %s", d.Message)
			}
			text := runWith(migrationRoot(), "", planFlags...)
			if text.exit != exitInvalid || !strings.Contains(text.stderr, "[migration_not_applicable]") || !strings.Contains(text.stderr, "state: "+tc.want.State) ||
				!strings.Contains(text.stderr, "record: "+tc.want.Record) || !strings.Contains(text.stderr, "backup: "+tc.want.Backup) ||
				!strings.Contains(text.stderr, "completion: "+tc.want.Completion) {
				t.Fatalf("text: %+v", text)
			}
			if (tc.want.Staging == "") == strings.Contains(text.stderr, "staging: ") {
				t.Fatalf("staging in the text output: %+v", text)
			}
			if after := projectListing(t, dir); after != before {
				t.Fatal("the refused command changed the project")
			}
		})
	}
}

func sha(s string) string { return contract.BundleSHA256([]byte(s)) }

func TestMigrationPlanPrintsABlockedPlan(t *testing.T) {
	dir := migrationProject(t)
	testfixture.WriteProjectFile(t, dir, ".forgia/guardrails/deny.toml", "[write]\npatterns = [\".forgia/migration.json\"]\n")
	res := runWith(migrationRoot(), "", with(planFlags, "--json")...)
	var out struct {
		OK     bool `json:"ok"`
		Result struct {
			Enable    bool `json:"enable"`
			BlockedBy []struct {
				Rule, Path, Pattern string
			} `json:"blocked_by"`
		} `json:"result"`
	}
	// A plan that is not enabled is still a printed plan: exit 0, ok true.
	if err := json.Unmarshal([]byte(res.stdout), &out); err != nil || res.exit != 0 || !out.OK || out.Result.Enable {
		t.Fatalf("%v exit %d %q", err, res.exit, res.stdout)
	}
	if len(out.Result.BlockedBy) != 1 || out.Result.BlockedBy[0].Rule != "policy_denies_migration_write" || out.Result.BlockedBy[0].Path != ".forgia/migration.json" {
		t.Fatalf("blocked by %+v", out.Result.BlockedBy)
	}
	text := runWith(migrationRoot(), "", planFlags...)
	if text.exit != 0 || !strings.Contains(text.stdout, "enable:       false") || !strings.Contains(text.stdout, "[policy_denies_migration_write] .forgia/migration.json") {
		t.Fatalf("text: %+v", text)
	}
}

func TestMigrationCommandIsRegistered(t *testing.T) {
	found, _, err := rootCmd.Find([]string{"migration", "plan"})
	if err != nil || found == nil || found.Name() != "plan" || found.Parent().Name() != "migration" {
		t.Fatalf("forgia migration plan is not registered: %v", err)
	}
}
