package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/forgia-labs/forgia/internal/vault"
)

const lifecycleTimeLayout = "2006-01-02T15:04:05Z"

// MaxReasonBytes bounds a transition reason.
const MaxReasonBytes = 2048

// TransitionRequest is one lifecycle transition. ExpectedRevision is the store
// revision of lifecycle.json (a lowercase SHA-256; anything else, including a
// sentinel, is invalid_input). Reviewer is required for an FD approval. Now is
// the only source of the history timestamp; this package never reads a clock.
type TransitionRequest struct {
	Ref              Ref
	To               string
	Actor            Actor
	Reason           string
	Reviewer         *Reviewer
	ExpectedRevision string
	Now              time.Time
}

func lifecycleIssue(rule, ptr, msg, repair string, ref Ref) Issue {
	return Issue{Rule: rule, Severity: SeverityError, Path: ref.Paths().Lifecycle, Pointer: ptr, Message: msg, Repair: repair}
}

const repairLifecycleCorrupt = "restore lifecycle.json from version control; it is never rewritten by Forgia when its history is inconsistent"

func validStatusFor(kind vault.DocKind, status string) bool {
	if kind == vault.DocFD {
		switch status {
		case StatusPlanned, StatusApproved, StatusRejected, StatusAbandoned, StatusClosed:
			return true
		}
		return false
	}
	switch status {
	case StatusPlanned, StatusReady, StatusCancelled:
		return true
	}
	return false
}

// lifecycleLoad reads lifecycle.json of ref. A missing file is
// lifecycle_missing, a document that violates the schema or names another
// pair is lifecycle_corrupt; either way lc is nil and blockers is non-empty.
// rev is the store revision of the bytes read (empty when absent).
func lifecycleLoad(ctx context.Context, s *vault.Store, v *Validator, ref Ref) (lc *Lifecycle, rev string, blockers []Issue, err error) {
	lc, rev, is, err := LoadLifecycle(ctx, s, v, ref)
	if err != nil {
		return nil, "", nil, err
	}
	if lc == nil && !HasErrors(is) {
		return nil, "", []Issue{lifecycleIssue("lifecycle_missing", "", "the pair has no lifecycle.json", repairLifecycleMissing, ref)}, nil
	}
	if HasErrors(is) {
		for _, i := range is {
			if i.Severity != SeverityError {
				continue
			}
			blockers = append(blockers, Issue{Rule: "lifecycle_corrupt", Severity: SeverityError, Path: i.Path, Pointer: i.Pointer,
				Message: fmt.Sprintf("lifecycle.json is not valid (%s): %s", i.Rule, i.Message), Repair: repairLifecycleCorrupt})
		}
		return nil, rev, blockers, nil
	}
	return lc, rev, nil, nil
}

// checkHistory is the history check of every lifecycle write (and of
// validation): the first entry is from null to planned, every from equals the
// previous to, every status belongs to the kind and no entry leaves a terminal
// state, the last to equals status, at never decreases, the binding equals the
// last entry's contract_revision when status is approved or ready, and a
// reviewer appears only on an FD entry that approves from planned or approved.
// Every violation is lifecycle_corrupt.
func checkHistory(lc *Lifecycle, ref Ref) []Issue {
	var out []Issue
	bad := func(i int, msg string) {
		ptr := ""
		if i >= 0 {
			ptr = fmt.Sprintf("/history/%d", i)
		}
		out = append(out, lifecycleIssue("lifecycle_corrupt", ptr, msg, repairLifecycleCorrupt, ref))
	}
	h := lc.History
	if len(h) == 0 {
		bad(-1, "the history is empty")
		return out
	}
	if h[0].From != nil || h[0].To != StatusPlanned {
		bad(0, "the first history entry is not from null to planned")
	}
	var prevAt time.Time
	for i, e := range h {
		if !validStatusFor(ref.Kind, e.To) || (e.From != nil && !validStatusFor(ref.Kind, *e.From)) {
			bad(i, "the entry names a status that does not belong to this kind")
		}
		if i > 0 {
			switch {
			case e.From == nil:
				bad(i, "only the first history entry may start from null")
			case *e.From != h[i-1].To:
				bad(i, "the entry does not continue from the previous entry")
			case terminalStatus(ref.Kind, *e.From):
				bad(i, "the entry leaves a terminal state")
			}
		}
		at, err := time.Parse(lifecycleTimeLayout, e.At)
		switch {
		case err != nil:
			bad(i, "the entry time is not a valid UTC timestamp")
		case i > 0 && at.Before(prevAt):
			bad(i, "the entry time is earlier than the previous entry")
		default:
			prevAt = at
		}
		if e.Reviewer != nil {
			ok := ref.Kind == vault.DocFD && e.To == StatusApproved && e.From != nil && (*e.From == StatusPlanned || *e.From == StatusApproved)
			if !ok {
				bad(i, "a reviewer is recorded on an entry that is not an FD approval")
			}
		}
	}
	last := h[len(h)-1]
	if last.To != lc.Status {
		bad(len(h)-1, "the last history entry does not end in the stored status")
	}
	if (lc.Status == StatusApproved || lc.Status == StatusReady) && lc.ContractRevision != last.ContractRevision {
		bad(len(h)-1, "the binding differs from the contract revision of the last history entry")
	}
	return out
}

// authorOf returns the author of a lifecycle: the actor name of the first
// history entry when it is from null to planned.
func authorOf(lc *Lifecycle) (string, bool) {
	if lc == nil || len(lc.History) == 0 {
		return "", false
	}
	h := lc.History[0]
	if h.From != nil || h.To != StatusPlanned || h.Actor.Name == "" {
		return "", false
	}
	return h.Actor.Name, true
}

func blocker(rule, path, ptr, msg, repair string) Issue {
	return Issue{Rule: rule, Severity: SeverityError, Path: path, Pointer: ptr, Message: msg, Repair: repair}
}

func sortIssueList(is []Issue) {
	sort.SliceStable(is, func(i, j int) bool {
		a, b := is[i], is[j]
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Pointer != b.Pointer {
			return a.Pointer < b.Pointer
		}
		return a.Message < b.Message
	})
}

func hasLeadingTrailingSpace(s string) bool {
	return strings.TrimLeftFunc(s, unicode.IsSpace) != s || strings.TrimRightFunc(s, unicode.IsSpace) != s
}

// Transition applies one lifecycle transition under the caller's vault lock
// and returns the new lifecycle and the store revision of the new
// lifecycle.json. Steps: (1) arguments (invalid_input); (2) recovery first
// (LoadForWrite of the pair and, for an SDD, of the parent FD), then
// lifecycle.json is read: absent is lifecycle_missing, schema issues are
// lifecycle_corrupt, a revision other than ExpectedRevision is conflict; (3)
// the history check on the bytes just read (lifecycle_corrupt, fail closed,
// approvals included); (4) staleness and Checks of the pairs; (5) the guards of
// the transition table, all blockers listed in one *PreconditionError; (6) the
// entry is appended (the old history stays a prefix), written as
// Canonical+"\n" after schema validation, with Replace under ExpectedRevision.
// approved and ready store the current contract revision, every other status
// none. Nothing is read from a clock: the entry time is req.Now.
func Transition(ctx context.Context, tx *vault.Tx, env Env, req TransitionRequest) (*Lifecycle, string, error) {
	if err := env.validate(); err != nil {
		return nil, "", err
	}
	ref := req.Ref
	if err := ref.Validate(); err != nil {
		return nil, "", err
	}
	if err := vault.ValidateRevision(req.ExpectedRevision); err != nil {
		return nil, "", err
	}
	if req.Now.IsZero() {
		return nil, "", vault.Errorf(vault.CodeInvalidInput, "now is required: the history time is taken from the request only")
	}
	if !validStatusFor(ref.Kind, req.To) {
		return nil, "", vault.Errorf(vault.CodeInvalidInput, "%q is not a status a %s can be moved to", req.To, ref.Kind)
	}
	d := env.derived()
	paths := ref.Paths()
	cur, _, err := LoadForWrite(ctx, tx, env.Validator, ref)
	if err != nil {
		return nil, "", err
	}
	var parent *Pair
	if ref.Kind == vault.DocSDD {
		if parent, _, err = LoadForWrite(ctx, tx, env.Validator, Ref{Kind: vault.DocFD, FD: ref.FD}); err != nil {
			return nil, "", err
		}
	}
	if cur.JSON == nil {
		return nil, "", &PreconditionError{Details: pairProblems(cur)}
	}
	lc, rev, blockers, err := lifecycleLoad(ctx, tx.Store, env.Validator, ref)
	if err != nil {
		return nil, "", err
	}
	if len(blockers) > 0 {
		return nil, "", &PreconditionError{Details: blockers}
	}
	if rev != req.ExpectedRevision {
		return nil, "", vault.Errorf(vault.CodeConflict, "lifecycle.json changed: current revision is %s", rev)
	}
	if hist := checkHistory(lc, ref); len(hist) > 0 {
		if req.To == StatusApproved && ref.Kind == vault.DocFD {
			if _, ok := authorOf(lc); !ok {
				hist = append(hist, blocker("author_unknown", paths.Lifecycle, "/history/0",
					"the author of the feature cannot be determined from the history", repairLifecycleCorrupt))
			}
		}
		return nil, "", &PreconditionError{Details: hist}
	}

	t := &transitioner{ctx: ctx, tx: tx, env: env, d: d, req: req, cur: cur, parent: parent, lc: lc, paths: paths}
	if err := t.guard(); err != nil {
		return nil, "", err
	}
	if len(t.blockers) > 0 {
		sortIssueList(t.blockers)
		return nil, "", &PreconditionError{Details: t.blockers}
	}
	return t.write(rev)
}

// pairProblems returns the error issues of a pair that cannot be used, or a
// pair_missing issue when it has none.
func pairProblems(p *Pair) []Issue {
	var out []Issue
	for _, i := range p.Issues {
		if i.Severity == SeverityError {
			out = append(out, i)
		}
	}
	if len(out) == 0 {
		out = append(out, blocker("pair_missing", p.Paths.JSON, "", "the pair is missing or not loadable", repairRestoreFile))
	}
	return out
}

type transitioner struct {
	ctx      context.Context
	tx       *vault.Tx
	env      Env
	d        Derived
	req      TransitionRequest
	cur      *Pair
	parent   *Pair
	lc       *Lifecycle
	paths    PairPaths
	blockers []Issue
}

func (t *transitioner) add(rule, ptr, msg, repair string) {
	t.blockers = append(t.blockers, blocker(rule, t.paths.Lifecycle, ptr, msg, repair))
}

func (t *transitioner) isBound() bool { return bound(t.lc, t.cur.ContractRevision) }

func (t *transitioner) guard() error {
	ref, to, status := t.req.Ref, t.req.To, t.lc.Status
	if terminalStatus(ref.Kind, status) {
		t.add("terminal_state", "", fmt.Sprintf("the %s is %s: a terminal state has no outgoing transitions", ref.Kind, status), "nothing to do")
		return nil
	}
	if to == status && (status == StatusPlanned || t.isBound()) {
		t.add("no_change", "", fmt.Sprintf("the %s is already %s", ref.Kind, status), "nothing to do")
		return nil
	}
	allowed := false
	switch ref.Kind {
	case vault.DocSDD:
		allowed = (status == StatusPlanned && (to == StatusReady || to == StatusCancelled)) ||
			(status == StatusReady && (to == StatusReady || to == StatusPlanned || to == StatusCancelled))
	default:
		allowed = (status == StatusPlanned && (to == StatusApproved || to == StatusRejected || to == StatusAbandoned)) ||
			(status == StatusApproved && (to == StatusApproved || to == StatusClosed || to == StatusRejected || to == StatusAbandoned))
	}
	if !allowed {
		t.add("transition_invalid", "", fmt.Sprintf("a %s cannot move from %s to %s", ref.Kind, status, to), "see the transition table of FD-012 section 6")
		return nil
	}
	// the history time must not regress
	last, err := time.Parse(lifecycleTimeLayout, t.lc.History[len(t.lc.History)-1].At)
	if err != nil {
		return vault.Errorf(vault.CodeIO, "the history time cannot be read")
	}
	if now := t.req.Now.UTC().Truncate(time.Second); now.Before(last) {
		t.add("clock_regression", "", fmt.Sprintf("now %s is earlier than the last history entry %s", now.Format(lifecycleTimeLayout), last.Format(lifecycleTimeLayout)),
			"retry with a later Now (not earlier than the last history entry); there is no override")
	}
	switch to {
	case StatusRejected, StatusAbandoned, StatusCancelled:
		if strings.TrimSpace(t.req.Reason) == "" {
			t.add("reason_required", "", fmt.Sprintf("a reason is required to move to %s", to), "supply a reason")
		}
	}
	if len(t.req.Reason) > MaxReasonBytes {
		t.add("reason_too_long", "", fmt.Sprintf("the reason exceeds %d bytes", MaxReasonBytes), "shorten the reason")
	}
	if ref.Kind == vault.DocSDD {
		return t.guardSDD()
	}
	return t.guardFD()
}

func (t *transitioner) guardSDD() error {
	ref, to := t.req.Ref, t.req.To
	st, err := EffectiveSDD(t.lc, t.cur.ContractRevision, ref.FD, ref.SDD, t.d)
	if err != nil {
		return err
	}
	switch to {
	case StatusPlanned:
		att, err := t.d.AttemptsPresent(ref.FD, ref.SDD)
		if err != nil {
			return err
		}
		if att {
			t.add("attempts_present", "", "an attempt exists: ready cannot be reverted to planned", "decide and keep the attempts; make a contract change and mark the SDD ready again instead")
		}
	case StatusCancelled:
		if st.Value == StatusFinalized {
			t.add("sdd_finalized", "", "a finalized SDD cannot be cancelled", "nothing to do")
		}
		und, err := t.d.UndecidedAttempt(ref.FD, ref.SDD)
		if err != nil {
			return err
		}
		if und {
			t.add("attempt_undecided", "", "an attempt has no decision yet", "decide open attempts first")
		}
	case StatusReady:
		return t.guardReady(st)
	}
	return nil
}

func (t *transitioner) guardReady(st Status) error {
	ref := t.req.Ref
	switch st.Value {
	case StatusFinalized, StatusCancelled:
		t.add("sdd_"+st.Value, "", fmt.Sprintf("the SDD is %s", st.Value), "nothing to do")
		return nil
	}
	if _, _, ok, err := t.d.Archived(sddIdentity(ref.FD, ref.SDD)); err != nil {
		return err
	} else if ok {
		t.add("sdd_archived", "", "the SDD is archived", "nothing to do")
		return nil
	}
	ce, err := evaluate(t.ctx, t.tx.Store, t.env, t.cur, t.parent)
	if err != nil {
		return err
	}
	t.blockers = append(t.blockers, ce.blockers()...)
	if t.cur.SDD != nil {
		for i, dep := range t.cur.SDD.Dependencies {
			state, _, _, err := resolveDependency(t.ctx, t.tx.Store, t.env, ref.FD, dep.SDD)
			if err != nil {
				return err
			}
			if state == "missing" {
				t.add("dependency_unresolved", fmt.Sprintf("/dependencies/%d/sdd", i),
					fmt.Sprintf("the dependency %s is neither on disk nor archived", dep.SDD), "create the SDD or remove the dependency")
			}
		}
	}
	more, err := parentApproval(t.ctx, t.tx.Store, t.env, t.parent)
	if err != nil {
		return err
	}
	t.blockers = append(t.blockers, more...)
	return nil
}

// parentApproval reports why the parent FD is not approved and bound to its
// current revision, valid and not stale (nothing when it is). An FD that is
// effectively approved or in-progress passes; planned with approval_stale is
// fd_approval_stale; every other state is fd_not_approved.
func parentApproval(ctx context.Context, s *vault.Store, env Env, parent *Pair) ([]Issue, error) {
	if parent == nil || parent.FD == nil {
		path := ""
		if parent != nil {
			path = parent.Paths.JSON
		}
		out := []Issue{blocker("parent_unavailable", path, "", "the parent FD is missing or not loadable", "create or repair the parent FD first")}
		if parent != nil {
			out = append(out, pairErrors(parent)...)
		}
		return out, nil
	}
	ref := parent.Ref
	var out []Issue
	out = append(out, pairErrors(parent)...)
	lc, _, blockers, err := lifecycleLoad(ctx, s, env.Validator, ref)
	if err != nil {
		return nil, err
	}
	if len(blockers) == 0 {
		blockers = checkHistory(lc, ref)
	}
	if len(blockers) > 0 {
		return append(out, blockers...), nil
	}
	ce, err := evaluate(ctx, s, env, parent, nil)
	if err != nil {
		return nil, err
	}
	for _, i := range ce.blockers() {
		if i.Rule == "pin_stale" {
			i.Rule = "fd_stale"
		}
		out = append(out, i)
	}
	states, err := CollectSDDStates(ctx, s, env, parent)
	if err != nil {
		return nil, err
	}
	st, err := EffectiveFD(lc, parent.ContractRevision, ref.FD, states, env.derived())
	if err != nil {
		return nil, err
	}
	switch {
	case st.Value == StatusApproved || st.Value == StatusInProgress:
	case len(st.Flags) > 0:
		out = append(out, blocker("fd_approval_stale", ref.Paths().Lifecycle, "", "the FD approval is bound to an older contract revision", "approve the FD again"))
	default:
		out = append(out, blocker("fd_not_approved", ref.Paths().Lifecycle, "", fmt.Sprintf("the parent FD is %s, not approved", st.Value), "approve the FD first"))
	}
	return out, nil
}

func (t *transitioner) guardFD() error {
	ref, to := t.req.Ref, t.req.To
	switch to {
	case StatusApproved:
		return t.guardApprove()
	case StatusClosed:
		if !t.isBound() {
			t.add("fd_approval_stale", "", "the FD approval is bound to an older contract revision", "approve the FD again")
		}
		states, err := CollectSDDStates(t.ctx, t.tx.Store, t.env, t.cur)
		if err != nil {
			return err
		}
		st, err := EffectiveFD(t.lc, t.cur.ContractRevision, ref.FD, states, t.d)
		if err != nil {
			return err
		}
		if st.Value != StatusComplete {
			t.add("fd_not_complete", "", fmt.Sprintf("the FD is %s: closing needs complete", st.Value), "finalize or cancel every planned SDD (at least one finalized)")
		}
	case StatusRejected, StatusAbandoned:
		states, err := CollectSDDStates(t.ctx, t.tx.Store, t.env, t.cur)
		if err != nil {
			return err
		}
		for _, s := range states {
			if s.Status.Value == StatusFinalized || s.ArchivedTerminal == StatusFinalized {
				t.add("sdd_finalized", "", fmt.Sprintf("%s is finalized", s.ID), "a feature with finalized work can only be closed")
			}
			und, err := t.d.UndecidedAttempt(ref.FD, s.ID)
			if err != nil {
				return err
			}
			if und {
				t.add("attempt_undecided", "", fmt.Sprintf("%s has an attempt without a decision", s.ID), "decide open attempts first")
			}
		}
	}
	return nil
}

func (t *transitioner) guardApprove() error {
	ce, err := evaluate(t.ctx, t.tx.Store, t.env, t.cur, nil)
	if err != nil {
		return err
	}
	t.blockers = append(t.blockers, ce.blockers()...)
	rv := t.req.Reviewer
	switch {
	case rv == nil:
		t.add("reviewer_required", "", "an approval records a reviewer", "supply the reviewer actor (and optionally the review reference)")
	case rv.Actor.Kind == "" || rv.Actor.Name == "" || hasLeadingTrailingSpace(rv.Actor.Name):
		t.add("reviewer_invalid", "", "the reviewer actor needs a kind and a name without leading or trailing whitespace", "supply a valid reviewer actor")
	case rv.Ref != nil && (rv.Ref.Path == "" || !sha256Form.MatchString(rv.Ref.SHA256)):
		t.add("reviewer_invalid", "", "the review reference needs a path and a 64 hex SHA-256", "supply a valid review reference")
	}
	author, ok := authorOf(t.lc)
	if !ok {
		t.add("author_unknown", "/history/0", "the author of the feature cannot be determined from the history", repairLifecycleCorrupt)
		return nil
	}
	if t.req.Actor.Name == author {
		t.add("approval_not_distinct", "", "the approving actor is the author of the feature", "approval needs a different actor")
	}
	if rv != nil && rv.Actor.Name == author {
		t.add("approval_not_distinct", "/reviewer", "the reviewer is the author of the feature", "the review needs a different actor")
	}
	return nil
}

// write builds the new lifecycle, asserts append-only history, validates and
// replaces lifecycle.json under oldRev.
func (t *transitioner) write(oldRev string) (*Lifecycle, string, error) {
	req := t.req
	from := t.lc.Status
	entry := HistoryEntry{
		At: req.Now.UTC().Format(lifecycleTimeLayout), From: &from, To: req.To, Actor: req.Actor,
		ContractRevision: t.cur.ContractRevision, Reason: req.Reason,
	}
	if req.To == StatusApproved && t.req.Ref.Kind == vault.DocFD {
		entry.Reviewer = req.Reviewer
	}
	next := *t.lc
	next.History = append(append([]HistoryEntry(nil), t.lc.History...), entry)
	next.Status = req.To
	next.ContractRevision = ""
	if req.To == StatusApproved || req.To == StatusReady {
		next.ContractRevision = t.cur.ContractRevision
	}
	if hasLeadingTrailingSpace(req.Actor.Name) {
		return nil, "", vault.Errorf(vault.CodeInvalidInput, "actor is invalid: the name has leading or trailing whitespace")
	}
	for i := range t.lc.History {
		a, _ := json.Marshal(t.lc.History[i])
		b, _ := json.Marshal(next.History[i])
		if !bytes.Equal(a, b) {
			return nil, "", vault.Errorf(vault.CodeIO, "the history is not append-only")
		}
	}
	c, err := CanonicalOf(next)
	if err != nil {
		return nil, "", vault.Errorf(vault.CodeInvalidInput, "the transition cannot be recorded: %v", err)
	}
	c = append(c, '\n')
	if is := t.env.Validator.Validate(SchemaLifecycle, c); len(is) > 0 {
		return nil, "", vault.Errorf(vault.CodeInvalidInput, "the transition is invalid: %s %s", is[0].Pointer, is[0].Message)
	}
	if _, err := t.tx.Replace(t.ctx, t.paths.Lifecycle, oldRev, c); err != nil {
		return nil, "", err
	}
	return &next, vault.Revision(c), nil
}
