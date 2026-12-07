package contract

import (
	"context"
	"path/filepath"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Surface-only status value and flag of a pair that cannot be read as a valid
// pair; they are not members of the FD or SDD status enums.
const (
	StatusUnknown = "unknown"
	FlagInvalid   = "invalid"
)

// maxPairedFeatures bounds one listing; a variable only so tests can lower it.
var maxPairedFeatures = 500

// Item is one paired FD or SDD of a listing.
type Item struct {
	Ref                                Ref
	Title, Author                      string
	Status                             Status
	Stored                             string // stored lifecycle status ("" without lifecycle)
	Path, MarkdownPath                 string // contract JSON and Markdown, project-relative
	ContractRevision, MarkdownRevision string
	Valid                              bool
}

var _ vault.PairedSource = (*pairedSource)(nil)

type pairedSource struct {
	s   *vault.Store
	env Env
}

// NewPairedSource returns the vault.PairedSource of the paired features of s.
func NewPairedSource(s *vault.Store, env Env) vault.PairedSource {
	return &pairedSource{s: s, env: env}
}

func (ps *pairedSource) abs(rel string) string {
	return filepath.Join(ps.s.RootPath(), filepath.FromSlash(rel))
}

func (ps *pairedSource) PairedFDs(ctx context.Context) ([]*vault.FD, error) {
	items, err := ListFDs(ctx, ps.s, ps.env)
	if err != nil {
		return nil, err
	}
	out := make([]*vault.FD, 0, len(items))
	for _, it := range items {
		out = append(out, &vault.FD{ID: it.Ref.FD, Title: it.Title, Status: vault.FDStatus(it.Status.Value),
			Author: it.Author, FilePath: ps.abs(it.MarkdownPath)})
	}
	return out, nil
}

func (ps *pairedSource) PairedSDDs(ctx context.Context, fd string) ([]*vault.SDD, error) {
	items, err := ListSDDs(ctx, ps.s, ps.env, fd)
	if err != nil {
		return nil, err
	}
	out := make([]*vault.SDD, 0, len(items))
	for _, it := range items {
		out = append(out, &vault.SDD{ID: it.Ref.SDD, FD: fd, Title: it.Title, Status: vault.SDDStatus(it.Status.Value),
			AssignedTo: "", FilePath: ps.abs(it.MarkdownPath)})
	}
	return out, nil
}

// loaded is a pair with its lifecycle and every finding about both.
type loaded struct {
	pair    *Pair
	lc      *Lifecycle
	lcRev   string
	issues  []Issue // pair and lifecycle findings, errors and warnings
	invalid bool
}

// loadItem loads the pair and its lifecycle like ValidateFD does (a missing or
// corrupt lifecycle, or an inconsistent history, is an error finding and the
// lifecycle is then not trusted).
func loadItem(ctx context.Context, s *vault.Store, env Env, ref Ref) (*loaded, error) {
	p, err := Load(ctx, s, env.Validator, ref)
	if err != nil {
		return nil, err
	}
	lc, rev, block, err := lifecycleLoad(ctx, s, env.Validator, ref)
	if err != nil {
		return nil, err
	}
	if lc != nil {
		block = checkHistory(lc, ref)
		if len(block) > 0 {
			lc = nil
		}
	}
	if len(block) > 0 && p.JSON == nil && p.Markdown == nil && block[0].Rule == "lifecycle_missing" {
		block = nil
	}
	l := &loaded{pair: p, lc: lc, lcRev: rev}
	l.issues = append(append(l.issues, p.Issues...), block...)
	l.invalid = HasErrors(l.issues)
	return l, nil
}

// effective computes the effective status of a loaded item; an invalid item
// is unknown with the flag invalid.
func effective(ctx context.Context, s *vault.Store, env Env, l *loaded) (Status, error) {
	if l.invalid {
		return Status{Value: StatusUnknown, Flags: []string{FlagInvalid}}, nil
	}
	ref := l.pair.Ref
	if ref.Kind == vault.DocFD {
		states, err := CollectSDDStates(ctx, s, env, l.pair)
		if err != nil {
			return Status{}, err
		}
		return EffectiveFD(l.lc, l.pair.ContractRevision, ref.FD, states, env.derived())
	}
	return EffectiveSDD(l.lc, l.pair.ContractRevision, ref.FD, ref.SDD, env.derived())
}

func itemOf(ctx context.Context, s *vault.Store, env Env, ref Ref) (Item, error) {
	l, err := loadItem(ctx, s, env, ref)
	if err != nil {
		return Item{}, err
	}
	st, err := effective(ctx, s, env, l)
	if err != nil {
		return Item{}, err
	}
	it := Item{Ref: ref, Status: st, Valid: !l.invalid,
		Path: l.pair.Paths.JSON, MarkdownPath: l.pair.Paths.Markdown,
		ContractRevision: l.pair.ContractRevision, MarkdownRevision: l.pair.MarkdownRevision}
	if l.lc != nil {
		it.Stored = l.lc.Status
		it.Author, _ = authorOf(l.lc)
	}
	switch {
	case l.pair.FD != nil:
		it.Title = l.pair.FD.Title
	case l.pair.SDD != nil:
		it.Title = l.pair.SDD.Title
	}
	return it, nil
}

// ListFDs lists the paired FDs sorted by ID. A folder with a bad pair is
// listed with status unknown and the flag invalid; only policy, I/O and
// platform errors fail the listing, and so does a vault with more paired
// features than the bound.
func ListFDs(ctx context.Context, s *vault.Store, env Env) ([]Item, error) {
	if err := env.validate(); err != nil {
		return nil, err
	}
	ids, err := vault.PairedFDIDs(ctx, s)
	if err != nil {
		return nil, err
	}
	if len(ids) > maxPairedFeatures {
		return nil, vault.Errorf(vault.CodeInvalidInput, "more than %d paired features; archive completed ones", maxPairedFeatures)
	}
	out := make([]Item, 0, len(ids))
	for _, id := range ids {
		it, err := itemOf(ctx, s, env, Ref{Kind: vault.DocFD, FD: id})
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

// ListSDDs lists the paired SDDs of one FD folder sorted by ID.
func ListSDDs(ctx context.Context, s *vault.Store, env Env, fd string) ([]Item, error) {
	if err := env.validate(); err != nil {
		return nil, err
	}
	ids, err := vault.PairedSDDIDs(ctx, s, fd)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(ids))
	for _, id := range ids {
		it, err := itemOf(ctx, s, env, Ref{Kind: vault.DocSDD, FD: fd, SDD: id})
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}
