package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/vault"
)

// update regenerates golden files: go test ./internal/contract -update
var update = flag.Bool("update", false, "rewrite golden files")

// hex64 returns a digest-shaped string made of one hex digit.
func hex64(c byte) string { return strings.Repeat(string(c), 64) }

// testValidator compiles the schemas from the files on disk.
func testValidator(t testing.TB) *Validator {
	t.Helper()
	v, err := NewValidator(os.DirFS("../../schemas/v1"))
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}
	return v
}

// obj is a decoded JSON object used to build and mutate fixtures.
type obj = map[string]any

func list(items ...any) []any {
	if items == nil {
		return []any{}
	}
	return items
}

// fdDoc returns a valid stored FD (every field populated).
func fdDoc() obj {
	return obj{
		"schema":   SchemaFD,
		"id":       "FD-3fa2",
		"title":    "Task list",
		"markdown": obj{"path": "FD-3fa2.md", "sha256": hex64('a')},
		"goal":     "One sentence outcome.",
		"scope": obj{
			"includes": list("tasks storage", "tasks CLI"),
			"excludes": list("remote sync"),
		},
		"permissions": obj{
			"write":     list("internal/tasks/**"),
			"forbidden": list("internal/tasks/testdata/golden/**"),
		},
		"guidelines": list(obj{"path": ".forgia/architecture/constraints.yaml", "sha256": hex64('b'), "applies": "all"}),
		"interfaces": list(obj{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks."}),
		"planned_sdds": list(
			obj{"id": "SDD-001", "title": "Storage"},
			obj{"id": "SDD-002", "title": "CLI"},
		),
		"acceptance": list(obj{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}),
		"inputs":     list(obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')}),
		"extensions": obj{"example.org": obj{"k": 1}},
	}
}

// sddDoc returns a valid stored SDD (every field populated).
func sddDoc() obj {
	return obj{
		"schema":   SchemaSDD,
		"id":       "SDD-001",
		"fd":       "FD-3fa2",
		"title":    "Storage",
		"markdown": obj{"path": "SDD-001.md", "sha256": hex64('a')},
		"goal":     "Persist tasks.",
		"scope":    obj{"includes": list("store"), "excludes": list("cli")},
		"permissions": obj{
			"write":     list("internal/tasks/**"),
			"forbidden": list("internal/tasks/testdata/golden/**"),
		},
		"guidelines":   list(obj{"path": ".forgia/architecture/constraints.yaml", "sha256": hex64('b'), "applies": "all"}),
		"interfaces":   list(obj{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks.", "ref": "SDD-002"}),
		"dependencies": list(obj{"sdd": "SDD-000", "requires": "finalized"}),
		"inputs": list(
			obj{"ref": "fd:/permissions/forbidden", "sha256": hex64('d')},
			obj{"ref": "fd:/permissions/write#covering", "sha256": hex64('e')},
			obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')},
		),
		"acceptance": list(obj{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}),
		"verification": obj{
			"environment": obj{
				"os":         list("linux", "darwin"),
				"toolchains": list(obj{"name": "go", "version": "1.25.14"}),
				"notes":      "",
			},
			"commands":       list(obj{"id": "unit", "run": "go test ./internal/tasks/...", "expect": "exit 0"}),
			"required_tests": list(obj{"id": "T-1", "level": "unit", "what": "Round trip."}),
		},
		"escalation": list(obj{"when": "a file outside permissions.write must change", "route": "designer", "action": "stop and report"}),
		"limits":     obj{"max_attempts": 3},
		"extensions": obj{"example.org": list(1, 2)},
	}
}

func actorDoc() obj { return obj{"kind": "agent", "name": "planner"} }

// lifecycleDoc returns a valid FD lifecycle in status planned.
func lifecycleDoc() obj {
	return obj{
		"schema": SchemaLifecycle, "kind": "fd", "fd": "FD-3fa2", "status": "planned",
		"history": list(obj{"at": "2026-12-05T10:00:00Z", "from": nil, "to": "planned", "actor": actorDoc(), "contract_revision": hex64('a')}),
	}
}

// lifecycleApprovedDoc returns an approved FD lifecycle with a reviewer.
func lifecycleApprovedDoc() obj {
	d := lifecycleDoc()
	d["status"] = "approved"
	d["contract_revision"] = hex64('a')
	d["history"] = list(
		obj{"at": "2026-12-05T10:00:00Z", "from": nil, "to": "planned", "actor": actorDoc(), "contract_revision": hex64('a')},
		obj{"at": "2026-12-05T11:00:00Z", "from": "planned", "to": "approved",
			"actor":             obj{"kind": "human", "name": "coordinator", "model": "m", "harness": "h", "session": "s"},
			"contract_revision": hex64('a'),
			"reviewer": obj{"actor": obj{"kind": "agent", "name": "gate1"},
				"ref": obj{"path": ".forgia/reviews/r1.md", "sha256": hex64('f')}}},
	)
	return d
}

// lifecycleSDDReadyDoc returns a ready SDD lifecycle.
func lifecycleSDDReadyDoc() obj {
	d := lifecycleApprovedDoc()
	d["kind"] = "sdd"
	d["sdd"] = "SDD-001"
	d["status"] = "ready"
	h := d["history"].([]any)
	h[1].(obj)["to"] = "ready"
	return d
}

// lifecycleRejectedDoc returns a rejected FD lifecycle with a reason.
func lifecycleRejectedDoc() obj {
	d := lifecycleDoc()
	d["status"] = "rejected"
	d["history"] = list(
		obj{"at": "2026-12-05T10:00:00Z", "from": nil, "to": "planned", "actor": actorDoc(), "contract_revision": hex64('a')},
		obj{"at": "2026-12-05T12:00:00Z", "from": "planned", "to": "rejected", "actor": actorDoc(), "contract_revision": hex64('a'), "reason": "superseded"},
	)
	return d
}

// bundleDoc returns a valid bundle embedding sddDoc.
func bundleDoc() obj {
	return obj{
		"schema": SchemaBundle, "fd": "FD-3fa2", "sdd": "SDD-001",
		"contract_revision": hex64('1'), "markdown_sha256": hex64('2'), "fd_contract_revision": hex64('3'),
		"contract": sddDoc(),
		"effective_permissions": obj{
			"write":      list("internal/tasks/**"),
			"forbidden":  list("internal/tasks/testdata/golden/**"),
			"deny_write": list("!docs/*.md", "*.pem"),
		},
		"guidelines": list(obj{"path": ".forgia/architecture/constraints.yaml", "sha256": hex64('b'), "applies": "all"}),
		"pins": list(
			obj{"ref": "fd:/permissions/forbidden", "sha256": hex64('d')},
			obj{"ref": "fd:/permissions/write#covering", "sha256": hex64('e')},
			obj{"ref": "file:.forgia/constitution.md", "sha256": hex64('c')},
		),
		"dependencies": list(
			obj{"sdd": "SDD-000", "requires": "finalized", "state": "finalized", "source": "archive", "item_revision": hex64('4')},
			obj{"sdd": "SDD-002", "requires": "finalized", "state": "not-finalized", "source": "active"},
			obj{"sdd": "SDD-009", "requires": "finalized", "state": "missing", "source": "none"},
		),
	}
}

// mustJSON marshals a fixture document.
func mustJSON(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// clone deep-copies a fixture document.
func clone(t testing.TB, v obj) obj {
	t.Helper()
	var out obj
	dec := json.NewDecoder(bytes.NewReader(mustJSON(t, v)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// splitPtr splits an RFC 6901 pointer into unescaped tokens.
func splitPtr(ptr string) []string {
	if ptr == "" {
		return nil
	}
	toks := strings.Split(ptr[1:], "/")
	for i, tk := range toks {
		tk = strings.ReplaceAll(tk, "~1", "/")
		toks[i] = strings.ReplaceAll(tk, "~0", "~")
	}
	return toks
}

// setPtr sets (val != delMarker) or deletes the value at ptr in a decoded document.
type deleteMarker struct{}

var del = deleteMarker{}

func setPtr(t testing.TB, root any, ptr string, val any) {
	t.Helper()
	toks := splitPtr(ptr)
	if len(toks) == 0 {
		t.Fatal("setPtr: empty pointer")
	}
	cur := root
	for _, tk := range toks[:len(toks)-1] {
		switch c := cur.(type) {
		case obj:
			cur = c[tk]
		case []any:
			i, _ := strconv.Atoi(tk)
			cur = c[i]
		default:
			t.Fatalf("setPtr: %s not traversable", ptr)
		}
	}
	last := toks[len(toks)-1]
	switch c := cur.(type) {
	case obj:
		if val == del {
			delete(c, last)
		} else {
			c[last] = val
		}
	case []any:
		i, _ := strconv.Atoi(last)
		if val == del {
			t.Fatal("setPtr: cannot delete array element")
		}
		c[i] = val
	default:
		t.Fatalf("setPtr: %s parent is not a container", ptr)
	}
}

// golden compares got with testdata/<name>, or rewrites it with -update.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("missing golden %s (run with -update): %v", p, err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("golden %s differs\n--- want\n%s\n--- got\n%s", p, want, got)
	}
}

// ---- vault environment, test double and input builders (A2) ----

var (
	fdRef   = Ref{Kind: vault.DocFD, FD: "FD-3fa2"}
	sddRef  = Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-001"}
	actorA  = Actor{Kind: "agent", Name: "planner", Model: "m1"}
	actorB  = Actor{Kind: "human", Name: "coordinator"}
	t0      = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	t1      = time.Date(2026, 12, 5, 12, 30, 0, 0, time.UTC)
	errHook = errors.New("injected fault")
)

const guidelinePath = ".forgia/architecture/constraints.yaml"

// fakeChecks is the test double of Checks (002B supplies the real one).
type fakeChecks struct {
	checkIssues []Issue // returned by Check
	inputIssues []Issue // returned by Inputs
	checkCalls  int
	inputCalls  int
	last        Candidate
}

func (f *fakeChecks) Check(_ context.Context, _ *vault.Store, c Candidate) ([]Issue, error) {
	f.checkCalls++
	f.last = c
	return f.checkIssues, nil
}

// Inputs pins the constitution by hashing the real file (input_unreadable when
// it cannot be read) and derives the other two pins from the permissions.
func (f *fakeChecks) Inputs(ctx context.Context, s *vault.Store, c Candidate) ([]Pin, []Issue, error) {
	f.inputCalls++
	f.last = c
	issues := append([]Issue(nil), f.inputIssues...)
	res, err := s.HashFile(ctx, ".forgia/constitution.md", 1<<20)
	if err != nil {
		issues = append(issues, Issue{Rule: "input_unreadable", Severity: SeverityError, Message: "the constitution cannot be read"})
		return nil, issues, nil
	}
	pin := func(ref string, v any) Pin {
		b, _ := CanonicalOf(map[string]any{"v": v})
		return Pin{Ref: ref, SHA256: sha256Hex(b)}
	}
	cons := Pin{Ref: "file:.forgia/constitution.md", SHA256: res.SHA256}
	if c.SDD == nil {
		return []Pin{cons}, issues, nil
	}
	return []Pin{
		pin("fd:/permissions/forbidden", c.SDD.Permissions.Forbidden),
		pin("fd:/permissions/write#covering", c.SDD.Permissions.Write),
		cons,
	}, issues, nil
}

// env is a temporary project with an initialized vault.
type env struct {
	t      *testing.T
	root   string
	s      *vault.Store
	v      *Validator
	checks *fakeChecks
}

func newEnv(t *testing.T) *env {
	t.Helper()
	s, err := vault.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	res, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	if err != nil || !res.Created {
		t.Fatalf("init vault: %+v %v", res, err)
	}
	e := &env{t: t, root: s.RootPath(), s: s, v: testValidator(t), checks: &fakeChecks{}}
	e.writeFile(guidelinePath, "rule: one\n")
	e.writeFile(".forgia/architecture/other.yaml", "rule: two\n")
	return e
}

// reopen returns a new Store on the same project (a "new process").
func (e *env) reopen() *vault.Store {
	e.t.Helper()
	s, err := vault.OpenStore(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = s.Close() })
	return s
}

func (e *env) writeFile(rel, content string) {
	e.t.Helper()
	p := filepath.Join(e.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) readFile(rel string) []byte {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.root, filepath.FromSlash(rel)))
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(e.root, filepath.FromSlash(rel)))
	return err == nil
}

func (e *env) remove(rel string) {
	e.t.Helper()
	if err := os.Remove(filepath.Join(e.root, filepath.FromSlash(rel))); err != nil {
		e.t.Fatal(err)
	}
}

// setReadDeny replaces the deny policy: paths matching rd cannot be read.
func (e *env) setReadDeny(rd string) {
	e.writeFile(".forgia/guardrails/deny.toml", "[read]\npatterns = [\""+rd+"\"]\n[write]\npatterns = [\"nothing/**\"]\n")
}

// snapshot returns every regular file below rel (relative path -> content).
func (e *env) snapshot(rel string) map[string]string {
	e.t.Helper()
	out := map[string]string{}
	base := filepath.Join(e.root, filepath.FromSlash(rel))
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		r, _ := filepath.Rel(e.root, p)
		if d.IsDir() {
			out[filepath.ToSlash(r)+"/"] = ""
			return nil
		}
		b, _ := os.ReadFile(p)
		out[filepath.ToSlash(r)] = string(b)
		return nil
	})
	return out
}

func (e *env) lock(store *vault.Store, fn func(tx *vault.Tx) error) error {
	return store.WithLock(context.Background(), fn)
}

// op runs LoadForWrite, Prepare and Commit under one lock on store.
func (e *env) opCreate(store *vault.Store, ref Ref, in obj, rationale string, actor Actor, now time.Time) (Plan, *Pair, []Issue, error) {
	var plan Plan
	var pair *Pair
	var issues []Issue
	err := e.lock(store, func(tx *vault.Tx) error {
		_, _, err := LoadForWrite(context.Background(), tx, e.v, ref)
		if err != nil {
			return err
		}
		var perr error
		plan, issues, perr = Prepare(context.Background(), tx, e.v, e.checks, ref, mustJSONSilent(in), &rationale, nil, actor, now)
		if perr != nil {
			return perr
		}
		pair, perr = Commit(context.Background(), tx, plan)
		return perr
	})
	return plan, pair, issues, err
}

func (e *env) opUpdate(store *vault.Store, ref Ref, in obj, rationale *string, actor Actor, now time.Time) (Plan, *Pair, []Issue, error) {
	var plan Plan
	var pair *Pair
	var issues []Issue
	err := e.lock(store, func(tx *vault.Tx) error {
		cur, _, err := LoadForWrite(context.Background(), tx, e.v, ref)
		if err != nil {
			return err
		}
		var perr error
		plan, issues, perr = Prepare(context.Background(), tx, e.v, e.checks, ref, mustJSONSilent(in), rationale, cur, actor, now)
		if perr != nil {
			return perr
		}
		pair, perr = Commit(context.Background(), tx, plan)
		return perr
	})
	return plan, pair, issues, err
}

func mustJSONSilent(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// fdInput returns the input form of fdDoc: computed fields omitted.
func fdInput() obj {
	d := fdDoc()
	delete(d, "markdown")
	delete(d, "inputs")
	for _, g := range d["guidelines"].([]any) {
		delete(g.(obj), "sha256")
	}
	return d
}

// sddInput returns the input form of sddDoc.
func sddInput() obj {
	d := sddDoc()
	delete(d, "markdown")
	delete(d, "inputs")
	for _, g := range d["guidelines"].([]any) {
		delete(g.(obj), "sha256")
	}
	return d
}

const testRationale = "Why this feature exists.\n\nSecond paragraph."

// createFD creates the standard FD and returns the pair.
func (e *env) createFD() *Pair {
	e.t.Helper()
	_, p, _, err := e.opCreate(e.s, fdRef, fdInput(), testRationale, actorA, t0)
	if err != nil {
		e.t.Fatalf("create FD: %v", err)
	}
	return p
}

// createSDD creates the standard SDD (the FD must exist).
func (e *env) createSDD() *Pair {
	e.t.Helper()
	_, p, _, err := e.opCreate(e.s, sddRef, sddInput(), testRationale, actorA, t0)
	if err != nil {
		e.t.Fatalf("create SDD: %v", err)
	}
	return p
}

// load loads a pair read-only.
func (e *env) load(ref Ref) *Pair {
	e.t.Helper()
	p, err := Load(context.Background(), e.s, e.v, ref)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func ruleSet(is []Issue) []string {
	var out []string
	for _, i := range is {
		out = append(out, i.Rule)
	}
	sort.Strings(out)
	return out
}

func findRule(is []Issue, rule string) *Issue {
	for i := range is {
		if is[i].Rule == rule {
			return &is[i]
		}
	}
	return nil
}

func jsonUnmarshalNumber(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode(v)
}

func osLstat(e *env, rel string) (os.FileInfo, error) {
	return os.Lstat(filepath.Join(e.root, filepath.FromSlash(rel)))
}

func itoa(i int) string { return strconv.Itoa(i) }

func errorsAs(err error, target any) bool { return errors.As(err, target) }
