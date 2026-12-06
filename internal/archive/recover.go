package archive

import (
	"bytes"
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// RecoverRequest carries the time of the recovery (updated_at of the journals
// and the names of the sweep directories).
type RecoverRequest struct{ Now time.Time }

// JournalReport is the recovery of one journal: its state before and after and
// the rows applied (J-P1 ... J-R9).
type JournalReport struct {
	Txn, From, To string
	Actions       []string
}

// OrphanReport is one finding or action of the orphan sweep.
type OrphanReport struct{ Path, Action, To string }

// RecoverReport is the result of Recover.
type RecoverReport struct {
	Journals []JournalReport
	Orphans  []OrphanReport
	Warnings []contract.Issue
}

var tempFileRE = regexp.MustCompile(`^\.tmp-[0-9a-f]{16}$`)

// Recover finishes every unfinished journal (step 1, sorted by txn, one
// journal's corruption never stops the others) and only then sweeps orphans
// (step 2, section 5). It takes the archive lock itself and deletes nothing
// beyond Forgia's own tmp/<txn>/ content and its temporary files.
func Recover(ctx context.Context, s *vault.Store, k Kit, req RecoverRequest) (*RecoverReport, error) {
	if err := requireUnix(namedLockSupported()); err != nil {
		return nil, err
	}
	lim, err := k.limits()
	if err != nil {
		return nil, err
	}
	if k.Schemas == nil || req.Now.IsZero() {
		return nil, invalid("a recover request needs the archive schemas and a time")
	}
	var rep *RecoverReport
	err = WithArchive(ctx, s, k, func(ctx context.Context) error {
		var err error
		rep, err = recoverLocked(ctx, s, k, lim, req.Now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

func recoverLocked(ctx context.Context, s *vault.Store, k Kit, lim Limits, now time.Time) (*RecoverReport, error) {
	files, err := ListJournals(ctx, s, k)
	if err != nil {
		return nil, err
	}
	rep := &RecoverReport{Journals: []JournalReport{}, Orphans: []OrphanReport{}, Warnings: []contract.Issue{}}
	terminal := map[string]bool{} // txn -> journal is done or aborted
	var blocked []string          // corrupt or still unfinished journals (row J-O7)
	for _, jf := range files {
		if jf.Journal == nil {
			rep.Journals = append(rep.Journals, JournalReport{Txn: jf.Txn, From: "corrupt", To: "corrupt", Actions: []string{"journal_corrupt"}})
			rep.Warnings = append(rep.Warnings, warning("journal_corrupt", jf.Rel, "the journal is unreadable or invalid; recovery of it stopped and changed nothing", "repair or replace the journal by hand"))
			blocked = append(blocked, jf.Txn)
			continue
		}
		if st := jf.Journal.State; st == "done" || st == "aborted" {
			terminal[jf.Txn] = true
			continue
		}
		r := newRun(s, k, lim, now, modeRecover)
		r.j, r.jrev = *jf.Journal, jf.Revision
		from := r.j.State
		if err := r.recoverJournal(ctx); err != nil {
			return nil, err
		}
		rep.Journals = append(rep.Journals, JournalReport{Txn: jf.Txn, From: from, To: r.j.State, Actions: r.actions})
		rep.Warnings = append(rep.Warnings, r.warnings...)
		if st := r.j.State; st == "done" || st == "aborted" {
			terminal[jf.Txn] = true
		} else {
			blocked = append(blocked, jf.Txn)
		}
	}
	sw := &sweeper{s: s, k: k, now: now, rep: rep, terminal: terminal, blocked: blocked, journals: files}
	if err := sw.run(ctx); err != nil {
		return nil, err
	}
	return rep, nil
}

func (r *txnRun) act(row string) { r.actions = append(r.actions, row) }

// finishAbort aborts for a failure with a rule: the journal ends aborted and
// the recovery of it succeeded. Any other error (a crash, I/O) is returned.
func (r *txnRun) finishAbort(ctx context.Context, row string, cause error) error {
	if !abortable(cause) {
		return cause
	}
	rule, _ := RuleOf(cause)
	r.act(row)
	return r.abort(ctx, rule+": "+cause.Error())
}

func (r *txnRun) recoverJournal(ctx context.Context) error {
	if r.j.Kind == "repack" {
		return r.recoverRepack(ctx)
	}
	return r.recoverPack(ctx)
}

// recoverPack rolls a pack journal forward from its state (rows J-P1 ... J-P14).
func (r *txnRun) recoverPack(ctx context.Context) error {
	for {
		switch r.j.State {
		case "planned":
			r.act("J-P1")
			return r.abort(ctx, "recovered from planned")
		case "built":
			if err := r.recoverBuilt(ctx); err != nil {
				return err
			}
			if r.j.State != "published" {
				return nil
			}
		case "published":
			if err := r.recoverPublished(ctx); err != nil {
				return err
			}
			if r.j.State != "committed" {
				return nil
			}
		case "committed":
			if r.j.Prune {
				r.act("J-P11")
			} else {
				r.act("J-P10")
			}
			if _, err := r.pruneAll(ctx); err != nil {
				return err
			}
			return r.finish(ctx)
		default:
			return nil
		}
	}
}

// packLocations splits the journal packs by where they are.
func (r *txnRun) packLocations() (inTmp, inPacks, missing []string, err error) {
	for _, jp := range r.j.Packs {
		p, perr := r.s.Exists(PackRel(jp.Name))
		if perr != nil {
			return nil, nil, nil, perr
		}
		t, terr := r.s.Exists(tmpPackRel(r.j.Txn, jp.Name))
		if terr != nil {
			return nil, nil, nil, terr
		}
		switch {
		case p:
			inPacks = append(inPacks, jp.Name)
		case t:
			inTmp = append(inTmp, jp.Name)
		default:
			missing = append(missing, jp.Name)
		}
	}
	return inTmp, inPacks, missing, nil
}

// verifyAt verifies the named journal packs at the path of their location.
func (r *txnRun) verifyAt(ctx context.Context, names []string, rel func(string) string) error {
	for _, jp := range r.j.Packs {
		if !contains(names, jp.Name) {
			continue
		}
		info, err := VerifyPack(ctx, r.s, r.k, rel(jp.Name),
			PackExpect{SHA256: jp.PackSHA256, Size: jp.Size, MembersDigest: jp.MembersDigest}, r.lim)
		if err != nil {
			if _, ok := RuleOf(err); ok || vault.IsNotFound(err) {
				return errPackVerification(jp.Name)
			}
			return err
		}
		r.verified[jp.Name] = info
	}
	return nil
}

// recoverBuilt handles the journal state built (rows J-P2, J-P3, J-P3b, J-P4,
// J-P5): every pack by its own location, any failure aborts the transaction.
func (r *txnRun) recoverBuilt(ctx context.Context) error {
	inTmp, inPacks, missing, err := r.packLocations()
	if err != nil {
		return err
	}
	switch {
	case len(missing) > 0:
		return r.finishAbort(ctx, "J-P5", errf(vault.CodeConflict, rulePackMissing, "pack %s is in neither place", missing[0]))
	case len(inTmp) > 0 && len(inPacks) > 0:
		r.act("J-P3b")
	case len(inPacks) > 0:
		r.act("J-P3")
	case len(inTmp) > 0:
		r.act("J-P2")
	}
	if err := r.verifyAt(ctx, inPacks, PackRel); err != nil {
		return r.finishAbort(ctx, "J-P4", err)
	}
	if err := r.verifyAt(ctx, inTmp, func(n string) string { return tmpPackRel(r.j.Txn, n) }); err != nil {
		return r.finishAbort(ctx, "J-P2", err)
	}
	if len(inTmp) > 0 {
		err := withVault(ctx, r.s, r.k, r.label("publish.rename"), func(tx *vault.Tx) error {
			if err := r.sourceCheck(ctx, tx); err != nil {
				return err
			}
			for _, n := range inTmp {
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
			return r.finishAbort(ctx, "J-P2", err)
		}
	}
	err = withVault(ctx, r.s, r.k, r.label("publish.journal"), func(tx *vault.Tx) error {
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

// recoverPublished handles the journal state published (rows J-P8, J-P9,
// J-P9c, J-P14): verify every pack, create the missing indexes and catalog
// items from the verified members, a conflict aborts through the abort path.
func (r *txnRun) recoverPublished(ctx context.Context) error {
	// An abort that crashed after its first move has an own file in
	// quarantine/<txn>/: finish that abort. Committing again would recreate the
	// moved index, meet the same conflict and fail on the move (the target
	// exists in quarantine), leaving the journal stuck.
	if on, err := r.abortUnderWay(); err != nil {
		return err
	} else if on {
		if err := r.markForeignIndexes(ctx); err != nil {
			return err
		}
		r.act("J-P14")
		return r.abort(ctx, "recovered an interrupted abort")
	}
	existing := 0
	for _, jp := range r.j.Packs {
		if ok, err := r.s.Exists(IndexRel(jp.Name)); err != nil {
			return err
		} else if ok {
			existing++
		}
	}
	if err := r.verifyAt(ctx, r.allPackNames(), PackRel); err != nil {
		return r.finishAbort(ctx, "J-P14", err)
	}
	if existing == 0 {
		r.act("J-P8")
	} else {
		r.act("J-P9")
	}
	if err := r.commit(ctx); err != nil {
		if rule, _ := RuleOf(err); rule == ruleIndexConflict || rule == ruleCatalogConflict {
			r.actions[len(r.actions)-1] = "J-P9c"
			return r.finishAbort(ctx, "J-P9c", err)
		}
		return err
	}
	return nil
}

// markForeignIndexes decides, for a resumed abort, which index files in packs/
// are not this transaction's own (decision 8: the conflicting foreign file is
// left where it is). An index is own only when its bytes equal the index the
// journal derives from its verified pack (the pack is read from packs/ or from
// quarantine/<txn>/); a pack that cannot be verified, or an index that cannot
// be read, makes the file foreign, so it stays untouched.
func (r *txnRun) markForeignIndexes(ctx context.Context) error {
	for _, jp := range r.j.Packs {
		idx := IndexRel(jp.Name)
		ok, err := r.s.Exists(idx)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		cur, err := r.s.ReadFile(ctx, idx, maxStoredDoc)
		if err != nil {
			if vault.IsNotFound(err) {
				continue
			}
			r.foreign[idx] = true
			continue
		}
		rel := PackRel(jp.Name)
		if in, err := r.s.Exists(rel); err != nil {
			return err
		} else if !in {
			rel = quarantine + "/" + r.j.Txn + "/" + jp.Name + ".zip"
		}
		info, err := VerifyPack(ctx, r.s, r.k, rel,
			PackExpect{SHA256: jp.PackSHA256, Size: jp.Size, MembersDigest: jp.MembersDigest}, r.lim)
		if err != nil {
			if _, isRule := RuleOf(err); isRule || vault.IsNotFound(err) {
				r.foreign[idx] = true
				continue
			}
			return err
		}
		own, err := NewPackIndex(jp.Name, jp.PackSHA256, jp.Size, r.j.Txn, r.j.CreatedAt, info.Members)
		if err == nil {
			var b []byte
			if b, err = MarshalIndex(own); err == nil && bytes.Equal(b, cur.Data) {
				continue
			}
		}
		r.foreign[idx] = true
	}
	return nil
}

// recoverRepack finishes a repack journal (rows J-R1 ... J-R9).
func (r *txnRun) recoverRepack(ctx context.Context) error {
	switch r.j.State {
	case "planned":
		r.act("J-R1")
		return r.abort(ctx, "recovered from planned")
	case "built":
		if err := r.recoverRepackBuilt(ctx); err != nil || r.j.State != "published" {
			return err
		}
		fallthrough
	case "published":
		r.act("J-R5")
		if err := r.retireAfterSafety(ctx); err != nil {
			return r.finishAbort(ctx, "J-R4", err)
		}
		return r.finish(ctx)
	case "retiring":
		if err := r.retireSourcesRows(ctx); err != nil {
			return err
		}
		return r.finish(ctx)
	}
	return nil
}

// recoverRepackBuilt handles the repack state built (rows J-R2, J-R3, J-R3b,
// J-R4): the sources must be unchanged, every target is verified by its own
// location, the missing renames and indexes are completed.
func (r *txnRun) recoverRepackBuilt(ctx context.Context) error {
	inTmp, inPacks, missing, err := r.packLocations()
	if err != nil {
		return err
	}
	switch {
	case len(missing) > 0:
		return r.finishAbort(ctx, "J-R4", errf(vault.CodeConflict, rulePackMissing, "target %s is in neither place", missing[0]))
	case len(inTmp) > 0 && len(inPacks) > 0:
		r.act("J-R3b")
	case len(inPacks) > 0:
		r.act("J-R3")
	default:
		r.act("J-R2")
	}
	if err := r.checkSources(ctx); err != nil {
		return r.finishAbort(ctx, "J-R2", err)
	}
	if err := r.verifyAt(ctx, inPacks, PackRel); err != nil {
		return r.finishAbort(ctx, "J-R4", err)
	}
	if err := r.verifyAt(ctx, inTmp, func(n string) string { return tmpPackRel(r.j.Txn, n) }); err != nil {
		return r.finishAbort(ctx, "J-R2", err)
	}
	if err := r.publishTargets(ctx, false); err != nil {
		return r.finishAbort(ctx, "J-R4", err)
	}
	return nil
}

// retireSourcesRows applies rows J-R6 to J-R9 to a repack journal in retiring.
func (r *txnRun) retireSourcesRows(ctx context.Context) error {
	rdir := retiredDir + "/" + r.j.Txn
	for _, sr := range r.j.Sources {
		idxHere, err := r.s.Exists(IndexRel(sr.Pack))
		if err != nil {
			return err
		}
		pkHere, err := r.s.Exists(PackRel(sr.Pack))
		if err != nil {
			return err
		}
		idxRet, err := r.s.Exists(rdir + "/" + sr.Pack + ".index.json")
		if err != nil {
			return err
		}
		pkRet, err := r.s.Exists(rdir + "/" + sr.Pack + ".zip")
		if err != nil {
			return err
		}
		switch {
		case idxHere && pkHere:
			r.act("J-R6")
		case idxRet && pkHere:
			r.act("J-R7")
		case idxRet && pkRet:
			r.act("J-R8")
		case !pkHere && !pkRet:
			r.act("J-R9")
		}
	}
	return r.retireSources(ctx)
}

// sweeper is step 2 of Recover, the orphan sweep.
type sweeper struct {
	s        *vault.Store
	k        Kit
	now      time.Time
	rep      *RecoverReport
	terminal map[string]bool
	blocked  []string
	journals []JournalFile
}

func (sw *sweeper) report(path, action, to string) {
	sw.rep.Orphans = append(sw.rep.Orphans, OrphanReport{Path: path, Action: action, To: to})
}

func (sw *sweeper) hook() error { return sw.k.step("recover.after_action") }

func (sw *sweeper) list(ctx context.Context, rel string) ([]vault.DirEntry, error) {
	ents, err := sw.s.ReadDir(ctx, rel)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return ents, nil
}

func (sw *sweeper) run(ctx context.Context) error {
	if err := sw.packs(ctx); err != nil {
		return err
	}
	if err := sw.temps(ctx); err != nil {
		return err
	}
	if err := sw.tmpDirs(ctx); err != nil {
		return err
	}
	return sw.unknown(ctx)
}

type sweepMove struct{ from, to, action string }

// packs applies rows J-O1, J-O2, J-O3 (or J-O7 when a journal blocks them).
func (sw *sweeper) packs(ctx context.Context) error {
	ents, err := sw.list(ctx, packsDir)
	if err != nil {
		return err
	}
	zips, idx := map[string]bool{}, map[string]bool{}
	for _, e := range ents {
		if e.Kind != vault.KindFile {
			continue
		}
		if stem, ok := strings.CutSuffix(e.Name, ".zip"); ok && ValidPackName(stem) {
			zips[stem] = true
		} else if stem, ok := strings.CutSuffix(e.Name, ".index.json"); ok && ValidPackName(stem) {
			idx[stem] = true
		}
	}
	var names []string
	for n := range zips {
		names = append(names, n)
	}
	for n := range idx {
		if !zips[n] {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if len(sw.blocked) > 0 {
		var affected []string
		for _, n := range names {
			switch {
			case zips[n] && !idx[n]:
				affected = append(affected, PackRel(n))
			case idx[n] && !zips[n]:
				affected = append(affected, IndexRel(n))
			}
		}
		if len(affected) > 0 {
			sw.rep.Warnings = append(sw.rep.Warnings, warning("sweep_skipped", packsDir,
				"journal(s) "+strings.Join(sw.blocked, ", ")+" are corrupt or unfinished; unmoved: "+strings.Join(affected, ", "),
				"repair the journal, then run forgia archive recover again"))
			for _, a := range affected {
				sw.report(a, "sweep_skipped", "")
			}
		}
		return nil
	}
	orphans := retiredDir + "/orphans-" + compactStamp(sw.now)
	quar := quarantine + "/recover-" + compactStamp(sw.now)
	var moves []sweepMove
	for _, n := range names {
		switch {
		case zips[n] && !idx[n]:
			moves = append(moves, sweepMove{PackRel(n), orphans + "/" + n + ".zip", "pack_without_index"})
		case idx[n] && !zips[n]:
			moves = append(moves, sweepMove{IndexRel(n), quar + "/" + n + ".index.json", "index_without_pack"})
		default:
			bad, err := sw.mismatch(ctx, n)
			if err != nil {
				return err
			}
			if bad {
				moves = append(moves, sweepMove{IndexRel(n), quar + "/" + n + ".index.json", "index_mismatch"},
					sweepMove{PackRel(n), quar + "/" + n + ".zip", "index_mismatch"})
			}
		}
	}
	if len(moves) == 0 {
		return nil
	}
	return withVault(ctx, sw.s, sw.k, "recover.sweep", func(tx *vault.Tx) error {
		for _, m := range moves {
			if err := tx.RenameNoReplace(ctx, m.from, m.to); err != nil {
				return err
			}
			sw.report(m.from, m.action, m.to)
			if err := sw.hook(); err != nil {
				return err
			}
		}
		return nil
	})
}

// mismatch reports whether the index of a pack is invalid or disagrees with
// the pack (size, then SHA-256), row J-O3.
func (sw *sweeper) mismatch(ctx context.Context, name string) (bool, error) {
	doc, err := sw.s.ReadFile(ctx, IndexRel(name), maxStoredDoc)
	if err != nil {
		if vault.CodeOf(err) == vault.CodeInvalidInput {
			return true, nil
		}
		return false, err
	}
	ix, err := ParseIndex(sw.k.Schemas, name, doc.Data)
	if err != nil {
		return true, nil
	}
	h, err := openFile(ctx, sw.s, sw.k, "sweep.pack.size", PackRel(name), MaxPackBytes)
	if err != nil {
		if vault.CodeOf(err) == vault.CodeInvalidInput {
			return true, nil
		}
		return false, err
	}
	size := h.Size()
	_ = h.Close()
	if size != ix.PackSize {
		return true, nil
	}
	res, err := hashFile(ctx, sw.s, sw.k, "sweep.pack.hash", PackRel(name), MaxPackBytes)
	if err != nil {
		if vault.CodeOf(err) == vault.CodeInvalidInput {
			return true, nil
		}
		return false, err
	}
	return res.SHA256 != ix.PackSHA256 || res.Size != ix.PackSize, nil
}

// temps is row J-O4: Forgia's own temporary files directly in journal/, packs/,
// releases/ and every directory of catalog/.
func (sw *sweeper) temps(ctx context.Context) error {
	dirs := []string{journalDir, packsDir, releasesDir}
	var walk func(rel string) error
	walk = func(rel string) error {
		dirs = append(dirs, rel)
		ents, err := sw.list(ctx, rel)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if e.Kind == vault.KindDir {
				if err := walk(rel + "/" + e.Name); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(catalogDir); err != nil {
		return err
	}
	for _, dir := range dirs {
		ents, err := sw.list(ctx, dir)
		if err != nil {
			return err
		}
		has := false
		for _, e := range ents {
			if e.Kind == vault.KindFile && tempFileRE.MatchString(e.Name) {
				has = true
			}
		}
		if !has {
			continue
		}
		err = withVault(ctx, sw.s, sw.k, "recover.temps", func(tx *vault.Tx) error {
			removed, err := removeOwnTemps(ctx, tx, dir)
			if err != nil {
				return err
			}
			for _, n := range removed {
				sw.report(dir+"/"+n, "temp_removed", "")
			}
			if len(removed) > 0 {
				return sw.hook()
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// tmpDirs is rows J-O5 and J-O6 for tmp/: the directory of a finished journal
// is emptied and removed, one without a journal is only reported.
func (sw *sweeper) tmpDirs(ctx context.Context) error {
	ents, err := sw.list(ctx, tmpDir)
	if err != nil {
		return err
	}
	owned := map[string]bool{}
	for _, jf := range sw.journals {
		owned[jf.Txn] = true
	}
	for _, e := range ents {
		rel := tmpDir + "/" + e.Name
		if e.Kind != vault.KindDir || !ValidTxn(e.Name) {
			sw.report(rel, "unexpected_entry", "")
			continue
		}
		switch {
		case sw.terminal[e.Name]:
			un, err := cleanTmpTxn(ctx, sw.s, sw.k, e.Name, "recover.tmp_clean", sw.hook)
			if err != nil {
				return err
			}
			for _, u := range un {
				sw.report(u, "unexpected_entry", "")
			}
			if len(un) > 0 {
				break
			}
			_, derr := sw.s.ReadDir(ctx, rel)
			switch {
			case derr != nil && !vault.IsNotFound(derr):
				return derr
			case derr == nil:
				sw.report(rel, "unexpected_entry", "")
			default:
				sw.report(rel, "tmp_cleaned", "")
			}
		case !owned[e.Name]:
			sw.report(rel, "tmp_orphan", "")
		}
	}
	return nil
}

// unknown reports (row J-O6) entries that do not belong to the archive layout.
func (sw *sweeper) unknown(ctx context.Context) error {
	known := map[string]bool{"packs": true, "catalog": true, "releases": true, "journal": true, "tmp": true, "quarantine": true, "retired": true, ".archive.lock": true}
	top, err := sw.list(ctx, archiveDir)
	if err != nil {
		return err
	}
	for _, e := range top {
		if !known[e.Name] && !tempFileRE.MatchString(e.Name) {
			sw.report(archiveDir+"/"+e.Name, "unexpected_entry", "")
		}
	}
	pk, err := sw.list(ctx, packsDir)
	if err != nil {
		return err
	}
	for _, e := range pk {
		ok := e.Kind == vault.KindFile && (tempFileRE.MatchString(e.Name) || packFileOK(e.Name))
		if !ok {
			sw.report(packsDir+"/"+e.Name, "unexpected_entry", "")
		}
	}
	jr, err := sw.list(ctx, journalDir)
	if err != nil {
		return err
	}
	for _, e := range jr {
		stem, isJSON := strings.CutSuffix(e.Name, ".json")
		if !(e.Kind == vault.KindFile && ((isJSON && ValidTxn(stem)) || tempFileRE.MatchString(e.Name))) {
			sw.report(journalDir+"/"+e.Name, "unexpected_entry", "")
		}
	}
	return nil
}

func packFileOK(name string) bool {
	if stem, ok := strings.CutSuffix(name, ".zip"); ok {
		return ValidPackName(stem)
	}
	if stem, ok := strings.CutSuffix(name, ".index.json"); ok {
		return ValidPackName(stem)
	}
	return false
}
