package planning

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
	"strings"
	"syscall"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Outcomes.
const (
	OutcomeCompleted = "completed"
	OutcomeFailed    = "failed"
	OutcomeTimedOut  = "timed_out"
	OutcomeCancelled = "cancelled"
)

// Exit codes carried by Result.ExitCode.
const (
	ExitCompleted = 0
	ExitFailed    = 1
	ExitTimedOut  = 124
	ExitSIGINT    = 130
	ExitSIGTERM   = 143
)

// Request is one shell planning run.
type Request struct {
	Method      string        // must be in the shell allowlist
	Prompt      string        // rendered method text; Run prepends the composed context
	ProjectRoot string        // absolute
	Profile     Profile       // resolved, validated
	Timeout     time.Duration // 1s..24h
	ToolNames   []string      // authoring wire names, e.g. forgia_vault_fd_get
	ForgiaPath  string        // absolute path of the running binary
	JSON        bool
	// Guides names resolved steering guides (refs) to include in the composed
	// context, in order. Only a managed vault accepts them (FD-017).
	Guides []string

	// Stdout and Stderr receive the harness output (command adapter) and the
	// harness stderr. Nil means the process's own streams.
	Stdout, Stderr io.Writer
}

// Result is the run report.
type Result struct {
	Outcome, Method, Profile, Adapter, RequestedModel, ReportedModel, SessionID, ProcessEnv, Message string
	VaultChanges                                                                                     []Change
	Warnings                                                                                         []string
	ExitCode                                                                                         int // 0,1,124,130,143
}

// reportJSON is the --json object.
type reportJSON struct {
	Outcome        string   `json:"outcome"`
	Method         string   `json:"method"`
	Profile        string   `json:"profile"`
	Adapter        string   `json:"adapter"`
	RequestedModel string   `json:"requested_model"`
	ReportedModel  string   `json:"reported_model,omitempty"`
	SessionID      string   `json:"session_id,omitempty"`
	ProcessEnv     string   `json:"process_env"`
	Message        string   `json:"message"`
	VaultChanges   []Change `json:"vault_changes"`
	Warnings       []string `json:"warnings"`
}

// JSON renders the report as one JSON object followed by a newline.
func (r Result) JSON() ([]byte, error) {
	out := reportJSON{
		Outcome: r.Outcome, Method: r.Method, Profile: r.Profile, Adapter: r.Adapter,
		RequestedModel: r.RequestedModel, ReportedModel: r.ReportedModel, SessionID: r.SessionID,
		ProcessEnv: r.ProcessEnv, Message: r.Message, VaultChanges: r.VaultChanges, Warnings: r.Warnings,
	}
	if out.VaultChanges == nil {
		out.VaultChanges = []Change{}
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Run validates the request, composes the policy-checked context, launches the
// configured harness and reports. The order is fixed: validate, open store and
// policy, compose context (all limits), snapshot .forgia, create the temp dir
// and MCP config, launch, wait, snapshot and diff, remove the temp dir. Any
// error before the launch is returned with a failed Result and nothing runs.
func Run(ctx context.Context, req Request) (Result, error) {
	res := Result{
		Outcome: OutcomeFailed, Method: req.Method, Profile: req.Profile.Name, Adapter: req.Profile.Adapter,
		RequestedModel: req.Profile.Model, ExitCode: ExitFailed,
	}
	fail := func(err error) (Result, error) {
		res.Outcome, res.ExitCode, res.Message = OutcomeFailed, ExitFailed, err.Error()
		return res, err
	}

	// Subscribe for the whole run so a signal during composition, snapshot or
	// temp-dir creation still cleans up and maps to 130/143.
	sigs, stopSigs := notifySignals()
	defer stopSigs()
	interrupted := func() (Result, bool) {
		select {
		case s := <-sigs:
			res.Outcome, res.ExitCode, res.Message = OutcomeCancelled, ExitSIGINT, "cancelled by SIGINT"
			if s == syscall.SIGTERM {
				res.ExitCode, res.Message = ExitSIGTERM, "cancelled by SIGTERM"
			}
			return res, true
		default:
			return res, false
		}
	}

	method, err := validateRequest(&req)
	if err != nil {
		return fail(err)
	}
	env, envMode := ChildEnv(os.Environ(), req.Profile.InheritProviderEnv)
	res.ProcessEnv = envMode

	store, err := vault.OpenStore(req.ProjectRoot)
	if err != nil {
		return fail(fmt.Errorf("open project: %w", err))
	}
	defer store.Close()
	root := store.RootPath()

	methodContext := method.Context()
	methodContext.Guides = req.Guides
	composed, err := ComposeContext(ctx, store, methodContext)
	if err != nil {
		return fail(err)
	}
	for _, w := range composed.Warnings {
		res.Warnings = append(res.Warnings, "context input "+w+" omitted (too large)")
	}
	res.Warnings = append(res.Warnings, composed.Notices...)
	prompt := composed.Text + "\n\n---\n\n" + req.Prompt
	if r, ok := interrupted(); ok {
		return r, nil
	}

	before, err := takeSnapshot(root, composed.managed)
	if err != nil {
		return fail(fmt.Errorf("snapshot .forgia: %w", err))
	}
	if r, ok := interrupted(); ok {
		return r, nil
	}

	tmp, err := os.MkdirTemp("", "forgia-planning-")
	if err != nil {
		return fail(fmt.Errorf("create temp dir: %w", err))
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o700); err != nil {
		return fail(fmt.Errorf("secure temp dir: %w", err))
	}
	mcpPath := filepath.Join(tmp, "mcp.json")
	if err := writeMCPConfig(mcpPath, req.ForgiaPath, root); err != nil {
		return fail(err)
	}
	if r, ok := interrupted(); ok {
		return r, nil
	}

	stdout, stderr := req.Stdout, req.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	var argv []string
	claudeOut := &capBuffer{max: maxClaudeOutput}
	cmd := &exec.Cmd{Path: req.Profile.Command, Dir: root, Env: env, Stdin: strings.NewReader(prompt), Stderr: stderr}
	switch req.Profile.Adapter {
	case AdapterClaude:
		argv = claudeArgs(req.Profile.Model, mcpPath, req.ToolNames)
		cmd.Stdout = claudeOut
	default:
		argv = commandArgs(req.Profile, mcpPath, root)
		cmd.Stdout = stdout
		if req.JSON {
			cmd.Stdout = stderr // stdout stays reserved for the single JSON object
		}
	}
	cmd.Args = append([]string{req.Profile.Command}, argv...)

	end, err := supervise(ctx, cmd, req.Timeout, sigs)
	if err != nil {
		return fail(err)
	}

	after, aerr := takeSnapshot(root, composed.managed)
	switch {
	case aerr != nil:
		res.Warnings = append(res.Warnings, "change detection failed: "+aerr.Error())
	case before.skipped || after.skipped:
		res.Warnings = append(res.Warnings, WarnChangeDetectionSkipped)
	default:
		var w []string
		res.VaultChanges, w = diffSnapshots(before, after, req.Method)
		res.Warnings = append(res.Warnings, w...)
	}

	switch end.kind {
	case endTimeout:
		res.Outcome, res.ExitCode = OutcomeTimedOut, ExitTimedOut
		res.Message = fmt.Sprintf("timed out after %s", req.Timeout)
	case endSignal:
		res.Outcome, res.ExitCode = OutcomeCancelled, ExitSIGINT
		res.Message = "cancelled by SIGINT"
		if end.sig == syscall.SIGTERM {
			res.ExitCode, res.Message = ExitSIGTERM, "cancelled by SIGTERM"
		}
	case endCanceled:
		res.Outcome, res.ExitCode, res.Message = OutcomeCancelled, ExitSIGINT, "cancelled"
	default:
		if req.Profile.Adapter == AdapterClaude && claudeOut.exceeded {
			res.Outcome, res.ExitCode = OutcomeFailed, ExitFailed
			res.Message = fmt.Sprintf("harness output exceeded the %d-byte limit", claudeOut.max)
			break
		}
		finishExited(&res, req.Profile.Adapter, end, cmd, claudeOut.buf.Bytes())
	}
	if res.Outcome == OutcomeCompleted && len(res.VaultChanges) == 0 && authoringMethods[req.Method] &&
		aerr == nil && !before.skipped && !after.skipped {
		res.Warnings = append(res.Warnings, WarnNoVaultChanges)
	}
	return res, nil
}

// finishExited sets the outcome of a process that ended on its own.
func finishExited(res *Result, adapter string, end procEnd, cmd *exec.Cmd, stdout []byte) {
	res.Outcome, res.ExitCode = OutcomeFailed, ExitFailed
	exitMsg := ""
	if end.waitErr != nil {
		if waitErrIsExit(end.waitErr) {
			exitMsg = fmt.Sprintf("harness exited with status %d", end.exitCode(cmd))
		} else {
			exitMsg = "harness failed: " + end.waitErr.Error()
		}
	}
	if adapter != AdapterClaude {
		if exitMsg != "" {
			res.Message = exitMsg
			return
		}
		res.Outcome, res.ExitCode, res.Message = OutcomeCompleted, ExitCompleted, "harness exited with status 0"
		return
	}
	parsed, perr := parseClaudeOutput(stdout)
	if perr == nil {
		res.ReportedModel, res.SessionID = parsed.Model, parsed.SessionID
	}
	switch {
	case exitMsg != "":
		res.Message = exitMsg
		if perr == nil && parsed.Result != "" {
			res.Message += ": " + parsed.Result
		}
	case perr != nil:
		res.Message = perr.Error()
	case parsed.IsError:
		res.Message = "harness reported an error"
		if parsed.Result != "" {
			res.Message += ": " + parsed.Result
		}
	default:
		res.Outcome, res.ExitCode, res.Message = OutcomeCompleted, ExitCompleted, parsed.Result
	}
}

func validateRequest(req *Request) (Method, error) {
	m, err := CheckShellMethod(req.Method)
	if err != nil {
		return Method{}, err
	}
	if !filepath.IsAbs(req.ProjectRoot) {
		return Method{}, fmt.Errorf("project root %q must be absolute", req.ProjectRoot)
	}
	if !filepath.IsAbs(req.ForgiaPath) {
		return Method{}, fmt.Errorf("forgia executable path %q must be absolute", req.ForgiaPath)
	}
	if req.Timeout <= 0 || req.Timeout > MaxTimeout {
		return Method{}, fmt.Errorf("timeout %s out of range (0, 24h]", req.Timeout)
	}
	p := req.Profile
	if err := p.resolveAndValidate(); err != nil {
		return Method{}, fmt.Errorf("planning profile %q: %w", req.Profile.Name, err)
	}
	if p.Command != req.Profile.Command {
		return Method{}, fmt.Errorf("planning profile %q: command is not a resolved absolute path", req.Profile.Name)
	}
	if req.Profile.Adapter == AdapterClaude && len(req.ToolNames) == 0 {
		return Method{}, errors.New("claude adapter requires the authoring tool names")
	}
	return m, nil
}

type mcpServer struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type mcpConfigFile struct {
	MCPServers map[string]mcpServer `json:"mcpServers"`
}

// writeMCPConfig writes the temp MCP config (0600, exclusive) naming only this
// Forgia binary in authoring mode bound to root.
func writeMCPConfig(path, forgiaPath, root string) error {
	cfg := mcpConfigFile{MCPServers: map[string]mcpServer{"forgia": {
		Command: forgiaPath,
		Args:    []string{"mcp", "serve", "--project-root", root, "--authoring"},
	}}}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(cfg); err != nil {
		return fmt.Errorf("encode MCP config: %w", err)
	}
	data := bytes.TrimRight(buf.Bytes(), "\n")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create MCP config: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write MCP config: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write MCP config: %w", err)
	}
	return nil
}

// maxClaudeOutput caps the captured claude adapter stdout. A variable only so
// tests can lower it.
var maxClaudeOutput = 16 << 20

// capBuffer keeps at most max bytes and records that more arrived. Write never
// fails so the harness is not broken by a full pipe.
type capBuffer struct {
	buf      bytes.Buffer
	max      int
	exceeded bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); len(p) > room {
		c.exceeded = true
		if room > 0 {
			c.buf.Write(p[:room])
		}
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}
