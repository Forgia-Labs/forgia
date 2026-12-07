package archive

import (
	"context"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

func kindRank(identity string) int {
	switch {
	case strings.HasPrefix(identity, KindSDD+":"):
		return 0
	case strings.HasPrefix(identity, KindLegacyFD+":"):
		return 2
	}
	return 1
}

// PruneOrder is the fixed prune order of decision 3: sdd items first, then fd
// items, then legacy-fd items, identity order within a kind. It is a pure
// function of the journal items, so recovery uses the same order.
func PruneOrder(items []JournalItem) []JournalItem {
	out := append([]JournalItem(nil), items...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := kindRank(out[i].Identity), kindRank(out[j].Identity)
		if a != b {
			return a < b
		}
		return out[i].Identity < out[j].Identity
	})
	return out
}

// pruneWarn records a finding of the prune (warning and journal note).
func (r *txnRun) pruneWarn(rule, path, msg string) {
	r.warnings = append(r.warnings, warning(rule, path, msg, ""))
	r.notes = append(r.notes, rule+": "+path)
}

// pruneAll prunes the items of the journal in PruneOrder (step 6) when the
// journal asks for it; it returns the identities that were fully pruned.
func (r *txnRun) pruneAll(ctx context.Context) (map[string]bool, error) {
	done := map[string]bool{}
	if !r.j.Prune {
		return done, nil
	}
	rs := NewResolver(r.s, r.k)
	for _, ji := range PruneOrder(r.j.Items) {
		ok, err := r.pruneItem(ctx, rs, ji)
		if err != nil {
			return nil, err
		}
		done[ji.Identity] = ok
	}
	return done, nil
}

// verifyItemInArchive re-locates the item and reads every file through its
// pack (digest checked), outside the vault lock. A failure with a rule is an
// unverified item, never an error.
func (r *txnRun) verifyItemInArchive(ctx context.Context, rs *Resolver, ci *CatalogItem, id Identity) (bool, error) {
	l, err := rs.Locate(ctx, &Item{CatalogItem: *ci, Rel: ItemRel(id, ci.ItemRevision)})
	if err != nil {
		if _, ok := RuleOf(err); ok {
			return false, nil
		}
		return false, err
	}
	for _, f := range ci.Files {
		rc, _, err := rs.openLocated(ctx, l, f.LogicalPath)
		if err == nil {
			_, err = io.Copy(io.Discard, rc)
			_ = rc.Close()
		}
		if err != nil {
			if _, ok := RuleOf(err); ok || vault.CodeOf(err) == vault.CodePolicyDenied {
				return false, nil
			}
			return false, err
		}
	}
	return true, nil
}

// pruneFileRank orders the files of an item: everything below the item root
// (deepest first), then the root files, with finalization.json, lifecycle.json
// and the contract JSON last (decision 12).
func pruneFileRank(id Identity, logical string) int {
	base := path.Base(logical)
	switch {
	case base == "finalization.json" && id.Kind == KindSDD:
		return 2
	case base == "lifecycle.json":
		return 3
	case base == id.ID+".json":
		return 4
	}
	return 1
}

func pruneOrderFiles(id Identity, files []File) []File {
	out := append([]File(nil), files...)
	depth := func(p string) int { return strings.Count(p, "/") }
	root := func(f File) bool {
		switch id.Kind {
		case KindSDD:
			return path.Dir(f.LogicalPath) == "fd/"+id.FD+"/sdd/"+id.ID
		}
		return true
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := root(out[i]), root(out[j])
		if ri != rj {
			return !ri
		}
		if !ri {
			if depth(out[i].LogicalPath) != depth(out[j].LogicalPath) {
				return depth(out[i].LogicalPath) > depth(out[j].LogicalPath)
			}
			return out[i].LogicalPath < out[j].LogicalPath
		}
		a, b := pruneFileRank(id, out[i].LogicalPath), pruneFileRank(id, out[j].LogicalPath)
		if a != b {
			return a < b
		}
		return out[i].LogicalPath < out[j].LogicalPath
	})
	return out
}

// pruneDirs lists the directories to try to remove after the files, deepest
// first (for a paired FD: fd/<FD>/sdd/ and then fd/<FD>/).
func pruneDirs(id Identity, files []File) []string {
	vd := vault.VaultDir + "/"
	switch id.Kind {
	case KindFD:
		return []string{vd + "fd/" + id.ID + "/sdd", vd + "fd/" + id.ID}
	case KindLegacyFD:
		return []string{vd + "sdd/" + id.ID}
	}
	stop := vd + "fd/" + id.FD + "/sdd/" + id.ID
	set := map[string]bool{}
	for _, f := range files {
		for d := path.Dir(vd + f.LogicalPath); len(d) >= len(stop) && strings.HasPrefix(d, stop); d = path.Dir(d) {
			set[d] = true
		}
	}
	var out []string
	for d := range set {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := strings.Count(out[i], "/"), strings.Count(out[j], "/"); a != b {
			return a > b
		}
		return out[i] < out[j]
	})
	return out
}

// pruneItem verifies one item through its pack and removes its active files
// under one short vault lock. It reports whether the item is fully pruned.
func (r *txnRun) pruneItem(ctx context.Context, rs *Resolver, ji JournalItem) (bool, error) {
	id, err := ParseIdentity(ji.Identity)
	if err != nil {
		return false, err
	}
	items, err := ReadCatalog(ctx, r.s, r.k, id)
	if err != nil {
		return false, err
	}
	var ci *CatalogItem
	for i := range items {
		if items[i].ItemRevision == ji.ItemRevision {
			ci = &items[i]
		}
	}
	if ci != nil {
		ok, err := r.verifyItemInArchive(ctx, rs, ci, id)
		if err != nil {
			return false, err
		}
		if !ok {
			ci = nil
		}
	}
	if ci == nil {
		r.pruneWarn("prune_unverified", ji.Identity, "the item does not verify through its pack and keeps its active files")
		return false, nil
	}
	if id.Kind == KindFD {
		ents, err := r.s.ReadDir(ctx, vault.VaultDir+"/fd/"+id.ID+"/sdd")
		if err != nil && !vault.IsNotFound(err) {
			return false, err
		}
		if len(ents) > 0 {
			r.pruneWarn("prune_deferred", ji.Identity, "the FD files stay while SDD folders remain under the FD")
			return false, nil
		}
	}
	kept := false
	deferred := false
	err = withVault(ctx, r.s, r.k, r.label("prune.item"), func(tx *vault.Tx) error {
		if id.Kind == KindFD {
			// An SDD folder added since the check above keeps the FD files.
			ents, err := r.s.ReadDir(ctx, vault.VaultDir+"/fd/"+id.ID+"/sdd")
			if err != nil && !vault.IsNotFound(err) {
				return err
			}
			if len(ents) > 0 {
				deferred = true
				return nil
			}
		}
		for _, f := range pruneOrderFiles(id, ci.Files) {
			rel := vault.VaultDir + "/" + f.LogicalPath
			present, err := tx.Exists(rel)
			if err != nil {
				return err
			}
			err = txRemove(ctx, tx, r.k, "prune.item", rel, f.SHA256, MaxMemberBytes, true)
			if err != nil {
				switch vault.CodeOf(err) {
				case vault.CodePolicyDenied:
					kept = true
					r.pruneWarn("prune_kept_denied", rel, "the file is denied for write and stays active")
					continue
				case vault.CodeConflict:
					kept = true
					r.pruneWarn("prune_kept_changed", rel, "the active file differs from the archived copy and stays active")
					continue
				default:
					return err
				}
			}
			if present {
				if err := r.hook("prune.after_file"); err != nil {
					return err
				}
			}
		}
		for _, d := range pruneDirs(id, ci.Files) {
			present, err := tx.Exists(d)
			if err != nil {
				return err
			}
			err = tx.RemoveEmptyDir(ctx, d)
			if err != nil {
				switch vault.CodeOf(err) {
				case vault.CodeConflict, vault.CodePolicyDenied:
					r.pruneWarn("prune_residue", d, "the directory is not empty and stays")
					continue
				default:
					return err
				}
			}
			if present {
				if err := r.hook("prune.after_dir"); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if deferred {
		r.pruneWarn("prune_deferred", ji.Identity, "the FD files stay while SDD folders remain under the FD")
		return false, nil
	}
	return !kept, nil
}
