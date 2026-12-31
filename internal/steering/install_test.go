package steering

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

const fxDir = ".forgia/steering/pcb-example/1.0.0"

// T3: the tree equals the package and the receipt is deterministic.
func TestInstallWritesReceiptLast(t *testing.T) {
	s, root := newVault(t)
	fx := fixture(t, "1.0.0")
	zipBytes, digest := fx.zip(t)
	rec, installed, err := Install(bg, s, fx.pkg(t))
	if err != nil || !installed {
		t.Fatalf("install: %v %v", installed, err)
	}
	if rec.PackageDigest != fixtureDigest || rec.ArchiveSHA256 != digest || rec.ArchiveSize != int64(len(zipBytes)) {
		t.Fatalf("receipt %+v", rec)
	}
	for _, e := range fx.entries(t) {
		if got := read(t, root, fxDir+"/"+e.name); string(got) != string(e.data) {
			t.Errorf("%s differs from the package", e.name)
		}
	}
	want := `{"archive_sha256":"` + digest + `","archive_size":` + strconv.Itoa(len(zipBytes)) + `,"id":"pcb-example","package_digest":"` +
		fixtureDigest + `","schema":"forgia.steering-receipt/v1","version":"1.0.0"}` + "\n"
	if got := string(read(t, root, fxDir+".json")); got != want {
		t.Fatalf("receipt bytes\n got %s\nwant %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(PinsPath))); !os.IsNotExist(err) {
		t.Fatal("install changed the active set")
	}

	// The same package again: nothing is written.
	before := tree(t, root, ".")
	rec2, installed, err := Install(bg, s, fx.pkg(t))
	if err != nil || installed || rec2 != rec || tree(t, root, ".") != before {
		t.Fatalf("second install: %v %v", installed, err)
	}
	// The same content in another ZIP: still installed, the receipt keeps the
	// archive digest of the first install.
	es := fx.entries(t)
	es[1], es[2] = es[2], es[1]
	other := zipOf(t, "", es...)
	pkg, err := ReadPackage(other, sum(other))
	if err != nil || pkg.ArchiveSHA256 == digest {
		t.Fatal(err)
	}
	rec3, installed, err := Install(bg, s, pkg)
	if err != nil || installed || rec3 != rec || tree(t, root, ".") != before {
		t.Fatalf("install from another ZIP: %+v %v %v", rec3, installed, err)
	}
}

// T4: an install interrupted at any fault point leaves no receipt (or, after
// the receipt was linked, a complete version), and the same install run again
// completes it.
func TestInstallInterruptedThenCompleted(t *testing.T) {
	fx := fixture(t, "1.0.0")
	clean, cleanRoot := newVault(t)
	install(t, clean, fx)
	want := tree(t, cleanRoot, ".forgia/steering")

	seen := map[string]int{}
	// Every fault position runs twice: from an empty vault, and from one where
	// the user already wrote a file inside the target directory, which must
	// survive. The loop ends at the first position no run reaches.
	for i := 2; ; i++ {
		n, notes := i/2, i%2 == 1
		s, root := newVault(t)
		if notes {
			write(t, root, fxDir+"/NOTES.txt", []byte("mine\n"))
		}
		faulty, hit := failAt(s, n, "")
		_, _, err := Install(bg, faulty, fx.pkg(t))
		if hit() == "" {
			if err != nil {
				t.Fatalf("run without a fault: %v", err)
			}
			if !notes {
				break // the empty vault reaches the most fault points
			}
			continue
		}
		seen[hit()]++
		if err == nil {
			t.Fatalf("fault %d (%s) was swallowed", n, hit())
		}
		in, lerr := loadVersion(bg, s, "pcb-example", "1.0.0")
		if lerr != nil {
			t.Fatalf("fault %d (%s): %v", n, hit(), lerr)
		}
		before := tree(t, root, ".")
		rec, installed, err := Install(bg, s, fx.pkg(t))
		if err != nil {
			t.Fatalf("retry after fault %d (%s): %v", n, hit(), err)
		}
		if in != nil {
			// The fault came after the receipt was linked: the version is
			// complete and valid, and the retry writes nothing.
			if issues, err := verifyTree(bg, s, in); err != nil || len(issues) > 0 {
				t.Fatalf("fault %d (%s): complete version does not verify: %v %v", n, hit(), issues, err)
			}
			if installed || tree(t, root, ".") != before {
				t.Fatalf("fault %d (%s): the retry of a complete version wrote", n, hit())
			}
			continue
		}
		if !installed || rec.PackageDigest != fixtureDigest {
			t.Fatalf("retry after fault %d (%s): %+v %v", n, hit(), rec, installed)
		}
		if notes && string(read(t, root, fxDir+"/NOTES.txt")) != "mine\n" {
			t.Fatalf("fault %d: the user's file was touched", n)
		}
		got := strings.ReplaceAll(tree(t, root, ".forgia/steering"), "\n"+fxDir+"/NOTES.txt "+sum([]byte("mine\n")), "")
		if got != want {
			t.Fatalf("after fault %d (%s) and retry the tree differs from a clean install (temp file left?)\n%s\n--- want\n%s", n, hit(), got, want)
		}
	}
	for _, p := range []string{"mkdir.after_component", "create.after_link", "create_stream.after_temp_write", "create_stream.after_publish"} {
		if seen[p] == 0 {
			t.Errorf("fault point %s was never reached", p)
		}
	}
}

// T5: install never overwrites and never merges.
func TestInstallNeverOverwrites(t *testing.T) {
	fx := fixture(t, "1.0.0")
	refused := func(t *testing.T, s *vault.Store, root string, sp spec) error {
		t.Helper()
		before := tree(t, root, ".")
		_, _, err := Install(bg, s, sp.pkg(t))
		if err == nil {
			t.Fatal("installed")
		}
		if tree(t, root, ".") != before {
			t.Fatal("a refused install changed the vault")
		}
		return err
	}
	t.Run("other content at a target path", func(t *testing.T) {
		s, root := newVault(t)
		write(t, root, fxDir+"/guides/firmware/pin-map.md", []byte("written by the user\n"))
		wantCode(t, refused(t, s, root, fx), vault.CodeConflict, "steering_target_exists")
	})
	t.Run("a directory at a target path", func(t *testing.T) {
		s, root := newVault(t)
		write(t, root, fxDir+"/guides/firmware/pin-map.md/x", []byte("x"))
		wantCode(t, refused(t, s, root, fx), vault.CodeConflict, "steering_target_exists")
	})
	t.Run("a file where a directory belongs", func(t *testing.T) {
		s, root := newVault(t)
		write(t, root, fxDir+"/guides", []byte("a file\n"))
		if err := refused(t, s, root, fx); vault.CodeOf(err) == vault.CodePreconditionFailed {
			t.Fatalf("unexpected code: %v", err)
		}
	})
	t.Run("other manifest at the target", func(t *testing.T) {
		s, root := newVault(t)
		write(t, root, fxDir+"/steering.json", []byte("{}\n"))
		wantCode(t, refused(t, s, root, fx), vault.CodeConflict, "steering_target_exists")
	})
	t.Run("same version with other content", func(t *testing.T) {
		s, root := newVault(t)
		install(t, s, fx)
		other := fixture(t, "1.0.0")
		other.docs[docPinMap].body += "changed\n"
		wantCode(t, refused(t, s, root, other), vault.CodeConflict, "steering_version_conflict")
	})
	t.Run("installed version that was edited", func(t *testing.T) {
		s, root := newVault(t)
		install(t, s, fx)
		write(t, root, fxDir+"/guides/firmware/pin-map.md", []byte("edited\n"))
		wantRule(t, refused(t, s, root, fx), "steering_modified")
	})
	t.Run("matching partial files are kept", func(t *testing.T) {
		s, root := newVault(t)
		es := fx.entries(t)
		write(t, root, fxDir+"/"+es[2].name, es[2].data)
		if _, installed, err := Install(bg, s, fx.pkg(t)); err != nil || !installed {
			t.Fatalf("%v %v", installed, err)
		}
	})
}

// T6: a path the project policy denies refuses the install before any write.
func TestInstallPolicyDeniedBeforeWrite(t *testing.T) {
	for _, section := range []string{"read", "write"} {
		t.Run(section, func(t *testing.T) {
			s, root := newVault(t)
			other := map[string]string{"read": "write", "write": "read"}[section]
			write(t, root, ".forgia/guardrails/deny.toml", []byte("["+section+"]\npatterns = [\"**/pin-map.md\"]\n["+other+"]\npatterns = []\n"))
			before := tree(t, root, ".")
			_, _, err := Install(bg, s, fixture(t, "1.0.0").pkg(t))
			wantCode(t, err, vault.CodePolicyDenied, "steering_policy_denied")
			if tree(t, root, ".") != before {
				t.Fatal("a denied install changed the vault")
			}
		})
	}
}
