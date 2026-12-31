package records

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// AttemptInfo describes one committed attempt for SDD-005 (packability).
type AttemptInfo struct {
	ID       string
	Sequence int
	State    string
	Files    []FileDigest // record files present, with their digests
	Verified bool
	Issues   []contract.Issue
}

// Inventory is what SDD-005 needs to decide whether an SDD is packable: only a
// finalized SDD with no undecided or incomplete attempt and no .tmp-* leftover
// is (the repair text is forgia attempt repair).
type Inventory struct {
	Attempts              []AttemptInfo
	Incomplete, Undecided []string // attempt ids
	Temps                 []string // project-relative paths of .tmp-* leftovers
	Finalized, ViewStale  bool
	Verified              bool
}

// InventoryOf reads the inventory of one SDD. Reads only.
func InventoryOf(ctx context.Context, s *vault.Store, k Kit, fd, sdd string) (Inventory, error) {
	var inv Inventory
	if err := k.check(); err != nil {
		return inv, err
	}
	st, err := loadSDD(ctx, s, k.Schemas, fd, sdd)
	if err != nil {
		return inv, err
	}
	for _, a := range st.Attempts {
		info := AttemptInfo{ID: a.ID, State: a.state(), Verified: a.viewVerified(), Issues: a.viewIssues()}
		if a.Doc != nil {
			info.Sequence = a.Doc.Sequence
		}
		for _, rf := range append(append(append([]*recFile{a.Rec, a.Report}, a.Reviews...), a.Decision), a.Rechecks...) {
			if rf != nil && rf.Data != nil {
				info.Files = append(info.Files, FileDigest{Path: a.Dir + "/" + rf.Name, SHA256: rf.SHA})
			}
		}
		inv.Attempts = append(inv.Attempts, info)
		if a.Decision == nil {
			inv.Undecided = append(inv.Undecided, a.ID)
		}
	}
	for _, d := range st.Incomplete {
		inv.Incomplete = append(inv.Incomplete, d.ID)
	}
	inv.Temps = st.Temps
	inv.Finalized = st.finalized()
	inv.Verified = !st.corrupt() && len(st.RecheckIssues) == 0
	if inv.ViewStale, err = viewStale(ctx, s, k, st); err != nil {
		return inv, err
	}
	return inv, nil
}
