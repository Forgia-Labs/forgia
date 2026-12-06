//go:build unix

package e2e

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"testing"
)

// Setup and helpers of the FD-012 SDD-006 end-to-end suite (E2E-A). Everything
// goes through the built binary; the crash binary (-tags fd012crash) is used
// only for the named interruption points. No model, network or tracker is
// involved, and the sentinel executables on PATH record any forbidden call.

var updateArchiveGolden = flag.Bool("update-archive", false, "rewrite the FD-012 archive goldens")

const (
	archFD   = "FD-arc"
	archSDD1 = "SDD-001"
	archSDD2 = "SDD-002"
	archL1   = "FD-L001"
	archL2   = "FD-L002"
)

var (
	rePack = regexp.MustCompile(`pack-[0-9]{8}-[0-9a-f]{8}`)
	reTxn  = regexp.MustCompile(`tx-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}`)
)

// archRec records every command, exit code and --json key set of one test.
type archRec struct {
	t     *testing.T
	lines []string
	subs  [][2]string // literal replacements applied before the patterns
}

func (r *archRec) norm(s string) string {
	for _, p := range r.subs {
		if p[0] != "" {
			s = strings.ReplaceAll(s, p[0], p[1])
		}
	}
	s = reHex.ReplaceAllString(s, "<sha256>")
	s = rePack.ReplaceAllString(s, "<pack>")
	return reTxn.ReplaceAllString(s, "<txn>")
}

func (r *archRec) add(format string, a ...any) {
	r.lines = append(r.lines, r.norm(fmt.Sprintf(format, a...)))
}

func (r *archRec) section(name string) { r.lines = append(r.lines, "## "+name) }

// flush compares the recorded lines with testdata/fd012-archive/<name>.golden.
func (r *archRec) flush(name string) {
	r.t.Helper()
	got := strings.Join(r.lines, "\n") + "\n"
	path := filepath.Join("testdata", "fd012-archive", name+".golden")
	if *updateArchiveGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			r.t.Fatal(err)
		}
		r.lines = nil
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatalf("golden %s: %v (run with -update-archive)", path, err)
	}
	if string(want) != got {
		r.t.Fatalf("golden %s differs:\n--- want\n%s\n--- got\n%s", path, want, got)
	}
	r.lines = nil
}

// archWorld is one project under test.
type archWorld struct {
	t       *testing.T
	env     []string
	marker  string
	project string
	rec     *archRec
	crash   string // crash binary, built on first use
}

func newArchWorld(t *testing.T) *archWorld {
	t.Helper()
	env, marker := sentinelEnv(t)
	w := &archWorld{t: t, env: env, marker: marker, project: t.TempDir(), rec: &archRec{t: t}}
	w.rec.subs = [][2]string{{w.project, "<project>"}}
	return w
}

func keySet(m map[string]any) string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return strings.Join(ks, ",")
}

// describe renders the --json key set of one stdout (or "-" for text output).
func describe(stdout string) string {
	var m map[string]any
	s := strings.TrimSpace(stdout)
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return "-"
	}
	out := "ok=" + fmt.Sprint(m["ok"])
	switch {
	case m["result"] != nil:
		if r, ok := m["result"].(map[string]any); ok {
			out += " result{" + keySet(r) + "}"
		}
	case m["error"] != nil:
		e := m["error"].(map[string]any)
		out += " error{" + keySet(e) + "} code=" + fmt.Sprint(e["code"])
		var rules []string
		ds, _ := e["details"].([]any)
		for _, d := range ds {
			rules = append(rules, fmt.Sprint(d.(map[string]any)["rule"]))
		}
		sort.Strings(rules)
		if len(rules) > 0 {
			out += " rules=" + strings.Join(rules, ",")
		}
	}
	return out
}

// cli runs the shipped binary and records the command.
func (w *archWorld) cli(args ...string) surfaceRun {
	w.t.Helper()
	return w.cliIn(w.project, "", args...)
}

func (w *archWorld) cliIn(dir, stdin string, args ...string) surfaceRun {
	w.t.Helper()
	res := runBin(w.t, w.env, dir, stdin, args...)
	w.rec.add("$ forgia %s | exit %d | %s", strings.Join(args, " "), res.code, describe(res.stdout))
	return res
}

// plain runs a command in an environment without the sentinels (for commands
// that look for the optional tracker), still recorded.
func (w *archWorld) plain(args ...string) surfaceRun {
	w.t.Helper()
	res := runBin(w.t, []string{"PATH=" + w.t.TempDir(), "HOME=" + w.t.TempDir()}, w.project, "", args...)
	w.rec.add("$ forgia %s | exit %d | %s", strings.Join(args, " "), res.code, describe(res.stdout))
	return res
}

func decodeLine(t *testing.T, r surfaceRun) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(r.stdout)), &m); err != nil {
		t.Fatalf("stdout is not JSON: %q (%v) stderr %q", r.stdout, err, r.stderr)
	}
	return m
}

// ok runs a command that must exit 0 and returns its result object.
func (w *archWorld) ok(args ...string) map[string]any {
	w.t.Helper()
	res := w.cli(args...)
	if res.code != 0 {
		w.t.Fatalf("forgia %v: exit %d\n%s\n%s", args, res.code, res.stdout, res.stderr)
	}
	return res.result(w.t)
}

// fail runs a command that must exit with code and returns the whole line.
func (w *archWorld) fail(code int, args ...string) map[string]any {
	w.t.Helper()
	res := w.cli(args...)
	if res.code != code {
		w.t.Fatalf("forgia %v: exit %d, want %d\n%s\n%s", args, res.code, code, res.stdout, res.stderr)
	}
	return decodeLine(w.t, res)
}

// rules returns the rule IDs of an error line or of the issues of a report.
func rulesOf(m map[string]any) []string {
	var out []string
	if e, ok := m["error"].(map[string]any); ok {
		ds, _ := e["details"].([]any)
		for _, d := range ds {
			out = append(out, d.(map[string]any)["rule"].(string))
		}
	}
	if r, ok := m["result"].(map[string]any); ok {
		is, _ := r["issues"].([]any)
		for _, i := range is {
			out = append(out, i.(map[string]any)["rule"].(string))
		}
	}
	return out
}

func hasRule(m map[string]any, rule string) bool {
	for _, r := range rulesOf(m) {
		if r == rule {
			return true
		}
	}
	return false
}

func (w *archWorld) crashBin() string {
	if w.crash == "" {
		w.crash = crashBinary(w.t)
	}
	return w.crash
}

// killedAt runs args with the crash binary and requires death by SIGKILL.
func (w *archWorld) killedAt(point string, args ...string) {
	w.t.Helper()
	_, code, sig := runWith(w.t, w.crashBin(), append(append([]string{}, w.env...), crashVar+"="+point), w.project, args...)
	if sig != syscall.SIGKILL || code != -1 {
		w.t.Fatalf("forgia %v at %s: exit %d signal %v, want SIGKILL", args, point, code, sig)
	}
	w.rec.add("$ %s=%s forgia %s | killed by SIGKILL", crashVar, point, strings.Join(args, " "))
}

// journals returns txn -> state of every journal file.
func (w *archWorld) journals() map[string]string {
	w.t.Helper()
	return journalsOf(w.t, w.project)
}

func journalsOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(dir, ".forgia", "archive", "journal", "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var j struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(b, &j); err != nil {
			t.Fatal(err)
		}
		out[strings.TrimSuffix(filepath.Base(f), ".json")] = j.State
	}
	return out
}

// newJournal returns the single journal that is not in before, with its state.
func (w *archWorld) newJournal(before map[string]string) (txn, state string) {
	w.t.Helper()
	for k, v := range w.journals() {
		if _, ok := before[k]; !ok {
			if txn != "" {
				w.t.Fatalf("several new journals: %s and %s", txn, k)
			}
			txn, state = k, v
		}
	}
	if txn == "" {
		w.t.Fatal("no new journal")
	}
	return txn, state
}

func (w *archWorld) path(rel ...string) string {
	return filepath.Join(append([]string{w.project}, rel...)...)
}

func (w *archWorld) exists(rel ...string) bool {
	_, err := os.Lstat(w.path(rel...))
	return err == nil
}

// legacyFD writes a closed legacy FD with one done SDD and extra files.
func (w *archWorld) legacyFD(id string, extra map[string]string) {
	w.t.Helper()
	if err := os.MkdirAll(w.path(".forgia", "sdd", id), 0o755); err != nil {
		w.t.Fatal(err)
	}
	writeFile(w.t, w.path(".forgia", "fd", id+".md"), "---\nid: "+id+"\ntitle: Legacy "+id+"\nstatus: closed\n---\n\nBody of "+id+".\n")
	writeFile(w.t, w.path(".forgia", "sdd", id, "SDD-001.md"), "---\nid: SDD-001\ntitle: Task\nstatus: done\n---\n\nTask of "+id+".\n")
	for rel, body := range extra {
		writeFile(w.t, w.path(".forgia", rel), body)
	}
}

func (w *archWorld) activeFiles(id string) []string {
	var out []string
	_ = filepath.WalkDir(w.path(".forgia"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, "/archive/") {
			rel, _ := filepath.Rel(w.path(".forgia"), p)
			if strings.HasPrefix(rel, "fd/"+id) || strings.HasPrefix(rel, "sdd/"+id+"/") {
				out = append(out, rel)
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// tree is the path, mode and SHA-256 digest of every file under root.
func tree(t *testing.T, root string) string { return treeSnapshot(t, root) }

// releaseHashes returns the SHA-256 of every file under archive/releases.
func (w *archWorld) releaseHashes() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	dir := w.path(".forgia", "archive", "releases")
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out[rel] = fileHash(w.t, p)
		}
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// ---- the project of steps 1-5 ----

// archSetup builds the project: a paired FD with SDD-001 (failed attempt a-1,
// designer escalation, rejected, contract update, ready again, delivered a-2
// with review and acceptance, finalization), SDD-002 cancelled, FD closed; two
// closed legacy FDs (L1 with a threat model, L2) and four more (X1..X4, X2 with
// several active files).
func archSetup(t *testing.T, w *archWorld) {
	t.Helper()
	w.rec.section("setup")
	c := startAuthoring(t, w.env, t.TempDir(), "--project-root", w.project, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Archive", "document_language": "en"})
	c.mustTool("forgia_vault_contract_create", map[string]any{"kind": "fd", "id": archFD, "contract": recFD(archFD), "rationale": "Archive.", "actor": surfaceActor})
	lr := c.mustTool("forgia_vault_lifecycle_get", map[string]any{"kind": "fd", "id": archFD})["lifecycle_revision"].(string)
	if res := w.cli("lifecycle", "set", archFD, "--to", "approved", "--expected-revision", lr, "--actor", "coordinator", "--reviewer", "gate1", "--reviewer-kind", "agent", "--json"); res.code != 0 {
		t.Fatalf("approve: %v", res)
	}
	for _, id := range []string{archSDD1, archSDD2} {
		c.mustTool("forgia_vault_contract_create", map[string]any{"kind": "sdd", "fd": archFD, "id": id, "contract": surfaceSDD(archFD, id), "rationale": "SDD.", "actor": surfaceActor})
	}
	c.close()

	setReady := func(sdd string) {
		t.Helper()
		lrev := w.ok("lifecycle", "show", archFD, sdd, "--json")["lifecycle_revision"].(string)
		w.ok("lifecycle", "set", archFD, sdd, "--to", "ready", "--expected-revision", lrev, "--actor", "planner", "--actor-kind", "agent", "--json")
	}
	setReady(archSDD1)
	setReady(archSDD2)

	ord := startAuthoring(t, w.env, w.project, "--role", "coordinator")
	ord.rpc("initialize", nil)
	contractRev := func(sdd string) string {
		return ord.mustTool("forgia_vault_contract_get", map[string]any{"kind": "sdd", "fd": archFD, "id": sdd})["contract_revision"].(string)
	}
	send := func(group, verb string, payload map[string]any) map[string]any {
		t.Helper()
		res := w.cliIn(w.project, jsonArg(t, payload), group, verb, archFD, archSDD1, "--payload", "-", "--json")
		if res.code != 0 {
			t.Fatalf("%s %s: exit %d %s %s", group, verb, res.code, res.stdout, res.stderr)
		}
		return res.result(t)
	}
	rev1 := contractRev(archSDD1)
	op := ord.mustTool("forgia_vault_attempt_open", map[string]any{"fd": archFD, "sdd": archSDD1, "attempt_id": "a-1", "contract_revision": rev1, "actor": recActor})
	if op["written"] != true {
		t.Fatalf("open a-1: %v", op)
	}
	send("attempt", "report", recReport("a-1", rev1, "failed", true))
	send("attempt", "decide", recDecision("a-1", "rejected", "the contract forbids a needed file", 0))

	cur := ord.mustTool("forgia_vault_contract_get", map[string]any{"kind": "sdd", "fd": archFD, "id": archSDD1})
	doc := surfaceSDD(archFD, archSDD1)
	doc["goal"] = "Build the thing, with the missing permission."
	ord.mustTool("forgia_vault_contract_update", map[string]any{"kind": "sdd", "fd": archFD, "id": archSDD1, "contract": doc,
		"expected_revision": cur["contract_revision"], "actor": surfaceActor})
	rev2 := contractRev(archSDD1)
	setReady(archSDD1)
	if res := w.cli("attempt", "open", archFD, archSDD1, "--attempt", "a-2", "--contract-revision", rev2, "--actor", "builder", "--actor-kind", "agent",
		"--model", "m1", "--harness", "h1", "--session", "s1", "--supersedes", "a-1", "--json"); res.code != 0 {
		t.Fatalf("open a-2: %v", res)
	}
	rep2 := send("attempt", "report", recReport("a-2", rev2, "delivered", false))
	send("attempt", "review", recReview("a-2", rev2, 1, "accept", rep2["record_sha256"].(string)))
	dec2 := send("attempt", "decide", recDecision("a-2", "accepted", "", 1))
	send("sdd", "finalize", map[string]any{"attempt": "a-2", "decision_sha256": dec2["record_sha256"].(string), "contract_revision": rev2,
		"actor":         map[string]any{"kind": "human", "name": "lead"},
		"retrospective": map[string]any{"worked": "the loop held", "didnt_work": "the first contract", "suggestions": "plan permissions earlier"}})
	ord.close()

	slr := w.ok("lifecycle", "show", archFD, archSDD2, "--json")["lifecycle_revision"].(string)
	w.ok("lifecycle", "set", archFD, archSDD2, "--to", "cancelled", "--expected-revision", slr, "--actor", "planner", "--actor-kind", "agent", "--reason", "folded into SDD-001", "--json")
	flr := w.ok("lifecycle", "show", archFD, "--json")
	if st := flr["status"].(map[string]any)["value"]; st != "complete" {
		t.Fatalf("FD status %v", st)
	}
	w.ok("lifecycle", "set", archFD, "--to", "closed", "--expected-revision", flr["lifecycle_revision"].(string), "--actor", "coordinator", "--json")

	w.legacyFD(archL1, map[string]string{"fd/" + archL1 + "-threat-model.md": "# Threat model of L1\n\nSTRIDE notes.\n"})
	w.legacyFD(archL2, nil)
	w.legacyFD("FD-X001", nil)
	w.legacyFD("FD-X002", map[string]string{"sdd/FD-X002/SDD-002.md": "---\nid: SDD-002\ntitle: Second\nstatus: done\n---\n\nSecond task.\n", "sdd/FD-X002/data.bin": "\x00\x01\x02binary"})
	w.legacyFD("FD-X003", nil)
	w.legacyFD("FD-X004", nil)
}

// ---- MCP reads from a new process ----

// archReads is the transcript of one MCP process: key -> canonical JSON (the
// pack name is dropped: rotation moves items between packs by design).
type archReads map[string]string

func stripPack(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if k == "pack" {
				continue
			}
			out[k] = stripPack(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = stripPack(e)
		}
		return out
	}
	return v
}

func canon(v any) string {
	b, err := json.Marshal(stripPack(v))
	if err != nil {
		panic(err)
	}
	return string(b)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// mcpCall records one tool call (name, error flag, key set) and returns it.
func (w *archWorld) mcpCall(c *fd011Client, label, tool string, args map[string]any) (map[string]any, bool) {
	w.t.Helper()
	d, isErr := c.tool("forgia_vault_"+tool, args)
	desc := "ok " + keySet(d)
	if isErr {
		e, _ := d["error"].(map[string]any)
		desc = "error code=" + fmt.Sprint(e["code"])
	}
	a := map[string]any{}
	for k, v := range args {
		a[k] = v
	}
	b, _ := json.Marshal(a)
	w.rec.add("%s mcp %s %s | %s", label, tool, b, desc)
	return d, isErr
}

// archivedItem names an archived item: identity@revision and its files.
type archivedItem struct {
	ref   string // identity@rev
	files []archivedFile
}

type archivedFile struct{ path, sha256 string }

// readAll reads, through a fresh server c, the resolve result of every ref, the
// content of every file (checked against the resolve digest and the SHA-256 of
// the returned bytes) and every named release.
func (w *archWorld) readAll(c *fd011Client, label string, refs []string, releases []string) archReads {
	w.t.Helper()
	out := archReads{}
	for _, ref := range refs {
		res, isErr := w.mcpCall(c, label, "archive_resolve", map[string]any{"ref": ref})
		if isErr {
			w.t.Fatalf("%s: archive_resolve %s: %v", label, ref, res)
		}
		out["resolve "+ref] = canon(res)
		files, _ := res["files"].([]any)
		if len(files) == 0 {
			w.t.Fatalf("%s: %s has no files", label, ref)
		}
		for _, f := range files {
			fm := f.(map[string]any)
			p := fm["logical_path"].(string)
			g, isErr := w.mcpCall(c, label, "archive_get", map[string]any{"ref": ref, "path": p})
			if isErr {
				w.t.Fatalf("%s: archive_get %s %s: %v", label, ref, p, g)
			}
			body := mcpContent(w.t, g)
			if g["sha256"] != fm["sha256"] || sha256Hex(body) != fm["sha256"] || g["digest_verified"] != true || g["truncated"] != false {
				w.t.Fatalf("%s: %s %s: sha256 %v resolve %v content %s", label, ref, p, g["sha256"], fm["sha256"], sha256Hex(body))
			}
			out["get "+ref+" "+p] = canon(g)
		}
	}
	for _, name := range releases {
		rg, isErr := w.mcpCall(c, label, "release_get", map[string]any{"name": name})
		if isErr {
			w.t.Fatalf("%s: release_get %s: %v", label, name, rg)
		}
		out["release_get "+name] = canon(rg)
		rr, isErr := w.mcpCall(c, label, "archive_resolve", map[string]any{"release": name})
		if isErr {
			w.t.Fatalf("%s: archive_resolve release %s: %v", label, name, rr)
		}
		out["resolve release "+name] = canon(rr)
	}
	return out
}

func mcpContent(t *testing.T, g map[string]any) []byte {
	t.Helper()
	s, _ := g["content"].(string)
	if g["encoding"] == "base64" {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatalf("base64 content: %v", err)
		}
		return b
	}
	return []byte(s)
}

// newMCP starts a new ordinary-mode server in the project. Without --role the
// ordinary server also wires the knowledge provider of the vault config, which
// would start the sentinel codebase-memory-mcp, so the default is the
// coordinator role (all archive tools, no provider wiring).
func (w *archWorld) newMCP(args ...string) *fd011Client {
	w.t.Helper()
	if len(args) == 0 {
		args = []string{"--role", "coordinator"}
	}
	c := startAuthoring(w.t, w.env, w.project, args...)
	c.rpc("initialize", nil)
	return c
}

func sameReads(t *testing.T, label string, want, got archReads) {
	t.Helper()
	for k, v := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("%s: missing read %q", label, k)
		} else if g != v {
			t.Errorf("%s: read %q differs:\nwant %s\ngot  %s", label, k, v, g)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: unexpected read %q", label, k)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

// copyTreeMode copies a tree keeping file modes (the archive lock file must
// stay owner-only).
func copyTreeMode(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}
