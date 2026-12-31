package cmd

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-015: a project with no active steering still refuses recheck and
// keeps the previous attempt view shape.
func TestRecheckCLIWithoutPins(t *testing.T) {
	p := newRecheckProject(t)
	if _, ok := steeringFor(context.Background()).(steering.View); !ok {
		t.Fatal("the CLI does not use the installed package resolver")
	}
	store, err := vault.OpenStore(p.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	k, err := newKit(store, defaultSteering())
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := k.Env.Steering.Resolved(t.Context(), store)
	if err != nil || resolved.PinsRevision != "" || len(resolved.Documents) != 0 {
		t.Fatalf("unexpected selection without pins: %+v, %v", resolved, err)
	}
	// the write answers steering_unselected and writes nothing
	before := p.recheckFiles()
	res := p.run(string(mustMarshal(p.payload("1.1.0"))), "attempt", "steering-recheck", "FD-t1", "SDD-001", "--payload", "-", "--json")
	code, rules := cliError(t, p.cliProject, res)
	if res.exit != 1 || code != "precondition_failed" || !slices.Equal(rules, []string{contract.RuleSteeringUnselected}) {
		t.Fatalf("exit %d code %s rules %v", res.exit, code, rules)
	}
	if !slices.Equal(p.recheckFiles(), before) {
		t.Fatal("a refused recheck was stored")
	}
	// attempt show carries no steering_verification member
	show := p.result(p.run("", "attempt", "show", "FD-t1", "SDD-001", "a-1", "--json"))
	if _, has := show["steering_verification"]; has {
		t.Fatal("attempt show carries steering_verification without a selection")
	}
	if text := p.run("", "attempt", "show", "FD-t1", "SDD-001", "a-1").stdout; strings.Contains(text, "steering") {
		t.Fatalf("attempt show names steering without a selection:\n%s", text)
	}
}

func TestBrokenDerivedAnswersSteeringEvidenceWithItsError(t *testing.T) {
	boom := errors.New("archive schemas do not compile")
	ev, err := brokenDerived{err: boom}.SteeringEvidence("FD-1", "SDD-1", strings.Repeat("a", 64))
	if !errors.Is(err, boom) || ev.Eligible || ev.ArtifactsVerified || len(ev.Rechecks) != 0 {
		t.Fatalf("%+v %v", ev, err)
	}
	var _ contract.Derived = brokenDerived{}
}
