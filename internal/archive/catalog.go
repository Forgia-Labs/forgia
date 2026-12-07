package archive

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// CatalogItem is the mapping of a catalog item document.
type CatalogItem struct {
	Kind, ID, FD, Identity, ItemRevision        string // FD only for kind sdd
	Sequence                                    int
	Terminal, ContractRevision, ArchivedAt, Txn string // ContractRevision empty for legacy-fd
	Files                                       []File
}

type catalogJSON struct {
	Schema           string     `json:"schema"`
	Kind             string     `json:"kind"`
	ID               string     `json:"id"`
	FD               string     `json:"fd,omitempty"`
	Identity         string     `json:"identity"`
	ItemRevision     string     `json:"item_revision"`
	Sequence         int        `json:"sequence"`
	Terminal         string     `json:"terminal"`
	ContractRevision string     `json:"contract_revision,omitempty"`
	ArchivedAt       string     `json:"archived_at"`
	Txn              string     `json:"txn"`
	Files            []fileJSON `json:"files"`
}

// ItemRel returns the project-relative path of a catalog item.
func ItemRel(id Identity, itemRevision string) string {
	return catalogDirOf(id) + "/" + itemRevision + ".json"
}

func catalogDirOf(id Identity) string {
	switch id.Kind {
	case KindSDD:
		return catalogDir + "/sdd/" + id.FD + "/" + id.ID
	case KindLegacyFD:
		return catalogDir + "/legacy-fd/" + id.ID
	}
	return catalogDir + "/fd/" + id.ID
}

// ItemIdentity returns the base identity of an item with Revision set to its
// item revision.
func ItemIdentity(it CatalogItem) Identity {
	return Identity{Kind: it.Kind, FD: it.FD, ID: it.ID, Revision: it.ItemRevision}
}

func termsOf(kind string) map[string]bool {
	if kind == KindSDD {
		return map[string]bool{"finalized": true, "cancelled": true}
	}
	return map[string]bool{"closed": true, "rejected": true, "abandoned": true}
}

// inScope reports whether a logical path lies in the item's own roots.
func inScope(it CatalogItem, p string) bool {
	switch it.Kind {
	case KindSDD:
		return strings.HasPrefix(p, "fd/"+it.FD+"/sdd/"+it.ID+"/")
	case KindFD:
		rest, ok := strings.CutPrefix(p, "fd/"+it.ID+"/")
		return ok && rest != "" && !strings.Contains(rest, "/")
	case KindLegacyFD:
		if rest, ok := strings.CutPrefix(p, "sdd/"+it.ID+"/"); ok {
			return rest != "" && !strings.Contains(rest, "/")
		}
		rest, ok := strings.CutPrefix(p, "fd/")
		if !ok || strings.Contains(rest, "/") || !strings.HasSuffix(rest, ".md") {
			return false
		}
		return rest == it.ID+".md" || strings.HasPrefix(rest, it.ID+"-")
	}
	return false
}

// validateItem applies the field forms and the Go rules of section 2:
// catalog_identity, catalog_revision, catalog_sorted, catalog_scope,
// path_invalid and path_case_collision.
func validateItem(it CatalogItem) error {
	bad := func(rule, format string, args ...any) error { return errf(vault.CodeConflict, rule, format, args...) }
	id := Identity{Kind: it.Kind, FD: it.FD, ID: it.ID}
	switch it.Kind {
	case KindFD, KindLegacyFD:
		if it.FD != "" || vault.ValidateID(vault.DocFD, it.ID) != nil {
			return bad("catalog_identity", "the id does not fit the kind %s", it.Kind)
		}
	case KindSDD:
		if vault.ValidateID(vault.DocFD, it.FD) != nil || vault.ValidateID(vault.DocSDD, it.ID) != nil {
			return bad("catalog_identity", "the ids do not fit the kind sdd")
		}
	default:
		return bad("catalog_identity", "unknown kind %q", it.Kind)
	}
	if it.Identity != id.Base() {
		return bad("catalog_identity", "the identity does not match kind, id and fd")
	}
	if it.Sequence < 1 || it.Sequence > 1<<31-1 {
		return bad("catalog_sequence", "the sequence is out of range")
	}
	if !termsOf(it.Kind)[it.Terminal] {
		return bad("catalog_terminal", "terminal %q does not fit kind %s", it.Terminal, it.Kind)
	}
	switch {
	case it.Kind == KindLegacyFD && it.ContractRevision != "":
		return bad("catalog_identity", "a legacy FD item has no contract revision")
	case it.Kind != KindLegacyFD && !validRev(it.ContractRevision):
		return bad("catalog_identity", "the contract revision is missing or malformed")
	}
	if !validRev(it.ItemRevision) || !validTime(it.ArchivedAt) || !ValidTxn(it.Txn) {
		return bad("catalog_identity", "a revision, time or transaction field is malformed")
	}
	if len(it.Files) < 1 || len(it.Files) > MaxItemFiles {
		return bad("catalog_sorted", "an item has 1 to %d files", MaxItemFiles)
	}
	paths := make([]string, len(it.Files))
	for i, f := range it.Files {
		if err := ValidLogicalPath(f.LogicalPath); err != nil {
			return asConflict(err)
		}
		if !validRev(f.SHA256) || f.Size < 0 || f.Size > MaxMemberBytes {
			return bad("catalog_identity", "file %d has a malformed digest or size", i)
		}
		if i > 0 && it.Files[i-1].LogicalPath >= f.LogicalPath {
			return bad("catalog_sorted", "files are not strictly sorted by logical path at %d", i)
		}
		if !inScope(it, f.LogicalPath) {
			return bad("catalog_scope", "file %d lies outside the roots of the item", i)
		}
		paths[i] = f.LogicalPath
	}
	if err := CheckCaseCollisions(paths); err != nil {
		return asConflict(err)
	}
	rev, err := Manifest{Kind: it.Kind, ID: it.ID, FD: it.FD, Files: it.Files}.Revision()
	if err != nil || rev != it.ItemRevision {
		return bad("catalog_revision", "the item revision is not the digest of the manifest")
	}
	return nil
}

// NewCatalogItem derives Kind, ID, FD and Identity from id, requires the
// manifest digest to equal itemRevision, sorts the files and validates.
func NewCatalogItem(id Identity, itemRevision string, sequence int, terminal, contractRevision, archivedAt, txn string, files []File) (CatalogItem, error) {
	it := CatalogItem{Kind: id.Kind, ID: id.ID, FD: id.FD, Identity: id.Base(), ItemRevision: itemRevision, Sequence: sequence,
		Terminal: terminal, ContractRevision: contractRevision, ArchivedAt: archivedAt, Txn: txn, Files: sortedFiles(files)}
	if err := validateItem(it); err != nil {
		return CatalogItem{}, asInvalid(err)
	}
	return it, nil
}

func asInvalid(err error) error {
	if e, ok := err.(*Error); ok {
		c := *e
		v := *e.V
		v.Code = vault.CodeInvalidInput
		c.V = &v
		return &c
	}
	return err
}

// MarshalItem returns the canonical item plus a newline (size checked).
func MarshalItem(it CatalogItem) ([]byte, error) {
	if err := validateItem(it); err != nil {
		return nil, asInvalid(err)
	}
	doc := catalogJSON{Schema: SchemaCatalogItem, Kind: it.Kind, ID: it.ID, FD: it.FD, Identity: it.Identity,
		ItemRevision: it.ItemRevision, Sequence: it.Sequence, Terminal: it.Terminal, ContractRevision: it.ContractRevision,
		ArchivedAt: it.ArchivedAt, Txn: it.Txn, Files: make([]fileJSON, len(it.Files))}
	for i, f := range it.Files {
		doc.Files[i] = fileJSON{f.LogicalPath, f.SHA256, f.Size}
	}
	c, err := contract.CanonicalOf(doc)
	if err != nil {
		return nil, invalid("the catalog item cannot be encoded")
	}
	c = append(c, '\n')
	if len(c) > maxStoredDoc {
		return nil, errf(vault.CodeInvalidInput, "document_too_large", "the catalog item exceeds the %d byte limit", maxStoredDoc)
	}
	return c, nil
}

// ParseItem validates b (schema, then the Go rules) and checks that rel is
// the path the item belongs at.
func ParseItem(sc *Schemas, rel string, b []byte) (*CatalogItem, error) {
	if err := sc.check(SchemaCatalogItem, rel, b, "schema"); err != nil {
		return nil, err
	}
	var d catalogJSON
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, errCause(vault.CodeConflict, "json_invalid", err, "the catalog item does not decode")
	}
	it := CatalogItem{Kind: d.Kind, ID: d.ID, FD: d.FD, Identity: d.Identity, ItemRevision: d.ItemRevision, Sequence: d.Sequence,
		Terminal: d.Terminal, ContractRevision: d.ContractRevision, ArchivedAt: d.ArchivedAt, Txn: d.Txn}
	for _, f := range d.Files {
		it.Files = append(it.Files, File{LogicalPath: f.LogicalPath, SHA256: f.SHA256, Size: f.Size})
	}
	if err := validateItem(it); err != nil {
		return nil, err
	}
	want := ItemRel(Identity{Kind: it.Kind, FD: it.FD, ID: it.ID}, it.ItemRevision)
	if rel != want {
		if path.Base(rel) != path.Base(want) {
			return nil, errf(vault.CodeConflict, "catalog_revision", "the file name is not the item revision")
		}
		return nil, errf(vault.CodeConflict, "catalog_identity", "the item is filed under another identity")
	}
	return &it, nil
}

// CreateItem publishes the item create-once; identical bytes are accepted,
// different bytes are catalog_conflict.
func CreateItem(tx *vault.Tx, it CatalogItem) error {
	data, err := MarshalItem(it)
	if err != nil {
		return err
	}
	return createOnce(tx, ItemRel(Identity{Kind: it.Kind, FD: it.FD, ID: it.ID}, it.ItemRevision), data, "catalog_conflict")
}

func corrupt(rel string, err error) error {
	e := errf(vault.CodeConflict, "catalog_corrupt", "the catalog item %s is corrupt", rel)
	e.Issues = issuesOf(err, rel)
	e.V.Err = err
	return e
}

// ReadCatalog returns the valid items of one identity in sequence order. An
// invalid item or a duplicate sequence is catalog_corrupt (fail closed,
// contained to this identity). A missing directory is no items; .tmp-*
// leftovers and foreign names are ignored (verify reports them). It takes no
// lock.
func ReadCatalog(ctx context.Context, s *vault.Store, k Kit, id Identity) ([]CatalogItem, error) {
	dir := catalogDirOf(id)
	entries, err := s.ReadDir(ctx, dir)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var items []CatalogItem
	for _, e := range entries {
		rev, ok := strings.CutSuffix(e.Name, ".json")
		if !ok || !validRev(rev) {
			continue
		}
		rel := dir + "/" + e.Name
		if e.Kind != vault.KindFile {
			return nil, corrupt(rel, errf(vault.CodeConflict, "unexpected_entry", "the catalog entry is not a regular file"))
		}
		doc, err := s.ReadFile(ctx, rel, maxStoredDoc)
		if err != nil {
			var ve *vault.Error
			if errors.As(err, &ve) && ve.Code == vault.CodeInvalidInput && ve.Err == nil {
				return nil, corrupt(rel, errf(vault.CodeConflict, "document_too_large", "the catalog item exceeds the document limit"))
			}
			return nil, err
		}
		it, err := ParseItem(k.Schemas, rel, doc.Data)
		if err != nil {
			return nil, corrupt(rel, err)
		}
		items = append(items, *it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Sequence < items[j].Sequence })
	for i := 1; i < len(items); i++ {
		if items[i-1].Sequence == items[i].Sequence {
			return nil, corrupt(dir, errf(vault.CodeConflict, "catalog_sequence", "two items of %s share the sequence %d", id.Base(), items[i].Sequence))
		}
	}
	return items, nil
}

// selectItem applies the selection rule: an item with terminal finalized wins
// (the greatest sequence among those), otherwise the greatest sequence.
func selectItem(items []CatalogItem) (CatalogItem, bool) {
	var best CatalogItem
	found := false
	for _, it := range items {
		if !found {
			best, found = it, true
			continue
		}
		bf, f := best.Terminal == "finalized", it.Terminal == "finalized"
		switch {
		case f && !bf:
			best = it
		case f == bf && it.Sequence > best.Sequence:
			best = it
		}
	}
	return best, found
}

func asVault(err error, target **vault.Error) bool { return errors.As(err, target) }
