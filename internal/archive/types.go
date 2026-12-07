package archive

import (
	"github.com/forgia-labs/forgia/internal/records"
)

// Kit bundles what the archive operations need besides the store. Records is
// the wired records kit (its Env.Derived must be the full derived), Schemas the
// archive schemas (built once per process), Step and Trace the observation
// seams (nil means none) and Limits optional lower limits.
type Kit struct {
	Records records.Kit
	Schemas *Schemas
	Step    StepHook
	Trace   func(Event)
	Limits  Limits
}

// Event is one observation of the lock and hash discipline. Op is
// archive.begin, archive.end, vault.begin, vault.end, hash, open or
// remove.hash; Path is project-relative or empty; Name is the call-site label.
type Event struct{ Op, Path, Name string }

func (k Kit) emit(op, path, name string) {
	if k.Trace != nil {
		k.Trace(Event{Op: op, Path: path, Name: name})
	}
}

// Schema constants of the four archive documents.
const (
	SchemaCatalogItem  = "forgia.catalog-item/v1"
	SchemaPackIndex    = "forgia.pack-index/v1"
	SchemaReleaseIndex = "forgia.release-index/v1"
	SchemaJournal      = "forgia.journal/v1"
)

// Item kinds.
const (
	KindFD       = "fd"
	KindSDD      = "sdd"
	KindLegacyFD = "legacy-fd"
)

// Fixed paths (project-relative).
const (
	archiveDir  = ".forgia/archive"
	archiveLock = ".forgia/archive/.archive.lock"
	packsDir    = ".forgia/archive/packs"
	catalogDir  = ".forgia/archive/catalog"
	releasesDir = ".forgia/archive/releases"
	journalDir  = ".forgia/archive/journal"
	tmpDir      = ".forgia/archive/tmp"
	quarantine  = ".forgia/archive/quarantine"
	retiredDir  = ".forgia/archive/retired"
)
