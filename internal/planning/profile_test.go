package planning

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/config"
)

// execFile writes an executable file and returns its absolute path.
func execFile(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	claude := execFile(t, dir, "claude")
	other := execFile(t, dir, "harness")
	spaced := filepath.Join(dir, "My Tools")
	if err := os.Mkdir(spaced, 0o755); err != nil {
		t.Fatal(err)
	}
	spacedBin := execFile(t, spaced, "harness")
	plainFile := filepath.Join(dir, "notexec")
	if err := os.WriteFile(plainFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	two := 7200
	bad := 0

	cfg := func(p config.PlanningProfile) *config.PlanningConfig {
		return &config.PlanningConfig{Profiles: map[string]config.PlanningProfile{"p": p}}
	}
	tests := []struct {
		name    string
		cfg     *config.PlanningConfig
		sel     Selection
		wantErr string
	}{
		{"no selection", &config.PlanningConfig{}, Selection{}, "no planning profile selected"},
		{"unknown profile", &config.PlanningConfig{}, Selection{Profile: "p"}, "not defined"},
		{"bad name", &config.PlanningConfig{}, Selection{Profile: "Bad Name"}, "invalid profile name"},
		{"relative command", cfg(config.PlanningProfile{Adapter: "command", Command: "./h"}), Selection{Profile: "p"}, "absolute path or a bare"},
		{"relative dir command", cfg(config.PlanningProfile{Adapter: "command", Command: "bin/h"}), Selection{Profile: "p"}, "absolute path or a bare"},
		{"missing absolute", cfg(config.PlanningProfile{Adapter: "command", Command: filepath.Join(dir, "nope")}), Selection{Profile: "p"}, "no such file"},
		{"not executable", cfg(config.PlanningProfile{Adapter: "command", Command: plainFile}), Selection{Profile: "p"}, "not executable"},
		{"directory", cfg(config.PlanningProfile{Adapter: "command", Command: dir}), Selection{Profile: "p"}, "not a regular file"},
		{"bad model", cfg(config.PlanningProfile{Adapter: "claude", Command: claude, Model: "-x"}), Selection{Profile: "p"}, "invalid model"},
		{"bad model flag", cfg(config.PlanningProfile{Adapter: "claude", Command: claude, Model: "opus"}), Selection{Profile: "p", Model: "a b"}, "invalid model"},
		{"claude needs model", cfg(config.PlanningProfile{Adapter: "claude", Command: claude}), Selection{Profile: "p"}, "requires a model"},
		{"claude wrong basename", cfg(config.PlanningProfile{Adapter: "claude", Command: other, Model: "opus"}), Selection{Profile: "p"}, "named claude"},
		{"claude args", cfg(config.PlanningProfile{Adapter: "claude", Command: claude, Model: "opus", Args: []string{"x"}}), Selection{Profile: "p"}, "only allowed for adapter command"},
		{"unknown placeholder", cfg(config.PlanningProfile{Adapter: "command", Command: other, Args: []string{"{nope}"}}), Selection{Profile: "p"}, "unknown placeholder {nope}"},
		{"model placeholder without model", cfg(config.PlanningProfile{Adapter: "command", Command: other, Args: []string{"{model}"}}), Selection{Profile: "p"}, "no model"},
		{"unsupported adapter", cfg(config.PlanningProfile{Adapter: "openhands", Command: other}), Selection{Profile: "p"}, "unsupported adapter"},
		{"empty adapter", cfg(config.PlanningProfile{Command: other}), Selection{Profile: "p"}, "unsupported adapter"},
		{"timeout flag low", cfg(config.PlanningProfile{Adapter: "command", Command: other}), Selection{Profile: "p", Timeout: time.Millisecond}, "out of range"},
		{"timeout flag high", cfg(config.PlanningProfile{Adapter: "command", Command: other}), Selection{Profile: "p", Timeout: 25 * time.Hour}, "out of range"},
		{"timeout config zero", &config.PlanningConfig{TimeoutSeconds: &bad, Profiles: map[string]config.PlanningProfile{"p": {Adapter: "command", Command: other}}}, Selection{Profile: "p"}, "timeout_seconds"},
		{"ok command spaced", cfg(config.PlanningProfile{Adapter: "command", Command: spacedBin, Args: []string{"--m", "{model}", "{mcp_config}", "{project_root}"}, Model: "m1"}), Selection{Profile: "p"}, ""},
		{"ok claude", cfg(config.PlanningProfile{Adapter: "claude", Command: claude, Model: "opus"}), Selection{Profile: "p"}, ""},
		{"ok default", &config.PlanningConfig{DefaultProfile: "p", TimeoutSeconds: &two, Profiles: map[string]config.PlanningProfile{"p": {Adapter: "command", Command: other}}}, Selection{}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, to, err := Resolve(tc.cfg, "/user/config.toml", tc.sel)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !filepath.IsAbs(p.Command) {
				t.Errorf("Command %q not absolute", p.Command)
			}
			if tc.name == "ok default" && to != 2*time.Hour {
				t.Errorf("timeout = %v", to)
			}
		})
	}
}

func TestResolveNoSelectionNamesUserConfig(t *testing.T) {
	_, _, err := Resolve(&config.PlanningConfig{}, "/home/u/.config/forgia/config.toml", Selection{})
	if err == nil || !strings.Contains(err.Error(), "/home/u/.config/forgia/config.toml") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveDefaultsAndOverrides(t *testing.T) {
	dir := t.TempDir()
	h := execFile(t, dir, "harness")
	cfg := &config.PlanningConfig{Profiles: map[string]config.PlanningProfile{
		"p": {Adapter: "command", Command: h, Model: "m1", InheritProviderEnv: true},
	}}
	p, to, err := Resolve(cfg, "x", Selection{Profile: "p", Model: "m2", Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if p.Model != "m2" || to != 30*time.Second || !p.InheritProviderEnv {
		t.Errorf("p=%+v to=%v", p, to)
	}
	_, to, err = Resolve(cfg, "x", Selection{Profile: "p"})
	if err != nil || to != DefaultTimeout {
		t.Errorf("default timeout = %v err=%v", to, err)
	}
}

func TestResolveBareNameUsesPathOnce(t *testing.T) {
	dir := t.TempDir()
	want := execFile(t, dir, "myharness")
	t.Setenv("PATH", dir)
	cfg := &config.PlanningConfig{Profiles: map[string]config.PlanningProfile{"p": {Adapter: "command", Command: "myharness"}}}
	p, _, err := Resolve(cfg, "x", Selection{Profile: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Command != want {
		t.Errorf("Command = %q, want %q", p.Command, want)
	}
	t.Setenv("PATH", t.TempDir())
	if _, _, err := Resolve(cfg, "x", Selection{Profile: "p"}); err == nil {
		t.Error("bare name absent from PATH must fail")
	}
}

func TestSubstituteArgs(t *testing.T) {
	got := SubstituteArgs([]string{"--model", "{model}", "a {mcp_config} b", "{project_root}"}, "m", "/t/mcp.json", "/r o")
	want := []string{"--model", "m", "a /t/mcp.json b", "/r o"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q", got)
	}
}

func TestChildEnv(t *testing.T) {
	parent := []string{
		"PATH=/bin", "HOME=/h", "ANTHROPIC_API_KEY=k", "anthropic_base_url=u", "ANTHROPIC_FOO=x",
		"CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_USE_VERTEX=1", "CLAUDE_CODE_USE_FOUNDRY=1",
		"AWS_BEARER_TOKEN_BEDROCK=t", "CLAUDE_CODE_OTHER=keep", "AWS_REGION=eu",
	}
	got, mode := ChildEnv(parent, false)
	if mode != EnvStripped || strings.Join(got, ",") != "PATH=/bin,HOME=/h,CLAUDE_CODE_OTHER=keep,AWS_REGION=eu" {
		t.Errorf("stripped: %v %s", got, mode)
	}
	got, mode = ChildEnv(parent, true)
	if mode != EnvInherited || len(got) != len(parent) {
		t.Errorf("inherited: %v %s", got, mode)
	}
}

func TestParseClaudeOutput(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr bool
		want    claudeResult
	}{
		{"empty", "", true, claudeResult{}},
		{"malformed", "{not json", true, claudeResult{}},
		{"wrong type", `{"type":"assistant","result":"x"}`, true, claudeResult{}},
		{"neither", `{"type":"result"}`, true, claudeResult{}},
		{"ok", `{"type":"result","is_error":false,"result":" hi ","session_id":"s","model":"m"}`, false, claudeResult{Result: "hi", SessionID: "s", Model: "m"}},
		{"is_error", `{"type":"result","is_error":true,"result":"boom"}`, false, claudeResult{Result: "boom", IsError: true}},
		{"model usage", `{"type":"result","is_error":false,"result":"r","modelUsage":{"claude-b":{},"claude-a":{}}}`, false, claudeResult{Result: "r", Model: "claude-a,claude-b"}},
		{"array", `[{"type":"system"},{"type":"result","is_error":false,"result":"r"}]`, false, claudeResult{Result: "r"}},
		{"array without result", `[{"type":"system"}]`, true, claudeResult{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseClaudeOutput([]byte(tc.in))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if err == nil && got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestShellAllowlist(t *testing.T) {
	for _, n := range []string{"arch-init", "arch-update", "fd-new", "fd-review", "fd-sdd"} {
		if _, err := CheckShellMethod(n); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	for _, n := range []string{"sdd-assign", "fd-status", "", "exec"} {
		_, err := CheckShellMethod(n)
		if err == nil || !strings.Contains(err.Error(), "not supported from the shell; use an agent client with `forgia mcp serve`") {
			t.Errorf("%q: err = %v", n, err)
		}
	}
	m, _ := ShellMethodByName("arch-init")
	if !m.Context().Overview || m.Context().Architecture {
		t.Errorf("arch-init context %+v", m.Context())
	}
	m, _ = ShellMethodByName("fd-new")
	if m.Context().Overview || !m.Context().Architecture {
		t.Errorf("fd-new context %+v", m.Context())
	}
}
