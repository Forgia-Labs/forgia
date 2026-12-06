package records

import (
	"context"
	"path"
	"sort"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// repairMaxBytes bounds the files hashed before they are removed.
const repairMaxBytes = 2 << 20

// RepairAttempts removes Forgia's own uncommitted files of one SDD, under the
// caller's vault lock: first the .tmp-* leftovers of every committed attempt
// directory, its contract/ directory and the SDD directory; then, for every
// incomplete directory (no attempt.json), its temp files, each known file
// (contract copies, bundle.json; hashed and removed by digest) and the empty
// directories. Any other entry is a blocker: it is reported and never removed.
// Committed record files are never touched. These are the only deletions of
// this package. Running it twice is a no-op; a crash leaves a subset removed
// and the next run converges. Result: {removed[], blockers[], incomplete_before[]}.
func RepairAttempts(ctx context.Context, tx *vault.Tx, k Kit, fd, sdd string) (map[string]any, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	st, err := loadSDDMode(ctx, tx.Store, k.Schemas, fd, sdd, false)
	if err != nil {
		return nil, err
	}
	removed := []string{}
	var blockers []contract.Issue
	incBefore := []string{}
	temps := func(dir string) error {
		res, err := tx.RemoveTemps(ctx, dir)
		for _, n := range res.Removed {
			removed = append(removed, dir+"/"+n)
		}
		return err
	}
	for _, a := range st.Attempts {
		if err := temps(a.Dir); err != nil {
			return nil, err
		}
		if err := temps(a.Dir + "/" + dirContract); err != nil {
			return nil, err
		}
	}
	if err := temps(sddDir(fd, sdd)); err != nil {
		return nil, err
	}
	for _, d := range st.Incomplete {
		incBefore = append(incBefore, d.ID)
		if err := temps(d.Dir); err != nil {
			return nil, err
		}
		if d.HasContract {
			if err := temps(d.Dir + "/" + dirContract); err != nil {
				return nil, err
			}
		}
		// re-read what is left after the temp removal
		ents, err := tx.ReadDir(ctx, d.Dir)
		if err != nil {
			return nil, err
		}
		blocked := false
		contractLeft := 0
		known := map[string]bool{fileBundle: true}
		cknown := map[string]bool{sdd + ".json": true, sdd + ".md": true, fd + ".json": true, fd + ".md": true}
		var files []string
		for _, e := range ents {
			switch {
			case e.Name == dirContract && e.Kind == vault.KindDir:
				ce, err := tx.ReadDir(ctx, d.Dir+"/"+dirContract)
				if err != nil {
					return nil, err
				}
				for _, c := range ce {
					if cknown[c.Name] && c.Kind == vault.KindFile {
						files = append(files, dirContract+"/"+c.Name)
					} else {
						blocked = true
						contractLeft++
						blockers = append(blockers, issue(RuleUnexpectedEntry, d.Dir+"/"+dirContract+"/"+c.Name, "",
							"an unexpected entry in an incomplete attempt directory is not removed", "inspect and remove it by hand"))
					}
				}
			case known[e.Name] && e.Kind == vault.KindFile:
				files = append(files, e.Name)
			default:
				blocked = true
				blockers = append(blockers, issue(RuleUnexpectedEntry, d.Dir+"/"+e.Name, "",
					"an unexpected entry in an incomplete attempt directory is not removed", "inspect and remove it by hand"))
			}
		}
		sort.Strings(files)
		for _, f := range files {
			rel := path.Join(d.Dir, f)
			h, err := tx.HashFile(ctx, rel, repairMaxBytes)
			if err != nil {
				return nil, err
			}
			if err := tx.Remove(ctx, rel, h.SHA256, repairMaxBytes, false); err != nil {
				return nil, err
			}
			removed = append(removed, rel)
		}
		if d.HasContract && contractLeft == 0 {
			if err := tx.RemoveEmptyDir(ctx, d.Dir+"/"+dirContract); err != nil {
				return nil, err
			}
			removed = append(removed, d.Dir+"/"+dirContract)
		}
		if !blocked {
			if err := tx.RemoveEmptyDir(ctx, d.Dir); err != nil {
				return nil, err
			}
			removed = append(removed, d.Dir)
		}
	}
	sortIssues(blockers)
	return map[string]any{"removed": toAnyStrings(removed), "blockers": IssuesView(nonNil(blockers)), "incomplete_before": toAnyStrings(incBefore)}, nil
}

func toAnyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}
