//go:build unix

package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const okJSON = `{"type":"result","is_error":false,"result":"all done","session_id":"sess-1","model":"claude-reported"}`

// fake is a shell-script harness that records argv, stdin, env, cwd and the
// MCP config it was given, then runs a test-specific body.
type fake struct {
	t    *testing.T
	dir  string // record directory
	path string // absolute path of the executable
}

func newFake(t *testing.T, name, body string) fake {
	t.Helper()
	dir := t.TempDir()
	bin := t.TempDir()
	script := `#!/bin/sh
d='` + dir + `'
: > "$d/argv"
for a in "$@"; do printf '[%s]\n' "$a" >> "$d/argv"; done
cat > "$d/stdin"
pwd -P > "$d/cwd"
env > "$d/env"
: > "$d/ran"
prev=""; cfg=""
for a in "$@"; do
  if [ "$prev" = "--mcp-config" ] || [ "$prev" = "--mcp" ]; then cfg="$a"; fi
  prev="$a"
done
if [ -n "$cfg" ]; then
  cp "$cfg" "$d/mcp.copy"
  ls -ld "$(dirname "$cfg")" | cut -c1-10 > "$d/dirmode"
  ls -l "$cfg" | cut -c1-10 > "$d/filemode"
  printf '%s' "$cfg" > "$d/cfgpath"
fi
` + body + "\n"
	path := filepath.Join(bin, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fake{t: t, dir: dir, path: path}
}

func (f fake) read(name string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		f.t.Fatalf("fake did not record %s: %v", name, err)
	}
	return string(b)
}

func (f fake) ran() bool {
	_, err := os.Stat(filepath.Join(f.dir, "ran"))
	return err == nil
}

func claudeProfile(f fake) Profile {
	return Profile{Name: "arch", Adapter: AdapterClaude, Command: f.path, Model: "opus"}
}

func (p *project) request(f fake, prof Profile) Request {
	return Request{
		Method: "fd-new", Prompt: "METHOD-TEXT", ProjectRoot: p.root, Profile: prof,
		Timeout: 20 * time.Second, ToolNames: []string{"forgia_vault_fd_get", "forgia_vault_fd_list"},
		ForgiaPath: "/opt/forgia bin/forgia",
		Stdout:     &bytes.Buffer{}, Stderr: &bytes.Buffer{},
	}
}

func lines(s string) []string { return strings.Split(strings.TrimRight(s, "\n"), "\n") }

func TestClaudeAdapterContract(t *testing.T) {
	p := newProject(t)
	f := newFake(t, "claude", "cat <<'EOF'\n"+okJSON+"\nEOF")
	req := p.request(f, claudeProfile(f))
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeCompleted || res.ExitCode != 0 || res.Message != "all done" ||
		res.SessionID != "sess-1" || res.ReportedModel != "claude-reported" || res.RequestedModel != "opus" ||
		res.ProcessEnv != EnvStripped || res.Adapter != "claude" || res.Profile != "arch" {
		t.Fatalf("result = %+v", res)
	}

	cfgPath := f.read("cfgpath")
	wantArgv := []string{
		"[--print]", "[--input-format]", "[text]", "[--output-format]", "[json]",
		"[--model]", "[opus]", "[--setting-sources]", "[user]",
		"[--permission-mode]", "[manual]", "[--permission-prompts]", "[none]",
		"[--tools]", "[]", "[--strict-mcp-config]", "[--mcp-config]", "[" + cfgPath + "]",
		"[--allowedTools]", "[mcp__forgia__forgia_vault_fd_get]", "[mcp__forgia__forgia_vault_fd_list]",
		"[--disable-slash-commands]", "[--no-session-persistence]",
	}
	if got := lines(f.read("argv")); strings.Join(got, "\n") != strings.Join(wantArgv, "\n") {
		t.Errorf("argv =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantArgv, "\n"))
	}
	stdin := f.read("stdin")
	if !strings.Contains(stdin, "CONSTITUTION-BODY") || !strings.HasSuffix(stdin, "\n\n---\n\nMETHOD-TEXT") {
		t.Errorf("stdin = %q", stdin)
	}
	canon, _ := filepath.EvalSymlinks(p.root)
	if got := strings.TrimSpace(f.read("cwd")); got != canon {
		t.Errorf("cwd = %q, want %q", got, canon)
	}
	wantCfg := `{"mcpServers":{"forgia":{"command":"/opt/forgia bin/forgia","args":["mcp","serve","--project-root","` + canon + `","--authoring"]}}}`
	if got := f.read("mcp.copy"); got != wantCfg {
		t.Errorf("mcp config = %s\nwant %s", got, wantCfg)
	}
	if got := strings.TrimSpace(f.read("dirmode")); got != "drwx------" {
		t.Errorf("temp dir mode = %q", got)
	}
	if got := strings.TrimSpace(f.read("filemode")); got != "-rw-------" {
		t.Errorf("mcp.json mode = %q", got)
	}
	if _, err := os.Stat(filepath.Dir(cfgPath)); !os.IsNotExist(err) {
		t.Errorf("temp dir still exists: %v", err)
	}
	if out := req.Stdout.(*bytes.Buffer).String(); out != "" {
		t.Errorf("claude adapter wrote to stdout: %q", out)
	}
}

func TestProviderEnvPolicy(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	t.Setenv("ANTHROPIC_BASE_URL", "http://x")
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1")
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "1")
	t.Setenv("CLAUDE_CODE_USE_FOUNDRY", "1")
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "tok")
	t.Setenv("FORGIA_TEST_KEEP", "kept")
	for _, inherit := range []bool{false, true} {
		p := newProject(t)
		f := newFake(t, "claude", "echo '"+okJSON+"'")
		prof := claudeProfile(f)
		prof.InheritProviderEnv = inherit
		res, err := Run(context.Background(), p.request(f, prof))
		if err != nil {
			t.Fatal(err)
		}
		env := f.read("env")
		for _, k := range []string{"ANTHROPIC_API_KEY=", "ANTHROPIC_BASE_URL=", "CLAUDE_CODE_USE_BEDROCK=", "CLAUDE_CODE_USE_VERTEX=", "CLAUDE_CODE_USE_FOUNDRY=", "AWS_BEARER_TOKEN_BEDROCK="} {
			if got := strings.Contains(env, k); got != inherit {
				t.Errorf("inherit=%v: %s present=%v", inherit, k, got)
			}
		}
		if !strings.Contains(env, "FORGIA_TEST_KEEP=kept") {
			t.Error("unrelated variable must be inherited")
		}
		want := EnvStripped
		if inherit {
			want = EnvInherited
		}
		if res.ProcessEnv != want {
			t.Errorf("ProcessEnv = %q, want %q", res.ProcessEnv, want)
		}
	}
}

func TestClaudeOutcomeFromOutput(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"missing json", "true", "no terminal JSON"},
		{"malformed json", "echo '{oops'", "malformed harness JSON"},
		{"is_error", `echo '{"type":"result","is_error":true,"result":"limit hit"}'`, "limit hit"},
		{"non-zero exit with good json", "echo '" + okJSON + "'; exit 3", "status 3"},
		{"non-zero exit no json", "exit 2", "status 2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newProject(t)
			f := newFake(t, "claude", tc.body)
			res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != OutcomeFailed || res.ExitCode != 1 || !strings.Contains(res.Message, tc.want) {
				t.Errorf("res = %+v, want failed containing %q", res, tc.want)
			}
		})
	}
}

func TestPreLaunchFailuresNeverLaunch(t *testing.T) {
	big := strings.Repeat("a", MaxFileBytes+1)
	tests := []struct {
		name  string
		setup func(p *project)
		want  string
	}{
		{"policy missing", func(p *project) { os.Remove(filepath.Join(p.root, ".forgia/guardrails/deny.toml")) }, "policy"},
		{"policy malformed", func(p *project) { p.write(".forgia/guardrails/deny.toml", "[[[ bad") }, "policy"},
		{"constitution missing", func(p *project) { os.Remove(filepath.Join(p.root, ".forgia/constitution.md")) }, "constitution"},
		{"constitution denied", func(p *project) {
			p.write(".forgia/guardrails/deny.toml", "[read]\npatterns = [\"**/constitution.md\"]\n")
		}, "constitution"},
		{"constitution oversize", func(p *project) { p.write(".forgia/constitution.md", big) }, "limit"},
		{"no vault", func(p *project) { os.RemoveAll(filepath.Join(p.root, ".forgia")) }, "policy"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newProject(t)
			tc.setup(p)
			f := newFake(t, "claude", "echo '"+okJSON+"'")
			res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
			if res.Outcome != OutcomeFailed || res.ExitCode != 1 {
				t.Errorf("res = %+v", res)
			}
			if f.ran() {
				t.Error("harness was launched despite a pre-launch failure")
			}
		})
	}
}

func TestRequestValidationNeverLaunches(t *testing.T) {
	p := newProject(t)
	f := newFake(t, "claude", "true")
	mut := map[string]func(*Request){
		"unsupported method":  func(r *Request) { r.Method = "sdd-assign" },
		"relative root":       func(r *Request) { r.ProjectRoot = "rel" },
		"relative forgia":     func(r *Request) { r.ForgiaPath = "forgia" },
		"no timeout":          func(r *Request) { r.Timeout = 0 },
		"relative command":    func(r *Request) { r.Profile.Command = "claude" },
		"bad model":           func(r *Request) { r.Profile.Model = "--bad" },
		"no tools":            func(r *Request) { r.ToolNames = nil },
		"unsupported adapter": func(r *Request) { r.Profile.Adapter = "other" },
	}
	for name, m := range mut {
		req := p.request(f, claudeProfile(f))
		m(&req)
		if _, err := Run(context.Background(), req); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if f.ran() {
		t.Error("harness launched")
	}
}

func TestDeniedCanaryNeverOnStdin(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/dev-guide/lang/denied-x.md", "CANARY-DENIED")
	p.write("docs/ARCH.md", "CANARY-DOCS")
	p.write(".forgia/dev-guide/lang/ok.md", "VISIBLE-GUIDE")
	f := newFake(t, "claude", "echo '"+okJSON+"'")
	req := p.request(f, claudeProfile(f))
	req.Method = "arch-init"
	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	stdin := f.read("stdin")
	if strings.Contains(stdin, "CANARY") || !strings.Contains(stdin, "VISIBLE-GUIDE") {
		t.Errorf("stdin leak or missing context: %q", stdin)
	}
}

func TestOptionalOversizeWarnsAndRuns(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/dev-guide/lang/big.md", strings.Repeat("z", MaxFileBytes+10))
	f := newFake(t, "claude", "echo '"+okJSON+"'")
	res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
	if err != nil || res.Outcome != OutcomeCompleted {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(res.Warnings) != 2 || !strings.Contains(res.Warnings[0], "big.md") || res.Warnings[1] != WarnNoVaultChanges {
		t.Errorf("warnings = %v", res.Warnings)
	}
	if strings.Contains(f.read("stdin"), "zzzz") {
		t.Error("oversize input leaked into stdin")
	}
}

func TestCommandAdapter(t *testing.T) {
	p := newProject(t)
	f := newFake(t, "myharness", `echo HARNESS-STDOUT; echo HARNESS-STDERR >&2; exit ${FAKE_EXIT:-0}`)
	prof := Profile{Name: "custom", Adapter: AdapterCommand, Command: f.path, Model: "m1",
		Args: []string{"--model", "{model}", "--mcp", "{mcp_config}", "--root={project_root}"}}

	req := p.request(f, prof)
	res, err := Run(context.Background(), req)
	if err != nil || res.Outcome != OutcomeCompleted || res.ExitCode != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	cfg := f.read("cfgpath")
	canon, _ := filepath.EvalSymlinks(p.root)
	want := "[--model]\n[m1]\n[--mcp]\n[" + cfg + "]\n[--root=" + canon + "]"
	if got := strings.TrimRight(f.read("argv"), "\n"); got != want {
		t.Errorf("argv = %q, want %q", got, want)
	}
	if !strings.HasSuffix(f.read("stdin"), "METHOD-TEXT") {
		t.Error("prompt not on stdin")
	}
	if out := req.Stdout.(*bytes.Buffer).String(); out != "HARNESS-STDOUT\n" {
		t.Errorf("stdout passthrough = %q", out)
	}
	if errOut := req.Stderr.(*bytes.Buffer).String(); errOut != "HARNESS-STDERR\n" {
		t.Errorf("stderr passthrough = %q", errOut)
	}

	// --json: harness stdout goes to stderr, stdout stays empty.
	req = p.request(f, prof)
	req.JSON = true
	res, err = Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if req.Stdout.(*bytes.Buffer).Len() != 0 {
		t.Errorf("stdout not empty under --json: %q", req.Stdout)
	}
	if !strings.Contains(req.Stderr.(*bytes.Buffer).String(), "HARNESS-STDOUT") {
		t.Error("harness stdout was lost under --json")
	}
	raw, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&obj); err != nil || dec.More() {
		t.Fatalf("not exactly one JSON object: %v\n%s", err, raw)
	}
	for _, k := range []string{"outcome", "method", "profile", "adapter", "requested_model", "process_env", "message", "vault_changes", "warnings"} {
		if _, ok := obj[k]; !ok {
			t.Errorf("missing key %s in %s", k, raw)
		}
	}
	for _, k := range []string{"reported_model", "session_id"} {
		if _, ok := obj[k]; ok {
			t.Errorf("optional key %s must be omitted when empty", k)
		}
	}

	// Exit status decides the outcome.
	f2 := newFake(t, "myharness", "exit 5")
	prof.Command = f2.path
	res, err = Run(context.Background(), p.request(f2, prof))
	if err != nil || res.Outcome != OutcomeFailed || res.ExitCode != 1 {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

func TestClaudeJSONModeKeepsStdoutEmpty(t *testing.T) {
	p := newProject(t)
	f := newFake(t, "claude", "echo '"+okJSON+"'")
	req := p.request(f, claudeProfile(f))
	req.JSON = true
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if req.Stdout.(*bytes.Buffer).Len() != 0 {
		t.Errorf("stdout = %q", req.Stdout)
	}
	raw, _ := res.JSON()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj["reported_model"] != "claude-reported" || obj["session_id"] != "sess-1" {
		t.Errorf("json = %s err=%v", raw, err)
	}
}

func processGone(pid int) bool {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// Fakes publish their pid atomically: write a temp name, then rename it, so
// the pid file never exists empty or partial.
const (
	writeChildPid = `echo $! > "$d/childpid.tmp" && mv "$d/childpid.tmp" "$d/childpid"`
	writeSelfPid  = `echo $$ > "$d/childpid.tmp" && mv "$d/childpid.tmp" "$d/childpid"`
)

// readPid returns the recorded pid once a complete, parseable value exists.
func readPid(f fake) (int, bool) {
	b, err := os.ReadFile(filepath.Join(f.dir, "childpid"))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// waitPid polls until the fake has published a complete pid or the deadline
// passes.
func waitPid(f fake, d time.Duration) (int, bool) {
	deadline := time.Now().Add(d)
	for {
		if pid, ok := readPid(f); ok {
			return pid, true
		}
		if time.Now().After(deadline) {
			return 0, false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// pidOf reads the pid after Run returned; the fake must have published it.
func pidOf(t *testing.T, f fake) int {
	t.Helper()
	pid, ok := waitPid(f, 5*time.Second)
	if !ok {
		t.Fatal("fake did not publish a complete childpid")
	}
	return pid
}

// signalWhenReady waits (up to 30s) for a complete pid, then calls fire. If
// the fake never publishes one it still calls fire so Run cannot hang, and
// reports the problem on the returned channel.
func signalWhenReady(f fake, fire func()) <-chan bool {
	done := make(chan bool, 1)
	go func() {
		_, ok := waitPid(f, 30*time.Second)
		fire()
		done <- ok
	}()
	return done
}

// runTimeoutScenario runs a fake that must be killed by the 3s timeout. Under
// heavy load the fake may not have started (published its pid) before the
// timeout fires; that attempt proves nothing, so it is retried with a fresh
// fake. Only attempts where the fake demonstrably started are asserted on.
func runTimeoutScenario(t *testing.T, body string, check func(t *testing.T, f fake, res Result, elapsed time.Duration)) {
	t.Helper()
	const attempts = 6
	for i := 0; i < attempts; i++ {
		p := newProject(t)
		f := newFake(t, "claude", body)
		req := p.request(f, claudeProfile(f))
		req.Timeout = 3 * time.Second
		start := time.Now()
		res, err := Run(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(start)
		if res.Outcome != OutcomeTimedOut || res.ExitCode != 124 {
			t.Fatalf("res = %+v", res)
		}
		if _, ok := readPid(f); !ok {
			t.Logf("attempt %d: fake did not start before the timeout; retrying", i+1)
			continue
		}
		check(t, f, res, elapsed)
		return
	}
	t.Fatalf("fake did not start before the timeout in %d attempts", attempts)
}

func TestTimeoutKillsGroupAndRemovesTemp(t *testing.T) {
	runTimeoutScenario(t, "sleep 300 &\n"+writeChildPid+"\nwait",
		func(t *testing.T, f fake, _ Result, elapsed time.Duration) {
			if elapsed > 10*time.Second {
				t.Error("timeout took too long")
			}
			if !processGone(pidOf(t, f)) {
				t.Error("grandchild survived the timeout")
			}
			if _, err := os.Stat(filepath.Dir(f.read("cfgpath"))); !os.IsNotExist(err) {
				t.Errorf("temp dir remains: %v", err)
			}
		})
}

func TestTimeoutEscalatesToSIGKILL(t *testing.T) {
	old := graceDuration
	graceDuration = 300 * time.Millisecond
	t.Cleanup(func() { graceDuration = old })

	runTimeoutScenario(t, "trap '' TERM\n"+writeSelfPid+"\nwhile :; do sleep 0.05; done",
		func(t *testing.T, f fake, _ Result, elapsed time.Duration) {
			if elapsed > 10*time.Second {
				t.Error("timeout took too long")
			}
			if !processGone(pidOf(t, f)) {
				t.Error("TERM-ignoring harness survived")
			}
		})
}

func TestSignalsMapToExitCodes(t *testing.T) {
	for _, tc := range []struct {
		sig  os.Signal
		want int
	}{{os.Interrupt, 130}, {syscall.SIGTERM, 143}} {
		ch := make(chan os.Signal, 1)
		old := notifySignals
		notifySignals = func() (<-chan os.Signal, func()) { return ch, func() {} }
		t.Cleanup(func() { notifySignals = old })

		p := newProject(t)
		f := newFake(t, "claude", "sleep 300 &\n"+writeChildPid+"\nwait")
		sig := tc.sig
		ready := signalWhenReady(f, func() { ch <- sig })
		res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
		if err != nil {
			t.Fatal(err)
		}
		if !<-ready {
			t.Fatalf("%v: fake did not publish a complete childpid within 30s", tc.sig)
		}
		if res.Outcome != OutcomeCancelled || res.ExitCode != tc.want {
			t.Errorf("%v: res = %+v", tc.sig, res)
		}
		if !processGone(pidOf(t, f)) {
			t.Errorf("%v: child survived", tc.sig)
		}
		if _, err := os.Stat(filepath.Dir(f.read("cfgpath"))); !os.IsNotExist(err) {
			t.Errorf("%v: temp dir remains", tc.sig)
		}
		notifySignals = old
	}
}

func TestContextCancelMapsToCancelled(t *testing.T) {
	p := newProject(t)
	f := newFake(t, "claude", writeSelfPid+"\nsleep 300")
	ctx, cancel := context.WithCancel(context.Background())
	ready := signalWhenReady(f, cancel)
	res, err := Run(ctx, p.request(f, claudeProfile(f)))
	if !<-ready {
		t.Fatal("fake did not publish a complete childpid within 30s")
	}
	if err != nil || res.Outcome != OutcomeCancelled || res.ExitCode != 130 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestVaultChangeReport(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/fd/FD-001.md", "---\nid: FD-001\nstatus: planned\nreviewed: false\n---\nbody\n")
	p.write(".forgia/architecture/keep.yaml", "keep: 1\n")
	p.write(".forgia/architecture/gone.yaml", "gone: 1\n")
	p.write(".forgia/architecture/edit.yaml", "a: 1\n")
	body := `cd '` + p.root + `'
printf 'a: 2\n' > .forgia/architecture/edit.yaml
rm .forgia/architecture/gone.yaml
printf 'new: 1\n' > .forgia/architecture/new.yaml
ln -s /etc/hosts .forgia/linked
printf 'x\n' > outside-vault.txt
echo '` + okJSON + `'`
	f := newFake(t, "claude", body)
	res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
	if err != nil {
		t.Fatal(err)
	}
	rev := func(s string) string { return revisionOf([]byte(s)) }
	want := []Change{
		{".forgia/architecture/edit.yaml", ChangeModified, rev("a: 2\n")},
		{".forgia/architecture/gone.yaml", ChangeDeleted, ""},
		{".forgia/architecture/new.yaml", ChangeAdded, rev("new: 1\n")},
		{".forgia/linked", ChangeSymlink, ""},
	}
	if len(res.VaultChanges) != len(want) {
		t.Fatalf("changes = %+v", res.VaultChanges)
	}
	for i := range want {
		if res.VaultChanges[i] != want[i] {
			t.Errorf("change[%d] = %+v, want %+v", i, res.VaultChanges[i], want[i])
		}
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings = %v", res.Warnings)
	}
}

func TestGateFieldWarnings(t *testing.T) {
	setup := func() *project {
		p := newProject(t)
		p.write(".forgia/fd/FD-001.md", "---\nid: FD-001\nstatus: planned\nreviewed: false\n---\nbody\n")
		return p
	}
	edit := func(p *project) string {
		return `cd '` + p.root + `'
printf -- '---\nid: FD-001\nstatus: approved\nreviewed: true\nreviewer: "Someone"\n---\nbody\n' > .forgia/fd/FD-001.md
echo '` + okJSON + `'`
	}
	for _, method := range []string{"fd-new", "fd-review"} {
		p := setup()
		f := newFake(t, "claude", edit(p))
		req := p.request(f, claudeProfile(f))
		req.Method = method
		res, err := Run(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(res.Warnings, "\n")
		for _, w := range []string{`status "planned" -> "approved"`, `reviewed "false" -> "true"`, `reviewer "" -> "Someone"`} {
			if !strings.Contains(joined, w) {
				t.Errorf("%s: warnings missing %q:\n%s", method, w, joined)
			}
		}
		if has := strings.Contains(joined, WarnGateFieldsNonReview); has != (method != "fd-review") {
			t.Errorf("%s: non-review flag present=%v", method, has)
		}
	}
	// A new unreviewed draft is not a gate-field change; a new approved one is.
	p := newProject(t)
	body := `cd '` + p.root + `'
mkdir -p .forgia/fd
printf -- '---\nid: FD-002\nstatus: planned\nreviewed: false\n---\nx\n' > .forgia/fd/FD-002.md
printf -- '---\nid: FD-003\nstatus: approved\n---\nx\n' > .forgia/fd/FD-003.md
echo '` + okJSON + `'`
	f := newFake(t, "claude", body)
	res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Warnings, "\n")
	if strings.Contains(joined, "FD-002") || !strings.Contains(joined, "FD-003") {
		t.Errorf("warnings = %v", res.Warnings)
	}
}

func TestSnapshotLimitSkipsDetection(t *testing.T) {
	old := maxSnapshotFiles
	maxSnapshotFiles = 2
	t.Cleanup(func() { maxSnapshotFiles = old })
	p := newProject(t)
	p.write(".forgia/a.md", "a")
	f := newFake(t, "claude", "echo '"+okJSON+"'")
	res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
	if err != nil || res.Outcome != OutcomeCompleted {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != WarnChangeDetectionSkipped || len(res.VaultChanges) != 0 {
		t.Errorf("res = %+v", res)
	}
}

func TestSignalBeforeLaunchCleansUp(t *testing.T) {
	tmpRoot := t.TempDir()
	t.Setenv("TMPDIR", tmpRoot)
	ch := make(chan os.Signal, 1)
	ch <- syscall.SIGTERM
	old := notifySignals
	notifySignals = func() (<-chan os.Signal, func()) { return ch, func() {} }
	t.Cleanup(func() { notifySignals = old })

	p := newProject(t)
	f := newFake(t, "claude", "echo '"+okJSON+"'")
	res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
	if err != nil || res.Outcome != OutcomeCancelled || res.ExitCode != ExitSIGTERM {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if f.ran() {
		t.Error("harness launched after signal")
	}
	if ents, _ := os.ReadDir(tmpRoot); len(ents) != 0 {
		t.Errorf("temp dir remains: %v", ents)
	}
}

func TestSnapshotSizeCheckedBeforeRead(t *testing.T) {
	old := maxSnapshotBytes
	maxSnapshotBytes = 10
	t.Cleanup(func() { maxSnapshotBytes = old })
	p := newProject(t)
	// Sparse file: large apparent size, nothing to read.
	big := filepath.Join(p.root, ".forgia", "big.bin")
	fh, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := fh.Truncate(1 << 40); err != nil {
		t.Skip("sparse files unsupported")
	}
	fh.Close()
	snap, err := takeSnapshot(p.root, false)
	if err != nil || !snap.skipped || len(snap.entries) != 0 {
		t.Fatalf("snap=%+v err=%v", snap, err)
	}
}

func TestClaudeOutputCap(t *testing.T) {
	old := maxClaudeOutput
	maxClaudeOutput = 64
	t.Cleanup(func() { maxClaudeOutput = old })
	p := newProject(t)
	f := newFake(t, "claude", "echo '"+okJSON+"'")
	res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
	if err != nil || res.Outcome != OutcomeFailed || res.ExitCode != ExitFailed || !strings.Contains(res.Message, "exceeded") {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestNoVaultChangesWarning(t *testing.T) {
	run := func(method, body string) Result {
		p := newProject(t)
		f := newFake(t, "claude", body+"\necho '"+okJSON+"'")
		req := p.request(f, claudeProfile(f))
		req.Method = method
		res, err := Run(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	has := func(r Result) bool {
		for _, w := range r.Warnings {
			if w == WarnNoVaultChanges {
				return true
			}
		}
		return false
	}
	for _, m := range []string{"arch-init", "arch-update", "fd-new", "fd-sdd"} {
		r := run(m, "")
		if !has(r) || r.Outcome != OutcomeCompleted || r.ExitCode != 0 {
			t.Errorf("%s: res = %+v", m, r)
		}
		b, _ := r.JSON()
		if !strings.Contains(string(b), "no_vault_changes") {
			t.Errorf("%s: report lacks warning: %s", m, b)
		}
	}
	if r := run("fd-review", ""); has(r) {
		t.Errorf("fd-review warned: %v", r.Warnings)
	}
	if r := run("fd-new", "mkdir -p .forgia/fd && echo x > .forgia/fd/FD-001.md"); has(r) || len(r.VaultChanges) != 1 {
		t.Errorf("with change: %+v", r)
	}
	// The authoring lock alone is not an authored change.
	r := run("fd-new", "mkdir -p .forgia && : > .forgia/.authoring.lock")
	if !has(r) || len(r.VaultChanges) != 0 {
		t.Errorf("lock only: %+v", r)
	}
}
