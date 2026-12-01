package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestStdioTransport_WriteAndReadRequest(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	writer := NewStdioTransport(nil, &buf)
	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "initialize"}

	if err := writer.WriteRequest(req); err != nil {
		t.Fatalf("WriteRequest: %v", err)
	}

	reader := NewStdioTransport(&buf, nil)
	got, err := reader.ReadRequest()
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}

	if string(got.ID) != "1" || got.Method != "initialize" || got.JSONRPC != jsonrpcVersion {
		t.Errorf("got %+v, want ID=1 Method=initialize", got)
	}
}

// TestStdioTransport_ReadRequestStringID verifies string request ids are
// preserved without loss or coercion — ids are not assumed to be numeric.
func TestStdioTransport_ReadRequestStringID(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	writer := NewStdioTransport(nil, &buf)
	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON("abc-123"), Method: "initialize"}

	if err := writer.WriteRequest(req); err != nil {
		t.Fatalf("WriteRequest: %v", err)
	}

	reader := NewStdioTransport(&buf, nil)
	got, err := reader.ReadRequest()
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	if string(got.ID) != `"abc-123"` {
		t.Errorf("expected string ID preserved as %q, got %s", `"abc-123"`, got.ID)
	}
}

// TestStdioTransport_ReadRequestNotification verifies a request with no "id"
// member is recognized as a notification.
func TestStdioTransport_ReadRequestNotification(t *testing.T) {
	t.Parallel()

	reader := NewStdioTransport(strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), nil)
	got, err := reader.ReadRequest()
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	if !got.IsNotification() {
		t.Error("expected request with no id to be a notification")
	}
}

func TestStdioTransport_WriteAndReadResponse(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	result := json.RawMessage(`{"ok":true}`)
	resp := jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idJSON(42), Result: result}

	writer := NewStdioTransport(nil, &buf)
	if err := writer.WriteResponse(resp); err != nil {
		t.Fatalf("WriteResponse: %v", err)
	}

	reader := NewStdioTransport(&buf, nil)
	got, err := reader.ReadResponse()
	if err != nil {
		t.Fatalf("ReadResponse: %v", err)
	}

	if string(got.ID) != "42" {
		t.Errorf("expected ID=42, got %v", got.ID)
	}
	if string(got.Result) != `{"ok":true}` {
		t.Errorf("expected result {\"ok\":true}, got %s", got.Result)
	}
}

func TestStdioTransport_ReadRequestRejectsOversized(t *testing.T) {
	t.Parallel()

	// Create a JSON payload larger than 10MB.
	// A JSON string of 11MB should exceed the limit.
	bigStr := `"` + strings.Repeat("x", maxRequestSize+1) + `"`
	reader := NewStdioTransport(strings.NewReader(bigStr), nil)

	_, err := reader.ReadRequest()
	if err == nil {
		t.Fatal("expected error for oversized request")
	}
	// io.LimitReader causes "unexpected EOF" when the decoder hits the limit.
	// The secondary check in readLimited catches "request too large" if the message
	// fits in the limit but exceeds maxRequestSize. Both are valid rejection paths.
	errStr := err.Error()
	if !strings.Contains(errStr, "request too large") && !strings.Contains(errStr, "unexpected EOF") {
		t.Errorf("expected 'request too large' or 'unexpected EOF' error, got: %v", err)
	}
}

func TestStdioTransport_ReadRequestAcceptsNormalSize(t *testing.T) {
	t.Parallel()

	req := jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "tools/list"}
	data, _ := json.Marshal(req)

	reader := NewStdioTransport(bytes.NewReader(data), nil)
	got, err := reader.ReadRequest()
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	if got.Method != "tools/list" {
		t.Errorf("expected method tools/list, got %s", got.Method)
	}
}

func TestStdioTransport_ReadRequestEOF(t *testing.T) {
	t.Parallel()

	reader := NewStdioTransport(strings.NewReader(""), nil)
	_, err := reader.ReadRequest()
	if err != io.EOF {
		t.Errorf("expected io.EOF, got %v", err)
	}
}

// TestNewStdioTransport_NilReaderAndWriter verifies NewStdioTransport does
// not panic when given a nil reader and/or writer, and that each behaves as
// an explicit one-way transport: a nil reader reads as an already-exhausted
// stream (io.EOF), a nil writer discards writes successfully. Regression for
// a json.NewDecoder(nil)/json.NewEncoder(nil) panic on first use.
func TestNewStdioTransport_NilReaderAndWriter(t *testing.T) {
	t.Parallel()

	readOnly := NewStdioTransport(strings.NewReader(""), nil)
	if err := readOnly.WriteResponse(jsonrpcResponse{JSONRPC: jsonrpcVersion, ID: idJSON(1)}); err != nil {
		t.Errorf("WriteResponse on nil writer should discard silently, got error: %v", err)
	}

	writeOnly := NewStdioTransport(nil, io.Discard)
	if _, err := writeOnly.ReadRequest(); err != io.EOF {
		t.Errorf("ReadRequest on nil reader should behave as exhausted stream (io.EOF), got: %v", err)
	}

	bothNil := NewStdioTransport(nil, nil)
	if _, err := bothNil.ReadRequest(); err != io.EOF {
		t.Errorf("ReadRequest on nil/nil transport should return io.EOF, got: %v", err)
	}
	if err := bothNil.WriteRequest(jsonrpcRequest{JSONRPC: jsonrpcVersion, ID: idJSON(1), Method: "ping"}); err != nil {
		t.Errorf("WriteRequest on nil/nil transport should discard silently, got error: %v", err)
	}
}

func TestStdioTransport_WriteNotification(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	transport := NewStdioTransport(nil, &buf)

	notif := jsonrpcNotification{
		JSONRPC: jsonrpcVersion,
		Method:  "notifications/initialized",
	}
	if err := transport.WriteNotification(notif); err != nil {
		t.Fatalf("WriteNotification: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["method"] != "notifications/initialized" {
		t.Errorf("expected method notifications/initialized, got %v", got["method"])
	}
}
