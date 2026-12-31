package steering

import (
	"bytes"
	"context"
	"encoding/json"
	"path"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

const catalogueSchema = "forgia.steering-catalogue/v1"
const catalogueAsset = "steering-catalogue.json"

type catalogueEntry struct {
	LockedPackage
	Default bool `json:"default,omitempty"`
}

type releaseCatalogue struct {
	Schema   string           `json:"schema"`
	Release  string           `json:"forgia_release"`
	Packages []catalogueEntry `json:"packages"`
}

func cataloguePackage(ctx context.Context, s *vault.Store, m ProjectManifest, request ProjectPackageChange, download assetDownload) (LockedPackage, error) {
	if m.CatalogSHA256 == "" {
		return LockedPackage{}, fail("steering_catalogue_unprovisioned", ProjectManifestPath, "provide exact package digests or pin the catalogue of this Forgia release")
	}
	raw, err := catalogueBytes(ctx, s, m, request.Access, download)
	if err != nil {
		return LockedPackage{}, err
	}
	if vault.Revision(raw) != m.CatalogSHA256 {
		return LockedPackage{}, fail("steering_catalogue_digest", ProjectManifestPath, "the catalogue does not match the pinned SHA-256")
	}
	if _, err := contract.ParseStrict(raw); err != nil {
		return LockedPackage{}, fail("steering_catalogue_invalid", ProjectManifestPath, "the pinned catalogue is not strict JSON")
	}
	var index releaseCatalogue
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&index); err != nil || index.Schema != catalogueSchema ||
		index.Release != m.ForgiaRelease || len(index.Packages) > maxProjectPackages {
		return LockedPackage{}, fail("steering_catalogue_invalid", ProjectManifestPath, "the pinned catalogue has an invalid schema, release or size")
	}
	var selected LockedPackage
	for _, p := range index.Packages {
		if p.ID == request.Target.ID && (request.Target.Version == p.Version || request.Target.Version == "" && p.Default) {
			if selected.ID != "" {
				return LockedPackage{}, fail("steering_catalogue_ambiguous", ProjectManifestPath, "more than one catalogue entry matches the package request")
			}
			selected = p.LockedPackage
		}
	}
	if selected.ID == "" {
		return LockedPackage{}, fail("steering_catalogue_missing_package", ProjectManifestPath, "the pinned catalogue does not contain the requested package selection")
	}
	if !ValidVersion(selected.Version) || !sha256RE.MatchString(selected.ArchiveSHA256) ||
		!sha256RE.MatchString(selected.PackageDigest) || !selected.validLocator(m.Sources) || selected.Source == "" {
		return LockedPackage{}, fail("steering_catalogue_invalid", ProjectManifestPath, "the catalogue entry has invalid digests or origin")
	}
	if len(request.Target.Scopes) > 0 {
		selected.Scopes = request.Target.Scopes
	}
	return selected, nil
}

func catalogueBytes(ctx context.Context, s *vault.Store, m ProjectManifest, access SourceAccess, download assetDownload) ([]byte, error) {
	cache := path.Join(".forgia/steering/catalogues", m.CatalogSHA256+".json")
	doc, err := s.ReadFile(ctx, cache, MaxManifestBytes)
	if err == nil {
		return doc.Data, nil
	}
	if !selectionFileAbsent(err) {
		return nil, err
	}
	source := m.Sources[m.CatalogSource]
	tag := "v" + m.ForgiaRelease
	if source.Kind == "local-directory" {
		doc, err = s.ReadFile(ctx, path.Join(source.Path, tag, catalogueAsset), MaxManifestBytes)
		return doc.Data, err
	}
	return download(ctx, access, source, tag, catalogueAsset, MaxManifestBytes)
}
