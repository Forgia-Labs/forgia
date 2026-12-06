package archive

import (
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// collectFD implements the paired FD row of the packability table.
func collectFD(c *collector, sel Selection) error {
	id := c.id
	ref := contract.Ref{Kind: vault.DocFD, FD: id.ID}
	paths := ref.Paths()
	v := c.k.Records.Env.Validator
	p, err := contract.Load(c.ctx, c.s, v, ref)
	if err != nil {
		_, err = c.policyBlock(err, paths.Dir)
		return err
	}
	if p.Absent() {
		c.block("pair_invalid", paths.Dir, "the FD folder has no contract pair", "restore the pair or leave the item")
		return nil
	}
	c.pairIssueBlockers(paths.JSON, p.Issues)
	lc, _, lcIssues, err := contract.LoadLifecycle(c.ctx, c.s, v, ref)
	if err != nil {
		_, err = c.policyBlock(err, paths.Lifecycle)
		return err
	}
	c.pairIssueBlockers(paths.Lifecycle, lcIssues)
	c.cand.ContractRevision = p.ContractRevision

	stored := ""
	if lc != nil {
		stored = lc.Status
	}
	switch stored {
	case contract.StatusClosed, contract.StatusRejected, contract.StatusAbandoned:
		c.cand.Terminal = stored
	default:
		c.block("not_terminal", paths.Dir, "the FD is "+orNone(stored)+", only closed, rejected or abandoned FDs are packed",
			"close the FD with lifecycle_set")
	}

	if err := c.fdSlots(p, stored, sel); err != nil {
		return err
	}
	if err := c.legacyTwin(); err != nil {
		return err
	}
	if err := c.walkFD(paths.Dir, id.ID); err != nil {
		return err
	}
	return c.finish()
}

// fdSlots applies decision 8 to every SDD slot (planned_sdds union folders).
func (c *collector) fdSlots(p *contract.Pair, stored string, sel Selection) error {
	slots, issues, err := contract.EnumerateSDDs(c.ctx, c.s, p)
	if err != nil {
		_, err = c.policyBlock(err, p.Paths.Dir)
		return err
	}
	for _, is := range issues {
		c.warn(is.Rule, is.Path, is.Message, is.Repair)
	}
	dir := p.Paths.Dir
	for _, sl := range slots {
		sid := Identity{Kind: KindSDD, FD: c.id.ID, ID: sl.ID}
		base := sid.Base()
		slotPath := dir + "/sdd/" + sl.ID
		archived := false
		items, err := ReadCatalog(c.ctx, c.s, c.k, sid)
		if err != nil {
			if rule, ok := RuleOf(err); ok && rule == "catalog_corrupt" {
				c.block("catalog_corrupt", slotPath, "the catalog item of "+base+" is corrupt", "forgia archive verify")
				continue
			}
			return err
		}
		if len(items) > 0 {
			archived = true // sdd items carry the terminal finalized or cancelled (schema)
		}
		if sl.OnDisk && (stored == contract.StatusRejected || stored == contract.StatusAbandoned) {
			lc, _, _, err := contract.LoadLifecycle(c.ctx, c.s, c.k.Records.Env.Validator, contract.Ref{Kind: vault.DocSDD, FD: c.id.ID, SDD: sl.ID})
			if err != nil {
				blocked, perr := c.policyBlock(err, slotPath+"/lifecycle.json")
				if blocked {
					continue
				}
				return perr
			}
			if lc == nil || lc.Status != contract.StatusCancelled {
				c.block("sdd_not_cancelled", slotPath, "SDD "+sl.ID+" is on disk and not cancelled under a "+stored+" FD",
					"cancel the SDD with lifecycle_set, then archive")
			}
		}
		switch {
		case archived:
		case sl.OnDisk && sel.Has(base):
		case sl.OnDisk:
			c.block("sdd_not_archived", slotPath, "SDD "+sl.ID+" is neither archived nor selected together with the FD",
				"archive the SDD first or select it in the same transaction")
		case stored == contract.StatusClosed:
			c.block("sdd_missing", slotPath, "SDD "+sl.ID+" is planned, absent from disk and not archived", "restore or archive the SDD")
		}
	}
	return nil
}

// legacyTwin reports a legacy FD file that declares the same ID (duplicate_id).
func (c *collector) legacyTwin() error {
	id := c.id.ID
	entries, found, err := c.listDir(vault.VaultDir + "/fd")
	if err != nil || !found {
		return err
	}
	for _, e := range entries {
		if e.Kind != vault.KindFile || !strings.HasSuffix(e.Name, ".md") {
			continue
		}
		if e.Name == id+".md" || strings.HasPrefix(e.Name, id+"-") {
			c.block("duplicate_id", vault.VaultDir+"/fd/"+e.Name, "a legacy FD file names the same ID as the paired folder", "resolve the duplicate identity first")
		}
	}
	recs, err := c.listLegacy()
	if err != nil {
		return c.legacyListBlock(err, vault.VaultDir+"/fd")
	}
	for _, r := range recs {
		if r.ID == id {
			c.block("duplicate_id", r.Path, "a legacy FD file declares the same ID as the paired folder", "resolve the duplicate identity first")
		}
	}
	return nil
}

// walkFD lists the regular files directly in the FD folder (decision 10).
func (c *collector) walkFD(dir, fd string) error {
	entries, found, err := c.listDir(dir)
	if err != nil || !found {
		return err
	}
	known := map[string]bool{fd + ".md": true, fd + ".json": true, "lifecycle.json": true}
	for _, e := range entries {
		rel := dir + "/" + e.Name
		switch e.Kind {
		case vault.KindDir:
			if e.Name != "sdd" {
				c.block("unexpected_entry", rel, "an unknown directory in the FD folder", "remove it or move it out of the item")
			}
		case vault.KindFile:
			switch {
			case isTempName(e.Name):
				c.block("temp_leftover", rel, "a temporary file of an interrupted write is left", "forgia contract repair")
				continue
			case e.Name == "."+fd+".md.pending":
				c.block("pair_pending", rel, "an interrupted write left a pending Markdown file", "forgia contract repair")
				continue
			}
			if err := c.addFile(rel); err != nil {
				return err
			}
			if !known[e.Name] {
				c.warn("unexpected_file", rel, "an unknown file is included in the item", "")
			}
		default:
			c.block("unexpected_entry", rel, "the entry is a symlink or a special file", "remove it or move it out of the item")
		}
	}
	return nil
}
