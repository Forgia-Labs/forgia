package archive

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// SourceFile is one active file of a candidate; Rel is project-relative.
type SourceFile struct {
	Rel, LogicalPath, SHA256 string
	Size                     int64
}

// Candidate is the read-only result of Collect: the files and digests of an
// item, its terminal state and the findings. Blockers make it unpackable.
type Candidate struct {
	Identity                   Identity
	Terminal, ContractRevision string
	Files                      []SourceFile
	Warnings, Blockers         []contract.Issue
}

// Selection is the set of base identities (no @revision) selected together in
// one transaction. The zero value is the empty selection.
type Selection struct{ ids map[string]struct{} }

// NewSelection returns the selection of the given identities.
func NewSelection(ids ...Identity) Selection {
	s := Selection{ids: make(map[string]struct{}, len(ids))}
	for _, id := range ids {
		s.ids[id.Base()] = struct{}{}
	}
	return s
}

// Has reports whether the base identity is selected.
func (s Selection) Has(base string) bool {
	_, ok := s.ids[base]
	return ok
}

// Without returns a copy without one identity.
func (s Selection) Without(base string) Selection {
	out := Selection{ids: make(map[string]struct{}, len(s.ids))}
	for k := range s.ids {
		if k != base {
			out.ids[k] = struct{}{}
		}
	}
	return out
}

// ManifestOf returns the manifest of a candidate (kind, id, fd and the files
// sorted by logical path); Revision() gives the item revision.
func ManifestOf(c *Candidate) Manifest {
	m := Manifest{Kind: c.Identity.Kind, ID: c.Identity.ID, FD: c.Identity.FD}
	for _, f := range c.Files {
		m.Files = append(m.Files, File{LogicalPath: f.LogicalPath, SHA256: f.SHA256, Size: f.Size})
	}
	m.Files = sortedFiles(m.Files)
	return m
}

// SortBlockers orders findings by rule, then path, then message
// (deterministic output; one candidate's findings share the identity).
func SortBlockers(b []contract.Issue) {
	sort.SliceStable(b, func(i, j int) bool {
		if b[i].Rule != b[j].Rule {
			return b[i].Rule < b[j].Rule
		}
		if b[i].Path != b[j].Path {
			return b[i].Path < b[j].Path
		}
		return b[i].Message < b[j].Message
	})
}

// collector accumulates the findings and the file list of one Collect call.
type collector struct {
	ctx   context.Context
	r     vault.Reader
	s     *vault.Store
	k     Kit
	lim   Limits
	id    Identity
	cand  *Candidate
	seen  map[string]bool
	files []SourceFile // before hashing: Rel and LogicalPath only
	// legacy memoizes the legacy FD listing of one transaction phase (nil: no memo).
	legacy *legacyCache
}

func newCollector(ctx context.Context, r vault.Reader, s *vault.Store, k Kit, id Identity) (*collector, error) {
	lim, err := k.limits()
	if err != nil {
		return nil, err
	}
	if k.Records.Env.Validator == nil || k.Schemas == nil {
		return nil, invalid("the kit has no validators")
	}
	return &collector{ctx: ctx, r: r, s: s, k: k, lim: lim, id: id, cand: &Candidate{Identity: id}, seen: map[string]bool{},
		legacy: legacyCacheFrom(ctx, s)}, nil
}

func (c *collector) block(rule, path, msg, repair string) {
	key := rule + "|" + path + "|" + msg
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.cand.Blockers = append(c.cand.Blockers, issue(rule, path, msg, repair))
}

func (c *collector) warn(rule, path, msg, repair string) {
	c.cand.Warnings = append(c.cand.Warnings, warning(rule, path, msg, repair))
}

// policyBlock converts a policy denial into a read_denied blocker (never the
// content); other errors propagate.
func (c *collector) policyBlock(err error, path string) (bool, error) {
	if vault.CodeOf(err) == vault.CodePolicyDenied {
		c.block("read_denied", path, "the path is denied for read by the deny policy", "remove the deny pattern or leave the item active")
		return true, nil
	}
	return false, err
}

// addFile registers a regular file for the member set after the path and
// policy checks.
func (c *collector) addFile(rel string) error {
	logical := strings.TrimPrefix(rel, vault.VaultDir+"/")
	if err := ValidLogicalPath(logical); err != nil {
		c.block("path_invalid", rel, err.Error(), "rename or move the file")
		return nil
	}
	if err := c.s.CheckRead(rel); err != nil {
		_, err := c.policyBlock(err, rel)
		return err
	}
	c.files = append(c.files, SourceFile{Rel: rel, LogicalPath: logical})
	return nil
}

// listDir reads a directory through the reader; a denied directory is a
// blocker, a missing one reports found=false.
func (c *collector) listDir(rel string) (entries []vault.DirEntry, found bool, err error) {
	entries, err = c.r.ReadDir(c.ctx, rel)
	if err == nil {
		return entries, true, nil
	}
	if vault.IsNotFound(err) {
		return nil, false, nil
	}
	if blocked, err2 := c.policyBlock(err, rel); blocked || err2 != nil {
		return nil, false, err2
	}
	return nil, false, err
}

// finish applies the collective rules (case collisions, item size) and hashes
// the files when there is no blocker yet.
func (c *collector) finish() error {
	sort.Slice(c.files, func(i, j int) bool { return c.files[i].LogicalPath < c.files[j].LogicalPath })
	paths := make([]string, len(c.files))
	for i, f := range c.files {
		paths[i] = f.LogicalPath
	}
	if err := CheckCaseCollisions(paths); err != nil {
		c.block("path_case_collision", "", err.Error(), "rename one of the files")
	}
	if len(c.files) > c.lim.MaxItemFiles {
		c.block("item_too_large", "", fmt.Sprintf("the item has %d files, more than %d (files)", len(c.files), c.lim.MaxItemFiles),
			"an item is never split; reduce the number of files")
	}
	if len(c.files) == 0 {
		c.block("pair_invalid", "", "the item has no files", "restore the item files")
	}
	if len(c.cand.Blockers) > 0 {
		return nil
	}
	var total int64
	out := make([]SourceFile, 0, len(c.files))
	for _, f := range c.files {
		res, err := hashFile(c.ctx, c.s, c.k, "collect.hash", f.Rel, c.lim.MaxMemberBytes)
		if err != nil {
			var ve *vault.Error
			if errors.As(err, &ve) && ve.Code == vault.CodeInvalidInput && ve.Err == nil && strings.Contains(ve.Message, "exceeds the") {
				c.block("member_too_large", f.Rel, fmt.Sprintf("the file exceeds %d bytes", c.lim.MaxMemberBytes), "an item is never truncated; shrink or move the file")
				continue
			}
			if blocked, err2 := c.policyBlock(err, f.Rel); blocked {
				continue
			} else if err2 != nil {
				return err2
			}
		}
		f.SHA256, f.Size = res.SHA256, res.Size
		total += res.Size
		if total > c.lim.MaxTotalBytes {
			c.block("item_too_large", "", fmt.Sprintf("the item exceeds %d total bytes (total bytes)", c.lim.MaxTotalBytes), "an item is never split or truncated")
			break
		}
		out = append(out, f)
	}
	if len(c.cand.Blockers) == 0 {
		c.cand.Files = out
	}
	return nil
}

func (c *collector) result() *Candidate {
	SortBlockers(c.cand.Blockers)
	return c.cand
}

// Collect is the read-only packability check of one item (section 4). It
// returns blockers instead of failing for content findings; errors are for
// policy, I/O and platform. sel is used for paired FDs only.
func Collect(ctx context.Context, r vault.Reader, s *vault.Store, k Kit, id Identity, sel Selection) (*Candidate, error) {
	id.Revision = ""
	c, err := newCollector(ctx, r, s, k, id)
	if err != nil {
		return nil, err
	}
	switch id.Kind {
	case KindSDD:
		err = collectSDD(c)
	case KindFD:
		err = collectFD(c, sel)
	case KindLegacyFD:
		err = collectLegacy(c)
	default:
		err = invalid("unknown item kind %q", id.Kind)
	}
	if err != nil {
		return nil, err
	}
	return c.result(), nil
}

// pairIssueBlockers turns the error issues of a pair into pair_pending and
// pair_invalid blockers (the 002A rule IDs as details).
func (c *collector) pairIssueBlockers(path string, issues []contract.Issue) {
	var rules []string
	seen := map[string]bool{}
	for _, is := range issues {
		if is.Severity != contract.SeverityError {
			continue
		}
		if is.Rule == "pair_pending" {
			c.block("pair_pending", is.Path, "an interrupted write left a pending Markdown file", "forgia contract repair")
			continue
		}
		if !seen[is.Rule] {
			seen[is.Rule] = true
			rules = append(rules, is.Rule)
		}
	}
	if len(rules) > 0 {
		sort.Strings(rules)
		c.block("pair_invalid", path, "the contract pair has errors: "+strings.Join(rules, ", "), "forgia contract validate / contract repair")
	}
}

func isTempName(n string) bool { return strings.HasPrefix(n, ".tmp-") }
