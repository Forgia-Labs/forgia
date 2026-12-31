package steering

import (
	"context"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// View is the steering selection of a project vault, as the contract layer
// reads it.
type View struct{}

var _ contract.SteeringView = View{}

// Resolved returns the unfiltered resolved list.
func (View) Resolved(ctx context.Context, s *vault.Store) (contract.SteeringResolved, error) {
	return Resolve(ctx, s, "")
}

// Installed describes the document at one materialized path
// (.forgia/steering/<id>/<version>/<path>) from the manifest of exactly that
// version, whether or not the version is pinned. ok is false when the path
// has another shape, the version has no receipt, or the path is not a
// document of that manifest. When the version is installed but its receipt,
// its manifest or the bytes of the document no longer agree, the answer is a
// precondition failure, never a description.
func (View) Installed(ctx context.Context, s *vault.Store, p string) (contract.SteeringDocument, bool, error) {
	rest, ok := strings.CutPrefix(p, contract.SteeringPrefix)
	parts := strings.SplitN(rest, "/", 3)
	if !ok || len(parts) != 3 || !ValidID(parts[0]) || !ValidVersion(parts[1]) || !ValidPackagePath(parts[2]) {
		return contract.SteeringDocument{}, false, nil
	}
	in, err := loadVersion(ctx, s, parts[0], parts[1])
	if err != nil || in == nil {
		return contract.SteeringDocument{}, false, err
	}
	for _, d := range in.man.Documents {
		if d.Path != parts[2] {
			continue
		}
		is, err := checkFile(ctx, s, versionDir(parts[0], parts[1]), File{d.Path, d.SHA256, d.Size})
		if err != nil {
			return contract.SteeringDocument{}, false, err
		}
		if is != nil {
			return contract.SteeringDocument{}, false, failAll([]contract.Issue{*is})
		}
		return describe(in, d), true, nil
	}
	return contract.SteeringDocument{}, false, nil
}
