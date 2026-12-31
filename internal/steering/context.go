package steering

import (
	"context"
	"slices"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Guides of an authoring context in a managed vault (FD-017 SDD-001). The MCP
// authoring context and the `forgia skill` context both use ContextGuides, so
// that they list the same index and touch installed guides in the same two
// ways only:
//
//   - the integrity read: the FD-016 resolver hashes every indexed guide
//     before it returns the list. It is the only access to a guide the caller
//     did not name, and a modified or missing guide fails the whole call;
//   - the content read: the bytes of a guide are read once, and only for a
//     guide the caller named by its ref.

// MaxContextGuides bounds the guides one authoring context can name.
const MaxContextGuides = 32

// maxGuideRefBytes bounds one ref ("steering:<id>@<version>#<document>").
const maxGuideRefBytes = 256

// ManagedVault reports whether the vault holds a steering manifest
// (.forgia/steering.toml), which makes it a managed vault. Only the existence
// of the entry is tested; the file is not read.
func ManagedVault(s *vault.Store) (bool, error) {
	return s.Exists(ProjectManifestPath)
}

// GuideEntry is one resolved guide in the index of an authoring context. It
// carries no content.
type GuideEntry struct {
	Ref      string   `json:"ref"`
	Package  string   `json:"package"`
	Version  string   `json:"version"`
	Document string   `json:"document"`
	Title    string   `json:"title"`
	Path     string   `json:"path"`
	SHA256   string   `json:"sha256"`
	Size     int64    `json:"size"`
	Phases   []string `json:"phases"`
	Scopes   []string `json:"scopes"`
}

// GuideIndex is the steering member of an authoring context: the pins
// revision and one entry per resolved guide, in the order of the resolver.
type GuideIndex struct {
	PinsRevision string       `json:"pins_revision"`
	Guides       []GuideEntry `json:"guides"`
}

// ContextGuides is the access of an authoring context to the installed
// guides. The zero value uses the resolver of this package and the store.
// The two functions are the only two places where an authoring context
// touches a guide, which is what lets a test record every read and its kind.
type ContextGuides struct {
	// Resolve returns the verified resolved list: the integrity read. Nil
	// means Resolve of this package, unfiltered.
	Resolve func(ctx context.Context, s *vault.Store) (contract.SteeringResolved, error)
	// ReadContent returns the bytes of one guide: the content read. Nil
	// means the policy-checked ReadFile of the store.
	ReadContent func(ctx context.Context, s *vault.Store, rel string, max int64) (vault.Document, error)
}

// CheckGuideRefs validates the refs a caller named, before anything is read:
// at most MaxContextGuides, each a single line of bounded length, none twice.
func CheckGuideRefs(refs []string) error {
	if len(refs) > MaxContextGuides {
		return vault.Errorf(vault.CodeInvalidInput, "at most %d guides can be named", MaxContextGuides)
	}
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ref == "" || len(ref) > maxGuideRefBytes || vault.ValidateLine("guide ref", ref, maxGuideRefBytes) != nil {
			return vault.Errorf(vault.CodeInvalidInput, "a guide ref must be a single line of at most %d bytes", maxGuideRefBytes)
		}
		if seen[ref] {
			return vault.Errorf(vault.CodeInvalidInput, "the guide %s is named twice", ref)
		}
		seen[ref] = true
	}
	return nil
}

// Index resolves the selection of the vault and returns its index. A failed
// resolve is returned as it is (the rule of the resolver); it never reads as
// an empty index.
func (g ContextGuides) Index(ctx context.Context, s *vault.Store) (GuideIndex, error) {
	resolve := g.Resolve
	if resolve == nil {
		resolve = func(ctx context.Context, s *vault.Store) (contract.SteeringResolved, error) {
			return Resolve(ctx, s, "")
		}
	}
	list, err := resolve(ctx, s)
	if err != nil {
		return GuideIndex{}, err
	}
	if issues := contract.ValidateSteeringResolved(list); len(issues) > 0 {
		return GuideIndex{}, failAll(issues)
	}
	out := GuideIndex{PinsRevision: list.PinsRevision, Guides: make([]GuideEntry, 0, len(list.Documents))}
	for _, d := range list.Documents {
		out.Guides = append(out.Guides, GuideEntry{
			Ref: d.Ref, Package: d.Package, Version: d.Version, Document: d.Document, Title: d.Title,
			Path: d.Path, SHA256: d.SHA256, Size: d.Size,
			Phases: append([]string{}, d.Phases...), Scopes: append([]string{}, d.Scopes...),
		})
	}
	return out, nil
}

// Select returns the entries of the named refs, in the order named. A ref
// that the index does not hold is invalid_input; nothing partial is returned.
func (x GuideIndex) Select(refs []string) ([]GuideEntry, error) {
	if err := CheckGuideRefs(refs); err != nil {
		return nil, err
	}
	out := make([]GuideEntry, 0, len(refs))
	for _, ref := range refs {
		i := slices.IndexFunc(x.Guides, func(e GuideEntry) bool { return e.Ref == ref })
		if i < 0 {
			return nil, vault.Errorf(vault.CodeInvalidInput, "the guide %s is not in the resolved steering index", ref)
		}
		out = append(out, x.Guides[i])
	}
	return out, nil
}

// Content makes the content read of one named guide: once, through the read
// policy of the vault, bounded by max. The bytes must still be the ones the
// index describes; bytes that changed after the integrity read are refused
// with the rule of the resolver and are not returned.
func (g ContextGuides) Content(ctx context.Context, s *vault.Store, entry GuideEntry, max int64) (vault.Document, error) {
	read := g.ReadContent
	if read == nil {
		read = func(ctx context.Context, s *vault.Store, rel string, max int64) (vault.Document, error) {
			return s.ReadFile(ctx, rel, max)
		}
	}
	doc, err := read(ctx, s, entry.Path, max)
	if err != nil {
		return vault.Document{}, err
	}
	if doc.Revision != entry.SHA256 || int64(len(doc.Data)) != entry.Size {
		return vault.Document{}, fail("steering_modified", entry.Path, "the file differs from the size or SHA-256 in its manifest")
	}
	return doc, nil
}
