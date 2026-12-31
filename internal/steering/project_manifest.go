package steering

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/pelletier/go-toml/v2"
)

const (
	ProjectManifestPath   = ".forgia/steering.toml"
	projectManifestSchema = "forgia.steering-project/v1"
	defaultSourceName     = "forgia"
	defaultRepository     = "Forgia-Labs/forgia"
	maxProjectSources     = 32
	maxProjectPackages    = 512
)

var (
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	assetName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,123}\.zip$`)
	releaseTag     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
)

// ProjectSource describes the location of exact archives. Network access also
// requires caller authorization, which is deliberately absent from the file.
type ProjectSource struct {
	Kind       string `toml:"kind" json:"kind"`
	Repository string `toml:"repository,omitempty" json:"repository,omitempty"`
	Path       string `toml:"path,omitempty" json:"path,omitempty"`
	URL        string `toml:"url,omitempty" json:"url,omitempty"`
}

// LockedPackage describes a restorable package and its relationship to the
// current project selection. An empty origin means installed copies only.
type LockedPackage struct {
	ID            string   `toml:"id" json:"id"`
	Version       string   `toml:"version" json:"version"`
	State         string   `toml:"state" json:"state"`
	Scopes        []string `toml:"scopes,omitempty" json:"scopes,omitempty"`
	ArchiveSHA256 string   `toml:"archive_sha256" json:"archive_sha256"`
	PackageDigest string   `toml:"package_digest" json:"package_digest"`
	Source        string   `toml:"source,omitempty" json:"source,omitempty"`
	ReleaseTag    string   `toml:"release_tag,omitempty" json:"release_tag,omitempty"`
	Asset         string   `toml:"asset,omitempty" json:"asset,omitempty"`
}

// ProjectManifest is the authoritative pin set for a managed vault.
type ProjectManifest struct {
	Schema        string                   `toml:"schema" json:"schema"`
	ForgiaRelease string                   `toml:"forgia_release" json:"forgia_release"`
	CatalogSource string                   `toml:"catalog_source" json:"catalog_source"`
	CatalogSHA256 string                   `toml:"catalog_sha256,omitempty" json:"catalog_sha256,omitempty"`
	Sources       map[string]ProjectSource `toml:"sources" json:"sources"`
	Packages      []LockedPackage          `toml:"packages,omitempty" json:"packages,omitempty"`
}

// ProjectSelection carries the revision of the exact TOML bytes. An empty
// revision means the project has no managed manifest.
type ProjectSelection struct {
	Manifest ProjectManifest
	Revision string
}

func (s ProjectSource) valid() bool {
	switch s.Kind {
	case "github-release":
		return repositoryName.MatchString(s.Repository) && s.Path == "" && s.URL == ""
	case "local-directory":
		return s.Repository == "" && s.URL == "" && len(s.Path) <= 512 &&
			s.Path != "." && fs.ValidPath(s.Path) && !strings.ContainsAny(s.Path, "\\:\x00")
	case "https-directory":
		u, err := url.Parse(s.URL)
		if err != nil || len(s.URL) > 1024 || s.Repository != "" || s.Path != "" {
			return false
		}
		return u.Scheme == "https" && u.Hostname() != "" && u.Opaque == "" && u.User == nil &&
			(u.Port() == "" || u.Port() == "443") && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
	default:
		return false
	}
}

func (p LockedPackage) validLocator(sources map[string]ProjectSource) bool {
	if p.Source == "" {
		return p.Asset == "" && p.ReleaseTag == ""
	}
	source, ok := sources[p.Source]
	if !ok || !assetName.MatchString(p.Asset) {
		return false
	}
	if source.Kind == "local-directory" {
		return p.ReleaseTag == "" || releaseTag.MatchString(p.ReleaseTag)
	}
	return releaseTag.MatchString(p.ReleaseTag)
}

func (p LockedPackage) asPin() Pin {
	scopes := append([]string{}, p.Scopes...)
	sort.Strings(scopes)
	return Pin{
		ID: p.ID, Version: p.Version, PackageDigest: p.PackageDigest,
		ArchiveSHA256: p.ArchiveSHA256, Scopes: scopes,
	}
}

func (m ProjectManifest) validate() error {
	invalid := func(message string) error {
		return fail("steering_project_invalid", ProjectManifestPath, "%s", message)
	}
	if m.Schema != projectManifestSchema || !ValidVersion(m.ForgiaRelease) {
		return invalid("a known manifest schema and an exact Forgia release are required")
	}
	if len(m.Sources) == 0 || len(m.Sources) > maxProjectSources {
		return invalid("the manifest has an invalid number of sources")
	}
	for name, source := range m.Sources {
		if !ValidID(name) || !source.valid() {
			return invalid("every source needs a valid identifier and one supported location")
		}
	}
	if _, ok := m.Sources[m.CatalogSource]; !ok || (m.CatalogSHA256 != "" && !sha256RE.MatchString(m.CatalogSHA256)) {
		return invalid("the catalogue must name a declared source and its SHA-256 once provisioned")
	}
	if len(m.Packages) > maxProjectPackages {
		return invalid("the manifest contains too many locked package versions")
	}
	versions := make(map[[2]string]bool)
	active := make(map[string]bool)
	for _, entry := range m.Packages {
		if !ValidID(entry.ID) || !ValidVersion(entry.Version) ||
			!sha256RE.MatchString(entry.ArchiveSHA256) || !sha256RE.MatchString(entry.PackageDigest) ||
			!entry.validLocator(m.Sources) {
			return invalid("each package needs an exact identity, both SHA-256 digests and a valid locator")
		}
		key := [2]string{entry.ID, entry.Version}
		if versions[key] {
			return invalid("a package version may appear only once")
		}
		versions[key] = true
		switch entry.State {
		case "active":
			if active[entry.ID] || len(active) >= MaxPins {
				return invalid("only one active version per package is allowed within the active package limit")
			}
			active[entry.ID] = true
		case "retained":
		default:
			return invalid("package state must be active or retained")
		}
		if len(entry.Scopes) > maxScopes {
			return invalid("a package has too many scopes")
		}
		scopes := make(map[string]bool)
		for _, scope := range entry.Scopes {
			if !ValidID(scope) || scopes[scope] {
				return invalid("package scopes must be valid and unique")
			}
			scopes[scope] = true
		}
	}
	return nil
}

func decodeProjectManifest(data []byte) (ProjectManifest, error) {
	var m ProjectManifest
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&m); err != nil {
		return ProjectManifest{}, fail("steering_project_invalid", ProjectManifestPath, "invalid TOML or unknown manifest field")
	}
	if err := m.validate(); err != nil {
		return ProjectManifest{}, err
	}
	return m, nil
}

func (m ProjectManifest) activePins() []Pin {
	pins := make([]Pin, 0)
	for _, entry := range m.Packages {
		if entry.State == "active" {
			pins = append(pins, entry.asPin())
		}
	}
	slices.SortFunc(pins, func(a, b Pin) int { return strings.Compare(a.ID, b.ID) })
	return pins
}

// ReadProjectSelection reads the exact managed selection through the vault
// policy. Only a genuinely absent TOML makes the legacy workflow applicable.
func ReadProjectSelection(ctx context.Context, s *vault.Store) (ProjectSelection, error) {
	doc, err := s.ReadFile(ctx, ProjectManifestPath, MaxManifestBytes)
	if selectionFileAbsent(err) {
		return ProjectSelection{}, nil
	}
	if err != nil {
		return ProjectSelection{}, err
	}
	if err := requireNoLegacyPins(ctx, s); err != nil {
		return ProjectSelection{}, err
	}
	m, err := decodeProjectManifest(doc.Data)
	if err != nil {
		return ProjectSelection{}, err
	}
	return ProjectSelection{Manifest: m, Revision: doc.Revision}, nil
}

// A vault policy error may carry a file-not-found cause of its own.
func selectionFileAbsent(err error) bool {
	return vault.CodeOf(err) == vault.CodeInvalidInput && vault.IsNotFound(err)
}

func requireNoLegacyPins(ctx context.Context, s *vault.Store) error {
	_, err := s.ReadFile(ctx, PinsPath, MaxManifestBytes)
	if err == nil {
		return conflict("steering_project_mixed", "%s exists; managed selection requires a vault without legacy pins", PinsPath)
	}
	if selectionFileAbsent(err) {
		return nil
	}
	return err
}

func encodeProjectManifest(m ProjectManifest) ([]byte, error) {
	if err := m.validate(); err != nil {
		return nil, err
	}
	data, err := toml.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxManifestBytes {
		return nil, fail("steering_project_invalid", ProjectManifestPath, "the encoded manifest exceeds the size limit")
	}
	return data, nil
}

// ProjectInitOptions defines the first source and optional trusted catalogue
// digest of an empty managed project.
type ProjectInitOptions struct {
	Release, SourceName, CatalogSHA256 string
	Source                             ProjectSource
}

func (options ProjectInitOptions) manifest() ProjectManifest {
	if options.SourceName == "" && options.Source == (ProjectSource{}) {
		options.SourceName = defaultSourceName
		options.Source = ProjectSource{Kind: "github-release", Repository: defaultRepository}
	}
	return ProjectManifest{
		Schema: projectManifestSchema, ForgiaRelease: options.Release, CatalogSource: options.SourceName,
		CatalogSHA256: options.CatalogSHA256,
		Sources:       map[string]ProjectSource{options.SourceName: options.Source},
		Packages:      []LockedPackage{},
	}
}

// Validate checks the proposed options before the caller needs to create a vault.
func (options ProjectInitOptions) Validate() error {
	return options.manifest().validate()
}

// InitProjectSelection creates an empty managed vault selection under the vault
// lock. Repeating the same initialization leaves any existing packages intact.
func InitProjectSelection(ctx context.Context, s *vault.Store, options ProjectInitOptions) (ProjectSelection, bool, error) {
	m := options.manifest()
	data, err := encodeProjectManifest(m)
	if err != nil {
		return ProjectSelection{}, false, err
	}
	var out ProjectSelection
	var created bool
	err = s.WithLock(ctx, func(tx *vault.Tx) error {
		current, err := ReadProjectSelection(ctx, tx.Store)
		if err != nil {
			return err
		}
		if current.Revision != "" {
			if current.Manifest.ForgiaRelease != m.ForgiaRelease || current.Manifest.CatalogSource != m.CatalogSource ||
				current.Manifest.Sources[m.CatalogSource] != m.Sources[m.CatalogSource] ||
				(m.CatalogSHA256 != "" && current.Manifest.CatalogSHA256 != m.CatalogSHA256) {
				return conflict("steering_project_exists", "the existing project manifest uses a different release or catalogue source")
			}
			out = current
			return nil
		}
		if err := requireNoLegacyPins(ctx, tx.Store); err != nil {
			return err
		}
		doc, err := tx.Create(ctx, ProjectManifestPath, data)
		if err != nil {
			return fmt.Errorf("create project steering manifest: %w", err)
		}
		out = ProjectSelection{Manifest: m, Revision: doc.Revision}
		created = true
		return nil
	})
	if err != nil {
		return ProjectSelection{}, false, err
	}
	return out, created, nil
}
