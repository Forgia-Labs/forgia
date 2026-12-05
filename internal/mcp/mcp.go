// Package mcp implements the Model Context Protocol integration.
// Forgia acts as both MCP server (serving Claude) and MCP client (chaining to providers).
package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
)

// ErrUnknownTool is returned by ToolProvider.Call when a provider discovers,
// only after it has already started (e.g. a lazy subprocess provider whose
// catalog was pending when Resolve ran), that the requested tool does not
// exist in its real catalog. The server classifies an error matching this
// sentinel (via errors.Is, so implementations should wrap it with %w) as the
// same JSON-RPC protocol error Resolve would have returned had the catalog
// been known in advance — not as an execution failure (isError) — so an
// unknown tool is reported consistently regardless of when its catalog
// happened to become known.
var ErrUnknownTool = errors.New("unknown tool")

// ToolProvider abstracts any external tool source (MCP server, API, in-process).
type ToolProvider interface {
	// Name returns the provider identifier.
	Name() string

	// Tools returns the tool definitions this provider exposes.
	Tools() []ToolDefinition

	// Call invokes a tool and returns the result.
	Call(ctx context.Context, tool string, params map[string]any) (any, error)

	// Start initializes the provider (spawn subprocess, connect API).
	Start(ctx context.Context) error

	// Stop gracefully shuts down the provider.
	Stop() error

	// Healthy returns true if the provider is ready.
	Healthy() bool
}

// NativeMCPResultProvider marks providers whose Call results are already a
// conformant MCP CallToolResult envelope (content/isError) produced upstream
// (e.g. a subprocess MCP server). The server uses this explicit marker to
// pass such results through unchanged instead of re-wrapping them; it never
// infers this from the shape of the result (no "content" key heuristics).
type NativeMCPResultProvider interface {
	ReturnsMCPResult() bool
}

// CatalogPendingProvider marks a provider whose tool catalog is not yet
// known — e.g. a lazy subprocess provider before its first Start/discovery —
// as distinct from a provider that has already started and genuinely has no
// tools. Resolve uses this explicit signal to defer the catalog check for
// such a provider to Call() itself, which performs the real discovery and
// validates against it before executing. This is not a general allowance to
// call arbitrary names: once a provider's catalog is known (CatalogPending
// returns false, including for a provider that never implements this
// interface), Resolve validates against it like any other provider, and an
// empty catalog still rejects every name.
type CatalogPendingProvider interface {
	CatalogPending() bool
}

// ToolDefinition describes a tool exposed by a provider.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Namespace   string         `json:"-"` // prefix when re-exposed (e.g., "forgia_code_")
}

// ProviderRegistry manages multiple ToolProviders with namespace routing.
// Thread-safe — MCP server handles concurrent tool calls.
type ProviderRegistry struct {
	providers map[string]ToolProvider
	mu        sync.RWMutex
}

// NewProviderRegistry creates an empty registry.
func NewProviderRegistry() *ProviderRegistry {
	return &ProviderRegistry{
		providers: make(map[string]ToolProvider),
	}
}

// Register adds a provider to the registry.
func (r *ProviderRegistry) Register(p ToolProvider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[p.Name()] = p
}

// AllTools returns merged tool list from all providers with namespace prefix.
func (r *ProviderRegistry) AllTools() []ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var tools []ToolDefinition
	for _, p := range r.providers {
		if !p.Healthy() {
			continue
		}
		for _, t := range p.Tools() {
			t.Name = ToolName(t.Namespace, t.Name)
			tools = append(tools, t)
		}
	}
	return tools
}

// StopAll stops all registered providers. Called during graceful shutdown.
// Logs errors but does not fail — best-effort cleanup.
func (r *ProviderRegistry) StopAll() {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for name, p := range r.providers {
		if err := p.Stop(); err != nil {
			slog.Error("provider stop error", "provider", name, "error", err)
		}
	}
}

// Call routes a namespaced tool call to the right provider.
// Parses "forgia_code_search_graph" → provider="code", tool="search_graph".
func (r *ProviderRegistry) Call(ctx context.Context, tool string, params map[string]any) (any, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	namespace, toolName, err := parseNamespacedTool(tool)
	if err != nil {
		return nil, err
	}

	p, ok := r.providers[namespace]
	if !ok {
		return nil, fmt.Errorf("unknown provider namespace: %s", namespace)
	}

	return p.Call(ctx, toolName, params)
}

// Resolve parses a namespaced tool name and returns the backing provider and
// the bare tool name, without invoking it. The MCP server uses this to decide
// envelope handling (native pass-through vs wrapping) before calling, and to
// report unknown tools as protocol errors rather than execution failures —
// including a tool name that does not exist within an otherwise valid,
// registered provider namespace, not just an unknown namespace.
//
// The tool name must appear in the provider's own Tools() catalog. A
// provider with an empty catalog rejects every name — an empty catalog is
// not permission to call anything — unless the provider explicitly reports
// its catalog is still pending (CatalogPendingProvider), e.g. a lazy
// subprocess provider before its first Start/discovery; in that case the
// check is deferred to Call() itself, which discovers the real catalog and
// validates against it. There is no general mechanism for a provider to
// accept arbitrary/dynamic tool names outside its declared catalog.
func (r *ProviderRegistry) Resolve(tool string) (ToolProvider, string, error) {
	namespace, toolName, err := parseNamespacedTool(tool)
	if err != nil {
		return nil, "", err
	}

	r.mu.RLock()
	p, ok := r.providers[namespace]
	r.mu.RUnlock()
	if !ok {
		return nil, "", fmt.Errorf("unknown provider namespace: %s", namespace)
	}

	if cp, ok := p.(CatalogPendingProvider); ok && cp.CatalogPending() {
		return p, toolName, nil
	}

	for _, t := range p.Tools() {
		if t.Name == toolName {
			return p, toolName, nil
		}
	}
	return nil, "", fmt.Errorf("unknown tool %q in provider namespace %q", toolName, namespace)
}

// ToolName builds a namespaced tool name: ToolName("code", "search_graph") → "forgia_code_search_graph".
// Single source of truth for the naming convention — used by ProviderRegistry and CompositeSkill.
func ToolName(namespace, tool string) string {
	return "forgia_" + namespace + "_" + tool
}

// parseNamespacedTool splits "forgia_code_search_graph" → ("code", "search_graph").
func parseNamespacedTool(tool string) (namespace, name string, err error) {
	const prefix = "forgia_"
	if !strings.HasPrefix(tool, prefix) {
		return "", "", fmt.Errorf("tool %q missing forgia_ prefix", tool)
	}

	rest := strings.TrimPrefix(tool, prefix)
	idx := strings.Index(rest, "_")
	if idx < 0 {
		return "", "", fmt.Errorf("tool %q missing namespace separator", tool)
	}

	return rest[:idx], rest[idx+1:], nil
}

// MetadataProvider is a lightweight ToolProvider that exists only for
// metadata purposes (listing composite skills without starting real processes).
// Used by `forgia skills` to register composite skills without launching providers.
type MetadataProvider struct {
	name      string
	namespace string
}

// Compile-time interface check.
var _ ToolProvider = (*MetadataProvider)(nil)

// NewMetadataProvider creates a provider that only has a name and namespace.
func NewMetadataProvider(name, namespace string) *MetadataProvider {
	return &MetadataProvider{name: name, namespace: namespace}
}

func (p *MetadataProvider) Name() string                                                   { return p.name }
func (p *MetadataProvider) Tools() []ToolDefinition                                        { return nil }
func (p *MetadataProvider) Call(_ context.Context, _ string, _ map[string]any) (any, error) { return nil, fmt.Errorf("metadata-only provider") }
func (p *MetadataProvider) Start(_ context.Context) error                                  { return nil }
func (p *MetadataProvider) Stop() error                                                    { return nil }
func (p *MetadataProvider) Healthy() bool                                                  { return true }
