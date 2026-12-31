package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// treeDigest lists every entry below root with its mode and content digest.
func treeDigest(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := ""
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			h := sha256.Sum256(b)
			sum = hex.EncodeToString(h[:])
		}
		lines = append(lines, fmt.Sprintf("%s %v %s", rel, info.Mode(), sum))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func fdContract(id string) map[string]any {
	return map[string]any{
		"schema": "forgia.fd/v1", "id": id, "title": "Task list", "goal": "One sentence outcome.",
		"scope":       map[string]any{"includes": []any{"tasks storage"}, "excludes": []any{"remote sync"}},
		"permissions": map[string]any{"write": []any{"internal/tasks/**"}, "forbidden": []any{"internal/tasks/testdata/golden/**"}},
		"guidelines":  []any{map[string]any{"path": ".forgia/architecture/constraints.yaml", "applies": "all"}},
		"interfaces":  []any{map[string]any{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks."}},
		"planned_sdds": []any{
			map[string]any{"id": "SDD-001", "title": "Storage"}, map[string]any{"id": "SDD-002", "title": "CLI"},
		},
		"acceptance": []any{map[string]any{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}},
	}
}

func sddContract(fd, id string) map[string]any {
	return map[string]any{
		"schema": "forgia.sdd/v1", "id": id, "fd": fd, "title": "Storage", "goal": "Persist tasks.",
		"scope":        map[string]any{"includes": []any{"store"}, "excludes": []any{"cli"}},
		"permissions":  map[string]any{"write": []any{"internal/tasks/**"}, "forbidden": []any{"internal/tasks/testdata/golden/**"}},
		"guidelines":   []any{map[string]any{"path": ".forgia/architecture/constraints.yaml", "applies": "all"}},
		"interfaces":   []any{map[string]any{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks."}},
		"dependencies": []any{},
		"acceptance":   []any{map[string]any{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}},
		"verification": map[string]any{
			"environment":    map[string]any{"os": []any{"linux", "darwin"}, "toolchains": []any{map[string]any{"name": "go", "version": "1.25.14"}}, "notes": ""},
			"commands":       []any{map[string]any{"id": "unit", "run": "go test ./internal/tasks/...", "expect": "exit 0"}},
			"required_tests": []any{map[string]any{"id": "T-1", "level": "unit", "what": "Round trip."}},
		},
		"escalation": []any{map[string]any{"when": "a file outside permissions.write must change", "route": "designer", "action": "stop and report"}},
		"limits":     map[string]any{"max_attempts": float64(3)},
	}
}

var (
	plannerActor  = map[string]any{"kind": "agent", "name": "planner"}
	reviewerActor = map[string]any{"kind": "human", "name": "coordinator"}
)

// world is an initialized project served in both modes over one Store.
type world struct {
	t    *testing.T
	root string
	ord  *VaultProvider
	auth *VaultProvider
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s, err := vault.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	w := &world{t: t, root: s.RootPath(), ord: NewVaultProvider(s, ModeOrdinary, nil), auth: NewVaultProvider(s, ModeAuthoring, nil)}
	mustOK(t, call(t, w.auth, "init", map[string]any{"project_name": "Demo", "document_language": "en"}))
	write(t, w.root, ".forgia/architecture/constraints.yaml", "rule: one\n")
	return w
}

func (w *world) modes() map[string]*VaultProvider {
	return map[string]*VaultProvider{"ordinary": w.ord, "authoring": w.auth}
}

func (w *world) createFD(id string) map[string]any {
	w.t.Helper()
	return mustOK(w.t, call(w.t, w.ord, "contract_create", map[string]any{
		"kind": "fd", "id": id, "contract": fdContract(id), "rationale": "Because.", "actor": plannerActor}))
}

func (w *world) createSDD(fd, id string) map[string]any {
	w.t.Helper()
	return mustOK(w.t, call(w.t, w.ord, "contract_create", map[string]any{
		"kind": "sdd", "fd": fd, "id": id, "contract": sddContract(fd, id), "rationale": "Because.", "actor": plannerActor}))
}

func (w *world) approveFD(id string) {
	w.t.Helper()
	lc := mustOK(w.t, call(w.t, w.ord, "lifecycle_get", map[string]any{"kind": "fd", "id": id}))
	mustOK(w.t, call(w.t, w.ord, "lifecycle_set", map[string]any{
		"kind": "fd", "id": id, "to": "approved", "expected_revision": lc["lifecycle_revision"],
		"actor": reviewerActor, "reviewer": map[string]any{"actor": map[string]any{"kind": "agent", "name": "gate1"}}}))
}

func (w *world) legacyFD(id string) {
	w.t.Helper()
	mustOK(w.t, call(w.t, w.ord, "fd_create", map[string]any{"id": id, "title": "Legacy " + id, "author": "a"}))
}

// refusal asserts a precondition_failed with the paired_layout detail.
func refusal(t *testing.T, tr toolResult, fd, repair string) {
	t.Helper()
	wantErr(t, tr, "precondition_failed")
	e := tr.data["error"].(map[string]any)
	ds, _ := e["details"].([]any)
	if len(ds) != 1 {
		t.Fatalf("details: %v", e)
	}
	d := ds[0].(map[string]any)
	if d["rule"] != "paired_layout" || d["path"] != ".forgia/fd/"+fd || d["repair"] != repair || d["message"] == "" {
		t.Fatalf("detail: %v", d)
	}
	if e["message"] != d["message"] {
		t.Fatalf("message must be the first detail message: %v", e)
	}
}

func TestPairedReadsInBothModes(t *testing.T) {
	w := newWorld(t)
	w.legacyFD("FD-001")
	w.createFD("FD-pa1")
	w.approveFD("FD-pa1")
	w.createSDD("FD-pa1", "SDD-001")
	for mode, p := range w.modes() {
		t.Run(mode, func(t *testing.T) {
			l := mustOK(t, call(t, p, "fd_list", map[string]any{}))
			fds := l["fds"].([]any)
			if l["count"] != float64(2) || len(fds) != 2 {
				t.Fatalf("list: %v", l)
			}
			legacy, paired := fds[0].(map[string]any), fds[1].(map[string]any)
			if legacy["id"] != "FD-001" || legacy["layout"] != nil {
				t.Fatalf("legacy first without layout: %v", legacy)
			}
			if paired["id"] != "FD-pa1" || paired["layout"] != "paired" || paired["status"] != "approved" ||
				paired["path"] != ".forgia/fd/FD-pa1/FD-pa1.md" || paired["contract_path"] != ".forgia/fd/FD-pa1/FD-pa1.json" ||
				paired["revision"] == "" || paired["markdown_revision"] == "" || paired["author"] != "planner" {
				t.Fatalf("paired item: %v", paired)
			}
			for _, tc := range []struct {
				filter string
				want   int
			}{{"approved", 1}, {"planned", 1}, {"unknown", 0}, {"complete", 0}} {
				got := mustOK(t, call(t, p, "fd_list", map[string]any{"status": tc.filter}))
				if got["count"] != float64(tc.want) {
					t.Fatalf("filter %s: %v", tc.filter, got)
				}
			}
			g := mustOK(t, call(t, p, "fd_get", map[string]any{"id": "FD-pa1"}))
			if g["layout"] != "paired" || g["frontmatter"].(map[string]any)["id"] != "FD-pa1" || !strings.Contains(g["body"].(string), "# FD-pa1: Task list") {
				t.Fatalf("fd_get: %v", g)
			}
			sl := mustOK(t, call(t, p, "sdd_list", map[string]any{"fd": "FD-pa1"}))
			items := sl["sdds"].([]any)
			if sl["count"] != float64(1) || items[0].(map[string]any)["fd"] != "FD-pa1" || items[0].(map[string]any)["layout"] != "paired" {
				t.Fatalf("sdd_list: %v", sl)
			}
			sg := mustOK(t, call(t, p, "sdd_get", map[string]any{"fd": "FD-pa1", "id": "SDD-001"}))
			if sg["layout"] != "paired" || sg["body"] == "" {
				t.Fatalf("sdd_get: %v", sg)
			}
			wantErr(t, call(t, p, "sdd_get", map[string]any{"fd": "FD-pa1", "id": "SDD-009"}), "invalid_input")
		})
	}
	st := mustOK(t, call(t, w.ord, "status", map[string]any{}))
	fds := st["fds"].([]any)
	if len(fds) != 2 || fds[1].(map[string]any)["layout"] != "paired" || len(fds[1].(map[string]any)["sdds"].([]any)) != 1 {
		t.Fatalf("status: %v", st)
	}
	if st["paired_counts"].(map[string]any)["approved"] != float64(1) {
		t.Fatalf("paired counts: %v", st["paired_counts"])
	}
}

func TestPairedUnknownItemsOnlyForTheUnknownFilter(t *testing.T) {
	w := newWorld(t)
	w.createFD("FD-pa1")
	if err := os.MkdirAll(filepath.Join(w.root, ".forgia/fd/FD-bad"), 0o755); err != nil {
		t.Fatal(err)
	}
	for mode, p := range w.modes() {
		all := mustOK(t, call(t, p, "fd_list", map[string]any{}))
		if all["count"] != float64(2) {
			t.Fatalf("%s: unfiltered listing shows both: %v", mode, all)
		}
		for _, f := range []string{"planned", "approved"} {
			got := mustOK(t, call(t, p, "fd_list", map[string]any{"status": f}))
			for _, it := range got["fds"].([]any) {
				if it.(map[string]any)["id"] == "FD-bad" {
					t.Fatalf("%s: unknown item matched filter %s", mode, f)
				}
			}
		}
		u := mustOK(t, call(t, p, "fd_list", map[string]any{"status": "unknown"}))
		it := u["fds"].([]any)[0].(map[string]any)
		if u["count"] != float64(1) || it["id"] != "FD-bad" || it["flags"].([]any)[0] != "invalid" {
			t.Fatalf("%s: unknown filter: %v", mode, u)
		}
	}
	st := mustOK(t, call(t, w.ord, "status", map[string]any{}))
	if st["paired_counts"].(map[string]any)["unknown"] != float64(1) {
		t.Fatalf("status counts unknown without failing: %v", st)
	}
}

func TestLegacyWritesRefuseOnPairedIDs(t *testing.T) {
	w := newWorld(t)
	w.createFD("FD-pa1")
	w.approveFD("FD-pa1")
	w.createSDD("FD-pa1", "SDD-001")
	rev := strings.Repeat("a", 64)
	cases := []struct {
		name   string
		tool   string
		args   map[string]any
		repair string
	}{
		{"fd_update", "fd_update", map[string]any{"id": "FD-pa1", "expected_revision": rev, "status": "approved"}, repairUpdate},
		{"fd_update body", "fd_update", map[string]any{"id": "FD-pa1", "expected_revision": rev, "body": "x"}, repairUpdate},
		{"sdd_update", "sdd_update", map[string]any{"fd": "FD-pa1", "id": "SDD-001", "expected_revision": rev, "status": "done"}, repairUpdate},
		{"sdd_create", "sdd_create", map[string]any{"fd": "FD-pa1", "title": "t", "body": "# x\n"}, repairCreate},
		{"sdd_create explicit id", "sdd_create", map[string]any{"fd": "FD-pa1", "title": "t", "body": "# x\n", "id": "SDD-777"}, repairCreate},
		{"validate fd", "validate", map[string]any{"fd": "FD-pa1"}, repairValidate},
		{"validate md path", "validate", map[string]any{"path": ".forgia/fd/FD-pa1/sdd/SDD-001/SDD-001.md"}, repairValidate},
		{"validate json path", "validate", map[string]any{"path": ".forgia/fd/FD-pa1/FD-pa1.json"}, repairValidate},
	}
	for _, tc := range cases {
		for mode, p := range w.modes() {
			if mode == "authoring" && tc.name == "sdd_create explicit id" {
				continue
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				before := treeDigest(t, w.root)
				refusal(t, call(t, p, tc.tool, tc.args), "FD-pa1", tc.repair)
				if treeDigest(t, w.root) != before {
					t.Fatal("a refused write changed the tree")
				}
			})
		}
	}
	// Ordinary-mode path without the .forgia prefix is detected too.
	refusal(t, call(t, w.ord, "validate", map[string]any{"path": "fd/FD-pa1/FD-pa1.md"}), "FD-pa1", repairValidate)
	// Legacy validate of a legacy path keeps working next to a paired feature.
	mustOK(t, call(t, w.ord, "fd_create", map[string]any{"id": "FD-leg", "title": "L"}))
	write(t, w.root, "AGENTS.md", "x\n")
	write(t, w.root, ".forgia/sdd/FD-leg/SDD-001.md", "---\nid: SDD-001\nfd: FD-leg\ntitle: t\nstatus: planned\n---\n"+fullSDDBody)
	v := mustOK(t, call(t, w.ord, "validate", map[string]any{"fd": "FD-leg"}))
	if v["files"].([]any)[0].(map[string]any)["valid"] != true {
		t.Fatalf("legacy validate: %v", v)
	}
}

func TestIdentityConflicts(t *testing.T) {
	t.Run("fd_create on a paired folder or an empty folder", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-pa1")
		if err := os.MkdirAll(filepath.Join(w.root, ".forgia/fd/FD-empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		for mode, p := range w.modes() {
			args := func(id string) map[string]any {
				if mode == "authoring" {
					return map[string]any{"id": id, "title": "t", "body": "# t\n"}
				}
				return map[string]any{"id": id, "title": "t"}
			}
			before := treeDigest(t, w.root)
			wantErr(t, call(t, p, "fd_create", args("FD-pa1")), "conflict")
			wantErr(t, call(t, p, "fd_create", args("FD-empty")), "conflict")
			if treeDigest(t, w.root) != before {
				t.Fatalf("%s: tree changed", mode)
			}
		}
	})
	t.Run("catalog identity", func(t *testing.T) {
		w := newWorld(t)
		d := newFakeDerivedMCP()
		d.archived["fd:FD-arch"] = true
		d.archived["sdd:FD-001/SDD-001"] = true
		d.archived["sdd:FD-001/SDD-002"] = true
		d.archived["sdd:FD-001/SDD-777"] = true
		w.ord.dv, w.auth.dv = d, d
		wantErr(t, call(t, w.ord, "fd_create", map[string]any{"id": "FD-arch", "title": "t"}), "conflict")
		wantErr(t, call(t, w.auth, "fd_create", map[string]any{"id": "FD-arch", "title": "t", "body": "# t\n"}), "conflict")
		wantErr(t, call(t, w.ord, "contract_create", map[string]any{"kind": "fd", "id": "FD-arch", "contract": fdContract("FD-arch"), "rationale": "r", "actor": plannerActor}), "conflict")
		// The allocator skips catalog identities: SDD-001 and SDD-002 are taken.
		mustOK(t, call(t, w.ord, "fd_create", map[string]any{"id": "FD-001", "title": "t"}))
		got := mustOK(t, call(t, w.ord, "sdd_create", map[string]any{"fd": "FD-001", "title": "t"}))
		if got["id"] != "SDD-003" {
			t.Fatalf("allocator must skip the catalog identities: %v", got["id"])
		}
		wantErr(t, call(t, w.ord, "sdd_create", map[string]any{"fd": "FD-001", "title": "t", "id": "SDD-777"}), "conflict")
	})
	t.Run("allocator skips paired folders and empty folders", func(t *testing.T) {
		w := newWorld(t)
		w.legacyFD("FD-001")
		got := mustOK(t, call(t, w.ord, "sdd_create", map[string]any{"fd": "FD-001", "title": "t"}))
		if got["id"] != "SDD-001" {
			t.Fatalf("first id %v", got["id"])
		}
		d := newFakeDerivedMCP()
		for i := 2; i <= 1001; i++ {
			d.archived[fmt.Sprintf("sdd:FD-001/SDD-%03d", i)] = true
		}
		w.ord.dv = d
		wantErr(t, call(t, w.ord, "sdd_create", map[string]any{"fd": "FD-001", "title": "t"}), "conflict")
	})
	t.Run("same FD in both layouts", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-dup")
		write(t, w.root, ".forgia/fd/FD-dup.md", "---\nid: FD-dup\ntitle: legacy dup\nstatus: planned\n---\n# d\n")
		for mode, p := range w.modes() {
			wantErr(t, call(t, p, "fd_get", map[string]any{"id": "FD-dup"}), "conflict")
			wantErr(t, call(t, p, "validate", map[string]any{"fd": "FD-dup"}), "conflict")
			l := mustOK(t, call(t, p, "fd_list", map[string]any{}))
			if l["count"] != float64(2) {
				t.Fatalf("%s: both items listed: %v", mode, l)
			}
			for _, it := range l["fds"].([]any) {
				if it.(map[string]any)["ambiguous_id"] != true {
					t.Fatalf("%s: both items carry ambiguous_id: %v", mode, l)
				}
			}
		}
		wantErr(t, call(t, w.ord, "fd_update", map[string]any{"id": "FD-dup", "priority": "high"}), "conflict")
		wantErr(t, call(t, w.ord, "sdd_create", map[string]any{"fd": "FD-dup", "title": "t"}), "conflict")
		wantErr(t, call(t, w.ord, "contract_create", map[string]any{"kind": "fd", "id": "FD-dup", "contract": fdContract("FD-dup"), "rationale": "r", "actor": plannerActor}), "conflict")
	})
	t.Run("legacy SDD files under a paired FD", func(t *testing.T) {
		w := newWorld(t)
		w.createFD("FD-pa1")
		write(t, w.root, ".forgia/sdd/FD-pa1/SDD-001.md", "---\nid: SDD-001\nfd: FD-pa1\ntitle: t\nstatus: planned\n---\n# s\n")
		for _, p := range w.modes() {
			wantErr(t, call(t, p, "sdd_list", map[string]any{"fd": "FD-pa1"}), "conflict")
			wantErr(t, call(t, p, "sdd_get", map[string]any{"fd": "FD-pa1", "id": "SDD-001"}), "conflict")
		}
	})
	t.Run("a legacy slugged stem blocks contract_create", func(t *testing.T) {
		w := newWorld(t)
		write(t, w.root, ".forgia/fd/FD-slug-title.md", "---\nid: FD-other\ntitle: t\nstatus: planned\n---\n# d\n")
		wantErr(t, call(t, w.ord, "contract_create", map[string]any{"kind": "fd", "id": "FD-slug", "contract": fdContract("FD-slug"), "rationale": "r", "actor": plannerActor}), "conflict")
	})
}

func TestLegacyOnlyVaultsKeepTheirExactShapes(t *testing.T) {
	w := newWorld(t)
	w.legacyFD("FD-001")
	for mode, p := range w.modes() {
		l := mustOK(t, call(t, p, "fd_list", map[string]any{}))
		it := l["fds"].([]any)[0].(map[string]any)
		var keys []string
		for k := range it {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		want := "author,id,path,priority,revision,status,title"
		if got := strings.Join(keys, ","); got != want {
			t.Fatalf("%s: legacy item keys %s, want %s", mode, got, want)
		}
		if l["count"] != float64(1) || len(l) != 2 {
			t.Fatalf("%s: list keys %v", mode, l)
		}
		st := call(t, w.ord, "status", map[string]any{})
		if _, ok := mustOK(t, st)["paired_counts"]; ok {
			t.Fatal("a legacy-only status has no paired_counts")
		}
	}
}

type fakeDerivedMCP struct {
	archived map[string]bool
	err      error
}

func newFakeDerivedMCP() *fakeDerivedMCP { return &fakeDerivedMCP{archived: map[string]bool{}} }

func (f *fakeDerivedMCP) AttemptsPresent(string, string) (bool, error)     { return false, f.err }
func (f *fakeDerivedMCP) UndecidedAttempt(string, string) (bool, error)    { return false, f.err }
func (f *fakeDerivedMCP) AcceptedFor(string, string, string) (bool, error) { return false, f.err }
func (f *fakeDerivedMCP) Finalized(string, string) (bool, error)           { return false, f.err }
func (f *fakeDerivedMCP) SteeringEvidence(string, string, string) (contract.SteeringEvidence, error) {
	return contract.SteeringEvidence{}, f.err
}
func (f *fakeDerivedMCP) Archived(id string) (string, string, bool, error) {
	if f.archived[id] {
		return strings.Repeat("c", 64), "finalized", true, f.err
	}
	return "", "", false, f.err
}

func TestDerivedFailuresFailCreatesClosed(t *testing.T) {
	w := newWorld(t)
	d := newFakeDerivedMCP()
	d.err = errors.New("catalog unreadable")
	w.ord.dv = d
	tr := call(t, w.ord, "fd_create", map[string]any{"id": "FD-x1", "title": "t"})
	wantErr(t, tr, "io_error")
	if _, err := os.Stat(filepath.Join(w.root, ".forgia/fd/FD-x1.md")); err == nil {
		t.Fatal("nothing may be written when the catalog cannot be consulted")
	}
}

func TestAuthoringContextContract(t *testing.T) {
	w := newWorld(t)
	for _, p := range w.modes() {
		if p == w.ord {
			continue
		}
		r := mustOK(t, call(t, p, "authoring_context", map[string]any{"kind": "contract"}))
		docs := r["documents"].([]any)
		var others int
		gotSchemas := map[string]bool{}
		for _, d := range docs {
			path := d.(map[string]any)["path"].(string)
			if strings.HasPrefix(path, "schemas/v1/") && strings.HasSuffix(path, ".schema.json") {
				gotSchemas[strings.TrimSuffix(strings.TrimPrefix(path, "schemas/v1/"), ".schema.json")] = true
				if d.(map[string]any)["revision"] != vault.Revision([]byte(d.(map[string]any)["content"].(string))) {
					t.Fatalf("revision of %s", path)
				}
			} else {
				others++
			}
		}
		// Names, not a count (SDD-004 C grant): the five contract schemas are
		// present and the set equals the embedded v1 listing.
		for _, n := range []string{"common", "fd", "sdd", "lifecycle", "bundle"} {
			if !gotSchemas[n] {
				t.Fatalf("contract schema %s missing from authoring_context: %v", n, gotSchemas)
			}
		}
		wantSchemas := map[string]bool{}
		entries, err := fs.ReadDir(forgia.SchemasFS(), ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if n, ok := strings.CutSuffix(e.Name(), ".schema.json"); ok {
				wantSchemas[n] = true
			}
		}
		if len(gotSchemas) != len(wantSchemas) {
			t.Fatalf("schemas %v, embedded %v", gotSchemas, wantSchemas)
		}
		for n := range wantSchemas {
			if !gotSchemas[n] {
				t.Fatalf("embedded schema %s missing from authoring_context", n)
			}
		}
		if others < 2 {
			t.Fatalf("others %d", others)
		}
		// The existing kinds are unchanged.
		for _, k := range []string{"fd", "sdd", "architecture"} {
			r := mustOK(t, call(t, p, "authoring_context", map[string]any{"kind": k}))
			for _, d := range r["documents"].([]any) {
				if strings.HasPrefix(d.(map[string]any)["path"].(string), "schemas/") {
					t.Fatalf("kind %s must not carry schemas", k)
				}
			}
		}
		wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "other"}), "invalid_input")
	}
}
