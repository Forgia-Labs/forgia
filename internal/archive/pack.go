package archive

import (
	"context"
	"sort"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// PackRequest selects the items of one pack transaction: explicit identities
// (without @revision) or All; Prune removes the active files afterwards.
type PackRequest struct {
	Identities []string
	All, Prune bool
	Now        time.Time
}

// PackResult is the outcome of Pack. Written is false when nothing was done
// (no journal was created).
type PackResult struct {
	Txn, State string
	Written    bool
	Prune      bool
	Packs      []PackInfo
	Items      []ItemResult
	Skipped    []SkippedItem
	Warnings   []contract.Issue
}

// Pack archives the selected active items in one journaled transaction
// (section 3): plan, build, publish, commit (the pack index is the commit
// marker), prune. It takes the archive lock itself and the vault lock only for
// short steps (decision 1).
func Pack(ctx context.Context, s *vault.Store, k Kit, req PackRequest) (*PackResult, error) {
	if err := requireUnix(namedLockSupported()); err != nil {
		return nil, err
	}
	lim, err := k.limits()
	if err != nil {
		return nil, err
	}
	if k.Schemas == nil || req.Now.IsZero() {
		return nil, invalid("a pack request needs the archive schemas and a time")
	}
	if req.All == (len(req.Identities) > 0) {
		return nil, invalid("a pack request names identities or All, not both and not neither")
	}
	ids, err := parseRequestIDs(req.Identities)
	if err != nil {
		return nil, err
	}
	if len(ids) > lim.MaxTxnItems {
		return nil, errf(vault.CodeInvalidInput, ruleTooManyItems, "a transaction handles at most %d items; pack in batches", lim.MaxTxnItems)
	}
	var res *PackResult
	err = WithArchive(ctx, s, k, func(ctx context.Context) error {
		var err error
		res, err = packLocked(ctx, s, k, lim, req, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func packLocked(ctx context.Context, s *vault.Store, k Kit, lim Limits, req PackRequest, ids []Identity) (*PackResult, error) {
	if err := guardJournals(ctx, s, k); err != nil {
		return nil, err
	}
	// (a) the vault lock: collect the selection
	var cands []*Candidate
	var skipped []SkippedItem
	err := withVault(ctx, s, k, "plan.collect", func(tx *vault.Tx) error {
		var err error
		cands, skipped, err = selectCandidates(ctx, tx, s, k, ids, req.All)
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(cands) > lim.MaxTxnItems {
		return nil, errf(vault.CodeInvalidInput, ruleTooManyItems, "%d items are packable, a transaction handles at most %d; pack in batches", len(cands), lim.MaxTxnItems)
	}
	// (b) the archive lock only: actions, sequences, packs, names
	items, err := planActions(ctx, s, k, req.Now, cands)
	if err != nil {
		return nil, err
	}
	packs, err := binPack(items, lim)
	if err != nil {
		return nil, err
	}
	work := len(packs) > 0
	if req.Prune && len(items) > 0 {
		work = true
	}
	if !work {
		return &PackResult{Written: false, Prune: req.Prune, Items: itemResults(items, nil), Skipped: skipped, Warnings: warningsOf(cands)}, nil
	}
	in := planInput{Kind: "pack", Prune: req.Prune, Now: compactStamp(req.Now), Limits: limitsOf(lim)}
	for _, it := range items {
		in.Items = append(in.Items, planInputItem{it.ji.Identity, it.ji.ItemRevision, it.ji.Action})
	}
	txn, err := txnName(s, req.Now, in)
	if err != nil {
		return nil, err
	}
	digests := make([]string, len(packs))
	for i, p := range packs {
		digests[i] = p.jp.MembersDigest
	}
	names, err := packNames(ctx, s, txn, req.Now, digests)
	if err != nil {
		return nil, err
	}
	assignPacks(items, packs, names)
	plan := &txnPlan{items: items, packs: packs, skipped: skipped}

	r := newRun(s, k, lim, req.Now, modeRun)
	r.j = newJournal("pack", txn, req.Now, req.Prune)
	for _, it := range items {
		r.j.Items = append(r.j.Items, it.ji)
	}
	for _, p := range packs {
		r.j.Packs = append(r.j.Packs, p.jp)
	}
	r.warnings = append(r.warnings, warningsOf(cands)...)
	// (c) the vault lock: the planned journal
	if err := r.createJournal(ctx, "plan.journal"); err != nil {
		return nil, err
	}
	if err := r.hook("plan.after_journal"); err != nil {
		return nil, err
	}
	if err := r.build(ctx, plan); err != nil {
		return nil, r.abortOn(ctx, err)
	}
	if err := r.publish(ctx); err != nil {
		return nil, r.abortOn(ctx, err)
	}
	if err := r.commit(ctx); err != nil {
		return nil, r.abortOn(ctx, err)
	}
	pruned, err := r.pruneAll(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.finish(ctx); err != nil {
		return nil, err
	}
	out := &PackResult{Txn: txn, State: r.j.State, Written: true, Prune: req.Prune, Items: itemResults(items, pruned), Skipped: skipped, Warnings: r.warnings}
	for _, jp := range r.j.Packs {
		if info := r.verified[jp.Name]; info != nil {
			out.Packs = append(out.Packs, *info)
		}
	}
	return out, nil
}

// guardJournals refuses a new transaction while any journal is unfinished or
// unreadable (step 1 of section 3).
func guardJournals(ctx context.Context, s *vault.Store, k Kit) error {
	files, err := ListJournals(ctx, s, k)
	if err != nil {
		return err
	}
	var open []string
	for _, jf := range files {
		if jf.Journal == nil || (jf.Journal.State != "done" && jf.Journal.State != "aborted") {
			open = append(open, jf.Txn)
		}
	}
	if len(open) > 0 {
		return errJournalUnfinished(open)
	}
	return nil
}

func warningsOf(cands []*Candidate) []contract.Issue {
	var out []contract.Issue
	for _, c := range cands {
		out = append(out, c.Warnings...)
	}
	return out
}

func itemResults(items []*planItem, pruned map[string]bool) []ItemResult {
	out := make([]ItemResult, 0, len(items))
	for _, it := range items {
		out = append(out, ItemResult{Identity: it.ji.Identity, ItemRevision: it.ji.ItemRevision, Sequence: it.ji.Sequence,
			Terminal: it.ji.Terminal, Action: it.ji.Action, Pack: it.ji.Pack, Pruned: pruned[it.ji.Identity]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Identity < out[j].Identity })
	return out
}

// finish moves the journal to done (the last step of every pack transaction).
func (r *txnRun) finish(ctx context.Context) error {
	if err := r.transition(ctx, r.label("done.journal"), "done", func(j *Journal) {
		for _, n := range r.notes {
			addNote(j, n)
		}
	}); err != nil {
		return err
	}
	return r.hook("done.after_journal")
}
