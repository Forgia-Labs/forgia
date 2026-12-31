package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
)

// FD-017 SDD-001 with the built binary: managed initialization without the
// Dev Guide (I-01, I-03, I-04, I-05, I-07) and both authoring contexts through
// the real wiring (C-03, C-04, C-05, C-06, C-08, C-09, K-02 to K-04, K-06).
// The unmanaged half (I-02, I-06, I-07) is in fd017_base_test.go.

var fd017ManagedInit = []string{"init", "--steering", "--steering-release", "0.9.2", "--steering-local-directory", steeringtest.SourceDir}

// fd017ManagedProject runs `forgia init --steering` in an empty project.
func fd017ManagedProject(t *testing.T, env []string) (dir, stdout string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := fd010Run(t, env, dir, time.Minute, fd017ManagedInit...)
	if r.code != 0 {
		t.Fatalf("init --steering: exit %d: %s", r.code, r.stderr)
	}
	return dir, r.stdout
}

func fd017NoDevGuide(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, ".forgia", "dev-guide")); !os.IsNotExist(err) {
		t.Fatalf("the managed vault has a dev-guide entry: %v", err)
	}
	if tree := fd017Tree(t, dir); strings.Contains(tree, "dev-guide") {
		t.Fatalf("a path of the managed vault names dev-guide:\n%s", tree)
	}
}

// fd017JSON runs a command with --json in env and returns its result object.
func fd017JSON(t *testing.T, env []string, dir string, want int, args ...string) map[string]any {
	t.Helper()
	r := fd010Run(t, env, dir, time.Minute, append(args, "--json")...)
	if r.code != want {
		t.Fatalf("forgia %v: exit %d, want %d\n%s%s", args, r.code, want, r.stdout, r.stderr)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &m); err != nil {
		t.Fatalf("forgia %v: not one JSON line: %q", args, r.stdout)
	}
	if want != 0 {
		return m["error"].(map[string]any)
	}
	return m["result"].(map[string]any)
}

// fd017Add activates generated packages through the CLI, offline.
func fd017Add(t *testing.T, env []string, dir string, pkgs ...steeringtest.Package) {
	t.Helper()
	for _, p := range pkgs {
		steeringtest.WriteFile(t, dir, steeringtest.SourceDir+"/"+p.Asset(), p.Archive)
		fd017JSON(t, env, dir, 0, "steering", "add", p.Spec.ID+"@"+p.Spec.Version, "--source", "project",
			"--asset", p.Asset(), "--sha256", p.ArchiveSHA256, "--package-digest", p.PackageDigest)
	}
}

func fd017Pair(t *testing.T) (alpha, beta steeringtest.Package) {
	t.Helper()
	return steeringtest.Build(t, steeringtest.MarkedSpec("alpha-guides", "1.0.0", "one", "two")),
		steeringtest.Build(t, steeringtest.MarkedSpec("beta-guides", "2.1.0", "one", "two"))
}

func fd017Markers(text string, pkgs ...steeringtest.Package) []string {
	out := []string{}
	for _, p := range pkgs {
		for _, g := range p.Spec.Guides {
			if m := steeringtest.Marker(p.Spec.ID, g.ID); strings.Contains(text, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// I-01: `forgia init --steering` in an empty project writes no path under
// .forgia/dev-guide and the steering manifest; the closing text has no Dev
// Guide step and names forgia steering. Everything else is what the base
// writes for an unmanaged vault.
// I-03: a second init in that vault, with and without --steering, creates no
// dev-guide entry and changes nothing else.
func TestFD017ManagedInitWithoutDevGuide(t *testing.T) {
	env := fd017Env(t)
	dir, stdout := fd017ManagedProject(t, env)
	fd017NoDevGuide(t, dir)
	manifest, err := os.ReadFile(filepath.Join(dir, ".forgia", "steering.toml"))
	if err != nil || !strings.Contains(string(manifest), "forgia.steering-project/v1") {
		t.Fatalf("steering.toml: %q %v", manifest, err)
	}
	fd017IgnoreIsTemplate(t, dir)

	// the closing text: the base text with the one Dev Guide line replaced
	base, err := os.ReadFile(filepath.Join(fd017BaseDir, "init-unmanaged.stdout"))
	if err != nil {
		t.Fatal(err)
	}
	const devGuideStep = "  2. Review .forgia/dev-guide/lang/ conventions for your stack\n"
	const steeringStep = "  2. Select the steering packages for your stack: forgia steering add (see forgia steering --help)\n"
	if !strings.Contains(string(base), devGuideStep) {
		t.Fatal("the base closing text has no Dev Guide step")
	}
	want := strings.Replace(string(base), devGuideStep, steeringStep, 1)
	if got := strings.ReplaceAll(stdout, dir, "{{DIR}}"); got != want {
		t.Fatalf("closing text of a managed init:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(stdout, "dev-guide") || strings.Contains(stdout, "Dev Guide") || !strings.Contains(stdout, "forgia steering") {
		t.Fatalf("the closing text names the Dev Guide or lacks forgia steering:\n%s", stdout)
	}

	// the tree: the unmanaged tree of the base without dev-guide, plus the manifest
	baseTree, err := os.ReadFile(filepath.Join(fd017BaseDir, "init-unmanaged.tree"))
	if err != nil {
		t.Fatal(err)
	}
	var wantLines []string
	for _, line := range strings.Split(strings.TrimSuffix(string(baseTree), "\n"), "\n") {
		if !strings.Contains(line, " .forgia/dev-guide") {
			wantLines = append(wantLines, line)
		}
	}
	tree := fd017Tree(t, dir)
	var gotLines []string
	manifestLines := 0
	for _, line := range strings.Split(strings.TrimSuffix(tree, "\n"), "\n") {
		if strings.HasPrefix(line, "f .forgia/steering.toml ") {
			manifestLines++
			continue
		}
		gotLines = append(gotLines, line)
	}
	if manifestLines != 1 || !reflect.DeepEqual(gotLines, wantLines) {
		t.Fatalf("the managed vault is not the base vault without its Dev Guide plus steering.toml:\n%s\nwant (plus steering.toml):\n%s",
			tree, strings.Join(wantLines, "\n"))
	}

	// I-03
	for _, args := range [][]string{{"init"}, fd017ManagedInit, {"init"}} {
		r := fd010Run(t, env, dir, time.Minute, args...)
		if r.code != 0 {
			t.Fatalf("%v again: exit %d: %s", args, r.code, r.stderr)
		}
		if strings.Contains(r.stdout, "dev-guide") || !strings.Contains(r.stdout, "forgia steering") {
			t.Fatalf("%v again: closing text:\n%s", args, r.stdout)
		}
		if again := fd017Tree(t, dir); again != tree {
			t.Fatalf("%v again changed the managed vault:\n%s", args, again)
		}
	}
}

// I-04: `forgia steering init` in a 0.9.1 scaffold, then `forgia init`: the
// Dev Guide files are untouched and none is added; the generated ignore file
// is not edited; one warning lists its lines that block a clone resume, with
// the repair. I-05: with the template ignore file there is no warning.
func TestFD017SteeringInitInAScaffoldOf091(t *testing.T) {
	env := fd017Env(t)
	dir := t.TempDir()
	if r := fd010Run(t, env, dir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("init: exit %d: %s", r.code, r.stderr)
	}
	steeringInit := []string{"steering", "init", "--release", "0.9.2", "--local-directory", steeringtest.SourceDir}

	// I-05 first, on a copy of the fresh scaffold (template ignore file)
	clean := t.TempDir()
	copyTree(t, dir, clean)
	if res := fd017JSON(t, env, clean, 0, steeringInit...); res["warnings"] != nil || res["written"] != true {
		t.Fatalf("steering init with the template ignore file: %v", res)
	}
	textDir := t.TempDir()
	copyTree(t, dir, textDir)
	if r := fd010Run(t, env, textDir, time.Minute, steeringInit...); r.code != 0 || strings.Contains(r.stderr, "warning") {
		t.Fatalf("steering init with the template ignore file, text mode: exit %d stderr %q", r.code, r.stderr)
	}

	// the 0.9.1 scaffold: the five-line generated ignore file, written explicitly
	const fiveLine = "# Local-only files\nlogs/\nrun/\n*.pid\n.beads/\n"
	ignorePath := filepath.Join(dir, ".forgia", ".gitignore")
	if err := os.WriteFile(ignorePath, []byte(fiveLine), 0o644); err != nil {
		t.Fatal(err)
	}
	// one Dev Guide file is missing, so that an init that adds one would show
	missing := filepath.Join(dir, ".forgia", "dev-guide", "lang", "go.md")
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	before := fd017Tree(t, dir)

	res := fd017JSON(t, env, dir, 0, steeringInit...)
	warnings, _ := res["warnings"].([]any)
	if len(warnings) != 1 || res["written"] != true {
		t.Fatalf("want one warning and a written selection, got %v", res)
	}
	for _, want := range []string{".authoring.lock is not excluded", "archive/.archive.lock is not excluded",
		`"logs/"`, `"run/"`, `"*.pid"`, `".beads/"`, "/.authoring.lock, /archive/.archive.lock", "forgia migration plan"} {
		if !strings.Contains(warnings[0].(string), want) {
			t.Errorf("the warning lacks %q: %s", want, warnings[0])
		}
	}
	if b, err := os.ReadFile(ignorePath); err != nil || string(b) != fiveLine {
		t.Fatalf("the generated ignore file was edited: %q %v", b, err)
	}
	afterSteering := fd017Tree(t, dir)
	manifestLine := ""
	for _, line := range strings.Split(afterSteering, "\n") {
		if strings.HasPrefix(line, "f .forgia/steering.toml ") {
			manifestLine = line
		}
	}
	withoutManifest := strings.Replace(afterSteering, manifestLine+"\n", "", 1)
	if manifestLine == "" || withoutManifest != before {
		t.Fatalf("steering init changed more than the manifest:\n%s\nbefore:\n%s", afterSteering, before)
	}
	// the same in text mode, in a scaffold of its own: the warning goes to stderr
	textDir = t.TempDir()
	if r := fd010Run(t, env, textDir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("init: exit %d: %s", r.code, r.stderr)
	}
	if err := os.WriteFile(filepath.Join(textDir, ".forgia", ".gitignore"), []byte(fiveLine), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := fd010Run(t, env, textDir, time.Minute, steeringInit...); r.code != 0 || !strings.Contains(r.stderr, "warning: .forgia/.gitignore blocks resuming") ||
		strings.Contains(r.stdout, "warning") {
		t.Fatalf("text mode: exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}

	// then init: the vault is managed now
	r := fd010Run(t, env, dir, time.Minute, "init")
	if r.code != 0 {
		t.Fatalf("init in the managed scaffold: exit %d: %s", r.code, r.stderr)
	}
	if got := fd017Tree(t, dir); got != afterSteering {
		t.Fatalf("init touched the managed scaffold (a Dev Guide file added or changed, or the ignore file edited):\n%s\nbefore:\n%s", got, afterSteering)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("init added a Dev Guide file to a managed vault: %v", err)
	}
	if strings.Contains(r.stdout, "dev-guide") {
		t.Fatalf("closing text in a managed vault:\n%s", r.stdout)
	}
}

// I-07: status, validate, doctor, skill and the start of both MCP servers in
// the vault of I-01 create no dev-guide directory and change nothing.
func TestFD017OpeningAManagedVaultCreatesNoDevGuide(t *testing.T) {
	env, home := fd017EnvHome(t)
	fd017Harness(t, home, "")
	dir, _ := fd017ManagedProject(t, env)
	// the logs directory is removed too: nothing re-creates a directory on open
	if err := os.RemoveAll(filepath.Join(dir, ".forgia", "logs")); err != nil {
		t.Fatal(err)
	}
	before := fd017Tree(t, dir)
	for _, args := range [][]string{
		{"status"}, {"validate", "FD-001"}, {"doctor"}, {"skill", "fd-new", "x"}, {"mcp", "serve"},
		{"mcp", "serve", "--authoring", "--project-root", dir}, {"steering", "resolve"},
	} {
		r := fd010Run(t, env, dir, time.Minute, args...) // stdin is empty: a server stops at once
		if args[0] != "validate" && args[0] != "doctor" && r.code != 0 {
			t.Fatalf("%v: exit %d: %s", args, r.code, r.stderr)
		}
		fd017NoDevGuide(t, dir)
	}
	if after := fd017Tree(t, dir); after != before {
		t.Fatalf("opening the managed vault changed it:\n%s\nbefore:\n%s", after, before)
	}
}

// C-03, C-04, C-05, C-06, C-08 and C-09 through the authoring server of the
// built binary: the index equals `forgia steering resolve --json` field by
// field, a named guide is appended, the refusals have their codes, and the
// catalogues have 20 and 31 tools.
func TestFD017AuthoringContextOfAManagedVault(t *testing.T) {
	env := fd017Env(t)
	dir, _ := fd017ManagedProject(t, env)
	alpha, beta := fd017Pair(t)

	context := func(t *testing.T, args map[string]any) (map[string]any, bool) {
		t.Helper()
		c := startAuthoring(t, env, t.TempDir(), "--project-root", dir, "--authoring")
		defer c.close()
		c.rpc("initialize", nil)
		return c.tool("forgia_vault_authoring_context", args)
	}

	// C-02: no package yet
	resolved := fd017JSON(t, env, dir, 0, "steering", "resolve")
	r, isErr := context(t, map[string]any{"kind": "fd"})
	st := asMap(r["steering"])
	if isErr || st["pins_revision"] != resolved["pins_revision"] || len(asList(st["guides"])) != 0 || st["guides"] == nil || r["warnings"] != nil {
		t.Fatalf("empty managed vault: %v", r["steering"])
	}

	fd017Add(t, env, dir, alpha, beta)
	resolved = fd017JSON(t, env, dir, 0, "steering", "resolve")
	want := asList(resolved["documents"])
	if len(want) != 4 {
		t.Fatalf("steering resolve: %v", resolved)
	}
	for _, d := range want {
		delete(asMap(d), "package_digest") // the index has the ten fields of FD-017
	}
	for _, kind := range []string{"architecture", "fd", "sdd", "contract"} {
		r, isErr := context(t, map[string]any{"kind": kind})
		st := asMap(r["steering"])
		if isErr || st["pins_revision"] != resolved["pins_revision"] || !reflect.DeepEqual(st["guides"], want) {
			t.Fatalf("%s: index\n got %v\nwant %v", kind, st["guides"], want)
		}
		text, _ := json.Marshal(r)
		if got := fd017Markers(string(text), alpha, beta); len(got) != 0 {
			t.Fatalf("%s: guide text without guides: %v", kind, got)
		}
		for _, d := range asList(r["documents"]) {
			if p := asMap(d)["path"].(string); strings.HasPrefix(p, ".forgia/steering/") || strings.HasPrefix(p, ".forgia/dev-guide") {
				t.Fatalf("%s: document %s", kind, p)
			}
		}
	}

	// C-04: one named guide
	r, isErr = context(t, map[string]any{"kind": "sdd", "guides": []any{beta.Ref("one")}})
	docs := asList(r["documents"])
	last := asMap(docs[len(docs)-1])
	if isErr || last["path"] != beta.Path("one") || !strings.Contains(last["content"].(string), steeringtest.Marker("beta-guides", "one")) ||
		last["revision"] != fileHash(t, filepath.Join(dir, filepath.FromSlash(beta.Path("one")))) {
		t.Fatalf("the named guide is not the last document: %v", last)
	}
	text, _ := json.Marshal(r)
	if got := fd017Markers(string(text), alpha, beta); len(got) != 1 {
		t.Fatalf("markers with one named guide: %v", got)
	}

	// C-05: refusals
	for name, guides := range map[string]any{
		"unknown": []any{"steering:alpha-guides@1.0.0#three"},
		"twice":   []any{alpha.Ref("one"), alpha.Ref("one")},
	} {
		r, isErr := context(t, map[string]any{"kind": "fd", "guides": guides})
		if !isErr || asMap(r["error"])["code"] != "invalid_input" || len(r) != 1 {
			t.Fatalf("%s: %v", name, r)
		}
	}

	// C-08: a Dev Guide left in the managed vault
	steeringtest.WriteFile(t, dir, ".forgia/dev-guide/lang/go.md", []byte("DEV-GUIDE-MARKER\n"))
	r, isErr = context(t, map[string]any{"kind": "fd"})
	warnings := asList(r["warnings"])
	text, _ = json.Marshal(r)
	if isErr || len(warnings) != 1 || !strings.Contains(warnings[0].(string), "forgia migration plan") || strings.Contains(string(text), "DEV-GUIDE-MARKER") {
		t.Fatalf("leftover Dev Guide: warnings %v", r["warnings"])
	}

	// C-06 and C-11: a guide changed on disk, alone and beside a named guide
	steeringtest.WriteFile(t, dir, alpha.Path("two"), []byte("# two\n\nchanged\n"))
	for _, args := range []map[string]any{{"kind": "fd"}, {"kind": "fd", "guides": []any{beta.Ref("one")}}} {
		r, isErr := context(t, args)
		e := asMap(r["error"])
		details := asList(e["details"])
		if !isErr || e["code"] != "precondition_failed" || len(details) != 1 || asMap(details[0])["rule"] != "steering_modified" ||
			asMap(details[0])["path"] != alpha.Path("two") || len(r) != 1 {
			t.Fatalf("%v with a changed guide: %v", args, r)
		}
	}

	// C-09: the catalogues
	for mode, want := range map[string]int{"authoring": 20, "ordinary": 31} {
		args := []string{}
		if mode == "authoring" {
			args = []string{"--project-root", dir, "--authoring"}
		}
		c := startAuthoring(t, env, dir, args...)
		c.rpc("initialize", nil)
		tools := asList(asMap(c.rpc("tools/list", nil)["result"])["tools"])
		vaultTools := 0
		for _, tl := range tools {
			if strings.HasPrefix(asMap(tl)["name"].(string), "forgia_vault_") {
				vaultTools++
			}
		}
		c.close()
		if vaultTools != want {
			t.Fatalf("%s catalogue: %d vault tools, want %d", mode, vaultTools, want)
		}
	}
}

// K-02, K-03, K-04 and K-06 with the built binary: the prompt the harness
// receives holds the index and exactly the named guides; a guide that cannot
// be named is a usage error (exit 2); a changed guide fails the run.
func TestFD017SkillGuideWithTheBinary(t *testing.T) {
	env, home := fd017EnvHome(t)
	record := filepath.Join(t.TempDir(), "prompt")
	fd017Harness(t, home, record)
	dir, _ := fd017ManagedProject(t, env)
	alpha, beta := fd017Pair(t)
	fd017Add(t, env, dir, alpha, beta)

	run := func(args ...string) fd010Result {
		_ = os.Remove(record)
		return fd010Run(t, env, dir, time.Minute, append([]string{"skill", "fd-new"}, args...)...)
	}
	if r := run("topic"); r.code != 0 {
		t.Fatalf("skill: exit %d: %s%s", r.code, r.stdout, r.stderr)
	}
	prompt := fd010Read(t, record)
	if !strings.Contains(prompt, "## Steering guides (index)\n") || !strings.Contains(prompt, `"ref":"`+beta.Ref("two")+`"`) {
		t.Fatalf("the prompt lacks the index:\n%.1500s", prompt)
	}
	if got := fd017Markers(prompt, alpha, beta); len(got) != 0 {
		t.Fatalf("guide text without --guide: %v", got)
	}

	if r := run("--guide", beta.Ref("two"), "--guide", alpha.Ref("one"), "topic"); r.code != 0 {
		t.Fatalf("skill --guide: exit %d: %s%s", r.code, r.stdout, r.stderr)
	}
	prompt = fd010Read(t, record)
	i, j := strings.Index(prompt, steeringtest.Marker("beta-guides", "two")), strings.Index(prompt, steeringtest.Marker("alpha-guides", "one"))
	if got := fd017Markers(prompt, alpha, beta); len(got) != 2 || i < 0 || j < i {
		t.Fatalf("named guides in the prompt: %v (positions %d, %d)", got, i, j)
	}

	// K-04
	if r := run("--guide", "steering:alpha-guides@1.0.0#three"); r.code != 2 || fd010Exists(record) {
		t.Fatalf("unknown ref: exit %d, harness ran %v: %s", r.code, fd010Exists(record), r.stderr)
	}
	unmanaged := t.TempDir()
	if r := fd010Run(t, env, unmanaged, time.Minute, "init"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	_ = os.Remove(record)
	if r := fd010Run(t, env, unmanaged, time.Minute, "skill", "fd-new", "--guide", alpha.Ref("one")); r.code != 2 || fd010Exists(record) {
		t.Fatalf("--guide in an unmanaged vault: exit %d: %s", r.code, r.stderr)
	}

	// K-06
	steeringtest.WriteFile(t, dir, beta.Path("one"), []byte("# one\n\nchanged\n"))
	if r := run("--guide", alpha.Ref("one")); r.code != 1 || !strings.Contains(r.stderr, "steering_modified") || fd010Exists(record) {
		t.Fatalf("a changed guide: exit %d, harness ran %v: %s", r.code, fd010Exists(record), r.stderr)
	}
}

// C-09 and the help exception of K: against the stored v0.8.0 goldens,
// `forgia skill --help` differs by exactly the one --guide line, and the
// definition of forgia_vault_authoring_context by the kind enum (FD-012) and
// the one optional guides property. No golden is rewritten.
func TestFD017CompatibilityExceptionsAreExact(t *testing.T) {
	dir := fixtureCopy(t, false)
	got := runCompat(t, dir, nil, "skill", "--help")
	want := golden(t, "cli-help-skill")
	var added []string
	wantLines := strings.Split(want.stdout, "\n")
	i := 0
	for _, line := range strings.Split(got.stdout, "\n") {
		if i < len(wantLines) && line == wantLines[i] {
			i++
			continue
		}
		added = append(added, line)
	}
	if i != len(wantLines) || len(added) != 1 || added[0] != skillGuideHelpLine {
		t.Fatalf("skill --help differs from the golden by %q, want exactly the --guide line", added)
	}

	session := runCompat(t, dir, sessionInput(t, "authoring.jsonl"), "mcp", "serve", "--authoring", "--project-root", dir)
	_, gotFrames := responses(t, session.stdout)
	_, wantFrames := responses(t, golden(t, "mcp-authoring").stdout)
	gn, gd := toolDefs(t, gotFrames["10"])
	wn, wd := toolDefs(t, wantFrames["10"])
	if len(gn) != 20 || len(wn) != 15 {
		t.Fatalf("authoring catalogue: %d tools now, %d in the golden", len(gn), len(wn))
	}
	changed := []string{}
	for _, n := range wn {
		if marshal(gd[n]) != marshal(wd[n]) {
			changed = append(changed, n)
		}
	}
	if len(changed) != 1 || changed[0] != "forgia_vault_authoring_context" {
		t.Fatalf("tool definitions that differ from the golden: %v", changed)
	}
	def := gd["forgia_vault_authoring_context"]["inputSchema"].(map[string]any)
	props := def["properties"].(map[string]any)
	if len(props) != 2 || marshal(props["guides"]) != authoringContextGuides || marshal(def["required"]) != `["kind"]` {
		t.Fatalf("authoring_context definition: %s", marshal(def))
	}
}

// fd017BaseSDDTemplate is the SHA-256 of the embedded SDD template at the base
// commit 00653d2. FD-017 SDD-001 does not change that file.
const fd017BaseSDDTemplate = "af4a17a2aeef6cb814db61366f6c7e3cae20e3a23c119fb7e0d3f3972450cd06"

// K-05: the embedded SDD template is byte-identical to the base, and no
// embedded planning method names a .forgia/dev-guide/ path: the nine methods
// that did now speak of the project guides or of the guides listed in the
// authoring context. A method or an FD or SDD Markdown template that still
// speaks of the Dev Guide also says what holds in a managed vault, so the
// wording is valid for both vault kinds.
func TestFD017MethodsAndTemplatesDoNotSendTheReaderToTheDevGuide(t *testing.T) {
	tmpl, err := fs.ReadFile(forgia.VaultTemplateFS(), "sdd/_templates/sdd-template.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(tmpl); hex.EncodeToString(sum[:]) != fd017BaseSDDTemplate {
		t.Errorf("sdd-template.yaml is not the file of the base: sha256 %s, want %s", hex.EncodeToString(sum[:]), fd017BaseSDDTemplate)
	}

	type text struct{ name, content string }
	var texts []text
	methods, err := fs.Glob(forgia.SlashCommandFS(), "*.md")
	if err != nil || len(methods) != 19 {
		t.Fatalf("embedded methods: %d, %v", len(methods), err)
	}
	for _, name := range methods {
		b, err := fs.ReadFile(forgia.SlashCommandFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, text{name, string(b)})
	}
	for _, name := range []string{"sdd/_templates/sdd-template.md", "fd/_templates/fd-template.md"} {
		b, err := fs.ReadFile(forgia.VaultTemplateFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, text{name, string(b)})
	}
	for _, tx := range texts {
		for n, line := range strings.Split(tx.content, "\n") {
			if strings.Contains(line, ".forgia/dev-guide") {
				t.Errorf("%s:%d names a .forgia/dev-guide path: %q", tx.name, n+1, line)
			}
		}
	}
	// the methods whose steps FD-017 reworded line for line name the authoring context
	for _, name := range []string{"fd-new.md", "fd-review.md", "fd-sdd.md", "fd-verify.md", "fd-explore.md"} {
		b, err := fs.ReadFile(forgia.SlashCommandFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "the guides listed in the authoring context") {
			t.Errorf("%s does not name the guides listed in the authoring context", name)
		}
	}
}
