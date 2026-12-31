package mcp

import (
	"context"
	"fmt"
	"strings"
)

// Role restricts the tool catalog of an ordinary-mode server to what one
// participant of an attempt needs. It is a convenience that keeps a role from
// calling the wrong tool, not a security boundary: every role can still run
// the CLI of the same project.
type Role string

const (
	RoleExecutor    Role = "executor"
	RoleReviewer    Role = "reviewer"
	RoleCoordinator Role = "coordinator"
)

// Roles lists the accepted values of --role.
func Roles() []Role { return []Role{RoleExecutor, RoleReviewer, RoleCoordinator} }

// ParseRole validates a --role value.
func ParseRole(s string) (Role, error) {
	for _, r := range Roles() {
		if string(r) == s {
			return r, nil
		}
	}
	return "", fmt.Errorf("--role must be one of executor, reviewer or coordinator")
}

// roleTools returns the vault tool names a role may use, computed from the
// catalog: the read tools (names ending in _get or _list), contract_validate
// and contract_export, plus the record tools of the role: attempt_report for
// the executor; attempt_review and attempt_steering_recheck for the reviewer.
// The coordinator has no restriction (nil).
func roleTools(role Role, tools []ToolDefinition) map[string]bool {
	if role == RoleCoordinator {
		return nil
	}
	allowed := map[string]bool{}
	for _, t := range tools {
		if strings.HasSuffix(t.Name, "_get") || strings.HasSuffix(t.Name, "_list") {
			allowed[t.Name] = true
		}
	}
	allowed["contract_validate"] = true
	if role == RoleExecutor {
		allowed["contract_export"] = true
		allowed["attempt_report"] = true
	} else {
		allowed["attempt_review"] = true
		allowed["attempt_steering_recheck"] = true
	}
	return allowed
}

// roleProvider wraps the vault provider and hides every name outside allowed
// from the catalog, from Resolve (through Tools) and from Call.
type roleProvider struct {
	ToolProvider
	allowed map[string]bool // nil: unrestricted
}

var _ NativeMCPResultProvider = roleProvider{}

func (r roleProvider) ReturnsMCPResult() bool {
	n, ok := r.ToolProvider.(NativeMCPResultProvider)
	return ok && n.ReturnsMCPResult()
}

func (r roleProvider) Tools() []ToolDefinition {
	all := r.ToolProvider.Tools()
	if r.allowed == nil {
		return all
	}
	out := make([]ToolDefinition, 0, len(r.allowed))
	for _, t := range all {
		if r.allowed[t.Name] {
			out = append(out, t)
		}
	}
	return out
}

func (r roleProvider) Call(ctx context.Context, tool string, params map[string]any) (any, error) {
	if r.allowed != nil && !r.allowed[tool] {
		return nil, fmt.Errorf("%w: %s", ErrUnknownTool, tool)
	}
	return r.ToolProvider.Call(ctx, tool, params)
}

// RestrictRole returns a registry that exposes only the vault provider of reg,
// filtered by role. Every non-vault provider is hidden; a hidden tool is
// ErrUnknownTool from Call and unresolved from Resolve, exactly like an
// unknown one.
func RestrictRole(reg *ProviderRegistry, role Role) (*ProviderRegistry, error) {
	if _, err := ParseRole(string(role)); err != nil {
		return nil, err
	}
	if reg == nil {
		return nil, fmt.Errorf("no provider registry")
	}
	reg.mu.RLock()
	vp, ok := reg.providers["vault"]
	reg.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("the registry has no vault provider")
	}
	if v, isVault := vp.(*VaultProvider); isVault && v.authoring() {
		return nil, fmt.Errorf("roles apply to the ordinary vault provider only")
	}
	out := NewProviderRegistry()
	out.Register(roleProvider{ToolProvider: vp, allowed: roleTools(role, vp.Tools())})
	return out, nil
}
