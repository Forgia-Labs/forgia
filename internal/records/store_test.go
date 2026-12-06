package records

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/vault"
)

// testStore opens a store on a fresh initialized vault in a temp directory.
func testStore(t testing.TB) (*vault.Store, string) {
	t.Helper()
	root := t.TempDir()
	s, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	res, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	if err != nil || !res.Created {
		t.Fatalf("init vault: %+v %v", res, err)
	}
	return s, s.RootPath()
}

func writeFile(t testing.TB, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t testing.TB, root, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fileExists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// setReadDeny replaces the deny policy: paths matching patterns cannot be read.
func setReadDeny(t testing.TB, root string, patterns ...string) {
	t.Helper()
	var q []string
	for _, p := range patterns {
		q = append(q, `"`+p+`"`)
	}
	writeFile(t, root, ".forgia/guardrails/deny.toml", "[read]\npatterns = ["+strings.Join(q, ", ")+"]\n")
}
