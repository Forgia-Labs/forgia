package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// errExecutionFailed simulates a known tool failing during execution,
// distinct from an unknown-tool protocol error.
var errExecutionFailed = errors.New("execution failed")

// idJSON marshals a request/response id (string or number) into raw JSON,
// shared by every test file in this package that builds jsonrpcRequest or
// jsonrpcResponse literals.
func idJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// mockSkillDispatcher implements SkillDispatcher for testing.
type mockSkillDispatcher struct {
	tools    []ToolDefinition
	execFn   func(ctx context.Context, name string, params map[string]any) (any, bool, error)
}

func (m *mockSkillDispatcher) MCPToolDefs() []ToolDefinition {
	return m.tools
}

func (m *mockSkillDispatcher) GetAndExecute(ctx context.Context, name string, params map[string]any) (any, bool, error) {
	if m.execFn != nil {
		return m.execFn(ctx, name, params)
	}
	return nil, false, nil
}

// serverTestHelper sends a request to the server and reads the response.
func serverTestHelper(t *testing.T, _ *MCPServer, in *io.PipeWriter, out *io.PipeReader, req jsonrpcRequest) jsonrpcResponse {
	t.Helper()

	enc := json.NewEncoder(in)
	dec := json.NewDecoder(out)

	if err := enc.Encode(req); err != nil {
		t.Fatalf("encode request: %v", err)
	}

	var resp jsonrpcResponse
	if err := dec.Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func newTestServer(providers *ProviderRegistry, skills SkillDispatcher) (*MCPServer, *io.PipeWriter, *io.PipeReader) {
	inR, inW := io.Pipe()   // test writes → server reads
	outR, outW := io.Pipe() // server writes → test reads

	transport := NewStdioTransport(inR, outW)
	server := NewMCPServer(transport, providers, skills, "test")

	return server, inW, outR
}

func TestMCPServer_Initialize(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "initialize"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}
	if string(resp.ID) != "1" {
		t.Fatalf("expected ID=1, got %s", resp.ID)
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}

	serverInfo, ok := result["serverInfo"].(map[string]any)
	if !ok {
		t.Fatal("missing serverInfo in response")
	}
	if serverInfo["name"] != "forgia" {
		t.Errorf("expected server name 'forgia', got %v", serverInfo["name"])
	}
	if serverInfo["version"] != "test" {
		t.Errorf("expected server version 'test' (from build), got %v", serverInfo["version"])
	}

	cancel()
	inW.Close()
}

// TestMCPServer_InitializeStringID verifies string request ids are preserved
// in the response without loss or coercion to a number.
func TestMCPServer_InitializeStringID(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON("req-abc"), Method: "initialize"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}
	if string(resp.ID) != `"req-abc"` {
		t.Fatalf("expected string ID preserved, got %s", resp.ID)
	}

	cancel()
	inW.Close()
}

// TestMCPServer_Ping verifies ping returns an empty result object.
func TestMCPServer_Ping(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "ping"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}
	if string(resp.Result) != "{}" {
		t.Errorf("expected ping result {}, got %s", resp.Result)
	}

	cancel()
	inW.Close()
}

// TestMCPServer_NotificationsGetNoResponse verifies that a notification
// (no "id" member), even for an unrecognized method, never receives a
// response — the server moves on to process the next request on the stream.
func TestMCPServer_NotificationsGetNoResponse(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	enc := json.NewEncoder(inW)
	dec := json.NewDecoder(outR)

	// Unrecognized notification method — must not produce a response.
	if err := enc.Encode(map[string]any{"jsonrpc": jsonrpcVersion, "method": "notifications/unknown"}); err != nil {
		t.Fatalf("encode notification: %v", err)
	}
	// Follow with a real request — its response must be the first thing read.
	if err := enc.Encode(jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(9), Method: "ping"}); err != nil {
		t.Fatalf("encode request: %v", err)
	}

	var resp jsonrpcResponse
	if err := dec.Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if string(resp.ID) != "9" {
		t.Fatalf("expected response for ping (id=9) with no reply to the notification, got id=%s", resp.ID)
	}

	cancel()
	inW.Close()
}

// TestMCPServer_NotificationKnownMethodsGetNoResponse verifies that a
// notification (no "id" member) for every known method — including
// initialize, ping, tools/list, and tools/call — never receives a response.
// A following real request's response must be the first thing read.
func TestMCPServer_NotificationKnownMethodsGetNoResponse(t *testing.T) {
	t.Parallel()

	for _, method := range []string{"initialize", "ping", "tools/list", "tools/call"} {
		method := method
		t.Run(method, func(t *testing.T) {
			t.Parallel()

			providers := NewProviderRegistry()
			server, inW, outR := newTestServer(providers, nil)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			go server.Serve(ctx)

			enc := json.NewEncoder(inW)
			dec := json.NewDecoder(outR)

			notification := map[string]any{"jsonrpc": jsonrpcVersion, "method": method}
			if method == "tools/call" {
				notification["params"] = map[string]any{"name": "forgia_code_x", "arguments": map[string]any{}}
			}
			if err := enc.Encode(notification); err != nil {
				t.Fatalf("encode notification: %v", err)
			}
			if err := enc.Encode(jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(99), Method: "ping"}); err != nil {
				t.Fatalf("encode marker request: %v", err)
			}

			var resp jsonrpcResponse
			if err := dec.Decode(&resp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if string(resp.ID) != "99" {
				t.Fatalf("notification for method %q got a response instead of being suppressed (marker id=99 expected, got id=%s)", method, resp.ID)
			}

			cancel()
			inW.Close()
		})
	}
}

// TestMCPServer_InvalidRequestShapeRejectedWithoutExecution verifies that a
// request with an unsupported jsonrpc version, or an id that is not a
// string or integer (null, bool, object, array — all forbidden by MCP even
// though some are valid plain JSON-RPC 2.0), is rejected as Invalid Request
// before any tool is invoked.
func TestMCPServer_InvalidRequestShapeRejectedWithoutExecution(t *testing.T) {
	t.Parallel()

	toolCallParams := map[string]any{
		"name":      "forgia_code_search_graph",
		"arguments": map[string]any{},
	}
	cases := []struct {
		name string
		raw  map[string]any
	}{
		{"wrong jsonrpc version", map[string]any{"jsonrpc": "1.0", "id": 1, "method": "tools/call", "params": toolCallParams}},
		// "id":null is still a present member (len > 0 as raw JSON), so it is a
		// request, not a notification, and must get an error response.
		{"null id", map[string]any{"jsonrpc": jsonrpcVersion, "id": nil, "method": "tools/call", "params": toolCallParams}},
		{"bool id", map[string]any{"jsonrpc": jsonrpcVersion, "id": true, "method": "tools/call", "params": toolCallParams}},
		{"object id", map[string]any{"jsonrpc": jsonrpcVersion, "id": map[string]any{}, "method": "tools/call", "params": toolCallParams}},
		{"array id", map[string]any{"jsonrpc": jsonrpcVersion, "id": []any{1}, "method": "tools/call", "params": toolCallParams}},
		{"non-integer numeric id", map[string]any{"jsonrpc": jsonrpcVersion, "id": 1.5, "method": "tools/call", "params": toolCallParams}},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			called := false
			providers := NewProviderRegistry()
			providers.Register(&mockProvider{
				name:    "code",
				healthy: true,
				callFn: func(_ context.Context, _ string, _ map[string]any) (any, error) {
					called = true
					return "should not be called", nil
				},
			})

			server, inW, outR := newTestServer(providers, nil)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			go server.Serve(ctx)

			enc := json.NewEncoder(inW)
			if err := enc.Encode(tc.raw); err != nil {
				t.Fatalf("encode request: %v", err)
			}

			dec := json.NewDecoder(outR)
			var resp jsonrpcResponse
			if err := dec.Decode(&resp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if resp.Error == nil {
				t.Fatalf("expected Invalid Request error, got result %s", resp.Result)
			}
			if resp.Error.Code != -32600 {
				t.Errorf("expected error code -32600, got %d", resp.Error.Code)
			}
			if string(resp.ID) != "null" {
				t.Errorf("expected null id in the error response (the request's own id, possibly invalid, must not be echoed back), got %s", resp.ID)
			}
			if called {
				t.Error("tool must not be invoked for an invalid request")
			}

			cancel()
			inW.Close()
		})
	}
}

// TestMCPServer_ValidLargeIntegerID verifies a large integer id (beyond
// float64's 53-bit mantissa) is accepted exactly, without any float64
// round-trip that could lose precision and wrongly reject it.
func TestMCPServer_ValidLargeIntegerID(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	const largeID = "9223372036854775807" // int64 max
	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: json.RawMessage(largeID), Method: "ping"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error for a large but valid integer id: %v", resp.Error)
	}
	if string(resp.ID) != largeID {
		t.Errorf("expected id %s preserved exactly, got %s", largeID, resp.ID)
	}

	cancel()
	inW.Close()
}

func TestMCPServer_ToolsList(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	providers.Register(&mockProvider{
		name:    "code",
		healthy: true,
		tools: []ToolDefinition{
			{Name: "search_graph", Namespace: "code", Description: "Search the graph"},
		},
	})

	skills := &mockSkillDispatcher{
		tools: []ToolDefinition{
			{Name: "forgia_blast_radius", Description: "Blast radius analysis"},
		},
	}

	server, inW, outR := newTestServer(providers, skills)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(2), Method: "tools/list"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	var result struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if len(result.Tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(result.Tools))
	}

	names := make(map[string]bool)
	for _, tool := range result.Tools {
		names[tool.Name] = true
		if tool.InputSchema == nil {
			t.Errorf("tool %q missing inputSchema", tool.Name)
		}
	}
	if !names["forgia_code_search_graph"] {
		t.Error("missing provider tool forgia_code_search_graph")
	}
	if !names["forgia_blast_radius"] {
		t.Error("missing skill tool forgia_blast_radius")
	}

	cancel()
	inW.Close()
}

// TestMCPServer_ToolsListDefaultSchema verifies tools without declared
// Parameters still expose an object inputSchema by default.
func TestMCPServer_ToolsListDefaultSchema(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	providers.Register(&mockProvider{
		name:    "code",
		healthy: true,
		tools: []ToolDefinition{
			{Name: "no_schema", Namespace: "code", Description: "No declared schema"},
		},
	})

	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/list"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	var result struct {
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(result.Tools) != 1 {
		t.Fatalf("expected 1 tool, got %d", len(result.Tools))
	}
	if result.Tools[0].InputSchema["type"] != "object" {
		t.Errorf("expected default inputSchema type 'object', got %v", result.Tools[0].InputSchema)
	}

	cancel()
	inW.Close()
}

func TestMCPServer_ToolsCallProvider(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	providers.Register(&mockProvider{
		name:    "code",
		healthy: true,
		tools: []ToolDefinition{
			{Name: "search_graph", Namespace: "code", Description: "Search the graph"},
		},
		callFn: func(_ context.Context, tool string, params map[string]any) (any, error) {
			return map[string]any{"tool": tool, "called": true}, nil
		},
	})

	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	callParams := map[string]any{
		"name":      "forgia_code_search_graph",
		"arguments": map[string]any{"query": "test"},
	}
	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(3), Method: "tools/call", Params: callParams}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	// Application-level provider results are wrapped as CallToolResult with
	// a single text content block carrying the JSON-encoded application data.
	result := decodeWrappedTextResult(t, resp.Result)
	if result["tool"] != "search_graph" {
		t.Errorf("expected tool 'search_graph', got %v", result["tool"])
	}
	if result["called"] != true {
		t.Error("expected called=true")
	}

	cancel()
	inW.Close()
}

// decodeWrappedTextResult unwraps a CallToolResult produced by
// wrapApplicationResult: {"content":[{"type":"text","text":"<json>"}]}.
func decodeWrappedTextResult(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()

	var envelope struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("unmarshal CallToolResult envelope: %v", err)
	}
	if envelope.IsError {
		t.Fatalf("unexpected isError=true in envelope: %s", raw)
	}
	if len(envelope.Content) != 1 || envelope.Content[0].Type != "text" {
		t.Fatalf("expected single text content block, got %+v", envelope.Content)
	}

	var result map[string]any
	if err := json.Unmarshal([]byte(envelope.Content[0].Text), &result); err != nil {
		t.Fatalf("unmarshal application result from text content: %v", err)
	}
	return result
}

// TestMCPServer_ToolsCallNativeProviderPreservesEnvelope verifies that a
// provider marked via NativeMCPResultProvider has its result passed through
// unchanged — no re-wrapping into a text content block.
func TestMCPServer_ToolsCallNativeProviderPreservesEnvelope(t *testing.T) {
	t.Parallel()

	nativeResult := map[string]any{
		"content": []any{map[string]any{"type": "text", "text": "native text"}},
	}
	providers := NewProviderRegistry()
	providers.Register(&nativeMockProvider{
		mockProvider: mockProvider{
			name:    "code",
			healthy: true,
			tools: []ToolDefinition{
				{Name: "search_graph", Namespace: "code", Description: "Search the graph"},
			},
			callFn: func(_ context.Context, _ string, _ map[string]any) (any, error) {
				return nativeResult, nil
			},
		},
	})

	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_code_search_graph",
		"arguments": map[string]any{},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("expected native content envelope preserved, got %v", result)
	}
	first, _ := content[0].(map[string]any)
	if first["text"] != "native text" {
		t.Errorf("expected native envelope preserved unchanged, got %v", result)
	}

	cancel()
	inW.Close()
}

// TestMCPServer_ToolsCallExecutionErrorIsError verifies a known tool that
// fails during execution returns a CallToolResult with isError, not a
// JSON-RPC protocol error.
func TestMCPServer_ToolsCallExecutionErrorIsError(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	providers.Register(&mockProvider{
		name:    "code",
		healthy: true,
		tools: []ToolDefinition{
			{Name: "search_graph", Namespace: "code", Description: "Search the graph"},
		},
		callFn: func(_ context.Context, _ string, _ map[string]any) (any, error) {
			return nil, errExecutionFailed
		},
	})

	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_code_search_graph",
		"arguments": map[string]any{},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("expected no JSON-RPC error for a known tool's execution failure, got: %v", resp.Error)
	}

	var envelope struct {
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(resp.Result, &envelope); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !envelope.IsError {
		t.Error("expected isError=true for execution failure")
	}

	cancel()
	inW.Close()
}

// TestMCPServer_ToolsCallUnknownToolIsProtocolError verifies an unknown tool
// (no skill, no resolvable provider) is a JSON-RPC protocol error, distinct
// from an execution failure.
func TestMCPServer_ToolsCallUnknownToolIsProtocolError(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_code_nonexistent",
		"arguments": map[string]any{},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error == nil {
		t.Fatal("expected JSON-RPC protocol error for unknown tool")
	}
	if resp.Error.Code != -32601 {
		t.Errorf("expected error code -32601, got %d", resp.Error.Code)
	}

	cancel()
	inW.Close()
}

// TestMCPServer_ToolsCallUnknownToolInRegisteredNamespaceIsProtocolError
// verifies that a tool name not present in a provider's declared catalog is
// a protocol error (unknown tool), even though its namespace is registered
// and healthy — distinct from an execution failure of a real tool. The
// provider's Call must never be invoked for a tool outside its catalog.
func TestMCPServer_ToolsCallUnknownToolInRegisteredNamespaceIsProtocolError(t *testing.T) {
	t.Parallel()

	called := false
	providers := NewProviderRegistry()
	providers.Register(&mockProvider{
		name:    "code",
		healthy: true,
		tools: []ToolDefinition{
			{Name: "search_graph", Namespace: "code", Description: "Search the graph"},
		},
		callFn: func(_ context.Context, _ string, _ map[string]any) (any, error) {
			called = true
			return "should not be called", nil
		},
	})

	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_code_bogus_tool",
		"arguments": map[string]any{},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error == nil {
		t.Fatal("expected JSON-RPC protocol error for a tool outside the provider's catalog")
	}
	if resp.Error.Code != -32601 {
		t.Errorf("expected error code -32601, got %d", resp.Error.Code)
	}
	if called {
		t.Error("provider.Call must not be invoked for an unknown tool in its own namespace")
	}

	cancel()
	inW.Close()
}

// TestMCPServer_ToolsCallGenuinelyEmptyCatalogRejectsUnknownName verifies
// that a provider which is not catalog-pending (no lazy discovery in
// progress — it simply never implements CatalogPendingProvider) and
// declares zero tools rejects every tool name as unknown. An empty catalog
// must not be treated as permission to call anything, and provider.Call
// must never be invoked.
func TestMCPServer_ToolsCallGenuinelyEmptyCatalogRejectsUnknownName(t *testing.T) {
	t.Parallel()

	called := false
	providers := NewProviderRegistry()
	providers.Register(&mockProvider{
		name:    "code",
		healthy: true,
		// No tools declared, and mockProvider does not implement
		// CatalogPendingProvider — genuinely empty, not pending discovery.
		callFn: func(_ context.Context, _ string, _ map[string]any) (any, error) {
			called = true
			return "should not be called", nil
		},
	})

	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/call", Params: map[string]any{
		"name":      "forgia_code_anything",
		"arguments": map[string]any{},
	}}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error == nil {
		t.Fatal("expected a protocol error for an unknown name against a genuinely empty catalog")
	}
	if resp.Error.Code != -32601 {
		t.Errorf("expected error code -32601, got %d", resp.Error.Code)
	}
	if called {
		t.Error("provider.Call must not be invoked against a genuinely empty catalog")
	}

	cancel()
	inW.Close()
}

func TestMCPServer_ToolsCallSkill(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	skills := &mockSkillDispatcher{
		execFn: func(_ context.Context, name string, params map[string]any) (any, bool, error) {
			if name == "forgia_blast_radius" {
				return map[string]any{"skill": name, "executed": true}, true, nil
			}
			return nil, false, nil
		},
	}

	server, inW, outR := newTestServer(providers, skills)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	callParams := map[string]any{
		"name":      "forgia_blast_radius",
		"arguments": map[string]any{},
	}
	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(4), Method: "tools/call", Params: callParams}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	result := decodeWrappedTextResult(t, resp.Result)
	if result["skill"] != "forgia_blast_radius" {
		t.Errorf("expected skill 'forgia_blast_radius', got %v", result["skill"])
	}

	cancel()
	inW.Close()
}

func TestMCPServer_UnknownMethod(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(5), Method: "unknown/method"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error == nil {
		t.Fatal("expected error for unknown method")
	}
	if resp.Error.Code != -32601 {
		t.Errorf("expected error code -32601, got %d", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, "Method not found") {
		t.Errorf("expected 'Method not found', got %q", resp.Error.Message)
	}

	cancel()
	inW.Close()
}

func TestMCPServer_MalformedJSON(t *testing.T) {
	t.Parallel()

	// Send malformed JSON — server should return parse error, not crash.
	providers := NewProviderRegistry()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	transport := NewStdioTransport(inR, outW)
	server := NewMCPServer(transport, providers, nil, "test")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	// Send malformed JSON then close stdin.
	go func() {
		inW.Write([]byte("{invalid json}\n"))
		inW.Close()
	}()

	dec := json.NewDecoder(outR)

	// Should get a parse error response.
	var errResp jsonrpcResponse
	if err := dec.Decode(&errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp.Error == nil {
		t.Fatal("expected parse error response")
	}
	if errResp.Error.Code != -32700 {
		t.Errorf("expected error code -32700, got %d", errResp.Error.Code)
	}
}

// TestMCPServer_MalformedJSONTerminatesBoundedly verifies that after a fatal
// json.Decoder syntax error, Serve returns within a bounded time instead of
// looping forever writing parse-error responses (the decoder's position is
// corrupted and a further read is not guaranteed to reach io.EOF).
func TestMCPServer_MalformedJSONTerminatesBoundedly(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	transport := NewStdioTransport(inR, outW)
	server := NewMCPServer(transport, providers, nil, "test")

	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(context.Background()) }()

	// Drain the error response so WriteResponse never blocks on an unread pipe.
	go func() {
		dec := json.NewDecoder(outR)
		for {
			var resp jsonrpcResponse
			if dec.Decode(&resp) != nil {
				return
			}
		}
	}()

	go func() {
		inW.Write([]byte("{not valid json at all"))
	}()

	select {
	case err := <-serveDone:
		if err == nil {
			t.Error("expected a non-nil error terminating Serve after a fatal parse error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not terminate within 2s after a fatal parse error — unbounded loop")
	}

	inW.Close()
}

func TestMCPServer_StdinEOF(t *testing.T) {
	t.Parallel()

	// Server should exit cleanly on stdin EOF.
	input := bytes.NewReader(nil) // empty → immediate EOF
	var output bytes.Buffer

	transport := NewStdioTransport(input, &output)
	providers := NewProviderRegistry()
	server := NewMCPServer(transport, providers, nil, "test")

	err := server.Serve(context.Background())
	if err != nil {
		t.Fatalf("expected nil error on EOF, got: %v", err)
	}
}

func TestMCPServer_ToolsListEmpty(t *testing.T) {
	t.Parallel()

	providers := NewProviderRegistry()
	server, inW, outR := newTestServer(providers, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.Serve(ctx)

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/list"}
	resp := serverTestHelper(t, server, inW, outR, req)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	var result struct {
		Tools []any `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.Tools == nil {
		t.Error("tools should be empty array, not null")
	}
	if len(result.Tools) != 0 {
		t.Errorf("expected 0 tools, got %d", len(result.Tools))
	}

	cancel()
	inW.Close()
}
