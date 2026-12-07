package mcp

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Frozen v0.8 catalogs: the order is part of the contract.
var (
	v08Authoring = []string{"init", "authoring_context", "fd_create", "fd_get", "fd_list", "fd_update", "sdd_create", "sdd_get", "sdd_list", "sdd_update", "validate",
		"architecture_get", "architecture_write", "context_get", "context_write"}
	v08Ordinary = []string{"fd_get", "fd_list", "sdd_get", "sdd_list", "status", "validate", "threat_model_get", "fd_create", "fd_update", "sdd_create", "sdd_update"}
)

func names(defs []ToolDefinition) []string {
	out := make([]string, len(defs))
	for i, d := range defs {
		out[i] = d.Name
	}
	return out
}

func TestCatalogIsAssembledFromPerFileLists(t *testing.T) {
	t.Parallel()
	ord, _ := newProvider(t, ModeOrdinary)
	auth, _ := newProvider(t, ModeAuthoring)

	shared := names(contractSharedTools())
	ordOnly := names(contractOrdinaryTools())
	records := names(ord.recordsTools())
	archive := names(ord.archiveTools())
	if len(shared) != 5 || len(ordOnly) != 4 {
		t.Fatalf("shared %v ordinary-only %v", shared, ordOnly)
	}

	wantAuth := append(slices.Clone(v08Authoring), shared...)
	if got := auth.toolNames(); !slices.Equal(got, wantAuth) || len(got) != 20 {
		t.Fatalf("authoring catalog\n got %v\nwant %v", got, wantAuth)
	}
	if got := auth.toolNames()[:15]; !slices.Equal(got, v08Authoring) {
		t.Fatalf("the v0.8 names must stay an ordered prefix: %v", got)
	}

	wantOrd := slices.Concat(v08Ordinary, shared, ordOnly, records, archive)
	got := ord.toolNames()
	if !slices.Equal(got, wantOrd) || len(got) != 11+5+4+len(records)+len(archive) {
		t.Fatalf("ordinary catalog\n got %v\nwant %v", got, wantOrd)
	}
	if !slices.Equal(got[:11], v08Ordinary) {
		t.Fatalf("the v0.8 ordinary names must stay an ordered prefix: %v", got[:11])
	}

	for _, p := range []*VaultProvider{ord, auth} {
		seen := map[string]bool{}
		for _, d := range p.Tools() {
			if seen[d.Name] {
				t.Errorf("duplicate tool %s", d.Name)
			}
			seen[d.Name] = true
			if strings.TrimSpace(d.Description) == "" {
				t.Errorf("%s has no description", d.Name)
			}
			if d.Parameters["type"] != "object" {
				t.Errorf("%s: schema is not an object", d.Name)
			}
		}
	}
	newTools := slices.Concat(contractSharedTools(), contractOrdinaryTools(), ord.recordsTools(), ord.archiveTools())
	for _, d := range newTools {
		if d.Parameters["additionalProperties"] != false {
			t.Errorf("%s: additionalProperties must be false", d.Name)
		}
	}
	for _, n := range slices.Concat(ordOnly, records, archive) {
		if slices.Contains(auth.toolNames(), n) {
			t.Errorf("%s must not be in the authoring catalog", n)
		}
	}
}

func TestOrdinaryOnlyToolsAreUnknownInAuthoring(t *testing.T) {
	t.Parallel()
	auth, _ := initAuthoring(t)
	ord, _ := newProvider(t, ModeOrdinary)
	candidates := slices.Concat(names(contractOrdinaryTools()), names(ord.recordsTools()), names(ord.archiveTools()), []string{"status", "threat_model_get"})
	for _, n := range candidates {
		_, err := auth.Call(context.Background(), n, map[string]any{})
		if !errors.Is(err, ErrUnknownTool) {
			t.Errorf("%s in authoring: %v", n, err)
		}
	}
	if _, err := ord.Call(context.Background(), "no_such_tool", nil); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("unknown tool: %v", err)
	}
}

func TestStubSeamsHandleNothing(t *testing.T) {
	t.Parallel()
	p, _ := newProvider(t, ModeOrdinary)
	for _, fn := range []func(context.Context, string, args) (any, bool, error){p.dispatchRecords, p.dispatchArchive, p.dispatchContract} {
		if res, handled, err := fn(context.Background(), "nope", args{}); res != nil || handled || err != nil {
			t.Fatalf("stub handled something: %v %v %v", res, handled, err)
		}
	}
}
