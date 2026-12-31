package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/testfixture"
)

// fd014JSON runs a steering command with --json and returns its result, or
// fails when the exit code is not want.
func fd014JSON(t *testing.T, dir string, want int, args ...string) map[string]any {
	t.Helper()
	out, code := runForgia(t, dir, append(args, "--json")...)
	if code != want {
		t.Fatalf("forgia %v: exit %d, want %d\n%s", args, code, want, out)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("forgia %v: not one JSON line: %q", args, out)
	}
	if want != 0 {
		return m["error"].(map[string]any)
	}
	return m["result"].(map[string]any)
}

// T14
func TestFD014SteeringEndToEnd(t *testing.T) {
	fixture := testfixture.SteeringPackage(t, "0.1.0", "# Record pass or fail.\n")
	asset := filepath.Join(t.TempDir(), "test-steering-0.1.0.zip")
	if err := os.WriteFile(asset, fixture.Archive, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	initVault(t, dir)

	in := fd014JSON(t, dir, 0, "steering", "install", asset, "--sha256", fixture.ArchiveSHA256)
	if in["id"] != testfixture.SteeringPackageID || in["version"] != "0.1.0" || in["package_digest"] != fixture.PackageDigest ||
		in["archive_sha256"] != fixture.ArchiveSHA256 || in["installed"] != true || in["files"].(json.Number).String() != "6" {
		t.Fatalf("install: %v", in)
	}
	// Installed but not active: nothing resolves yet.
	if list := fd014JSON(t, dir, 0, "steering", "resolve"); list["pins_revision"] != "" || len(list["documents"].([]any)) != 0 {
		t.Fatalf("resolve before activation: %v", list)
	}
	act := fd014JSON(t, dir, 0, "steering", "activate", testfixture.SteeringPackageID+"@0.1.0", "--all-scopes")
	if len(act["scopes"].([]any)) != 3 || act["package_digest"] != fixture.PackageDigest || act["archive_sha256"] != fixture.ArchiveSHA256 {
		t.Fatalf("activate: %v", act)
	}
	before := fd014JSON(t, dir, 0, "steering", "resolve")
	docs := before["documents"].([]any)
	if len(docs) != 4 || before["pins_revision"] != act["pins_revision"] {
		t.Fatalf("resolve: %d documents", len(docs))
	}
	out1, _ := runForgia(t, dir, "steering", "resolve", "--json")
	out2, _ := runForgia(t, dir, "steering", "resolve", "--json")
	if out1 != out2 {
		t.Fatal("two resolutions differ")
	}
	var guide map[string]any
	for _, d := range docs {
		if doc := d.(map[string]any); doc["document"] == testfixture.SteeringVerifyID {
			guide = doc
		}
		if d.(map[string]any)["package_digest"] != fixture.PackageDigest {
			t.Fatalf("document digest: %v", d)
		}
	}
	oldPath := ".forgia/steering/" + testfixture.SteeringPackageID + "/0.1.0/" + testfixture.SteeringVerifyPath
	if guide == nil || guide["path"] != oldPath {
		t.Fatalf("verification guide: %v", guide)
	}

	// A contract pins the verify-only guide of 0.1.0 before the upgrade.
	writeJSONFile(t, filepath.Join(dir, "fd.json"), map[string]any{
		"schema": "forgia.fd/v1", "id": "FD-001", "title": "Bench bring-up", "goal": "Bring the board up on the bench.",
		"scope":        map[string]any{"includes": []any{"bring-up"}, "excludes": []any{"everything else"}},
		"permissions":  map[string]any{"write": []any{"hardware/**"}, "forbidden": []any{"hardware/secret/**"}},
		"guidelines":   []any{map[string]any{"path": oldPath, "applies": "verify"}},
		"interfaces":   []any{map[string]any{"name": "bench.Report", "kind": "provides", "description": "The bring-up report."}},
		"planned_sdds": []any{map[string]any{"id": "SDD-001", "title": "Bring-up"}},
		"acceptance":   []any{map[string]any{"id": "AC-1", "text": "The board powers up.", "verification": "test"}},
	})
	created := fd014JSON(t, dir, 0, "contract", "create", "FD-001", "--contract", "fd.json", "--rationale", "Bench.", "--actor", "planner", "--actor-kind", "agent")
	pinned := created["contract"].(map[string]any)["guidelines"].([]any)[0].(map[string]any)
	if pinned["sha256"] != guide["sha256"] || pinned["path"] != oldPath {
		t.Fatalf("the contract pinned %v, the resolved list says %v", pinned, guide)
	}
	valid := fd014JSON(t, dir, 0, "contract", "validate", "FD-001")
	revision := valid["contract_revision"]
	if valid["stale"] != false || valid["valid"] != true {
		t.Fatalf("contract before the upgrade: %v", valid)
	}

	// Controlled upgrade: 0.1.1 changes only the verify-only guide.
	oldTree := treeDigestOf(t, filepath.Join(dir, ".forgia", "steering", testfixture.SteeringPackageID, "0.1.0"))
	oldReceipt, err := os.ReadFile(filepath.Join(dir, ".forgia", "steering", testfixture.SteeringPackageID, "0.1.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	nextFixture := testfixture.SteeringPackage(t, "0.1.1", "# Record pass, fail or unrun.\n")
	next := filepath.Join(t.TempDir(), "test-steering-0.1.1.zip")
	if err := os.WriteFile(next, nextFixture.Archive, 0o644); err != nil {
		t.Fatal(err)
	}
	nextSHA := nextFixture.ArchiveSHA256
	in2 := fd014JSON(t, dir, 0, "steering", "install", next, "--sha256", nextSHA)
	if in2["version"] != "0.1.1" || in2["package_digest"] != nextFixture.PackageDigest || in2["installed"] != true {
		t.Fatalf("install 0.1.1: %v", in2)
	}
	// Installing changes neither the active set nor the resolved list.
	if out, _ := runForgia(t, dir, "steering", "resolve", "--json"); out != out1 {
		t.Fatal("install changed the resolved list")
	}
	fd014JSON(t, dir, 3, "steering", "upgrade", testfixture.SteeringPackageID, "--to", "0.1.1", "--expected-revision", strings.Repeat("0", 64))
	up := fd014JSON(t, dir, 0, "steering", "upgrade", testfixture.SteeringPackageID, "--to", "0.1.1", "--expected-revision", act["pins_revision"].(string))
	if up["from_version"] != "0.1.0" || up["version"] != "0.1.1" || up["changed"] != true || len(up["scopes"].([]any)) != 3 ||
		up["package_digest"] != in2["package_digest"] || up["archive_sha256"] != nextSHA {
		t.Fatalf("upgrade: %v", up)
	}

	after := fd014JSON(t, dir, 0, "steering", "resolve")
	docs2 := after["documents"].([]any)
	if len(docs2) != 4 || after["pins_revision"] != up["pins_revision"] {
		t.Fatalf("resolve after the upgrade: %d documents", len(docs2))
	}
	differing := 0
	for i := range docs2 {
		a, b := docs[i].(map[string]any), docs2[i].(map[string]any)
		if a["document"] != b["document"] || b["version"] != "0.1.1" || b["package_digest"] != in2["package_digest"] ||
			b["path"] != strings.Replace(a["path"].(string), "/0.1.0/", "/0.1.1/", 1) {
			t.Fatalf("document %d: %v -> %v", i, a, b)
		}
		if a["sha256"] != b["sha256"] {
			differing++
			if b["document"] != testfixture.SteeringVerifyID {
				t.Fatalf("another guide changed: %v", b["document"])
			}
		}
	}
	if differing != 1 {
		t.Fatalf("%d guides changed", differing)
	}

	// Both versions stay installed; 0.1.0 is byte-identical.
	if got := treeDigestOf(t, filepath.Join(dir, ".forgia", "steering", testfixture.SteeringPackageID, "0.1.0")); got != oldTree {
		t.Fatal("the upgrade changed a file of 0.1.0")
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".forgia", "steering", testfixture.SteeringPackageID, "0.1.0.json")); err != nil || !bytes.Equal(b, oldReceipt) {
		t.Fatalf("the receipt of 0.1.0 changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".forgia", "steering", testfixture.SteeringPackageID, "0.1.1", "steering.json")); err != nil {
		t.Fatal(err)
	}
	// The contract created before the upgrade is unchanged and not stale.
	valid = fd014JSON(t, dir, 0, "contract", "validate", "FD-001")
	if valid["stale"] != false || valid["valid"] != true || valid["contract_revision"] != revision {
		t.Fatalf("contract after the upgrade: %v", valid)
	}

	// A changed installed guide fails the resolution closed.
	if err := os.WriteFile(filepath.Join(dir, ".forgia", "steering", testfixture.SteeringPackageID, "0.1.1", filepath.FromSlash(testfixture.SteeringVerifyPath)), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e := fd014JSON(t, dir, 1, "steering", "resolve"); e["code"] != "precondition_failed" || e["details"].([]any)[0].(map[string]any)["rule"] != "steering_modified" {
		t.Fatalf("resolve after an edit: %v", e)
	}
}

var fd014LogLine = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} `)

// T15: a vault without steering reads as before, and a read creates nothing.
func TestFD014NoSteeringUnchanged(t *testing.T) {
	for _, paired := range []bool{false, true} {
		dir := fixtureCopy(t, paired)
		before := treeDigestOf(t, dir)
		// status logs warnings with a timestamp on stderr; compare the rest
		status := func() (string, int) {
			out, code := runForgia(t, dir, "status")
			return dropLines(out, func(l string) bool { return fd014LogLine.MatchString(l) }), code
		}
		status1, code1 := status()
		list := fd014JSON(t, dir, 0, "steering", "resolve")
		if list["schema"] != "forgia.steering-resolved/v1" || list["pins_revision"] != "" ||
			len(list["packages"].([]any)) != 0 || len(list["documents"].([]any)) != 0 {
			t.Fatalf("paired=%v: %v", paired, list)
		}
		status2, code2 := status()
		if status1 != status2 || code1 != code2 {
			t.Fatalf("paired=%v: status changed\n--- before (exit %d)\n%s--- after (exit %d)\n%s", paired, code1, status1, code2, status2)
		}
		if got := treeDigestOf(t, dir); got != before {
			t.Fatalf("paired=%v: a read changed the vault", paired)
		}
	}
}
