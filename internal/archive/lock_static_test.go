package archive

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const vaultPath = "github.com/forgia-labs/forgia/internal/vault"

var guarded = map[string]bool{"WithLock": true, "WithNamedLock": true, "HashFile": true, "OpenRead": true, "Remove": true}

// scanLockCalls reports every call of a guarded method on a *vault.Store or
// *vault.Tx outside lock.go. The receiver type is resolved with go/types;
// when it cannot be resolved the call is reported (conservative), except
// Remove, which is only reported on a resolved vault type.
func scanLockCalls(fset *token.FileSet, files map[string]*ast.File, imp types.Importer) ([]string, []string) {
	var list []*ast.File
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		list = append(list, files[n])
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	var typeErrs []string
	conf := types.Config{Importer: imp, Error: func(err error) { typeErrs = append(typeErrs, err.Error()) }}
	pkgName := "p"
	if len(list) > 0 {
		pkgName = list[0].Name.Name
	}
	_, _ = conf.Check(pkgName, fset, list, info)
	var out []string
	for _, n := range names {
		if filepath.Base(n) == "lock.go" {
			continue
		}
		ast.Inspect(files[n], func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !guarded[sel.Sel.Name] {
				return true
			}
			pos := fset.Position(sel.Pos())
			t := info.TypeOf(sel.X)
			resolved := t != nil && t != types.Typ[types.Invalid]
			isVault := false
			if resolved {
				ts := t.String()
				ts = strings.TrimPrefix(ts, "*")
				isVault = ts == vaultPath+".Store" || ts == vaultPath+".Tx"
			}
			switch {
			case isVault, !resolved && sel.Sel.Name != "Remove":
				out = append(out, fmt.Sprintf("%s:%d: %s", filepath.Base(pos.Filename), pos.Line, sel.Sel.Name))
			}
			return true
		})
	}
	return out, typeErrs
}

func parseDir(t *testing.T, dir string, testFiles bool) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") == !testFiles {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Join(dir, n)] = f
	}
	return fset, files
}

// Every call of the vault locking, hashing, opening and removing primitives
// goes through lock.go (decision 21).
func TestLockDisciplineStatic(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks the package from source")
	}
	fset, files := parseDir(t, ".", false)
	if len(files) < 10 {
		t.Fatalf("only %d source files parsed", len(files))
	}
	got, typeErrs := scanLockCalls(fset, files, importer.ForCompiler(fset, "source", nil))
	if len(typeErrs) != 0 {
		t.Fatalf("the package does not type-check for the static test: %v", typeErrs)
	}
	if len(got) != 0 {
		t.Errorf("calls outside lock.go:\n%s", strings.Join(got, "\n"))
	}
}

// stubImporter type-checks small stub sources for the self-check.
type stubImporter struct {
	fset *token.FileSet
	srcs map[string]string
	done map[string]*types.Package
}

func (s *stubImporter) Import(path string) (*types.Package, error) {
	if p, ok := s.done[path]; ok {
		return p, nil
	}
	src, ok := s.srcs[path]
	if !ok {
		return nil, fmt.Errorf("no stub for %s", path)
	}
	f, err := parser.ParseFile(s.fset, "stub.go", src, 0)
	if err != nil {
		return nil, err
	}
	p, err := (&types.Config{Importer: s}).Check(path, s.fset, []*ast.File{f}, nil)
	if err != nil {
		return nil, err
	}
	s.done[path] = p
	return p, nil
}

func TestLockStaticSelfCheck(t *testing.T) {
	stub := `package vault
type Store struct{}
type Tx struct{ *Store }
func (*Store) WithLock(f func())      {}
func (*Store) WithNamedLock(f func()) {}
func (*Store) HashFile()              {}
func (*Store) OpenRead()              {}
func (*Tx) Remove()                   {}
`
	src := map[string]string{
		"bad.go": `package p
import "github.com/forgia-labs/forgia/internal/vault"
func f(s *vault.Store, tx *vault.Tx) { s.WithLock(nil); s.WithNamedLock(nil); s.HashFile(); s.OpenRead(); tx.Remove() }
`,
		"fine.go": `package p
type root struct{}
func (root) Remove() {}
func g(r root) { r.Remove() }
`,
		"lock.go": `package p
import "github.com/forgia-labs/forgia/internal/vault"
func h(s *vault.Store) { s.WithLock(nil) }
`,
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for n, s := range src {
		f, err := parser.ParseFile(fset, n, s, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[n] = f
	}
	imp := &stubImporter{fset: fset, srcs: map[string]string{vaultPath: stub}, done: map[string]*types.Package{}}
	got, typeErrs := scanLockCalls(fset, files, imp)
	if len(typeErrs) != 0 {
		t.Fatalf("type errors in the self-check sources: %v", typeErrs)
	}
	if len(got) != 5 {
		t.Fatalf("self-check found %d violations, want 5: %v", len(got), got)
	}
	for _, g := range got {
		if !strings.HasPrefix(g, "bad.go") {
			t.Errorf("unexpected finding %s", g)
		}
	}
	// a call whose receiver cannot be resolved is reported (conservative), except Remove
	src2 := map[string]string{"u.go": "package p\nfunc f(x any) { x.(interface{ OpenRead() }).OpenRead(); y.Remove(); y.HashFile() }\n"}
	fset2 := token.NewFileSet()
	f2, _ := parser.ParseFile(fset2, "u.go", src2["u.go"], 0)
	got, _ = scanLockCalls(fset2, map[string]*ast.File{"u.go": f2}, imp)
	if len(got) < 1 {
		t.Errorf("unresolved calls not reported: %v", got)
	}
}

// The deletion grep of the Constraints: the only removal outside lock.go is
// Extract's cleanup (checked as the file list grows with A2).
func TestNoDeletionsOutsideAllowedFiles(t *testing.T) {
	_, files := parseDir(t, ".", false)
	needles := []string{"os.Remove", "RemoveAll", "RemoveEmptyDir", "RemoveTemps", "unlink", ".Remove("}
	// abort.go and prune.go hold the removals SDD-005B requires (own tmp/<txn>/
	// content, digest-verified active files and their empty directories);
	// TestTxnDeletionsAreTheListedUses restricts them to those primitives.
	allowed := map[string]bool{"lock.go": true, "extract.go": true, "abort.go": true, "prune.go": true}
	for name := range files {
		base := filepath.Base(name)
		if allowed[base] {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range needles {
			if strings.Contains(string(b), n) {
				t.Errorf("%s contains %q", base, n)
			}
		}
	}
}
