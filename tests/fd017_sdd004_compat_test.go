package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// FD-017 SDD-004: compatibility of the public surface (TEST-2 of the SDD;
// cases E-08 and E-09). The built binary is compared with two frozen files
// under testdata/fd017-sdd004:
//
//   - cli-v0.9.1.json: every command path of the released v0.9.1 binary with
//     its flags. Produced from the release binary `forgia v0.9.1`, SHA-256
//     bb73544516772989ab00c97b85ca6eed4c7b414ed8517c288036c1922e982243.
//   - mcp-e5fbeee.json: the tool catalogue of every MCP mode of a binary built
//     from commit e5fbeee (`go build ./cmd/forgia`, version "dev"), SHA-256
//     1ef56f6a93be6ddaceee342014a71308a04523dd66eeb3a7cdbd0e119e9d7acc.
//
// Both files were written by the tests of this file in capture mode, so the
// reference and the built binary are read by the same code:
//
//	FORGIA_FD017_SDD004_CLI_REFERENCE=<v0.9.1 binary> \
//	FORGIA_FD017_SDD004_MCP_REFERENCE=<e5fbeee binary> \
//	go test -count=1 ./tests -run 'TestFD017SDD004(CLI|MCP)Compatibility'
//
// In capture mode a binary with another digest is refused, the file is
// written and the test ends; the comparison then runs without the variables.
// A normal run needs neither reference binary. Each file records the digest
// of the binary it was read from.

const (
	fd017CompatDir        = "testdata/fd017-sdd004"
	fd017CLIReferenceEnv  = "FORGIA_FD017_SDD004_CLI_REFERENCE"
	fd017MCPReferenceEnv  = "FORGIA_FD017_SDD004_MCP_REFERENCE"
	fd017CLIReferenceSHA  = "bb73544516772989ab00c97b85ca6eed4c7b414ed8517c288036c1922e982243"
	fd017MCPReferenceSHA  = "1ef56f6a93be6ddaceee342014a71308a04523dd66eeb3a7cdbd0e119e9d7acc"
	fd017CLIReferenceName = "forgia v0.9.1 (release binary)"
	fd017MCPReferenceName = "forgia built from commit e5fbeee (version dev)"
)

type fd017Reference struct {
	Binary string `json:"binary"`
	SHA256 string `json:"sha256"`
}

// fd017RunBinary runs any forgia binary with a PATH that holds no tool.
func fd017RunBinary(t *testing.T, bin, dir string, stdin []byte, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = fd017Env(t)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.WaitDelay = 5 * time.Second
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %s %v: %v", bin, args, err)
		}
		code = ee.ExitCode()
	}
	if ctx.Err() != nil {
		t.Fatalf("run %s %v: timed out", bin, args)
	}
	return so.String(), se.String(), code
}

// fd017ReferenceBinary returns the reference binary named by the variable,
// or "" outside capture mode. Another binary than the recorded one is refused.
func fd017ReferenceBinary(t *testing.T, variable, wantSHA string) string {
	t.Helper()
	bin := os.Getenv(variable)
	if bin == "" {
		return ""
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != wantSHA {
		t.Fatalf("%s names a binary with SHA-256 %s; the frozen file is defined by %s", variable, got, wantSHA)
	}
	return bin
}

func fd017WriteFrozen(t *testing.T, name string, v any) {
	t.Helper()
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fd017CompatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fd017CompatDir, name), append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %s", filepath.Join(fd017CompatDir, name))
}

func fd017ReadFrozen(t *testing.T, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fd017CompatDir, name))
	if err != nil {
		t.Fatalf("frozen reference: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// ---- E-08: the command tree ----

var fd017FlagLine = regexp.MustCompile(`^\s+(?:-([A-Za-z0-9]), )?--([A-Za-z0-9][A-Za-z0-9-]*)`)

// fd017CommandTree walks a binary through --help and returns every command
// path ("(root)" for the binary itself) with its flags, long and short, from
// the "Flags:" and "Global Flags:" sections. The built-in help and completion
// commands of the command-line library are left out.
func fd017CommandTree(t *testing.T, bin string) map[string][]string {
	t.Helper()
	dir := t.TempDir()
	out := map[string][]string{}
	var walk func(path []string)
	walk = func(path []string) {
		stdout, stderr, code := fd017RunBinary(t, bin, dir, nil, append(append([]string{}, path...), "--help")...)
		if code != 0 {
			t.Fatalf("%v --help: exit %d\n%s", path, code, stderr)
		}
		flags := map[string]bool{}
		var children []string
		section := ""
		for _, line := range strings.Split(stdout+stderr, "\n") {
			switch {
			case strings.TrimSpace(line) == "":
				section = ""
			case line == "Flags:" || line == "Global Flags:":
				section = "flags"
			case line == "Available Commands:":
				section = "commands"
			case section == "flags":
				if m := fd017FlagLine.FindStringSubmatch(line); m != nil {
					flags["--"+m[2]] = true
					if m[1] != "" {
						flags["-"+m[1]] = true
					}
				}
			case section == "commands":
				if name := strings.Fields(line)[0]; name != "help" && name != "completion" {
					children = append(children, name)
				}
			}
		}
		key := strings.Join(path, " ")
		if key == "" {
			key = "(root)"
		}
		list := make([]string, 0, len(flags))
		for f := range flags {
			list = append(list, f)
		}
		sort.Strings(list)
		out[key] = list
		for _, child := range children {
			walk(append(append([]string{}, path...), child))
		}
	}
	walk(nil)
	return out
}

type fd017FrozenCLI struct {
	Reference fd017Reference      `json:"reference"`
	Commands  map[string][]string `json:"commands"`
}

func fd017Difference(a, b []string) []string {
	in := map[string]bool{}
	for _, s := range b {
		in[s] = true
	}
	out := []string{}
	for _, s := range a {
		if !in[s] {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func fd017Keys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestFD017SDD004CLICompatibilityWith091(t *testing.T) { // E-08
	const file = "cli-v0.9.1.json"
	if ref := fd017ReferenceBinary(t, fd017CLIReferenceEnv, fd017CLIReferenceSHA); ref != "" {
		fd017WriteFrozen(t, file, fd017FrozenCLI{
			Reference: fd017Reference{Binary: fd017CLIReferenceName, SHA256: fd017CLIReferenceSHA},
			Commands:  fd017CommandTree(t, ref),
		})
		return
	}
	var frozen fd017FrozenCLI
	fd017ReadFrozen(t, file, &frozen)
	if frozen.Reference.SHA256 != fd017CLIReferenceSHA || len(frozen.Commands) != 44 {
		t.Fatalf("%s is not the tree of v0.9.1: %+v, %d commands", file, frozen.Reference, len(frozen.Commands))
	}
	built := fd017CommandTree(t, binaryPath)

	// Nothing of v0.9.1 is gone: no command, and no flag of a command.
	for _, path := range fd017Keys(frozen.Commands) {
		flags, ok := built[path]
		if !ok {
			t.Errorf("the command %q of v0.9.1 was removed", path)
			continue
		}
		if gone := fd017Difference(frozen.Commands[path], flags); len(gone) != 0 {
			t.Errorf("%q lost the flags %v of v0.9.1", path, gone)
		}
	}

	// What was added, exactly. Between v0.9.1 and the base commit 00653d2
	// (FD-014 and FD-016): the steering commands, the recheck of an attempt
	// and the steering flags of init. By FD-017: the migration commands and
	// skill --guide.
	wantCommands := []string{
		"attempt steering-recheck",
		"steering", "steering activate", "steering add", "steering impact", "steering init", "steering install",
		"steering resolve", "steering restore", "steering upgrade",
		"migration", "migration apply", "migration plan",
	}
	sort.Strings(wantCommands)
	if got := fd017Difference(fd017Keys(built), fd017Keys(frozen.Commands)); !reflect.DeepEqual(got, wantCommands) {
		t.Errorf("commands added since v0.9.1:\n got %v\nwant %v", got, wantCommands)
	}
	wantFlags := map[string][]string{
		"init": {"--steering", "--steering-catalog-sha256", "--steering-github-repo", "--steering-https-directory",
			"--steering-local-directory", "--steering-release", "--steering-source-name"},
		"skill": {"--guide"},
	}
	gotFlags := map[string][]string{}
	for path := range frozen.Commands {
		if added := fd017Difference(built[path], frozen.Commands[path]); len(added) != 0 {
			gotFlags[path] = added
		}
	}
	if !reflect.DeepEqual(gotFlags, wantFlags) {
		t.Errorf("flags added to the commands of v0.9.1:\n got %v\nwant %v", gotFlags, wantFlags)
	}
	// The three commands of this feature, with their flags.
	steeringFlags := []string{"--steering-catalog-sha256", "--steering-github-repo", "--steering-https-directory",
		"--steering-local-directory", "--steering-release", "--steering-source-name"}
	wantNew := map[string][]string{
		"migration":       {"--help", "-h"},
		"migration plan":  append([]string{"--help", "--json", "-h"}, steeringFlags...),
		"migration apply": append([]string{"--help", "--json", "--plan-digest", "-h"}, steeringFlags...),
	}
	for path, want := range wantNew {
		sort.Strings(want)
		if !reflect.DeepEqual(built[path], want) {
			t.Errorf("flags of %q:\n got %v\nwant %v", path, built[path], want)
		}
	}
}

// ---- E-09: the tool catalogues ----

// fd017MCPModes are the modes of `forgia mcp serve`; "{project}" stands for
// the project directory.
var fd017MCPModes = []struct {
	name string
	args []string
}{
	{"ordinary", nil},
	{"executor", []string{"--role", "executor"}},
	{"reviewer", []string{"--role", "reviewer"}},
	{"coordinator", []string{"--role", "coordinator"}},
	{"authoring", []string{"--authoring", "--project-root", "{project}"}},
}

const fd017ToolsList = `{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}` + "\n"

// fd017Catalogues returns, for every mode, the tool definitions that the
// binary serves in a vault that its own `init` created, by tool name.
func fd017Catalogues(t *testing.T, bin string) map[string]map[string]json.RawMessage {
	t.Helper()
	out := map[string]map[string]json.RawMessage{}
	for _, mode := range fd017MCPModes {
		project := fd017Dir(t)
		if _, stderr, code := fd017RunBinary(t, bin, project, nil, "init"); code != 0 {
			t.Fatalf("init: exit %d\n%s", code, stderr)
		}
		args := []string{"mcp", "serve"}
		for _, a := range mode.args {
			args = append(args, strings.ReplaceAll(a, "{project}", project))
		}
		stdout, stderr, code := fd017RunBinary(t, bin, project, []byte(handshake+fd017ToolsList), args...)
		if code != 0 {
			t.Fatalf("mcp serve %v: exit %d\n%s", mode.args, code, stderr)
		}
		_, frames := responses(t, stdout)
		var list struct {
			Result struct {
				Tools      []json.RawMessage `json:"tools"`
				NextCursor string            `json:"nextCursor"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(frames["10"]), &list); err != nil || len(list.Result.Tools) == 0 {
			t.Fatalf("%s: tools/list: %v\n%s", mode.name, err, stdout)
		}
		if list.Result.NextCursor != "" {
			t.Fatalf("%s: the catalogue is paged; this test reads one page", mode.name)
		}
		defs := map[string]json.RawMessage{}
		for _, raw := range list.Result.Tools {
			var named struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &named); err != nil || named.Name == "" || defs[named.Name] != nil {
				t.Fatalf("%s: tool definition %s: %v", mode.name, raw, err)
			}
			// Keys sorted, no insignificant space: one form for both binaries.
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			defs[named.Name] = json.RawMessage(marshal(v))
		}
		out[mode.name] = defs
	}
	return out
}

type fd017FrozenMCP struct {
	Reference fd017Reference                        `json:"reference"`
	Modes     map[string]map[string]json.RawMessage `json:"modes"`
}

func TestFD017SDD004MCPCompatibilityWithE5fbeee(t *testing.T) { // E-09
	const file = "mcp-e5fbeee.json"
	if ref := fd017ReferenceBinary(t, fd017MCPReferenceEnv, fd017MCPReferenceSHA); ref != "" {
		fd017WriteFrozen(t, file, fd017FrozenMCP{
			Reference: fd017Reference{Binary: fd017MCPReferenceName, SHA256: fd017MCPReferenceSHA},
			Modes:     fd017Catalogues(t, ref),
		})
		return
	}
	var frozen fd017FrozenMCP
	fd017ReadFrozen(t, file, &frozen)
	if frozen.Reference.SHA256 != fd017MCPReferenceSHA || len(frozen.Modes) != len(fd017MCPModes) {
		t.Fatalf("%s is not the catalogue of e5fbeee: %+v, %d modes", file, frozen.Reference, len(frozen.Modes))
	}
	// The sizes of the frozen catalogues, as a guard on the file itself.
	for mode, n := range map[string]int{"ordinary": 38, "executor": 14, "reviewer": 14, "coordinator": 31, "authoring": 20} {
		if len(frozen.Modes[mode]) != n {
			t.Fatalf("%s: the frozen %s catalogue has %d tools, want %d", file, mode, len(frozen.Modes[mode]), n)
		}
	}
	built := fd017Catalogues(t, binaryPath)
	exceptions := 0
	for _, mode := range fd017MCPModes {
		want, got := frozen.Modes[mode.name], built[mode.name]
		names := func(m map[string]json.RawMessage) []string {
			out := make([]string, 0, len(m))
			for n := range m {
				out = append(out, n)
			}
			sort.Strings(out)
			return out
		}
		if !reflect.DeepEqual(names(got), names(want)) {
			t.Errorf("%s: tool names changed\n removed %v\n   added %v", mode.name, fd017Difference(names(want), names(got)), fd017Difference(names(got), names(want)))
			continue
		}
		for _, name := range names(want) {
			// The frozen file is indented; both sides are compared in one form.
			var frozenDef any
			if err := json.Unmarshal(want[name], &frozenDef); err != nil {
				t.Fatal(err)
			}
			g, w := string(got[name]), marshal(frozenDef)
			if name == "forgia_vault_authoring_context" {
				// The one declared exception (FD-017 SDD-001): the optional
				// argument guides. It must be there, exactly as declared, and
				// not required; without it the definition is the frozen one.
				var def map[string]any
				if err := json.Unmarshal(got[name], &def); err != nil {
					t.Fatal(err)
				}
				schema := def["inputSchema"].(map[string]any)
				props := schema["properties"].(map[string]any)
				if marshal(props["guides"]) != authoringContextGuides {
					t.Errorf("%s: the guides argument of %s: %s", mode.name, name, marshal(props["guides"]))
				}
				for _, r := range asList(schema["required"]) {
					if r == "guides" {
						t.Errorf("%s: guides is a required argument of %s", mode.name, name)
					}
				}
				delete(props, "guides")
				g = marshal(def)
				exceptions++
			}
			if g != w {
				t.Errorf("%s: the definition of %s changed:\n got %s\nwant %s", mode.name, name, g, w)
			}
		}
	}
	if exceptions != 1 {
		t.Errorf("the exception for forgia_vault_authoring_context was applied %d times, want once (authoring mode)", exceptions)
	}
}
