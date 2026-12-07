package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// fd011Brief is the known small brief of the automated fixture. It is a test
// fixture; the live selected-client acceptance uses its own reviewed brief.
const fd011Brief = "Equipment reservation service: staff reserve shared lab equipment through a web client; " +
	"a REST API validates and stores reservations in a relational database; no equipment may be double booked."

var fd011Architecture = map[string]string{
	"architecture/system-context.yaml": `# C4 level 1 for the equipment reservation brief
name: Equipment Reservation Service
description: Lets staff reserve shared lab equipment without double booking.
actors:
  - name: Staff member
    type: person
    description: Reserves and cancels equipment slots.
    interactions:
      - target: Reservation API
        protocol: http
        description: Creates, lists and cancels reservations through the web client.
`,
	"architecture/containers.yaml": `containers:
  - name: Web client
    technology: TypeScript
    description: Browser UI used by staff to book equipment.
    bounded_context: reservations
    ports: ["443"]
    depends_on: [Reservation API]
  - name: Reservation API
    technology: Go
    description: Validates and stores reservations.
    bounded_context: reservations
    ports: ["8080"]
    depends_on: [Reservation database]
  - name: Reservation database
    technology: PostgreSQL
    description: Stores equipment and reservations.
    bounded_context: reservations
    ports: []
    depends_on: []
`,
	"architecture/technology-decisions.yaml": `decisions:
  - id: TD-001
    title: Relational storage for reservations
    status: accepted
    date: "2026-12-01"
    context: Overlap checks need transactional guarantees.
    decision: Store reservations in PostgreSQL with an exclusion constraint per equipment item.
    alternatives: [document store]
    consequences: [requires a managed PostgreSQL instance]
`,
	"architecture/quality-attributes.yaml": `attributes:
  - name: booking-latency
    description: Time to confirm or reject a reservation request.
    target: p95 < 300 ms at 50 concurrent users
    priority: high
    rationale: Staff book while standing at the equipment.
`,
	"architecture/constraints.yaml": `constraints:
  - name: team-size
    type: team
    description: Two engineers maintain the service.
    impact: Prefer one deployable API over several services.
`,
	"architecture/glossary.yaml": `terms:
  - term: Reservation
    meaning: A time slot during which one staff member holds one equipment item.
`,
}

const fd011ReservationsContext = `# Bounded context for the brief
name: reservations
responsibilities:
  - accept, cancel and list equipment reservations
  - reject overlapping slots for the same equipment
interfaces:
  - with: web-client
    protocol: http
    contract: openapi/reservations.yaml
    direction: inbound
`

const fd011FullFD = `# FD-901: Equipment reservation

## Problem
Staff double book shared lab equipment.

## Scope
The reservation API, its storage and the web client booking flow.

## Architecture

` + "```mermaid\nflowchart LR\n  Client[Web client] -->|http| API[Reservation API] --> DB[(PostgreSQL)]\n```" + `

## Interfaces
POST /reservations, DELETE /reservations/{id}, GET /reservations?equipment=.

## Constraints
No double booking; two-engineer team.

## Tests
Overlap rejection, cancellation, p95 latency.

## Acceptance
All overlapping requests are rejected with 409.

## Context
.forgia/architecture/system-context.yaml, .forgia/contexts/reservations.yaml

## Constitution check
Spec first; fail-closed gates; Work Log mandatory.
`

const fd011FullSDD = `# SDD-001: Reservation API

## Scope
Implement create/cancel/list reservations with overlap rejection.

## Interfaces

` + "```mermaid\nsequenceDiagram\n  Client->>API: POST /reservations\n  API->>DB: INSERT (exclusion constraint)\n  DB-->>API: ok or conflict\n  API-->>Client: 201 or 409\n```" + `

## Constraints
Go 1.25; PostgreSQL; no new services.

## Test Requirements
Integration test: two overlapping bookings yield one 201 and one 409.

## Acceptance Criteria
- [ ] Overlapping slots are rejected.
- [ ] p95 < 300 ms at 50 concurrent users.

## Context

- ` + "`.forgia/architecture/system-context.yaml`" + `
- ` + "`.forgia/contexts/reservations.yaml`" + `

## Constitution Check
- [ ] Approved FD recorded; Work Log completed.

## Work Log

### Agent
- Executor: not started

### Decisions
- none yet
`

func (c *fd011Client) notify(method string) {
	c.t.Helper()
	if err := c.stdin.Encode(map[string]any{"jsonrpc": "2.0", "method": method}); err != nil {
		c.t.Fatalf("notify: %v", err)
	}
}

// toolAsync sends a tools/call now and returns a waiter for its response, so
// two separate server processes can be raced.
func (c *fd011Client) toolAsync(name string, args map[string]any) func() (map[string]any, bool) {
	c.t.Helper()
	c.nextID++
	id := c.nextID
	if err := c.stdin.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}}); err != nil {
		c.t.Fatalf("send: %v", err)
	}
	return func() (map[string]any, bool) {
		c.t.Helper()
		return c.readTool(name, id)
	}
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any         { l, _ := v.([]any); return l }
func diskRevision(t *testing.T, project, rel string) string {
	return fileHash(t, filepath.Join(project, rel))
}

func slotsByPath(t *testing.T, set map[string]any) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, a := range asList(set["artifacts"]) {
		m := asMap(a)
		out[m["path"].(string)] = m
	}
	return out
}

func parseYAML(t *testing.T, content any) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal([]byte(content.(string)), &m); err != nil {
		t.Fatalf("authored content is not YAML: %v", err)
	}
	return m
}

func TestFD011ArchitectureHandoffEndToEnd(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir() // deliberately has no .forgia
	cwd := t.TempDir()

	c1 := startAuthoring(t, env, cwd, "--project-root", project, "--authoring")
	if init := c1.rpc("initialize", nil); init["error"] != nil {
		t.Fatalf("initialize: %v", init)
	}
	c1.notify("notifications/initialized")
	ping := c1.rpc("ping", nil) // the next frame must be ping's: notifications get no response
	if ping["error"] != nil || ping["id"] != float64(c1.nextID) {
		t.Fatalf("ping after notification: %v", ping)
	}
	// Catalog: the 15 v0.8 native tools plus the five contract tools (20); unknown/ordinary-only tools are protocol errors.
	var names []string
	for _, x := range asList(asMap(c1.rpc("tools/list", nil)["result"])["tools"]) {
		names = append(names, asMap(x)["name"].(string))
	}
	for _, want := range []string{"forgia_vault_architecture_get", "forgia_vault_architecture_write", "forgia_vault_context_get", "forgia_vault_context_write"} {
		if !strings.Contains(" "+strings.Join(names, " ")+" ", " "+want+" ") {
			t.Errorf("catalog lacks %s: %v", want, names)
		}
	}
	if len(names) != 20 {
		t.Errorf("catalog size %d: %v", len(names), names)
	}
	if resp := c1.rpc("tools/call", map[string]any{"name": "forgia_vault_status", "arguments": map[string]any{}}); resp["error"] == nil {
		t.Errorf("ordinary-only tool served in authoring mode: %v", resp)
	}

	// 1. native init
	if r := c1.mustTool("forgia_vault_init", map[string]any{"project_name": "Equipment Reservation", "document_language": "en"}); r["created"] != true {
		t.Fatalf("init: %v", r)
	}

	// 2. real rules and templates, recorded with their revisions.
	ctxRead := c1.mustTool("forgia_vault_authoring_context", map[string]any{"kind": "architecture"})
	sourceRevisions := map[string]string{}
	for _, d := range asList(ctxRead["documents"]) {
		m := asMap(d)
		p, rev := m["path"].(string), m["revision"].(string)
		sourceRevisions[p] = rev
		if rev != diskRevision(t, project, p) {
			t.Errorf("context revision of %s differs from disk", p)
		}
	}
	for _, must := range []string{".forgia/constitution.md", ".forgia/guardrails/deny.toml", ".forgia/architecture/system-context.yaml", ".forgia/contexts/_template.yaml"} {
		if sourceRevisions[must] == "" {
			t.Errorf("authoring context lacks %s", must)
		}
	}

	// 3. templates -> authored architecture + context.
	arch := c1.mustTool("forgia_vault_architecture_get", map[string]any{})
	if arch["conflict"] != false || len(asList(arch["legacy"])) != 0 {
		t.Fatalf("fresh vault: %v", arch)
	}
	slots := slotsByPath(t, arch)
	var order []string
	for _, a := range asList(arch["artifacts"]) {
		order = append(order, asMap(a)["path"].(string))
	}
	if !sort.StringsAreSorted(order) || len(order) != 6 {
		t.Fatalf("architecture order: %v", order)
	}
	written := map[string]string{}
	for _, rel := range order {
		slot := slots[rel]
		if slot["state"] != "template" || slot["revision"] != diskRevision(t, project, ".forgia/"+rel) {
			t.Fatalf("%s: %v", rel, slot)
		}
		w := c1.mustTool("forgia_vault_architecture_write", map[string]any{
			"path": rel, "content": fd011Architecture[rel], "expected_revision": slot["revision"], "mode": "initialize"})
		if w["created"] != false || w["path"] != rel {
			t.Fatalf("write %s: %v", rel, w)
		}
		written[rel] = w["revision"].(string)
		if w["revision"] != diskRevision(t, project, ".forgia/"+rel) {
			t.Fatalf("%s: returned revision is not the disk hash", rel)
		}
		if b, _ := os.ReadFile(filepath.Join(project, ".forgia", rel)); string(b) != fd011Architecture[rel] {
			t.Fatalf("%s: stored bytes differ from authored content", rel)
		}
	}
	cw := c1.mustTool("forgia_vault_context_write", map[string]any{
		"name": "reservations", "content": fd011ReservationsContext, "expected_revision": "absent", "mode": "initialize"})
	if cw["created"] != true || cw["path"] != "contexts/reservations.yaml" || cw["revision"] != diskRevision(t, project, ".forgia/contexts/reservations.yaml") {
		t.Fatalf("context write: %v", cw)
	}

	// Authored readback: states, exact bytes and the facts of the brief.
	arch = c1.mustTool("forgia_vault_architecture_get", map[string]any{})
	for rel, s := range slotsByPath(t, arch) {
		if s["state"] != "authored" || s["content"] != fd011Architecture[rel] || s["revision"] != written[rel] {
			t.Errorf("readback %s: state=%v", rel, s["state"])
		}
	}
	slots = slotsByPath(t, arch)
	sys := parseYAML(t, slots["architecture/system-context.yaml"]["content"])
	if sys["name"] != "Equipment Reservation Service" || len(asList(sys["actors"])) != 1 {
		t.Errorf("system: %v", sys)
	}
	if cs := asList(parseYAML(t, slots["architecture/containers.yaml"]["content"])["containers"]); len(cs) != 3 {
		t.Errorf("client/API/storage boundary missing: %v", cs)
	}
	if d := asList(parseYAML(t, slots["architecture/technology-decisions.yaml"]["content"])["decisions"]); len(d) != 1 || !strings.Contains(fmt.Sprint(d[0]), "PostgreSQL") {
		t.Errorf("decision: %v", d)
	}
	if q := asList(parseYAML(t, slots["architecture/quality-attributes.yaml"]["content"])["attributes"]); len(q) != 1 || !strings.Contains(fmt.Sprint(q[0]), "p95 < 300 ms") {
		t.Errorf("quality attribute: %v", q)
	}
	if k := parseYAML(t, slots["architecture/constraints.yaml"]["content"])["constraints"]; !strings.Contains(fmt.Sprint(k), "Two engineers") {
		t.Errorf("constraint: %v", k)
	}
	if g := parseYAML(t, slots["architecture/glossary.yaml"]["content"])["terms"]; !strings.Contains(fmt.Sprint(g), "Reservation") {
		t.Errorf("glossary: %v", g)
	}
	ctxGet := c1.mustTool("forgia_vault_context_get", map[string]any{"name": "reservations"})
	rc := parseYAML(t, asMap(asList(ctxGet["artifacts"])[0])["content"])
	if rc["name"] != "reservations" || !strings.Contains(fmt.Sprint(rc["responsibilities"]), "overlapping") ||
		!strings.Contains(fmt.Sprint(rc["interfaces"]), "openapi/reservations.yaml") {
		t.Errorf("context facts: %v", rc)
	}
	// authoring_context now serves the authored YAML, not the empty templates.
	ctxNow := c1.mustTool("forgia_vault_authoring_context", map[string]any{"kind": "architecture"})
	seen := map[string]string{}
	for _, d := range asList(ctxNow["documents"]) {
		m := asMap(d)
		seen[m["path"].(string)] = m["content"].(string)
	}
	if seen[".forgia/architecture/system-context.yaml"] != fd011Architecture["architecture/system-context.yaml"] ||
		seen[".forgia/contexts/reservations.yaml"] != fd011ReservationsContext {
		t.Fatal("authoring_context does not return the current authored YAML")
	}

	// 4. FD with explicit ID, review, 5. SDD, validation.
	fd := c1.mustTool("forgia_vault_fd_create", map[string]any{"id": "FD-901", "title": "Equipment reservation", "body": fd011FullFD, "author": "fixture"})
	if fd["body"] != fd011FullFD || fd["revision"] != diskRevision(t, project, fd["path"].(string)) {
		t.Fatalf("fd: %v", fd["path"])
	}
	reviewed := c1.mustTool("forgia_vault_fd_update", map[string]any{"id": "FD-901", "expected_revision": fd["revision"],
		"status": "approved", "reviewed": true, "reviewer": "SYNTHETIC test fixture - not a real review"})
	sdd := c1.mustTool("forgia_vault_sdd_create", map[string]any{"fd": "FD-901", "title": "Reservation API", "body": fd011FullSDD})
	if sdd["id"] != "SDD-001" || sdd["body"] != fd011FullSDD || sdd["revision"] != diskRevision(t, project, sdd["path"].(string)) {
		t.Fatalf("sdd: %v", sdd)
	}
	val := c1.mustTool("forgia_vault_validate", map[string]any{"fd": "FD-901"})
	if f := asMap(asList(val["files"])[0]); f["valid"] != true || f["revision"] != sdd["revision"] {
		t.Fatalf("validate: %v", val)
	}
	c1.close()

	// 6. A second client reconnects and continues from actual revisions.
	c2 := startAuthoring(t, env, cwd, "--project-root", project, "--authoring")
	c2.rpc("initialize", nil)
	arch2 := slotsByPath(t, c2.mustTool("forgia_vault_architecture_get", map[string]any{}))
	for rel, rev := range written {
		if arch2[rel]["revision"] != rev || arch2[rel]["content"] != fd011Architecture[rel] {
			t.Errorf("second client sees different %s", rel)
		}
	}
	got := c2.mustTool("forgia_vault_sdd_get", map[string]any{"fd": "FD-901", "id": "SDD-001"})
	if got["revision"] != sdd["revision"] || got["body"] != fd011FullSDD {
		t.Fatalf("second client sdd_get: %v", got)
	}
	fdNow := c2.mustTool("forgia_vault_fd_get", map[string]any{"id": "FD-901"})
	if fdNow["revision"] != reviewed["revision"] {
		t.Fatal("second client sees a different FD revision")
	}
	// No silent model switch or invented approval: only what was recorded.
	fm := asMap(fdNow["frontmatter"])
	if fm["reviewer"] != "SYNTHETIC test fixture - not a real review" || fm["status"] != "approved" {
		t.Errorf("fd frontmatter: %v", fm)
	}
	if sf := asMap(got["frontmatter"]); sf["agent"] != nil && sf["agent"] != "" || sf["assigned_to"] != nil && sf["assigned_to"] != "" {
		t.Errorf("an executor was invented: %v", sf)
	}
	logBody := strings.Replace(fd011FullSDD, "- Executor: not started", "- Executor: second selected client (identity supplied by the client)", 1)
	upd := c2.mustTool("forgia_vault_sdd_update", map[string]any{"fd": "FD-901", "id": "SDD-001", "expected_revision": got["revision"], "body": logBody})
	if upd["revision"] != diskRevision(t, project, sdd["path"].(string)) || upd["body"] != logBody {
		t.Fatalf("work log update: %v", upd)
	}
	before := diskRevision(t, project, sdd["path"].(string))
	if code := c2.errCode("forgia_vault_sdd_update", map[string]any{"fd": "FD-901", "id": "SDD-001", "expected_revision": got["revision"], "body": "# stale\n"}); code != "conflict" {
		t.Fatalf("stale revision code %s", code)
	}
	if code := c2.errCode("forgia_vault_sdd_create", map[string]any{"fd": "FD-901", "id": "SDD-001", "title": "Replay", "body": fd011FullSDD}); code != "conflict" {
		t.Fatalf("replayed create code %s", code)
	}
	if diskRevision(t, project, sdd["path"].(string)) != before {
		t.Fatal("rejected requests changed the SDD")
	}
	entries, _ := os.ReadDir(filepath.Join(project, ".forgia/sdd/FD-901"))
	if len(entries) != 1 {
		t.Fatalf("duplicate task documents: %v", entries)
	}
	// An old architecture revision is rejected too, with the file untouched.
	staleArch := c2.errCode("forgia_vault_architecture_write", map[string]any{
		"path": "architecture/glossary.yaml", "content": fd011Architecture["architecture/glossary.yaml"], "expected_revision": sourceRevisions[".forgia/architecture/glossary.yaml"], "mode": "update"})
	if staleArch != "conflict" {
		t.Fatalf("stale architecture revision code %s", staleArch)
	}
	c2.close()

	assertNoSentinelCalls(t, marker)
	for _, c := range []*fd011Client{c1, c2} {
		if strings.Contains(c.stdout.String(), "level=") {
			t.Error("stdout must carry protocol frames only")
		}
		if !strings.Contains(c.stderr.String(), "level=") && c.stderr.Len() == 0 {
			t.Log("server wrote no diagnostics to stderr")
		}
	}
	entriesRoot, _ := os.ReadDir(project)
	for _, e := range entriesRoot {
		if e.Name() != ".forgia" {
			t.Errorf("artifact outside the vault: %s", e.Name())
		}
	}
	if left, _ := os.ReadDir(cwd); len(left) != 0 {
		t.Errorf("process cwd was written: %v", left)
	}
}

// Two server processes bound to one root race from the same revision: exactly
// one commits, the other gets a conflict, and the document stays one intact YAML.
func TestFD011ConcurrentProcessesSingleWinner(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	a := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	b := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	a.mustTool("forgia_vault_init", map[string]any{"project_name": "Race", "document_language": "en"})
	const rel = "architecture/glossary.yaml"
	rev := slotsByPath(t, a.mustTool("forgia_vault_architecture_get", map[string]any{}))[rel]["revision"].(string)

	for round := 0; round < 6; round++ {
		docA := fmt.Sprintf("terms:\n  - term: A%d\n    meaning: written by server A\n", round)
		docB := fmt.Sprintf("terms:\n  - term: B%d\n    meaning: written by server B\n", round)
		mode := "update"
		if round == 0 {
			mode = "initialize" // template -> authored
		}
		wa := a.toolAsync("forgia_vault_architecture_write", map[string]any{"path": rel, "content": docA, "expected_revision": rev, "mode": mode})
		wb := b.toolAsync("forgia_vault_architecture_write", map[string]any{"path": rel, "content": docB, "expected_revision": rev, "mode": mode})
		ra, errA := wa()
		rb, errB := wb()
		if errA == errB {
			t.Fatalf("round %d: want exactly one winner, got A=%v B=%v", round, ra, rb)
		}
		winner, loser, want := ra, rb, docA
		if errA {
			winner, loser, want = rb, ra, docB
		}
		if asMap(loser["error"])["code"] != "conflict" {
			t.Fatalf("round %d: loser: %v", round, loser)
		}
		disk, _ := os.ReadFile(filepath.Join(project, ".forgia", rel))
		if string(disk) != want || winner["revision"] != fileHash(t, filepath.Join(project, ".forgia", rel)) {
			t.Fatalf("round %d: final document is not exactly the winner's", round)
		}
		var parsed map[string]any
		if err := yaml.Unmarshal(disk, &parsed); err != nil {
			t.Fatalf("round %d: final YAML is not intact: %v", round, err)
		}
		rev = winner["revision"].(string)
	}

	// Two servers initializing the same absent context: one creates, one conflicts.
	ctxDoc := "name: race\nresponsibilities: [x]\n"
	wa := a.toolAsync("forgia_vault_context_write", map[string]any{"name": "race", "content": ctxDoc, "expected_revision": "absent", "mode": "initialize"})
	wb := b.toolAsync("forgia_vault_context_write", map[string]any{"name": "race", "content": ctxDoc, "expected_revision": "absent", "mode": "initialize"})
	ra, errA := wa()
	rb, errB := wb()
	if errA == errB {
		t.Fatalf("context race: A=%v B=%v", ra, rb)
	}
	assertNoSentinelCalls(t, marker)
}

// Unsafe or stale requests through the real binary leave every byte unchanged.
func TestFD011ArchitectureSafetyOverBinary(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	c := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Safety", "document_language": "en"})
	vaultDir := filepath.Join(project, ".forgia")
	const rel = "architecture/constraints.yaml"
	rev := diskRevision(t, project, ".forgia/"+rel)
	good := fd011Architecture[rel]

	// Wrong path, bad names, bad modes, bad content: invalid_input and no change.
	for name, args := range map[string]map[string]any{
		"legacy file name": {"path": "architecture/system.yaml", "content": good, "expected_revision": rev, "mode": "update"},
		"traversal":        {"path": "architecture/../constitution.md", "content": good, "expected_revision": rev, "mode": "update"},
		"bad mode":         {"path": rel, "content": good, "expected_revision": rev, "mode": "replace"},
		"duplicate key":    {"path": rel, "content": "constraints: []\nconstraints: []\n", "expected_revision": rev, "mode": "update"},
		"wrong type":       {"path": rel, "content": "constraints: oops\n", "expected_revision": rev, "mode": "update"},
		"unknown argument": {"path": rel, "content": good, "expected_revision": rev, "mode": "update", "force": true},
	} {
		if code := c.errCode("forgia_vault_architecture_write", args); code != "invalid_input" {
			t.Errorf("%s: code %s", name, code)
		}
	}
	if code := c.errCode("forgia_vault_context_write", map[string]any{"name": "../evil", "content": "name: x\nresponsibilities: []\n", "expected_revision": "absent", "mode": "initialize"}); code != "invalid_input" {
		t.Errorf("traversal context: %s", code)
	}
	if code := c.errCode("forgia_vault_context_write", map[string]any{"name": "billing", "content": "name: other\nresponsibilities: []\n", "expected_revision": "absent", "mode": "initialize"}); code != "invalid_input" {
		t.Errorf("name mismatch: %s", code)
	}
	if code := c.errCode("forgia_vault_architecture_write", map[string]any{"path": rel, "content": good, "expected_revision": strings.Repeat("0", 64), "mode": "update"}); code != "conflict" {
		t.Errorf("stale: %s", code)
	}
	if diskRevision(t, project, ".forgia/"+rel) != rev {
		t.Fatal("refused requests changed the architecture file")
	}

	// Legacy data blocks writes and is reported, never migrated.
	legacy := filepath.Join(vaultDir, "architecture/system.yaml")
	writeFile(t, legacy, "system_context:\n  name: Old\n")
	legacyRev := fileHash(t, legacy)
	got := c.mustTool("forgia_vault_architecture_get", map[string]any{})
	if got["conflict"] != true || asMap(asList(got["legacy"])[0])["path"] != "architecture/system.yaml" || asMap(asList(got["legacy"])[0])["revision"] != legacyRev {
		t.Fatalf("legacy report: %v", got)
	}
	if code := c.errCode("forgia_vault_architecture_write", map[string]any{"path": rel, "content": good, "expected_revision": rev, "mode": "update"}); code != "conflict" {
		t.Errorf("legacy conflict write: %s", code)
	}
	if code := c.errCode("forgia_vault_context_write", map[string]any{"name": "reservations", "content": fd011ReservationsContext, "expected_revision": "absent", "mode": "initialize"}); code != "conflict" {
		t.Errorf("legacy conflict context write: %s", code)
	}
	if fileHash(t, legacy) != legacyRev || diskRevision(t, project, ".forgia/"+rel) != rev {
		t.Fatal("legacy conflict changed files")
	}
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}

	// The actual deny policy applies to the real path, per request.
	policy := filepath.Join(vaultDir, "guardrails/deny.toml")
	orig, _ := os.ReadFile(policy)
	writeFile(t, policy, "[write]\npatterns = [\".forgia/architecture/constraints.yaml\"]\n")
	if code := c.errCode("forgia_vault_architecture_write", map[string]any{"path": rel, "content": good, "expected_revision": rev, "mode": "update"}); code != "policy_denied" {
		t.Errorf("denied write: %s", code)
	}
	writeFile(t, policy, "[read]\npatterns = [\".forgia/architecture/glossary.yaml\"]\n")
	if code := c.errCode("forgia_vault_architecture_get", map[string]any{}); code != "policy_denied" {
		t.Errorf("denied read: %s", code)
	}
	if err := os.WriteFile(policy, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	// A symlink in the slot's place is rejected; its target is untouched.
	outside := filepath.Join(t.TempDir(), "outside.yaml")
	writeFile(t, outside, "constraints: []\n")
	slotPath := filepath.Join(vaultDir, rel)
	if err := os.Remove(slotPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, slotPath); err != nil {
		t.Fatal(err)
	}
	if code := c.errCode("forgia_vault_architecture_write", map[string]any{"path": rel, "content": good, "expected_revision": "absent", "mode": "update"}); code == "" {
		t.Error("symlink write accepted")
	}
	if b, _ := os.ReadFile(outside); string(b) != "constraints: []\n" {
		t.Fatal("symlink target modified")
	}
	assertNoSentinelCalls(t, marker)
}

// Ordinary mode is public behavior too: the actual policy gates startup and
// duplicate identities conflict while every candidate path stays listed.
func TestFD011OrdinaryModeDuplicateIdentitiesThroughBinary(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	setupMinimalVault(t, project) // valid comment-only policy
	writeFile(t, filepath.Join(project, ".forgia/fd/FD-777-first.md"), "---\nid: \"FD-777\"\ntitle: First\nstatus: planned\n---\nbody one\n")
	writeFile(t, filepath.Join(project, ".forgia/fd/FD-777-second.md"), "---\nid: \"FD-777\"\ntitle: Second\nstatus: planned\n---\nbody two\n")
	c := startAuthoring(t, env, project) // no flags: ordinary current-directory mode
	c.rpc("initialize", nil)
	if code := c.errCode("forgia_vault_fd_get", map[string]any{"id": "FD-777"}); code != "conflict" {
		t.Fatalf("duplicate fd_get: %s", code)
	}
	list := c.mustTool("forgia_vault_fd_list", map[string]any{})
	paths := map[string]bool{}
	for _, it := range asList(list["fds"]) {
		m := asMap(it)
		if m["ambiguous_id"] != true {
			t.Errorf("not flagged ambiguous: %v", m)
		}
		paths[m["path"].(string)] = true
	}
	if len(paths) != 2 {
		t.Fatalf("list must preserve both conflicting paths: %v", list)
	}
	assertNoSentinelCalls(t, marker)
}

// Review-correction regressions through the real binary: each request must be
// refused with an explicit error code and no byte may change.
func TestFD011ArchitectureReviewRegressionsOverBinary(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	c := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Review", "document_language": "en"})
	const rel = "architecture/containers.yaml"
	file := filepath.Join(project, ".forgia", rel)
	rev := fileHash(t, file)
	write := func(content string) string {
		return c.errCode("forgia_vault_architecture_write", map[string]any{"path": rel, "content": content, "expected_revision": rev, "mode": "update"})
	}

	if code := write("x: &bad {name: 42}\ncontainers:\n  - {<<: *bad}\n"); code != "invalid_input" {
		t.Errorf("merge bypass: %s", code)
	}
	var hostile strings.Builder
	hostile.WriteString("x_shared: &s\n")
	for i := 0; i < 600; i++ {
		hostile.WriteString("  - {name: n}\n")
	}
	hostile.WriteString("containers:\n")
	for i := 0; i < 300; i++ {
		hostile.WriteString("  - {name: c, ports: *s}\n")
	}
	start := time.Now()
	if code := write(hostile.String()); code != "invalid_input" {
		t.Errorf("alias expansion: %s", code)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("bounded rejection was slow")
	}
	if fileHash(t, file) != rev {
		t.Fatal("refused content changed the file")
	}

	// Wide shared mapping: few shape entries but ~200k key scans.
	var wide strings.Builder
	wide.WriteString("x_wide: &w\n  name: actor\n")
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&wide, "  k%d: v\n", i)
	}
	wide.WriteString("containers:\n")
	for i := 0; i < 200; i++ {
		wide.WriteString("  - *w\n")
	}
	if code := write(wide.String()); code != "invalid_input" {
		t.Errorf("wide mapping reuse: %s", code)
	}
	if fileHash(t, file) != rev {
		t.Fatal("wide mapping rejection changed the file")
	}

	legacy := filepath.Join(project, ".forgia/architecture/system.yaml")
	for _, bad := range []string{"broken: [unfinished", "name: \xff\n"} {
		writeFile(t, legacy, bad)
		legacyRev := fileHash(t, legacy)
		if code := c.errCode("forgia_vault_architecture_get", map[string]any{}); code != "unsupported_format" {
			t.Errorf("corrupt legacy read %q: %s", bad, code)
		}
		if code := c.errCode("forgia_vault_context_get", map[string]any{}); code != "unsupported_format" {
			t.Errorf("corrupt legacy context read: %s", code)
		}
		if code := write(fd011Architecture[rel]); code != "unsupported_format" {
			t.Errorf("write with corrupt legacy: %s", code)
		}
		if fileHash(t, legacy) != legacyRev || fileHash(t, file) != rev {
			t.Fatal("corrupt legacy handling changed bytes")
		}
	}
	writeFile(t, legacy, "system_context:\n  name: Old\n")
	if got := c.mustTool("forgia_vault_architecture_get", map[string]any{}); got["conflict"] != true {
		t.Errorf("valid legacy must still conflict: %v", got)
	}
	if code := write(fd011Architecture[rel]); code != "conflict" {
		t.Errorf("valid legacy write: %s", code)
	}
	assertNoSentinelCalls(t, marker)
}
