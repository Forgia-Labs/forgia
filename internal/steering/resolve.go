package steering

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// describe returns a document of an installed version as its manifest
// describes it, in the field names of the resolved list.
func describe(in *installed, d Document) contract.SteeringDocument {
	return contract.SteeringDocument{
		Document:      d.ID,
		Package:       in.man.ID,
		PackageDigest: in.rec.PackageDigest,
		Path:          versionDir(in.man.ID, in.man.Version) + "/" + d.Path,
		Phases:        d.Phases,
		Ref:           "steering:" + in.man.ID + "@" + in.man.Version + "#" + d.ID,
		Scopes:        d.Scopes,
		SHA256:        d.SHA256,
		Size:          d.Size,
		Title:         d.Title,
		Version:       in.man.Version,
	}
}

// Resolve returns the resolved list of the active set: packages by
// identifier, documents in manifest order. A document is listed when it has no
// scope or shares one with its pin and, with a phase, when its phases hold it.
// phase is "" (unfiltered) or one known phase.
//
// Before a list is returned, every pin is checked against its receipt, the
// manifest against the package digest, and every listed document against the
// size and SHA-256 of its manifest. Any finding fails the whole call with a
// precondition failure; a partial list is never returned. A vault without
// pins gives the empty list, and nothing is ever written.
func Resolve(ctx context.Context, s *vault.Store, phase string) (contract.SteeringResolved, error) {
	if phase != "" && !slices.Contains(contract.CanonicalPhases(), phase) {
		return contract.SteeringResolved{}, vault.Errorf(vault.CodeInvalidInput, "the phase is not one of %s", strings.Join(contract.CanonicalPhases(), ", "))
	}
	set, err := readPins(ctx, s)
	if err != nil {
		return contract.SteeringResolved{}, err
	}
	return resolvePins(ctx, s, phase, set)
}

func resolvePins(ctx context.Context, s *vault.Store, phase string, set pinSet) (contract.SteeringResolved, error) {
	out := contract.SteeringResolved{Schema: contract.SchemaSteeringResolved,
		Packages: []contract.SteeringPackage{}, Documents: []contract.SteeringDocument{}}
	if phase != "" {
		if !slices.Contains(contract.CanonicalPhases(), phase) {
			return contract.SteeringResolved{}, vault.Errorf(vault.CodeInvalidInput, "the phase is not one of %s", strings.Join(contract.CanonicalPhases(), ", "))
		}
		out.Filter.Phase = &phase
	}
	out.PinsRevision = set.revision
	var issues []contract.Issue
	for _, pin := range set.pins {
		in, err := loadVersion(ctx, s, pin.ID, pin.Version)
		var pe *contract.PreconditionError
		switch {
		case errors.As(err, &pe):
			issues = append(issues, pe.Details...)
			continue
		case err != nil:
			return contract.SteeringResolved{}, err
		case in == nil:
			issues = append(issues, issue("steering_not_installed", receiptPath(pin.ID, pin.Version), "the pinned version %s@%s is not installed", pin.ID, pin.Version))
			continue
		case in.rec.PackageDigest != pin.PackageDigest || in.rec.ArchiveSHA256 != pin.ArchiveSHA256:
			issues = append(issues, issue("steering_pin_mismatch", receiptPath(pin.ID, pin.Version), "the receipt of %s@%s differs from the pin in a digest", pin.ID, pin.Version))
			continue
		}
		declared := in.man.scopeIDs()
		if slices.ContainsFunc(pin.Scopes, func(sc string) bool { return !declared[sc] }) {
			issues = append(issues, issue("steering_pin_mismatch", PinsPath, "the pin of %s selects a scope that version %s does not declare", pin.ID, pin.Version))
			continue
		}
		out.Packages = append(out.Packages, contract.SteeringPackage{ID: pin.ID, PackageDigest: pin.PackageDigest, Scopes: pin.Scopes, Version: pin.Version})
		for _, d := range in.man.Documents {
			selected := len(d.Scopes) == 0 || slices.ContainsFunc(d.Scopes, func(sc string) bool { return slices.Contains(pin.Scopes, sc) })
			if !selected || (phase != "" && !slices.Contains(d.Phases, phase)) {
				continue
			}
			is, err := checkFile(ctx, s, versionDir(pin.ID, pin.Version), File{d.Path, d.SHA256, d.Size})
			if err != nil {
				return contract.SteeringResolved{}, err
			}
			if is != nil {
				issues = append(issues, *is)
				continue
			}
			out.Documents = append(out.Documents, describe(in, d))
		}
	}
	if len(issues) > 0 {
		return contract.SteeringResolved{}, failAll(issues)
	}
	return out, nil
}
