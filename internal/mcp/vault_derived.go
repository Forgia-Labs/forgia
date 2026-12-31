package mcp

import (
	"sync"
	"sync/atomic"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
)

// archiveSchemasBuilds counts the compilations of the archive schemas (the
// wiring test requires exactly one per process).
var archiveSchemasBuilds atomic.Int32

// archiveSchemas compiles the archive schemas once per process.
var archiveSchemas = sync.OnceValues(func() (*archive.Schemas, error) {
	archiveSchemasBuilds.Add(1)
	return archive.NewSchemas(forgia.SchemasFS())
})

// derived returns the Derived answers of this vault: the records
// implementation over the project store (SDD-004) with the catalog Derived
// (SDD-005A) as its inner answer. p.dv is a test seam. When the record schemas
// cannot be compiled every answer is that error (fail closed).
func (p *VaultProvider) derived() contract.Derived {
	if p.dv != nil {
		return p.dv
	}
	sc, err := p.recordSchemas()
	if err != nil {
		return brokenDerived{err: err}
	}
	asc, err := archiveSchemas()
	if err != nil {
		return brokenDerived{err: err}
	}
	return records.NewDerived(p.store, sc, archive.NewCatalogDerived(p.store, asc))
}

// env returns the contract environment (schemas compiled once) with the
// steering selection given at construction.
func (p *VaultProvider) env() (contract.Env, error) {
	p.envOnce.Do(func() {
		p.envVal, p.envErr = contract.NewEnv(forgia.SchemasFS(), p.derived())
		p.envVal.Steering = p.steering
	})
	return p.envVal, p.envErr
}
