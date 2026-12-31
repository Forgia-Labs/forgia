package steering

import (
	"context"
	"slices"
	"sort"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

type ProjectPackageChange struct {
	// Target may contain only an ID or an ID and exact version when the pinned
	// catalogue should supply its source, locator and digests.
	Target           LockedPackage
	Access           SourceAccess
	ExpectedRevision string
	Upgrade          bool
	AllScopes        bool
}

type ProjectPackageResult struct {
	Package          LockedPackage   `json:"package"`
	FromVersion      string          `json:"from_version,omitempty"`
	ManifestRevision string          `json:"manifest_revision"`
	Changed          bool            `json:"changed"`
	Impact           []PackageImpact `json:"impact"`
}

func activePackageIndex(packages []LockedPackage, id string) int {
	return slices.IndexFunc(packages, func(p LockedPackage) bool { return p.ID == id && p.State == "active" })
}

func equalPackageLock(a, b LockedPackage) bool {
	return a.ID == b.ID && a.Version == b.Version && a.State == b.State &&
		a.ArchiveSHA256 == b.ArchiveSHA256 && a.PackageDigest == b.PackageDigest &&
		a.Source == b.Source && a.ReleaseTag == b.ReleaseTag && a.Asset == b.Asset && slices.Equal(a.Scopes, b.Scopes)
}

func activeSnapshot(ctx context.Context, s *vault.Store, expected string) (ProjectSelection, error) {
	doc, err := ReadProjectSelection(ctx, s)
	if err != nil {
		return ProjectSelection{}, err
	}
	if doc.Revision == "" {
		return ProjectSelection{}, fail("steering_project_missing", ProjectManifestPath, "initialize a managed project selection first")
	}
	if expected != "" && doc.Revision != expected {
		return ProjectSelection{}, conflict("steering_project_changed", "the project manifest is not at the expected revision")
	}
	return doc, nil
}

// ChangeProjectPackage installs an exact package, calculates affected SDDs
// against the candidate selection and switches only that package under CAS.
func ChangeProjectPackage(ctx context.Context, s *vault.Store, env contract.Env, request ProjectPackageChange) (ProjectPackageResult, error) {
	return changeProjectPackage(ctx, s, env, request, downloadAsset)
}

func changeProjectPackage(ctx context.Context, s *vault.Store, env contract.Env, request ProjectPackageChange, download assetDownload) (ProjectPackageResult, error) {
	var out ProjectPackageResult
	target := request.Target
	if !ValidID(target.ID) || (target.Version != "" && !ValidVersion(target.Version)) || (request.Upgrade && target.Version == "") {
		return out, vault.Errorf(vault.CodeInvalidInput, "a package ID and, for upgrade, an exact target version are required")
	}
	if request.AllScopes && len(target.Scopes) > 0 {
		return out, vault.Errorf(vault.CodeInvalidInput, "name scopes or select all scopes, not both")
	}
	project, err := activeSnapshot(ctx, s, request.ExpectedRevision)
	if err != nil {
		return out, err
	}
	idx := activePackageIndex(project.Manifest.Packages, target.ID)
	if request.Upgrade && idx < 0 {
		return out, fail("steering_not_active", ProjectManifestPath, "%s is not active", target.ID)
	}
	var previous LockedPackage
	if idx >= 0 {
		previous = project.Manifest.Packages[idx]
		if target.Version != "" && target.Version != previous.Version && !request.Upgrade {
			return out, fail("steering_already_active", ProjectManifestPath, "%s is active at %s; use steering upgrade", target.ID, previous.Version)
		}
		if request.Upgrade && compareVersions(target.Version, previous.Version) < 0 {
			return out, fail("steering_not_higher", ProjectManifestPath, "the target version is below the current version")
		}
	}
	explicit := target.ArchiveSHA256 != "" || target.PackageDigest != ""
	switch {
	case explicit:
		if !ValidVersion(target.Version) || !sha256RE.MatchString(target.ArchiveSHA256) || !sha256RE.MatchString(target.PackageDigest) {
			return out, vault.Errorf(vault.CodeInvalidInput, "an explicit package needs an exact version and both SHA-256 digests")
		}
	case target.Source != "" || target.Asset != "" || target.ReleaseTag != "":
		return out, vault.Errorf(vault.CodeInvalidInput, "an explicit source needs both pinned digests")
	case idx >= 0 && (target.Version == previous.Version || target.Version == ""):
		target = previous
		target.Scopes = request.Target.Scopes
	default:
		target, err = cataloguePackage(ctx, s, project.Manifest, request, download)
		if err != nil {
			return out, err
		}
	}
	target.State = "active"
	if request.AllScopes {
		target.Scopes = nil
	} else if idx >= 0 && ((request.Upgrade && len(request.Target.Scopes) == 0) ||
		(target.Version == previous.Version && len(target.Scopes) == 0)) {
		target.Scopes = slices.Clone(previous.Scopes)
	}
	target.Scopes = canonicalScopeSelection(target.Scopes)
	if !target.validLocator(project.Manifest.Sources) {
		return out, vault.Errorf(vault.CodeInvalidInput, "the package source or asset locator is invalid")
	}
	if _, err := acquireLockedPackage(ctx, s, project.Manifest, target, request.Access, download); err != nil {
		return out, err
	}

	err = s.WithLock(ctx, func(tx *vault.Tx) error {
		current, err := activeSnapshot(ctx, tx.Store, project.Revision)
		if err != nil {
			return err
		}
		in, err := verifiedLockedVersion(ctx, tx.Store, target)
		if err != nil {
			return err
		}
		if in == nil {
			return fail("steering_not_installed", receiptPath(target.ID, target.Version), "the target package must be installed before it can become active")
		}
		if request.AllScopes {
			target.Scopes = nil
			for scope := range in.man.scopeIDs() {
				target.Scopes = append(target.Scopes, scope)
			}
			target.Scopes = canonicalScopeSelection(target.Scopes)
		}
		out = ProjectPackageResult{Package: target, FromVersion: previous.Version, ManifestRevision: current.Revision, Impact: []PackageImpact{}}
		if idx >= 0 && previous.Version == target.Version {
			if equalPackageLock(previous, target) {
				return nil
			}
			return conflict("steering_project_version_conflict", "the same active version has different metadata or scopes")
		}
		if idx >= 0 && !request.Upgrade {
			return fail("steering_already_active", ProjectManifestPath, "use steering upgrade for an active package")
		}
		next := current.Manifest
		next.Packages = slices.Clone(next.Packages)
		if idx >= 0 {
			next.Packages[idx].State = "retained"
		}
		historical := slices.IndexFunc(next.Packages, func(entry LockedPackage) bool {
			return entry.ID == target.ID && entry.Version == target.Version
		})
		if historical >= 0 {
			return conflict("steering_project_version_conflict", "the target is already retained in this project")
		}
		next.Packages = append(next.Packages, target)
		data, err := encodeProjectManifest(next)
		if err != nil {
			return err
		}
		selection, err := resolvePins(ctx, tx.Store, "", pinSet{pins: next.activePins(), revision: vault.Revision(data)})
		if err != nil {
			return err
		}
		out.Impact, err = projectPackageImpact(ctx, tx.Store, env, selection, target.ID)
		if err != nil {
			return err
		}
		doc, err := tx.Replace(ctx, ProjectManifestPath, current.Revision, data)
		if err != nil {
			return err
		}
		out.ManifestRevision, out.Changed = doc.Revision, true
		return nil
	})
	if err != nil {
		return ProjectPackageResult{}, err
	}
	return out, nil
}

func canonicalScopeSelection(input []string) []string {
	scopes := append([]string{}, input...)
	sort.Strings(scopes)
	return slices.Compact(scopes)
}
