package cmd

import (
	"sync"
	"sync/atomic"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// archiveSchemasBuilds counts the compilations of the archive schemas (the
// wiring test requires exactly one per process).
var archiveSchemasBuilds atomic.Int32

// archiveSchemas compiles the archive schemas once per process.
var archiveSchemas = sync.OnceValues(func() (*archive.Schemas, error) {
	archiveSchemasBuilds.Add(1)
	return archive.NewSchemas(forgia.SchemasFS())
})

// derived returns the Derived answers of the project: the records
// implementation over store (SDD-004) with the catalog Derived (SDD-005A) as
// its inner answer. When the archive schemas cannot be compiled every answer
// is that error (fail closed).
func derived(store *vault.Store, sc *records.Schemas) contract.Derived {
	asc, err := archiveSchemas()
	if err != nil {
		return brokenDerived{err: err}
	}
	return records.NewDerived(store, sc, archive.NewCatalogDerived(store, asc))
}

// brokenDerived answers every question with err.
type brokenDerived struct{ err error }

func (b brokenDerived) AttemptsPresent(string, string) (bool, error)     { return false, b.err }
func (b brokenDerived) UndecidedAttempt(string, string) (bool, error)    { return false, b.err }
func (b brokenDerived) AcceptedFor(string, string, string) (bool, error) { return false, b.err }
func (b brokenDerived) Finalized(string, string) (bool, error)           { return false, b.err }
func (b brokenDerived) Archived(string) (string, string, bool, error)    { return "", "", false, b.err }
func (b brokenDerived) SteeringEvidence(string, string, string) (contract.SteeringEvidence, error) {
	return contract.SteeringEvidence{}, b.err
}

// newKit compiles the contract and record schemas once and wires the records
// Derived and the steering selection into the contract Env. view is passed by
// the caller on every run (see steeringFor); nil means no selection.
func newKit(store *vault.Store, view contract.SteeringView) (records.Kit, error) {
	sc, err := records.NewSchemas(forgia.SchemasFS())
	if err != nil {
		return records.Kit{}, err
	}
	env, err := contract.NewEnv(forgia.SchemasFS(), derived(store, sc))
	if err != nil {
		return records.Kit{}, err
	}
	env.Steering = view
	return records.Kit{Env: env, Schemas: sc}, nil
}
