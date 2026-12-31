package migration

import (
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

const archiveWarning = "The packs of the archive stay only in the backup, and the new vault does not know the archived identifiers: do not reuse them."

// remaining gives every leaf entry of the head that no rule took a
// disposition: a denied path is manual (listed by path and kind, never read),
// everything else is never imported and is counted by category.
func (b *builder) remaining() error {
	lists := map[string][]string{}
	for _, e := range b.inv.entries {
		if e.Outside || !e.leaf() && !(e.Kind == vault.KindDir && (e.Denied || e.Unreadable)) {
			continue
		}
		if _, done := b.disp[e.Path]; done {
			continue
		}
		if e.Denied {
			b.manual(ManualItem{Path: e.Path, Kind: string(e.Kind), Form: "denied-path", Reason: ReasonPolicyDenied,
				Detail: "the policy denies reading this path; it was listed by path and kind and never read"})
			b.disp[e.Path] = dispManual
			continue
		}
		category := CategoryUnrecognised
		top, _, _ := strings.Cut(ignoreRel(e.Path), "/")
		if c, never := neverImported[top]; never {
			category = c
		} else if strings.Contains(e.Path, "/_templates/") {
			category = CategoryTemplates
		}
		b.disp[e.Path] = category
		lists[category] = append(lists[category], e.Path)
	}
	// Entries that a step gave a category directly.
	for p, d := range b.disp {
		switch d {
		case CategoryTemplates, CategoryLegacyArchitecture:
			if !contains(lists[d], p) {
				lists[d] = append(lists[d], p)
			}
		}
	}
	for category, paths := range lists {
		sort.Strings(paths)
		n := len(paths)
		c := Category{Category: category, Count: &n, Paths: paths}
		if category == CategoryArchive {
			c.Warning = archiveWarning
			b.plan.Manual = append(b.plan.Manual, ManualItem{Path: vault.VaultDir + "/archive", Kind: "archive", Form: "archive",
				Reason: ReasonNotImported, BackupPath: BackupName + "/archive", Detail: archiveWarning})
		}
		b.plan.NotImported = append(b.plan.NotImported, c)
	}
	// logs/ and run/ are outside the source head: they are never imported and
	// never counted, whether or not they exist.
	for _, category := range []string{CategoryLogs, CategoryRun} {
		b.plan.NotImported = append(b.plan.NotImported, Category{Category: category, OutsideHead: true})
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
