package archive

import (
	"context"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// ItemSummary is the one-line description of a catalog item (Identity is the
// base identity).
type ItemSummary struct {
	Identity, ItemRevision, Terminal, ContractRevision, ArchivedAt string
	Sequence, Files                                                int
}

// ListFilter narrows ListItems; empty fields match everything. FD matches the
// parent FD of an SDD item and the ID of an FD item.
type ListFilter struct{ Kind, FD string }

// CatalogCounts counts distinct identities per kind and all revisions.
type CatalogCounts struct{ FDs, SDDs, LegacyFDs, Revisions int }

// ArchivedIssue is the finding for an archived ID found through an active read.
func ArchivedIssue(identity string, sum ItemSummary) contract.Issue {
	return contract.Issue{Rule: "archived", Severity: contract.SeverityError, Path: identity + "@" + sum.ItemRevision,
		Message: identity + " is archived (" + sum.Terminal + ")", Repair: "archive_get / forgia archive extract"}
}

type scannedItem struct {
	Item CatalogItem
	Rel  string
}

// scanCatalog reads every catalog item. Findings are issues (corrupt items,
// leftovers, foreign entries); policy and I/O failures are errors. No lock.
func scanCatalog(ctx context.Context, s *vault.Store, k Kit) ([]scannedItem, []contract.Issue, error) {
	var items []scannedItem
	var issues []contract.Issue
	readDir := func(rel string) ([]vault.DirEntry, error) {
		ents, err := s.ReadDir(ctx, rel)
		if err != nil {
			if vault.IsNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		return ents, nil
	}
	leaf := func(dir string) error {
		ents, err := readDir(dir)
		if err != nil {
			return err
		}
		for _, e := range ents {
			rel := dir + "/" + e.Name
			rev, isJSON := strings.CutSuffix(e.Name, ".json")
			switch {
			case isTempName(e.Name):
				issues = append(issues, warning("temp_leftover", rel, "a temporary file of an interrupted catalog write", "forgia archive recover"))
			case !isJSON || !validRev(rev) || e.Kind != vault.KindFile:
				issues = append(issues, warning("unexpected_entry", rel, "the entry is not a catalog item", ""))
			default:
				doc, err := s.ReadFile(ctx, rel, maxStoredDoc)
				if err != nil {
					var ve *vault.Error
					if asVault(err, &ve) && ve.Code == vault.CodeInvalidInput && ve.Err == nil {
						issues = append(issues, issue("catalog_corrupt", rel, "the catalog item exceeds the document limit", "restore the item"))
						continue
					}
					return err
				}
				it, perr := ParseItem(k.Schemas, rel, doc.Data)
				if perr != nil {
					rule, _ := RuleOf(perr)
					issues = append(issues, issue("catalog_corrupt", rel, "the catalog item is invalid ("+rule+")", "restore the item"))
					continue
				}
				items = append(items, scannedItem{Item: *it, Rel: rel})
			}
		}
		return nil
	}
	for _, kind := range []string{KindFD, KindLegacyFD, KindSDD} {
		top := catalogDir + "/" + kind
		fds, err := readDir(top)
		if err != nil {
			return nil, nil, err
		}
		for _, fd := range fds {
			rel := top + "/" + fd.Name
			if fd.Kind != vault.KindDir || vault.ValidateID(vault.DocFD, fd.Name) != nil {
				issues = append(issues, warning("unexpected_entry", rel, "the entry is not an FD directory of the catalog", ""))
				continue
			}
			if kind != KindSDD {
				if err := leaf(rel); err != nil {
					return nil, nil, err
				}
				continue
			}
			sdds, err := readDir(rel)
			if err != nil {
				return nil, nil, err
			}
			for _, sd := range sdds {
				srel := rel + "/" + sd.Name
				if sd.Kind != vault.KindDir || vault.ValidateID(vault.DocSDD, sd.Name) != nil {
					issues = append(issues, warning("unexpected_entry", srel, "the entry is not an SDD directory of the catalog", ""))
					continue
				}
				if err := leaf(srel); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	// duplicate sequences per identity
	seen := map[string]string{}
	for _, it := range items {
		key := it.Item.Identity + "#" + itoa64(int64(it.Item.Sequence))
		if prev, ok := seen[key]; ok {
			issues = append(issues, issue("catalog_corrupt", it.Rel, "the sequence repeats the one of "+prev, "restore the catalog"))
			continue
		}
		seen[key] = it.Rel
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Item.Identity != items[j].Item.Identity {
			return items[i].Item.Identity < items[j].Item.Identity
		}
		return items[i].Item.Sequence < items[j].Item.Sequence
	})
	return items, issues, nil
}

func failOnCorrupt(issues []contract.Issue) error {
	for _, is := range issues {
		if is.Rule == "catalog_corrupt" {
			e := errf(vault.CodeConflict, "catalog_corrupt", "the catalog is corrupt: %s", is.Path)
			e.Issues = issues
			return e
		}
	}
	return nil
}

func summaryOf(it CatalogItem) ItemSummary {
	return ItemSummary{Identity: it.Identity, ItemRevision: it.ItemRevision, Terminal: it.Terminal,
		ContractRevision: it.ContractRevision, ArchivedAt: it.ArchivedAt, Sequence: it.Sequence, Files: len(it.Files)}
}

// ListItems lists every catalog item (all revisions) sorted by identity and
// sequence. A corrupt catalog is catalog_corrupt. It takes no lock.
func ListItems(ctx context.Context, s *vault.Store, k Kit, filter ListFilter) ([]ItemSummary, error) {
	items, issues, err := scanCatalog(ctx, s, k)
	if err != nil {
		return nil, err
	}
	if err := failOnCorrupt(issues); err != nil {
		return nil, err
	}
	out := []ItemSummary{}
	for _, it := range items {
		if filter.Kind != "" && it.Item.Kind != filter.Kind {
			continue
		}
		if filter.FD != "" {
			fd := it.Item.ID
			if it.Item.Kind == KindSDD {
				fd = it.Item.FD
			}
			if fd != filter.FD {
				continue
			}
		}
		out = append(out, summaryOf(it.Item))
	}
	return out, nil
}

// Counts counts distinct identities per kind and all revisions. It takes no lock.
func Counts(ctx context.Context, s *vault.Store, k Kit) (CatalogCounts, error) {
	items, issues, err := scanCatalog(ctx, s, k)
	if err != nil {
		return CatalogCounts{}, err
	}
	if err := failOnCorrupt(issues); err != nil {
		return CatalogCounts{}, err
	}
	var c CatalogCounts
	seen := map[string]bool{}
	for _, it := range items {
		c.Revisions++
		if seen[it.Item.Kind+"|"+it.Item.Identity] {
			continue
		}
		seen[it.Item.Kind+"|"+it.Item.Identity] = true
		switch it.Item.Kind {
		case KindFD:
			c.FDs++
		case KindSDD:
			c.SDDs++
		case KindLegacyFD:
			c.LegacyFDs++
		}
	}
	return c, nil
}
