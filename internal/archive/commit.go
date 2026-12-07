package archive

import (
	"context"

	"github.com/forgia-labs/forgia/internal/vault"
)

// commitIndex derives the index of a verified pack (decision 5): pack, hash and
// size from the journal, txn and created_at from the journal, members from the
// observed verified members.
func (r *txnRun) commitIndex(jp JournalPack) (PackIndex, error) {
	info := r.verified[jp.Name]
	if info == nil {
		return PackIndex{}, errPackVerification(jp.Name)
	}
	return NewPackIndex(jp.Name, jp.PackSHA256, jp.Size, r.j.Txn, r.j.CreatedAt, info.Members)
}

// commitItem derives the catalog item of a new journal item from the members
// of its verified pack and requires the manifest revision to equal the
// journaled one (catalog_conflict otherwise).
func (r *txnRun) commitItem(ji JournalItem) (CatalogItem, error) {
	info := r.verified[ji.Pack]
	if info == nil {
		return CatalogItem{}, errPackVerification(ji.Pack)
	}
	id, err := ParseIdentity(ji.Identity)
	if err != nil {
		return CatalogItem{}, err
	}
	files, err := FilesFromMembers(info.Members, ji.ItemRevision)
	if err != nil {
		return CatalogItem{}, errf(vault.CodeConflict, ruleCatalogConflict, "the pack members of %s do not rebuild the item", ji.Identity)
	}
	it, err := NewCatalogItem(id, ji.ItemRevision, ji.Sequence, ji.Terminal, ji.ContractRevision, ji.ArchivedAt, r.j.Txn, files)
	if err != nil {
		return CatalogItem{}, errf(vault.CodeConflict, ruleCatalogConflict, "the pack members of %s do not rebuild the item revision", ji.Identity)
	}
	return it, nil
}

// commit (step 5), under one short vault lock: the index of every pack (the
// commit marker), then the catalog item of every new item, then the journal
// moves to committed. Existing files must equal the expected bytes: a
// different index or item is index_conflict or catalog_conflict (decision 8).
func (r *txnRun) commit(ctx context.Context) error {
	indexes := make([]PackIndex, 0, len(r.j.Packs))
	for _, jp := range r.j.Packs {
		ix, err := r.commitIndex(jp)
		if err != nil {
			return err
		}
		indexes = append(indexes, ix)
	}
	var items []CatalogItem
	for _, ji := range r.j.Items {
		if ji.Action != "new" {
			continue
		}
		it, err := r.commitItem(ji)
		if err != nil {
			return err
		}
		items = append(items, it)
	}
	err := withVault(ctx, r.s, r.k, r.label("commit"), func(tx *vault.Tx) error {
		for _, ix := range indexes {
			if err := CreateIndex(tx, ix); err != nil {
				if rule, _ := RuleOf(err); rule == ruleIndexConflict {
					r.foreign[IndexRel(ix.Pack)] = true
				}
				return err
			}
			if err := r.hook("commit.after_index"); err != nil {
				return err
			}
		}
		for _, it := range items {
			if err := CreateItem(tx, it); err != nil {
				return err
			}
			if err := r.hook("commit.after_item"); err != nil {
				return err
			}
		}
		return r.replaceIn(ctx, tx, "committed", nil)
	})
	if err != nil {
		return err
	}
	return r.hook("committed.after_journal")
}
