package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

// The goldens under testdata/fd012-compat/golden are static files produced
// once by testdata/fd012-compat/capture.sh from a v0.8.0 binary. This test
// never needs that binary: it builds the current sources with the same
// version string and compares byte for byte, except where the new surface adds
// something by design (documented at each exception).

const compatDir = "testdata/fd012-compat"

var (
	compatOnce sync.Once
	compatBin  string
	compatErr  error
)

// compatBinary builds the current sources with the version ldflag of the
// goldens (the shared binaryPath carries version "dev").
func compatBinary(t *testing.T) string {
	t.Helper()
	compatOnce.Do(func() {
		dir, err := os.MkdirTemp("", "forgia-compat-build-*")
		if err != nil {
			compatErr = err
			return
		}
		compatBin = filepath.Join(dir, "forgia")
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags",
			"-X github.com/forgia-labs/forgia/cmd/forgia/cmd.Version=v0.8.0", "-o", compatBin, "./cmd/forgia")
		cmd.Dir = findProjectRoot()
		if out, err := cmd.CombinedOutput(); err != nil {
			compatErr = &buildError{string(out)}
		}
	})
	if compatErr != nil {
		t.Fatalf("build: %v", compatErr)
	}
	return compatBin
}

type buildError struct{ out string }

func (e *buildError) Error() string { return e.out }

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fixtureCopy copies the fixture (and the paired overlay) to a fresh directory
// and returns its physical path.
func fixtureCopy(t *testing.T, paired bool) string {
	t.Helper()
	dir := t.TempDir()
	copyTree(t, filepath.Join(compatDir, "v08"), dir)
	if paired {
		copyTree(t, filepath.Join(compatDir, "paired"), dir)
	}
	phys, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return phys
}

// treeDigestOf lists path, mode and SHA-256 of every entry, in the format of
// capture.sh, without the store's lock file.
func treeDigestOf(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = "./" + filepath.ToSlash(rel)
		if rel == "./." {
			rel = "."
		}
		if rel == "./.forgia/.authoring.lock" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := "-"
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			h := sha256.Sum256(b)
			sum = hex.EncodeToString(h[:])
		}
		lines = append(lines, rel+" "+info.Mode().Perm().String()+" "+sum)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

var logTimestamp = regexp.MustCompile(`(?m)^[0-9]{4}/[0-9]{2}/[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2} `)

func normalize(dir string, b []byte) string {
	return logTimestamp.ReplaceAllString(strings.ReplaceAll(string(b), dir, "{{DIR}}"), "")
}

type outcome struct {
	stdout, stderr string
	exit           int
}

func runCompat(t *testing.T, dir string, stdin []byte, args ...string) outcome {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(compatBinary(t), args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home + "/config", "XDG_DATA_HOME=" + home + "/data",
		"XDG_CACHE_HOME=" + home + "/cache", "PATH=/usr/bin:/bin", "PWD=" + dir}
	cmd.Stdin = bytes.NewReader(stdin)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run %v: %v", args, err)
	}
	return outcome{normalize(dir, so.Bytes()), normalize(dir, se.Bytes()), code}
}

func golden(t *testing.T, name string) outcome {
	t.Helper()
	read := func(ext string) string {
		b, err := os.ReadFile(filepath.Join(compatDir, "golden", name+ext))
		if err != nil {
			t.Fatalf("golden %s%s: %v", name, ext, err)
		}
		return string(b)
	}
	code := 0
	if s := strings.TrimSpace(read(".exit")); s != "0" {
		if _, err := fmtSscan(s, &code); err != nil {
			t.Fatal(err)
		}
	}
	return outcome{read(".stdout"), read(".stderr"), code}
}

func fmtSscan(s string, code *int) (int, error) {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, os.ErrInvalid
		}
		n = n*10 + int(r-'0')
	}
	*code = n
	return 1, nil
}

type compatCommand struct {
	name string
	args []string
}

func compatCommands(t *testing.T) []compatCommand {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(compatDir, "commands.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var out []compatCommand
	for _, line := range strings.Split(string(b), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, args, _ := strings.Cut(line, "\t")
		out = append(out, compatCommand{name: name, args: strings.Fields(args)})
	}
	return out
}

const handshake = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"compat","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`

func sessionInput(t *testing.T, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(compatDir, "mcp", file))
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte(handshake), b...)
}

func dropLines(s string, drop func(string) bool) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if !drop(l) {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// cliExpectation applies the documented differences of the new surface to the
// output of a command and returns the part that must equal the golden.
func cliExpectation(name string, got outcome) outcome {
	switch name {
	case "help-root":
		// New commands are listed; every other line is unchanged.
		got.stdout = dropLines(got.stdout, func(l string) bool {
			f := strings.Fields(l)
			return len(f) > 0 && (f[0] == "contract" || f[0] == "lifecycle" || f[0] == "attempt" || f[0] == "sdd" || f[0] == "archive" || f[0] == "steering" || f[0] == "migration") && strings.HasPrefix(l, "  ")
		})
	case "help-init":
		// Managed steering adds opt-in flags. Preserve the historical flag
		// names and descriptions after undoing Cobra's wider alignment.
		got.stdout = dropLines(got.stdout, func(line string) bool {
			fields := strings.Fields(line)
			if len(fields) == 0 || !strings.HasPrefix(line, "      ") {
				return false
			}
			switch fields[0] {
			case "--steering", "--steering-release", "--steering-source-name", "--steering-github-repo",
				"--steering-local-directory", "--steering-https-directory", "--steering-catalog-sha256":
				return true
			default:
				return false
			}
		})
		lines := strings.Split(got.stdout, "\n")
		for i, line := range lines {
			for _, flag := range []string{"      --dir string", "  -h, --help"} {
				if after, ok := strings.CutPrefix(line, flag); ok {
					lines[i] = flag + strings.Repeat(" ", 21-len(flag)) + strings.TrimLeft(after, " ")
				}
			}
		}
		got.stdout = strings.Join(lines, "\n")
	case "help-mcp-serve":
		// serve gains --role (SDD-004).
		const roleLine = "      --role string           restrict the ordinary vault tools to one role: executor, reviewer or coordinator (a convenience, not a security boundary)"
		got.stdout = dropLines(got.stdout, func(l string) bool { return l == roleLine })
	case "help-validate":
		// validate gains --json.
		got.stdout = dropLines(got.stdout, func(l string) bool { return strings.Contains(l, "--json") })
	case "help-skill":
		// skill gains --guide (FD-017 SDD-001): exactly this one flag line is
		// removed before the comparison; the stored golden is not rewritten.
		got.stdout = dropLines(got.stdout, func(l string) bool { return l == skillGuideHelpLine })
	}
	return got
}

// skillGuideHelpLine is the one line that `forgia skill --help` gains with
// FD-017 SDD-001.
const skillGuideHelpLine = "      --guide REF             include the resolved steering guide REF in the context (repeatable; managed vault only)"

// authoringContextGuides is the one optional property that the definition of
// forgia_vault_authoring_context gains with FD-017 SDD-001.
const authoringContextGuides = `{"description":"Managed vault only: refs from steering.guides of an earlier result; exactly these guides are added to documents","items":{"type":"string"},"type":"array"}`

func TestFD012CompatibilityCLIReadsMatchGoldens(t *testing.T) {
	dir := fixtureCopy(t, false)
	before := treeDigestOf(t, dir)
	for _, c := range compatCommands(t) {
		t.Run(c.name, func(t *testing.T) {
			got := cliExpectation(c.name, runCompat(t, dir, nil, c.args...))
			want := golden(t, "cli-"+c.name)
			if got != want {
				t.Fatalf("%v differs from the v0.8.0 golden\n--- got stdout\n%s--- want stdout\n%s--- got stderr\n%s--- want stderr\n%s exit %d vs %d",
					c.args, got.stdout, want.stdout, got.stderr, want.stderr, got.exit, want.exit)
			}
		})
	}
	if treeDigestOf(t, dir) != before {
		t.Fatal("read-only commands changed the tree")
	}
	if b, _ := os.ReadFile(filepath.Join(compatDir, "golden", "reads.digest")); strings.TrimSpace(string(b)) != "unchanged" {
		t.Fatal("the v0.8.0 capture itself changed the tree on reads")
	}
}

// responses splits the stdout of a session into frames by id.
func responses(t *testing.T, stdout string) (order []string, byID map[string]string) {
	t.Helper()
	byID = map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		if line == "" {
			continue
		}
		var f struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatalf("not a frame: %q", line)
		}
		id := string(f.ID)
		order = append(order, id)
		byID[id] = line
	}
	return order, byID
}

// toolPayload returns the JSON text of a tools/call frame.
func toolPayload(t *testing.T, frame string) map[string]any {
	t.Helper()
	var f struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(frame), &f); err != nil || len(f.Result.Content) == 0 {
		t.Fatalf("frame: %q %v", frame, err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(f.Result.Content[0].Text), &m); err != nil {
		t.Fatalf("payload: %q", f.Result.Content[0].Text)
	}
	return m
}

// toolNames lists the tools of a tools/list frame in order with their JSON.
func toolDefs(t *testing.T, frame string) (names []string, defs map[string]map[string]any) {
	t.Helper()
	var f struct {
		Result struct {
			Tools []map[string]any `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(frame), &f); err != nil {
		t.Fatal(err)
	}
	defs = map[string]map[string]any{}
	for _, d := range f.Result.Tools {
		n := d["name"].(string)
		names = append(names, n)
		defs[n] = d
	}
	return names, defs
}

func marshal(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// legacyItems keeps the items of a list that carry no layout.
func legacyItems(v any) []any {
	var out []any
	for _, it := range v.([]any) {
		if m := it.(map[string]any); m["layout"] == nil {
			out = append(out, it)
		}
	}
	return out
}

func compareSession(t *testing.T, name string, got outcome, paired bool) {
	t.Helper()
	want := golden(t, name)
	if got.exit != want.exit {
		t.Fatalf("exit %d, golden %d", got.exit, want.exit)
	}
	if got.stderr != want.stderr {
		t.Errorf("stderr differs\n--- got\n%s--- want\n%s", got.stderr, want.stderr)
	}
	gotOrder, gotFrames := responses(t, got.stdout)
	wantOrder, wantFrames := responses(t, want.stdout)
	if strings.Join(gotOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("response ids %v, golden %v", gotOrder, wantOrder)
	}
	for _, id := range wantOrder {
		g, w := gotFrames[id], wantFrames[id]
		switch {
		case id == "10": // tools/list: the v0.8 tools are unchanged, new tools are added
			gn, gd := toolDefs(t, g)
			wn, wd := toolDefs(t, w)
			// Composite skills are listed in map order (not deterministic); the
			// vault tools keep the v0.8 order as a prefix of the vault tools.
			vaultOnly := func(ns []string) []string {
				var out []string
				for _, n := range ns {
					if strings.HasPrefix(n, "forgia_vault_") {
						out = append(out, n)
					}
				}
				return out
			}
			gv, wv := vaultOnly(gn), vaultOnly(wn)
			if len(gv) < len(wv) || strings.Join(gv[:len(wv)], ",") != strings.Join(wv, ",") {
				t.Fatalf("the v0.8 vault tools must stay an ordered prefix: %v vs %v", gv, wv)
			}
			for _, n := range wn {
				if _, ok := gd[n]; !ok {
					t.Fatalf("v0.8 tool %s missing in %v", n, gn)
				}
				if n == "forgia_vault_authoring_context" {
					// kind gains "contract"; everything else is unchanged.
					gprops := gd[n]["inputSchema"].(map[string]any)["properties"].(map[string]any)
					gp := gprops["kind"].(map[string]any)
					wp := wd[n]["inputSchema"].(map[string]any)["properties"].(map[string]any)["kind"].(map[string]any)
					if marshal(gp["enum"]) != strings.Replace(marshal(wp["enum"]), `"sdd"]`, `"sdd","contract"]`, 1) {
						t.Fatalf("authoring_context kind enum: %v vs %v", gp["enum"], wp["enum"])
					}
					if gd[n]["description"] != wd[n]["description"] {
						t.Fatal("authoring_context description changed")
					}
					// FD-017 SDD-001, the one declared exception: the optional
					// guides argument. With it and the enum set aside, the whole
					// definition equals the golden.
					if marshal(gprops["guides"]) != authoringContextGuides {
						t.Fatalf("authoring_context guides property: %s", marshal(gprops["guides"]))
					}
					delete(gprops, "guides")
					gp["enum"] = wp["enum"]
					if marshal(gd[n]) != marshal(wd[n]) {
						t.Fatalf("authoring_context changed beyond the kind enum and the optional guides argument:\n%s\n%s", marshal(gd[n]), marshal(wd[n]))
					}
					continue
				}
				if marshal(gd[n]) != marshal(wd[n]) {
					t.Fatalf("tool %s changed:\n%s\n%s", n, marshal(gd[n]), marshal(wd[n]))
				}
			}
			var extra []string
			set := map[string]bool{}
			for _, n := range wn {
				set[n] = true
			}
			for _, n := range gn {
				if !set[n] {
					extra = append(extra, n)
				}
			}
			for _, n := range extra {
				if !strings.HasPrefix(n, "forgia_vault_contract_") && !strings.HasPrefix(n, "forgia_vault_lifecycle_") &&
					!strings.HasPrefix(n, "forgia_vault_attempt_") && n != "forgia_vault_sdd_finalize" &&
					n != "forgia_vault_archive_resolve" && n != "forgia_vault_archive_get" && n != "forgia_vault_release_get" {
					t.Fatalf("unexpected new tool %s", n)
				}
			}
		case paired && (id == "11" || id == "12" || id == "30"):
			// Listings gain the paired items after the legacy ones; the legacy
			// items themselves are unchanged.
			gp, wp := toolPayload(t, g), toolPayload(t, w)
			for _, key := range []string{"fds"} {
				if marshal(legacyItems(gp[key])) != marshal(wp[key]) {
					t.Fatalf("id %s: legacy items differ\n%s\n%s", id, marshal(legacyItems(gp[key])), marshal(wp[key]))
				}
			}
			if id != "30" && gp["count"].(float64) < wp["count"].(float64) {
				t.Fatalf("id %s: count shrank", id)
			}
		default:
			if g != w {
				t.Errorf("id %s differs from the v0.8.0 golden\n got %s\nwant %s", id, g, w)
			}
		}
	}
}

func TestFD012CompatibilityMCPReadsMatchGoldens(t *testing.T) {
	for _, paired := range []bool{false, true} {
		name := map[bool]string{false: "legacy-only", true: "with-a-paired-FD"}[paired]
		t.Run(name, func(t *testing.T) {
			dir := fixtureCopy(t, paired)
			before := treeDigestOf(t, dir)
			t.Run("ordinary", func(t *testing.T) {
				compareSession(t, "mcp-ordinary", runCompat(t, dir, sessionInput(t, "ordinary.jsonl"), "mcp", "serve"), paired)
			})
			t.Run("authoring", func(t *testing.T) {
				compareSession(t, "mcp-authoring", runCompat(t, dir, sessionInput(t, "authoring.jsonl"),
					"mcp", "serve", "--authoring", "--project-root", dir), paired)
			})
			if treeDigestOf(t, dir) != before {
				t.Fatal("reads changed the tree")
			}
		})
	}
}

// TestFD012CompatibilityRefusedWritesLeaveTheTreeUnchanged runs one attempted
// write per legacy mutating tool against a copy with a paired FD. The v0.8.0
// goldens record what that old binary did (it does not know paired folders and
// even created a legacy FD of the same id); the new binary must refuse every
// one of them without touching the tree.
func TestFD012CompatibilityRefusedWritesLeaveTheTreeUnchanged(t *testing.T) {
	for _, mode := range []string{"ordinary", "authoring"} {
		b, err := os.ReadFile(filepath.Join(compatDir, "mcp", "refuse-"+mode+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			n := i + 1
			t.Run(mode+"/"+string(rune('0'+n)), func(t *testing.T) {
				dir := fixtureCopy(t, true)
				before := treeDigestOf(t, dir)
				args := []string{"mcp", "serve"}
				if mode == "authoring" {
					args = append(args, "--authoring", "--project-root", dir)
				}
				got := runCompat(t, dir, []byte(handshake+line+"\n"), args...)
				if treeDigestOf(t, dir) != before {
					t.Fatalf("the refused write changed the tree\n%s", got.stdout)
				}
				order, frames := responses(t, got.stdout)
				last := toolPayload(t, frames[order[len(order)-1]])
				e, _ := last["error"].(map[string]any)
				code, _ := e["code"].(string)
				if code != "precondition_failed" && code != "conflict" {
					t.Fatalf("expected a refusal, got %v", last)
				}
				// The golden exists and recorded the v0.8.0 run of the same request.
				_ = golden(t, "refuse-"+mode+"-"+string(rune('0'+n)))
			})
		}
	}
}
