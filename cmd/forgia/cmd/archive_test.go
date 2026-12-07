package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	aFD    = "FD-t1"
	aSDD1  = "SDD-001"
	aSDD2  = "SDD-002"
	aLeg1  = "FD-100"
	aLeg2  = "FD-200"
	aLeg3  = "FD-300"
	aOpen  = "FD-400"
	hex64  = "0000000000000000000000000000000000000000000000000000000000000000"
	aSDD1P = "fd/" + aFD + "/sdd/" + aSDD1 + "/finalization.json"
)

// archRoot is the command tree of the archive tests: archive, contract,
// lifecycle and the record commands that build the fixture.
func archRoot() *cobra.Command {
	root := &cobra.Command{Use: "forgia", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newArchiveCmd(), newContractCmd(), newLifecycleCmd(), newAttemptCmd(), newSDDCmd())
	return root
}

func archiveGoldenDir() string { return filepath.Join(filepath.Dir(goldenDir()), "archive") }

// archProject is a project with a finished paired FD (SDD-001 finalized,
// SDD-002 cancelled, FD closed), two closed legacy FDs (FD-100 with one SDD),
// a third closed legacy FD and one still open.
type archProject struct {
	*recProject
	goldens int
}

func legacyDocCLI(id, status, body string) string {
	return "---\nid: " + id + "\ntitle: Legacy " + id + "\nstatus: " + status + "\n---\n\n" + body + "\n"
}

func newArchProject(t *testing.T) *archProject {
	t.Helper()
	rp := newRecProject(t)
	f := rp.acceptFlow("a-1")
	rp.advance(1)
	if r := rp.send(finalizePayload("a-1", f.decision, rp.rev, "tests first"), "sdd", "finalize", aFD, aSDD1, "--payload", "-", "--json"); r.exit != 0 {
		t.Fatalf("finalize: %v", r)
	}
	rp.createSDD(aFD, aSDD2)
	rp.cancel(aFD, aSDD2)
	rp.advance(1)
	if r := rp.run("", with([]string{"lifecycle", "set", aFD, "--to", "closed", "--reason", "done", "--expected-revision", rp.lifecycleRev(aFD)}, planner...)...); r.exit != 0 {
		t.Fatalf("close FD: %v", r)
	}
	rp.write(".forgia/fd/"+aLeg1+".md", legacyDocCLI(aLeg1, "closed", "Body of the first legacy FD."))
	rp.write(".forgia/sdd/"+aLeg1+"/SDD-001.md", legacyDocCLI("SDD-001", "done", "Legacy task."))
	rp.write(".forgia/fd/"+aLeg2+".md", legacyDocCLI(aLeg2, "closed", "Body of the second legacy FD."))
	rp.write(".forgia/fd/"+aLeg3+".md", legacyDocCLI(aLeg3, "closed", "Body of the third legacy FD."))
	rp.write(".forgia/fd/"+aOpen+".md", legacyDocCLI(aOpen, "in-progress", "Still open."))
	return &archProject{recProject: rp}
}

func (p *archProject) run(stdin string, args ...string) cliResult {
	p.t.Helper()
	return runWith(archRoot(), stdin, args...)
}

var (
	reHex   = regexp.MustCompile(`[0-9a-f]{64}`)
	rePack  = regexp.MustCompile(`pack-[0-9]{8}-[0-9a-f]{8}`)
	reTxn   = regexp.MustCompile(`tx-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}(-[0-9]{1,3})?`)
	reTime  = regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z`)
	reSize  = regexp.MustCompile(`"(size|bytes)":[0-9]+`)
	reTable = regexp.MustCompile(`<sha256>  [0-9]+  `)
	reBytes = regexp.MustCompile(`[0-9]+ bytes`)
)

// normalize replaces what depends on the toolchain, the clock and the temp
// directory: digests, pack and transaction names, times, sizes and the project.
func (p *archProject) normalize(s string) string {
	s = strings.ReplaceAll(s, p.dir, "<project>")
	s = reHex.ReplaceAllString(s, "<sha256>")
	s = rePack.ReplaceAllString(s, "<pack>")
	s = reTxn.ReplaceAllString(s, "<txn>")
	s = reTime.ReplaceAllString(s, "<time>")
	s = reSize.ReplaceAllString(s, `"$1":<n>`)
	s = reTable.ReplaceAllString(s, "<sha256>  <n>  ")
	return reBytes.ReplaceAllString(s, "<n> bytes")
}

// step runs one command, requires its exit code and compares (or with -update
// rewrites) its normalized record.
func (p *archProject) step(name string, wantExit int, stdin string, args ...string) cliResult {
	p.t.Helper()
	p.advance(1)
	res := p.run(stdin, args...)
	if res.exit != wantExit {
		p.t.Fatalf("%s: exit %d, want %d\nstdout: %s\nstderr: %s", name, res.exit, wantExit, res.stdout, res.stderr)
	}
	got := p.normalize(fmt.Sprintf("$ forgia %s\nexit: %d\n--- stdout\n%s--- stderr\n%s", strings.Join(args, " "), res.exit, res.stdout, res.stderr))
	path := filepath.Join(archiveGoldenDir(), name+".golden")
	p.goldens++
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			p.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			p.t.Fatal(err)
		}
		return res
	}
	want, err := os.ReadFile(path)
	if err != nil {
		p.t.Fatalf("golden %s: %v (run with -update)", name, err)
	}
	if string(want) != got {
		p.t.Fatalf("golden %s differs\n--- got\n%s\n--- want\n%s", name, got, want)
	}
	return res
}

// plain runs a command without a golden.
func (p *archProject) plain(wantExit int, stdin string, args ...string) cliResult {
	p.t.Helper()
	p.advance(1)
	res := p.run(stdin, args...)
	if res.exit != wantExit {
		p.t.Fatalf("%v: exit %d, want %d\nstdout: %s\nstderr: %s", args, res.exit, wantExit, res.stdout, res.stderr)
	}
	return res
}

// tree is the digest (path, mode, content) of the project.
func (p *archProject) tree() string {
	p.t.Helper()
	h := sha256.New()
	var paths []string
	err := filepath.WalkDir(p.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p.dir, path)
		// The archive directory and its lock file are created by any locking
		// command, even one that refuses; they carry no archived content.
		if rel == ".forgia/archive" || rel == ".forgia/archive/.archive.lock" {
			return nil
		}
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		p.t.Fatal(err)
	}
	sort.Strings(paths)
	for _, rel := range paths {
		fi, err := os.Lstat(filepath.Join(p.dir, rel))
		if err != nil {
			p.t.Fatal(err)
		}
		h.Write([]byte(rel + "|" + fi.Mode().String() + "|"))
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(filepath.Join(p.dir, rel))
			s := sha256.Sum256(b)
			h.Write(s[:])
		}
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// unchanged runs fn and requires the project tree to be the same afterwards.
func (p *archProject) unchanged(fn func()) {
	p.t.Helper()
	before := p.tree()
	fn()
	if p.tree() != before {
		p.t.Fatal("the project tree changed")
	}
}

// packJSON runs `archive pack ... --json` and returns {identity: revision}.
func (p *archProject) packJSON(args ...string) (map[string]string, map[string]any) {
	p.t.Helper()
	res := p.plain(0, "", append([]string{"archive", "pack"}, append(args, "--json")...)...)
	r := p.result(res)
	revs := map[string]string{}
	for _, it := range r["items"].([]any) {
		m := it.(map[string]any)
		revs[m["identity"].(string)] = m["item_revision"].(string)
	}
	return revs, r
}

func (p *archProject) openStore() *vault.Store {
	p.t.Helper()
	s, err := vault.OpenStore(p.dir)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = s.Close() })
	return s
}

// failure returns the error body of a --json failure.
func (p *archProject) failure(res cliResult) map[string]any {
	p.t.Helper()
	m := p.json(res)
	if m["ok"] != false {
		p.t.Fatalf("not a failure: %v", m)
	}
	return m["error"].(map[string]any)
}

func (p *archProject) rules(res cliResult) []string {
	p.t.Helper()
	var out []string
	if ds, ok := p.failure(res)["details"].([]any); ok {
		for _, d := range ds {
			out = append(out, d.(map[string]any)["rule"].(string))
		}
	}
	return out
}

func hasStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// holdArchiveLock holds the archive lock through a second Store handle while fn runs.
func (p *archProject) holdArchiveLock(fn func()) {
	p.t.Helper()
	other := p.openStore()
	ctx := context.Background()
	if err := archive.EnsureArchive(ctx, other, archive.Kit{}); err != nil {
		p.t.Fatal(err)
	}
	err := other.WithNamedLock(ctx, ".forgia/archive/.archive.lock", func(context.Context) error { fn(); return nil })
	if err != nil {
		p.t.Fatal(err)
	}
}

// TestArchiveCLIPackVerifyResolve walks pack, verify and resolve: usage errors,
// whole-request refusal, prune, idempotent repeat, --all with skipped items.
func TestArchiveCLIPackVerifyResolve(t *testing.T) {
	p := newArchProject(t)
	absent := p.tree()
	p.step("verify-absent-json", 0, "", "archive", "verify", "--json")
	p.step("verify-absent-text", 0, "", "archive", "verify")
	p.step("verify-deep-absent", 0, "", "archive", "verify", "--deep", "--json")
	if p.tree() != absent {
		t.Fatal("verify of an absent archive wrote files")
	}
	// usage errors (exit 2), nothing written
	p.unchanged(func() {
		p.step("pack-neither", 2, "", "archive", "pack")
		p.step("pack-both", 2, "", "archive", "pack", "--all", "sdd:"+aFD+"/"+aSDD1)
		p.step("pack-with-revision", 2, "", "archive", "pack", "sdd:"+aFD+"/"+aSDD1+"@"+hex64, "--json")
		p.step("pack-bad-identity", 2, "", "archive", "pack", "nonsense", "--json")
		p.step("pack-lock-wait-low", 2, "", "archive", "pack", "--all", "--lock-wait", "50ms", "--json")
		p.step("pack-lock-wait-high", 2, "", "archive", "pack", "--all", "--lock-wait", "16s", "--json")
		p.step("pack-unknown-flag", 2, "", "archive", "pack", "--nope", "--json")
		p.step("repack-bad-name", 2, "", "archive", "repack", "not-a-pack", "--json")
		p.step("repack-neither", 2, "", "archive", "repack")
	})
	// whole-request refusal: the FD still has active SDDs, FD-400 is open
	p.unchanged(func() {
		res := p.step("pack-blocker-json", 1, "", "archive", "pack", "fd:"+aFD, "legacy-fd:"+aOpen, "--json")
		if rules := p.rules(res); len(rules) < 2 {
			t.Fatalf("blockers: %v", rules)
		}
		p.step("pack-blocker-text", 1, "", "archive", "pack", "fd:"+aFD, "legacy-fd:"+aOpen)
	})
	// pack with prune: the SDDs and legacy FD-100
	revs, r := p.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "legacy-fd:"+aLeg1, "--prune")
	if r["written"] != true || r["state"] != "done" || len(revs) != 3 {
		t.Fatalf("pack: %v", r)
	}
	for _, gone := range []string{".forgia/fd/" + aFD + "/sdd/" + aSDD1, ".forgia/fd/" + aFD + "/sdd/" + aSDD2, ".forgia/fd/" + aLeg1 + ".md", ".forgia/sdd/" + aLeg1} {
		if _, err := os.Stat(filepath.Join(p.dir, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s was not pruned", gone)
		}
	}
	// text mode: the paired FD and legacy FD-200, pruned
	p.step("pack-text-prune", 0, "", "archive", "pack", "fd:"+aFD, "legacy-fd:"+aLeg2, "--prune")
	// --all: FD-300 is packed, FD-400 is skipped with its blockers
	res := p.step("pack-all-json", 0, "", "archive", "pack", "--all", "--json")
	if sk := p.result(res)["skipped"].([]any); len(sk) != 1 || sk[0].(map[string]any)["identity"] != "legacy-fd:"+aOpen {
		t.Fatalf("skipped: %v", sk)
	}
	p.step("pack-all-text", 0, "", "archive", "pack", "--all")
	p.step("pack-repeat-noop", 0, "", "archive", "pack", "legacy-fd:"+aLeg3, "--json")
	p.step("verify-clean-json", 0, "", "archive", "verify", "--json")
	p.step("verify-deep-text", 0, "", "archive", "verify", "--deep")

	// resolve
	sdd1 := "sdd:" + aFD + "/" + aSDD1
	res = p.step("resolve-pinned-json", 0, "", "archive", "resolve", sdd1+"@"+revs[sdd1], "--json")
	rr := p.result(res)
	if rr["item_revision"] != revs[sdd1] || rr["terminal"] != "finalized" {
		t.Fatalf("resolve: %v", rr)
	}
	p.step("resolve-unpinned-text", 0, "", "archive", "resolve", sdd1)
	p.step("resolve-fd-json", 0, "", "archive", "resolve", "fd:"+aFD, "--json")
	p.step("resolve-legacy-json", 0, "", "archive", "resolve", "legacy-fd:"+aLeg1, "--json")
	res = p.step("resolve-unknown-json", 2, "", "archive", "resolve", "fd:FD-zzz", "--json")
	if !hasStr(p.rules(res), "item_not_found") || !strings.Contains(p.failure(res)["message"].(string), "no archived item for fd:FD-zzz") {
		t.Fatalf("unknown: %v", p.failure(res))
	}
	p.step("resolve-unknown-revision", 2, "", "archive", "resolve", sdd1+"@"+hex64)
	p.step("resolve-neither", 2, "", "archive", "resolve")
	p.step("resolve-both", 2, "", "archive", "resolve", sdd1, "--release", "r-1")
	p.step("resolve-bad-identity", 2, "", "archive", "resolve", "zzz")
	p.step("resolve-release-unknown", 2, "", "archive", "resolve", "--release", "nope", "--json")
	if t.Failed() {
		return
	}
	if p.goldens < 20 {
		t.Fatalf("only %d goldens", p.goldens)
	}
}

// TestArchiveCLIReleaseExtractRecover walks releases, extraction targets, the
// lock, interrupted transactions, verify findings and repack.
func TestArchiveCLIReleaseExtractRecover(t *testing.T) {
	p := newArchProject(t)
	revs, _ := p.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "legacy-fd:"+aLeg1)
	sdd1 := "sdd:" + aFD + "/" + aSDD1
	leg1 := "legacy-fd:" + aLeg1
	pin1, pinL := sdd1+"@"+revs[sdd1], leg1+"@"+revs[leg1]

	// release create
	p.step("release-no-summary", 2, "", "archive", "release", "create", "r-1", pin1)
	p.step("release-both-summaries", 2, "", "archive", "release", "create", "r-1", "--summary", "x", "--summary-file", "s.txt", pin1)
	p.step("release-two-stdin", 2, "[]", "archive", "release", "create", "r-1", "--summary-file", "-", "--items-file", "-")
	p.step("release-missing-revision", 2, "", "archive", "release", "create", "r-1", "--summary", "S", sdd1, "--json")
	p.step("release-unknown-item", 2, "", "archive", "release", "create", "r-1", "--summary", "S", "fd:FD-zzz@"+hex64, "--json")
	p.step("release-empty", 1, "", "archive", "release", "create", "r-1", "--summary", "S", "--json")
	p.step("release-duplicate", 1, "", "archive", "release", "create", "r-1", "--summary", "S", pin1, pin1, "--json")
	p.unchanged(func() { p.plain(1, "", "archive", "release", "create", "bad name!", "--summary", "S", pin1) })
	res := p.step("release-create-stdin-summary", 0, "First release.\n", "archive", "release", "create", "r-1", "--summary-file", "-", pin1, pinL, "--json")
	if p.result(res)["written"] != true {
		t.Fatalf("create: %v", p.result(res))
	}
	relBytes, err := os.ReadFile(filepath.Join(p.dir, ".forgia/archive/releases/r-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.write("items.json", `["`+pin1+`","`+pinL+`"]`)
	p.write("summary.txt", "First release.\n")
	res = p.plain(0, "", "archive", "release", "create", "r-1", "--summary-file", "summary.txt", "--items-file", "items.json", "--json")
	if p.result(res)["written"] != false {
		t.Fatalf("identical repeat wrote: %v", p.result(res))
	}
	p.step("release-conflict", 3, "", "archive", "release", "create", "r-1", "--summary", "Another summary.", pin1, "--json")
	p.step("release-items-stdin", 0, `["`+pinL+`"]`, "archive", "release", "create", "r-2", "--summary", "Second.", "--items-file", "-", "--json")
	p.step("release-show-json", 0, "", "archive", "release", "show", "r-1", "--json")
	p.step("release-show-text", 0, "", "archive", "release", "show", "r-1")
	p.step("release-show-unknown", 2, "", "archive", "release", "show", "nope", "--json")
	p.step("resolve-release-json", 0, "", "archive", "resolve", "--release", "r-1", "--json")
	p.step("resolve-release-text", 0, "", "archive", "resolve", "--release", "r-1")

	// extract
	p.unchanged(func() {
		p.step("extract-no-to", 2, "", "archive", "extract", pin1)
		p.step("extract-no-revision", 2, "", "archive", "extract", sdd1, "--to", "out")
		p.step("extract-neither", 2, "", "archive", "extract", "--to", "out")
	})
	res = p.step("extract-relative-json", 0, "", "archive", "extract", pin1, "--to", "out", "--json")
	ex := p.result(res)
	if ex["layout"] != "<item_revision>/<logical_path>" || ex["items"] != json_n(1) {
		t.Fatalf("extract: %v", ex)
	}
	got, err := os.ReadFile(filepath.Join(p.dir, "out", revs[sdd1], aSDD1P))
	if err != nil || !strings.Contains(string(got), "decision") && len(got) == 0 {
		t.Fatalf("extracted file: %v", err)
	}
	p.step("extract-target-exists", 1, "", "archive", "extract", pin1, "--to", "out", "--json")
	p.step("extract-release-text", 0, "", "archive", "extract", "--release", "r-1", "--to", "out-rel")
	if err := os.Symlink(filepath.Join(p.dir, "out"), filepath.Join(p.dir, "link")); err != nil {
		t.Fatal(err)
	}
	res = p.step("extract-target-symlink", 1, "", "archive", "extract", pin1, "--to", "link", "--json")
	if !hasStr(p.rules(res), "target_symlink") {
		t.Fatalf("symlink: %v", p.failure(res))
	}
	res = p.step("extract-parent-invalid", 1, "", "archive", "extract", pin1, "--to", "no/such/parent", "--json")
	if !hasStr(p.rules(res), "target_parent_invalid") {
		t.Fatalf("parent: %v", p.failure(res))
	}
	res = p.step("extract-in-vault", 1, "", "archive", "extract", pin1, "--to", ".forgia/inside", "--json")
	if !hasStr(p.rules(res), "target_in_vault") {
		t.Fatalf("vault: %v", p.failure(res))
	}
	origDeny, err := os.ReadFile(filepath.Join(p.dir, ".forgia/guardrails/deny.toml"))
	if err != nil {
		t.Fatal(err)
	}
	p.write(".forgia/guardrails/deny.toml", "[read]\npatterns = [\"**/finalization.json\"]\n")
	p.unchanged(func() { p.step("extract-read-denied", 4, "", "archive", "extract", pin1, "--to", "denied", "--json") })
	if _, err := os.Stat(filepath.Join(p.dir, "denied")); !os.IsNotExist(err) {
		t.Fatal("a denied extraction created its target")
	}
	p.write(".forgia/guardrails/deny.toml", string(origDeny))

	// the lock
	p.holdArchiveLock(func() {
		p.unchanged(func() {
			res := p.step("pack-lock-wait-json", 3, "", "archive", "pack", "--all", "--lock-wait", "100ms", "--json")
			if !hasStr(p.rules(res), "archive_locked") {
				t.Fatalf("lock: %v", p.failure(res))
			}
			p.step("recover-lock-wait-text", 3, "", "archive", "recover", "--lock-wait", "100ms")
			p.plain(3, "", "archive", "verify", "--lock-wait", "100ms")
			p.plain(3, "", "archive", "repack", "--all", "--lock-wait", "100ms")
			p.plain(3, "", "archive", "release", "create", "r-9", "--summary", "S", pin1, "--lock-wait", "100ms")
		})
		// reads take no lock and never wait
		p.plain(0, "", "archive", "resolve", pin1)
		p.plain(0, "", "archive", "release", "show", "r-1")
	})

	// an interrupted pack: a simulated crash after the journal was written
	store := p.openStore()
	k, kctx, cancel, err := archiveKit(context.Background(), store, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	k.Step = archive.StepFunc(func(pt string) error {
		if pt == "pack.plan.after_journal" {
			return fmt.Errorf("simulated crash")
		}
		return nil
	})
	if _, err := archive.Pack(kctx, store, k, archive.PackRequest{Identities: []string{"legacy-fd:" + aLeg2}, Now: commandTime()}); err == nil {
		t.Fatal("the simulated crash did not stop the pack")
	}
	res = p.step("pack-journal-unfinished", 1, "", "archive", "pack", "legacy-fd:"+aLeg3, "--json")
	if !hasStr(p.rules(res), "journal_unfinished") {
		t.Fatalf("journal: %v", p.failure(res))
	}
	p.step("verify-unfinished-journal", 1, "", "archive", "verify", "--json")
	p.step("resolve-before-recover", 2, "", "archive", "resolve", "legacy-fd:"+aLeg2)
	res = p.step("recover-json", 0, "", "archive", "recover", "--json")
	if js := p.result(res)["journals"].([]any); len(js) != 1 || js[0].(map[string]any)["to"] != "aborted" {
		t.Fatalf("recover: %v", p.result(res))
	}
	treeAfter := p.tree()
	res = p.step("recover-second-noop", 0, "", "archive", "recover", "--json")
	if len(p.result(res)["journals"].([]any)) != 0 || p.tree() != treeAfter {
		t.Fatal("a second recover is not a no-op")
	}
	p.plain(0, "", "archive", "pack", "legacy-fd:"+aLeg2, "legacy-fd:"+aLeg3)
	p.plain(0, "", "archive", "resolve", "legacy-fd:"+aLeg2)

	// verify: a warning alone is exit 0, an error is exit 1
	p.write(".forgia/archive/packs/stray.txt", "x")
	res = p.step("verify-warning-only", 0, "", "archive", "verify", "--json")
	if r := p.result(res); r["verified"] != true || len(r["issues"].([]any)) == 0 {
		t.Fatalf("warning-only: %v", r)
	}
	if err := os.Remove(filepath.Join(p.dir, ".forgia/archive/packs/stray.txt")); err != nil {
		t.Fatal(err)
	}

	// repack: a corrupt journal makes recover incomplete; repack merges the packs
	res = p.step("repack-all-json", 0, "", "archive", "repack", "--all", "--json")
	if p.result(res)["written"] != true {
		t.Fatalf("repack: %v", p.result(res))
	}
	p.step("repack-again-noop", 0, "", "archive", "repack", "--all")
	p.step("verify-after-repack", 0, "", "archive", "verify", "--deep", "--json")
	if b, _ := os.ReadFile(filepath.Join(p.dir, ".forgia/archive/releases/r-1.json")); string(b) != string(relBytes) {
		t.Fatal("repack changed a release index")
	}
	p.step("resolve-after-repack", 0, "", "archive", "resolve", "--release", "r-1", "--json")
	p.write(".forgia/archive/journal/tx-20261205T101500Z-0000abcd.json", "{not json")
	p.step("recover-corrupt-journal", 1, "", "archive", "recover", "--json")
	p.step("verify-corrupt-journal", 1, "", "archive", "verify", "--json")
	if p.goldens < 30 {
		t.Fatalf("only %d goldens in this test", p.goldens)
	}
}

func json_n(n int) any { return json.Number(fmt.Sprint(n)) }
