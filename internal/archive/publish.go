package archive

import (
	"context"

	"github.com/forgia-labs/forgia/internal/vault"
)

// journalSelection rebuilds the transaction Selection from the journal items
// (the selection of the plan, J-P2) and returns the identities in order.
func (r *txnRun) journalSelection() (Selection, []Identity, error) {
	ids := make([]Identity, 0, len(r.j.Items))
	for _, it := range r.j.Items {
		id, err := ParseIdentity(it.Identity)
		if err != nil {
			return Selection{}, nil, err
		}
		ids = append(ids, id)
	}
	return NewSelection(ids...), ids, nil
}

// sourceCheck re-runs Collect for every item under the held vault lock and
// requires every item revision to equal the journal (source_changed).
func (r *txnRun) sourceCheck(ctx context.Context, tx *vault.Tx) error {
	sel, ids, err := r.journalSelection()
	if err != nil {
		return err
	}
	cctx := withLegacyCache(ctx, r.s)
	for i, id := range ids {
		c, err := Collect(cctx, tx, r.s, r.k, id, sel)
		if err != nil {
			return err
		}
		if len(c.Blockers) > 0 {
			return errSourceChanged(r.j.Items[i].Identity)
		}
		rev, err := ManifestOf(c).Revision()
		if err != nil {
			return err
		}
		if rev != r.j.Items[i].ItemRevision {
			return errSourceChanged(r.j.Items[i].Identity)
		}
	}
	return nil
}

func tmpPackRel(txn, name string) string { return tmpDir + "/" + txn + "/" + name + ".zip" }

// publish (step 4): under one short vault lock the sources are compared with
// the journal and every pack is renamed from tmp/<txn>/ to packs/; then every
// pack is verified under the archive lock only; then the empty tmp/<txn>/ is
// removed and the journal moves to published.
func (r *txnRun) publish(ctx context.Context) error {
	err := withVault(ctx, r.s, r.k, r.label("publish.rename"), func(tx *vault.Tx) error {
		if err := r.sourceCheck(ctx, tx); err != nil {
			return err
		}
		for _, jp := range r.j.Packs {
			if err := tx.RenameNoReplace(ctx, tmpPackRel(r.j.Txn, jp.Name), PackRel(jp.Name)); err != nil {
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
	return r.verifyAndPublish(ctx)
}

// verifyPacks verifies every pack of the journal in packs/ with VerifyPack
// (decision 16), outside the vault lock, and remembers the result. A
// verification failure is pack_verification_failed; a missing pack
// pack_missing.
func (r *txnRun) verifyPacks(ctx context.Context, names []string, point bool) error {
	for _, jp := range r.j.Packs {
		if !contains(names, jp.Name) {
			continue
		}
		info, err := VerifyPack(ctx, r.s, r.k, PackRel(jp.Name),
			PackExpect{SHA256: jp.PackSHA256, Size: jp.Size, MembersDigest: jp.MembersDigest}, r.lim)
		if err != nil {
			if vault.IsNotFound(err) {
				return errf(vault.CodeConflict, rulePackMissing, "pack %s is missing", jp.Name)
			}
			if _, ok := RuleOf(err); ok {
				return errPackVerification(jp.Name)
			}
			return err
		}
		r.verified[jp.Name] = info
		if point {
			if err := r.hook("publish.after_verify"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *txnRun) allPackNames() []string {
	out := make([]string, len(r.j.Packs))
	for i, jp := range r.j.Packs {
		out[i] = jp.Name
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// verifyAndPublish verifies all packs in packs/ and moves the journal to
// published (the tail of step 4).
func (r *txnRun) verifyAndPublish(ctx context.Context) error {
	if err := r.verifyPacks(ctx, r.allPackNames(), true); err != nil {
		return err
	}
	err := withVault(ctx, r.s, r.k, r.label("publish.journal"), func(tx *vault.Tx) error {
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
