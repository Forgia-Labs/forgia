package mcp

import (
	"encoding/json"
	"fmt"
)

const jsonrpcVersion = "2.0"

// jsonrpcRequest represents a JSON-RPC 2.0 request or notification.
// ID is kept as raw JSON to preserve string and numeric identifiers without
// loss or coercion. A notification is a request with no "id" member at all
// (len(ID) == 0) — per JSON-RPC 2.0 it must never receive a response.
type jsonrpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  any             `json:"params,omitempty"`
}

// IsNotification reports whether the request has no "id" member.
func (r *jsonrpcRequest) IsNotification() bool {
	return len(r.ID) == 0
}

// jsonrpcResponse represents a JSON-RPC 2.0 response. ID echoes the request's
// raw JSON id (string or number) unchanged; see jsonrpcRequest.
type jsonrpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// jsonrpcNotification represents a JSON-RPC 2.0 notification (no response expected).
type jsonrpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Error implements the error interface for RPCError.
func (e *RPCError) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// nullID is used for responses where the request id could not be determined
// (e.g. a parse error before any id was read).
var nullID = json.RawMessage("null")

// numericID marshals an int64 into raw JSON. The subprocess client always
// generates numeric request ids.
func numericID(id int64) json.RawMessage {
	b, _ := json.Marshal(id)
	return b
}

// parseNumericID extracts an int64 from a response id, used to match pending
// client requests. Returns ok=false for missing, null, or non-numeric ids
// (e.g. a string id from an unexpected frame) — callers must skip, not fail.
func parseNumericID(raw json.RawMessage) (id int64, ok bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	if err := json.Unmarshal(raw, &id); err != nil {
		return 0, false
	}
	return id, true
}

// newRequest creates a new JSON-RPC 2.0 request with a numeric ID, method, and params.
func newRequest(id int64, method string, params any) jsonrpcRequest {
	return jsonrpcRequest{
		JSONRPC: jsonrpcVersion,
		ID:      numericID(id),
		Method:  method,
		Params:  params,
	}
}
