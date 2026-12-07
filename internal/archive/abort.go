package archive

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// This file holds the removals of Forgia's own transaction data: the content
// of tmp/<txn>/ (decision 9, rows J-P1 and J-O5) and nothing else.

type movePair struct{ from, to string }

// quarantineOwn moves the indexes (first) and then the packs of the journal
// that are found in packs/ to quarantine/<txn>/. A conflicting foreign file
// (r.foreign) stays where it is. Moves hash nothing.
func (r *txnRun) quarantineOwn(ctx context.Context) error {
	qdir := quarantine + "/" + r.j.Txn
	var pairs []movePair
	for _, jp := range r.j.Packs {
		idx := IndexRel(jp.Name)
		if r.foreign[idx] {
			continue
		}
		if ok, err := r.s.Exists(idx); err != nil {
			return err
		} else if ok {
			pairs = append(pairs, movePair{idx, qdir + "/" + jp.Name + ".index.json"})
		}
	}
	for _, jp := range r.j.Packs {
		if ok, err := r.s.Exists(PackRel(jp.Name)); err != nil {
			return err
		} else if ok {
			pairs = append(pairs, movePair{PackRel(jp.Name), qdir + "/" + jp.Name + ".zip"})
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	return withVault(ctx, r.s, r.k, r.label("abort.move"), func(tx *vault.Tx) error {
		for _, p := range pairs {
			if err := tx.RenameNoReplace(ctx, p.from, p.to); err != nil {
				return err
			}
			if err := r.hook("abort.after_action"); err != nil {
				return err
			}
		}
		return nil
	})
}

// abortUnderWay reports whether an own index or pack of the journal is already
// in quarantine/<txn>/ (an abort that crashed after its first move).
func (r *txnRun) abortUnderWay() (bool, error) {
	qdir := quarantine + "/" + r.j.Txn
	for _, jp := range r.j.Packs {
		for _, name := range []string{jp.Name + ".index.json", jp.Name + ".zip"} {
			ok, err := r.s.Exists(qdir + "/" + name)
			if err != nil || ok {
				return ok, err
			}
		}
	}
	return false, nil
}

// cleanTmpTxn empties and removes tmp/<txn>/ (row J-P1): own .tmp-* files with
// the store's temp removal, then each remaining regular file is hashed outside
// the vault lock and removed with the digest under the lock (the one
// documented content hash of decision 20). An unexpected entry is returned
// and stops the removal of the directory. hook runs after each removal.
func cleanTmpTxn(ctx context.Context, s *vault.Store, k Kit, txn, label string, hook func() error) ([]string, error) {
	dir := tmpDir + "/" + txn
	ents, err := s.ReadDir(ctx, dir)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	for _, e := range ents {
		if e.Kind == vault.KindFile && isTempName(e.Name) {
			err := withVault(ctx, s, k, label, func(tx *vault.Tx) error {
				res, err := tx.RemoveTemps(ctx, dir)
				if err != nil {
					return err
				}
				if len(res.Removed) > 0 {
					return hook()
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			break
		}
	}
	ents, err = s.ReadDir(ctx, dir)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var unexpected []string
	for _, e := range ents {
		rel := dir + "/" + e.Name
		if e.Kind != vault.KindFile {
			unexpected = append(unexpected, rel)
			continue
		}
		res, err := hashFile(ctx, s, k, "tmp_clean.hash", rel, MaxPackBytes)
		if err != nil {
			if vault.IsNotFound(err) {
				continue
			}
			return unexpected, err
		}
		err = withVault(ctx, s, k, label, func(tx *vault.Tx) error {
			if err := txRemove(ctx, tx, k, label, rel, res.SHA256, MaxPackBytes, true); err != nil {
				return err
			}
			return hook()
		})
		if err != nil {
			return unexpected, err
		}
	}
	if len(unexpected) > 0 {
		return unexpected, nil
	}
	err = withVault(ctx, s, k, label, func(tx *vault.Tx) error { return dropTmpDir(ctx, tx, txn) })
	return nil, err
}

// removeOwnTemps removes Forgia's own .tmp-<16 hex> files directly in dir and
// returns their names.
func removeOwnTemps(ctx context.Context, tx *vault.Tx, dir string) ([]string, error) {
	res, err := tx.RemoveTemps(ctx, dir)
	return res.Removed, err
}

// dropTmpDir removes the (empty) tmp/<txn>/ directory inside an open closure.
// A directory that is not empty is left for recovery.
func dropTmpDir(ctx context.Context, tx *vault.Tx, txn string) error {
	err := tx.RemoveEmptyDir(ctx, tmpDir+"/"+txn)
	if err != nil && vault.CodeOf(err) == vault.CodeConflict {
		return nil
	}
	return err
}

// cleanTmp is cleanTmpTxn for the journal of this run; unexpected entries
// become warnings.
func (r *txnRun) cleanTmp(ctx context.Context, label string) error {
	un, err := cleanTmpTxn(ctx, r.s, r.k, r.j.Txn, r.label(label), func() error { return r.hook("abort.after_action") })
	for _, u := range un {
		r.warnings = append(r.warnings, contract.Issue{Rule: "unexpected_entry", Severity: contract.SeverityWarning, Path: u,
			Message: "an unexpected entry in the transaction directory was left in place", Repair: "inspect and remove it by hand"})
	}
	return err
}

// abort is the abort path of decision 9: own indexes then packs to
// quarantine/<txn>/, tmp/<txn>/ emptied and removed, the journal aborted with
// the reason. Active sources are never touched.
func (r *txnRun) abort(ctx context.Context, reason string) error {
	if err := r.quarantineOwn(ctx); err != nil {
		return err
	}
	if err := r.cleanTmp(ctx, "abort.tmp_clean"); err != nil {
		return err
	}
	return r.transition(ctx, r.label("abort.journal"), "aborted", func(j *Journal) { j.AbortReason = trunc(reason, 512) })
}

// abortOn aborts for a failure with a rule and returns the original error; a
// failure of the abort itself leaves the journal for recovery.
func (r *txnRun) abortOn(ctx context.Context, cause error) error {
	if !abortable(cause) || (r.j.State != "planned" && r.j.State != "built" && r.j.State != "published") {
		return cause
	}
	rule, _ := RuleOf(cause)
	_ = r.abort(ctx, rule+": "+cause.Error())
	return cause
}
