package archive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sort"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// RepackRequest names the packs to rebuild (or All) and the time of the run.
type RepackRequest struct {
	Packs []string
	All   bool
	Now   time.Time
}

// RepackResult is the outcome of Repack; Written is false when there is
// nothing to do (the notes then say nothing_to_do).
type RepackResult struct {
	Txn, State string
	Written    bool
	Sources    []string
	Packs      []PackInfo
	Notes      []string
}

// Repack rebuilds the selected packs into fewer or smaller ones without
// changing any member name (section 4): every catalog item and release index
// keeps resolving. The sources are moved to retired/<txn>/ (index first) and
// never deleted.
func Repack(ctx context.Context, s *vault.Store, k Kit, req RepackRequest) (*RepackResult, error) {
	if err := requireUnix(namedLockSupported()); err != nil {
		return nil, err
	}
	lim, err := k.limits()
	if err != nil {
		return nil, err
	}
	if k.Schemas == nil || req.Now.IsZero() {
		return nil, invalid("a repack request needs the archive schemas and a time")
	}
	if req.All == (len(req.Packs) > 0) {
		return nil, invalid("a repack request names packs or All, not both and not neither")
	}
	for _, p := range req.Packs {
		if !ValidPackName(p) {
			return nil, invalid("%q is not a pack name", p)
		}
	}
	var res *RepackResult
	err = WithArchive(ctx, s, k, func(ctx context.Context) error {
		var err error
		res, err = repackLocked(ctx, s, k, lim, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

type repackSource struct {
	name    string
	ix      *PackIndex
	indexSH string
}

type repackPlan struct {
	sources []repackSource
	targets []*planPack
	srcOf   map[string]string // member name -> source pack
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// planRepack verifies the sources (archive lock only) and bin-packs whole item
// revisions into target packs; it returns nil targets for nothing_to_do.
func planRepack(ctx context.Context, s *vault.Store, k Kit, lim Limits, req RepackRequest) (*repackPlan, error) {
	set, err := LoadIndexes(ctx, s, k)
	if err != nil {
		return nil, err
	}
	var names []string
	if req.All {
		for _, ix := range set.Indexes {
			names = append(names, ix.Pack)
		}
	} else {
		seen := map[string]bool{}
		for _, n := range req.Packs {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
		sort.Strings(names)
	}
	plan := &repackPlan{srcOf: map[string]string{}}
	members := map[string]MemberRef{}
	revBytes := map[string]int64{}
	revMembers := map[string][]string{}
	for _, n := range names {
		ix, ok := set.Pack(n)
		if !ok {
			return nil, errf(vault.CodeConflict, ruleSourceInvalid, "pack %s has no valid index", n)
		}
		raw, err := s.ReadFile(ctx, IndexRel(n), maxStoredDoc)
		if err != nil {
			return nil, err
		}
		if _, err := VerifyPack(ctx, s, k, PackRel(n), PackExpect{SHA256: ix.PackSHA256, Size: ix.PackSize, Members: ix.Members}, lim); err != nil {
			if _, ok := RuleOf(err); ok || vault.IsNotFound(err) {
				return nil, errCause(vault.CodeConflict, ruleSourceInvalid, err, "pack %s does not verify against its index", n)
			}
			return nil, err
		}
		plan.sources = append(plan.sources, repackSource{name: n, ix: ix, indexSH: sha256Hex(raw.Data)})
		for _, m := range ix.Members {
			if prev, dup := members[m.Member]; dup {
				if prev.SHA256 != m.SHA256 || prev.Size != m.Size {
					return nil, errf(vault.CodeConflict, ruleSourceInvalid, "member %s differs between source packs", m.Member)
				}
				continue
			}
			members[m.Member] = m
			plan.srcOf[m.Member] = n
			rev := m.Member[:64]
			revBytes[rev] += m.Size
			revMembers[rev] = append(revMembers[rev], m.Member)
		}
	}
	if len(plan.sources) == 0 {
		return plan, nil
	}
	revs := make([]string, 0, len(revMembers))
	for rev := range revMembers {
		revs = append(revs, rev)
	}
	sort.Strings(revs)
	if len(revs) > lim.MaxTxnItems {
		return nil, errf(vault.CodeInvalidInput, ruleTooManyItems, "%d item revisions are more than a transaction handles (%d)", len(revs), lim.MaxTxnItems)
	}
	var cur *planPack
	var curBytes int64
	for _, rev := range revs {
		ms := revMembers[rev]
		if len(ms) > lim.MaxMembers || revBytes[rev] > lim.MaxTotalBytes {
			return nil, errf(vault.CodeInvalidInput, ruleItemTooLarge, "item revision %s does not fit one pack under the limits", rev)
		}
		if cur != nil && (len(cur.refs)+len(ms) > lim.MaxMembers || curBytes+revBytes[rev] > lim.MaxTotalBytes) {
			cur = nil
		}
		if cur == nil {
			cur = &planPack{rels: map[string]string{}}
			plan.targets = append(plan.targets, cur)
			curBytes = 0
		}
		cur.jp.Items = append(cur.jp.Items, rev)
		sort.Strings(ms)
		for _, m := range ms {
			cur.refs = append(cur.refs, members[m])
		}
		curBytes += revBytes[rev]
	}
	for _, p := range plan.targets {
		d, err := MembersDigest(p.refs)
		if err != nil {
			return nil, err
		}
		p.jp.Members, p.jp.MembersDigest = len(p.refs), d
	}
	return plan, nil
}

// targetsEqualSources reports whether the target packs hold exactly the
// member sets of the source packs (nothing_to_do).
func (p *repackPlan) targetsEqualSources() (bool, error) {
	if len(p.targets) != len(p.sources) {
		return false, nil
	}
	var a, b []string
	for _, t := range p.targets {
		a = append(a, t.jp.MembersDigest)
	}
	for _, sr := range p.sources {
		d, err := MembersDigest(sr.ix.Members)
		if err != nil {
			return false, err
		}
		b = append(b, d)
	}
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			return false, nil
		}
	}
	return true, nil
}

func repackLocked(ctx context.Context, s *vault.Store, k Kit, lim Limits, req RepackRequest) (*RepackResult, error) {
	if err := guardJournals(ctx, s, k); err != nil {
		return nil, err
	}
	plan, err := planRepack(ctx, s, k, lim, req)
	if err != nil {
		return nil, err
	}
	if len(plan.sources) == 0 {
		return &RepackResult{Notes: []string{ruleNothingToDo}}, nil
	}
	same, err := plan.targetsEqualSources()
	if err != nil {
		return nil, err
	}
	if same {
		return &RepackResult{Sources: sourceNames(plan.sources), Notes: []string{ruleNothingToDo}}, nil
	}
	type srcIn struct {
		Pack       string `json:"pack"`
		PackSHA256 string `json:"pack_sha256"`
	}
	in := struct {
		Kind    string    `json:"kind"`
		Now     string    `json:"now"`
		Limits  limitsDoc `json:"limits"`
		Sources []srcIn   `json:"sources"`
	}{Kind: "repack", Now: compactStamp(req.Now), Limits: limitsOf(lim)}
	for _, sr := range plan.sources {
		in.Sources = append(in.Sources, srcIn{sr.name, sr.ix.PackSHA256})
	}
	txn, err := txnName(s, req.Now, in)
	if err != nil {
		return nil, err
	}
	digests := make([]string, len(plan.targets))
	for i, p := range plan.targets {
		digests[i] = p.jp.MembersDigest
	}
	names, err := packNames(ctx, s, txn, req.Now, digests)
	if err != nil {
		return nil, err
	}
	r := newRun(s, k, lim, req.Now, modeRun)
	r.j = newJournal("repack", txn, req.Now, false)
	for i, p := range plan.targets {
		p.jp.Name = names[i]
		r.j.Packs = append(r.j.Packs, p.jp)
	}
	for _, sr := range plan.sources {
		r.j.Sources = append(r.j.Sources, JournalSource{Pack: sr.name, PackSHA256: sr.ix.PackSHA256, Size: sr.ix.PackSize, IndexSHA256: sr.indexSH})
	}
	if err := r.createJournal(ctx, "repack.plan.journal"); err != nil {
		return nil, err
	}
	if err := r.hook("plan.after_journal"); err != nil {
		return nil, err
	}
	if err := r.buildTargets(ctx, plan); err != nil {
		return nil, r.abortOn(ctx, err)
	}
	if err := r.publishTargets(ctx, true); err != nil {
		return nil, r.abortOn(ctx, err)
	}
	if err := r.retireAfterSafety(ctx); err != nil {
		return nil, r.abortOn(ctx, err)
	}
	if err := r.finish(ctx); err != nil {
		return nil, err
	}
	out := &RepackResult{Txn: txn, State: r.j.State, Written: true, Sources: sourceNames(plan.sources), Notes: r.notes}
	for _, jp := range r.j.Packs {
		if info := r.verified[jp.Name]; info != nil {
			out.Packs = append(out.Packs, *info)
		}
	}
	return out, nil
}

func sourceNames(src []repackSource) []string {
	out := make([]string, len(src))
	for i, s := range src {
		out[i] = s.name
	}
	return out
}

// buildTargets streams the members out of the source packs into the target
// packs in tmp/<txn>/ without the vault lock; every member is verified against
// its index digest while it is copied (OpenPackMember).
func (r *txnRun) buildTargets(ctx context.Context, plan *repackPlan) error {
	sums := make([]vault.StreamResult, len(plan.targets))
	for i, tp := range plan.targets {
		ms := make([]PackWriteMember, 0, len(tp.refs))
		for _, ref := range tp.refs {
			ref := ref
			src := plan.srcOf[ref.Member]
			ms = append(ms, PackWriteMember{Member: ref.Member, LogicalPath: ref.LogicalPath, SHA256: ref.SHA256, Size: ref.Size,
				Open: func() (io.ReadCloser, error) {
					return OpenPackMember(ctx, r.s, r.k, PackRel(src), ref, r.lim)
				}})
		}
		res, err := r.s.CreateStreamUnlocked(ctx, tmpPackRel(r.j.Txn, tp.jp.Name), MaxPackBytes, "", func(w io.Writer) error {
			_, err := WritePack(w, ms, r.now, r.lim)
			return err
		})
		if err != nil {
			if _, ok := RuleOf(err); ok || vault.IsNotFound(err) {
				return errCause(vault.CodeConflict, ruleSourceInvalid, err, "a source pack no longer yields its members")
			}
			return err
		}
		sums[i] = res
		if err := r.hook("build.after_pack"); err != nil {
			return err
		}
	}
	err := r.transition(ctx, "repack.build.journal", "built", func(j *Journal) {
		for i := range j.Packs {
			j.Packs[i].PackSHA256, j.Packs[i].Size = sums[i].SHA256, sums[i].Size
		}
	})
	if err != nil {
		return err
	}
	return r.hook("built.after_journal")
}

// checkSources requires every source pack and index to be as journaled (size,
// SHA-256, index SHA-256). It hashes archive content, so it runs under the
// archive lock only.
func (r *txnRun) checkSources(ctx context.Context) error {
	for _, sr := range r.j.Sources {
		res, err := hashFile(ctx, r.s, r.k, "repack.source.hash", PackRel(sr.Pack), MaxPackBytes)
		if err != nil {
			if vault.IsNotFound(err) || vault.CodeOf(err) == vault.CodeInvalidInput {
				return errSourceChanged("source pack " + sr.Pack)
			}
			return err
		}
		if res.SHA256 != sr.PackSHA256 || res.Size != sr.Size {
			return errSourceChanged("source pack " + sr.Pack)
		}
		raw, err := r.s.ReadFile(ctx, IndexRel(sr.Pack), maxStoredDoc)
		if err != nil {
			if vault.IsNotFound(err) {
				return errSourceChanged("source index " + sr.Pack)
			}
			return err
		}
		if sha256Hex(raw.Data) != sr.IndexSHA256 {
			return errSourceChanged("source index " + sr.Pack)
		}
	}
	return nil
}

// publishTargets (section 4.3): the sources are checked under the archive lock,
// the targets still in tmp/<txn>/ are renamed into packs/ under one short
// vault lock, every target is verified (archive lock only), then the indexes
// are created and the journal moves to published under one short vault lock.
// checkFirst is false in recovery after the check already ran.
func (r *txnRun) publishTargets(ctx context.Context, checkFirst bool) error {
	if checkFirst {
		if err := r.checkSources(ctx); err != nil {
			return err
		}
	}
	var move []string
	for _, jp := range r.j.Packs {
		if ok, err := r.s.Exists(PackRel(jp.Name)); err != nil {
			return err
		} else if !ok {
			move = append(move, jp.Name)
		}
	}
	if len(move) > 0 {
		err := withVault(ctx, r.s, r.k, r.label("repack.publish.rename"), func(tx *vault.Tx) error {
			for _, n := range move {
				if err := tx.RenameNoReplace(ctx, tmpPackRel(r.j.Txn, n), PackRel(n)); err != nil {
					return err
				}
				if err := r.hook("publish.after_rename"); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if err := r.verifyPacks(ctx, r.allPackNames(), false); err != nil {
		return err
	}
	return r.publishIndexes(ctx)
}

// publishIndexes creates the target indexes (the same bytes rule as pack) and
// moves the journal to published.
func (r *txnRun) publishIndexes(ctx context.Context) error {
	indexes := make([]PackIndex, 0, len(r.j.Packs))
	for _, jp := range r.j.Packs {
		ix, err := r.commitIndex(jp)
		if err != nil {
			return err
		}
		indexes = append(indexes, ix)
	}
	err := withVault(ctx, r.s, r.k, r.label("repack.publish.index"), func(tx *vault.Tx) error {
		for _, ix := range indexes {
			if err := CreateIndex(tx, ix); err != nil {
				if rule, _ := RuleOf(err); rule == ruleIndexConflict {
					r.foreign[IndexRel(ix.Pack)] = true
				}
				return err
			}
			if err := r.hook("publish.after_index"); err != nil {
				return err
			}
		}
		if err := dropTmpDir(ctx, tx, r.j.Txn); err != nil {
			return err
		}
		return r.replaceIn(ctx, tx, "published", nil)
	})
	if err != nil {
		return err
	}
	return r.hook("published.after_journal")
}

// safetyCheck (section 4.4): every member (name and digest) of every source
// index is present in the new indexes as they are on disk, and every new pack
// verifies. Any other result is retire_unsafe.
func (r *txnRun) safetyCheck(ctx context.Context) error {
	unsafe := func(why string) error {
		return errf(vault.CodeConflict, ruleRetireUnsafe, "the sources cannot be retired: %s", why)
	}
	have := map[string]MemberRef{}
	for _, jp := range r.j.Packs {
		raw, err := r.s.ReadFile(ctx, IndexRel(jp.Name), maxStoredDoc)
		if err != nil {
			if vault.IsNotFound(err) {
				return unsafe("index of " + jp.Name + " is missing")
			}
			return err
		}
		ix, err := ParseIndex(r.k.Schemas, jp.Name, raw.Data)
		if err != nil {
			return unsafe("index of " + jp.Name + " is invalid")
		}
		for _, m := range ix.Members {
			have[m.Member] = m
		}
	}
	for _, sr := range r.j.Sources {
		raw, err := r.s.ReadFile(ctx, IndexRel(sr.Pack), maxStoredDoc)
		if err != nil {
			if vault.IsNotFound(err) {
				return unsafe("source index " + sr.Pack + " is missing")
			}
			return err
		}
		ix, err := ParseIndex(r.k.Schemas, sr.Pack, raw.Data)
		if err != nil {
			return unsafe("source index " + sr.Pack + " is invalid")
		}
		for _, m := range ix.Members {
			if got, ok := have[m.Member]; !ok || got.SHA256 != m.SHA256 || got.Size != m.Size {
				return unsafe("member " + m.Member + " is not in the new indexes")
			}
		}
	}
	if err := r.verifyPacks(ctx, r.allPackNames(), false); err != nil {
		if _, ok := RuleOf(err); ok {
			return unsafe("a new pack does not verify")
		}
		return err
	}
	return nil
}

// retireAfterSafety runs the safety check, moves the journal to retiring and
// retires the sources.
func (r *txnRun) retireAfterSafety(ctx context.Context) error {
	if err := r.safetyCheck(ctx); err != nil {
		return err
	}
	if err := r.transition(ctx, r.label("repack.retiring.journal"), "retiring", nil); err != nil {
		return err
	}
	if err := r.hook("retiring.after_journal"); err != nil {
		return err
	}
	return r.retireSources(ctx)
}

// retireSources moves every source's index first and then its pack to
// retired/<txn>/ (never a deletion). It is idempotent for rows J-R6 to J-R9: a
// file already in retired/<txn>/ is left, a source pack found in neither place
// is noted as pack_missing.
func (r *txnRun) retireSources(ctx context.Context) error {
	rdir := retiredDir + "/" + r.j.Txn
	for _, sr := range r.j.Sources {
		err := withVault(ctx, r.s, r.k, r.label("repack.retire"), func(tx *vault.Tx) error {
			idxHere, err := tx.Exists(IndexRel(sr.Pack))
			if err != nil {
				return err
			}
			pkHere, err := tx.Exists(PackRel(sr.Pack))
			if err != nil {
				return err
			}
			if idxHere {
				if err := tx.RenameNoReplace(ctx, IndexRel(sr.Pack), rdir+"/"+sr.Pack+".index.json"); err != nil {
					return err
				}
				if err := r.hook("retire.after_index_move"); err != nil {
					return err
				}
			}
			if pkHere {
				if err := tx.RenameNoReplace(ctx, PackRel(sr.Pack), rdir+"/"+sr.Pack+".zip"); err != nil {
					return err
				}
				if err := r.hook("retire.after_pack_move"); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if ok, err := r.s.Exists(rdir + "/" + sr.Pack + ".zip"); err != nil {
			return err
		} else if !ok {
			r.notes = append(r.notes, "pack_missing: "+sr.Pack)
			r.warnings = append(r.warnings, warning(rulePackMissing, PackRel(sr.Pack), "a source pack was in neither place; the new packs hold every member", ""))
		}
	}
	return nil
}
