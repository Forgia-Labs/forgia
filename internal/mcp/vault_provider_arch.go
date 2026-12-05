package mcp

import (
	"context"

	"github.com/forgia-labs/forgia/internal/vault"
)

func (p *VaultProvider) artifacts() *vault.Artifacts {
	return vault.NewArtifacts(p.store, templateFS())
}

// callArchitectureGet returns all six architecture slots in lexical path order.
func (p *VaultProvider) callArchitectureGet(ctx context.Context, a args) (any, error) {
	if err := a.only(); err != nil {
		return nil, err
	}
	return p.artifacts().Architecture(ctx)
}

// callContextGet returns one named context slot, or every authored context.
func (p *VaultProvider) callContextGet(ctx context.Context, a args) (any, error) {
	if err := a.only("name"); err != nil {
		return nil, err
	}
	name := ""
	if a.has("name") {
		var err error
		if name, err = a.required("name"); err != nil {
			return nil, err
		}
	}
	return p.artifacts().Contexts(ctx, name)
}

type writeArgs struct{ content, revision, mode string }

func readWriteArgs(a args) (writeArgs, error) {
	var w writeArgs
	var err error
	if w.content, err = a.required("content"); err != nil {
		return w, err
	}
	if w.revision, err = a.required("expected_revision"); err != nil {
		return w, err
	}
	w.mode, err = a.required("mode")
	return w, err
}

func (p *VaultProvider) callArchitectureWrite(ctx context.Context, a args) (any, error) {
	if err := a.only("path", "content", "expected_revision", "mode"); err != nil {
		return nil, err
	}
	rel, err := a.required("path")
	if err != nil {
		return nil, err
	}
	w, err := readWriteArgs(a)
	if err != nil {
		return nil, err
	}
	return p.artifacts().WriteArchitecture(ctx, rel, w.content, w.revision, w.mode)
}

func (p *VaultProvider) callContextWrite(ctx context.Context, a args) (any, error) {
	if err := a.only("name", "content", "expected_revision", "mode"); err != nil {
		return nil, err
	}
	name, err := a.required("name")
	if err != nil {
		return nil, err
	}
	w, err := readWriteArgs(a)
	if err != nil {
		return nil, err
	}
	return p.artifacts().WriteContext(ctx, name, w.content, w.revision, w.mode)
}

func (p *VaultProvider) architectureTools() []ToolDefinition {
	rev := prop("string", `Current revision (lowercase SHA-256 of the exact stored bytes) or "absent" for a file that does not exist`)
	mode := enumProp("initialize creates an absent file or replaces an exact embedded template; update explicitly replaces authored content", "initialize", "update")
	content := prop("string", "Complete UTF-8 YAML mapping document, at most 1 MiB; stored byte for byte")
	return []ToolDefinition{
		tool("architecture_get", "Read the six canonical architecture YAML slots (relative to .forgia, lexical order) with revisions and template/authored state, plus legacy-data conflict",
			schema(map[string]any{})),
		tool("architecture_write", "Write one of the six canonical architecture YAML files under an expected revision; no other path is writable",
			schema(map[string]any{
				"path":    enumProp("Architecture file relative to .forgia", vault.ArchitecturePaths...),
				"content": content, "expected_revision": rev, "mode": mode,
			}, "path", "content", "expected_revision", "mode")),
		tool("context_get", "Read one bounded context (name) or every authored context (lexical order) from contexts/<name>.yaml with revisions and state",
			schema(map[string]any{"name": prop("string", "Optional context name, ^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$, at most 80 characters")})),
		tool("context_write", "Write contexts/<name>.yaml under an expected revision; the YAML name must equal the requested name",
			schema(map[string]any{
				"name":    prop("string", "Context name, ^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$, at most 80 characters"),
				"content": content, "expected_revision": rev, "mode": mode,
			}, "name", "content", "expected_revision", "mode")),
	}
}
