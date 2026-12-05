package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/forgia-labs/forgia/internal/config"
)

// Compile-time interface checks.
var (
	_ ToolProvider            = (*MCPSubprocessProvider)(nil)
	_ NativeMCPResultProvider = (*MCPSubprocessProvider)(nil)
	_ CatalogPendingProvider  = (*MCPSubprocessProvider)(nil)
)

// MCPSubprocessProvider spawns an MCP server as a long-lived subprocess
// and communicates via JSON-RPC 2.0 over stdio.
type MCPSubprocessProvider struct {
	name            string
	command         string
	args            []string
	lazy            bool
	restartOnCrash  bool
	healthCheckTool string
	exposeTools     map[string]bool
	namespace       string

	mu      sync.RWMutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	gen     *subprocessGen // current connection's isolated state (see type doc)
	tools   []ToolDefinition
	healthy bool
	started bool
	stopping bool

	startMu sync.Mutex
	nextID  atomic.Int64

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{} // closed when the subprocess exits
	logger *slog.Logger
	env    []string // additional env vars for subprocess
}

// subprocessGen holds the state of one spawned subprocess connection:
// its transport, pending calls, and the reader's completion signal/error.
// Each spawn() (including crash restarts) creates a brand new subprocessGen,
// so a reader goroutine from a previous generation — which may still be
// unwinding after a crash — can only ever see and fail its own generation's
// pending calls, never a newly restarted connection's.
type subprocessGen struct {
	transport *StdioTransport
	readDone  chan struct{} // closed when this generation's reader goroutine stops, for any reason

	mu      sync.RWMutex
	readErr error    // set once, before readDone closes; the reason the reader stopped
	pending sync.Map // int64 → chan jsonrpcResponse
}

// NewMCPSubprocessProvider creates a provider from config. Does NOT start the subprocess.
func NewMCPSubprocessProvider(cfg config.MCPProviderConfig) *MCPSubprocessProvider {
	expose := make(map[string]bool, len(cfg.ExposeTools))
	for _, t := range cfg.ExposeTools {
		expose[t] = true
	}
	return &MCPSubprocessProvider{
		name:            cfg.Namespace,
		command:         cfg.Command,
		args:            cfg.Args,
		lazy:            cfg.Lazy,
		restartOnCrash:  cfg.RestartOnCrash,
		healthCheckTool: cfg.HealthCheck,
		exposeTools:     expose,
		namespace:       cfg.Namespace,
		logger:          slog.With("provider", cfg.Namespace),
	}
}

// Name returns the provider identifier.
func (p *MCPSubprocessProvider) Name() string {
	return p.name
}

// ReturnsMCPResult marks this provider's Call results as already-conformant
// MCP CallToolResult envelopes (content/isError) from the upstream subprocess
// server — the local MCP server must preserve them rather than re-wrap them.
func (p *MCPSubprocessProvider) ReturnsMCPResult() bool { return true }

// CatalogPending reports whether this provider's tool catalog is not yet
// known because it is lazy and has never started: Tools() being empty in
// that case means "not discovered yet", not "genuinely no tools". Once
// started (successfully or not), CatalogPending is false and an empty
// Tools() means exactly what it says.
func (p *MCPSubprocessProvider) CatalogPending() bool {
	if !p.lazy {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return !p.started
}

// Tools returns cached tool definitions, filtered by ExposeTools if configured.
func (p *MCPSubprocessProvider) Tools() []ToolDefinition {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if len(p.exposeTools) == 0 {
		result := make([]ToolDefinition, len(p.tools))
		copy(result, p.tools)
		return result
	}

	var filtered []ToolDefinition
	for _, t := range p.tools {
		if p.exposeTools[t.Name] {
			filtered = append(filtered, t)
		}
	}
	return filtered
}

// hasTool reports whether name is in the catalog this provider actually
// exposes (the same set Tools() reports), used by Call to reject an unknown
// tool before sending anything upstream.
func (p *MCPSubprocessProvider) hasTool(name string) bool {
	for _, t := range p.Tools() {
		if t.Name == name {
			return true
		}
	}
	return false
}

// Call invokes a tool via JSON-RPC tools/call and returns the parsed result.
func (p *MCPSubprocessProvider) Call(ctx context.Context, tool string, params map[string]any) (any, error) {
	if err := p.ensureRunning(ctx); err != nil {
		return nil, err
	}

	// For a lazy provider, ensureRunning above may have just performed the
	// first start/discovery — the catalog was unknown, and Resolve defers to
	// here (CatalogPending) exactly for that reason. Validate against it now
	// that it is known. This check is intentionally scoped to lazy providers
	// only: an eager provider is always already validated by Resolve before
	// Call is ever invoked (its catalog was known when registered), so this
	// must not become a blanket local gate that diverges from how eager
	// providers — and direct callers bypassing Resolve entirely — have
	// always worked. Wrapping ErrUnknownTool lets the server classify this
	// exactly like Resolve's own unknown-tool rejection (a protocol error),
	// not as an execution failure — the catalog merely became known later
	// than usual, which must not change how an unknown name is reported.
	if p.lazy && !p.hasTool(tool) {
		return nil, fmt.Errorf("mcp provider %s: %w: %q", p.name, ErrUnknownTool, tool)
	}

	callParams := map[string]any{
		"name":      tool,
		"arguments": params,
	}

	result, err := p.sendRequest(ctx, "tools/call", callParams)
	if err != nil {
		return nil, err
	}

	var parsed any
	if err := json.Unmarshal(result, &parsed); err != nil {
		return nil, fmt.Errorf("mcp provider %s: parse result: %w", p.name, err)
	}
	return parsed, nil
}

// Start initializes the provider. If lazy, defers subprocess spawn until first Call.
func (p *MCPSubprocessProvider) Start(ctx context.Context) error {
	p.ctx, p.cancel = context.WithCancel(context.Background())

	if p.lazy {
		p.logger.Info("lazy mode, deferring subprocess start")
		return nil
	}
	return p.doStart(ctx)
}

// Stop sends SIGTERM, waits 5s, then SIGKILL. Cleans up resources.
func (p *MCPSubprocessProvider) Stop() error {
	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		return nil
	}
	p.stopping = true
	p.healthy = false
	p.mu.Unlock()

	p.logger.Info("stopping")

	if p.cancel != nil {
		p.cancel()
	}

	return p.killProcess()
}

// Healthy returns true if the subprocess is alive and initialized.
func (p *MCPSubprocessProvider) Healthy() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.healthy
}

// ensureRunning guarantees the subprocess is running. Handles lazy start.
func (p *MCPSubprocessProvider) ensureRunning(ctx context.Context) error {
	p.mu.RLock()
	healthy := p.healthy
	stopping := p.stopping
	started := p.started
	p.mu.RUnlock()

	if stopping {
		return fmt.Errorf("mcp provider %s: stopping", p.name)
	}
	if healthy {
		return nil
	}
	if started {
		return fmt.Errorf("mcp provider %s: not ready", p.name)
	}

	// Lazy first start
	p.startMu.Lock()
	defer p.startMu.Unlock()

	// Double-check under lock
	p.mu.RLock()
	healthy = p.healthy
	p.mu.RUnlock()
	if healthy {
		return nil
	}

	return p.doStart(ctx)
}

// doStart spawns the subprocess, initializes it, and caches tool definitions.
func (p *MCPSubprocessProvider) doStart(ctx context.Context) error {
	if err := p.spawn(); err != nil {
		return fmt.Errorf("mcp provider %s: spawn: %w", p.name, err)
	}
	if err := p.initialize(ctx); err != nil {
		p.killProcess()
		return fmt.Errorf("mcp provider %s: initialize: %w", p.name, err)
	}
	if err := p.fetchTools(ctx); err != nil {
		p.killProcess()
		return fmt.Errorf("mcp provider %s: fetch tools: %w", p.name, err)
	}

	p.mu.Lock()
	p.healthy = true
	p.started = true
	p.mu.Unlock()

	p.logger.Info("started", "tools", len(p.tools))

	if p.restartOnCrash {
		go p.monitorLoop()
	}
	return nil
}

// spawn starts the subprocess and sets up pipes and reader goroutine.
func (p *MCPSubprocessProvider) spawn() error {
	cmd := exec.Command(p.command, p.args...)
	if len(p.env) > 0 {
		cmd.Env = p.env
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return fmt.Errorf("stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start command: %w", err)
	}

	done := make(chan struct{})
	gen := &subprocessGen{
		transport: NewStdioTransport(stdout, stdin),
		readDone:  make(chan struct{}),
	}

	p.mu.Lock()
	p.cmd = cmd
	p.stdin = stdin
	p.gen = gen
	p.done = done
	p.mu.Unlock()

	go p.readLoop(gen)

	go func() {
		cmd.Wait()
		p.mu.Lock()
		if !p.stopping {
			p.healthy = false
		}
		p.mu.Unlock()
		close(done)
	}()

	p.logger.Info("subprocess spawned", "pid", cmd.Process.Pid)
	return nil
}

// initialize performs the MCP initialize handshake.
func (p *MCPSubprocessProvider) initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "forgia",
			"version": "0.1.0",
		},
	}

	if _, err := p.sendRequest(ctx, "initialize", params); err != nil {
		return fmt.Errorf("initialize handshake: %w", err)
	}

	if err := p.sendNotification("notifications/initialized", nil); err != nil {
		return fmt.Errorf("initialized notification: %w", err)
	}

	return nil
}

// fetchTools retrieves tool definitions from the subprocess via tools/list.
func (p *MCPSubprocessProvider) fetchTools(ctx context.Context) error {
	result, err := p.sendRequest(ctx, "tools/list", nil)
	if err != nil {
		return fmt.Errorf("tools/list: %w", err)
	}

	var resp struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return fmt.Errorf("parse tools: %w", err)
	}

	tools := make([]ToolDefinition, 0, len(resp.Tools))
	for _, t := range resp.Tools {
		tools = append(tools, ToolDefinition{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.InputSchema,
			Namespace:   p.namespace,
		})
	}

	p.mu.Lock()
	p.tools = tools
	p.mu.Unlock()

	return nil
}

// sendRequest sends a JSON-RPC request and waits for the response, scoped to
// the generation that was active when the request was sent — so a later
// crash-restart's new generation can never be confused with this one.
func (p *MCPSubprocessProvider) sendRequest(ctx context.Context, method string, params any) (json.RawMessage, error) {
	p.mu.RLock()
	gen := p.gen
	done := p.done
	p.mu.RUnlock()

	// Fail fast without writing anything if this generation's reader has
	// already died: a known-dead connection must not write a new request or
	// otherwise trigger upstream work. failPending marks the provider
	// unhealthy for this same reason, but this check also covers the race
	// where a caller already passed ensureRunning's healthy check an instant
	// before the reader failed.
	select {
	case <-gen.readDone:
		gen.mu.RLock()
		readErr := gen.readErr
		gen.mu.RUnlock()
		return nil, fmt.Errorf("mcp provider %s: %s: connection already lost: %w", p.name, method, readErr)
	default:
	}

	id := p.nextID.Add(1)
	req := newRequest(id, method, params)

	ch := make(chan jsonrpcResponse, 1)
	gen.pending.Store(id, ch)
	defer gen.pending.Delete(id)

	if err := gen.transport.WriteRequest(req); err != nil {
		return nil, fmt.Errorf("mcp provider %s: send %s: %w", p.name, method, err)
	}

	finish := func(resp jsonrpcResponse) (json.RawMessage, error) {
		if resp.Error != nil {
			return nil, fmt.Errorf("mcp provider %s: %w", p.name, resp.Error)
		}
		return resp.Result, nil
	}

	// Priority check: the reader may have already delivered the response into
	// ch's buffer. A later select below could otherwise race between ch
	// becoming ready and readDone closing (e.g. the subprocess answers and
	// immediately closes stdout) — Go picks pseudo-randomly among ready
	// select cases, which could spuriously report "connection lost" and
	// discard a perfectly valid, already-queued response.
	select {
	case resp := <-ch:
		return finish(resp)
	default:
	}

	select {
	case resp := <-ch:
		return finish(resp)
	case <-ctx.Done():
		select {
		case resp := <-ch:
			return finish(resp)
		default:
		}
		return nil, fmt.Errorf("mcp provider %s: %s: %w", p.name, method, ctx.Err())
	case <-done:
		select {
		case resp := <-ch:
			return finish(resp)
		default:
		}
		return nil, fmt.Errorf("mcp provider %s: subprocess exited during %s", p.name, method)
	case <-gen.readDone:
		// The reader stopped (EOF, malformed frame, or any decode failure) while
		// the subprocess may still be alive — done would never close in that
		// case. Re-check ch once more (the response and the close can race
		// right up to this point) before concluding the connection was lost.
		select {
		case resp := <-ch:
			return finish(resp)
		default:
		}
		gen.mu.RLock()
		readErr := gen.readErr
		gen.mu.RUnlock()
		return nil, fmt.Errorf("mcp provider %s: %s: connection lost: %w", p.name, method, readErr)
	}
}

// sendNotification sends a JSON-RPC notification (no response expected), on
// the generation that is current at the time of the call.
func (p *MCPSubprocessProvider) sendNotification(method string, params any) error {
	p.mu.RLock()
	gen := p.gen
	p.mu.RUnlock()

	notif := jsonrpcNotification{
		JSONRPC: jsonrpcVersion,
		Method:  method,
		Params:  params,
	}
	return gen.transport.WriteNotification(notif)
}

// incomingFrame classifies a single JSON-RPC message arriving on the
// subprocess's stdout. The presence of "method" alone is not enough to rule
// a message in or out: an explicit "method":null is a malformed frame, not
// evidence of absence, so Method is read as raw JSON rather than *string.
// A genuine response additionally requires jsonrpc:"2.0" and exactly one of
// result/error — an id-only frame, a frame on the wrong protocol version, or
// one carrying both/neither of result and error, is not a response and must
// never be matched against a pending call, even if it happens to carry a
// numeric id that collides with one. Likewise, a message that does carry
// "method" (even if also result/error-shaped) is treated as a request or
// notification the upstream server addressed to this client (e.g. roots/list,
// sampling, progress) — never addressed to a pending call, regardless of ID.
type incomingFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  json.RawMessage `json:"method"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

// isResponse reports whether the frame is unambiguously a JSON-RPC 2.0
// response: no "method" member at all (not even an explicit null), the
// matching protocol version, and exactly one of result/error present.
func (f *incomingFrame) isResponse() bool {
	if f.JSONRPC != jsonrpcVersion {
		return false
	}
	if len(f.Method) != 0 {
		return false
	}
	hasResult := len(f.Result) != 0
	hasError := f.Error != nil
	return hasResult != hasError // exactly one — not both, not neither
}

func (f *incomingFrame) asResponse() jsonrpcResponse {
	return jsonrpcResponse{JSONRPC: f.JSONRPC, ID: f.ID, Result: f.Result, Error: f.Error}
}

// readLoop consumes frames from gen's transport until the connection is
// unusable, then fails every pending call registered on gen — including
// ones made while the subprocess is still alive but the reader has stopped
// (e.g. a malformed frame), so callers never hang waiting for ctx or process
// exit. Operating only on gen (never on p.gen, which a concurrent restart
// may have already replaced) keeps this reader's failures scoped to its own
// generation.
func (p *MCPSubprocessProvider) readLoop(gen *subprocessGen) {
	err := p.consumeFrames(gen)
	p.failPending(gen, err)
}

// consumeFrames reads JSON-RPC frames from gen's transport and dispatches
// genuine responses to gen's pending callers. Requests/notifications from
// the upstream server, and any frame that is not unambiguously a response
// (see incomingFrame.isResponse), are skipped without breaking the loop, so
// later pending responses are never lost and never misrouted by a
// coincidental ID collision. Only a genuine read/decode error (EOF,
// malformed JSON) ends the loop — bounded, not retried indefinitely.
func (p *MCPSubprocessProvider) consumeFrames(gen *subprocessGen) error {
	for {
		raw, err := gen.transport.readLimited()
		if err != nil {
			return err // EOF, read error, or oversized frame — connection unusable
		}

		var frame incomingFrame
		if err := json.Unmarshal(raw, &frame); err != nil {
			return fmt.Errorf("mcp provider %s: parse frame: %w", p.name, err)
		}

		if !frame.isResponse() {
			continue // not unambiguously a response — never routed by ID alone
		}

		resp := frame.asResponse()
		id, ok := parseNumericID(resp.ID)
		if !ok {
			continue // non-numeric id — not a reply to any call we sent
		}
		if ch, ok := gen.pending.LoadAndDelete(id); ok {
			ch.(chan jsonrpcResponse) <- resp
		}
	}
}

// failPending records the reader's terminal error, marks the provider
// unhealthy (a dead reader means no future response can ever surface, even
// if the subprocess process itself stays alive), and completes every call
// still waiting on a pending response in gen with a connection error, then
// closes gen.readDone. Called exactly once per reader generation, after
// consumeFrames returns; only ever touches gen's own state, never another
// generation's — the healthy flag is only cleared if gen is still the
// current generation, so a stale failure from an old, already-replaced
// generation (e.g. mid-restart) can never undo a newer, healthy one.
//
// Publication order matters: readErr and healthy are both set *before*
// close(gen.readDone), not after. Go's memory model only guarantees that a
// goroutine unblocked by a channel close observes writes that happened
// before the close in the closing goroutine — not writes made after it. A
// caller that waits on <-gen.readDone and then calls Healthy() must see the
// updated value deterministically, never a stale "true".
func (p *MCPSubprocessProvider) failPending(gen *subprocessGen, err error) {
	if err == nil {
		err = fmt.Errorf("mcp provider %s: connection closed", p.name)
	}

	gen.mu.Lock()
	gen.readErr = err
	gen.mu.Unlock()

	p.mu.Lock()
	if p.gen == gen {
		p.healthy = false
	}
	p.mu.Unlock()

	close(gen.readDone)

	gen.pending.Range(func(key, value any) bool {
		gen.pending.Delete(key)
		value.(chan jsonrpcResponse) <- jsonrpcResponse{
			JSONRPC: jsonrpcVersion,
			Error:   &RPCError{Code: -32000, Message: err.Error()},
		}
		return true
	})
}

// monitorLoop watches for subprocess crashes and handles restart with exponential backoff.
func (p *MCPSubprocessProvider) monitorLoop() {
	backoff := time.Second
	maxBackoff := 30 * time.Second

	for {
		p.mu.RLock()
		done := p.done
		p.mu.RUnlock()

		<-done

		p.mu.RLock()
		stopping := p.stopping
		p.mu.RUnlock()
		if stopping {
			return
		}

		p.logger.Error("subprocess crashed, restarting", "backoff", backoff)

		select {
		case <-time.After(backoff):
		case <-p.ctx.Done():
			return
		}

		if err := p.spawn(); err != nil {
			p.logger.Error("restart spawn failed", "error", err)
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
		initErr := p.initialize(ctx)
		if initErr == nil {
			initErr = p.fetchTools(ctx)
		}
		cancel()

		if initErr != nil {
			p.logger.Error("restart init failed", "error", initErr)
			p.killProcess()
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		p.mu.Lock()
		p.healthy = true
		p.mu.Unlock()

		backoff = time.Second
		p.logger.Info("restarted successfully")
	}
}

// killProcess sends SIGTERM, waits 5s, then SIGKILL. Closes stdin.
func (p *MCPSubprocessProvider) killProcess() error {
	p.mu.RLock()
	cmd := p.cmd
	done := p.done
	p.mu.RUnlock()

	if cmd == nil || cmd.Process == nil {
		return nil
	}

	p.logger.Info("killing subprocess", "pid", cmd.Process.Pid)

	// Close stdin
	p.mu.Lock()
	if p.stdin != nil {
		p.stdin.Close()
		p.stdin = nil
	}
	p.mu.Unlock()

	// Send SIGTERM
	_ = cmd.Process.Signal(syscall.SIGTERM)

	// Wait up to 5s for graceful exit
	select {
	case <-done:
		return nil
	case <-time.After(5 * time.Second):
		p.logger.Warn("subprocess did not exit after SIGTERM, sending SIGKILL")
		_ = cmd.Process.Kill()
		<-done
		return nil
	}
}
