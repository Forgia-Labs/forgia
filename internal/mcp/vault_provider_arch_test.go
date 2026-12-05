package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

const archSystem = "name: Equipment Reservation Service\ndescription: Reserve shared equipment.\nactors: []\n# kept comment\nx_ext: {a: 1}\n"

const archContext = "name: reservations\nresponsibilities:\n  - own reservations\ninterfaces:\n  - with: api\n    protocol: http\n    contract: openapi.yaml\n    direction: inbound\n"

func toolDef(p *VaultProvider, name string) *ToolDefinition {
	for _, d := range p.Tools() {
		if d.Name == name {
			return &d
		}
	}
	return nil
}

func TestArchitectureToolSchemasAndModeScoping(t *testing.T) {
	t.Parallel()
	p, _ := initAuthoring(t)
	wantArgs := map[string][]string{
		"architecture_get":   {},
		"architecture_write": {"content", "expected_revision", "mode", "path"},
		"context_get":        {"name"},
		"context_write":      {"content", "expected_revision", "mode", "name"},
	}
	wantRequired := map[string][]string{
		"architecture_get":   nil,
		"architecture_write": {"path", "content", "expected_revision", "mode"},
		"context_get":        nil,
		"context_write":      {"name", "content", "expected_revision", "mode"},
	}
	for name, keys := range wantArgs {
		d := toolDef(p, name)
		if d == nil {
			t.Fatalf("%s is not registered", name)
		}
		props, _ := d.Parameters["properties"].(map[string]any)
		var got []string
		for k := range props {
			got = append(got, k)
		}
		if len(got) != len(keys) {
			t.Errorf("%s properties %v want %v", name, got, keys)
		}
		for _, k := range keys {
			if _, ok := props[k]; !ok {
				t.Errorf("%s lacks property %s", name, k)
			}
		}
		req, _ := d.Parameters["required"].([]string)
		if !reflect.DeepEqual(req, wantRequired[name]) {
			t.Errorf("%s required %v want %v", name, req, wantRequired[name])
		}
	}
	enum := toolDef(p, "architecture_write").Parameters["properties"].(map[string]any)["path"].(map[string]any)["enum"].([]string)
	if len(enum) != 6 || enum[0] != "architecture/constraints.yaml" {
		t.Errorf("path enum: %v", enum)
	}
	if got := toolDef(p, "architecture_get").Namespace; got != "vault" {
		t.Errorf("namespace %q", got)
	}

	// Ordinary mode neither lists nor serves them.
	o, _ := newProvider(t, ModeOrdinary)
	for name := range wantArgs {
		if toolDef(o, name) != nil {
			t.Errorf("ordinary mode registers %s", name)
		}
		if _, err := o.Call(context.Background(), name, nil); !errors.Is(err, ErrUnknownTool) {
			t.Errorf("ordinary %s: %v", name, err)
		}
	}
}

func TestArchitectureToolsRoundTripAndStrictArguments(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	got := mustOK(t, call(t, p, "architecture_get", map[string]any{}))
	arts := got["artifacts"].([]any)
	if len(arts) != 6 || got["conflict"] != false || len(got["legacy"].([]any)) != 0 {
		t.Fatalf("get: %v", got)
	}
	first := arts[0].(map[string]any)
	if first["path"] != "architecture/constraints.yaml" || first["state"] != "template" {
		t.Fatalf("first: %v", first)
	}
	var sysRev string
	for _, a := range arts {
		if m := a.(map[string]any); m["path"] == "architecture/system-context.yaml" {
			sysRev = m["revision"].(string)
		}
	}
	w := mustOK(t, call(t, p, "architecture_write", map[string]any{
		"path": "architecture/system-context.yaml", "content": archSystem, "expected_revision": sysRev, "mode": "initialize"}))
	disk, _ := os.ReadFile(filepath.Join(root, ".forgia/architecture/system-context.yaml"))
	if string(disk) != archSystem || w["revision"] != vault.Revision(disk) || w["created"] != false || w["path"] != "architecture/system-context.yaml" {
		t.Fatalf("write: %v", w)
	}

	// Strict arguments: unknown, mistyped, missing; nothing is written.
	before := vault.Revision(disk)
	good := map[string]any{"path": "architecture/system-context.yaml", "content": archSystem, "expected_revision": before, "mode": "update"}
	for name, mut := range map[string]func(map[string]any){
		"unknown arg":      func(m map[string]any) { m["force"] = true },
		"missing content":  func(m map[string]any) { delete(m, "content") },
		"missing mode":     func(m map[string]any) { delete(m, "mode") },
		"missing revision": func(m map[string]any) { delete(m, "expected_revision") },
		"mistyped content": func(m map[string]any) { m["content"] = 5 },
		"bad path":         func(m map[string]any) { m["path"] = "architecture/system.yaml" },
		"bad mode":         func(m map[string]any) { m["mode"] = "overwrite" },
	} {
		a := map[string]any{}
		for k, v := range good {
			a[k] = v
		}
		mut(a)
		wantErr(t, call(t, p, "architecture_write", a), "invalid_input")
		_ = name
	}
	wantErr(t, call(t, p, "architecture_get", map[string]any{"path": "x"}), "invalid_input")
	wantErr(t, call(t, p, "context_get", map[string]any{"name": 5}), "invalid_input")
	wantErr(t, call(t, p, "context_get", map[string]any{"name": ""}), "invalid_input")
	wantErr(t, call(t, p, "context_get", map[string]any{"nme": "x"}), "invalid_input")
	wantErr(t, call(t, p, "context_write", map[string]any{"name": "a", "content": "x", "expected_revision": "absent", "mode": "update", "extra": 1}), "invalid_input")
	stale := map[string]any{"path": "architecture/system-context.yaml", "content": archSystem + "# more\n", "expected_revision": strings.Repeat("a", 64), "mode": "update"}
	wantErr(t, call(t, p, "architecture_write", stale), "conflict")
	if b, _ := os.ReadFile(filepath.Join(root, ".forgia/architecture/system-context.yaml")); vault.Revision(b) != before {
		t.Fatal("refused request changed the file")
	}

	// Contexts, the structured envelope and authoring_context readback.
	wantNone := mustOK(t, call(t, p, "context_get", map[string]any{}))
	if len(wantNone["artifacts"].([]any)) != 0 {
		t.Fatalf("no contexts expected: %v", wantNone)
	}
	one := mustOK(t, call(t, p, "context_get", map[string]any{"name": "reservations"}))
	slot := one["artifacts"].([]any)[0].(map[string]any)
	if slot["state"] != "missing" || slot["revision"] != "absent" || slot["content"] != "" || slot["path"] != "contexts/reservations.yaml" {
		t.Fatalf("missing slot: %v", slot)
	}
	cw := mustOK(t, call(t, p, "context_write", map[string]any{"name": "reservations", "content": archContext, "expected_revision": "absent", "mode": "initialize"}))
	if cw["created"] != true || cw["path"] != "contexts/reservations.yaml" {
		t.Fatalf("context write: %v", cw)
	}
	all := mustOK(t, call(t, p, "context_get", map[string]any{}))
	c0 := all["artifacts"].([]any)[0].(map[string]any)
	if c0["content"] != archContext || c0["revision"] != cw["revision"] || c0["state"] != "authored" {
		t.Fatalf("context readback: %v", c0)
	}
	ac := mustOK(t, call(t, p, "authoring_context", map[string]any{"kind": "architecture"}))
	seen := map[string]string{}
	for _, d := range ac["documents"].([]any) {
		m := d.(map[string]any)
		seen[m["path"].(string)] = m["content"].(string)
	}
	if seen[".forgia/architecture/system-context.yaml"] != archSystem || seen[".forgia/contexts/reservations.yaml"] != archContext {
		t.Fatalf("authoring_context lacks current authored YAML: %v", keys(seen))
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestArchitectureToolFailureEnvelopeCarriesCodeOnly(t *testing.T) {
	t.Parallel()
	p, root := initAuthoring(t)
	if err := os.WriteFile(filepath.Join(root, ".forgia/guardrails/deny.toml"),
		[]byte("[read]\npatterns = [\".forgia/architecture/glossary.yaml\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := p.Call(context.Background(), "architecture_get", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	env := res.(map[string]any)
	text := env["content"].([]map[string]any)[0]["text"].(string)
	var d map[string]map[string]string
	if err := json.Unmarshal([]byte(text), &d); err != nil || env["isError"] != true || d["error"]["code"] != "policy_denied" {
		t.Fatalf("envelope: %v %v", env, err)
	}
}
