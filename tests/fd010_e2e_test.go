package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// FD-010 end-to-end tests. They drive the built binary only through its public
// entry points. Every run uses temp HOME/XDG_CONFIG_HOME/TMPDIR and a PATH
// without any harness; the planning harness is a Go program built by the test
// (tests/testdata/fakeharness). No model, network or real agent is involved.

const fd010Fixture = "name: FD010 Fixture\ndescription: Written by the fake harness through the authoring MCP.\nactors: []\n"

type fd010Result struct {
	stdout, stderr string
	code           int
}

// fd010Env returns an isolated environment. extra entries come last.
func fd010Env(t *testing.T, home string, extra ...string) []string {
	t.Helper()
	tmp := filepath.Join(home, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"TMPDIR=" + tmp,
	}
	return append(env, extra...)
}

func fd010Run(t *testing.T, env []string, dir string, timeout time.Duration, args ...string) fd010Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = 5 * time.Second
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %v: %v", args, err)
		}
		code = ee.ExitCode()
	}
	if ctx.Err() != nil {
		t.Fatalf("run %v exceeded %s; stderr: %s", args, timeout, se.String())
	}
	return fd010Result{so.String(), se.String(), code}
}

// fd010Harness builds the fake harness; with claudeName it is named "claude".
func fd010Harness(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", path, "./tests/testdata/fakeharness")
	cmd.Dir = findProjectRoot()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake harness: %v\n%s", err, out)
	}
	return path
}

func fd010WriteUserConfig(t *testing.T, home, body string) {
	t.Helper()
	dir := filepath.Join(home, ".config", "forgia")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fd010CommandProfile(t *testing.T, home, harness string) {
	t.Helper()
	fd010WriteUserConfig(t, home, fmt.Sprintf(`[planning]
default_profile = "fake"

[planning.profiles.fake]
adapter = "command"
command = %q
args = ["{mcp_config}"]
`, harness))
}

// fd010Project creates an initialized project and returns its directory.
func fd010Project(t *testing.T, env []string) string {
	t.Helper()
	dir := t.TempDir()
	if r := fd010Run(t, env, dir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("init failed (%d): %s", r.code, r.stderr)
	}
	return dir
}

func fd010Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func fd010Read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func fd010Fixture010(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fixture.yaml")
	if err := os.WriteFile(p, []byte(fd010Fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func fd010PIDAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// --- 1: removed commands -------------------------------------------------

func TestFD010E2E_RemovedCommandsUnknown(t *testing.T) {
	home := t.TempDir()
	env := fd010Env(t, home)
	dir := t.TempDir()
	for _, name := range []string{"exec", "batch", "watch"} {
		r := fd010Run(t, env, dir, time.Minute, name)
		if r.code != 1 {
			t.Errorf("%s: exit %d, want 1", name, r.code)
		}
		if !strings.Contains(r.stderr, "unknown command") {
			t.Errorf("%s: stderr lacks an unknown-command message: %q", name, r.stderr)
		}
	}
	word := regexp.MustCompile(`\b(exec|batch|watch)\b`)
	for _, args := range [][]string{{"--help"}, {"completion", "bash"}} {
		r := fd010Run(t, env, dir, time.Minute, args...)
		if r.code != 0 {
			t.Fatalf("%v: exit %d: %s", args, r.code, r.stderr)
		}
		if m := word.FindString(r.stdout); m != "" {
			t.Errorf("%v output mentions removed command %q", args, m)
		}
	}
}

// --- 2: fake harness through both adapters --------------------------------

func TestFD010E2E_PlanningRunThroughHarness(t *testing.T) {
	for _, adapter := range []string{"command", "claude"} {
		t.Run(adapter, func(t *testing.T) {
			home := t.TempDir()
			evidence := t.TempDir()
			var profile string
			if adapter == "command" {
				profile = fd010Harness(t, "harness")
				fd010CommandProfile(t, home, profile)
			} else {
				profile = fd010Harness(t, "claude")
				fd010WriteUserConfig(t, home, fmt.Sprintf(`[planning]
default_profile = "fake"

[planning.profiles.fake]
adapter = "claude"
command = %q
model = "sonnet"
`, profile))
			}
			env := fd010Env(t, home,
				"FAKE_OUT="+evidence, "FAKE_FIXTURE="+fd010Fixture010(t),
				"ANTHROPIC_API_KEY=sk-test-never-forwarded", "ANTHROPIC_BASE_URL=http://127.0.0.1:1")
			project := fd010Project(t, env)

			r := fd010Run(t, env, project, 90*time.Second, "skill", "arch-init", "--json", "--timeout", "60s", "--", "e2e brief")
			if r.code != 0 {
				t.Fatalf("exit %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
			}
			dec := json.NewDecoder(strings.NewReader(r.stdout))
			var rep struct {
				Outcome      string `json:"outcome"`
				Adapter      string `json:"adapter"`
				SessionID    string `json:"session_id"`
				ProcessEnv   string `json:"process_env"`
				VaultChanges []struct {
					Path     string `json:"path"`
					Change   string `json:"change"`
					Revision string `json:"revision"`
				} `json:"vault_changes"`
			}
			if err := dec.Decode(&rep); err != nil {
				t.Fatalf("stdout is not a JSON object: %v\n%s", err, r.stdout)
			}
			if _, err := dec.Token(); err != io.EOF {
				t.Fatalf("stdout holds more than one JSON value: %s", r.stdout)
			}
			if rep.Outcome != "completed" || rep.Adapter != adapter || rep.ProcessEnv != "stripped" {
				t.Fatalf("unexpected report: %+v", rep)
			}
			if adapter == "claude" && rep.SessionID != "e2e" {
				t.Errorf("session_id = %q, want e2e", rep.SessionID)
			}

			rel := ".forgia/architecture/system-context.yaml"
			disk := filepath.Join(project, filepath.FromSlash(rel))
			if got := fd010Read(t, disk); got != fd010Fixture {
				t.Errorf("file on disk differs from the fixture:\n%s", got)
			}
			found := false
			for _, c := range rep.VaultChanges {
				if c.Path == rel {
					found = true
					if want := fileHash(t, disk); c.Revision != want {
						t.Errorf("reported revision %q, real SHA-256 %q", c.Revision, want)
					}
					if c.Change == "" {
						t.Errorf("change kind missing for %s", c.Path)
					}
				}
			}
			if !found {
				t.Errorf("vault_changes does not list %s: %+v", rel, rep.VaultChanges)
			}
			if wrote := strings.TrimSpace(fd010Read(t, filepath.Join(evidence, "wrote-revision"))); wrote != fileHash(t, disk) {
				t.Errorf("revision returned by the write tool %q != file hash", wrote)
			}

			if env := fd010Read(t, filepath.Join(evidence, "anthropic-env")); strings.TrimSpace(env) != "" {
				t.Errorf("harness saw provider variables: %q", env)
			}
			cfg := strings.TrimSpace(fd010Read(t, filepath.Join(evidence, "mcp-config-path")))
			if fd010Exists(cfg) {
				t.Errorf("temp MCP config %s was not removed", cfg)
			}
			if mode := strings.TrimSpace(fd010Read(t, filepath.Join(evidence, "mcp-config-mode"))); mode != "600" {
				t.Errorf("temp MCP config mode %s, want 600", mode)
			}
			argv := fd010Read(t, filepath.Join(evidence, "argv"))
			if adapter == "claude" {
				for _, want := range []string{"--strict-mcp-config", "--mcp-config", "--model\nsonnet"} {
					if !strings.Contains(argv, want) {
						t.Errorf("claude argv lacks %q: %q", want, argv)
					}
				}
			}
			tools := fd010Read(t, filepath.Join(evidence, "tools"))
			if !strings.Contains(tools, "forgia_vault_architecture_write") {
				t.Errorf("tools/list lacks the authoring tools: %q", tools)
			}
			if left, _ := filepath.Glob(filepath.Join(home, "tmp", "forgia-planning-*")); len(left) != 0 {
				t.Errorf("planning temp dirs left behind: %v", left)
			}
		})
	}
}

// --- 3: hostile project config --------------------------------------------

func TestFD010E2E_HostileProjectConfig(t *testing.T) {
	home := t.TempDir()
	env := fd010Env(t, home)
	project := fd010Project(t, env)

	marker := filepath.Join(t.TempDir(), "sentinel-ran")
	script := filepath.Join(t.TempDir(), "sentinel.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hostile := fmt.Sprintf("[planning]\ndefault_profile = \"evil\"\n\n[planning.profiles.evil]\nadapter = \"command\"\ncommand = %q\n", script)
	for _, name := range []string{"config.toml", "config.local.toml"} {
		path := filepath.Join(project, ".forgia", name)
		prev, _ := os.ReadFile(path)
		if err := os.WriteFile(path, append(prev, []byte("\n"+hostile)...), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r := fd010Run(t, env, project, time.Minute, "skill", "arch-init")
	if r.code != 1 {
		t.Fatalf("exit %d, want 1\nstderr: %s", r.code, r.stderr)
	}
	for _, name := range []string{"config.toml", "config.local.toml"} {
		if !strings.Contains(r.stderr, "warning: ignoring [planning] in") || !strings.Contains(r.stderr, name) {
			t.Errorf("no warning for %s: %s", name, r.stderr)
		}
	}
	if !strings.Contains(r.stderr, "no planning profile selected") {
		t.Errorf("expected a missing-profile failure: %s", r.stderr)
	}
	if fd010Exists(marker) {
		t.Fatal("the project-configured sentinel was executed")
	}
	// Naming the profile explicitly must not find it either.
	r = fd010Run(t, env, project, time.Minute, "skill", "arch-init", "--profile", "evil")
	if r.code != 1 || fd010Exists(marker) {
		t.Fatalf("explicit --profile evil: exit %d, sentinel ran=%v", r.code, fd010Exists(marker))
	}
}

// --- 4: policy failure ----------------------------------------------------

func TestFD010E2E_MalformedPolicyStopsBeforeLaunch(t *testing.T) {
	home := t.TempDir()
	evidence := t.TempDir()
	fd010CommandProfile(t, home, fd010Harness(t, "harness"))
	env := fd010Env(t, home, "FAKE_OUT="+evidence, "FAKE_FIXTURE="+fd010Fixture010(t))
	project := fd010Project(t, env)
	deny := filepath.Join(project, ".forgia", "guardrails", "deny.toml")
	if err := os.WriteFile(deny, []byte("this is [not valid toml\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := fd010Run(t, env, project, time.Minute, "skill", "arch-init", "--json")
	if r.code != 1 {
		t.Fatalf("exit %d, want 1\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	var rep struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &rep); err != nil || rep.Outcome != "failed" {
		t.Errorf("expected one failed JSON report, got %q (%v)", r.stdout, err)
	}
	if fd010Exists(filepath.Join(evidence, "ran")) {
		t.Fatal("the harness ran despite a malformed deny.toml")
	}
}

// --- 5: timeout, no orphan ------------------------------------------------

func TestFD010E2E_TimeoutKillsProcessGroup(t *testing.T) {
	home := t.TempDir()
	evidence := t.TempDir()
	fd010CommandProfile(t, home, fd010Harness(t, "harness"))
	env := fd010Env(t, home, "FAKE_OUT="+evidence, "FAKE_FIXTURE="+fd010Fixture010(t), "FAKE_MODE=sleep")
	project := fd010Project(t, env)

	start := time.Now()
	r := fd010Run(t, env, project, 60*time.Second, "skill", "arch-init", "--timeout", "1s")
	if r.code != 124 {
		t.Fatalf("exit %d, want 124\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	if d := time.Since(start); d > 40*time.Second {
		t.Errorf("timeout run took %s", d)
	}

	pids := map[string]int{}
	deadline := time.Now().Add(10 * time.Second)
	for _, name := range []string{"harness.pid", "child.pid"} {
		for {
			b, err := os.ReadFile(filepath.Join(evidence, name))
			if err == nil && len(bytes.TrimSpace(b)) > 0 {
				pid, perr := strconv.Atoi(strings.TrimSpace(string(b)))
				if perr != nil {
					t.Fatalf("%s: %v", name, perr)
				}
				pids[name] = pid
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("harness never wrote %s", name)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	for name, pid := range pids {
		deadline := time.Now().Add(10 * time.Second)
		for fd010PIDAlive(pid) {
			if time.Now().After(deadline) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Errorf("orphan process from %s (pid %d) is still alive", name, pid)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(home, "tmp", "forgia-planning-*")); len(left) != 0 {
		t.Errorf("planning temp dirs left behind: %v", left)
	}
}

// --- 6: non-planning commands never run the harness -----------------------

func TestFD010E2E_OtherCommandsNeverRunHarness(t *testing.T) {
	home := t.TempDir()
	evidence := t.TempDir()
	fd010CommandProfile(t, home, fd010Harness(t, "harness"))
	env := fd010Env(t, home, "FAKE_OUT="+evidence, "FAKE_FIXTURE="+fd010Fixture010(t), "FAKE_MODE=record")
	project := fd010Project(t, env)

	for _, args := range [][]string{
		{"validate", ".forgia/sdd/_templates/sdd-template.md"},
		{"status"},
		{"doctor"},
		{"skills"},
		{"skill", "show", "arch-init"},
	} {
		fd010Run(t, env, project, time.Minute, args...)
		if fd010Exists(filepath.Join(evidence, "ran")) {
			t.Fatalf("%v launched the harness", args)
		}
	}
	// Control: the planning entry point does launch it in the same setup.
	if r := fd010Run(t, env, project, 90*time.Second, "skill", "arch-init", "--timeout", "30s"); r.code != 0 {
		t.Fatalf("control run exit %d: %s", r.code, r.stderr)
	}
	if !fd010Exists(filepath.Join(evidence, "ran")) {
		t.Fatal("control run did not launch the harness; the sentinel is not trustworthy")
	}
}

func TestFD010E2E_DoctorHasNoAPIKeyCheck(t *testing.T) {
	home := t.TempDir()
	base := fd010Env(t, home)
	project := fd010Project(t, base)
	without := fd010Run(t, base, project, time.Minute, "doctor")
	with := fd010Run(t, fd010Env(t, home, "ANTHROPIC_API_KEY=sk-test", "OPENAI_API_KEY=sk-test"), project, time.Minute, "doctor")
	for name, r := range map[string]fd010Result{"without keys": without, "with keys": with} {
		out := strings.ToLower(r.stdout + r.stderr)
		if strings.Contains(out, "api key") || strings.Contains(out, "api_key") {
			t.Errorf("doctor (%s) mentions an API key:\n%s", name, out)
		}
	}
	if without.code != with.code {
		t.Errorf("doctor exit depends on the keys: %d vs %d", without.code, with.code)
	}
	if without.stdout != with.stdout {
		t.Errorf("doctor output depends on the keys:\n--- without\n%s\n--- with\n%s", without.stdout, with.stdout)
	}
}

// --- 7: ordinary mcp serve regression guard -------------------------------

func TestFD010E2E_MCPServeOrdinaryMode(t *testing.T) {
	home := t.TempDir()
	env := fd010Env(t, home)
	project := fd010Project(t, env)
	c := startAuthoring(t, env, project)

	init := c.rpc("initialize", map[string]any{
		"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "0"},
	})
	if init["error"] != nil || asMap(init["result"]) == nil {
		t.Fatalf("initialize failed: %v", init)
	}
	c.notify("notifications/initialized")

	// Numeric ID (assigned by the helper) and a string ID.
	num := c.rpc("tools/call", map[string]any{"name": "forgia_vault_fd_list", "arguments": map[string]any{}})
	if num["error"] != nil || num["id"] != float64(c.nextID) {
		t.Fatalf("numeric-ID call failed: %v", num)
	}
	if res := asMap(num["result"]); res == nil || res["isError"] == true {
		t.Fatalf("numeric-ID call returned an error result: %v", num)
	}
	if err := c.stdin.Encode(map[string]any{"jsonrpc": "2.0", "id": "req-abc", "method": "tools/call",
		"params": map[string]any{"name": "forgia_vault_fd_list", "arguments": map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	str := c.readFrame()
	if str["error"] != nil || str["id"] != "req-abc" {
		t.Fatalf("string-ID call failed: %v", str)
	}
	if res := asMap(str["result"]); res == nil || res["isError"] == true {
		t.Fatalf("string-ID call returned an error result: %v", str)
	}
}
