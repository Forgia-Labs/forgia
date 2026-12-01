package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// SkillDispatcher provides skill tool listing and execution for the MCP server.
// Defined in the mcp package to avoid an import cycle (skill imports mcp).
type SkillDispatcher interface {
	// MCPToolDefs returns tool definitions for all MCP-capable skills.
	MCPToolDefs() []ToolDefinition
	// GetAndExecute looks up a skill by name and executes it.
	// Returns (result, true, nil) if found and executed, (nil, false, nil) if not found.
	GetAndExecute(ctx context.Context, name string, params map[string]any) (any, bool, error)
}

// MCPServer reads JSON-RPC requests from stdin, dispatches to ProviderRegistry
// and SkillDispatcher, and writes responses to stdout.
type MCPServer struct {
	transport *StdioTransport
	providers *ProviderRegistry
	skills    SkillDispatcher
	version   string
	logger    *slog.Logger
}

// NewMCPServer creates a server that dispatches to the given registries.
// version is reported as serverInfo.version in the initialize response; an
// empty value falls back to "dev" rather than a hardcoded release string.
func NewMCPServer(transport *StdioTransport, providers *ProviderRegistry, skills SkillDispatcher, version string) *MCPServer {
	if version == "" {
		version = "dev"
	}
	return &MCPServer{
		transport: transport,
		providers: providers,
		skills:    skills,
		version:   version,
		logger:    slog.With("component", "mcp-server"),
	}
}

// Serve blocks until ctx is cancelled or stdin reaches EOF.
// It reads JSON-RPC requests and dispatches them to the appropriate handler.
func (s *MCPServer) Serve(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		req, err := s.transport.ReadRequest()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			// json.Decoder does not recover after a genuine parse error (truncated or
			// malformed JSON mid-stream): the underlying stream position is corrupted,
			// so a further read is not guaranteed to reach io.EOF — it can keep
			// returning the same syntax error forever. Report it once and stop, rather
			// than loop writing -32700 responses indefinitely.
			s.writeError(nil, -32700, "Parse error")
			return fmt.Errorf("mcp server: unrecoverable parse error: %w", err)
		}

		s.handleRequest(ctx, req)
	}
}

// handleRequest dispatches a single JSON-RPC request to the appropriate handler.
// Notifications (requests with no "id" member) never receive a response, per
// JSON-RPC 2.0 — for every method, known or unknown, checked first and
// unconditionally so no handler below can accidentally answer one. An
// absent id (notification) is distinct from a present id of the wrong MCP
// shape (null/bool/object/array): the latter is a request and is rejected
// as Invalid Request without executing any handler.
func (s *MCPServer) handleRequest(ctx context.Context, req *jsonrpcRequest) {
	if req.IsNotification() {
		return
	}

	if err := validateRequestShape(req); err != nil {
		// Echo null, not req.ID: an invalid request (wrong jsonrpc version, or
		// an id of the wrong MCP shape — null/bool/object/array) means the id
		// member itself cannot be trusted enough to correlate against; per
		// JSON-RPC 2.0, null is always a safe choice here.
		s.writeError(nil, -32600, "Invalid Request: "+err.Error())
		return
	}

	switch req.Method {
	case "initialize":
		s.handleInitialize(req)
	case "notifications/initialized":
		// Client lifecycle notification — unreachable here since it always
		// arrives with no id (see IsNotification above); kept for clarity.
	case "ping":
		s.writeResult(req.ID, map[string]any{})
	case "tools/list":
		s.handleToolsList(req)
	case "tools/call":
		s.handleToolsCall(ctx, req)
	default:
		s.writeError(req.ID, -32601, "Method not found")
	}
}

// validateRequestShape checks the JSON-RPC envelope and the MCP id
// constraint before any dispatch, so a malformed request never reaches a
// tool/skill handler. Only called for non-notifications (req.ID present);
// the absence of an id is handled separately and is not itself an error.
func validateRequestShape(req *jsonrpcRequest) error {
	if req.JSONRPC != jsonrpcVersion {
		return fmt.Errorf("unsupported jsonrpc version %q", req.JSONRPC)
	}
	if req.Method == "" {
		return fmt.Errorf("missing method")
	}
	return validateMCPID(req.ID)
}

// validateMCPID rejects ids that are not a JSON string or integer number —
// MCP 2024-11-05 forbids null, boolean, object, array, and non-integer
// numeric ids, even though plain JSON-RPC 2.0 would allow some of them.
//
// Numeric ids are checked on their exact literal text via json.Number, never
// by round-tripping through float64: float64 only has 53 bits of mantissa,
// so a large integer id (e.g. int64 max, 9223372036854775807) would lose
// precision and could be wrongly accepted or rejected, and a fraction could
// wrongly become "integer" after conversion back and forth.
func validateMCPID(id json.RawMessage) error {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return fmt.Errorf("empty id")
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return fmt.Errorf("invalid string id: %w", err)
		}
		return nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var num json.Number
		if err := json.Unmarshal(trimmed, &num); err != nil {
			return fmt.Errorf("invalid numeric id: %w", err)
		}
		if s := num.String(); strings.ContainsAny(s, ".eE") {
			return fmt.Errorf("id must be an integer, got %s", s)
		}
		return nil
	default:
		return fmt.Errorf("id must be a string or integer, got %s", trimmed)
	}
}

// handleInitialize returns server info and capabilities.
func (s *MCPServer) handleInitialize(req *jsonrpcRequest) {
	result := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo": map[string]any{
			"name":    "forgia",
			"version": s.version,
		},
	}
	s.writeResult(req.ID, result)
}

// handleToolsList returns merged tools from providers and skills. Every tool
// carries an inputSchema, defaulting to an empty object schema when a tool
// definition does not declare parameters.
func (s *MCPServer) handleToolsList(req *jsonrpcRequest) {
	var tools []map[string]any

	for _, t := range s.providers.AllTools() {
		tools = append(tools, toolListEntry(t))
	}

	if s.skills != nil {
		for _, t := range s.skills.MCPToolDefs() {
			tools = append(tools, toolListEntry(t))
		}
	}

	if tools == nil {
		tools = []map[string]any{}
	}

	s.writeResult(req.ID, map[string]any{"tools": tools})
}

// toolListEntry builds a tools/list entry, defaulting inputSchema to an
// object schema when the tool declares no parameters.
func toolListEntry(t ToolDefinition) map[string]any {
	schema := t.Parameters
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	return map[string]any{
		"name":        t.Name,
		"description": t.Description,
		"inputSchema": schema,
	}
}

// handleToolsCall dispatches a tool call to the appropriate skill or provider.
// Unknown tools (no skill claims it, no provider namespace/tool resolves) are
// JSON-RPC protocol errors. A known tool that fails during execution returns
// a CallToolResult with isError, per MCP 2024-11-05 — not a protocol error.
// A provider whose catalog was still pending at Resolve time (see
// CatalogPendingProvider) may only discover, inside Call itself, that the
// tool does not really exist; such an error is identified via
// errors.Is(err, ErrUnknownTool) and reported as the very same protocol
// error Resolve would have returned had the catalog been known upfront —
// not as isError — so an unknown tool is classified consistently regardless
// of when its catalog happened to become known. Results from providers
// marked via NativeMCPResultProvider are passed through unchanged (already
// a conformant CallToolResult envelope); all other results are wrapped as a
// single text content block.
func (s *MCPServer) handleToolsCall(ctx context.Context, req *jsonrpcRequest) {
	paramsBytes, err := json.Marshal(req.Params)
	if err != nil {
		s.writeError(req.ID, -32602, "Invalid params")
		return
	}

	var callParams struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(paramsBytes, &callParams); err != nil {
		s.writeError(req.ID, -32602, "Invalid params")
		return
	}

	// Log tool invocation: tool name + timestamp, NOT parameters (security requirement).
	s.logger.InfoContext(ctx, "tools/call", "tool", callParams.Name)

	// Skills take priority over providers.
	if s.skills != nil {
		result, found, err := s.skills.GetAndExecute(ctx, callParams.Name, callParams.Arguments)
		if found {
			if err != nil {
				s.writeResult(req.ID, executionErrorResult(err))
				return
			}
			s.writeResult(req.ID, wrapApplicationResult(result))
			return
		}
	}

	provider, toolName, err := s.providers.Resolve(callParams.Name)
	if err != nil {
		s.writeError(req.ID, -32601, fmt.Sprintf("unknown tool: %s", callParams.Name))
		return
	}

	result, err := provider.Call(ctx, toolName, callParams.Arguments)
	if err != nil {
		if errors.Is(err, ErrUnknownTool) {
			s.writeError(req.ID, -32601, fmt.Sprintf("unknown tool: %s", callParams.Name))
			return
		}
		s.writeResult(req.ID, executionErrorResult(err))
		return
	}

	if native, ok := provider.(NativeMCPResultProvider); ok && native.ReturnsMCPResult() {
		s.writeResult(req.ID, result)
		return
	}
	s.writeResult(req.ID, wrapApplicationResult(result))
}

// wrapApplicationResult envelopes an application-level result (from a skill
// or an in-process provider) as a CallToolResult with one text content block.
func wrapApplicationResult(result any) map[string]any {
	text, err := json.Marshal(result)
	if err != nil {
		text = []byte(fmt.Sprintf("%v", result))
	}
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": string(text)},
		},
	}
}

// executionErrorResult envelopes a known tool's execution failure as a
// CallToolResult with isError — distinct from a JSON-RPC protocol error.
func executionErrorResult(err error) map[string]any {
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": err.Error()},
		},
		"isError": true,
	}
}

// writeResult sends a successful JSON-RPC response, echoing the request id.
func (s *MCPServer) writeResult(id json.RawMessage, result any) {
	resultBytes, err := json.Marshal(result)
	if err != nil {
		s.writeError(id, -32603, "failed to marshal result")
		return
	}
	resp := jsonrpcResponse{
		JSONRPC: jsonrpcVersion,
		ID:      responseID(id),
		Result:  json.RawMessage(resultBytes),
	}
	if err := s.transport.WriteResponse(resp); err != nil {
		s.logger.Error("failed to write response", "error", err)
	}
}

// writeError sends a JSON-RPC error response, echoing the request id.
func (s *MCPServer) writeError(id json.RawMessage, code int, message string) {
	resp := jsonrpcResponse{
		JSONRPC: jsonrpcVersion,
		ID:      responseID(id),
		Error:   &RPCError{Code: code, Message: message},
	}
	if err := s.transport.WriteResponse(resp); err != nil {
		s.logger.Error("failed to write error response", "error", err)
	}
}

// responseID normalizes a possibly-nil/empty request id into a JSON null,
// used when the id could not be determined (e.g. a parse error).
func responseID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return nullID
	}
	return id
}
