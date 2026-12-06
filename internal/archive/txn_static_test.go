package archive

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// txnFiles are the non-test files owned by SDD-005B.
var txnFiles = []string{"journal.go", "plan.go", "pack.go", "build.go", "publish.go", "commit.go", "prune.go", "repack.go",
	"recover.go", "abort.go", "txnerrors.go", "view_txn.go"}

// stripTime removes the time truncations (time.Time.Truncate is not a file
// truncation) before the deletion needles are looked up.
func stripTime(src string) string { return strings.ReplaceAll(src, "Truncate(time.", "") }

// The deletion grep of the Constraints: in the files of this SDD every
// removal is one of the listed uses (the own tmp/<txn>/ content, a
// digest-verified active file of a prune with its empty directories, Forgia's
// own temporaries) and lives in abort.go or prune.go. The call sites are
// counted and pinned.
func TestTxnDeletionsAreTheListedUses(t *testing.T) {
	needles := []string{"os.Remove", "RemoveAll", "unlink", "Unlink", "Rmdir", "Truncate", "Delete(", "RemoveEmptyDir", "RemoveTemps", "txRemove(", ".Remove("}
	allowedIn := map[string][]string{
		"abort.go": {"RemoveTemps", "RemoveEmptyDir", "txRemove("},
		"prune.go": {"RemoveEmptyDir", "txRemove("},
	}
	for _, name := range txnFiles {
		b, err := os.ReadFile(name)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		src := stripTime(string(b))
		for _, n := range needles {
			if !strings.Contains(src, n) {
				continue
			}
			ok := false
			for _, a := range allowedIn[name] {
				if a == n {
					ok = true
				}
			}
			if !ok {
				t.Errorf("%s contains the deletion %q outside the listed uses", name, n)
			}
		}
	}
	// the pinned call sites
	pinned := map[string]map[string]int{
		"abort.go": {"RemoveTemps": 2, "RemoveEmptyDir": 1, "txRemove(": 1},
		"prune.go": {"RemoveEmptyDir": 1, "txRemove(": 1},
	}
	for name, sites := range pinned {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for needle, want := range sites {
			if got := strings.Count(string(b), needle); got != want {
				t.Errorf("%s has %d %q sites, pinned %d", name, got, needle, want)
			}
		}
	}
	// every non-test file of the package: the txRemove( call sites (not its
	// definition) are exactly abort.go and prune.go
	all, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var sites []string
	for _, f := range all {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := strings.ReplaceAll(string(b), "func txRemove(", "")
		if strings.Contains(src, "txRemove(") {
			sites = append(sites, f)
		}
	}
	sort.Strings(sites)
	if strings.Join(sites, ",") != "abort.go,prune.go" {
		t.Errorf("txRemove call sites: %v", sites)
	}
	if _, err := os.Stat(filepath.Join("..", "..", "go.mod")); err != nil {
		t.Fatal(err)
	}
}
