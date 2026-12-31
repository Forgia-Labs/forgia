package mcp

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/steering"
)

// FD-015: the recheck schema is listed in the contract authoring context.
// A project with no pins refuses recheck and keeps the previous attempt view.

func TestAuthoringContextListsTheRecheckSchema(t *testing.T) {
	w := newWorld(t)
	want, err := fs.ReadFile(forgia.SchemasFS(), "steering-recheck.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	r := mustOK(t, call(t, w.auth, "authoring_context", map[string]any{"kind": "contract"}))
	found := false
	for _, d := range r["documents"].([]any) {
		m := d.(map[string]any)
		if m["path"] == "schemas/v1/steering-recheck.schema.json" {
			found = true
			if m["content"] != string(want) {
				t.Fatal("the listed schema differs from the embedded file")
			}
		}
	}
	if !found {
		t.Fatal("authoring_context with kind contract does not list the steering recheck schema")
	}
}

func TestRecheckMCPWithoutPins(t *testing.T) {
	w := newRecheckWorld(t)
	ord := NewVaultProvider(w.ord.store, ModeOrdinary, nil, WithSteering(steering.View{}))
	// the default wiring holds no view, in both modes
	for name, p := range w.modes() {
		env, err := p.env()
		if err != nil {
			t.Fatal(err)
		}
		if env.Steering != nil {
			t.Fatalf("%s: the provider wires a steering view", name)
		}
		ops, err := p.recordsOps()
		if err != nil {
			t.Fatal(err)
		}
		if ops.Kit.Env.Steering != nil {
			t.Fatalf("%s: the records kit carries a steering view", name)
		}
	}
	// authoring mode drops a view it is given and never carries the tool
	auth := NewVaultProvider(w.ord.store, ModeAuthoring, nil, WithSteering(w.view("1.1.0")))
	if env, err := auth.env(); err != nil || env.Steering != nil {
		t.Fatalf("authoring mode keeps a steering view: %v", err)
	}
	if slices.Contains(auth.toolNames(), "attempt_steering_recheck") || len(auth.toolNames()) != 20 {
		t.Fatalf("authoring catalog: %d tools", len(auth.toolNames()))
	}
	if _, err := auth.Call(t.Context(), "attempt_steering_recheck", map[string]any{}); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("authoring call: %v", err)
	}
	// the write answers steering_unselected and writes nothing
	w.treeUnchanged(func() {
		tr := w.recheck(ord, w.payload("1.1.0"))
		wantErr(t, tr, "precondition_failed")
		if got := ruleOf(tr); !slices.Equal(got, []string{contract.RuleSteeringUnselected}) {
			t.Fatalf("rules %v", got)
		}
	})
	// attempt_get carries no steering_verification member
	get := mustOK(t, call(t, ord, "attempt_get", kv("fd", recFD, "sdd", "SDD-001", "attempt_id", "a-1")))
	if _, has := get["steering_verification"]; has {
		t.Fatal("attempt_get carries steering_verification without a selection")
	}
}

func TestBrokenDerivedAnswersSteeringEvidenceWithItsError(t *testing.T) {
	boom := errors.New("record schemas do not compile")
	ev, err := brokenDerived{err: boom}.SteeringEvidence("FD-1", "SDD-1", strings.Repeat("a", 64))
	if !errors.Is(err, boom) || ev.Eligible || ev.ArtifactsVerified || len(ev.Rechecks) != 0 {
		t.Fatalf("%+v %v", ev, err)
	}
	var _ contract.Derived = brokenDerived{}
}
