package archive

// The functions of this file are the only place the result keys of the write
// side are built (with view.go for the read side).

// PackView renders a pack transaction result.
func PackView(r *PackResult) map[string]any {
	perPack := map[string]int{}
	for _, it := range r.Items {
		if it.Pack != "" {
			perPack[it.Pack]++
		}
	}
	packs := make([]map[string]any, 0, len(r.Packs))
	for _, p := range r.Packs {
		packs = append(packs, map[string]any{"name": p.Name, "sha256": p.SHA256, "size": p.Size,
			"members": len(p.Members), "items": perPack[p.Name]})
	}
	items := make([]map[string]any, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, map[string]any{"identity": it.Identity, "item_revision": it.ItemRevision, "sequence": it.Sequence,
			"terminal": it.Terminal, "action": it.Action, "pack": it.Pack, "pruned": it.Pruned})
	}
	skipped := make([]map[string]any, 0, len(r.Skipped))
	for _, s := range r.Skipped {
		skipped = append(skipped, map[string]any{"identity": s.Identity, "blockers": IssuesView(s.Blockers)})
	}
	return map[string]any{"txn": r.Txn, "kind": "pack", "state": r.State, "prune": r.Prune, "written": r.Written,
		"packs": packs, "items": items, "skipped": skipped, "warnings": IssuesView(r.Warnings)}
}

// RepackView renders a repack result.
func RepackView(r *RepackResult) map[string]any {
	packs := make([]map[string]any, 0, len(r.Packs))
	for _, p := range r.Packs {
		packs = append(packs, map[string]any{"name": p.Name, "sha256": p.SHA256, "size": p.Size, "members": len(p.Members)})
	}
	return map[string]any{"txn": r.Txn, "state": r.State, "written": r.Written, "sources": append([]string{}, r.Sources...),
		"packs": packs, "notes": append([]string{}, r.Notes...)}
}

// RecoverView renders a recovery report.
func RecoverView(r *RecoverReport) map[string]any {
	js := make([]map[string]any, 0, len(r.Journals))
	for _, j := range r.Journals {
		js = append(js, map[string]any{"txn": j.Txn, "from": j.From, "to": j.To, "actions": append([]string{}, j.Actions...)})
	}
	os := make([]map[string]any, 0, len(r.Orphans))
	for _, o := range r.Orphans {
		os = append(os, map[string]any{"path": o.Path, "action": o.Action, "to": o.To})
	}
	return map[string]any{"journals": js, "orphans": os, "warnings": IssuesView(r.Warnings)}
}
