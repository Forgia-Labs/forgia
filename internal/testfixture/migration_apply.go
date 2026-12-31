package testfixture

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Additions for the tests of `forgia migration apply` (FD-017 SDD-003).

// TryCreateFD is CreateFD that returns the failure instead of ending the
// test: the pair of an FD from PairedFDDoc after edit, through the library
// write path under the vault lock.
func (p *Paired) TryCreateFD(id string, edit func(doc map[string]any)) error {
	p.t.Helper()
	doc := PairedFDDoc(id)
	if edit != nil {
		edit(doc)
	}
	return p.Store.WithLock(context.Background(), func(tx *vault.Tx) error {
		_, _, err := contract.CreateFD(context.Background(), tx, p.Kit.Env, contract.Ref{Kind: vault.DocFD, FD: id},
			p.input(doc), "Because.\n", agent("planner"), p.now())
		return err
	})
}
