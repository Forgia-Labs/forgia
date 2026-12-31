package migration

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Test support of FD-017 SDD-002. Every vault is generated in a fresh
// temporary directory of the test.

// newScaffold returns a project that holds the vault of a 0.9.1 scaffold.
func newScaffold(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testfixture.Scaffold091(t, root)
	return root
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	testfixture.WriteProjectFile(t, root, rel, content)
}

func remove(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

func digestOf(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return vault.Revision(data)
}

var defaultSteering = steering.ProjectInitOptions{Release: "0.9.2", SourceName: "project",
	Source: steering.ProjectSource{Kind: "local-directory", Path: "vendor/steering"}}

// reads records what a plan read through the store.
type reads struct {
	mu     sync.Mutex
	events []string
}

func (r *reads) record(op, rel string) {
	r.mu.Lock()
	r.events = append(r.events, op+" "+rel)
	r.mu.Unlock()
}

func (r *reads) touched(prefix string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		_, rel, _ := strings.Cut(e, " ")
		if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
			out = append(out, e)
		}
	}
	return out
}

// content returns the recorded operations that read the bytes of rel.
func (r *reads) content(rel string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		if e == "read "+rel || e == "hash "+rel {
			out = append(out, e)
		}
	}
	return out
}

func buildWith(t *testing.T, root string, opts Options) (*Plan, error) {
	t.Helper()
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if opts.Template == nil {
		opts.Template = forgia.VaultTemplateFS()
	}
	if opts.Tool == "" {
		opts.Tool = "0.9.2-test"
	}
	if opts.Steering == (steering.ProjectInitOptions{}) {
		opts.Steering = defaultSteering
	}
	if opts.Kit.Schemas == nil {
		opts.Kit = testfixture.MigrationKit(t, store)
	}
	return BuildPlan(context.Background(), store, opts)
}

// mustPlan computes the plan of the project and checks what holds for every
// plan: the accounting of the head and that nothing manual is recovered.
func mustPlan(t *testing.T, root string) *Plan {
	t.Helper()
	p, err := buildWith(t, root, Options{})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	checkPlan(t, root, p)
	return p
}

// checkPlan verifies the invariants of a plan against the vault on disk:
//
//   - nothing on the manual list is under recover or carry;
//   - every regular file of the head has exactly one disposition: carried,
//     recovered, manual, not imported, or identical to the scaffold file of
//     the same path;
//   - every carried and recovered digest equals the file.
func checkPlan(t *testing.T, root string, p *Plan) {
	t.Helper()
	if p.SourceHead == "" {
		return // the policy is unusable: nothing was read
	}
	manual := func(path string) bool {
		for _, m := range p.Manual {
			if m.Path != "" && (path == m.Path || strings.HasPrefix(path, m.Path+"/")) && m.Reason != ReasonNotImported {
				return true
			}
		}
		return false
	}
	where := map[string][]string{}
	for _, c := range p.Carry {
		where[c.Path] = append(where[c.Path], "carry")
		if got := digestOf(t, root, c.Path); got != c.SHA256 {
			t.Errorf("carry %s: digest %s, file %s", c.Path, c.SHA256, got)
		}
	}
	for _, r := range p.Recover {
		for _, f := range r.Files {
			where[f.Path] = append(where[f.Path], "recover")
			if got := digestOf(t, root, f.Path); got != f.SHA256 {
				t.Errorf("recover %s: digest %s, file %s", f.Path, f.SHA256, got)
			}
			if manual(f.Path) {
				t.Errorf("%s is recovered and on the manual list", f.Path)
			}
		}
	}
	for _, c := range p.NotImported {
		for _, path := range c.Paths {
			where[path] = append(where[path], "not_imported:"+c.Category)
		}
	}
	tmpl := forgia.VaultTemplateFS()
	vaultDir := filepath.Join(root, ".forgia")
	err := filepath.WalkDir(vaultDir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, full)
		rel = filepath.ToSlash(rel)
		if outsideHead[rel] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		n := len(where[rel])
		if manual(rel) {
			n++
		}
		if n == 0 && d.Type().IsRegular() {
			// Identical to the scaffold file of the same path?
			if want, err := fs.ReadFile(tmpl, strings.TrimPrefix(rel, ".forgia/")); err == nil {
				if got, err := os.ReadFile(full); err == nil && string(got) == string(want) && !strings.HasPrefix(rel, ".forgia/dev-guide/") {
					n++
				}
			}
		}
		if n != 1 {
			t.Errorf("%s has %d dispositions %v (manual %v)", rel, n, where[rel], manual(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Enable != (len(p.BlockedBy) == 0) {
		t.Errorf("enable %v with %d blocking rule(s)", p.Enable, len(p.BlockedBy))
	}
}

func manualAt(p *Plan, path string) *ManualItem {
	for i := range p.Manual {
		if p.Manual[i].Path == path {
			return &p.Manual[i]
		}
	}
	return nil
}

// wantManual requires a manual entry at path with the reason, and returns it.
func wantManual(t *testing.T, p *Plan, path, reason string) *ManualItem {
	t.Helper()
	m := manualAt(p, path)
	if m == nil {
		t.Fatalf("no manual entry for %s; manual list: %s", path, manualList(p))
	}
	if m.Reason != reason {
		t.Fatalf("%s: reason %s (%s), want %s", path, m.Reason, m.Detail, reason)
	}
	if m.BackupPath != "forgia"+strings.TrimPrefix(path, ".forgia") {
		t.Fatalf("%s: backup path %s", path, m.BackupPath)
	}
	if m.Kind == "" || m.Form == "" {
		t.Fatalf("%s: kind %q form %q", path, m.Kind, m.Form)
	}
	return m
}

func manualList(p *Plan) string {
	var out []string
	for _, m := range p.Manual {
		out = append(out, fmt.Sprintf("%s [%s] %s", m.sortKey(), m.Reason, m.Detail))
	}
	return "\n  " + strings.Join(out, "\n  ")
}

func recoveredItem(p *Plan, kind, id string) *Recovered {
	for i := range p.Recover {
		if p.Recover[i].Kind == kind && p.Recover[i].ID == id {
			return &p.Recover[i]
		}
	}
	return nil
}

// recoveredFile reports the recover entry that lists path.
func recoveredFile(p *Plan, path string) *Recovered {
	for i := range p.Recover {
		for _, f := range p.Recover[i].Files {
			if f.Path == path {
				return &p.Recover[i]
			}
		}
	}
	return nil
}

func wantRecovered(t *testing.T, p *Plan, kind string, paths ...string) *Recovered {
	t.Helper()
	var r *Recovered
	for _, path := range paths {
		r = recoveredFile(p, path)
		if r == nil || r.Kind != kind {
			t.Fatalf("%s is not recovered as %s; manual list: %s", path, kind, manualList(p))
		}
	}
	return r
}

func wantNotRecovered(t *testing.T, p *Plan, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if r := recoveredFile(p, path); r != nil {
			t.Fatalf("%s is recovered (%s %s)", path, r.Kind, r.ID)
		}
	}
}

func blocks(p *Plan, rule string) []Block {
	var out []Block
	for _, b := range p.BlockedBy {
		if b.Rule == rule {
			out = append(out, b)
		}
	}
	return out
}

func wantBlocked(t *testing.T, p *Plan, rule string) Block {
	t.Helper()
	found := blocks(p, rule)
	if p.Enable || len(found) == 0 {
		t.Fatalf("want enable false with %s; enable %v, blocked by %+v", rule, p.Enable, p.BlockedBy)
	}
	return found[0]
}

func wantEnabled(t *testing.T, p *Plan) {
	t.Helper()
	if !p.Enable || len(p.BlockedBy) != 0 {
		t.Fatalf("want enable true; blocked by %+v", p.BlockedBy)
	}
}

func category(p *Plan, name string) *Category {
	for i := range p.NotImported {
		if p.NotImported[i].Category == name {
			return &p.NotImported[i]
		}
	}
	return nil
}

func scaffoldAt(p *Plan, path string) *ScaffoldFile {
	for i := range p.Scaffold {
		if p.Scaffold[i].Path == path {
			return &p.Scaffold[i]
		}
	}
	return nil
}

func carried(p *Plan, path string) bool {
	for _, c := range p.Carry {
		if c.Path == path {
			return true
		}
	}
	return false
}

// projectTree lists every entry of the project with its type, permission
// bits, size, modification time and, for a regular file, digest.
func projectTree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return nil
			}
			return err
		}
		fi, err := os.Lstat(full)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, full)
		digest := "-"
		if fi.Mode().IsRegular() {
			if data, err := os.ReadFile(full); err == nil {
				digest = vault.Revision(data)
			} else {
				digest = "unreadable"
			}
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			digest, _ = os.Readlink(full)
		}
		lines = append(lines, fmt.Sprintf("%s %s %d %d %s", rel, fi.Mode(), fi.Size(), fi.ModTime().UnixNano(), digest))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
