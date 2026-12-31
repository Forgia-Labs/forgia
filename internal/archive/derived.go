package archive

import (
	"context"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// catalogDerived is the catalog implementation of contract.Derived: Archived
// reads catalog items only (never a pack); the other four answers are false
// because archived items are not in the active vault.
type catalogDerived struct {
	s  *vault.Store
	sc *Schemas
}

// NewCatalogDerived returns the catalog Derived over store s. It reads only
// and takes no lock.
func NewCatalogDerived(s *vault.Store, sc *Schemas) contract.Derived {
	return &catalogDerived{s: s, sc: sc}
}

func (d *catalogDerived) AttemptsPresent(string, string) (bool, error)     { return false, nil }
func (d *catalogDerived) UndecidedAttempt(string, string) (bool, error)    { return false, nil }
func (d *catalogDerived) AcceptedFor(string, string, string) (bool, error) { return false, nil }
func (d *catalogDerived) Finalized(string, string) (bool, error)           { return false, nil }
func (d *catalogDerived) SteeringEvidence(string, string, string) (contract.SteeringEvidence, error) {
	return contract.SteeringEvidence{}, nil
}

// Archived implements the selection rule of section 7: an item with terminal
// finalized wins (greatest sequence among those), otherwise the greatest
// sequence. "fd:<ID>" also answers for a legacy-fd item with that ID.
// A corrupt item of the queried identity is an error (catalog_corrupt),
// contained to that identity.
func (d *catalogDerived) Archived(identity string) (string, string, bool, error) {
	id, err := ParseIdentity(identity)
	if err != nil {
		return "", "", false, err
	}
	if id.Revision != "" || (id.Kind != KindFD && id.Kind != KindSDD) {
		return "", "", false, invalid("archived lookup takes fd:<ID> or sdd:<FD>/<ID> without a revision")
	}
	k := Kit{Schemas: d.sc}
	cctx := context.Background()
	kinds := []Identity{id}
	if id.Kind == KindFD {
		kinds = append(kinds, Identity{Kind: KindLegacyFD, ID: id.ID})
	}
	for _, c := range kinds {
		items, err := ReadCatalog(cctx, d.s, k, c)
		if err != nil {
			return "", "", false, err
		}
		if best, ok := selectItem(items); ok {
			return best.ItemRevision, best.Terminal, true, nil
		}
	}
	return "", "", false, nil
}
