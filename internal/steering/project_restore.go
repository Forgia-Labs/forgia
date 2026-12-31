package steering

import (
	"context"
	"path"

	"github.com/forgia-labs/forgia/internal/vault"
)

// RestoreRequest defaults to the complete active set. An explicit package and
// version can recover a retained version without changing the selection.
type RestoreRequest struct {
	ID, Version string
	Access      SourceAccess
}

type RestoredPackage struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	From    string `json:"from"`
}

type RestoreResult struct {
	ManifestRevision string            `json:"manifest_revision"`
	Packages         []RestoredPackage `json:"packages"`
}

type assetDownload func(context.Context, SourceAccess, ProjectSource, string, string, int64) ([]byte, error)

// RestoreProject makes the locked archives available for the selected project.
// The selection and its historical references are read-only during a restore.
func RestoreProject(ctx context.Context, s *vault.Store, request RestoreRequest) (RestoreResult, error) {
	return restoreProject(ctx, s, request, downloadAsset)
}

func restoreProject(ctx context.Context, s *vault.Store, request RestoreRequest, download assetDownload) (RestoreResult, error) {
	if (request.ID != "" || request.Version != "") &&
		(!ValidID(request.ID) || !ValidVersion(request.Version)) {
		return RestoreResult{}, vault.Errorf(vault.CodeInvalidInput, "a historical restore requires an exact package ID and version")
	}
	project, err := ReadProjectSelection(ctx, s)
	if err != nil {
		return RestoreResult{}, err
	}
	if project.Revision == "" {
		return RestoreResult{}, fail("steering_project_missing", ProjectManifestPath, "initialize a managed project selection first")
	}
	selected := make([]LockedPackage, 0)
	for _, entry := range project.Manifest.Packages {
		if request.ID == "" && entry.State == "active" ||
			request.ID == entry.ID && request.Version == entry.Version {
			selected = append(selected, entry)
		}
	}
	if request.ID != "" && len(selected) == 0 {
		return RestoreResult{}, fail("steering_project_package_missing", ProjectManifestPath, "%s@%s is not locked in this project", request.ID, request.Version)
	}
	out := RestoreResult{ManifestRevision: project.Revision, Packages: make([]RestoredPackage, 0, len(selected))}
	for _, entry := range selected {
		from, err := acquireLockedPackage(ctx, s, project.Manifest, entry, request.Access, download)
		if err != nil {
			return RestoreResult{}, err
		}
		out.Packages = append(out.Packages, RestoredPackage{ID: entry.ID, Version: entry.Version, From: from})
	}
	err = s.WithLock(ctx, func(tx *vault.Tx) error {
		current, err := ReadProjectSelection(ctx, tx.Store)
		if err != nil {
			return err
		}
		if current.Revision != project.Revision {
			return conflict("steering_project_changed", "the project manifest changed during restore")
		}
		for _, entry := range selected {
			in, err := verifiedLockedVersion(ctx, tx.Store, entry)
			if err != nil {
				return err
			}
			if in == nil {
				return fail("steering_not_installed", receiptPath(entry.ID, entry.Version), "a restored package is no longer available")
			}
		}
		return nil
	})
	if err != nil {
		return RestoreResult{}, err
	}
	return out, nil
}

func (entry LockedPackage) matchesReceipt(receipt Receipt) bool {
	return receipt.ID == entry.ID && receipt.Version == entry.Version &&
		receipt.ArchiveSHA256 == entry.ArchiveSHA256 && receipt.PackageDigest == entry.PackageDigest
}

func verifiedLockedVersion(ctx context.Context, s *vault.Store, entry LockedPackage) (*installed, error) {
	in, err := loadVersion(ctx, s, entry.ID, entry.Version)
	if err != nil || in == nil {
		return in, err
	}
	if !entry.matchesReceipt(in.rec) {
		return nil, conflict("steering_version_conflict", "the installed receipt of %s@%s differs from the locked identity or digests", entry.ID, entry.Version)
	}
	issues, err := verifyTree(ctx, s, in)
	if err != nil {
		return nil, err
	}
	if len(issues) != 0 {
		return nil, failAll(issues)
	}
	declared := in.man.scopeIDs()
	for _, scope := range entry.Scopes {
		if !declared[scope] {
			return nil, fail("steering_scope_unknown", manifestPath(entry.ID, entry.Version), "%s@%s does not declare the scope %q", entry.ID, entry.Version, scope)
		}
	}
	return in, nil
}

func acquireLockedPackage(ctx context.Context, s *vault.Store, project ProjectManifest, entry LockedPackage, access SourceAccess, download assetDownload) (string, error) {
	in, err := verifiedLockedVersion(ctx, s, entry)
	if err != nil {
		return "", err
	}
	if in != nil {
		return "installed", nil
	}
	raw, from, err := loadLockedArchive(ctx, s, project, entry, access, download)
	if err != nil {
		return "", err
	}
	pkg, err := ReadPackage(raw, entry.ArchiveSHA256)
	if err != nil {
		return "", err
	}
	if pkg.Manifest.ID != entry.ID || pkg.Manifest.Version != entry.Version || pkg.PackageDigest != entry.PackageDigest {
		return "", fail("steering_project_archive_identity", ProjectManifestPath, "the verified archive differs from the locked package identity or manifest digest")
	}
	declared := pkg.Manifest.scopeIDs()
	for _, scope := range entry.Scopes {
		if !declared[scope] {
			return "", fail("steering_scope_unknown", ProjectManifestPath, "%s@%s does not declare the scope %q", entry.ID, entry.Version, scope)
		}
	}
	receipt, _, err := Install(ctx, s, pkg)
	if err != nil {
		return "", err
	}
	// The installer can reuse a matching installed manifest from another ZIP.
	// Recheck the outer digest even when installation reused existing bytes.
	if !entry.matchesReceipt(receipt) {
		return "", conflict("steering_version_conflict", "the installed receipt of %s@%s differs from the lock", entry.ID, entry.Version)
	}
	return from, nil
}

func loadLockedArchive(ctx context.Context, s *vault.Store, project ProjectManifest, entry LockedPackage, access SourceAccess, download assetDownload) ([]byte, string, error) {
	cache := path.Join(".forgia/steering/archives", entry.ArchiveSHA256+".zip")
	doc, err := s.ReadFile(ctx, cache, MaxArchiveBytes)
	if err == nil {
		return doc.Data, "cache", nil
	}
	if !selectionFileAbsent(err) {
		return nil, "", err
	}
	source, ok := project.Sources[entry.Source]
	if !ok {
		return nil, "", fail("steering_project_origin_missing", ProjectManifestPath, "%s@%s is missing and has no recoverable origin", entry.ID, entry.Version)
	}
	if source.Kind == "local-directory" {
		doc, err := s.ReadFile(ctx, path.Join(source.Path, entry.ReleaseTag, entry.Asset), MaxArchiveBytes)
		return doc.Data, "local", err
	}
	raw, err := download(ctx, access, source, entry.ReleaseTag, entry.Asset, MaxArchiveBytes)
	return raw, "remote", err
}
