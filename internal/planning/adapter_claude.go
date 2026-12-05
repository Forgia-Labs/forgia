package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// claudeToolPrefix is the MCP server name used in the temp config; Claude
// Code names MCP tools mcp__<server>__<tool>.
const claudeToolPrefix = "mcp__forgia__"

// claudeArgs builds the fixed-order argv (without the command). The empty
// string after --tools is its own element; each allowed tool is one element.
// There is no permission-bypass flag, no fallback model and no free-form flag.
func claudeArgs(model, mcpConfigPath string, toolNames []string) []string {
	args := []string{
		"--print", "--input-format", "text", "--output-format", "json",
		"--model", model,
		"--setting-sources", "user",
		"--permission-mode", "manual", "--permission-prompts", "none",
		"--tools", "",
		"--strict-mcp-config", "--mcp-config", mcpConfigPath,
		"--allowedTools",
	}
	for _, n := range toolNames {
		args = append(args, claudeToolPrefix+n)
	}
	return append(args, "--disable-slash-commands", "--no-session-persistence")
}

// claudeResult is the parsed terminal JSON of the claude adapter.
type claudeResult struct {
	Result    string
	SessionID string
	Model     string
	IsError   bool
}

// parseClaudeOutput parses the terminal JSON object. A JSON array (event
// list) is accepted when its last "result" element is the terminal object.
func parseClaudeOutput(stdout []byte) (claudeResult, error) {
	data := bytes.TrimSpace(stdout)
	if len(data) == 0 {
		return claudeResult{}, errors.New("harness produced no terminal JSON result")
	}
	if data[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return claudeResult{}, fmt.Errorf("malformed harness JSON: %w", err)
		}
		data = nil
		for i := len(items) - 1; i >= 0; i-- {
			var probe struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(items[i], &probe) == nil && probe.Type == "result" {
				data = items[i]
				break
			}
		}
		if data == nil {
			return claudeResult{}, errors.New("harness JSON has no terminal result object")
		}
	}
	var raw struct {
		Type       string                     `json:"type"`
		IsError    *bool                      `json:"is_error"`
		Result     *string                    `json:"result"`
		SessionID  string                     `json:"session_id"`
		Model      string                     `json:"model"`
		ModelUsage map[string]json.RawMessage `json:"modelUsage"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return claudeResult{}, fmt.Errorf("malformed harness JSON: %w", err)
	}
	if raw.Type != "" && raw.Type != "result" {
		return claudeResult{}, fmt.Errorf("harness JSON is not a result object (type %q)", raw.Type)
	}
	if raw.IsError == nil && raw.Result == nil {
		return claudeResult{}, errors.New("harness JSON has neither is_error nor result")
	}
	out := claudeResult{SessionID: raw.SessionID, Model: raw.Model}
	if raw.IsError != nil {
		out.IsError = *raw.IsError
	}
	if raw.Result != nil {
		out.Result = strings.TrimSpace(*raw.Result)
	}
	if out.Model == "" && len(raw.ModelUsage) > 0 {
		names := make([]string, 0, len(raw.ModelUsage))
		for k := range raw.ModelUsage {
			names = append(names, k)
		}
		sort.Strings(names)
		out.Model = strings.Join(names, ",")
	}
	return out, nil
}
