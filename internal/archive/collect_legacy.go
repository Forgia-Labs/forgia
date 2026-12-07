package archive

import (
	"context"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// legacyFDName returns the FD ID a legacy file name belongs to: FD-<id>.md or
// FD-<id>-<slug>.md (slugged files and threat models).
func legacyFDName(name string) (string, bool) {
	stem, ok := strings.CutSuffix(name, ".md")
	if !ok || !strings.HasPrefix(stem, "FD-") {
		return "", false
	}
	rest := stem[len("FD-"):]
	if i := strings.Index(rest, "-"); i >= 0 {
		rest = rest[:i]
	}
	id := "FD-" + rest
	if vault.ValidateID(vault.DocFD, id) != nil {
		return "", false
	}
	return id, true
}

// legacyCache memoizes one vault.ListFDs result for the Collect calls of one
// transaction phase (one plan or one publish compare, under one lock). It is
// carried by the context, bound to one Store and never shared: every phase
// creates its own, so the listing is never reused across runs.
type legacyCache struct {
	s    *vault.Store
	done bool
	recs []*vault.Record
	err  error
}

type legacyCacheKey struct{}

// withLegacyCache returns a context whose Collect calls on s share one legacy
// listing (read on first use). The records are only read by the collectors.
func withLegacyCache(ctx context.Context, s *vault.Store) context.Context {
	return context.WithValue(ctx, legacyCacheKey{}, &legacyCache{s: s})
}

// legacyCacheFrom returns the cache of ctx when it belongs to s.
func legacyCacheFrom(ctx context.Context, s *vault.Store) *legacyCache {
	lc, _ := ctx.Value(legacyCacheKey{}).(*legacyCache)
	if lc == nil || lc.s != s {
		return nil
	}
	return lc
}

// listLegacy is vault.ListFDs, read once per cache when one is present.
func (c *collector) listLegacy() ([]*vault.Record, error) {
	if c.legacy == nil {
		return vault.ListFDs(c.ctx, c.r)
	}
	if !c.legacy.done {
		c.legacy.recs, c.legacy.err = vault.ListFDs(c.ctx, c.r)
		c.legacy.done = true
	}
	return c.legacy.recs, c.legacy.err
}

// legacyListBlock maps a vault.ListFDs failure: a deny policy is a read_denied
// blocker, a parse or format failure a legacy_unreadable blocker, anything
// else an error.
func (c *collector) legacyListBlock(err error, fdDir string) error {
	if vault.CodeOf(err) == vault.CodePolicyDenied {
		c.block("read_denied", fdDir, "a legacy FD candidate is denied for read", "remove the deny pattern or leave the item active")
		return nil
	}
	if code := vault.CodeOf(err); code == vault.CodeInvalidInput || code == vault.CodeConflict || code == vault.CodeUnsupportedFormat {
		c.block("legacy_unreadable", fdDir, "an FD candidate cannot be read: "+err.Error(), "repair or remove the unreadable candidate")
		return nil
	}
	return err
}

// collectLegacy implements the legacy FD row of the packability table.
func collectLegacy(c *collector) error {
	id := c.id.ID
	fdDir := vault.VaultDir + "/fd"
	recs, err := c.listLegacy()
	if err != nil {
		return c.legacyListBlock(err, fdDir)
	}
	var declaring []*vault.Record
	for _, r := range recs {
		stem := strings.TrimSuffix(r.Path[strings.LastIndex(r.Path, "/")+1:], ".md")
		if r.ID == id {
			declaring = append(declaring, r)
		} else if stem == id || strings.HasPrefix(stem, id+"-") {
			c.block("legacy_declaration", r.Path, "the file name names "+id+" but the file declares "+r.ID, "fix the id in the file or rename it")
		}
	}
	switch len(declaring) {
	case 0:
		return invalid("no legacy FD file declares %s", id)
	case 1:
	default:
		for _, r := range declaring {
			c.block("duplicate_id", r.Path, "several files declare "+id, "resolve the duplicate identity first")
		}
	}
	if len(declaring) == 1 {
		rec := declaring[0]
		switch st := rec.String("status"); st {
		case "closed", "rejected", "abandoned":
			c.cand.Terminal = st
		default:
			c.block("not_terminal", rec.Path, "the FD is "+orNone(st)+", only closed, rejected or abandoned FDs are packed", "close the FD first")
		}
	}
	if ok, err := c.s.Exists(fdDir + "/" + id); err != nil {
		return err
	} else if ok {
		c.block("duplicate_id", fdDir+"/"+id, "a paired folder uses the same ID", "resolve the duplicate identity first")
	}

	// the FD files: <ID>.md and <ID>-*.md directly in fd/
	entries, found, err := c.listDir(fdDir)
	if err != nil {
		return err
	}
	if found {
		for _, e := range entries {
			if !strings.HasSuffix(e.Name, ".md") || !(e.Name == id+".md" || strings.HasPrefix(e.Name, id+"-")) {
				continue
			}
			rel := fdDir + "/" + e.Name
			if e.Kind != vault.KindFile {
				c.block("unexpected_entry", rel, "the entry is not a regular file", "remove it or move it out of the item")
				continue
			}
			if err := c.addFile(rel); err != nil {
				return err
			}
		}
	}

	// SDD files
	sdds, err := vault.ListSDDs(c.ctx, c.r, id, false)
	if err != nil {
		code := vault.CodeOf(err)
		switch {
		case code == vault.CodePolicyDenied:
			c.block("read_denied", vault.VaultDir+"/sdd/"+id, "a legacy SDD candidate is denied for read", "remove the deny pattern or leave the item active")
		case code == vault.CodeInvalidInput || code == vault.CodeConflict || code == vault.CodeUnsupportedFormat:
			c.block("legacy_unreadable", vault.VaultDir+"/sdd/"+id, "an SDD candidate cannot be read: "+err.Error(), "repair or remove the unreadable candidate")
		default:
			return err
		}
	}
	for _, r := range sdds {
		switch st := r.String("status"); st {
		case "done", "cancelled", "failed":
		default:
			c.block("legacy_sdd_not_terminal", r.Path, "the SDD is "+orNone(st)+", legacy SDDs must be done, cancelled or failed",
				"mark it cancelled with sdd_update")
		}
	}
	sddDir := vault.VaultDir + "/sdd/" + id
	ents, found, err := c.listDir(sddDir)
	if err != nil {
		return err
	}
	if found {
		for _, e := range ents {
			rel := sddDir + "/" + e.Name
			switch {
			case e.Kind == vault.KindDir:
				c.block("unexpected_entry", rel, "a subdirectory in the legacy SDD folder", "move it out of the item")
			case strings.HasPrefix(e.Name, "_") || strings.HasPrefix(e.Name, "."):
				c.warn("excluded_file_left", rel, "the file is excluded from the item and stays active", "")
			case e.Kind != vault.KindFile:
				c.block("unexpected_entry", rel, "the entry is not a regular file", "remove it or move it out of the item")
			default:
				if err := c.addFile(rel); err != nil {
					return err
				}
			}
		}
	}
	return c.finish()
}

// Discover lists every active identity that could be an item: paired SDD
// folders, paired FD folders and legacy FD candidates (by file name). It lists
// directories only and never hashes content.
func Discover(ctx context.Context, s *vault.Store, k Kit) ([]Identity, error) {
	var out []Identity
	fds, err := vault.PairedFDIDs(ctx, s)
	if err != nil {
		return nil, err
	}
	for _, fd := range fds {
		out = append(out, Identity{Kind: KindFD, ID: fd})
		sdds, err := vault.PairedSDDIDs(ctx, s, fd)
		if err != nil {
			return nil, err
		}
		for _, sdd := range sdds {
			out = append(out, Identity{Kind: KindSDD, FD: fd, ID: sdd})
		}
	}
	entries, err := s.ReadDir(ctx, vault.VaultDir+"/fd")
	if err != nil && !vault.IsNotFound(err) {
		return nil, err
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Kind != vault.KindFile {
			continue
		}
		if id, ok := legacyFDName(e.Name); ok && !seen[id] {
			seen[id] = true
			out = append(out, Identity{Kind: KindLegacyFD, ID: id})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Base() < out[j].Base() })
	return out, nil
}
