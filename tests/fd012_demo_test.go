//go:build unix

package e2e

import (
	"flag"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// FD-012 scripted demonstration (SDD-007 checkpoint C, FD acceptance 1).
//
// TestFD012Demo drives the binary named by FORGIA_DEMO_BIN (a release-shaped
// build, or the CI "build" artifact) through the whole user-visible path with
// the CLI and MCP: paired contracts, rejected edits, attempts, finalization,
// archive with releases, reads from new server processes, repack, and a
// production-binary interruption with recovery. It records each command, exit
// code and --json key set in testdata/fd012-demo/transcript.golden (digests,
// times, packs and transactions normalized). Without FORGIA_DEMO_BIN the test
// builds the binary from the checkout with the release ldflags (a fixed test
// version, asserted exactly). With FORGIA_DEMO_BIN set, `forgia version` must
// start with "forgia "; FORGIA_DEMO_VERSION, when set, is asserted exactly.
//
// Run through scripts/demo-fd012.sh. -update-demo rewrites the golden.

var updateDemoGolden = flag.Bool("update-demo", false, "rewrite the FD-012 demonstration transcript")

const (
	demoFD   = "FD-demo"
	demoSDD1 = "SDD-001"
	demoSDD2 = "SDD-002"
)

// demoBuildVersion is the version stamped into the binary the test builds itself.
const demoBuildVersion = "v0.0.0-demo"

// buildDemoBinary builds ./cmd/forgia from the checkout with the release
// ldflags into t.TempDir(), using the toolchain that runs the test.
func buildDemoBinary(t *testing.T) string {
	t.Helper()
	goBin := ""
	if cand := filepath.Join(runtime.GOROOT(), "bin", "go"); fileExists(cand) {
		goBin = cand
	} else if p, err := exec.LookPath("go"); err == nil {
		goBin = p
	} else {
		t.Fatal("FORGIA_DEMO_BIN is not set and no Go toolchain was found (neither runtime.GOROOT()/bin/go nor go on PATH); set FORGIA_DEMO_BIN or install Go")
	}
	out := filepath.Join(t.TempDir(), "forgia")
	cmd := exec.Command(goBin, "build", "-ldflags", "-X github.com/forgia-labs/forgia/cmd/forgia/cmd.Version="+demoBuildVersion, "-o", out, "./cmd/forgia")
	cmd.Dir = docsRoot()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the demonstration binary with %s: %v\n%s", goBin, err, b)
	}
	return out
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func demoDoc(t *testing.T, w *archWorld, name string, v any) string {
	t.Helper()
	p := filepath.Join(w.project, name)
	writeJSONFile(t, p, v)
	return name
}

func TestFD012Demo(t *testing.T) {
	bin := os.Getenv("FORGIA_DEMO_BIN")
	wantVersion := os.Getenv("FORGIA_DEMO_VERSION")
	built := false
	if bin == "" {
		bin = buildDemoBinary(t)
		wantVersion = demoBuildVersion
		built = true
	}
	abs, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(abs); err != nil || fi.IsDir() {
		t.Fatalf("FORGIA_DEMO_BIN %q is not a file", bin)
	}
	old := binaryPath
	binaryPath = abs
	t.Cleanup(func() { binaryPath = old })

	w := newArchWorld(t)
	rec := w.rec
	rec.section("binary")
	v := runBin(t, w.env, w.project, "", "version")
	switch {
	case v.code != 0 || !strings.HasPrefix(v.stdout, "forgia "):
		t.Fatalf("forgia version: %d %q", v.code, v.stdout)
	case wantVersion != "" && strings.TrimSpace(v.stdout) != "forgia "+wantVersion:
		t.Fatalf("forgia version prints %q, want exactly %q (built here: %v)", strings.TrimSpace(v.stdout), "forgia "+wantVersion, built)
	default:
		t.Logf("demonstration binary: %s", strings.TrimSpace(v.stdout))
		rec.add("$ forgia version | exit %d", v.code)
	}

	// ---- (1) an FD pair and two SDD pairs ----
	rec.section("1 contracts")
	w.plain("init")
	fd := recFD(demoFD)
	fdFile := demoDoc(t, w, "fd.json", fd)
	w.ok("contract", "create", demoFD, "--contract", fdFile, "--rationale", "Demonstration FD.", "--actor", "planner", "--actor-kind", "agent", "--json")
	lr := w.ok("lifecycle", "show", demoFD, "--json")["lifecycle_revision"].(string)
	w.ok("lifecycle", "set", demoFD, "--to", "approved", "--expected-revision", lr, "--actor", "coordinator", "--reviewer", "gate1", "--reviewer-kind", "agent", "--json")
	sdd1 := surfaceSDD(demoFD, demoSDD1)
	sdd2 := surfaceSDD(demoFD, demoSDD2)
	f1, f2 := demoDoc(t, w, "sdd1.json", sdd1), demoDoc(t, w, "sdd2.json", sdd2)
	w.ok("contract", "create", demoFD, demoSDD1, "--contract", f1, "--rationale", "First task.", "--actor", "planner", "--actor-kind", "agent", "--json")
	w.ok("contract", "create", demoFD, demoSDD2, "--contract", f2, "--rationale", "Second task.", "--actor", "planner", "--actor-kind", "agent", "--json")
	ready := func(sdd string) {
		t.Helper()
		l := w.ok("lifecycle", "show", demoFD, sdd, "--json")["lifecycle_revision"].(string)
		w.ok("lifecycle", "set", demoFD, sdd, "--to", "ready", "--expected-revision", l, "--actor", "planner", "--actor-kind", "agent", "--json")
	}
	ready(demoSDD1)
	ready(demoSDD2)
	for _, args := range [][]string{{"contract", "validate", demoFD, "--json"}, {"contract", "validate", demoFD, demoSDD1, "--json"}, {"contract", "validate", demoFD, demoSDD2, "--json"}} {
		if res := w.cli(args...); res.code != 0 {
			t.Fatalf("%v: exit %d %s", args, res.code, res.stdout)
		}
	}

	// ---- (2) rejections ----
	rec.section("2 rejections")
	sddMD := w.path(".forgia", "fd", demoFD, "sdd", demoSDD2, demoSDD2+".md")
	orig, err := os.ReadFile(sddMD)
	if err != nil {
		t.Fatal(err)
	}
	// a hand edit inside a generated block
	edited := strings.Replace(string(orig), "Build the thing.", "Build something else.", 1)
	if edited == string(orig) {
		t.Fatal("the generated block text is not where the demonstration expects it")
	}
	writeFile(t, sddMD, edited)
	got := w.fail(1, "contract", "validate", demoFD, demoSDD2, "--json")
	if !hasRule(got, "pair_block_drift") {
		t.Fatalf("block edit: %v", got)
	}
	writeFile(t, sddMD, string(orig))
	// an edit of the prose outside the blocks, without a rationale
	prose := strings.Replace(string(orig), "Second task.", "Second task, edited by hand.", 1)
	if prose == string(orig) {
		t.Fatal("the rationale text is not where the demonstration expects it")
	}
	writeFile(t, sddMD, prose)
	got = w.fail(1, "contract", "validate", demoFD, demoSDD2, "--json")
	if !hasRule(got, "pair_unbound") {
		t.Fatalf("unbound edit: %v", got)
	}
	writeFile(t, sddMD, string(orig))
	w.ok("contract", "validate", demoFD, demoSDD2, "--json")
	// a stale expected revision
	stale := strings.Repeat("0", 64)
	if got := w.fail(3, "contract", "update", demoFD, demoSDD2, "--contract", f2, "--expected-revision", stale, "--actor", "planner", "--json"); got["error"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("stale revision: %v", got)
	}
	// an SDD that widens the permissions of its FD
	wide := surfaceSDD(demoFD, demoSDD2)
	wide["permissions"] = map[string]any{"write": []any{"cmd/**"}, "forbidden": []any{}}
	fw := demoDoc(t, w, "sdd2-wide.json", wide)
	cur := w.ok("contract", "show", demoFD, demoSDD2, "--json")["contract_revision"].(string)
	got = w.fail(1, "contract", "update", demoFD, demoSDD2, "--contract", fw, "--expected-revision", cur, "--actor", "planner", "--json")
	if !hasRule(got, "permission_widening") {
		t.Fatalf("widening: %v", got)
	}

	// ---- (3) attempts: failed, contract change, superseding attempt ----
	rec.section("3 attempts")
	contractRev := func(sdd string) string {
		return w.ok("contract", "show", demoFD, sdd, "--json")["contract_revision"].(string)
	}
	send := func(group, verb string, payload map[string]any) map[string]any {
		t.Helper()
		res := w.cliIn(w.project, jsonArg(t, payload), group, verb, demoFD, demoSDD1, "--payload", "-", "--json")
		if res.code != 0 {
			t.Fatalf("%s %s: exit %d %s %s", group, verb, res.code, res.stdout, res.stderr)
		}
		return res.result(t)
	}
	rev1 := contractRev(demoSDD1)
	w.ok("attempt", "open", demoFD, demoSDD1, "--attempt", "a-1", "--contract-revision", rev1, "--actor", "builder", "--actor-kind", "agent", "--model", "m1", "--harness", "h1", "--session", "s1", "--json")
	send("attempt", "report", recReport("a-1", rev1, "failed", true))
	send("attempt", "decide", recDecision("a-1", "rejected", "the contract forbids a needed file", 0))
	doc := surfaceSDD(demoFD, demoSDD1)
	doc["goal"] = "Build the thing, with the missing permission."
	fdoc := demoDoc(t, w, "sdd1-v2.json", doc)
	w.ok("contract", "update", demoFD, demoSDD1, "--contract", fdoc, "--expected-revision", rev1, "--actor", "planner", "--actor-kind", "agent", "--json")
	rev2 := contractRev(demoSDD1)
	// the approval is bound to the old revision: no attempt may open
	got = w.fail(1, "attempt", "open", demoFD, demoSDD1, "--attempt", "a-2", "--contract-revision", rev2, "--actor", "builder", "--actor-kind", "agent", "--supersedes", "a-1", "--json")
	if !hasRule(got, "approval_stale") {
		t.Fatalf("open while not ready: %v", got)
	}
	ready(demoSDD1)
	w.ok("attempt", "open", demoFD, demoSDD1, "--attempt", "a-2", "--contract-revision", rev2, "--actor", "builder", "--actor-kind", "agent", "--model", "m1", "--harness", "h1", "--session", "s1", "--supersedes", "a-1", "--json")
	rep2 := send("attempt", "report", recReport("a-2", rev2, "delivered", false))
	send("attempt", "review", recReview("a-2", rev2, 1, "accept", rep2["record_sha256"].(string)))
	dec2 := send("attempt", "decide", recDecision("a-2", "accepted", "", 1))

	// ---- (4) finalize refused after a further change, then without drift ----
	rec.section("4 finalize")
	doc2 := surfaceSDD(demoFD, demoSDD1)
	doc2["goal"] = "A later change of the goal."
	fdoc2 := demoDoc(t, w, "sdd1-v3.json", doc2)
	w.ok("contract", "update", demoFD, demoSDD1, "--contract", fdoc2, "--expected-revision", rev2, "--actor", "planner", "--actor-kind", "agent", "--json")
	fin := map[string]any{"attempt": "a-2", "decision_sha256": dec2["record_sha256"].(string), "contract_revision": rev2,
		"actor":         map[string]any{"kind": "human", "name": "lead"},
		"retrospective": map[string]any{"worked": "the loop held", "didnt_work": "the first contract", "suggestions": "plan permissions earlier"}}
	res := w.cliIn(w.project, jsonArg(t, fin), "sdd", "finalize", demoFD, demoSDD1, "--payload", "-", "--json")
	if res.code != 1 || !hasRule(decodeLine(t, res), "contract_changed") {
		t.Fatalf("finalize must be refused with contract_changed after a contract change: %d %s", res.code, res.stdout)
	}
	// back to the accepted contract: no drift, finalization succeeds
	w.ok("contract", "update", demoFD, demoSDD1, "--contract", fdoc, "--expected-revision", contractRev(demoSDD1), "--actor", "planner", "--actor-kind", "agent", "--json")
	if contractRev(demoSDD1) != rev2 {
		t.Fatalf("the restored contract has another revision")
	}
	send("sdd", "finalize", fin)
	slr := w.ok("lifecycle", "show", demoFD, demoSDD2, "--json")["lifecycle_revision"].(string)
	w.ok("lifecycle", "set", demoFD, demoSDD2, "--to", "cancelled", "--expected-revision", slr, "--actor", "planner", "--actor-kind", "agent", "--reason", "folded into SDD-001", "--json")
	flr := w.ok("lifecycle", "show", demoFD, "--json")
	if st := flr["status"].(map[string]any)["value"]; st != "complete" {
		t.Fatalf("FD status %v", st)
	}
	w.ok("lifecycle", "set", demoFD, "--to", "closed", "--expected-revision", flr["lifecycle_revision"].(string), "--actor", "coordinator", "--json")

	// ---- (5) archive, two releases citing the same item revision ----
	rec.section("5 archive")
	pk := w.ok("archive", "pack", "--all", "--prune", "--json")
	var fdRev string
	var refs []string
	for _, it := range pk["items"].([]any) {
		im := it.(map[string]any)
		refs = append(refs, im["identity"].(string)+"@"+im["item_revision"].(string))
		if im["identity"] == "fd:"+demoFD {
			fdRev = im["item_revision"].(string)
		}
	}
	if fdRev == "" {
		t.Fatalf("no FD item in the pack result: %v", pk)
	}
	if files := w.activeFiles(demoFD); len(files) != 0 {
		t.Fatalf("active files left after prune: %v", files)
	}
	pin := "fd:" + demoFD + "@" + fdRev
	w.ok("archive", "release", "create", "r-1", pin, "--summary", "First release", "--json")
	w.ok("archive", "release", "create", "r-2", pin, "--summary", "Second release", "--json")
	w.ok("archive", "resolve", "fd:"+demoFD, "--json")
	r1 := w.ok("archive", "resolve", "--release", "r-1", "--json")
	r2 := w.ok("archive", "resolve", "--release", "r-2", "--json")
	if canon(r1["items"]) != canon(r2["items"]) {
		t.Fatalf("the two releases resolve differently:\n%s\n%s", canon(r1["items"]), canon(r2["items"]))
	}
	w.ok("archive", "verify", "--deep", "--json")

	// ---- (6) new server processes read, repack, read again ----
	rec.section("6 reads")
	c1 := w.newMCP()
	reads1 := w.readAll(c1, "p1", refs, []string{"r-1", "r-2"})
	c1.close()
	// the finalization record and the superseded consumed contract snapshot
	var snapshot string
	for k := range reads1 {
		if strings.Contains(k, "attempts/a-1/contract/"+demoSDD1+".json") {
			snapshot = k
		}
	}
	if snapshot == "" {
		t.Fatalf("no consumed contract snapshot of the superseded attempt among the reads")
	}
	foundFin := false
	for k := range reads1 {
		if strings.HasSuffix(k, "finalization.json") {
			foundFin = true
		}
	}
	if !foundFin {
		t.Fatal("finalization.json was not read")
	}
	w.ok("archive", "repack", "--all", "--json")
	w.ok("archive", "verify", "--json")
	c2 := w.newMCP()
	reads2 := w.readAll(c2, "p2", refs, []string{"r-1", "r-2"})
	c2.close()
	sameReads(t, "after repack", reads1, reads2)
	rec.add("reads: %d byte-identical across processes and a repack", len(reads1))

	// ---- (7) the production binary is killed during a pack, recover, retry ----
	if testing.Short() {
		t.Log("skipping the interruption step under -short")
	} else {
		rec.section("7 interruption")
		demoInterruption(t, w, abs)
	}
	assertNoSentinelCalls(t, w.marker)
	if *updateDemoGolden {
		t.Log("rewriting the transcript golden")
	}
	demoFlush(t, rec)
}

// demoInterruption kills the production binary with SIGKILL while a pack is
// being built (journal planned, a temporary file written), then recovers and
// retries. A kill that lands after the journal left planned is rolled forward
// by recover; both outcomes are accepted, as in the end-to-end suite.
func demoInterruption(t *testing.T, w *archWorld, bin string) {
	t.Helper()
	w.legacyFD("FD-X004", nil)
	gen := newDemoRand()
	sums := map[string]string{}
	for i := 1; i <= 4; i++ {
		buf := make([]byte, 30<<20)
		_, _ = gen.Read(buf)
		rel := filepath.Join("sdd", "FD-X004", "blob-"+string(rune('0'+i))+".bin")
		if err := os.WriteFile(w.path(".forgia", rel), buf, 0o644); err != nil {
			t.Fatal(err)
		}
		sums[rel] = sha256Hex(buf)
	}
	before := w.journals()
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
			t.Fatal("the pack did not reach the planned state with a temporary file")
		case <-time.After(5 * time.Millisecond):
		}
		for txn, st := range w.journals() {
			if _, old := before[txn]; old || st != "planned" {
				continue
			}
			ents, _ := os.ReadDir(w.path(".forgia", "archive", "tmp", txn))
			for _, e := range ents {
				if fi, err := e.Info(); err == nil && fi.Size() > 0 {
					_ = cmd.Process.Kill()
					<-exited
					killed = true
					break poll
				}
			}
		}
	}
	if !killed {
		t.Fatal("the pack ended before the kill landed: the demonstration exercised no interruption")
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("the pack process was not killed by SIGKILL: %v", cmd.ProcessState)
	}
	txn, state := w.newJournal(before)
	want := map[string]string{"planned": "aborted", "built": "done", "published": "done", "committed": "done"}[state]
	if want == "" {
		t.Fatalf("journal %s after SIGKILL", state)
	}
	w.rec.add("$ forgia archive pack legacy-fd:FD-X004 --prune --json | killed by SIGKILL (journal state recorded below)")
	w.rec.add("journal after the kill is one of planned, built, published, committed")
	w.ok("archive", "recover", "--json")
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
	w.ok("archive", "resolve", "legacy-fd:FD-X004", "--json")
	w.ok("archive", "verify", "--json")
}

func demoFlush(t *testing.T, rec *archRec) {
	t.Helper()
	got := strings.Join(rec.lines, "\n") + "\n"
	path := filepath.Join("testdata", "fd012-demo", "transcript.golden")
	if *updateDemoGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	} else {
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("golden %s: %v (run with -update-demo)", path, err)
		}
		if string(want) != got {
			t.Fatalf("transcript differs from %s:\n--- want\n%s\n--- got\n%s", path, want, got)
		}
	}
	// the normalized transcript is kept next to the log when asked
	if dir := os.Getenv("FORGIA_DEMO_OUT"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "demo-fd012-transcript.txt"), []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func newDemoRand() *rand.ChaCha8 { return rand.NewChaCha8([32]byte{'d', 'e', 'm', 'o', '0', '1', '2'}) }
