package e2e

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/testfixture"
)

func TestSteeringVaultGitClone(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is required to exercise a clean clone")
	}
	// An inherited Git environment can also reach the optional Beads init.
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "GIT_") {
			continue
		}
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	git := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), gitPath, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	const asset = "vendor/steering/test-steering-0.1.0.zip"
	const example = ".forgia/steering/" + testfixture.SteeringPackageID + "/0.1.0/examples/run/logs/result.md"
	const lock = ".forgia/.authoring.lock"
	old := testfixture.SteeringPackage(t, "0.1.0", "# Record pass or fail.\n")
	newer := testfixture.SteeringPackage(t, "0.1.1", "# Record pass, fail or unrun.\n")

	for _, bootstrap := range []string{"CLI", "MCP"} {
		t.Run(bootstrap, func(t *testing.T) {
			origin := t.TempDir()
			git(t, origin, "init", "-q")
			if bootstrap == "CLI" {
				if out, code := runForgia(t, origin, "init", "--steering", "--steering-release", "0.9.2", "--steering-local-directory", "vendor/steering"); code != 0 {
					t.Fatalf("managed init: exit %d: %s", code, out)
				}
			} else {
				env, marker := sentinelEnv(t)
				c := startAuthoring(t, env, t.TempDir(), "--project-root", origin, "--authoring")
				c.rpc("initialize", nil)
				c.mustTool("forgia_vault_init", map[string]any{"project_name": "Clone", "document_language": "en"})
				c.close()
				assertNoSentinelCalls(t, marker)
				fd014JSON(t, origin, 0, "steering", "init", "--release", "0.9.2", "--local-directory", "vendor/steering")
			}
			writeFD016File(t, origin, asset, old.Archive)
			fd014JSON(t, origin, 0, "steering", "add", testfixture.SteeringPackageID+"@0.1.0", "--scope", "bench",
				"--source", "project", "--asset", filepath.Base(asset), "--sha256", old.ArchiveSHA256, "--package-digest", old.PackageDigest)
			want := readFD016File(t, origin, example)
			git(t, origin, "add", "--", ".forgia", "vendor")
			git(t, origin, "-c", "user.name=Forgia Test", "-c", "user.email=forgia-test@example.invalid",
				"-c", "commit.gpgsign=false", "commit", "-qm", "Test vault snapshot")
			clone := filepath.Join(t.TempDir(), "clone")
			git(t, origin, "clone", "--quiet", "--no-hardlinks", origin, clone)
			if _, err := os.Stat(filepath.Join(clone, lock)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("local runtime lock was carried into the clone: %v", err)
			}
			if got := readFD016File(t, clone, example); !bytes.Equal(got, want) {
				t.Fatal("the cloned package example differs from the original")
			}
			restored := fd014JSON(t, clone, 0, "steering", "restore")
			if packages := restored["packages"].([]any); len(packages) != 1 || packages[0].(map[string]any)["from"] != "installed" {
				t.Fatalf("restore did not accept the copied package: %v", restored)
			}
			wantResolved := fd014JSON(t, origin, 0, "steering", "resolve")
			gotResolved := fd014JSON(t, clone, 0, "steering", "resolve")
			if !reflect.DeepEqual(gotResolved, wantResolved) {
				t.Fatalf("resolved steering differs after cloning:\n got %v\nwant %v", gotResolved, wantResolved)
			}
			const nextAsset = "test-steering-0.1.1.zip"
			writeFD016File(t, clone, "vendor/steering/"+nextAsset, newer.Archive)
			result := fd014JSON(t, clone, 0, "steering", "upgrade", testfixture.SteeringPackageID, "--to", "0.1.1",
				"--source", "project", "--asset", nextAsset, "--sha256", newer.ArchiveSHA256, "--package-digest", newer.PackageDigest)
			if result["changed"] != true {
				t.Fatalf("upgrade failed to write the cloned vault selection: %v", result)
			}
			fi, err := os.Stat(filepath.Join(clone, lock))
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("the clone did not create an owner-only runtime lock: %v, %v", fi, err)
			}
		})
	}
}
