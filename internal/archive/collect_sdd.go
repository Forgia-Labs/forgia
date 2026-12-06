package archive

import (
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// collectSDD implements the paired SDD row of the packability table.
func collectSDD(c *collector) error {
	id := c.id
	ref := contract.Ref{Kind: vault.DocSDD, FD: id.FD, SDD: id.ID}
	paths := ref.Paths()
	p, err := contract.Load(c.ctx, c.s, c.k.Records.Env.Validator, ref)
	if err != nil {
		_, err = c.policyBlock(err, paths.Dir)
		return err
	}
	if p.Absent() {
		c.block("pair_invalid", paths.Dir, "the SDD folder has no contract pair", "restore the pair or leave the item")
		return nil
	}
	c.pairIssueBlockers(paths.JSON, p.Issues)
	lc, _, lcIssues, err := contract.LoadLifecycle(c.ctx, c.s, c.k.Records.Env.Validator, ref)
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
	if p.SDD != nil {
		st, err := contract.EffectiveSDD(lc, p.ContractRevision, id.FD, id.ID, c.k.Records.Env.Derived)
		if err != nil {
			_, err = c.policyBlock(err, paths.Dir)
			return err
		}
		switch {
		case st.Value == contract.StatusFinalized:
			c.cand.Terminal = "finalized"
		case stored == contract.StatusCancelled:
			c.cand.Terminal = "cancelled"
		default:
			c.block("not_terminal", paths.Dir, "the SDD is "+st.Value+" (stored "+orNone(stored)+"), only finalized or cancelled SDDs are packed",
				"finalize the SDD with sdd_finalize or cancel it with lifecycle_set")
		}
	}

	inv, err := records.InventoryOf(c.ctx, c.s, c.k.Records, id.FD, id.ID)
	if err != nil {
		_, err = c.policyBlock(err, paths.Dir)
		return err
	}
	for _, a := range inv.Undecided {
		c.block("attempt_undecided", paths.Dir+"/attempts/"+a, "attempt "+a+" has no decision", "decide the attempt with attempt_decide")
	}
	for _, a := range inv.Incomplete {
		c.block("attempt_incomplete", paths.Dir+"/attempts/"+a, "attempt directory "+a+" is incomplete", "forgia attempt repair")
	}
	for _, t := range inv.Temps {
		c.block("temp_leftover", t, "a temporary file of an interrupted write is left", "forgia attempt repair")
	}
	if inv.ViewStale {
		c.block("view_stale", paths.Dir+"/WORKLOG.md", "WORKLOG.md is not the rendering of the records", "forgia attempt render")
	}
	vi, err := records.Verify(c.ctx, c.s, c.k.Records, id.FD, id.ID)
	if err != nil {
		_, err = c.policyBlock(err, paths.Dir)
		return err
	}
	var bad []string
	for _, is := range vi {
		if is.Severity == contract.SeverityError {
			bad = append(bad, is.Rule)
		}
	}
	if len(bad) > 0 {
		c.block("records_unverified", paths.Dir, "the records do not verify: "+strings.Join(uniq(bad), ", "), "forgia attempt repair or restore the records")
	}

	if err := c.walkSDD(paths.Dir, paths.Dir, id.ID); err != nil {
		return err
	}
	return c.finish()
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

var sddKnownRoot = func(id string) map[string]bool {
	return map[string]bool{id + ".md": true, id + ".json": true, "lifecycle.json": true, "WORKLOG.md": true, "finalization.json": true}
}

// walkSDD lists every regular file below dir (decision 9).
func (c *collector) walkSDD(root, dir, sdd string) error {
	entries, found, err := c.listDir(dir)
	if err != nil || !found {
		return err
	}
	known := sddKnownRoot(sdd)
	for _, e := range entries {
		rel := dir + "/" + e.Name
		switch e.Kind {
		case vault.KindDir:
			logical := strings.TrimPrefix(rel, vault.VaultDir+"/")
			if strings.Count(logical, "/")+1 >= MaxDepth {
				c.block("path_invalid", rel, "the directory is deeper than the logical path limit", "move the files")
				continue
			}
			if err := c.walkSDD(root, rel, sdd); err != nil {
				return err
			}
		case vault.KindFile:
			switch {
			case isTempName(e.Name):
				c.block("temp_leftover", rel, "a temporary file of an interrupted write is left", "forgia attempt repair")
				continue
			case e.Name == "."+sdd+".md.pending":
				c.block("pair_pending", rel, "an interrupted write left a pending Markdown file", "forgia contract repair")
				continue
			}
			if err := c.addFile(rel); err != nil {
				return err
			}
			top := strings.TrimPrefix(rel, root+"/")
			if !known[top] && !strings.HasPrefix(top, "attempts/") {
				c.warn("unexpected_file", rel, "an unknown file is included in the item", "")
			}
		default:
			c.block("unexpected_entry", rel, "the entry is a symlink or a special file", "remove it or move it out of the item")
		}
	}
	return nil
}
