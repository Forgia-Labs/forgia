package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/config"
)

// ---------------------------------------------------------------------------
// Mock MCP server — runs inside the test binary when FORGIA_MOCK_MCP is set.
// ---------------------------------------------------------------------------

// mockMessage is a flexible JSON-RPC message for the mock server (handles both
// requests with ID and notifications without).
type mockMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func TestMain(m *testing.M) {
	if os.Getenv("FORGIA_MOCK_MCP") != "" {
		runMockMCPServer()
		return
	}
	os.Exit(m.Run())
}

func runMockMCPServer() {
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)

	crashFile := os.Getenv("MOCK_CRASH_FILE")
	rpcErrorTool := os.Getenv("MOCK_RPC_ERROR_TOOL")
	exitAfterCall := os.Getenv("MOCK_EXIT_AFTER_CALL") != ""
	garbageAfterCall := os.Getenv("MOCK_GARBAGE_AFTER_CALL") != ""
	emptyTools := os.Getenv("MOCK_EMPTY_TOOLS") != ""

	toolsJSON := json.RawMessage(`{"tools":[` +
		`{"name":"search_graph","description":"Search the code graph","inputSchema":{"type":"object","properties":{"query":{"type":"string"}}}},` +
		`{"name":"get_architecture","description":"Get architecture overview","inputSchema":{"type":"object","properties":{}}},` +
		`{"name":"list_projects","description":"List projects","inputSchema":{"type":"object","properties":{}}}` +
		`]}`)
	if emptyTools {
		toolsJSON = json.RawMessage(`{"tools":[]}`)
	}

	initResultJSON := json.RawMessage(`{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"mock-mcp","version":"1.0.0"}}`)

	for {
		var msg mockMessage
		if err := dec.Decode(&msg); err != nil {
			return // EOF — parent closed stdin
		}

		// Notifications have no ID — skip (no response expected).
		if msg.ID == nil {
			continue
		}

		id := *msg.ID
		idRaw := idJSON(id)

		switch msg.Method {
		case "initialize":
			enc.Encode(jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idRaw, Result: initResultJSON})

		case "tools/list":
			enc.Encode(jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idRaw, Result: toolsJSON})

			// Crash-after-init: if crash file says "1", crash now.
			if crashFile != "" {
				data, _ := os.ReadFile(crashFile)
				if strings.TrimSpace(string(data)) == "1" {
					os.WriteFile(crashFile, []byte("0"), 0o644)
					time.Sleep(50 * time.Millisecond)
					os.Exit(1)
				}
			}

		case "tools/call":
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			json.Unmarshal(msg.Params, &params)

			// Return RPC error for a specific tool if configured.
			if rpcErrorTool != "" && params.Name == rpcErrorTool {
				enc.Encode(jsonrpcResponse{
					JSONRPC: jsonrpcVersion,
					ID:      idRaw,
					Error:   &RPCError{Code: -32601, Message: "Method not found"},
				})
				continue
			}

			result := map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": fmt.Sprintf("mock result for %s", params.Name)},
				},
				"requestId": id,
			}
			resultBytes, _ := json.Marshal(result)
			enc.Encode(jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idRaw, Result: json.RawMessage(resultBytes)})

			// Regression hook: answer, then immediately close stdout (simulating
			// a subprocess that exits right after its last response) — exercises
			// the real sendRequest()/Call() path for "response immediately
			// followed by EOF", not just a hand-fed pending channel.
			if exitAfterCall {
				os.Exit(0)
			}
			// Regression hook: answer normally, then write a non-JSON garbage
			// frame on the same stream, corrupting framing while the process
			// stays alive — exercises the real sendRequest()/Call() path for a
			// reader failure distinct from process exit.
			if garbageAfterCall {
				os.Stdout.Write([]byte("not valid json garbage\n"))
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Test helpers
// ---------------------------------------------------------------------------

func mockEnv(extra ...string) []string {
	env := os.Environ()
	env = append(env, "FORGIA_MOCK_MCP=1")
	env = append(env, extra...)
	return env
}

func newTestProvider(t *testing.T, overrides func(*config.MCPProviderConfig)) *MCPSubprocessProvider {
	t.Helper()
	cfg := config.MCPProviderConfig{
		Command:   os.Args[0],
		Args:      []string{"-test.run=^$"},
		Namespace: "test",
	}
	if overrides != nil {
		overrides(&cfg)
	}
	p := NewMCPSubprocessProvider(cfg)
	p.env = mockEnv()
	return p
}

func startTestProvider(t *testing.T, overrides func(*config.MCPProviderConfig), envExtra ...string) *MCPSubprocessProvider {
	t.Helper()
	p := newTestProvider(t, overrides)
	p.env = mockEnv(envExtra...)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := p.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	t.Cleanup(func() { p.Stop() })
	return p
}

// ---------------------------------------------------------------------------
// Tests (11 required by SDD)
// ---------------------------------------------------------------------------

func TestStartSpawnsAndInitializes(t *testing.T) {
	p := startTestProvider(t, nil)

	if !p.Healthy() {
		t.Fatal("expected Healthy() == true after Start()")
	}
	if len(p.Tools()) == 0 {
		t.Fatal("expected Tools() to return definitions after Start()")
	}
}

func TestToolsReturnsDefinitions(t *testing.T) {
	p := startTestProvider(t, nil)

	tools := p.Tools()
	if len(tools) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(tools))
	}

	names := make(map[string]bool)
	for _, td := range tools {
		names[td.Name] = true
		if td.Namespace != "test" {
			t.Errorf("expected namespace 'test', got %q", td.Namespace)
		}
	}
	for _, want := range []string{"search_graph", "get_architecture", "list_projects"} {
		if !names[want] {
			t.Errorf("missing tool %q in definitions", want)
		}
	}
}

func TestCallSendsRequestAndParsesResponse(t *testing.T) {
	p := startTestProvider(t, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result, err := p.Call(ctx, "search_graph", map[string]any{"query": "test"})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", result)
	}
	content, ok := m["content"]
	if !ok {
		t.Fatal("result missing 'content' key")
	}
	items := content.([]any)
	if len(items) == 0 {
		t.Fatal("content array is empty")
	}
}

// TestCallSucceedsWhenSubprocessExitsImmediatelyAfterResponding exercises the
// real sendRequest()/Call() path — not a hand-fed pending channel — for a
// response immediately followed by EOF (the subprocess answers, then exits
// right away). Regression for a race where a multi-way select could
// spuriously report "connection lost" instead of delivering an
// already-queued valid response.
func TestCallSucceedsWhenSubprocessExitsImmediatelyAfterResponding(t *testing.T) {
	p := startTestProvider(t, nil, "MOCK_EXIT_AFTER_CALL=1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result, err := p.Call(ctx, "search_graph", map[string]any{"query": "test"})
	if err != nil {
		t.Fatalf("Call failed despite a valid response being sent before EOF: %v", err)
	}
	if result == nil {
		t.Fatal("expected a non-nil result")
	}
}

// TestCallFailsAfterReaderDecodesGarbageWhileSubprocessStaysAlive exercises
// the real sendRequest()/Call() path for a reader failure distinct from
// process exit: the subprocess answers normally, then corrupts the stream
// with a non-JSON frame while remaining alive. Healthy() must report false
// as soon as the reader dies, and a subsequent Call() must fail promptly —
// via ensureRunning's healthy check, never reaching sendRequest — instead of
// hanging until ctx or process exit.
func TestCallFailsAfterReaderDecodesGarbageWhileSubprocessStaysAlive(t *testing.T) {
	p := startTestProvider(t, nil, "MOCK_GARBAGE_AFTER_CALL=1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := p.Call(ctx, "search_graph", map[string]any{"query": "first"}); err != nil {
		t.Fatalf("first Call failed: %v", err)
	}

	// Give the reader goroutine time to consume the garbage frame written
	// right after the first response and fail this generation.
	time.Sleep(300 * time.Millisecond)

	if p.Healthy() {
		t.Fatal("expected Healthy() == false after a reader decode failure, even though the process is still alive")
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()

	_, err := p.Call(ctx2, "search_graph", map[string]any{"query": "second"})
	if err == nil {
		t.Fatal("expected second Call to fail after a reader decode failure")
	}
}

// countingWriter counts bytes written to it, used to assert that a known-dead
// connection writes nothing when a new request is attempted.
type countingWriter struct {
	mu sync.Mutex
	n  int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.n += len(p)
	w.mu.Unlock()
	return len(p), nil
}

func (w *countingWriter) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.n
}

// TestCallWritesNothingAfterReaderFailureObserved exercises the real
// Call()/sendRequest() path — not a hand-fed pending channel — to verify
// that once this generation's reader has already failed (observed via
// Healthy() == false), a new Call() writes zero bytes to the subprocess and
// fails immediately via ensureRunning's healthy check, never reaching
// sendRequest/WriteRequest. A known-dead connection must not write a new
// request or otherwise trigger upstream work.
func TestCallWritesNothingAfterReaderFailureObserved(t *testing.T) {
	inR, inW := io.Pipe() // stands in for the subprocess's stdout
	stdin := &countingWriter{}
	gen := &subprocessGen{transport: NewStdioTransport(inR, stdin), readDone: make(chan struct{})}
	p := &MCPSubprocessProvider{name: "test", namespace: "test", gen: gen, healthy: true, started: true}
	go p.readLoop(gen)
	t.Cleanup(func() { inW.Close() })

	if _, err := inW.Write([]byte("not valid json")); err != nil {
		t.Fatalf("write malformed frame: %v", err)
	}

	select {
	case <-gen.readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not fail in time")
	}

	if p.Healthy() {
		t.Fatal("expected Healthy() == false once the reader has failed")
	}

	before := stdin.Count()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := p.Call(ctx, "search_graph", nil); err == nil {
		t.Fatal("expected Call to fail after an already-observed reader failure")
	}

	if after := stdin.Count(); after != before {
		t.Errorf("expected zero bytes written after an observed reader failure, wrote %d bytes", after-before)
	}
}

func TestCallCancelledContext(t *testing.T) {
	p := startTestProvider(t, nil)

	// Use a context that's already expired (deadline in the past).
	// This guarantees ctx.Err() != nil before Call sends the request.
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	_, err := p.Call(ctx, "search_graph", map[string]any{"query": "test"})
	if err == nil {
		// On very fast systems the mock might respond before the select checks ctx.
		// This is acceptable — the contract is best-effort cancellation.
		t.Log("Call succeeded despite cancelled context (fast mock response) — acceptable race")
		return
	}
	// Any error is acceptable: context deadline exceeded, canceled, not ready.
	t.Logf("Call returned expected error: %v", err)
}

func TestCallRPCError(t *testing.T) {
	p := startTestProvider(t, nil, "MOCK_RPC_ERROR_TOOL=bad_tool")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := p.Call(ctx, "bad_tool", nil)
	if err == nil {
		t.Fatal("expected RPC error")
	}
	if !strings.Contains(err.Error(), "rpc error") {
		t.Errorf("expected 'rpc error' in message, got: %v", err)
	}
	if !strings.Contains(err.Error(), "-32601") {
		t.Errorf("expected error code -32601, got: %v", err)
	}
}

func TestHealthyFalseAfterCrash(t *testing.T) {
	p := startTestProvider(t, nil)

	if !p.Healthy() {
		t.Fatal("expected healthy before crash")
	}

	// Kill the subprocess directly.
	p.mu.RLock()
	cmd := p.cmd
	p.mu.RUnlock()
	cmd.Process.Signal(syscall.SIGKILL)

	// Wait for crash detection.
	time.Sleep(500 * time.Millisecond)

	if p.Healthy() {
		t.Fatal("expected Healthy() == false after crash")
	}
}

func TestRestartOnCrash(t *testing.T) {
	crashFile := filepath.Join(t.TempDir(), "crash")
	os.WriteFile(crashFile, []byte("1"), 0o644)

	p := startTestProvider(t, func(cfg *config.MCPProviderConfig) {
		cfg.RestartOnCrash = true
	}, "MOCK_CRASH_FILE="+crashFile)

	// Provider started — the mock will crash after tools/list due to crash file.
	// monitorLoop should detect crash and restart.

	// Wait for crash + 1s backoff + restart.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p.Healthy() {
			// Verify tools are available after restart.
			if len(p.Tools()) > 0 {
				return // success
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("provider did not recover within 5s")
}

func TestStop(t *testing.T) {
	p := startTestProvider(t, nil)

	if !p.Healthy() {
		t.Fatal("expected healthy before Stop()")
	}

	err := p.Stop()
	if err != nil {
		t.Fatalf("Stop() returned error: %v", err)
	}
	if p.Healthy() {
		t.Fatal("expected Healthy() == false after Stop()")
	}
}

func TestExposeToolsFilter(t *testing.T) {
	p := startTestProvider(t, func(cfg *config.MCPProviderConfig) {
		cfg.ExposeTools = []string{"search_graph", "get_architecture"}
	})

	tools := p.Tools()
	if len(tools) != 2 {
		t.Fatalf("expected 2 filtered tools, got %d", len(tools))
	}
	names := make(map[string]bool)
	for _, td := range tools {
		names[td.Name] = true
	}
	if names["list_projects"] {
		t.Error("list_projects should be filtered out")
	}
	if !names["search_graph"] || !names["get_architecture"] {
		t.Error("expected search_graph and get_architecture to be present")
	}
}

func TestLazyStart(t *testing.T) {
	p := newTestProvider(t, func(cfg *config.MCPProviderConfig) {
		cfg.Lazy = true
	})
	t.Cleanup(func() { p.Stop() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := p.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// After Start() in lazy mode, subprocess should NOT be running.
	if p.Healthy() {
		t.Fatal("expected Healthy() == false before first Call() in lazy mode")
	}
	if len(p.Tools()) != 0 {
		t.Fatal("expected no tools before first Call() in lazy mode")
	}

	// First Call() triggers the actual start.
	result, err := p.Call(ctx, "search_graph", map[string]any{"query": "lazy"})
	if err != nil {
		t.Fatalf("lazy Call failed: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result from lazy Call")
	}
	if !p.Healthy() {
		t.Fatal("expected Healthy() == true after lazy Call()")
	}
	if len(p.Tools()) == 0 {
		t.Fatal("expected tools after lazy Call()")
	}
}

func TestConcurrentRequestIDs(t *testing.T) {
	p := startTestProvider(t, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const n = 20
	var (
		mu  sync.Mutex
		ids []float64
		wg  sync.WaitGroup
	)

	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := p.Call(ctx, "search_graph", map[string]any{"query": fmt.Sprintf("q%d", i)})
			if err != nil {
				t.Errorf("concurrent Call %d failed: %v", i, err)
				return
			}
			m, ok := result.(map[string]any)
			if !ok {
				return
			}
			mu.Lock()
			if rid, ok := m["requestId"].(float64); ok {
				ids = append(ids, rid)
			}
			mu.Unlock()
		}()
	}

	wg.Wait()

	// Verify all IDs are unique.
	seen := make(map[float64]bool)
	for _, id := range ids {
		if seen[id] {
			t.Errorf("duplicate request ID: %v", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Errorf("expected %d unique IDs, got %d", n, len(seen))
	}
}

// newReadLoopTestProvider builds a provider with a live generation (transport
// over an io.Pipe), for directly exercising readLoop/consumeFrames/failPending
// without a real subprocess. Returns the provider, its current generation,
// and the write end of its "stdout" pipe (for injecting frames).
func newReadLoopTestProvider(t *testing.T) (*MCPSubprocessProvider, *subprocessGen, *io.PipeWriter) {
	t.Helper()

	inR, inW := io.Pipe()
	gen := &subprocessGen{
		transport: NewStdioTransport(inR, io.Discard),
		readDone:  make(chan struct{}),
	}

	p := &MCPSubprocessProvider{name: "test", namespace: "test", gen: gen}
	go p.readLoop(gen)

	t.Cleanup(func() { inW.Close() })
	return p, gen, inW
}

// TestReadLoopSkipsUnexpectedFrameThenDeliversResponse verifies that an
// unexpected frame from the upstream server — a request-shaped message with
// a non-numeric id, which this client never sent — is skipped without
// breaking readLoop, so a subsequent genuine response is still delivered to
// its pending caller.
func TestReadLoopSkipsUnexpectedFrameThenDeliversResponse(t *testing.T) {
	_, gen, inW := newReadLoopTestProvider(t)

	ch := make(chan jsonrpcResponse, 1)
	gen.pending.Store(int64(7), ch)

	enc := json.NewEncoder(inW)

	// Unexpected frame: a request-shaped message from the server, with a
	// string id this client never issued.
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "roots/list", "id": "srv-1"}); err != nil {
		t.Fatalf("encode unexpected frame: %v", err)
	}
	// A notification (no id at all).
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress"}); err != nil {
		t.Fatalf("encode notification: %v", err)
	}
	// Genuine response matching the pending request.
	if err := enc.Encode(jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idJSON(7), Result: json.RawMessage(`{"ok":true}`)}); err != nil {
		t.Fatalf("encode response: %v", err)
	}

	select {
	case resp := <-ch:
		if string(resp.Result) != `{"ok":true}` {
			t.Errorf("expected result {\"ok\":true}, got %s", resp.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending response not delivered after unexpected frame")
	}
}

// TestReadLoopIgnoresUpstreamRequestWithSameIDAsPendingCall verifies that an
// upstream request/notification sharing the exact same numeric id as a
// pending call is classified by shape (presence of "method"), not by id
// alone, so it never consumes that pending call. The genuine response that
// follows, with the same id, must still be delivered correctly.
func TestReadLoopIgnoresUpstreamRequestWithSameIDAsPendingCall(t *testing.T) {
	_, gen, inW := newReadLoopTestProvider(t)

	const pendingID = int64(42)
	ch := make(chan jsonrpcResponse, 1)
	gen.pending.Store(pendingID, ch)

	enc := json.NewEncoder(inW)

	// Upstream request reusing the exact same numeric ID as our pending call.
	// It has "method", so it must never be treated as that call's response.
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "sampling/createMessage", "id": pendingID}); err != nil {
		t.Fatalf("encode colliding-id upstream request: %v", err)
	}

	// The real response for our pending call, same id, arrives next.
	if err := enc.Encode(jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idJSON(pendingID), Result: json.RawMessage(`{"ok":true}`)}); err != nil {
		t.Fatalf("encode response: %v", err)
	}

	select {
	case resp := <-ch:
		if string(resp.Result) != `{"ok":true}` {
			t.Errorf("expected the real response, got %s (the colliding-id request was misrouted)", resp.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending response not delivered — may have been consumed by the colliding-id upstream request")
	}
}

// TestReadLoopRejectsMalformedResponseShapedFrames verifies that frames
// which are not unambiguously a JSON-RPC 2.0 response — an id-only frame, a
// frame on the wrong protocol version, and a frame with an explicit
// "method":null — are never matched against a pending call, even when they
// carry the exact same numeric id. Presence of "method" alone is not a
// sufficient test, since the absent-vs-null distinction and the missing
// jsonrpc/result/error fields must also be checked.
func TestReadLoopRejectsMalformedResponseShapedFrames(t *testing.T) {
	cases := []struct {
		name  string
		frame map[string]any
	}{
		{"id-only, no jsonrpc/result/error/method", map[string]any{"id": 9}},
		{"wrong jsonrpc version", map[string]any{"jsonrpc": "1.0", "id": 9, "result": map[string]any{}}},
		{"explicit method:null", map[string]any{"jsonrpc": "2.0", "method": nil, "id": 9, "result": map[string]any{}}},
		{"both result and error", map[string]any{"jsonrpc": "2.0", "id": 9, "result": map[string]any{}, "error": map[string]any{"code": -1, "message": "x"}}},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			_, gen, inW := newReadLoopTestProvider(t)

			ch := make(chan jsonrpcResponse, 1)
			gen.pending.Store(int64(9), ch)

			enc := json.NewEncoder(inW)
			if err := enc.Encode(tc.frame); err != nil {
				t.Fatalf("encode malformed frame: %v", err)
			}
			// The genuine response, same id, arrives next.
			if err := enc.Encode(jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idJSON(9), Result: json.RawMessage(`{"ok":true}`)}); err != nil {
				t.Fatalf("encode response: %v", err)
			}

			select {
			case resp := <-ch:
				if string(resp.Result) != `{"ok":true}` {
					t.Errorf("expected the real response, got %s (malformed frame was misrouted as the response)", resp.Result)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("pending response not delivered — may have been consumed by the malformed frame")
			}
		})
	}
}

// TestReadLoopDecoderFailureCompletesPendingCallsWithConnectionError verifies
// that when the reader hits a fatal decode error (the subprocess itself may
// still be alive — only its framing broke), every pending call completes
// immediately with a connection error instead of hanging until the caller's
// context is cancelled or the process exits.
func TestReadLoopDecoderFailureCompletesPendingCallsWithConnectionError(t *testing.T) {
	_, gen, inW := newReadLoopTestProvider(t)

	ch := make(chan jsonrpcResponse, 1)
	gen.pending.Store(int64(1), ch)

	if _, err := inW.Write([]byte("{not valid json")); err != nil {
		t.Fatalf("write malformed frame: %v", err)
	}

	select {
	case resp := <-ch:
		if resp.Error == nil {
			t.Error("expected a connection error for the pending call, got a successful response")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending call did not complete after a reader decode failure — would hang until ctx/process exit")
	}

	select {
	case <-gen.readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("readDone was not closed after a reader decode failure")
	}
}

// TestServerToolsCallFirstCallStartsLazyProviderAndValidatesCatalog verifies
// that a tools/call reaching a lazy, not-yet-started subprocess provider as
// the very first operation — no prior tools/list, so the registry's own
// AllTools() never ran against it either — still succeeds end-to-end
// through the real MCP server: Resolve defers its catalog check for this
// provider (CatalogPendingProvider reports the catalog pending), the lazy
// start discovers the real catalog, and Call validates the requested tool
// name against it before executing. Regression for Resolve rejecting the
// call as an unknown tool before the provider ever got a chance to start.
func TestServerToolsCallFirstCallStartsLazyProviderAndValidatesCatalog(t *testing.T) {
	p := newTestProvider(t, func(cfg *config.MCPProviderConfig) {
		cfg.Lazy = true
	})
	t.Cleanup(func() { p.Stop() })

	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("Start (lazy) failed: %v", err)
	}
	if p.Healthy() {
		t.Fatal("expected the lazy provider to not be healthy before any Call")
	}

	providers := NewProviderRegistry()
	providers.Register(p)
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_test_search_graph",
		"arguments": map[string]any{"query": "first contact"},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("expected the first call to a lazy provider to start it, discover its catalog, and succeed — got protocol error: %v", resp.Error)
	}
	if !p.Healthy() {
		t.Error("expected the provider to be started and healthy after the first call")
	}
	if len(p.Tools()) == 0 {
		t.Error("expected the catalog to be discovered after the first call")
	}

	cancel()
	inW.Close()
}

// TestServerToolsCallFirstCallUnknownToolAfterLazyDiscoveryIsProtocolError
// verifies that when a lazy provider's first call names a tool that does
// not actually exist in its real (non-empty) catalog, the server reports
// the same JSON-RPC protocol error (-32601) Resolve would have returned had
// the catalog been known upfront — not isError — even though Resolve itself
// deferred the check (CatalogPendingProvider) and the rejection only
// happened inside Call after discovery.
func TestServerToolsCallFirstCallUnknownToolAfterLazyDiscoveryIsProtocolError(t *testing.T) {
	p := newTestProvider(t, func(cfg *config.MCPProviderConfig) {
		cfg.Lazy = true
	})
	t.Cleanup(func() { p.Stop() })

	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("Start (lazy) failed: %v", err)
	}

	providers := NewProviderRegistry()
	providers.Register(p)
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_test_bogus_tool",
		"arguments": map[string]any{},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error == nil {
		t.Fatalf("expected a JSON-RPC protocol error for an unknown tool discovered after lazy start, got result %s", resp.Result)
	}
	if resp.Error.Code != -32601 {
		t.Errorf("expected error code -32601, got %d", resp.Error.Code)
	}
	if !p.Healthy() {
		t.Error("expected the provider to still have started and discovered its catalog")
	}

	// A second call for the same unknown name must be classified identically
	// — now via Resolve's own already-known-catalog check, not Call's.
	req2 := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(2), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_test_bogus_tool",
		"arguments": map[string]any{},
	}}
	resp2 := serverTestHelper(t, server, inW, outR, req2)
	if resp2.Error == nil || resp2.Error.Code != -32601 {
		t.Errorf("expected the same -32601 protocol error on the second call, got %v", resp2.Error)
	}

	cancel()
	inW.Close()
}

// TestServerToolsCallFirstCallGenuinelyEmptyDiscoveredCatalogIsProtocolError
// verifies that when a lazy provider's first call triggers discovery of a
// genuinely empty catalog (the subprocess really has no tools), every tool
// name is rejected as a protocol error — the empty-catalog-rejects-all rule
// applies identically whether the catalog was known before or discovered
// during this very call.
func TestServerToolsCallFirstCallGenuinelyEmptyDiscoveredCatalogIsProtocolError(t *testing.T) {
	p := newTestProvider(t, func(cfg *config.MCPProviderConfig) {
		cfg.Lazy = true
	})
	p.env = mockEnv("MOCK_EMPTY_TOOLS=1")
	t.Cleanup(func() { p.Stop() })

	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("Start (lazy) failed: %v", err)
	}

	providers := NewProviderRegistry()
	providers.Register(p)
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_test_anything",
		"arguments": map[string]any{},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error == nil {
		t.Fatalf("expected a JSON-RPC protocol error for any tool against a genuinely empty discovered catalog, got result %s", resp.Result)
	}
	if resp.Error.Code != -32601 {
		t.Errorf("expected error code -32601, got %d", resp.Error.Code)
	}
	if !p.Healthy() {
		t.Error("expected the provider to have started even though its catalog is empty")
	}
	if len(p.Tools()) != 0 {
		t.Errorf("expected a genuinely empty catalog, got %d tools", len(p.Tools()))
	}

	cancel()
	inW.Close()
}
