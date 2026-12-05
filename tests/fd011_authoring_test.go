package e2e

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sentinelEnv builds an isolated environment whose PATH only contains
// sentinel executables for every tool the authoring path must never invoke.
// Any call is recorded in the returned marker file.
func sentinelEnv(t *testing.T) (env []string, marker string) {
	t.Helper()
	bin := t.TempDir()
	marker = filepath.Join(t.TempDir(), "sentinel-calls")
	for _, name := range []string{"git", "bd", "dolt", "codebase-memory-mcp", "sh", "bash", "claude", "npm", "go", "pip", "brew"} {
		script := fmt.Sprintf("#!/bin/sh\necho %s >> '%s'\nexit 97\n", name, marker)
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return []string{"PATH=" + bin, "HOME=" + t.TempDir()}, marker
}

type fd011Client struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  *json.Encoder
	closeW func()
	lines  chan string
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	nextID int
	closed bool
}

func startAuthoring(t *testing.T, env []string, cwd string, args ...string) *fd011Client {
	t.Helper()
	cmd := exec.Command(binaryPath, append([]string{"mcp", "serve"}, args...)...)
	cmd.Dir = cwd
	cmd.Env = env
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c := &fd011Client{t: t, cmd: cmd, stdin: json.NewEncoder(stdinPipe), closeW: func() { _ = stdinPipe.Close() },
		lines: make(chan string, 64), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	cmd.Stderr = c.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		sc := bufio.NewScanner(stdoutPipe)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
		close(c.lines)
	}()
	t.Cleanup(func() { c.close() })
	return c
}

func (c *fd011Client) close() {
	if c.closed {
		return
	}
	c.closed = true
	c.closeW()
	done := make(chan error, 1)
	go func() { done <- c.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			c.t.Errorf("server exited with %v; stderr: %s", err, c.stderr.String())
		}
	case <-time.After(10 * time.Second):
		_ = c.cmd.Process.Kill()
		<-done
		c.t.Error("server did not exit after stdin close")
	}
}

func (c *fd011Client) rpcSend(method string, params any) {
	c.t.Helper()
	c.nextID++
	req := map[string]any{"jsonrpc": "2.0", "id": c.nextID, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.stdin.Encode(req); err != nil {
		c.t.Fatalf("send: %v", err)
	}
}

func (c *fd011Client) readFrame() map[string]any {
	c.t.Helper()
	select {
	case line, ok := <-c.lines:
		if !ok {
			c.t.Fatalf("server closed stdout; stderr: %s", c.stderr.String())
		}
		c.stdout.WriteString(line + "\n")
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			c.t.Fatalf("stdout line is not a protocol frame: %q", line)
		}
		return m
	case <-time.After(10 * time.Second):
		c.t.Fatal("timeout waiting for response")
	}
	return nil
}

func (c *fd011Client) rpc(method string, params any) map[string]any {
	c.t.Helper()
	c.rpcSend(method, params)
	return c.readFrame()
}

// tool calls a tool and returns the decoded application JSON and isError.
func (c *fd011Client) tool(name string, args map[string]any) (map[string]any, bool) {
	c.t.Helper()
	c.rpcSend("tools/call", map[string]any{"name": name, "arguments": args})
	return c.readTool(name, c.nextID)
}

// readTool reads the response of a previously sent tools/call.
func (c *fd011Client) readTool(name string, id int) (map[string]any, bool) {
	c.t.Helper()
	resp := c.readFrame()
	if resp["id"] != float64(id) {
		c.t.Fatalf("%s: response id %v, want %d", name, resp["id"], id)
	}
	if resp["error"] != nil {
		c.t.Fatalf("%s: protocol error %v", name, resp["error"])
	}
	res := resp["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	var data map[string]any
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		c.t.Fatalf("%s: non-JSON content %q", name, text)
	}
	isErr, _ := res["isError"].(bool)
	return data, isErr
}

func (c *fd011Client) mustTool(name string, args map[string]any) map[string]any {
	c.t.Helper()
	d, isErr := c.tool(name, args)
	if isErr {
		c.t.Fatalf("%s failed: %v", name, d)
	}
	return d
}

func (c *fd011Client) errCode(name string, args map[string]any) string {
	c.t.Helper()
	d, isErr := c.tool(name, args)
	if !isErr {
		c.t.Fatalf("%s unexpectedly succeeded: %v", name, d)
	}
	return d["error"].(map[string]any)["code"].(string)
}

func fileHash(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func assertNoSentinelCalls(t *testing.T, marker string) {
	t.Helper()
	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("sentinel executables were invoked: %s", b)
	}
}

const fd011FDBody = "# Feature\n\n```mermaid\nflowchart LR\n  A-->B\n```\n\nÜnïcödé 日本語 🚀   \n\ntrailing whitespace   \n"

const fd011SDDBody = "# SDD\n\n## Scope\ns\n## Interfaces\ni\n## Constraints\nc\n## Test Requirements\nt\n## Acceptance Criteria\na\n## Context\n\n- `README.md`\n\n## Constitution Check\nx\n## Work Log\n\n### Agent\n- Executor: none\n"

func TestFD011NativeAuthoringRoundTripAndResume(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	cwd := t.TempDir() // process cwd differs from the bound root
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	c1 := startAuthoring(t, env, cwd, "--project-root", project, "--authoring")
	init := c1.rpc("initialize", nil)
	if init["error"] != nil {
		t.Fatalf("initialize: %v", init)
	}
	tools := c1.rpc("tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	var names []string
	for _, x := range tools {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	for _, want := range []string{"forgia_vault_init", "forgia_vault_authoring_context", "forgia_vault_fd_create", "forgia_vault_sdd_update", "forgia_vault_validate"} {
		if !strings.Contains(strings.Join(names, " "), want) {
			t.Errorf("catalog lacks %s: %v", want, names)
		}
	}
	for _, n := range names {
		if strings.Contains(n, "status") || strings.Contains(n, "arch_init") || strings.Contains(n, "code_") {
			t.Errorf("unexpected tool %s in authoring catalog", n)
		}
	}

	if code := c1.errCode("forgia_vault_fd_list", map[string]any{}); code != "vault_not_initialized" {
		t.Fatalf("pre-init code %s", code)
	}
	ini := c1.mustTool("forgia_vault_init", map[string]any{"project_name": "Demo", "document_language": "en"})
	if ini["created"] != true || ini["ready"] != true || ini["path"] != ".forgia" {
		t.Fatalf("init: %v", ini)
	}
	ctx := c1.mustTool("forgia_vault_authoring_context", map[string]any{"kind": "sdd"})
	if ctx["project_name"] != "Demo" || ctx["document_language"] != "en" || len(ctx["documents"].([]any)) < 5 {
		t.Fatalf("context: %v", ctx)
	}

	fd := c1.mustTool("forgia_vault_fd_create", map[string]any{"id": "FD-900", "title": "Round trip", "body": fd011FDBody, "author": "fixture"})
	fdPath := filepath.Join(project, fd["path"].(string))
	if fd["body"] != fd011FDBody || fd["revision"] != fileHash(t, fdPath) {
		t.Fatalf("fd create: %v", fd)
	}
	// Simulated review: fixture data only, not evidence of a real approval.
	c1.mustTool("forgia_vault_fd_update", map[string]any{"id": "FD-900", "expected_revision": fd["revision"],
		"status": "approved", "reviewed": true, "reviewer": "simulated-reviewer (test fixture)"})
	sdd := c1.mustTool("forgia_vault_sdd_create", map[string]any{"fd": "FD-900", "title": "Complete", "body": fd011SDDBody})
	sddPath := filepath.Join(project, sdd["path"].(string))
	if sdd["id"] != "SDD-001" || sdd["body"] != fd011SDDBody || sdd["revision"] != fileHash(t, sddPath) {
		t.Fatalf("sdd create: %v", sdd)
	}
	val := c1.mustTool("forgia_vault_validate", map[string]any{"path": sdd["path"]})
	if val["files"].([]any)[0].(map[string]any)["valid"] != true {
		t.Fatalf("validate: %v", val)
	}
	staleRevision := sdd["revision"].(string)
	c1.close()

	// A second client resumes by native IDs at the same root.
	c2 := startAuthoring(t, env, cwd, "--project-root", project, "--authoring")
	got := c2.mustTool("forgia_vault_sdd_get", map[string]any{"fd": "FD-900", "id": "SDD-001"})
	if got["body"] != fd011SDDBody || got["revision"] != staleRevision {
		t.Fatalf("resume get: %v", got)
	}
	newBody := strings.Replace(fd011SDDBody, "Executor: none", "Executor: second client", 1)
	upd := c2.mustTool("forgia_vault_sdd_update", map[string]any{"fd": "FD-900", "id": "SDD-001", "expected_revision": staleRevision, "body": newBody})
	if upd["revision"] != fileHash(t, sddPath) || upd["body"] != newBody {
		t.Fatalf("update: %v", upd)
	}
	// The older revision now fails without changing a byte.
	before := fileHash(t, sddPath)
	if code := c2.errCode("forgia_vault_sdd_update", map[string]any{"fd": "FD-900", "id": "SDD-001", "expected_revision": staleRevision, "body": "# stale\n"}); code != "conflict" {
		t.Fatalf("stale code %s", code)
	}
	if fileHash(t, sddPath) != before {
		t.Fatal("stale update changed the file")
	}
	fl := c2.mustTool("forgia_vault_fd_list", map[string]any{})
	if fl["count"] != float64(1) {
		t.Fatalf("fd list: %v", fl)
	}
	c2.close()

	// Vault contract: private directory, one fixed lock, nothing else owned outside it.
	fi, err := os.Lstat(filepath.Join(project, ".forgia"))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("vault mode: %v %v", fi, err)
	}
	entries, _ := os.ReadDir(project)
	for _, e := range entries {
		if e.Name() != ".forgia" && e.Name() != "README.md" {
			t.Errorf("artifact outside vault: %s", e.Name())
		}
	}
	if _, err := os.Lstat(filepath.Join(project, ".forgia/.authoring.lock")); err != nil {
		t.Errorf("lock missing after writes: %v", err)
	}
	if entries, _ := os.ReadDir(cwd); len(entries) != 0 {
		t.Errorf("process cwd was written: %v", entries)
	}
	assertNoSentinelCalls(t, marker)
	for _, c := range []*fd011Client{c1, c2} {
		if strings.Contains(c.stdout.String(), "level=") || strings.Contains(c.stdout.String(), "INFO") {
			t.Error("stdout must carry protocol frames only")
		}
	}
}

func TestFD011FlagCombinations(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	for name, args := range map[string][]string{
		"authoring only": {"--authoring"},
		"root only":      {"--project-root", project},
		"empty root":     {"--project-root", "", "--authoring"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(binaryPath, append([]string{"mcp", "serve"}, args...)...)
			cmd.Dir = t.TempDir()
			cmd.Env = env
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			cmd.Stdin = strings.NewReader("")
			if err := cmd.Run(); err == nil {
				t.Fatal("lone/empty flag must fail")
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must stay empty: %q", stdout.String())
			}
		})
	}
	if entries, _ := os.ReadDir(project); len(entries) != 0 {
		t.Fatalf("failed startup wrote files: %v", entries)
	}
	// Neither flag keeps ordinary current-directory mode.
	ordinary := t.TempDir()
	setupMinimalVault(t, ordinary)
	c := startAuthoring(t, env, ordinary)
	tl := c.rpc("tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	if !strings.Contains(fmt.Sprint(tl), "forgia_vault_status") {
		t.Fatalf("ordinary catalog lacks status: %v", tl)
	}
	// Both flags enable authoring: status is absent.
	c2 := startAuthoring(t, env, t.TempDir(), "--project-root", t.TempDir(), "--authoring")
	if strings.Contains(fmt.Sprint(c2.rpc("tools/list", nil)), "forgia_vault_status") {
		t.Fatal("authoring catalog exposes status")
	}
	assertNoSentinelCalls(t, marker)
}

func TestFD011InitNeverRepairsExistingVault(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	forgia := filepath.Join(project, ".forgia")
	if err := os.MkdirAll(filepath.Join(forgia, "guardrails"), 0o755); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(forgia, "guardrails/deny.toml")
	_ = os.WriteFile(policy, []byte("[read]\npatterns = [\"**/.env\"]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(forgia, "constitution.md"), []byte("# legacy\n"), 0o644)
	hash := fileHash(t, policy)
	c := startAuthoring(t, env, t.TempDir(), "--project-root", project, "--authoring")
	r := c.mustTool("forgia_vault_init", map[string]any{"project_name": "Demo", "document_language": "en"})
	if r["created"] != false || !strings.Contains(fmt.Sprint(r["warnings"]), "project_name") {
		t.Fatalf("legacy init: %v", r)
	}
	if fileHash(t, policy) != hash {
		t.Fatal("policy changed")
	}
	if _, err := os.Stat(filepath.Join(forgia, "fd")); err == nil {
		t.Fatal("init filled missing scaffold into an existing vault")
	}
	assertNoSentinelCalls(t, marker)
}

// Startup failures must be diagnosable: the contextual cause is written once
// to stderr, stdout stays empty, the process terminates promptly and no
// provider (sentinel) is started, in both modes and for every policy defect.
func TestFD011StartupDiagnostics(t *testing.T) {
	policies := map[string]func(t *testing.T, path string){
		"missing":   func(t *testing.T, path string) {},
		"malformed": func(t *testing.T, path string) { writeFile(t, path, "[read\n") },
		"nonregular": func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	wantCause := map[string]string{"missing": "deny policy cannot be read", "malformed": "deny policy is malformed", "nonregular": "not a regular file"}
	for _, mode := range []string{"authoring", "ordinary"} {
		for name, setup := range policies {
			t.Run(mode+"/"+name, func(t *testing.T) {
				env, marker := sentinelEnv(t)
				project := t.TempDir()
				forgia := filepath.Join(project, ".forgia")
				if err := os.MkdirAll(filepath.Join(forgia, "guardrails"), 0o755); err != nil {
					t.Fatal(err)
				}
				sentinel := filepath.Join(t.TempDir(), "provider")
				writeFile(t, sentinel, "#!/bin/sh\necho provider >> '"+marker+"'\n")
				if err := os.Chmod(sentinel, 0o755); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(forgia, "config.toml"), "[mcp.providers.s]\ncommand = \""+sentinel+"\"\nnamespace = \"s\"\n")
				setup(t, filepath.Join(forgia, "guardrails/deny.toml"))
				args := []string{"mcp", "serve"}
				cwd := t.TempDir()
				if mode == "authoring" {
					args = append(args, "--project-root", project, "--authoring")
				} else {
					cwd = project
				}
				stdout, stderr := runBounded(t, env, cwd, args)
				if stdout != "" {
					t.Errorf("stdout must stay protocol-only/empty, got %q", stdout)
				}
				if strings.Count(stderr, "forgia:") != 1 {
					t.Errorf("cause must be reported exactly once, stderr=%q", stderr)
				}
				for _, want := range []string{"policy", wantCause[name]} {
					if !strings.Contains(stderr, want) {
						t.Errorf("stderr lacks %q: %q", want, stderr)
					}
				}
				assertNoSentinelCalls(t, marker)
			})
		}
	}
}

func TestFD011PairedFlagMisuseIsDiagnosable(t *testing.T) {
	env, marker := sentinelEnv(t)
	project := t.TempDir()
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"authoring only": {[]string{"--authoring"}, "--authoring requires an explicit --project-root"},
		"root only":      {[]string{"--project-root", project}, "--project-root requires --authoring"},
		"empty root":     {[]string{"--project-root", "", "--authoring"}, "--project-root must not be empty"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr := runBounded(t, env, t.TempDir(), append([]string{"mcp", "serve"}, tc.args...))
			if stdout != "" || strings.Count(stderr, "forgia:") != 1 || !strings.Contains(stderr, tc.want) {
				t.Errorf("stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
	if entries, _ := os.ReadDir(project); len(entries) != 0 {
		t.Fatalf("misuse wrote files: %v", entries)
	}
	assertNoSentinelCalls(t, marker)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runBounded runs the binary with stdin closed and requires a prompt non-zero exit.
func runBounded(t *testing.T, env []string, cwd string, args []string) (stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(binaryPath, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = cwd, env, strings.NewReader("")
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected a non-zero exit")
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("process did not terminate within 5s")
	}
	return so.String(), se.String()
}
