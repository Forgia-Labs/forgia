package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/archive"
)

type cliRefusalSubject struct {
	name     string
	ref      []string // <FD> [<SDD>]
	identity string
}

// cliRefusalOps returns the eight contract and lifecycle commands for ref.
func cliRefusalOps(ref []string) map[string][]string {
	rev := strings.Repeat("a", 64)
	j := func(more ...string) []string { return append(append([]string{}, more...), "--json") }
	cat := func(head []string, tail ...string) []string {
		return j(append(append(append([]string{}, head...), ref...), tail...)...)
	}
	ops := map[string][]string{
		"contract show":       cat([]string{"contract", "show"}),
		"contract validate":   cat([]string{"contract", "validate"}),
		"contract repair":     cat([]string{"contract", "repair"}),
		"lifecycle show":      cat([]string{"lifecycle", "show"}),
		"contract update":     cat([]string{"contract", "update"}, "--contract", "c.json", "--expected-revision", rev, "--actor", "x"),
		"contract revalidate": cat([]string{"contract", "revalidate"}, "--expected-revision", rev, "--actor", "x"),
		"lifecycle set":       cat([]string{"lifecycle", "set"}, "--to", "closed", "--expected-revision", rev, "--actor", "x"),
	}
	if len(ref) == 2 {
		ops["contract export"] = cat([]string{"contract", "export"})
	}
	return ops
}

func TestArchivedIDsAreRefusedByTheContractCommands(t *testing.T) {
	// Stage 1: SDDs archived and pruned, the paired FD still active.
	// Stage 2: everything archived and pruned.
	p1 := newArchProject(t)
	p1.write("c.json", "{}")
	p1.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "--prune")
	p2 := newArchProject(t)
	p2.write("c.json", "{}")
	p2.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "--prune")
	p2.packJSON("fd:"+aFD, "legacy-fd:"+aLeg1, "--prune")
	cases := 0
	run := func(p *archProject, subs []cliRefusalSubject) {
		for _, sub := range subs {
			rev := ""
			{
				res := p.plain(0, "", "archive", "resolve", sub.identity, "--json")
				rev = p.result(res)["item_revision"].(string)
			}
			for op, args := range cliRefusalOps(sub.ref) {
				cases++
				t.Run(sub.name+"/"+op, func(t *testing.T) {
					before := p.tree()
					res := p.run("", args...)
					if res.exit != 1 {
						t.Fatalf("exit %d: %s %s", res.exit, res.stdout, res.stderr)
					}
					body := p.failure(res)
					d := body["details"].([]any)[0].(map[string]any)
					if body["code"] != "precondition_failed" || d["rule"] != "archived" || d["path"] != sub.identity+"@"+rev {
						t.Fatalf("detail: %v", body)
					}
					if !strings.Contains(d["repair"].(string), "forgia archive extract "+sub.identity+"@"+rev) {
						t.Fatalf("repair: %v", d["repair"])
					}
					if p.tree() != before {
						t.Fatal("a refusal changed the tree")
					}
				})
			}
		}
	}
	run(p1, []cliRefusalSubject{{"paired SDD", []string{aFD, aSDD1}, "sdd:" + aFD + "/" + aSDD1}})
	run(p2, []cliRefusalSubject{
		{"paired SDD", []string{aFD, aSDD1}, "sdd:" + aFD + "/" + aSDD1},
		{"paired FD", []string{aFD}, "fd:" + aFD},
		{"legacy FD", []string{aLeg1}, "legacy-fd:" + aLeg1},
		{"legacy SDD", []string{aLeg1, "SDD-001"}, "legacy-fd:" + aLeg1},
	})
	if cases < 30 {
		t.Fatalf("only %d CLI refusal cases", cases)
	}
	// text mode names the rule and the repair
	res := p2.run("", "contract", "show", aFD)
	if res.exit != 1 || !strings.Contains(res.stderr, "[archived]") || !strings.Contains(res.stderr, "forgia archive extract") {
		t.Fatalf("text refusal: %d %q", res.exit, res.stderr)
	}
	// an archived ID stays occupied: create is a conflict, never an overwrite
	p2.writeJSON("again.json", fdDoc(aFD))
	if r := p2.run("", with([]string{"contract", "create", aFD, "--contract", "again.json", "--rationale", "again"}, planner...)...); r.exit != 3 {
		t.Fatalf("create of an archived ID: exit %d %s", r.exit, r.stderr)
	}
}

func TestArchivedWithoutPruneBehavesAsActiveOnTheCLI(t *testing.T) {
	p := newArchProject(t)
	p.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "fd:"+aFD, "legacy-fd:"+aLeg1)
	p.plain(0, "", "contract", "show", aFD, "--json")
	p.plain(0, "", "contract", "show", aFD, aSDD1, "--json")
	p.plain(0, "", "lifecycle", "show", aFD, "--json")
	p.plain(0, "", "contract", "validate", aFD)
	// an unknown ID is not reported as archived
	res := p.run("", "contract", "show", "FD-zzz", "--json")
	if res.exit != 2 || strings.Contains(res.stdout, "archived") {
		t.Fatalf("unknown ID: %d %s", res.exit, res.stdout)
	}
}

func TestArchivedCorruptCatalogItemFailsClosedOnTheCLI(t *testing.T) {
	p := newArchProject(t)
	p.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "--prune")
	revs, _ := p.packJSON("fd:"+aFD, "--prune")
	id := archive.Identity{Kind: archive.KindFD, ID: aFD}
	rel := filepath.Join(p.dir, filepath.FromSlash(archive.ItemRel(id, revs["fd:"+aFD])))
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0x20
	if err := os.WriteFile(rel, b, 0o644); err != nil {
		t.Fatal(err)
	}
	res := p.run("", "contract", "show", aFD, "--json")
	if res.exit != 1 || !hasStr(p.rules(res), "catalog_corrupt") {
		t.Fatalf("corrupt catalog: %d %s", res.exit, res.stdout)
	}
}

// A broken installation (the archive schemas do not compile) never turns the
// guard into a refusal: the operation reports its own failure.
func TestArchivedGuardIgnoresBrokenSchemas(t *testing.T) {
	p := newArchProject(t)
	old := archiveSchemas
	archiveSchemas = func() (*archive.Schemas, error) { return nil, os.ErrInvalid }
	t.Cleanup(func() { archiveSchemas = old })
	res := p.run("", "contract", "show", "FD-zzz", "--json")
	if res.exit != 2 || strings.Contains(res.stdout, "archived") {
		t.Fatalf("%d %s", res.exit, res.stdout)
	}
}
