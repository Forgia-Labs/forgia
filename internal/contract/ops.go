package contract

import (
	"context"
	"fmt"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// CreateFD creates the FD pair at ref under the caller's vault lock: recovery
// first (LoadForWrite), then Prepare (input id must equal ref) and Commit.
// Create is lifecycle-first: lifecycle.json (null -> planned, actor, now) is
// the first file written and the contract JSON the commit marker; the creating
// actor is the recorded author. A committed identical pair is returned
// unchanged, a different one is conflict. Warnings come back with the pair.
func CreateFD(ctx context.Context, tx *vault.Tx, env Env, ref Ref, in Input, rationale string, actor Actor, now time.Time) (*Pair, []Issue, error) {
	if ref.Kind != vault.DocFD {
		return nil, nil, vault.Errorf(vault.CodeInvalidInput, "CreateFD needs an FD reference")
	}
	return create(ctx, tx, env, ref, in, rationale, actor, now)
}

func create(ctx context.Context, tx *vault.Tx, env Env, ref Ref, in Input, rationale string, actor Actor, now time.Time) (*Pair, []Issue, error) {
	if err := env.validate(); err != nil {
		return nil, nil, err
	}
	if err := ref.Validate(); err != nil {
		return nil, nil, err
	}
	if now.IsZero() {
		return nil, nil, vault.Errorf(vault.CodeInvalidInput, "now is required: the history time is taken from the request only")
	}
	if _, _, err := LoadForWrite(ctx, tx, env.Validator, ref); err != nil {
		return nil, nil, err
	}
	plan, issues, err := Prepare(ctx, tx, env.Validator, env.checks(), ref, in, &rationale, nil, actor, now)
	if err != nil {
		return nil, issues, err
	}
	pair, err := Commit(ctx, tx, plan)
	if err != nil {
		return nil, issues, err
	}
	return pair, issues, nil
}

// CreateSDD creates the SDD pair at ref. It reads the parent itself: the FD
// pair is recovered and loaded (LoadForWrite), its lifecycle checked, and the
// parent must be valid, not stale and effectively approved or in-progress,
// bound to its current revision, otherwise fd_not_approved, fd_approval_stale
// or fd_stale (all blockers listed). The id must be listed in the parent's
// planned_sdds (sdd_not_planned, an error: every created SDD stays enumerated
// even after archive pruning). The new pair is recovered first as well; the
// rest is CreateFD (lifecycle first, author = the creating actor).
func CreateSDD(ctx context.Context, tx *vault.Tx, env Env, ref Ref, in Input, rationale string, actor Actor, now time.Time) (*Pair, []Issue, error) {
	if ref.Kind != vault.DocSDD {
		return nil, nil, vault.Errorf(vault.CodeInvalidInput, "CreateSDD needs an SDD reference")
	}
	if err := env.validate(); err != nil {
		return nil, nil, err
	}
	if err := ref.Validate(); err != nil {
		return nil, nil, err
	}
	if now.IsZero() {
		return nil, nil, vault.Errorf(vault.CodeInvalidInput, "now is required: the history time is taken from the request only")
	}
	if _, _, err := LoadForWrite(ctx, tx, env.Validator, ref); err != nil {
		return nil, nil, err
	}
	parent, _, err := LoadForWrite(ctx, tx, env.Validator, Ref{Kind: vault.DocFD, FD: ref.FD})
	if err != nil {
		return nil, nil, err
	}
	blockers, err := parentApproval(ctx, tx.Store, env, parent)
	if err != nil {
		return nil, nil, err
	}
	if parent.FD != nil {
		planned := false
		for _, p := range parent.FD.PlannedSDDs {
			if p.ID == ref.SDD {
				planned = true
			}
		}
		if !planned {
			blockers = append(blockers, blocker("sdd_not_planned", parent.Paths.JSON, "/planned_sdds",
				fmt.Sprintf("%s is not listed in planned_sdds of %s", ref.SDD, ref.FD),
				"add the SDD to planned_sdds with contract_update and approve the FD again"))
		}
	}
	if len(blockers) > 0 {
		sortIssueList(blockers)
		return nil, nil, &PreconditionError{Details: dedupeIssues(blockers)}
	}
	return create(ctx, tx, env, ref, in, rationale, actor, now)
}

// Update replaces the contract of an existing pair under the caller's vault
// lock. Order: recovery (LoadForWrite), the expected JSON revision
// (conflict), lifecycle (lifecycle_missing, lifecycle_corrupt), refusals
// (terminal_state for a terminal FD or SDD and for an archived item;
// sdd_finalized for a finalized SDD), then Prepare and Commit.
// expectedMarkdownRevision must be the revision of the Markdown file as the
// caller saw it; a hand-edited Markdown is acknowledged by passing its revision
// together with the rationale that replaces it. An FD update that would remove
// a planned_sdds id whose SDD exists on disk or in the archive is refused
// (planned_sdd_removed). An update after acceptance needs no extra code: the
// decision no longer binds and the derived status becomes in-progress.
func Update(ctx context.Context, tx *vault.Tx, env Env, ref Ref, in Input, rationale *string,
	expectedRevision, expectedMarkdownRevision string, actor Actor, now time.Time) (*Pair, []Issue, error) {
	if err := env.validate(); err != nil {
		return nil, nil, err
	}
	if err := ref.Validate(); err != nil {
		return nil, nil, err
	}
	if now.IsZero() {
		return nil, nil, vault.Errorf(vault.CodeInvalidInput, "now is required: the history time is taken from the request only")
	}
	if err := vault.ValidateRevision(expectedRevision); err != nil {
		return nil, nil, err
	}
	if err := vault.ValidateRevision(expectedMarkdownRevision); err != nil {
		return nil, nil, err
	}
	d := env.derived()
	cur, _, err := LoadForWrite(ctx, tx, env.Validator, ref)
	if err != nil {
		return nil, nil, err
	}
	if cur.JSON == nil {
		return nil, nil, &PreconditionError{Details: pairProblems(cur)}
	}
	if cur.ContractRevision != expectedRevision {
		return nil, nil, vault.Errorf(vault.CodeConflict, "the JSON changed: current revision is %s", cur.ContractRevision)
	}
	if cur.MarkdownRevision != expectedMarkdownRevision {
		return nil, nil, vault.Errorf(vault.CodeConflict, "the Markdown changed: current revision is %s", cur.MarkdownRevision)
	}
	lc, _, blockers, err := lifecycleLoad(ctx, tx.Store, env.Validator, ref)
	if err != nil {
		return nil, nil, err
	}
	if len(blockers) == 0 {
		blockers = checkHistory(lc, ref)
	}
	if len(blockers) > 0 {
		return nil, nil, &PreconditionError{Details: blockers}
	}
	exempt, err := exemptFor(ref, lc, d)
	if err != nil {
		return nil, nil, err
	}
	if exempt {
		rule, msg := "terminal_state", "the contract is terminal or archived and can no longer change"
		if ref.Kind == vault.DocSDD {
			if st, err := EffectiveSDD(lc, cur.ContractRevision, ref.FD, ref.SDD, d); err != nil {
				return nil, nil, err
			} else if st.Value == StatusFinalized {
				rule, msg = "sdd_finalized", "a finalized SDD can no longer change"
			}
		}
		return nil, nil, &PreconditionError{Details: []Issue{blocker(rule, ref.Paths().Lifecycle, "", msg, "nothing to do")}}
	}
	plan, issues, err := Prepare(ctx, tx, env.Validator, env.checks(), ref, in, rationale, cur, actor, now)
	if err != nil {
		return nil, issues, err
	}
	if ref.Kind == vault.DocFD && cur.FD != nil {
		if bl, err := removedPlanned(ctx, tx.Store, env, cur, plan); err != nil {
			return nil, issues, err
		} else if len(bl) > 0 {
			return nil, issues, &PreconditionError{Details: bl}
		}
	}
	pair, err := Commit(ctx, tx, plan)
	if err != nil {
		return nil, issues, err
	}
	return pair, issues, nil
}

// removedPlanned reports a planned_sdds id of the current FD that the plan
// removes while its SDD exists on disk or in the archive.
func removedPlanned(ctx context.Context, s *vault.Store, env Env, cur *Pair, plan Plan) ([]Issue, error) {
	tree, err := ParseStrict(plan.JSON)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the planned JSON cannot be reread")
	}
	kept := map[string]bool{}
	if ps := tree.Get("planned_sdds"); ps != nil {
		for _, it := range ps.Items {
			if id := it.Get("id"); id != nil {
				kept[id.Str] = true
			}
		}
	}
	var out []Issue
	for i, p := range cur.FD.PlannedSDDs {
		if kept[p.ID] {
			continue
		}
		ref := Ref{Kind: vault.DocSDD, FD: cur.Ref.FD, SDD: p.ID}
		if err := s.CheckRead(ref.Paths().Dir); err != nil {
			return nil, err
		}
		onDisk, err := s.Exists(ref.Paths().Dir)
		if err != nil {
			return nil, err
		}
		_, _, archived, err := env.derived().Archived(sddIdentity(cur.Ref.FD, p.ID))
		if err != nil {
			return nil, err
		}
		if onDisk || archived {
			out = append(out, blocker("planned_sdd_removed", cur.Paths.JSON, fmt.Sprintf("/planned_sdds/%d", i),
				fmt.Sprintf("%s has an SDD (on disk or archived) and cannot be removed from planned_sdds", p.ID),
				"keep the planned SDD entry"))
		}
	}
	return out, nil
}
