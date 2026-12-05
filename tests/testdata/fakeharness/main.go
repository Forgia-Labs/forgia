// Command fakeharness is a stand-in planning harness for the FD-010 end to end
// tests. It never contacts a model: it reads the temp MCP config it is given,
// starts the configured server exactly as written and drives the authoring
// tools over stdio.
//
// Behavior is selected by environment variables set by the test:
//
//	FAKE_OUT      directory receiving evidence files (required)
//	FAKE_MODE     "write" (default), "sleep" or "record"
//	FAKE_FIXTURE  file holding the YAML written to architecture/system-context.yaml
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	out := os.Getenv("FAKE_OUT")
	if out == "" {
		fmt.Fprintln(os.Stderr, "fakeharness: FAKE_OUT is required")
		os.Exit(2)
	}
	mode := os.Getenv("FAKE_MODE")
	if mode == "sleepchild" {
		writeFile(out, "child.pid", strconv.Itoa(os.Getpid()))
		time.Sleep(120 * time.Second)
		return
	}

	writeFile(out, "ran", "yes")
	writeFile(out, "harness.pid", strconv.Itoa(os.Getpid()))
	var anthropic []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(strings.ToUpper(kv), "ANTHROPIC_") {
			name, _, _ := strings.Cut(kv, "=")
			anthropic = append(anthropic, name)
		}
	}
	writeFile(out, "anthropic-env", strings.Join(anthropic, "\n"))
	writeFile(out, "argv", strings.Join(os.Args[1:], "\n"))
	prompt, _ := io.ReadAll(os.Stdin)
	writeFile(out, "prompt-bytes", strconv.Itoa(len(prompt)))

	claude := false
	cfgPath := ""
	for i, a := range os.Args[1:] {
		if a == "--mcp-config" && i+2 < len(os.Args) {
			cfgPath = os.Args[i+2]
			claude = true
		}
	}
	if cfgPath == "" {
		for _, a := range os.Args[1:] {
			if strings.HasSuffix(a, "mcp.json") {
				cfgPath = a
			}
		}
	}
	if cfgPath == "" {
		fail("no MCP config in argv")
	}
	writeFile(out, "mcp-config-path", cfgPath)
	if st, err := os.Stat(cfgPath); err != nil {
		fail("MCP config unreadable: " + err.Error())
	} else {
		writeFile(out, "mcp-config-mode", fmt.Sprintf("%o", st.Mode().Perm()))
	}

	switch mode {
	case "sleep":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "FAKE_MODE=sleepchild")
		if err := child.Start(); err != nil {
			fail("start child: " + err.Error())
		}
		time.Sleep(120 * time.Second)
		return
	case "record":
		// Nothing else: used to prove a harness was (not) launched.
	default:
		drive(out, cfgPath)
	}

	if claude {
		fmt.Println(`{"type":"result","is_error":false,"result":"fake harness done","session_id":"e2e"}`)
	} else {
		fmt.Println("fake harness done")
	}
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
			fail("server wrote a non-JSON line: " + r.in.Text())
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
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	var data map[string]any
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		fail(name + ": non-JSON content")
	}
	if isErr, _ := res["isError"].(bool); isErr {
		fail(fmt.Sprintf("%s failed: %v", name, data))
	}
	return data
}

func drive(out, cfgPath string) {
	raw, err := os.ReadFile(cfgPath)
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
	if !ok || len(cfg.MCPServers) != 1 {
		fail("MCP config must declare exactly the forgia server")
	}
	writeFile(out, "server-args", strings.Join(srv.Args, "\n"))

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

	c.call("initialize", map[string]any{
		"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "fakeharness", "version": "0"},
	})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	tools := c.call("tools/list", map[string]any{})
	var names []string
	for _, t := range tools["tools"].([]any) {
		names = append(names, t.(map[string]any)["name"].(string))
	}
	writeFile(out, "tools", strings.Join(names, "\n"))

	c.tool("forgia_vault_authoring_context", map[string]any{"kind": "architecture"})
	got := c.tool("forgia_vault_architecture_get", map[string]any{})
	const slot = "architecture/system-context.yaml"
	rev := ""
	for _, a := range got["artifacts"].([]any) {
		m := a.(map[string]any)
		if m["path"] == slot {
			if m["state"] != "template" {
				fail("slot is not an untouched template: " + fmt.Sprint(m["state"]))
			}
			rev = m["revision"].(string)
		}
	}
	if rev == "" {
		fail("slot not listed")
	}
	fixture, err := os.ReadFile(os.Getenv("FAKE_FIXTURE"))
	if err != nil {
		fail(err.Error())
	}
	w := c.tool("forgia_vault_architecture_write", map[string]any{
		"path": slot, "content": string(fixture), "expected_revision": rev, "mode": "initialize",
	})
	back := c.tool("forgia_vault_architecture_get", map[string]any{})
	for _, a := range back["artifacts"].([]any) {
		m := a.(map[string]any)
		if m["path"] == slot {
			sum := sha256.Sum256([]byte(m["content"].(string)))
			if m["content"] != string(fixture) || m["revision"] != w["revision"] || hex.EncodeToString(sum[:]) != m["revision"] {
				fail("read-back differs from what was written")
			}
		}
	}
	writeFile(out, "wrote-revision", w["revision"].(string))
	_ = stdin.Close()
	_ = cmd.Wait()
}

func writeFile(dir, name, content string) {
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "fakeharness:", err)
		os.Exit(2)
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "fakeharness:", msg)
	os.Exit(3)
}
