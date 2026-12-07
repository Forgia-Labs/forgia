// Command gateharness is a stand-in planning harness for the FD-012 gate end to
// end tests. It never contacts a model. Behavior is selected by variables:
//
//	GATE_MODE     "lifecycle" writes .forgia/fd/$GATE_FD/lifecycle.json directly
//	              (status $GATE_STATUS, default planned) in the working directory;
//	              "update" reads $GATE_FD through the authoring MCP tools and
//	              updates its goal to $GATE_GOAL with contract_update;
//	              "create" creates the FD $GATE_FD from the input-form contract in
//	              the file $GATE_CONTRACT with contract_create.
//	GATE_OUT      directory receiving evidence files (the tool catalog)
//
// The MCP config path is the first argument (profile args = ["{mcp_config}"]).
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "gateharness: "+msg)
	os.Exit(3)
}

func main() {
	_, _ = io.ReadAll(os.Stdin)
	fd := os.Getenv("GATE_FD")
	switch os.Getenv("GATE_MODE") {
	case "lifecycle":
		dir := filepath.Join(".forgia", "fd", fd)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fail(err.Error())
		}
		status := os.Getenv("GATE_STATUS")
		if status == "" {
			status = "planned"
		}
		body := `{"fd":"` + fd + `","history":[{"actor":{"kind":"agent","name":"gate-harness"},"at":"2026-12-05T10:00:00Z","contract_revision":"` +
			strings.Repeat("0", 64) + `","from":null,"to":"planned"}],"kind":"fd","schema":"forgia.lifecycle/v1","status":"` + status + `"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, "lifecycle.json"), []byte(body), 0o644); err != nil {
			fail(err.Error())
		}
	case "update", "create":
		drive(os.Getenv("GATE_MODE"), fd)
	default:
		fail("GATE_MODE must be lifecycle, update or create")
	}
	fmt.Println("gate harness done")
}

type rpc struct {
	in   *bufio.Scanner
	out  io.Writer
	next int
}

func (r *rpc) send(msg map[string]any) {
	b, _ := json.Marshal(msg)
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		fail("write to server: " + err.Error())
	}
}

func (r *rpc) call(method string, params any) map[string]any {
	r.next++
	id := r.next
	r.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	for r.in.Scan() {
		var m map[string]any
		if err := json.Unmarshal(r.in.Bytes(), &m); err != nil {
			fail("server wrote a non-JSON line")
		}
		if m["id"] == float64(id) {
			if m["error"] != nil {
				fail(fmt.Sprintf("%s: protocol error %v", method, m["error"]))
			}
			return m["result"].(map[string]any)
		}
	}
	fail("server closed stdout during " + method)
	return nil
}

func (r *rpc) tool(name string, args map[string]any) map[string]any {
	res := r.call("tools/call", map[string]any{"name": name, "arguments": args})
	var data map[string]any
	if err := json.Unmarshal([]byte(res["content"].([]any)[0].(map[string]any)["text"].(string)), &data); err != nil {
		fail(name + ": non-JSON content")
	}
	if isErr, _ := res["isError"].(bool); isErr {
		fail(fmt.Sprintf("%s failed: %v", name, data))
	}
	return data
}

func drive(mode, fd string) {
	if len(os.Args) < 2 {
		fail("the MCP config path is the first argument")
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		fail(err.Error())
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		fail("MCP config: " + err.Error())
	}
	srv, ok := cfg.MCPServers["forgia"]
	if !ok {
		fail("MCP config has no forgia server")
	}
	cmd := exec.Command(srv.Command, srv.Args...)
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		fail("start server: " + err.Error())
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	c := &rpc{in: sc, out: stdin}
	c.call("initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "gateharness", "version": "0"}})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	tools := c.call("tools/list", map[string]any{})
	var names []string
	for _, t := range tools["tools"].([]any) {
		names = append(names, t.(map[string]any)["name"].(string))
	}
	if out := os.Getenv("GATE_OUT"); out != "" {
		_ = os.WriteFile(filepath.Join(out, "tools"), []byte(strings.Join(names, "\n")), 0o644)
	}
	actor := map[string]any{"kind": "agent", "name": "gate-harness"}
	ref := map[string]any{"kind": "fd", "id": fd}
	switch mode {
	case "update":
		got := c.tool("forgia_vault_contract_get", ref)
		doc := got["contract"].(map[string]any)
		delete(doc, "markdown")
		delete(doc, "inputs")
		for _, g := range doc["guidelines"].([]any) {
			delete(g.(map[string]any), "sha256")
		}
		doc["goal"] = os.Getenv("GATE_GOAL")
		c.tool("forgia_vault_contract_update", map[string]any{"kind": "fd", "id": fd, "contract": doc,
			"expected_revision": got["contract_revision"], "actor": actor})
	case "create":
		b, err := os.ReadFile(os.Getenv("GATE_CONTRACT"))
		if err != nil {
			fail(err.Error())
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			fail("GATE_CONTRACT: " + err.Error())
		}
		c.tool("forgia_vault_contract_create", map[string]any{"kind": "fd", "id": fd, "contract": doc, "rationale": "Created by the gate harness.", "actor": actor})
	}
	_ = stdin.Close()
	_ = cmd.Wait()
}
