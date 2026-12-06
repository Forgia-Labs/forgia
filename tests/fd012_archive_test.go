//go:build unix

package e2e

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// E2E-A of FD-012 SDD-006, the release instruction: an archived FD or SDD is
// located and read by identity and revision and through release indexes, from
// new MCP processes, after rotation and after interrupted transactions were
// recovered. Only built binaries are used.

// refOf resolves identity through the CLI and returns identity@revision.
func (w *archWorld) refOf(identity string) string {
	w.t.Helper()
	r := w.ok("archive", "resolve", identity, "--json")
	return r["identity"].(string) + "@" + r["item_revision"].(string)
}

func detailRule(d map[string]any) string {
	e, _ := d["error"].(map[string]any)
	ds, _ := e["details"].([]any)
	if len(ds) == 0 {
		return ""
	}
	return ds[0].(map[string]any)["rule"].(string)
}

// itemFiles returns the files of ref from a transcript.
func itemFiles(t *testing.T, reads archReads, ref string) []archivedFile {
	t.Helper()
	var res map[string]any
	if err := json.Unmarshal([]byte(reads["resolve "+ref]), &res); err != nil {
		t.Fatal(err)
	}
	var out []archivedFile
	for _, f := range res["files"].([]any) {
		m := f.(map[string]any)
		out = append(out, archivedFile{m["logical_path"].(string), m["sha256"].(string)})
	}
	return out
}

func contentOf(t *testing.T, reads archReads, ref, path string) []byte {
	t.Helper()
	var g map[string]any
	if err := json.Unmarshal([]byte(reads["get "+ref+" "+path]), &g); err != nil {
		t.Fatal(err)
	}
	return mcpContent(t, g)
}

// assertTreeEquals checks that dir holds exactly the files of the items, byte
// equal to the archive_get content and to the catalog digest.
func assertExtracted(t *testing.T, dir string, reads archReads, refs ...string) {
	t.Helper()
	want := map[string]string{}
	for _, ref := range refs {
		rev := ref[strings.Index(ref, "@")+1:]
		for _, f := range itemFiles(t, reads, ref) {
			want[filepath.Join(rev, filepath.FromSlash(f.path))] = ref + "\x00" + f.path + "\x00" + f.sha256
		}
	}
	got := map[string]bool{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		got[rel] = true
		spec, ok := want[rel]
		if !ok {
			t.Errorf("unexpected extracted file %s", rel)
			return nil
		}
		parts := strings.Split(spec, "\x00")
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(b, contentOf(t, reads, parts[0], parts[1])) || sha256Hex(b) != parts[2] {
			t.Errorf("extracted %s differs from archive_get or the catalog digest", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel := range want {
		if !got[rel] {
			t.Errorf("missing extracted file %s", rel)
		}
	}
}

// assertReadOnly runs fn, which reads the archive through new processes, and
// requires that the whole project tree (including .forgia/archive) is
// byte-for-byte and mode-for-mode what it was before.
func assertReadOnly(t *testing.T, w *archWorld, label string, fn func()) {
	t.Helper()
	before := treeSnapshot(t, w.project)
	fn()
	if after := treeSnapshot(t, w.project); after != before {
		t.Fatalf("%s: the reads changed the project tree", label)
	}
}

// assertRuleSet requires the distinct rules of a failure to be exactly want.
func assertRuleSet(t *testing.T, label string, got map[string]any, want ...string) {
	t.Helper()
	have := slices.Compact(slices.Sorted(slices.Values(rulesOf(got))))
	if !slices.Equal(have, slices.Sorted(slices.Values(want))) {
		t.Fatalf("%s: rules %v, want %v", label, have, want)
	}
}

// mcpCallRead reads one file through a new coordinator process.
func (w *archWorld) mcpCallRead(t *testing.T, ref, path string) map[string]any {
	t.Helper()
	c := w.newMCP()
	defer c.close()
	g, isErr := w.mcpCall(c, "7b", "archive_get", map[string]any{"ref": ref, "path": path})
	if isErr {
		t.Fatalf("archive_get %s %s: %v", ref, path, g)
	}
	return g
}

// retiredCount asserts that verify reports exactly as many retired entries as
// retired/ holds, and at least one.
func retiredCount(t *testing.T, w *archWorld, label string) {
	t.Helper()
	v := w.ok("archive", "verify", "--deep", "--json")
	counts, _ := v["counts"].(map[string]any)
	n := len(listDir(t, w.path(".forgia", "archive", "retired")))
	if v["verified"] != true || n == 0 || counts["retired"] != float64(n) {
		t.Fatalf("%s: verify --deep: verified %v, counts.retired %v, retired/ holds %d", label, v["verified"], counts["retired"], n)
	}
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func countSuffix(names []string, suffix string) int {
	n := 0
	for _, s := range names {
		if strings.HasSuffix(s, suffix) {
			n++
		}
	}
	return n
}

func TestFD012ArchiveEndToEnd(t *testing.T) {
	w := newArchWorld(t)
	archSetup(t, w)
	w.rec.flush("setup")

	sdd1, sdd2, fdID, l1 := "sdd:"+archFD+"/"+archSDD1, "sdd:"+archFD+"/"+archSDD2, "fd:"+archFD, "legacy-fd:"+archL1

	// ---- (1) archive with prune ----
	w.rec.section("1 archive with prune")
	pk := w.ok("archive", "pack", sdd1, sdd2, fdID, l1, "--prune", "--json")
	if pk["state"] != "done" || pk["written"] != true || pk["prune"] != true {
		t.Fatalf("pack: %v", pk)
	}
	for txn, st := range w.journals() {
		if st != "done" {
			t.Fatalf("journal %s is %s", txn, st)
		}
	}
	if w.exists(".forgia", "fd", archFD) || len(w.activeFiles(archL1)) != 0 || w.exists(".forgia", "sdd", archL1) {
		t.Fatalf("active files of the archived items remain: %v", w.activeFiles(archL1))
	}
	st := w.plain("status")
	if st.code != 0 || !strings.Contains(st.stdout, "Archived: 1 FDs, 2 SDDs, 1 legacy FDs (4 item revisions)") {
		t.Fatalf("status: %d %q", st.code, st.stdout)
	}
	c := w.newMCP()
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"fd_get", map[string]any{"id": archFD}},
		{"sdd_get", map[string]any{"fd": archFD, "id": archSDD1}},
		{"contract_get", map[string]any{"kind": "fd", "id": archFD}},
		{"lifecycle_get", map[string]any{"kind": "fd", "id": archFD}},
	} {
		d, isErr := w.mcpCall(c, "1", call.tool, call.args)
		if !isErr || d["error"].(map[string]any)["code"] != "precondition_failed" || detailRule(d) != "archived" {
			t.Fatalf("%s on an archived ID: %v", call.tool, d)
		}
	}
	if got := w.fail(1, "contract", "show", archFD, "--json"); !hasRule(got, "archived") {
		t.Fatalf("contract show: %v", got)
	}
	if d, isErr := w.mcpCall(c, "1", "fd_create", map[string]any{"id": archFD, "title": "Again", "body": fd011FullFD, "author": "fixture"}); !isErr || d["error"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("fd_create of an archived ID: %v", d)
	}
	c.close()
	w.rec.flush("step1-archive")
	assertNoSentinelCalls(t, w.marker)

	// ---- (2) two releases citing the same revision ----
	w.rec.section("2 two releases")
	var refs []string
	for _, id := range []string{sdd1, sdd2, fdID, l1} {
		refs = append(refs, w.refOf(id))
	}
	rSDD1, rSDD2, rFD, rL1 := refs[0], refs[1], refs[2], refs[3]
	packBefore := w.ok("archive", "resolve", rSDD1, "--json")["files"].([]any)[0].(map[string]any)["pack"].(string)
	r1 := w.ok("archive", "release", "create", "r-1", "--summary", "First release.", rSDD1, rFD, "--json")
	r2 := w.ok("archive", "release", "create", "r-2", "--summary", "Second release.", rSDD1, rL1, "--json")
	if r1["written"] != true || r2["written"] != true {
		t.Fatalf("release create: %v %v", r1, r2)
	}
	if again := w.ok("archive", "release", "create", "r-1", "--summary", "First release.", rSDD1, rFD, "--json"); again["written"] != false {
		t.Fatalf("identical repeat: %v", again)
	}
	for _, name := range []string{"r-1", "r-2"} {
		show := w.ok("archive", "release", "show", name, "--json")
		found := false
		for _, it := range show["items"].([]any) {
			m := it.(map[string]any)
			if m["identity"] == sdd1 && m["item_revision"] == strings.TrimPrefix(rSDD1, sdd1+"@") {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s does not cite %s: %v", name, rSDD1, show)
		}
	}
	hashes := w.releaseHashes()
	if len(hashes) < 2 {
		t.Fatalf("release files: %v", hashes)
	}
	w.rec.flush("step2-releases")
	assertNoSentinelCalls(t, w.marker)

	// ---- (3) new MCP process #1 ----
	w.rec.section("3 new MCP process 1")
	releases := []string{"r-1", "r-2"}
	baseRefs := []string{rSDD1, rSDD2, rFD, rL1}
	step3Tree := treeSnapshot(t, w.project)
	p1 := w.newMCP()
	base := w.readAll(p1, "3", baseRefs, releases)
	for _, key := range []string{
		"get " + rSDD1 + " fd/" + archFD + "/sdd/" + archSDD1 + "/finalization.json",
		"get " + rFD + " fd/" + archFD + "/" + archFD + ".md",
		"get " + rL1 + " fd/" + archL1 + ".md",
		"get " + rL1 + " fd/" + archL1 + "-threat-model.md",
	} {
		if _, ok := base[key]; !ok {
			t.Errorf("the transcript lacks %q; paths: %v", key, slices.Sorted(maps.Keys(base)))
		}
	}
	// the superseded consumed snapshot of the failed attempt
	snap := ""
	for _, f := range itemFiles(t, base, rSDD1) {
		if strings.HasSuffix(f.path, "/attempts/a-1/contract/"+archSDD1+".json") {
			snap = f.path
		}
	}
	if snap == "" {
		t.Fatalf("the superseded consumed snapshot is not in the item: %v", itemFiles(t, base, rSDD1))
	}
	if g, isErr := w.mcpCall(p1, "3", "archive_get", map[string]any{"ref": rSDD1, "path": snap}); isErr || g["sha256"] != sha256Hex(mcpContent(t, g)) {
		t.Fatalf("superseded snapshot: %v", g)
	}
	rel1, _ := w.mcpCall(p1, "3", "archive_resolve", map[string]any{"release": "r-1"})
	if rel1["items_resolved"] != float64(2) {
		t.Fatalf("release r-1 resolve: %v", rel1)
	}
	p1.close()
	ex := w.newMCP("--role", "executor")
	names := toolNames(t, ex)
	for _, n := range []string{"forgia_vault_archive_get", "forgia_vault_release_get"} {
		if !slices.Contains(names, n) {
			t.Errorf("executor lacks %s", n)
		}
	}
	for _, n := range []string{"forgia_vault_archive_resolve", "forgia_vault_contract_update", "forgia_vault_lifecycle_set", "forgia_vault_attempt_open", "forgia_vault_attempt_decide", "forgia_vault_sdd_finalize", "forgia_vault_fd_create", "forgia_vault_fd_update"} {
		if slices.Contains(names, n) {
			t.Errorf("executor sees %s", n)
		}
	}
	w.rec.add("executor tools: %v", slices.DeleteFunc(slices.Clone(names), func(s string) bool { return !strings.Contains(s, "archive") && !strings.Contains(s, "release") }))
	// the executor role reads too: archive_get and release_get through it
	for _, f := range itemFiles(t, base, rFD) {
		g, isErr := w.mcpCall(ex, "3-executor", "archive_get", map[string]any{"ref": rFD, "path": f.path})
		if isErr || g["sha256"] != f.sha256 || sha256Hex(mcpContent(t, g)) != f.sha256 {
			t.Fatalf("executor archive_get %s: %v", f.path, g)
		}
		break
	}
	if g, isErr := w.mcpCall(ex, "3-executor", "release_get", map[string]any{"name": "r-1"}); isErr || canon(g) != base["release_get r-1"] {
		t.Fatalf("executor release_get: %v", g)
	}
	ex.close()
	if treeSnapshot(t, w.project) != step3Tree {
		t.Fatal("step 3: the new processes' reads changed the project tree")
	}
	w.rec.flush("step3-mcp1")

	// ---- (4) rotation ----
	w.rec.section("4 rotation")
	w.ok("archive", "pack", "legacy-fd:"+archL2, "--prune", "--json")
	rp := w.ok("archive", "repack", "--all", "--json")
	if rp["written"] != true || len(rp["sources"].([]any)) < 2 {
		t.Fatalf("repack: %v", rp)
	}
	retired := w.path(".forgia", "archive", "retired")
	dirs := listDir(t, retired)
	if len(dirs) == 0 {
		t.Fatal("nothing in retired/")
	}
	retiredZips := 0
	for _, d := range dirs {
		files := listDir(t, filepath.Join(retired, d))
		retiredZips += countSuffix(files, ".zip")
		if countSuffix(files, ".zip") != countSuffix(files, ".index.json") {
			t.Fatalf("retired/%s: packs and indexes differ: %v", d, files)
		}
	}
	if retiredZips < 2 {
		t.Fatalf("retired packs: %d", retiredZips)
	}
	retiredCount(t, w, "after repack")
	if after := w.releaseHashes(); !maps.Equal(after, hashes) {
		t.Fatalf("release files changed by rotation:\n%v\n%v", hashes, after)
	}
	if packAfter := w.ok("archive", "resolve", rSDD1, "--json")["files"].([]any)[0].(map[string]any)["pack"].(string); packAfter == packBefore {
		t.Fatalf("the item is still in %s after repack", packBefore)
	}
	assertReadOnly(t, w, "step 4", func() {
		p2 := w.newMCP()
		sameReads(t, "process 2", base, w.readAll(p2, "4", baseRefs, releases))
		p2.close()
	})
	out1, out2 := filepath.Join(t.TempDir(), "by-identity"), filepath.Join(t.TempDir(), "by-release")
	w.rec.subs = append(w.rec.subs, [2]string{out1, "<out1>"}, [2]string{out2, "<out2>"})
	if e := w.ok("archive", "extract", rSDD1, "--to", out1, "--json"); e["items"] != float64(1) {
		t.Fatalf("extract: %v", e)
	}
	assertExtracted(t, out1, base, rSDD1)
	if e := w.ok("archive", "extract", "--release", "r-1", "--to", out2, "--json"); e["items"] != float64(2) {
		t.Fatalf("extract release: %v", e)
	}
	assertExtracted(t, out2, base, rSDD1, rFD)
	w.rec.flush("step4-rotation")
	assertNoSentinelCalls(t, w.marker)

	// ---- (5) interrupted transactions, killed with the crash binary ----
	w.rec.section("5 interruptions")
	xBase := map[string]archReads{}
	var xRefs []string
	afterRecovery := func(label string, identity string) {
		t.Helper()
		if identity != "" { // 5d adds no item
			xRefs = append(xRefs, w.refOf(identity))
		}
		var all archReads
		assertReadOnly(t, w, label, func() {
			c := w.newMCP()
			all = w.readAll(c, label, append(slices.Clone(baseRefs), xRefs...), releases)
			c.close()
		})
		got, xs := archReads{}, map[string]archReads{}
		for k, v := range all {
			isX := false
			for _, x := range xRefs {
				if strings.Contains(k, x) {
					if xs[x] == nil {
						xs[x] = archReads{}
					}
					xs[x][k] = v
					isX = true
				}
			}
			if !isX {
				got[k] = v
			}
		}
		sameReads(t, label+" (steps 1-4)", base, got)
		for x, reads := range xs {
			if prev, ok := xBase[x]; ok {
				sameReads(t, label+" "+x, prev, reads)
			}
			xBase[x] = reads
		}
		if after := w.releaseHashes(); !maps.Equal(after, hashes) {
			t.Fatalf("%s: release files changed", label)
		}
	}

	// (a) X1 killed after the journal reached published
	x1 := "legacy-fd:FD-X001"
	before := w.journals()
	w.killedAt("pack.published.after_journal", "archive", "pack", x1, "--prune", "--json")
	txn, state := w.newJournal(before)
	if state != "published" {
		t.Fatalf("journal %s is %s, want published", txn, state)
	}
	packs := listDir(t, w.path(".forgia", "archive", "packs"))
	if countSuffix(packs, ".zip") != countSuffix(packs, ".index.json")+1 {
		t.Fatalf("a pack without an index was expected: %v", packs)
	}
	if got := w.fail(2, "archive", "resolve", x1, "--json"); !hasRule(got, "item_not_found") {
		t.Fatalf("resolve X1: %v", got)
	}
	if got := w.fail(1, "archive", "pack", "legacy-fd:FD-X004", "--json"); !hasRule(got, "journal_unfinished") {
		t.Fatalf("pack during an unfinished journal: %v", got)
	}
	w.fail(1, "archive", "verify", "--json")
	if rc := w.ok("archive", "recover", "--json"); len(rc["journals"].([]any)) == 0 {
		t.Fatalf("recover did nothing: %v", rc)
	}
	if w.journals()[txn] != "done" || len(w.activeFiles("FD-X001")) != 0 {
		t.Fatalf("recover must roll forward: %v, files %v", w.journals()[txn], w.activeFiles("FD-X001"))
	}
	w.ok("archive", "resolve", x1, "--json")
	afterRecovery("5a", x1)

	// (b) X2 killed in the middle of the prune
	x2 := "legacy-fd:FD-X002"
	if n := len(w.activeFiles("FD-X002")); n < 2 {
		t.Fatalf("X2 needs at least 2 active files, has %d", n)
	}
	before = w.journals()
	w.killedAt("pack.prune.after_file:1", "archive", "pack", x2, "--prune", "--json")
	txn, state = w.newJournal(before)
	left := len(w.activeFiles("FD-X002"))
	if state != "committed" || left == 0 || left >= 4 {
		t.Fatalf("journal %s, %d files left", state, left)
	}
	w.ok("archive", "recover", "--json")
	if w.journals()[txn] != "done" || len(w.activeFiles("FD-X002")) != 0 {
		t.Fatalf("recover must finish the prune: %v, files %v", w.journals()[txn], w.activeFiles("FD-X002"))
	}
	afterRecovery("5b", x2)

	// (c) X3 killed right after the plan: recover aborts, the retry resolves
	x3 := "legacy-fd:FD-X003"
	before = w.journals()
	w.killedAt("pack.plan.after_journal", "archive", "pack", x3, "--json")
	txn, state = w.newJournal(before)
	if state != "planned" {
		t.Fatalf("journal is %s", state)
	}
	w.ok("archive", "recover", "--json")
	if w.journals()[txn] != "aborted" || len(w.activeFiles("FD-X003")) != 2 {
		t.Fatalf("recover must abort: %v, files %v", w.journals()[txn], w.activeFiles("FD-X003"))
	}
	if got := w.fail(2, "archive", "resolve", x3, "--json"); !hasRule(got, "item_not_found") {
		t.Fatalf("resolve X3 after abort: %v", got)
	}
	if rt := w.ok("archive", "pack", x3, "--json"); rt["written"] != true {
		t.Fatalf("retried pack: %v", rt)
	}
	w.ok("archive", "resolve", x3, "--json")
	afterRecovery("5c", x3)

	// (d) repack killed after an index moved without its pack
	before = w.journals()
	w.killedAt("repack.retire.after_index_move:1", "archive", "repack", "--all", "--json")
	txn, state = w.newJournal(before)
	if state != "retiring" {
		t.Fatalf("journal is %s", state)
	}
	w.ok("archive", "recover", "--json")
	if w.journals()[txn] != "done" {
		t.Fatalf("recover must finish the repack: %v", w.journals()[txn])
	}
	for _, d := range listDir(t, retired) {
		files := listDir(t, filepath.Join(retired, d))
		if countSuffix(files, ".zip") != countSuffix(files, ".index.json") {
			t.Fatalf("retired/%s: a pack did not follow its index: %v", d, files)
		}
	}
	retiredCount(t, w, "after the recovered repack")
	digest, states := treeSnapshot(t, w.project), w.journals()
	again := w.ok("archive", "recover", "--json")
	// terminal journals are skipped; if the report lists any it must show no
	// action and no transition
	for _, j := range again["journals"].([]any) {
		jm := j.(map[string]any)
		if acts, _ := jm["actions"].([]any); len(acts) != 0 || jm["from"] != jm["to"] {
			t.Fatalf("the second recover acted: %v", again)
		}
	}
	if len(again["journals"].([]any)) != 0 || len(again["orphans"].([]any)) != 0 {
		t.Fatalf("the second recover reports work: %v", again)
	}
	if !maps.Equal(w.journals(), states) {
		t.Fatalf("the second recover changed the journals: %v -> %v", states, w.journals())
	}
	if treeSnapshot(t, w.project) != digest {
		t.Fatal("the second recover changed the tree")
	}
	afterRecovery("5d", "")
	w.rec.flush("step5-interruptions")
	assertNoSentinelCalls(t, w.marker)

	// ---- (7) corruption through the CLI, on copies of the finished project ----
	w.rec.section("7 corruption")
	finished := t.TempDir()
	copyTreeMode(t, w.project, finished)
	newCopy := func() *archWorld {
		t.Helper()
		dir := t.TempDir()
		copyTreeMode(t, finished, dir)
		cw := &archWorld{t: t, env: w.env, marker: w.marker, project: dir, rec: w.rec}
		return cw
	}
	packsDir := func(cw *archWorld) string { return cw.path(".forgia", "archive", "packs") }
	holder := func(cw *archWorld) string { // the only pack that holds SDD-001
		t.Helper()
		var hit []string
		for _, n := range listDir(t, packsDir(cw)) {
			if strings.HasSuffix(n, ".index.json") {
				b, _ := os.ReadFile(filepath.Join(packsDir(cw), n))
				if bytes.Contains(b, []byte(strings.TrimPrefix(rSDD1, sdd1+"@")+"/")) {
					hit = append(hit, strings.TrimSuffix(n, ".index.json"))
				}
			}
		}
		if len(hit) != 1 {
			t.Fatalf("packs holding the item: %v", hit)
		}
		return hit[0]
	}
	flip := func(path string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		b[len(b)/2] ^= 0xff
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tgt := func() string { return filepath.Join(t.TempDir(), "target") }

	// 7a: tampered pack, no other pack holds the item
	a := newCopy()
	pa := holder(a)
	flip(filepath.Join(packsDir(a), pa+".zip"))
	snapA := treeSnapshot(t, a.project)
	if got := a.fail(1, "archive", "verify", "--deep", "--json"); !hasRule(got, "pack_mismatch") {
		t.Fatalf("7a verify: %v", got)
	}
	if got := a.fail(1, "archive", "resolve", rSDD1, "--json"); !hasRule(got, "item_unresolved") {
		t.Fatalf("7a resolve: %v", got)
	}
	to := tgt()
	a.rec.subs = append(a.rec.subs, [2]string{to, "<target>"}, [2]string{a.project, "<project>"})
	if got := a.fail(1, "archive", "extract", rSDD1, "--to", to, "--json"); !hasRule(got, "item_unresolved") {
		t.Fatalf("7a extract: %v", got)
	}
	if _, err := os.Lstat(to); err == nil {
		t.Fatal("7a: the target exists after a failed extract")
	}
	if treeSnapshot(t, a.project) != snapA {
		t.Fatal("7a: the tree changed beyond the tamper")
	}

	// 7b: same tamper, a second intact pack holds the same item
	b := newCopy()
	pb := holder(b)
	zip, err := os.ReadFile(filepath.Join(packsDir(b), pb+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := os.ReadFile(filepath.Join(packsDir(b), pb+".index.json"))
	if err != nil {
		t.Fatal(err)
	}
	twin := "pack-20261206-aaaaaaaa"
	writeFile(t, filepath.Join(packsDir(b), twin+".zip"), string(zip))
	writeFile(t, filepath.Join(packsDir(b), twin+".index.json"), strings.ReplaceAll(string(idx), pb, twin))
	flip(filepath.Join(packsDir(b), pb+".zip"))
	snapB := treeSnapshot(t, b.project)
	twinRes := b.ok("archive", "resolve", rSDD1, "--json")
	for _, f := range twinRes["files"].([]any) {
		if got := f.(map[string]any)["pack"]; got != twin {
			t.Fatalf("7b: %v was served by %v, want the intact twin %s", f.(map[string]any)["logical_path"], got, twin)
		}
	}
	if gm := b.mcpCallRead(t, rSDD1, itemFiles(t, base, rSDD1)[0].path); gm["pack"] != twin {
		t.Fatalf("7b: archive_get was served by %v, want %s", gm["pack"], twin)
	}
	if treeSnapshot(t, b.project) != snapB {
		t.Fatal("7b: resolve changed the tree")
	}

	// 7c: other corruption
	corrupt := func(name string, mutate func(cw *archWorld), check func(cw *archWorld)) {
		t.Helper()
		cw := newCopy()
		cw.rec.subs = append(cw.rec.subs, [2]string{cw.project, "<project>"})
		cw.rec.section("7c " + name)
		mutate(cw)
		snap := treeSnapshot(t, cw.project)
		check(cw)
		if treeSnapshot(t, cw.project) != snap {
			t.Fatalf("7c %s: the tree changed beyond the tamper", name)
		}
	}
	corrupt("truncated pack", func(cw *archWorld) {
		p := filepath.Join(packsDir(cw), holder(cw)+".zip")
		bb, _ := os.ReadFile(p)
		if err := os.WriteFile(p, bb[:len(bb)-1], 0o644); err != nil {
			t.Fatal(err)
		}
	}, func(cw *archWorld) {
		got := cw.fail(1, "archive", "verify", "--json")
		assertRuleSet(t, "7c truncated pack verify", got, "item_unresolved", "pack_mismatch", "release_item_unresolved")
	})
	corrupt("deleted pack", func(cw *archWorld) {
		if err := os.Remove(filepath.Join(packsDir(cw), holder(cw)+".zip")); err != nil {
			t.Fatal(err)
		}
	}, func(cw *archWorld) {
		assertRuleSet(t, "7c deleted pack verify", cw.fail(1, "archive", "verify", "--json"), "index_without_pack", "item_unresolved", "release_item_unresolved")
		assertRuleSet(t, "7c deleted pack resolve", cw.fail(1, "archive", "resolve", rSDD1, "--json"), "item_unresolved")
	})
	corrupt("catalog digest", func(cw *archWorld) {
		p := cw.path(".forgia", "archive", "catalog", "sdd", archFD, archSDD1, strings.TrimPrefix(rSDD1, sdd1+"@")+".json")
		bb, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(bb, &doc); err != nil {
			t.Fatal(err)
		}
		files := doc["files"].([]any)
		files[0].(map[string]any)["sha256"] = strings.Repeat("0", 64)
		nb, _ := json.Marshal(doc)
		if err := os.WriteFile(p, nb, 0o644); err != nil {
			t.Fatal(err)
		}
	}, func(cw *archWorld) {
		if got := cw.fail(1, "archive", "resolve", rSDD1, "--json"); !hasRule(got, "catalog_corrupt") {
			t.Fatalf("catalog digest: %v", got)
		}
	})
	corrupt("tampered release", func(cw *archWorld) {
		p := cw.path(".forgia", "archive", "releases", "r-1.json")
		bb, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, bb[:len(bb)/2], 0o644); err != nil {
			t.Fatal(err)
		}
	}, func(cw *archWorld) {
		if got := cw.fail(1, "archive", "release", "show", "r-1", "--json"); !hasRule(got, "release_corrupt") {
			t.Fatalf("release show: %v", got)
		}
		mc := cw.newMCP()
		defer mc.close()
		if g, isErr := cw.mcpCall(mc, "7c", "archive_get", map[string]any{"ref": rSDD1, "path": itemFiles(t, base, rSDD1)[0].path}); isErr {
			t.Fatalf("archive_get must not depend on a release: %v", g)
		}
	})
	corrupt("existing target", func(cw *archWorld) {}, func(cw *archWorld) {
		d := filepath.Join(t.TempDir(), "exists")
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		cw.rec.subs = append(cw.rec.subs, [2]string{d, "<exists>"})
		before := treeSnapshot(t, d)
		if got := cw.fail(1, "archive", "extract", rSDD1, "--to", d, "--json"); !hasRule(got, "target_exists") {
			t.Fatalf("existing target: %v", got)
		}
		if treeSnapshot(t, d) != before {
			t.Fatal("the existing target changed")
		}
	})
	corrupt("symlinked target", func(cw *archWorld) {}, func(cw *archWorld) {
		real, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		cw.rec.subs = append(cw.rec.subs, [2]string{link, "<link>"}, [2]string{real, "<real>"})
		if got := cw.fail(1, "archive", "extract", rSDD1, "--to", link, "--json"); !hasRule(got, "target_symlink") {
			t.Fatalf("symlinked target: %v", got)
		}
		if len(listDir(t, real)) != 0 {
			t.Fatal("the symlink target was written")
		}
	})
	corrupt("target in the vault", func(cw *archWorld) {}, func(cw *archWorld) {
		if got := cw.fail(1, "archive", "extract", rSDD1, "--to", ".forgia/out", "--json"); !hasRule(got, "target_in_vault") {
			t.Fatalf("target in the vault: %v", got)
		}
	})
	w.rec.flush("step7-corruption")
	assertNoSentinelCalls(t, w.marker)
}

// (8) The authoring server has none of the archive tools.
func TestFD012ArchiveAuthoringServerHasNoArchiveTools(t *testing.T) {
	w := newArchWorld(t)
	c := startAuthoring(t, w.env, t.TempDir(), "--project-root", w.project, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Archive", "document_language": "en"})
	c.close()
	w.legacyFD(archL1, nil)
	w.ok("archive", "pack", "legacy-fd:"+archL1, "--json")
	rRef := w.refOf("legacy-fd:" + archL1)
	w.ok("archive", "release", "create", "r-1", "--summary", "One.", rRef, "--json")
	before := treeSnapshot(t, w.project)

	a := startAuthoring(t, w.env, t.TempDir(), "--project-root", w.project, "--authoring")
	a.rpc("initialize", nil)
	names := toolNames(t, a)
	for _, n := range []string{"forgia_vault_archive_resolve", "forgia_vault_archive_get", "forgia_vault_release_get"} {
		if slices.Contains(names, n) {
			t.Errorf("the authoring server lists %s", n)
		}
		a.rpcSend("tools/call", map[string]any{"name": n, "arguments": map[string]any{"name": "r-1", "ref": rRef, "path": "fd/x"}})
		resp := a.readFrame()
		if resp["error"] == nil {
			t.Errorf("%s was callable in authoring mode: %v", n, resp)
		} else if msg, _ := resp["error"].(map[string]any)["message"].(string); !strings.Contains(strings.ToLower(msg), "unknown") {
			t.Errorf("%s: not an unknown-tool error: %v", n, resp["error"])
		}
	}
	a.close()
	if treeSnapshot(t, w.project) != before {
		t.Fatal("the tree changed")
	}
	w.rec.flush("step8-authoring")
	assertNoSentinelCalls(t, w.marker)
}

// (6) Interrupted pack on the production path: the journal is still planned
// while the pack is only in tmp/, so recovery aborts and the retry succeeds.
func TestFD012ArchiveInterruptedBeforeBuilt(t *testing.T) {
	w := newArchWorld(t)
	c := startAuthoring(t, w.env, t.TempDir(), "--project-root", w.project, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Archive", "document_language": "en"})
	c.close()
	w.legacyFD("FD-X004", map[string]string{"sdd/FD-X004/data.bin": strings.Repeat("payload ", 4096)})
	sources := w.activeFiles("FD-X004")
	digest := treeSnapshot(t, w.path(".forgia", "fd"))

	// deterministic kill by the hook: the complete pack is in tmp/<txn>/ and
	// the journal is still planned
	before := w.journals()
	w.killedAt("pack.build.after_pack:1", "archive", "pack", "legacy-fd:FD-X004", "--prune", "--json")
	txn, state := w.newJournal(before)
	if state != "planned" {
		t.Fatalf("journal is %s, want planned", state)
	}
	tmp := w.path(".forgia", "archive", "tmp", txn)
	nonEmpty := false
	for _, n := range listDir(t, tmp) {
		if fi, err := os.Stat(filepath.Join(tmp, n)); err == nil && fi.Size() > 0 {
			nonEmpty = true
		}
	}
	if !nonEmpty {
		t.Fatalf("tmp/%s holds no pack: %v", txn, listDir(t, tmp))
	}
	w.ok("archive", "recover", "--json")
	if w.journals()[txn] != "aborted" || !slices.Equal(w.activeFiles("FD-X004"), sources) || treeSnapshot(t, w.path(".forgia", "fd")) != digest {
		t.Fatalf("recover must abort and keep every source: %v", w.journals()[txn])
	}
	if rt := w.ok("archive", "pack", "legacy-fd:FD-X004", "--prune", "--json"); rt["written"] != true {
		t.Fatalf("retry: %v", rt)
	}
	w.ok("archive", "resolve", "legacy-fd:FD-X004", "--json")
	w.rec.flush("step6-interrupted")
	assertNoSentinelCalls(t, w.marker)
}

// (6, secondary) The release binary without any hook, a legacy FD of six
// incompressible files of about 30 MiB, SIGKILL as soon as polling sees a
// planned journal and a non-empty file in tmp/<txn>/. Skipped under -short.
// This is a smoke check, not the deterministic row: the kill must happen, but
// it may land after the journal left planned (the hook row asserts planned);
// the journal state found after the kill decides the expected recovery:
// planned is aborted (sources intact, a retried pack succeeds), built,
// published or committed are rolled forward to done.
func TestFD012ArchiveProductionBinaryKill(t *testing.T) {
	if testing.Short() {
		t.Skip("six 30 MiB files; skipped under -short")
	}
	w := newArchWorld(t)
	c := startAuthoring(t, w.env, t.TempDir(), "--project-root", w.project, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Archive", "document_language": "en"})
	c.close()
	w.legacyFD("FD-X004", nil)
	gen := rand.NewChaCha8([32]byte{'f', 'd', '0', '1', '2'})
	sums := map[string]string{}
	for i := 1; i <= 6; i++ {
		buf := make([]byte, 30<<20)
		_, _ = gen.Read(buf)
		rel := filepath.Join("sdd", "FD-X004", "blob-"+string(rune('0'+i))+".bin")
		if err := os.WriteFile(w.path(".forgia", rel), buf, 0o644); err != nil {
			t.Fatal(err)
		}
		sums[rel] = sha256Hex(buf)
	}
	bin := releaseBinary(t)

	cmd := exec.Command(bin, "archive", "pack", "legacy-fd:FD-X004", "--prune", "--json")
	cmd.Dir, cmd.Env = w.project, w.env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	deadline := time.After(2 * time.Minute)
	killed := false
poll:
	for {
		select {
		case <-exited:
			break poll
		case <-deadline:
			_ = cmd.Process.Kill()
			<-exited
			t.Fatal("pack did not reach the planned state with a temporary file")
		case <-time.After(5 * time.Millisecond):
		}
		for txn, st := range w.journals() {
			if st != "planned" {
				continue
			}
			ents, _ := os.ReadDir(w.path(".forgia", "archive", "tmp", txn))
			for _, e := range ents {
				if fi, err := e.Info(); err == nil && fi.Size() > 0 {
					_ = cmd.Process.Kill() // SIGKILL
					<-exited
					killed = true
					break poll
				}
			}
		}
	}
	states := w.journals()
	if len(states) != 1 {
		t.Fatalf("journals: %v", states)
	}
	var txn, state string
	for k, v := range states {
		txn, state = k, v
	}
	t.Logf("killed=%v journal=%s", killed, state)
	if !killed {
		t.Fatalf("the pack ended before the kill landed (journal %s): the row exercised no interruption", state)
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("the pack process was not killed by SIGKILL: %v", cmd.ProcessState)
	}
	// the journal state the kill left decides what recovery must do
	want := map[string]string{"planned": "aborted", "built": "done", "published": "done", "committed": "done"}[state]
	if want == "" {
		t.Fatalf("journal %s after SIGKILL", state)
	}
	rc := runBin(t, w.env, w.project, "", "archive", "recover", "--json")
	if rc.code != 0 {
		t.Fatalf("recover: %d %s", rc.code, rc.stdout)
	}
	if final := w.journals()[txn]; final != want {
		t.Fatalf("killed with the journal %s, recover left %s, want %s", state, final, want)
	}
	if want == "aborted" {
		for rel, sum := range sums {
			if got := fileHash(t, w.path(".forgia", rel)); got != sum {
				t.Fatalf("source %s changed", rel)
			}
		}
		if rt := runBin(t, w.env, w.project, "", "archive", "pack", "legacy-fd:FD-X004", "--json"); rt.code != 0 {
			t.Fatalf("retried pack: %d %s", rt.code, rt.stdout)
		}
	}
	if rs := runBin(t, w.env, w.project, "", "archive", "resolve", "legacy-fd:FD-X004", "--json"); rs.code != 0 {
		t.Fatalf("resolve: %d %s", rs.code, rs.stdout)
	}
	assertNoSentinelCalls(t, w.marker)
}
