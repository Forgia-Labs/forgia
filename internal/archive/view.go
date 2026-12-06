package archive

import "github.com/forgia-labs/forgia/internal/contract"

// The view functions are the only place read-side result keys are built.

// IssuesView renders issues as {rule, severity, path, pointer, message, repair}.
func IssuesView(is []contract.Issue) []map[string]any { return contract.IssuesView(is) }

// ResolveView renders a located item.
func ResolveView(l *Located, warnings []contract.Issue) map[string]any {
	it := l.Item
	files := make([]map[string]any, 0, len(l.Files))
	for _, f := range l.Files {
		files = append(files, map[string]any{"logical_path": f.LogicalPath, "sha256": f.SHA256, "size": f.Size, "pack": f.Pack, "member": f.Member})
	}
	m := map[string]any{"identity": it.Identity, "item_revision": it.ItemRevision, "kind": it.Kind, "id": it.ID,
		"sequence": it.Sequence, "terminal": it.Terminal, "archived_at": it.ArchivedAt, "files": files,
		"warnings": IssuesView(warnings)}
	if it.FD != "" {
		m["fd"] = it.FD
	}
	if it.ContractRevision != "" {
		m["contract_revision"] = it.ContractRevision
	}
	return m
}

// VerifyView renders a verification report.
func VerifyView(r *VerifyReport) map[string]any {
	return map[string]any{"verified": r.Verified, "issues": IssuesView(r.Issues), "counts": map[string]any{
		"packs": r.Counts.Packs, "indexes": r.Counts.Indexes, "items": r.Counts.Items, "releases": r.Counts.Releases,
		"journals_unfinished": r.Counts.JournalsUnfinished, "quarantined": r.Counts.Quarantined, "retired": r.Counts.Retired}}
}

// ReleaseView renders a release creation result.
func ReleaseView(r *ReleaseResult) map[string]any {
	items := make([]map[string]any, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, map[string]any{"identity": it.Identity, "item_revision": it.ItemRevision, "terminal": it.Terminal})
	}
	return map[string]any{"release": r.Release.Release, "summary": r.Release.Summary, "created_at": r.Release.CreatedAt,
		"items": items, "written": r.Written, "view_written": r.ViewWritten}
}

// ListView renders a listing.
func ListView(items []ItemSummary) map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		m := map[string]any{"identity": it.Identity, "item_revision": it.ItemRevision, "terminal": it.Terminal,
			"archived_at": it.ArchivedAt, "sequence": it.Sequence, "files": it.Files}
		if it.ContractRevision != "" {
			m["contract_revision"] = it.ContractRevision
		}
		out = append(out, m)
	}
	return map[string]any{"items": out}
}

// CountsView renders the archived counts.
func CountsView(c CatalogCounts) map[string]any {
	return map[string]any{"fds": c.FDs, "sdds": c.SDDs, "legacy_fds": c.LegacyFDs, "revisions": c.Revisions}
}
