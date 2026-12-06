package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// TestCreateReportsAPairRecoveredByARefusedRetry covers the 003 N-2 follow-up:
// an SDD create is interrupted after the pair became recoverable, the parent
// then goes stale, and the identical retry rolls the pair forward and is
// refused by the parent guard. The refusal must say that the pair now exists.
func TestCreateReportsAPairRecoveredByARefusedRetry(t *testing.T) {
	w := newWorld(t)
	w.createFD("FD-ab1")
	w.approveFD("FD-ab1")
	env, err := w.ord.contractEnv()
	if err != nil {
		t.Fatal(err)
	}
	ref := contract.Ref{Kind: vault.DocSDD, FD: "FD-ab1", SDD: "SDD-001"}
	in := contract.Input(mustJSON(sddContract("FD-ab1", "SDD-001")))
	actor := contract.Actor{Kind: "agent", Name: "planner"}
	clock := func() time.Time { return time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC) }

	// First attempt: fail at the third link of the create (lifecycle, pending
	// and JSON are in place, the pair is recoverable by roll forward).
	n := 0
	hooked := w.ord.store.WithFaultHook(func(point string) error {
		if point != "create.after_link" {
			return nil
		}
		n++
		if n == 3 {
			return errors.New("injected crash")
		}
		return nil
	})
	if _, err := (ContractOps{Store: hooked, Env: env, Now: clock}).Create(context.Background(), ref, in, "Why.", actor); err == nil {
		t.Fatal("the injected crash must fail the first create")
	}
	if p, err := contract.Load(context.Background(), w.ord.store, env.Validator, ref); err != nil || (p.JSON != nil && p.Markdown != nil && !p.Pending) {
		t.Fatalf("setup: the pair must be incomplete: %v", err)
	}

	// The parent goes stale: a pinned guideline changes.
	write(t, w.root, ".forgia/architecture/constraints.yaml", "rule: changed\n")

	ops := ContractOps{Store: w.ord.store, Env: env, Now: clock}
	_, err = ops.Create(context.Background(), ref, in, "Why.", actor)
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) {
		t.Fatalf("want a precondition refusal, got %v", err)
	}
	var rules []string
	for _, d := range pe.Details {
		rules = append(rules, d.Rule)
	}
	if rules[len(rules)-1] != "pair_recovered" || len(rules) < 2 || pe.Details[0].Rule == "pair_recovered" {
		t.Errorf("rules %v: the original refusal first, pair_recovered last", rules)
	}
	if p, err := contract.Load(context.Background(), w.ord.store, env.Validator, ref); err != nil || p.JSON == nil || p.Markdown == nil || p.Pending {
		t.Errorf("the pair must exist after the recovery: %v", err)
	}

	// A refusal without a crashed pair carries no pair_recovered detail.
	other := contract.Ref{Kind: vault.DocSDD, FD: "FD-ab1", SDD: "SDD-002"}
	_, err = ops.Create(context.Background(), other, contract.Input(mustJSON(sddContract("FD-ab1", "SDD-002"))), "Why.", actor)
	if !errors.As(err, &pe) {
		t.Fatalf("want a precondition refusal, got %v", err)
	}
	for _, d := range pe.Details {
		if d.Rule == "pair_recovered" {
			t.Errorf("pair_recovered on a refusal that recovered nothing: %v", pe.Details)
		}
	}
}
