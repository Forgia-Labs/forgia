package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

func steeringRoot() *cobra.Command {
	root := &cobra.Command{Use: "forgia", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newSteeringCmd())
	return root
}

// T13: JSON shape and exit code of every steering command.
func TestSteeringCLI(t *testing.T) {
	p := newCLIProject(t)
	fixture := testfixture.SteeringPackage(t, "0.1.0", "# Record pass or fail.\n")
	asset := filepath.Join(t.TempDir(), "test-steering-0.1.0.zip")
	if err := os.WriteFile(asset, fixture.Archive, 0o644); err != nil {
		t.Fatal(err)
	}
	const selected = testfixture.SteeringPackageID + "@0.1.0"
	const commonGuide = ".forgia/steering/" + testfixture.SteeringPackageID + "/0.1.0/guides/common.md"
	const commonRef = "steering:" + selected + "#common"
	run := func(args ...string) cliResult {
		return runWith(steeringRoot(), "", append([]string{"steering"}, args...)...)
	}
	// fails runs a command that must fail with --json and returns its error body.
	fails := func(exit int, code string, args ...string) map[string]any {
		t.Helper()
		res := run(append(args, "--json")...)
		m := p.json(res)
		body, _ := m["error"].(map[string]any)
		if res.exit != exit || m["ok"] != false || body["code"] != code {
			t.Fatalf("%v: exit %d, output %s; want exit %d code %s", args, res.exit, res.stdout, exit, code)
		}
		return body
	}
	rule := func(body map[string]any) string {
		d, _ := body["details"].([]any)
		if len(d) == 0 {
			return ""
		}
		return d[0].(map[string]any)["rule"].(string)
	}
	ok := func(args ...string) map[string]any {
		t.Helper()
		res := run(append(args, "--json")...)
		if res.exit != 0 {
			t.Fatalf("%v: exit %d: %s%s", args, res.exit, res.stdout, res.stderr)
		}
		return p.result(res)
	}
	keys := func(m map[string]any) string {
		ks := make([]string, 0, len(m))
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return strings.Join(ks, ",")
	}

	// No steering: the empty list, and nothing is created.
	empty := ok("resolve")
	if empty["pins_revision"] != "" || len(empty["packages"].([]any)) != 0 || len(empty["documents"].([]any)) != 0 || empty["schema"] != "forgia.steering-resolved/v1" {
		t.Fatalf("empty list: %v", empty)
	}
	if _, err := os.Stat(filepath.Join(p.dir, ".forgia", "steering")); !os.IsNotExist(err) {
		t.Fatal("resolve created .forgia/steering")
	}

	// Usage errors: exit 2.
	fails(2, "invalid_input", "install", asset)
	fails(2, "invalid_input", "install", filepath.Join(p.dir, "missing.zip"), "--sha256", fixture.ArchiveSHA256)
	fails(2, "invalid_input", "install", p.dir, "--sha256", fixture.ArchiveSHA256)
	fails(2, "invalid_input", "install")
	fails(2, "invalid_input", "activate", testfixture.SteeringPackageID)
	fails(2, "invalid_input", "activate", testfixture.SteeringPackageID+"@0.1")
	fails(2, "invalid_input", "activate", selected, "--scope", "build", "--all-scopes")
	fails(2, "invalid_input", "upgrade", testfixture.SteeringPackageID)
	fails(2, "invalid_input", "upgrade", selected, "--to", "0.1.1")
	fails(2, "invalid_input", "resolve", "--phase", "deploy")
	fails(2, "invalid_input", "resolve", "extra")

	// Refused packages: exit 1 with the rule.
	if r := rule(fails(1, "precondition_failed", "install", asset, "--sha256", strings.Repeat("0", 64))); r != "steering_archive_digest" {
		t.Fatalf("rule %s", r)
	}
	if r := rule(fails(1, "precondition_failed", "install", asset, "--sha256", "abc")); r != "steering_archive_digest" {
		t.Fatalf("rule %s", r)
	}
	p.write("not.zip", "not a zip")
	if r := rule(fails(1, "precondition_failed", "install", "not.zip", "--sha256", vault.Revision([]byte("not a zip")))); r != "zip_invalid" {
		t.Fatalf("rule %s", r)
	}
	if r := rule(fails(1, "precondition_failed", "activate", selected)); r != "steering_not_installed" {
		t.Fatalf("rule %s", r)
	}

	// Policy: exit 4, nothing written.
	deny := filepath.Join(p.dir, ".forgia", "guardrails", "deny.toml")
	policy, err := os.ReadFile(deny)
	if err != nil {
		t.Fatal(err)
	}
	p.write(".forgia/guardrails/deny.toml", "[read]\npatterns = []\n[write]\npatterns = [\"**/verification.md\"]\n")
	fails(4, "policy_denied", "install", asset, "--sha256", fixture.ArchiveSHA256)
	if _, err := os.Stat(filepath.Join(p.dir, ".forgia", "steering")); !os.IsNotExist(err) {
		t.Fatal("a denied install wrote")
	}
	p.write(".forgia/guardrails/deny.toml", string(policy))

	// Other content where a package file belongs: exit 3, and it stays.
	mine := commonGuide
	p.write(mine, "written by the user\n")
	fails(3, "conflict", "install", asset, "--sha256", fixture.ArchiveSHA256)
	if b, _ := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(mine))); string(b) != "written by the user\n" {
		t.Fatal("the user's file was overwritten")
	}
	if err := os.Remove(filepath.Join(p.dir, filepath.FromSlash(mine))); err != nil {
		t.Fatal(err)
	}

	// Install.
	in := ok("install", asset, "--sha256", fixture.ArchiveSHA256)
	if keys(in) != "archive_sha256,archive_size,files,id,installed,package_digest,version" || in["installed"] != true ||
		in["id"] != testfixture.SteeringPackageID || in["version"] != "0.1.0" || in["package_digest"] != fixture.PackageDigest ||
		in["archive_sha256"] != fixture.ArchiveSHA256 || in["files"].(json.Number).String() != "6" || in["archive_size"].(json.Number).String() != strconv.Itoa(len(fixture.Archive)) {
		t.Fatalf("install result: %v", in)
	}
	if again := ok("install", asset, "--sha256", fixture.ArchiveSHA256); again["installed"] != false {
		t.Fatalf("second install: %v", again)
	}
	if res := run("install", asset, "--sha256", fixture.ArchiveSHA256); res.exit != 0 || !strings.HasPrefix(res.stdout, "already installed "+selected) {
		t.Fatalf("text output: %q", res.stdout)
	}

	// Activate.
	fails(3, "conflict", "activate", selected, "--expected-revision", strings.Repeat("0", 64))
	if r := rule(fails(1, "precondition_failed", "activate", selected, "--scope", "thermal")); r != "steering_scope_unknown" {
		t.Fatalf("rule %s", r)
	}
	act := ok("activate", selected, "--scope", "build", "--scope", "bench")
	if keys(act) != "archive_sha256,changed,id,package_digest,pins_revision,scopes,version" || act["changed"] != true ||
		act["package_digest"] != fixture.PackageDigest || act["archive_sha256"] != fixture.ArchiveSHA256 {
		t.Fatalf("activate result: %v", act)
	}
	if sc := act["scopes"].([]any); len(sc) != 2 || sc[0] != "bench" || sc[1] != "build" {
		t.Fatalf("scopes: %v", sc)
	}
	if same := ok("activate", selected, "--scope", "bench", "--scope", "build"); same["changed"] != false || same["pins_revision"] != act["pins_revision"] {
		t.Fatalf("identical activate: %v", same)
	}
	body := fails(1, "precondition_failed", "activate", selected, "--all-scopes")
	if d := body["details"].([]any)[0].(map[string]any); d["rule"] != "steering_already_active" || d["repair"] != "forgia steering upgrade" {
		t.Fatalf("already active: %v", body)
	}

	// Resolve.
	list := ok("resolve")
	if keys(list) != "documents,filter,packages,pins_revision,schema" || list["pins_revision"] != act["pins_revision"] {
		t.Fatalf("resolved list: %v", keys(list))
	}
	docs := list["documents"].([]any)
	first := docs[0].(map[string]any)
	if keys(first) != "document,package,package_digest,path,phases,ref,scopes,sha256,size,title,version" ||
		first["ref"] != commonRef || first["path"] != commonGuide {
		t.Fatalf("first document: %v", first)
	}
	verify := ok("resolve", "--phase", "verify")
	if n := len(verify["documents"].([]any)); n == 0 || n >= len(docs) || verify["filter"].(map[string]any)["phase"] != "verify" {
		t.Fatalf("verify filter: %d of %d", n, len(docs))
	}
	if res := run("resolve"); res.exit != 0 || !strings.HasPrefix(res.stdout, "1 package(s), ") || !strings.Contains(res.stdout, commonRef) {
		t.Fatalf("text output: %q", res.stdout)
	}

	// Upgrade refusals (the successful upgrade runs in tests/fd014_steering_test.go).
	if r := rule(fails(1, "precondition_failed", "upgrade", testfixture.SteeringPackageID, "--to", "0.2.0")); r != "steering_not_installed" {
		t.Fatalf("rule %s", r)
	}
	if r := rule(fails(1, "precondition_failed", "upgrade", testfixture.SteeringPackageID, "--to", "0.1.0")); r != "steering_not_higher" {
		t.Fatalf("rule %s", r)
	}
	if r := rule(fails(1, "precondition_failed", "upgrade", "other", "--to", "0.2.0")); r != "steering_not_active" {
		t.Fatalf("rule %s", r)
	}

	// A changed guide fails the resolution closed: exit 1, no list.
	p.write(commonGuide, "edited\n")
	if r := rule(fails(1, "precondition_failed", "resolve")); r != "steering_modified" {
		t.Fatalf("rule %s", r)
	}
	if res := run("resolve", "--json"); res.exit != 1 || strings.Contains(res.stdout, `"documents"`) {
		t.Fatalf("a failed resolution printed a list: %s", res.stdout)
	}
}
