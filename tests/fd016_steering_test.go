package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/testfixture"
)

func writeFD016File(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFD016File(t *testing.T, root, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFD016SteeringRestoreAndUpgrade(t *testing.T) {
	fixture := testfixture.SteeringPackage(t, "0.1.0", "# Record pass or fail.\n")

	origin := t.TempDir()
	if out, code := runForgia(t, origin, "init", "--steering", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering"); code != 0 {
		t.Fatalf("managed init: exit %d: %s", code, out)
	}
	writeFD016File(t, origin, "vendor/steering/test-steering-0.1.0.zip", fixture.Archive)
	add := fd014JSON(t, origin, 0, "steering", "add", testfixture.SteeringPackageID+"@0.1.0", "--scope", "bench",
		"--source", "project", "--asset", "test-steering-0.1.0.zip", "--sha256", fixture.ArchiveSHA256, "--package-digest", fixture.PackageDigest)
	if add["changed"] != true {
		t.Fatalf("add did not set a selection: %v", add)
	}
	manifest := readFD016File(t, origin, steering.ProjectManifestPath)
	want := fd014JSON(t, origin, 0, "steering", "resolve")

	reopened := t.TempDir()
	initVault(t, reopened)
	writeFD016File(t, reopened, steering.ProjectManifestPath, manifest)
	writeFD016File(t, reopened, "vendor/steering/test-steering-0.1.0.zip", fixture.Archive)
	restore := fd014JSON(t, reopened, 0, "steering", "restore")
	pkgs := restore["packages"].([]any)
	if len(pkgs) != 1 || pkgs[0].(map[string]any)["from"] != "local" {
		t.Fatalf("restore did not read the pinned local copy: %v", restore)
	}
	if got := fd014JSON(t, reopened, 0, "steering", "resolve"); !reflect.DeepEqual(got, want) ||
		!bytes.Equal(manifest, readFD016File(t, reopened, steering.ProjectManifestPath)) {
		t.Fatalf("reopened project differs: %v", got)
	}
	oldPath := ".forgia/steering/" + testfixture.SteeringPackageID + "/0.1.0"
	oldTree := treeDigestOf(t, filepath.Join(reopened, oldPath))
	next := testfixture.SteeringPackage(t, "0.1.1", "# Record pass, fail or unrun.\n")
	writeFD016File(t, reopened, "vendor/steering/test-steering-0.1.1.zip", next.Archive)
	upgrade := []string{"steering", "upgrade", testfixture.SteeringPackageID, "--to", "0.1.1",
		"--source", "project", "--asset", "test-steering-0.1.1.zip", "--sha256", next.ArchiveSHA256, "--package-digest", next.PackageDigest}

	change := fd014JSON(t, reopened, 0, upgrade...)
	if change["changed"] != true || change["from_version"] != "0.1.0" {
		t.Fatalf("managed upgrade: %v", change)
	}
	got := fd014JSON(t, reopened, 0, "steering", "resolve")
	if got["packages"].([]any)[0].(map[string]any)["version"] != "0.1.1" ||
		oldTree != treeDigestOf(t, filepath.Join(reopened, oldPath)) {
		t.Fatal("upgrade did not keep the old package bytes alongside the active version")
	}
	if replay := fd014JSON(t, reopened, 0, upgrade...); replay["changed"] != false {
		t.Fatalf("repeat upgrade wrote a second change: %v", replay)
	}
	old := fd014JSON(t, reopened, 0, "steering", "restore", testfixture.SteeringPackageID+"@0.1.0")
	if rows := old["packages"].([]any); len(rows) != 1 || rows[0].(map[string]any)["from"] != "installed" {
		t.Fatalf("retained version did not resolve: %v", old)
	}
}
