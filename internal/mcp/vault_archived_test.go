package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/archive"
)

var anyRev = strings.Repeat("a", 64)

// refusalOps lists the eight contract operations and the four document
// operations with arguments that are valid for ref (the refusal must come from
// the archive, not from argument validation).
func refusalOps(kind, fd, id string) map[string]map[string]any {
	ref := kv("kind", kind, "id", id)
	if kind == "sdd" {
		ref = kv("kind", "sdd", "fd", fd, "id", id)
	}
	ops := map[string]map[string]any{
		"contract_get":        ref,
		"lifecycle_get":       ref,
		"contract_validate":   ref,
		"contract_repair":     ref,
		"contract_update":     merge(ref, kv("contract", map[string]any{}, "expected_revision", anyRev, "actor", plannerActor)),
		"lifecycle_set":       merge(ref, kv("to", "closed", "expected_revision", anyRev, "actor", plannerActor)),
		"contract_revalidate": merge(ref, kv("expected_revision", anyRev, "actor", plannerActor)),
	}
	if kind == "sdd" {
		ops["contract_export"] = kv("fd", fd, "id", id)
		ops["sdd_get"] = kv("fd", fd, "id", id)
		ops["sdd_update"] = kv("fd", fd, "id", id, "status", "cancelled")
	} else {
		ops["fd_get"] = kv("id", id)
		ops["fd_update"] = kv("id", id, "status", "abandoned")
	}
	return ops
}

type refusalSubject struct {
	name, kind, fd, id, identity string
}

func (w *archWorld) refusalSubjects() []refusalSubject {
	return []refusalSubject{
		{"paired SDD", "sdd", recFD, "SDD-001", "sdd:" + recFD + "/SDD-001"},
		{"paired FD", "fd", "", recFD, "fd:" + recFD},
		{"legacy FD", "fd", "", legacyFD, "legacy-fd:" + legacyFD},
		{"legacy SDD", "sdd", legacyFD, "SDD-001", "legacy-fd:" + legacyFD},
	}
}

func TestArchivedIDsAreRefusedOnEveryOperation(t *testing.T) {
	// Stage 1: only the SDDs are archived and pruned; the paired FD stays active.
	// Stage 2: the paired FD and the legacy FD are archived and pruned.
	w1 := newArchWorld(t)
	w1.pack(true, "sdd:"+recFD+"/SDD-001", "sdd:"+recFD+"/SDD-002")
	w2 := newArchWorld(t)
	w2.pack(true, "sdd:"+recFD+"/SDD-001", "sdd:"+recFD+"/SDD-002")
	w2.pack(true, "fd:"+recFD, "legacy-fd:"+legacyFD)
	cases := 0
	for _, stage := range []struct {
		w     *archWorld
		names []string
	}{{w1, []string{"paired SDD"}}, {w2, []string{"paired SDD", "paired FD", "legacy FD", "legacy SDD"}}} {
		for _, sub := range stage.w.refusalSubjects() {
			if !contains(stage.names, sub.name) {
				continue
			}
			rev := stage.w.revisionOf(sub.identity)
			for op, a := range refusalOps(sub.kind, sub.fd, sub.id) {
				cases++
				t.Run(sub.name+"/"+op, func(t *testing.T) {
					p := stage.w.fresh()
					before := treeDigest(t, stage.w.root)
					tr := call(t, p, op, a)
					wantErr(t, tr, "precondition_failed")
					e := tr.data["error"].(map[string]any)
					d := e["details"].([]any)[0].(map[string]any)
					if d["rule"] != "archived" || d["path"] != sub.identity+"@"+rev {
						t.Fatalf("detail: %v", d)
					}
					if !strings.Contains(d["repair"].(string), "archive_get") || !strings.Contains(d["repair"].(string), sub.identity+"@"+rev) {
						t.Fatalf("repair: %v", d["repair"])
					}
					if treeDigest(t, stage.w.root) != before {
						t.Fatal("a refusal changed the tree")
					}
				})
			}
		}
	}
	if cases < 36 {
		t.Fatalf("only %d refusal cases", cases)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestArchivedWithoutPruneBehavesAsActive(t *testing.T) {
	w := newPackedWorld(t)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"contract_get", fdRefArgs(recFD)},
		{"contract_get", sddRefArgs(recFD, "SDD-001")},
		{"lifecycle_get", sddRefArgs(recFD, "SDD-001")},
		{"contract_validate", fdRefArgs(recFD)},
		{"fd_get", kv("id", legacyFD)},
		{"sdd_get", kv("fd", legacyFD, "id", "SDD-001")},
		{"contract_get", fdRefArgs(legacyFD)},
	} {
		tr := call(t, w.fresh(), c.tool, c.args)
		if c.tool == "contract_get" && c.args["id"] == legacyFD {
			wantErr(t, tr, "invalid_input") // a legacy FD has no pair; it is active, so no archived refusal
			continue
		}
		mustOK(t, tr)
	}
	// An archived but unpruned legacy FD can still be updated; the next archive is a new revision.
	mustOK(t, call(t, w.fresh(), "fd_update", kv("id", legacyFD, "priority", "high")))
}

func TestArchivedNotArchivedKeepsTheLegacyAnswer(t *testing.T) {
	w := newPackedWorld(t)
	for _, c := range []struct {
		tool string
		args map[string]any
		msg  string
	}{
		{"fd_get", kv("id", "FD-zzz"), "FD FD-zzz not found"},
		{"sdd_get", kv("fd", legacyFD, "id", "SDD-009"), "SDD SDD-009 not found"},
		{"fd_update", kv("id", "FD-zzz", "status", "abandoned"), "FD FD-zzz not found"},
	} {
		tr := call(t, w.fresh(), c.tool, c.args)
		wantErr(t, tr, "invalid_input")
		if errMsg(tr) != c.msg {
			t.Errorf("%s: message %q, want %q", c.tool, errMsg(tr), c.msg)
		}
	}
	for _, tool := range []string{"contract_get", "lifecycle_get", "contract_validate", "contract_repair"} {
		tr := call(t, w.fresh(), tool, fdRefArgs("FD-zzz"))
		if tr.isError && strings.Contains(toJSON(tr.data), `"archived"`) {
			t.Errorf("%s refused an unknown ID as archived", tool)
		}
	}
}

func TestArchivedCorruptCatalogItemFailsClosed(t *testing.T) {
	w := newArchWorld(t)
	w.pack(true, "sdd:"+recFD+"/SDD-001", "sdd:"+recFD+"/SDD-002")
	w.pack(true, "fd:"+recFD)
	id := archive.Identity{Kind: archive.KindFD, ID: recFD}
	rev := w.revisionOf("fd:" + recFD)
	rel := filepath.Join(w.root, filepath.FromSlash(archive.ItemRel(id, rev)))
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0x20
	if err := os.WriteFile(rel, b, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{{"contract_get", fdRefArgs(recFD)}, {"fd_get", kv("id", recFD)}, {"lifecycle_get", fdRefArgs(recFD)}} {
		tr := call(t, w.fresh(), tc.tool, tc.args)
		wantErr(t, tr, "precondition_failed")
		if !hasRule(tr, "catalog_corrupt") {
			t.Errorf("%s: %v", tc.tool, tr.data)
		}
	}
}

func TestArchivedIDStaysAConflictOnCreate(t *testing.T) {
	w := newArchWorld(t)
	w.pack(true, "sdd:"+recFD+"/SDD-001", "sdd:"+recFD+"/SDD-002")
	w.pack(true, "fd:"+recFD, "legacy-fd:"+legacyFD)
	wantErr(t, call(t, w.fresh(), "contract_create", kv("kind", "fd", "id", recFD, "contract", fdContract(recFD), "rationale", "r", "actor", plannerActor)), "conflict")
	wantErr(t, call(t, w.fresh(), "fd_create", kv("id", recFD, "title", "again")), "conflict")
}

func TestStatusArchivedKey(t *testing.T) {
	plain := newWorld(t)
	if _, has := mustOK(t, call(t, plain.ord, "status", kv()))["archived"]; has {
		t.Fatal("a vault without archive files gained a key")
	}
	w := newArchWorld(t)
	w.pack(false, "sdd:"+recFD+"/SDD-001", "sdd:"+recFD+"/SDD-002", "fd:"+recFD, "legacy-fd:"+legacyFD)
	st := mustOK(t, call(t, w.fresh(), "status", kv()))
	a, _ := st["archived"].(map[string]any)
	if a["fds"] != float64(1) || a["sdds"] != float64(2) || a["legacy_fds"] != float64(1) || a["revisions"] != float64(4) {
		t.Fatalf("archived counts: %v", st["archived"])
	}
	// A second revision of the legacy FD adds a revision, not an identity.
	write(t, w.root, ".forgia/fd/"+legacyFD+".md", legacyDoc(legacyFD, "closed", "Changed body."))
	w.pack(false, "legacy-fd:"+legacyFD)
	a = mustOK(t, call(t, w.fresh(), "status", kv()))["archived"].(map[string]any)
	if a["legacy_fds"] != float64(1) || a["revisions"] != float64(5) {
		t.Fatalf("archived counts after a new revision: %v", a)
	}
	// A corrupt catalog item never fails status.
	id := archive.Identity{Kind: archive.KindLegacyFD, ID: legacyFD}
	rel := filepath.Join(w.root, filepath.FromSlash(archive.ItemRel(id, w.revisionOf("legacy-fd:"+legacyFD))))
	b, _ := os.ReadFile(rel)
	b[len(b)/2] ^= 0x20
	if err := os.WriteFile(rel, b, 0o644); err != nil {
		t.Fatal(err)
	}
	st = mustOK(t, call(t, w.fresh(), "status", kv()))
	e := st["archived"].(map[string]any)["error"].(map[string]any)
	if e["rule"] != "catalog_corrupt" || e["message"] == "" {
		t.Fatalf("archived error: %v", st["archived"])
	}
}
