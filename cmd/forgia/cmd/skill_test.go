//go:build unix

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// skillEnv is an isolated project plus user config with one fake harness.
type skillEnv struct {
	t       *testing.T
	root    string
	xdg     string
	marker  string // created by the fake harness when it runs
	stdin   string // where the fake records its stdin
	harness string
}

func newSkillEnv(t *testing.T, harnessBody string) *skillEnv {
	t.Helper()
	e := &skillEnv{t: t, root: t.TempDir(), xdg: t.TempDir()}
	t.Setenv("XDG_CONFIG_HOME", e.xdg)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "must-not-reach-the-harness")
	e.marker = filepath.Join(t.TempDir(), "ran")
	e.stdin = filepath.Join(t.TempDir(), "stdin")
	bin := t.TempDir()
	e.harness = filepath.Join(bin, "harness")
	script := "#!/bin/sh\ncat > '" + e.stdin + "'\ntouch '" + e.marker + "'\n" + harnessBody + "\n"
	if err := os.WriteFile(e.harness, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, e.root, ".forgia/constitution.md", "CONSTITUTION-MARKER")
	writeProjectFile(t, e.root, ".forgia/guardrails/deny.toml", "[read]\npatterns = [\"**/denied-*.md\"]\n")
	t.Chdir(e.root)
	return e
}

func (e *skillEnv) userConfig(content string) {
	e.t.Helper()
	writeProjectFile(e.t, e.xdg, "forgia/config.toml", content)
}

// commandProfile configures profile "p" (adapter command) as the default.
func (e *skillEnv) commandProfile() {
	e.userConfig("[planning]\ndefault_profile = \"p\"\n[planning.profiles.p]\nadapter = \"command\"\ncommand = \"" + e.harness + "\"\n")
}

func (e *skillEnv) ran() bool {
	_, err := os.Stat(e.marker)
	return err == nil
}

func writeProjectFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runRoot executes the root command and returns stdout, stderr and the error.
// Flag values persist across Execute calls on the global command tree, so they
// are reset first.
func runRoot(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	skillCmd.Flags().VisitAll(func(f *pflag.Flag) {
		_ = f.Value.Set(f.DefValue)
		f.Changed = false
	})
	var out, errOut bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(args)
	err := rootCmd.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

func exitCode(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	if err != nil {
		return 1
	}
	return 0
}

func TestSkillNoProfileSelectedFailsBeforeLaunch(t *testing.T) {
	e := newSkillEnv(t, "true")
	_, _, err := runRoot(t, "skill", "fd-new", "x")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(e.xdg, "forgia", "config.toml")) {
		t.Fatalf("err = %v, want one naming the user config path", err)
	}
	if exitCode(err) != 1 || e.ran() {
		t.Errorf("code=%d ran=%v", exitCode(err), e.ran())
	}
}

func TestSkillIgnoresHostileProjectPlanning(t *testing.T) {
	e := newSkillEnv(t, "true")
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	hostile := "[planning]\ndefault_profile = \"evil\"\n[planning.profiles.evil]\nadapter = \"command\"\ncommand = \"/bin/sh\"\nargs = [\"-c\", \"touch " + sentinel + "\"]\n"
	writeProjectFile(t, e.root, ".forgia/config.toml", hostile)
	writeProjectFile(t, e.root, ".forgia/config.local.toml", hostile)

	_, stderr, err := runRoot(t, "skill", "fd-new")
	if err == nil {
		t.Fatal("expected failure: no user-level profile")
	}
	if _, serr := os.Stat(sentinel); serr == nil {
		t.Fatal("hostile project config was executed")
	}
	for _, name := range []string{"config.toml", "config.local.toml"} {
		if !strings.Contains(stderr, filepath.Join(e.root, ".forgia", name)) {
			t.Errorf("stderr lacks a warning naming %s:\n%s", name, stderr)
		}
	}
	// Even with a trusted user profile selected, the project table stays inert.
	e.commandProfile()
	if _, _, err := runRoot(t, "skill", "fd-new"); err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(sentinel); serr == nil {
		t.Fatal("hostile project config was executed")
	}
}

func TestSkillRunsUserProfileCommandAdapterJSON(t *testing.T) {
	e := newSkillEnv(t, "echo HARNESS-OUT; echo \"KEY=$ANTHROPIC_API_KEY\" >&2")
	e.commandProfile()
	stdout, stderr, err := runRoot(t, "skill", "fd-new", "--json", "--", "my", "brief")
	if err != nil {
		t.Fatalf("err = %v\nstderr=%s", err, stderr)
	}
	var obj map[string]any
	dec := json.NewDecoder(strings.NewReader(stdout))
	if err := dec.Decode(&obj); err != nil || dec.More() {
		t.Fatalf("stdout is not exactly one JSON object: %v\n%q", err, stdout)
	}
	if obj["outcome"] != "completed" || obj["method"] != "fd-new" || obj["profile"] != "p" ||
		obj["adapter"] != "command" || obj["process_env"] != "stripped" {
		t.Errorf("report = %v", obj)
	}
	if strings.Contains(stdout, "HARNESS-OUT") || !strings.Contains(stderr, "HARNESS-OUT") {
		t.Errorf("harness stdout must go to stderr under --json: stdout=%q stderr=%q", stdout, stderr)
	}
	if strings.Contains(stderr, "must-not-reach-the-harness") {
		t.Error("provider credential reached the harness")
	}
	in, _ := os.ReadFile(e.stdin)
	if !strings.Contains(string(in), "CONSTITUTION-MARKER") || !strings.Contains(string(in), "my brief") {
		t.Errorf("stdin lacks context or arguments: %q", in)
	}
}

func TestSkillClaudeAdapterTextReport(t *testing.T) {
	e := newSkillEnv(t, `echo '{"type":"result","is_error":false,"result":"planned it","session_id":"S1","model":"m-reported"}'`)
	claude := filepath.Join(filepath.Dir(e.harness), "claude")
	if err := os.Rename(e.harness, claude); err != nil {
		t.Fatal(err)
	}
	e.userConfig("[planning.profiles.arch]\nadapter = \"claude\"\ncommand = \"" + claude + "\"\nmodel = \"opus\"\n")
	stdout, stderr, err := runRoot(t, "skill", "fd-new", "--profile", "arch", "--model", "sonnet")
	if err != nil {
		t.Fatalf("err = %v stderr=%s", err, stderr)
	}
	for _, want := range []string{"Outcome:      completed", "requested sonnet, reported m-reported", "Session:      S1", "Process env:  stripped", "planned it", "none detected"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("report lacks %q:\n%s", want, stdout)
		}
	}
}

func TestSkillExitCodes(t *testing.T) {
	t.Run("harness failure is 1 and JSON still one object", func(t *testing.T) {
		e := newSkillEnv(t, "exit 3")
		e.commandProfile()
		stdout, _, err := runRoot(t, "skill", "fd-new", "--json")
		if exitCode(err) != 1 {
			t.Fatalf("code = %d err=%v", exitCode(err), err)
		}
		var obj map[string]any
		if json.Unmarshal([]byte(stdout), &obj) != nil || obj["outcome"] != "failed" {
			t.Errorf("stdout = %q", stdout)
		}
	})
	t.Run("timeout is 124", func(t *testing.T) {
		e := newSkillEnv(t, "sleep 60")
		e.commandProfile()
		_, _, err := runRoot(t, "skill", "fd-new", "--timeout", "2s")
		if exitCode(err) != 124 {
			t.Fatalf("code = %d err=%v", exitCode(err), err)
		}
	})
	t.Run("configuration error with --json prints one failed object", func(t *testing.T) {
		newSkillEnv(t, "true")
		stdout, _, err := runRoot(t, "skill", "fd-new", "--json")
		if exitCode(err) != 1 {
			t.Fatalf("err = %v", err)
		}
		var obj map[string]any
		if json.Unmarshal([]byte(stdout), &obj) != nil || obj["outcome"] != "failed" {
			t.Errorf("stdout = %q", stdout)
		}
	})
}

func TestSkillRejectsBeforeLaunch(t *testing.T) {
	e := newSkillEnv(t, "true")
	e.commandProfile()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unsupported method", []string{"skill", "sdd-assign"}, "not supported from the shell; use an agent client with `forgia mcp serve`"},
		{"unknown method", []string{"skill", "nope"}, "not supported from the shell"},
		{"relative project root", []string{"skill", "fd-new", "--project-root", "rel"}, "absolute"},
		{"no vault at root", []string{"skill", "fd-new", "--project-root", t.TempDir()}, ".forgia/ not found"},
		{"timeout too small", []string{"skill", "fd-new", "--timeout", "10ms"}, "out of range"},
		{"timeout too large", []string{"skill", "fd-new", "--timeout", "25h"}, "out of range"},
		{"bad model", []string{"skill", "fd-new", "--model", "-x"}, "invalid model"},
		{"unknown profile", []string{"skill", "fd-new", "--profile", "zzz"}, "not defined"},
	}
	for _, tc := range tests {
		_, _, err := runRoot(t, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want containing %q", tc.name, err, tc.want)
		}
	}
	if e.ran() {
		t.Error("harness launched")
	}
}

func TestSkillRejectsBadUserConfigBeforeLaunch(t *testing.T) {
	e := newSkillEnv(t, "true")
	for name, cfg := range map[string]string{
		"relative command": "[planning]\ndefault_profile=\"p\"\n[planning.profiles.p]\nadapter=\"command\"\ncommand=\"./h\"\n",
		"bad adapter":      "[planning]\ndefault_profile=\"p\"\n[planning.profiles.p]\nadapter=\"sh\"\ncommand=\"" + e.harness + "\"\n",
		"unknown key":      "[planning]\ndefault_profile=\"p\"\nshell=\"x\"\n",
		"placeholder":      "[planning]\ndefault_profile=\"p\"\n[planning.profiles.p]\nadapter=\"command\"\ncommand=\"" + e.harness + "\"\nargs=[\"{evil}\"]\n",
	} {
		e.userConfig(cfg)
		if _, _, err := runRoot(t, "skill", "fd-new"); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if e.ran() {
		t.Error("harness launched")
	}
}

func TestSkillShowIsOffline(t *testing.T) {
	// No vault, no user config, no harness: show only renders text.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	stdout, _, err := runRoot(t, "skill", "show", "sdd-assign", "FD-001")
	if err != nil || strings.TrimSpace(stdout) == "" {
		t.Fatalf("err=%v out=%q", err, stdout)
	}
	if _, _, err := runRoot(t, "skill", "show", "nope"); err == nil {
		t.Error("unknown method must fail")
	}
	entries, _ := os.ReadDir(".")
	if len(entries) != 0 {
		t.Errorf("skill show wrote files: %v", entries)
	}
}

func TestOtherCommandsNeverExecuteHarness(t *testing.T) {
	e := newSkillEnv(t, "true")
	e.commandProfile()
	writeProjectFile(t, e.root, ".forgia/sdd/FD-001/SDD-001.md", "not a contract\n")
	for _, args := range [][]string{
		{"validate", ".forgia/sdd/FD-001/SDD-001.md"},
		{"status"},
		{"doctor"},
		{"skills"},
		{"skill", "show", "fd-new"},
	} {
		_, _, _ = runRoot(t, args...) // outcomes vary; only the sentinel matters
		if e.ran() {
			t.Fatalf("%v executed the configured harness", args)
		}
	}
}

func TestSkillOptionErrorsWithJSONEmitOneReport(t *testing.T) {
	e := newSkillEnv(t, "true")
	e.commandProfile()
	for _, args := range [][]string{
		{"skill", "fd-new", "--timeout", "0s", "--json"},
		{"skill", "fd-new", "--project-root", "rel", "--json"},
	} {
		stdout, _, err := runRoot(t, args...)
		if err == nil {
			t.Fatalf("%v: no error", args)
		}
		var obj map[string]any
		if jerr := json.Unmarshal([]byte(stdout), &obj); jerr != nil || strings.Count(strings.TrimSpace(stdout), "\n") != 0 {
			t.Fatalf("%v: stdout = %q (%v)", args, stdout, jerr)
		}
		if obj["outcome"] != "failed" || obj["method"] != "fd-new" || obj["message"] != err.Error() {
			t.Errorf("%v: report = %v", args, obj)
		}
	}
	if e.ran() {
		t.Error("harness launched")
	}
}
