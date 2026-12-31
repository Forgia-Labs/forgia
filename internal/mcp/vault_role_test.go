package mcp

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// fakeProvider is a non-vault provider that counts its calls.
type fakeProvider struct {
	name  string
	calls int
}

func (f *fakeProvider) Name() string                  { return f.name }
func (f *fakeProvider) Start(_ context.Context) error { return nil }
func (f *fakeProvider) Stop() error                   { return nil }
func (f *fakeProvider) Healthy() bool                 { return true }
func (f *fakeProvider) Tools() []ToolDefinition {
	return []ToolDefinition{{Name: "search", Namespace: f.name, Description: "search"}}
}
func (f *fakeProvider) Call(context.Context, string, map[string]any) (any, error) {
	f.calls++
	return "ok", nil
}

func wire(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = ToolName("vault", n)
	}
	return out
}

func roleRegistry(t *testing.T) (*ProviderRegistry, *VaultProvider, *fakeProvider) {
	t.Helper()
	p, _ := newProvider(t, ModeOrdinary)
	fp := &fakeProvider{name: "code"}
	reg := NewProviderRegistry()
	reg.Register(p)
	reg.Register(fp)
	return reg, p, fp
}

func sortedWire(reg *ProviderRegistry) []string {
	var out []string
	for _, d := range reg.AllTools() {
		out = append(out, d.Name)
	}
	slices.Sort(out)
	return out
}

func TestRoleToolSetsAreComputedFromTools(t *testing.T) {
	reg, p, _ := roleRegistry(t)
	all := p.toolNames()
	var reads []string
	for _, n := range all {
		if strings.HasSuffix(n, "_get") || strings.HasSuffix(n, "_list") {
			reads = append(reads, n)
		}
	}
	for _, n := range []string{"attempt_get", "attempt_list", "contract_get", "lifecycle_get", "fd_get", "fd_list", "sdd_get", "sdd_list", "threat_model_get"} {
		if !slices.Contains(reads, n) {
			t.Fatalf("read tool %s missing from %v", n, reads)
		}
	}
	want := map[Role][]string{
		RoleExecutor:    append(slices.Clone(reads), "contract_validate", "contract_export", "attempt_report"),
		RoleReviewer:    append(slices.Clone(reads), "contract_validate", "attempt_review", "attempt_steering_recheck"),
		RoleCoordinator: all,
	}
	for role, names := range want {
		r, err := RestrictRole(reg, role)
		if err != nil {
			t.Fatal(err)
		}
		got := sortedWire(r)
		exp := wire(names)
		slices.Sort(exp)
		if !slices.Equal(got, exp) {
			t.Errorf("%s\n got %v\nwant %v", role, got, exp)
		}
	}
	// none: the original registry is unchanged
	if got := len(reg.AllTools()); got != len(all)+1 {
		t.Errorf("unrestricted registry: %d tools", got)
	}
	// the sets follow the catalog: a record tool that does not end in _get or _list is only the role's one
	for _, hidden := range []string{"attempt_open", "attempt_decide", "sdd_finalize", "lifecycle_set", "contract_create", "contract_update", "fd_create", "status", "contract_repair", "contract_revalidate", "init"} {
		for _, role := range []Role{RoleExecutor, RoleReviewer} {
			r, _ := RestrictRole(reg, role)
			if slices.Contains(sortedWire(r), ToolName("vault", hidden)) {
				t.Errorf("%s sees %s", role, hidden)
			}
		}
	}
	// the steering recheck is a reviewer record: the executor never sees it
	exec, _ := RestrictRole(reg, RoleExecutor)
	if slices.Contains(sortedWire(exec), ToolName("vault", "attempt_steering_recheck")) {
		t.Error("the executor sees attempt_steering_recheck")
	}
	for _, role := range []Role{RoleReviewer, RoleCoordinator} {
		r, _ := RestrictRole(reg, role)
		if !slices.Contains(sortedWire(r), ToolName("vault", "attempt_steering_recheck")) {
			t.Errorf("%s does not see attempt_steering_recheck", role)
		}
	}
}

func TestRoleHiddenToolEqualsUnknownTool(t *testing.T) {
	reg, _, fp := roleRegistry(t)
	r, err := RestrictRole(reg, RoleExecutor)
	if err != nil {
		t.Fatal(err)
	}
	// a hidden vault tool: Call is ErrUnknownTool, Resolve is unresolved, like an unknown name
	for _, hidden := range []string{"attempt_open", "attempt_review", "attempt_steering_recheck", "lifecycle_set", "status"} {
		name := ToolName("vault", hidden)
		if _, err := r.Call(context.Background(), name, map[string]any{}); !errors.Is(err, ErrUnknownTool) {
			t.Errorf("%s Call: %v", hidden, err)
		}
		_, _, rerr := r.Resolve(name)
		_, _, uerr := r.Resolve(ToolName("vault", "no_such_tool"))
		if rerr == nil || uerr == nil || strings.Replace(rerr.Error(), hidden, "X", 1) != strings.Replace(uerr.Error(), "no_such_tool", "X", 1) {
			t.Errorf("%s Resolve %v vs unknown %v", hidden, rerr, uerr)
		}
	}
	if _, err := r.Call(context.Background(), ToolName("vault", "no_such_tool"), nil); !errors.Is(err, ErrUnknownTool) {
		t.Errorf("unknown: %v", err)
	}
	// non-vault providers are hidden and never called
	if _, err := r.Call(context.Background(), ToolName("code", "search"), nil); err == nil {
		t.Error("the non-vault provider must be unreachable")
	}
	if _, _, err := r.Resolve(ToolName("code", "search")); err == nil {
		t.Error("the non-vault provider must not resolve")
	}
	if fp.calls != 0 {
		t.Errorf("the hidden provider was called %d times", fp.calls)
	}
	// an allowed tool still works and is a native MCP envelope
	prov, _, err := r.Resolve(ToolName("vault", "attempt_report"))
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := prov.(NativeMCPResultProvider); !ok || !n.ReturnsMCPResult() {
		t.Error("the role provider keeps the native result marker")
	}
	if _, err := r.Call(context.Background(), ToolName("vault", "attempt_report"), map[string]any{}); err != nil {
		t.Errorf("an allowed tool answers with an envelope, not a Go error: %v", err)
	}
	// coordinator: nothing hidden in the vault provider, non-vault still hidden
	c, _ := RestrictRole(reg, RoleCoordinator)
	if _, err := c.Call(context.Background(), ToolName("vault", "lifecycle_set"), map[string]any{}); errors.Is(err, ErrUnknownTool) {
		t.Error("coordinator must reach lifecycle_set")
	}
	if _, _, err := c.Resolve(ToolName("code", "search")); err == nil {
		t.Error("coordinator hides non-vault providers")
	}
}

func TestRestrictRoleErrors(t *testing.T) {
	reg, _, _ := roleRegistry(t)
	for _, bad := range []Role{"", "admin", "Executor"} {
		if _, err := RestrictRole(reg, bad); err == nil {
			t.Errorf("role %q accepted", bad)
		}
	}
	if _, err := RestrictRole(nil, RoleExecutor); err == nil {
		t.Error("nil registry")
	}
	if _, err := RestrictRole(NewProviderRegistry(), RoleExecutor); err == nil {
		t.Error("no vault provider")
	}
	authReg := NewProviderRegistry()
	auth, _ := newProvider(t, ModeAuthoring)
	authReg.Register(auth)
	if _, err := RestrictRole(authReg, RoleExecutor); err == nil {
		t.Error("roles are ordinary only")
	}
	for _, s := range []string{"executor", "reviewer", "coordinator"} {
		if r, err := ParseRole(s); err != nil || string(r) != s {
			t.Errorf("ParseRole %s: %v", s, err)
		}
	}
	if _, err := ParseRole("admin"); err == nil || !strings.Contains(err.Error(), "--role") {
		t.Errorf("ParseRole: %v", err)
	}
}

// The ordinary catalog without a role is unchanged by the role code.
func TestOrdinaryCatalogUnchangedWithoutRole(t *testing.T) {
	p, _ := newProvider(t, ModeOrdinary)
	reg := NewProviderRegistry()
	reg.Register(p)
	if got, want := len(reg.AllTools()), len(p.Tools()); got != want {
		t.Fatalf("%d vs %d", got, want)
	}
}
