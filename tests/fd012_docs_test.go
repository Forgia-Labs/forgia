package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"
)

// FD-012 documentation tests (SDD-007). Offline: the built binary, the repository
// documents and the files under testdata/fd012-docs. No network, no model.
//
//   - coverage.json maps every command path and every tool name to the pages
//     that document it; both directions are checked against the binary.
//   - every `<!-- example: F -->` block of a page equals testdata/fd012-docs/F.
//   - scenario.json replays the command examples in page order on a temp project
//     and compares exit codes and --json key sets with the example text.

const docsData = "testdata/fd012-docs"

func docsRoot() string { return findProjectRoot() }

func readRel(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(docsRoot(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readData(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(docsRoot(), "tests", docsData, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ---- the command tree of the binary (from --help) ----

type cmdNode struct {
	path     string // "contract create"
	children []string
	group    bool            // only subcommands, no own action
	flags    map[string]bool // long and short flag names (own and global) from --help
}

var flagLineRe = regexp.MustCompile(`^\s+(?:-([A-Za-z]), )?(?:--([A-Za-z0-9][A-Za-z0-9-]*))?(?:\s|$)`)

func helpOf(t *testing.T, env []string, args ...string) string {
	t.Helper()
	res := runBin(t, env, t.TempDir(), "", append(append([]string{}, args...), "--help")...)
	if res.code != 0 {
		t.Fatalf("forgia %v --help: exit %d", args, res.code)
	}
	return res.stdout
}

func walkCommands(t *testing.T, env []string, prefix []string, out map[string]*cmdNode) {
	t.Helper()
	text := helpOf(t, env, prefix...)
	node := &cmdNode{path: strings.Join(prefix, " "), flags: map[string]bool{}}
	inCmds := false
	inFlags := false
	usageLines := 0
	hasFlagsUsage := false
	for _, ln := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "Usage:") {
			usageLines = 1
			continue
		}
		if usageLines == 1 && trim != "" {
			if strings.HasSuffix(trim, "[flags]") || strings.Contains(trim, "<") && !strings.HasSuffix(trim, "[command]") {
				hasFlagsUsage = true
			}
			if strings.HasPrefix(ln, "  ") {
				continue
			}
		}
		if trim == "" {
			if usageLines == 1 {
				usageLines = 2
			}
			if inCmds {
				inCmds = false
			}
			continue
		}
		if strings.HasPrefix(ln, "Flags:") || strings.HasPrefix(ln, "Global Flags:") {
			inFlags = true
			continue
		}
		if inFlags {
			if m := flagLineRe.FindStringSubmatch(ln); m != nil && (m[1] != "" || m[2] != "") {
				if m[1] != "" {
					node.flags["-"+m[1]] = true
				}
				if m[2] != "" {
					node.flags["--"+m[2]] = true
				}
			}
			continue
		}
		if strings.HasPrefix(ln, "Available Commands:") {
			inCmds = true
			continue
		}
		if inCmds {
			name := strings.Fields(trim)[0]
			if name != "help" && name != "completion" {
				node.children = append(node.children, name)
			}
		}
	}
	// a runnable group also lists "[flags]" or an argument usage line
	node.group = len(node.children) > 0 && !hasFlagsUsage
	if len(prefix) > 0 {
		out[node.path] = node
	}
	for _, c := range node.children {
		walkCommands(t, env, append(append([]string{}, prefix...), c), out)
	}
}

func commandTree(t *testing.T) map[string]*cmdNode {
	t.Helper()
	env, _ := sentinelEnv(t)
	out := map[string]*cmdNode{}
	top := &cmdNode{}
	text := helpOf(t, env)
	inCmds := false
	for _, ln := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "Available Commands:") {
			inCmds = true
			continue
		}
		if trim == "" {
			inCmds = false
			continue
		}
		if inCmds {
			name := strings.Fields(trim)[0]
			if name != "help" && name != "completion" {
				top.children = append(top.children, name)
			}
		}
	}
	for _, c := range top.children {
		walkCommands(t, env, []string{c}, out)
	}
	return out
}

// ---- coverage map ----

type coverageFile struct {
	Commands map[string][]string `json:"commands"`
	Tools    map[string][]string `json:"tools"`
}

func loadCoverage(t *testing.T) coverageFile {
	t.Helper()
	var c coverageFile
	if err := json.Unmarshal([]byte(readData(t, "coverage.json")), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFD012DocsCommandCoverage(t *testing.T) {
	tree := commandTree(t)
	cov := loadCoverage(t)
	if len(tree) < 30 {
		t.Fatalf("command tree looks incomplete: %d paths", len(tree))
	}
	for path := range tree {
		path := path
		t.Run("binary/"+path, func(t *testing.T) {
			pages, ok := cov.Commands[path]
			if !ok || len(pages) == 0 {
				t.Fatalf("command %q has no entry in coverage.json: a new command needs a page", path)
			}
			for _, p := range pages {
				if !strings.Contains(readRel(t, p), "forgia "+path) {
					t.Errorf("page %s does not mention `forgia %s`", p, path)
				}
			}
		})
	}
	for path := range cov.Commands {
		if _, ok := tree[path]; !ok {
			t.Errorf("coverage.json lists %q, which the binary does not have", path)
		}
	}
}

// ---- fenced commands resolve in the command tree ----

var fenceRe = regexp.MustCompile("^\\s*(```|~~~)")

func docPages(t *testing.T) []string {
	t.Helper()
	root := docsRoot()
	var out []string
	add := func(rel string) { out = append(out, rel) }
	for _, f := range []string{"README.md", "CONTRIBUTING.md", "CLAUDE.md", "THIRD_PARTY_NOTICES.md", "docs/release-notes/v0.9.0.md"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			add(f)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(root, "docs"))
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			add("docs/" + e.Name())
		}
	}
	_ = filepath.WalkDir(filepath.Join(root, "docs-site", "content"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			rel, _ := filepath.Rel(root, p)
			add(filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

type fencedCmd struct {
	file string
	line int
	text string
}

func fencedCommands(t *testing.T, rel string) []fencedCmd {
	t.Helper()
	var out []fencedCmd
	in := false
	for i, ln := range strings.Split(readRel(t, rel), "\n") {
		if fenceRe.MatchString(ln) {
			in = !in
			continue
		}
		if !in {
			continue
		}
		s := strings.TrimSpace(ln)
		s = strings.TrimPrefix(s, "$ ")
		if strings.HasPrefix(s, "forgia ") {
			out = append(out, fencedCmd{rel, i + 1, s})
		}
	}
	return out
}

// resolve returns an error text when the words of a command line do not match the tree.
func resolveCommand(tree map[string]*cmdNode, line string) string {
	words := strings.Fields(line)[1:]
	if len(words) == 0 {
		return ""
	}
	top := words[0]
	if strings.HasPrefix(top, "-") {
		return ""
	}
	if _, ok := tree[top]; !ok {
		switch top {
		case "version", "help", "completion":
			return ""
		}
		return fmt.Sprintf("unknown command %q", top)
	}
	cur := tree[top]
	rest := words[1:]
	i := 0
	for ; i < len(rest); i++ {
		w := rest[i]
		if strings.HasPrefix(w, "-") || strings.HasPrefix(w, "<") || strings.HasPrefix(w, "\"") {
			break
		}
		if next, ok := tree[cur.path+" "+w]; ok {
			cur = next
			continue
		}
		if cur.group {
			return fmt.Sprintf("unknown subcommand %q of %q", w, cur.path)
		}
		break
	}
	if cur.group {
		return fmt.Sprintf("%q is a command group and needs a subcommand", cur.path)
	}
	// flag names of the rest of the line against the flag set of the resolved
	// command (own and global flags from its --help); quoted text, shell
	// operators and a bare "-" (stdin) are skipped
	quote := byte(0)
	for _, w := range rest[i:] {
		if quote != 0 {
			if strings.IndexByte(w, quote) >= 0 {
				quote = 0
			}
			continue
		}
		if w[0] == '"' || w[0] == '\'' {
			if len(w) == 1 || strings.IndexByte(w[1:], w[0]) < 0 {
				quote = w[0]
			}
			continue
		}
		if w == "|" || w == "&&" || w == ">" || w == ">>" || w == "2>&1" || w == ";" {
			break
		}
		if !strings.HasPrefix(w, "-") || w == "-" || w == "--" {
			continue
		}
		name := w
		if eq := strings.IndexByte(name, '='); eq > 0 {
			name = name[:eq]
		}
		if !cur.flags[name] {
			return fmt.Sprintf("unknown flag %q of %q", name, cur.path)
		}
	}
	return ""
}

func TestFD012DocsFencedCommandsResolve(t *testing.T) {
	tree := commandTree(t)
	n := 0
	for _, rel := range docPages(t) {
		for _, fc := range fencedCommands(t, rel) {
			n++
			if msg := resolveCommand(tree, fc.text); msg != "" {
				t.Errorf("%s:%d: %s: %s", fc.file, fc.line, msg, fc.text)
			}
		}
	}
	if n < 40 {
		t.Fatalf("only %d fenced forgia commands found; the scan is not reading the pages", n)
	}
}

func TestFD012DocsResolveSelfCheck(t *testing.T) {
	tree := commandTree(t)
	for line, bad := range map[string]bool{
		"forgia contract create FD-001 --json":                          false,
		"forgia archive release create r-1":                             false,
		"forgia skill arch-init --profile x":                            false,
		"forgia sdd finalize FD-001 SDD-001":                            false,
		"forgia contract nonsense FD-001":                               true,
		"forgia archive":                                                true,
		"forgia exec FD-001":                                            true,
		"forgia attempt open FD-001 SDD-001 --attempt a-1 --json":       false,
		"forgia attempt open FD-001 SDD-001 --attempt":                  false,
		"forgia contract update FD-001 --expected-revision <rev> -h":    false,
		"forgia contract update FD-001 --expected-rev <rev>":            true,
		"forgia contract update FD-001 --expected-revision=x --nope":    true,
		"forgia contract update FD-001 --rationale \"a --nope\" --json": false,
		"forgia archive pack --all | tee x --nope":                      false,
		"forgia lifecycle set FD-001 --to closed":                       false,
	} {
		if got := resolveCommand(tree, line) != ""; got != bad {
			t.Errorf("resolveCommand(%q) failure = %v, want %v", line, got, bad)
		}
	}
}

// ---- tools ----

func toolSets(t *testing.T) map[string][]string {
	t.Helper()
	env, _ := sentinelEnv(t)
	project := t.TempDir()
	sets := map[string][]string{}
	c := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	c.rpc("initialize", nil)
	sets["authoring"] = toolNames(t, c)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Docs", "document_language": "en"})
	c.close()
	for _, role := range []string{"", "coordinator", "executor", "reviewer"} {
		args := []string{}
		name := "ordinary"
		if role != "" {
			args = []string{"--role", role}
			name = role
		}
		oc := startAuthoring(t, env, project, args...)
		oc.rpc("initialize", nil)
		sets[name] = toolNames(t, oc)
		oc.close()
	}
	return sets
}

func vaultTools(names []string) []string {
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, "forgia_vault_") {
			out = append(out, n)
		}
	}
	return out
}

func TestFD012DocsToolCoverage(t *testing.T) {
	sets := toolSets(t)
	cov := loadCoverage(t)
	seen := map[string]bool{}
	for _, names := range sets {
		for _, n := range vaultTools(names) {
			seen[n] = true
		}
	}
	for n := range seen {
		n := n
		t.Run(n, func(t *testing.T) {
			pages := cov.Tools[n]
			if len(pages) == 0 {
				t.Fatalf("tool %s has no entry in coverage.json: a new tool needs a page", n)
			}
			for _, p := range pages {
				if !strings.Contains(readRel(t, p), n) {
					t.Errorf("page %s does not mention %s", p, n)
				}
			}
		})
	}
	for n := range cov.Tools {
		if !seen[n] {
			t.Errorf("coverage.json lists tool %s, which no catalog serves", n)
		}
	}
	if len(sets["authoring"]) != 20 {
		t.Errorf("authoring catalog has %d tools", len(sets["authoring"]))
	}
}

// ---- examples ----

type exampleRef struct {
	page string
	line int
	file string
	body string
}

var exampleRe = regexp.MustCompile(`^<!-- example: (\S+) -->$`)

func pageExamples(t *testing.T) []exampleRef {
	t.Helper()
	var out []exampleRef
	for _, rel := range docPages(t) {
		lines := strings.Split(readRel(t, rel), "\n")
		for i := 0; i < len(lines); i++ {
			m := exampleRe.FindStringSubmatch(strings.TrimSpace(lines[i]))
			if m == nil {
				continue
			}
			j := i + 1
			if j >= len(lines) || !fenceRe.MatchString(lines[j]) {
				t.Errorf("%s:%d: example marker is not followed by a fenced block", rel, i+1)
				continue
			}
			var body []string
			k := j + 1
			for ; k < len(lines) && !fenceRe.MatchString(lines[k]); k++ {
				body = append(body, lines[k])
			}
			out = append(out, exampleRef{rel, i + 1, m[1], strings.Join(body, "\n") + "\n"})
			i = k
		}
	}
	return out
}

func TestFD012DocsExamplesAreByteEqual(t *testing.T) {
	exs := pageExamples(t)
	if len(exs) < 25 {
		t.Fatalf("only %d marked examples found", len(exs))
	}
	for _, ex := range exs {
		ex := ex
		t.Run(fmt.Sprintf("%s:%d/%s", ex.page, ex.line, ex.file), func(t *testing.T) {
			if want := readData(t, ex.file); want != ex.body {
				t.Fatalf("block differs from %s\n--- page\n%s--- file\n%s", ex.file, ex.body, want)
			}
		})
	}
}

// every command example file that the scenario replays must be shown on a page
func TestFD012DocsScenarioExamplesAreOnPages(t *testing.T) {
	onPage := map[string]bool{}
	for _, ex := range pageExamples(t) {
		onPage[ex.file] = true
	}
	for _, st := range loadScenario(t) {
		if !onPage[st.Example] {
			t.Errorf("scenario example %s is not embedded in any page", st.Example)
		}
	}
}

// ---- scenario replay ----

type scenarioStep struct {
	Example string            `json:"example"`
	Capture map[string]string `json:"capture"`
}

func loadScenario(t *testing.T) []scenarioStep {
	t.Helper()
	var s struct {
		Steps []scenarioStep `json:"steps"`
	}
	if err := json.Unmarshal([]byte(readData(t, "scenario.json")), &s); err != nil {
		t.Fatal(err)
	}
	return s.Steps
}

// splitArgs splits a command line with double quotes.
func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	in, has := false, false
	for _, r := range s {
		switch {
		case r == '"':
			in, has = !in, true
		case r == ' ' && !in:
			if has || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
		}
	}
	if has || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func subst(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "<"+k+">", v)
	}
	return s
}

// dig reads a dotted path ("items.0.item_revision") from decoded JSON.
func dig(v any, path string) (string, bool) {
	for _, p := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[p]
		case []any:
			var i int
			if _, err := fmt.Sscanf(p, "%d", &i); err != nil || i >= len(x) {
				return "", false
			}
			v = x[i]
		default:
			return "", false
		}
	}
	s, ok := v.(string)
	return s, ok
}

type expectation struct {
	exit  int
	keys  string // "result keys: a,b" -> "a,b"
	errc  string // error code
	rules string
	text  bool
}

func parseExample(t *testing.T, name string) (cmdLine string, ex expectation) {
	t.Helper()
	ex.exit = -1
	for _, ln := range strings.Split(readData(t, name), "\n") {
		switch {
		case strings.HasPrefix(ln, "$ "):
			cmdLine = strings.TrimPrefix(ln, "$ ")
		case strings.HasPrefix(ln, "# exit "):
			fmt.Sscanf(strings.TrimPrefix(ln, "# exit "), "%d", &ex.exit)
		case strings.HasPrefix(ln, "# result keys: "):
			ex.keys = strings.TrimPrefix(ln, "# result keys: ")
		case strings.HasPrefix(ln, "# error: "):
			rest := strings.TrimPrefix(ln, "# error: ")
			ex.errc, ex.rules, _ = strings.Cut(rest, " rules: ")
		case ln == "# text output":
			ex.text = true
		}
	}
	return
}

func payloadFiles(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(docsRoot(), "tests", docsData))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		switch n {
		case "scenario.json", "coverage.json", "digests.json":
			continue
		}
		if strings.HasSuffix(n, ".json") && !strings.HasPrefix(n, "ex-") {
			out = append(out, n)
		}
	}
	return out
}

func TestFD012DocsScenarioReplay(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	vars := map[string]string{}
	bare := []string{"PATH=" + t.TempDir(), "HOME=" + t.TempDir()} // init looks for the optional tracker
	if res := runBin(t, bare, project, "", "init"); res.code != 0 {
		t.Fatalf("forgia init: exit %d\n%s\n%s", res.code, res.stdout, res.stderr)
	}
	steps := loadScenario(t)
	if len(steps) < 20 {
		t.Fatalf("scenario has %d steps", len(steps))
	}
	for _, st := range steps {
		cmdLine, ex := parseExample(t, st.Example)
		for _, f := range payloadFiles(t) {
			body := subst(readData(t, f), vars)
			if err := os.WriteFile(filepath.Join(project, f), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		fields := splitArgs(subst(cmdLine, vars))
		if len(fields) < 2 || fields[0] != "forgia" {
			t.Fatalf("%s: not a forgia command: %q", st.Example, cmdLine)
		}
		res := runBin(t, env, project, "", fields[1:]...)
		if res.code != ex.exit {
			t.Fatalf("%s: exit %d, page says %d\n%s\n%s", st.Example, res.code, ex.exit, res.stdout, res.stderr)
		}
		if ex.text {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(res.stdout)), &m); err != nil {
			t.Fatalf("%s: stdout is not one JSON line: %q", st.Example, res.stdout)
		}
		if ex.errc != "" {
			e, _ := m["error"].(map[string]any)
			if m["ok"] != false || e == nil || e["code"] != ex.errc {
				t.Fatalf("%s: want error %s, got %s", st.Example, ex.errc, res.stdout)
			}
			if got := strings.Join(rulesOf(m), ","); got != ex.rules {
				t.Fatalf("%s: rules %q, page says %q", st.Example, got, ex.rules)
			}
			continue
		}
		r, _ := m["result"].(map[string]any)
		if m["ok"] != true || r == nil {
			t.Fatalf("%s: not ok: %s", st.Example, res.stdout)
		}
		if got := keySet(r); got != ex.keys {
			t.Fatalf("%s: result keys\n got %s\nwant %s", st.Example, got, ex.keys)
		}
		for name, path := range st.Capture {
			v, ok := dig(r, path)
			if !ok {
				t.Fatalf("%s: cannot capture %s from %s", st.Example, name, path)
			}
			vars[name] = v
		}
	}
	// the MCP read of an archived file, from a new server process
	c := startAuthoring(t, env, project, "--role", "coordinator")
	c.rpc("initialize", nil)
	call := parseMCPExample(t, "ex-mcp-archive-get.txt", vars)
	got := c.mustTool(call.tool, call.args)
	if keySet(got) != call.keys {
		t.Fatalf("mcp %s: keys %s, page says %s", call.tool, keySet(got), call.keys)
	}
	c.close()
	assertNoSentinelCalls(t, marker)
}

type mcpExample struct {
	tool string
	args map[string]any
	keys string
}

// parseMCPExample reads: line 1 "tool: NAME", line 2 the JSON arguments,
// then "# result keys: ...".
func parseMCPExample(t *testing.T, name string, vars map[string]string) mcpExample {
	t.Helper()
	var ex mcpExample
	for _, ln := range strings.Split(readData(t, name), "\n") {
		switch {
		case strings.HasPrefix(ln, "tool: "):
			ex.tool = strings.TrimPrefix(ln, "tool: ")
		case strings.HasPrefix(ln, "{"):
			if err := json.Unmarshal([]byte(subst(ln, vars)), &ex.args); err != nil {
				t.Fatal(err)
			}
		case strings.HasPrefix(ln, "# result keys: "):
			ex.keys = strings.TrimPrefix(ln, "# result keys: ")
		}
	}
	if ex.tool == "" || ex.args == nil || ex.keys == "" {
		t.Fatalf("%s: incomplete MCP example", name)
	}
	return ex
}

// ---- schemas ----

const schemaURLBase = "https://forgia-labs.github.io/forgia/schemas/v1/"

func TestFD012DocsSchemasPublishedAndIDs(t *testing.T) {
	root := docsRoot()
	files, _ := filepath.Glob(filepath.Join(root, "schemas", "v1", "*.schema.json"))
	if len(files) == 0 {
		t.Fatal("no schemas")
	}
	for _, f := range files {
		var s struct {
			ID string `json:"$id"`
		}
		b, _ := os.ReadFile(f)
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		if want := schemaURLBase + filepath.Base(f); s.ID != want {
			t.Errorf("%s: $id %q, want %q", filepath.Base(f), s.ID, want)
		}
		if page := readRel(t, "docs-site/content/docs/3.mcp/3.schemas.md"); !strings.Contains(page, "/schemas/v1/"+filepath.Base(f)) {
			t.Errorf("schemas page does not link %s", filepath.Base(f))
		}
	}
	// sync-schemas.sh into a new directory equals schemas/v1
	dest := filepath.Join(t.TempDir(), "out")
	cmd := exec.Command("bash", filepath.Join(root, "docs-site", "scripts", "sync-schemas.sh"))
	cmd.Env = append(os.Environ(), "SCHEMA_DEST="+dest)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sync-schemas.sh: %v\n%s", err, out)
	}
	got, _ := filepath.Glob(filepath.Join(dest, "*"))
	if len(got) != len(files) {
		t.Fatalf("sync copied %d files, schemas/v1 has %d", len(got), len(files))
	}
	for _, f := range files {
		a, _ := os.ReadFile(f)
		b, err := os.ReadFile(filepath.Join(dest, filepath.Base(f)))
		if err != nil || string(a) != string(b) {
			t.Errorf("%s: published copy differs (%v)", filepath.Base(f), err)
		}
	}
}

// ---- counts ----

var countRe = regexp.MustCompile(`\b(\d+) (authoring|ordinary vault|ordinary) tools\b`)

func TestFD012DocsToolCounts(t *testing.T) {
	sets := toolSets(t)
	want := map[string]int{
		"authoring":       len(sets["authoring"]),
		"ordinary vault":  len(vaultTools(sets["ordinary"])),
		"ordinary":        len(vaultTools(sets["ordinary"])),
		"coordinator":     len(sets["coordinator"]),
		"executor":        len(sets["executor"]),
		"reviewer":        len(sets["reviewer"]),
		"coordinator set": len(sets["coordinator"]),
	}
	_ = want["coordinator set"]
	found := 0
	for _, rel := range docPages(t) {
		for i, ln := range strings.Split(readRel(t, rel), "\n") {
			for _, m := range countRe.FindAllStringSubmatch(ln, -1) {
				found++
				var n int
				fmt.Sscanf(m[1], "%d", &n)
				if n != want[m[2]] {
					t.Errorf("%s:%d: %q, the binary serves %d", rel, i+1, m[0], want[m[2]])
				}
			}
		}
	}
	if found == 0 {
		t.Error("no tool count found in the documents")
	}
	for _, rel := range []string{"docs/native-mcp-authoring.md", "docs-site/content/docs/3.mcp/2.paired-tools.md"} {
		s := readRel(t, rel)
		for _, w := range []string{"precondition_failed", "--role"} {
			if !strings.Contains(s, w) {
				t.Errorf("%s does not mention %s", rel, w)
			}
		}
	}
}

// ---- hygiene ----

var secretRes = []*regexp.Regexp{
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{30,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9]{20,}`),
}

func newDocPages() []string {
	return []string{
		"docs-site/content/docs/1.getting-started/5.paired-features.md",
		"docs-site/content/docs/1.getting-started/6.migrate-0-9.md",
		"docs-site/content/docs/1.getting-started/7.from-intent-to-contract.md",
		"docs-site/content/docs/1.getting-started/8.bmad-workflow.md",
		"docs-site/content/docs/2.cli/09.contract.md",
		"docs-site/content/docs/2.cli/10.lifecycle.md",
		"docs-site/content/docs/2.cli/11.attempt.md",
		"docs-site/content/docs/2.cli/12.finalize.md",
		"docs-site/content/docs/2.cli/13.archive.md",
		"docs-site/content/docs/3.mcp/2.paired-tools.md",
		"docs-site/content/docs/3.mcp/3.schemas.md",
		"docs-site/content/docs/4.examples/2.paired-contract.md",
		"docs/release-notes/v0.9.0.md",
		"THIRD_PARTY_NOTICES.md",
	}
}

func TestFD012DocsHygiene(t *testing.T) {
	t.Run("new pages exist", func(t *testing.T) {
		for _, rel := range newDocPages() {
			if _, err := os.Stat(filepath.Join(docsRoot(), rel)); err != nil {
				t.Errorf("missing %s", rel)
			}
		}
	})
	for _, rel := range docPages(t) {
		rel := rel
		t.Run(rel, func(t *testing.T) {
			s := readRel(t, rel)
			for i := strings.Index(s, "/forgia/docs/"); i >= 0; {
				if i < 2 || s[i-2:i] != "io" {
					t.Errorf("contains a hardcoded /forgia/docs/ link")
				}
				next := strings.Index(s[i+1:], "/forgia/docs/")
				if next < 0 {
					break
				}
				i += 1 + next
			}
			for _, bad := range []string{"/Users/", `C:\Users`, "/home/runner/work"} {
				if strings.Contains(s, bad) {
					t.Errorf("contains %q", bad)
				}
			}
			for _, re := range secretRes {
				if re.MatchString(s) {
					t.Errorf("contains a secret-looking string (%s)", re)
				}
			}
			if strings.Contains(s, "[REVIEW]") {
				t.Error("contains a [REVIEW] note")
			}
		})
	}
	for _, rel := range newDocPages() {
		rel := rel
		t.Run("english/"+rel, func(t *testing.T) {
			for i, ln := range strings.Split(readRel(t, rel), "\n") {
				for _, r := range ln {
					if r > 127 && unicode.IsLetter(r) && !(strings.HasSuffix(rel, "8.bmad-workflow.md") && (r == '\u00e9' || r == '\u00e8')) {
						t.Fatalf("line %d has a non-ASCII letter %q", i+1, r)
					}
				}
			}
		})
	}
	t.Run("example files", func(t *testing.T) {
		for _, f := range payloadFiles(t) {
			s := readData(t, f)
			for _, re := range secretRes {
				if re.MatchString(s) {
					t.Errorf("%s contains a secret-looking string", f)
				}
			}
		}
	})
}

// ---- frozen files ----

func treeDigest(t *testing.T, rels ...string) string {
	t.Helper()
	h := sha256.New()
	root := docsRoot()
	var files []string
	for _, rel := range rels {
		p := filepath.Join(root, rel)
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.IsDir() {
			files = append(files, rel)
			continue
		}
		_ = filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				r, _ := filepath.Rel(root, q)
				files = append(files, filepath.ToSlash(r))
			}
			return nil
		})
	}
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(h, "%s %d\n", f, len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestFD012DocsFrozenFilesUnchanged(t *testing.T) {
	var want map[string]string
	if err := json.Unmarshal([]byte(readData(t, "digests.json")), &want); err != nil {
		t.Fatal(err)
	}
	groups := map[string][]string{
		"constitution":     {".forgia/constitution.md", "modules/vault-template/constitution.md"},
		"history":          {"docs/history"},
		"release-notes-08": {"docs/release-notes/v0.8.0.md"},
	}
	for name, rels := range groups {
		name, rels := name, rels
		t.Run(name, func(t *testing.T) {
			if got := treeDigest(t, rels...); got != want[name] {
				t.Fatalf("%s changed: digest %s, committed %s", name, got, want[name])
			}
		})
	}
}

// ---- notices ----

func TestFD012DocsNoticesCoverGoMod(t *testing.T) {
	notices := readRel(t, "THIRD_PARTY_NOTICES.md")
	n := 0
	for _, ln := range strings.Split(readRel(t, "go.mod"), "\n") {
		f := strings.Fields(ln)
		if len(f) >= 3 && f[0] == "require" {
			f = f[1:]
		}
		if len(f) >= 2 && strings.Contains(f[0], ".") && strings.HasPrefix(f[1], "v") {
			n++
			if !strings.Contains(notices, f[0]) || !strings.Contains(notices, f[1]) {
				t.Errorf("THIRD_PARTY_NOTICES.md has no entry for %s %s", f[0], f[1])
			}
		}
	}
	if n < 8 {
		t.Fatalf("go.mod parse found %d modules", n)
	}
	for _, w := range []string{"Apache License", "BSD", "MIT"} {
		if !strings.Contains(notices, w) {
			t.Errorf("notices lack license text mentioning %s", w)
		}
	}
}

// ---- methods, templates (checkpoint B) ----

var pairedMethods = map[string][]string{
	"fd-verify":   {"forgia_vault_lifecycle_get", "forgia_vault_attempt_list", "WORKLOG.md", "/fd-close"},
	"fd-close":    {"forgia_vault_lifecycle_set", "expected_revision", "WORKLOG.md", "complete"},
	"fd-feedback": {"forgia_vault_attempt_list", "WORKLOG.md"},
	"fd-status":   {"forgia_vault_lifecycle_get", "forgia_vault_attempt_list"},
	"sdd-status":  {"forgia_vault_lifecycle_get", "forgia_vault_attempt_list"},
	"sdd-assign":  {"attempt_open", "attempt_report", "ready"},
	"fd-sdd":      {"forgia_vault_contract_create", "planned_sdds", "conflict"},
	"fd-new":      {"forgia_vault_contract_create", "forgia_vault_fd_list", "hash-ID", "conflict"},
	"fd-review":   {"forgia_vault_contract_update", "lifecycle_set"},
}

// legacy lines that the nine methods are allowed to lose (replaced) in 0.9
var allowedReplaced = map[string][]string{
	"fd-close": {"Archive a completed Feature Design and update project records.", "3. Archive:"},
	// FD-017 SDD-001: the ten lines that named a Dev Guide path
	"fd-review": {
		"3. Read the dev-guide conventions from `.forgia/dev-guide/` (general files)",
		"4. Read principles from `.forgia/dev-guide/principles/` (clean-code, SOLID, design-patterns)",
		"5. Read language-specific conventions from `.forgia/dev-guide/lang/` — load ALL files present (they were auto-detected during `forgia init`)",
	},
	"fd-verify": {
		"4. Read principles from `.forgia/dev-guide/principles/` (clean-code, SOLID, design-patterns)",
		"5. Read language-specific conventions from `.forgia/dev-guide/lang/` — use them to validate code style and patterns",
	},
	"fd-new": {
		"     - `.forgia/dev-guide/**/*.md`",
	},
	"fd-sdd": {
		"5. Read the dev-guide from `.forgia/dev-guide/` (general files)",
		"6. Read principles from `.forgia/dev-guide/principles/` (clean-code, SOLID, design-patterns)",
		"7. Read language-specific conventions from `.forgia/dev-guide/lang/` — load only the files relevant to each SDD's language/stack",
		"     - **Best Practices**: from dev-guide + constitution + language conventions from `lang/`",
	},
}

// the one line that replaces each of the ten FD-017 lines above, in order
var allowedAdded = map[string][]string{
	"fd-review": {
		"3. Read the general conventions from the guides listed in the authoring context (general files)",
		"4. Read principles from the guides listed in the authoring context (clean-code, SOLID, design-patterns)",
		"5. Read language-specific conventions from the guides listed in the authoring context — load ALL language guides listed there",
	},
	"fd-verify": {
		"4. Read principles from the guides listed in the authoring context (clean-code, SOLID, design-patterns)",
		"5. Read language-specific conventions from the guides listed in the authoring context — use them to validate code style and patterns",
	},
	"fd-new": {
		"     - the guides listed in the authoring context",
	},
	"fd-sdd": {
		"5. Read the general conventions from the guides listed in the authoring context (general files)",
		"6. Read principles from the guides listed in the authoring context (clean-code, SOLID, design-patterns)",
		"7. Read language-specific conventions from the guides listed in the authoring context — load only the guides relevant to each SDD's language/stack",
		"     - **Best Practices**: from the guides listed in the authoring context + constitution + the language conventions among those guides",
	},
}

func lines(s string) []string { return strings.Split(s, "\n") }

func TestFD012DocsMethodsKeepLegacyTextAndAddPairedBranch(t *testing.T) {
	for name, wants := range pairedMethods {
		name, wants := name, wants
		t.Run(name, func(t *testing.T) {
			now := lines(readRel(t, "modules/claude-commands/"+name+".md"))
			old := lines(readData(t, "v08-methods/"+name+".md"))
			allowed := map[string]bool{}
			for _, l := range allowedReplaced[name] {
				allowed[l] = true
			}
			// every legacy line survives in order, except the listed replacements
			j := 0
			for _, ol := range old {
				pos := -1
				for p := j; p < len(now); p++ {
					if now[p] == ol {
						pos = p
						break
					}
				}
				if pos < 0 {
					if allowed[ol] {
						continue
					}
					t.Fatalf("legacy line lost or reordered: %q", ol)
				}
				j = pos + 1
			}
			// every added line is inside the paired section (or a listed replacement)
			start := -1
			end := len(now)
			for i, l := range now {
				if l == "## Paired features" {
					start = i
				} else if start >= 0 && i > start && l == "## Important" {
					end = i
					break
				}
			}
			if start < 0 {
				t.Fatal("no \"## Paired features\" section")
			}
			oldSet := map[string]int{}
			for _, l := range old {
				oldSet[l]++
			}
			added := map[string]int{}
			for _, l := range allowedAdded[name] {
				added[l]++
			}
			for i, l := range now {
				if i >= start && i < end {
					continue
				}
				if oldSet[l] > 0 {
					oldSet[l]--
					continue
				}
				if l == "Close a completed Feature Design and update project records." || l == "3. Close:" {
					continue
				}
				if added[l] > 0 {
					added[l]--
					continue
				}
				t.Errorf("line %d added outside the paired section: %q", i+1, l)
			}
			section := strings.Join(now[start:end], "\n")
			for _, w := range wants {
				if !strings.Contains(section, w) {
					t.Errorf("paired section lacks %q", w)
				}
			}
			if !strings.Contains(section, `layout: "paired"`) {
				t.Error(`paired section does not say how to detect layout: "paired"`)
			}
			for _, l := range lines(strings.Join(now, "\n")) {
				if strings.Contains(l, "Archive:") {
					t.Errorf("method still has an Archive: step: %q", l)
				}
				if strings.Contains(l, "forgia archive") && !strings.Contains(l, "never") && !strings.Contains(l, "optional") {
					t.Errorf("method may run forgia archive: %q", l)
				}
			}
		})
	}
}

func TestFD012DocsMethodCountAndTemplates(t *testing.T) {
	ents, _ := filepath.Glob(filepath.Join(docsRoot(), "modules", "claude-commands", "*.md"))
	if len(ents) != 19 {
		t.Errorf("%d method files, want 19", len(ents))
	}
	for _, rp := range []string{".forgia/dev-guide/review-process.md", "modules/vault-template/dev-guide/review-process.md"} {
		s := readRel(t, rp)
		if strings.Contains(s, "Before archiving") {
			t.Errorf("%s still says Before archiving", rp)
		}
		for _, w := range []string{"Before closing:", "WORKLOG.md"} {
			if !strings.Contains(s, w) {
				t.Errorf("%s lacks %q", rp, w)
			}
		}
	}
	a := readRel(t, ".forgia/sdd/_templates/sdd-template.md")
	b := readRel(t, "modules/vault-template/sdd/_templates/sdd-template.md")
	if a != b {
		t.Error("the two sdd-template.md copies differ")
	}
	if readRel(t, ".forgia/fd/_templates/fd-template.md") != readRel(t, "modules/vault-template/fd/_templates/fd-template.md") {
		t.Error("the two fd-template.md copies differ")
	}
	for _, f := range []string{"modules/vault-template/sdd/_templates/sdd-template.md", "modules/vault-template/fd/_templates/fd-template.md", "modules/vault-template/sdd/_templates/sdd-template.yaml"} {
		if !strings.Contains(readRel(t, f), "contract_create") {
			t.Errorf("%s lacks the legacy-layout comment", f)
		}
	}
}

func TestFD012DocsWordsArchiveCloseFinalize(t *testing.T) {
	for _, rel := range docPages(t) {
		s := readRel(t, rel)
		for _, bad := range []string{"Archive the Feature", "Archive and consolidate", "archives the FD", "then archive the FD", "Archives the FD"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s still says %q", rel, bad)
			}
		}
	}
}
