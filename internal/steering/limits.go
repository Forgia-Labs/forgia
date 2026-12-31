// Package steering installs steering packages into the project vault, keeps
// the set of active versions (pins) and resolves it to the list of guides the
// contract layer may pin (FD-014). A package is a ZIP that holds steering.json
// and exactly the files it lists. Nothing here uses the network or runs a
// guide.
package steering

import (
	"fmt"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Limits of a package and of the active set.
const (
	MaxArchiveBytes  = 16 << 20
	MaxMembers       = 500
	MaxMemberBytes   = vault.MaxStoredDocumentBytes
	MaxTotalBytes    = 32 << 20
	MaxRatio         = 1000
	MaxManifestBytes = contract.MaxContractBytes
	MaxPins          = 64
	maxScopes        = 64
)

// Names and schemas.
const (
	ManifestName  = "steering.json"
	SchemaPackage = "forgia.steering-package/v1"
	SchemaPins    = "forgia.steering-pins/v1"
	SchemaReceipt = "forgia.steering-receipt/v1"
	// PinsPath is the file of the active set.
	PinsPath = contract.SteeringPrefix + "pins.json"
)

func versionDir(id, version string) string  { return contract.SteeringPrefix + id + "/" + version }
func receiptPath(id, version string) string { return versionDir(id, version) + ".json" }
func manifestPath(id, version string) string {
	return versionDir(id, version) + "/" + ManifestName
}

func issue(rule, path, format string, args ...any) contract.Issue {
	return contract.Issue{Rule: rule, Severity: contract.SeverityError, Path: path, Message: fmt.Sprintf(format, args...)}
}

// fail is a precondition failure with one finding.
func fail(rule, path, format string, args ...any) error {
	return &contract.PreconditionError{Details: []contract.Issue{issue(rule, path, format, args...)}}
}

func failAll(issues []contract.Issue) error {
	return &contract.PreconditionError{Details: issues}
}

func conflict(rule, format string, args ...any) error {
	return vault.Errorf(vault.CodeConflict, "%s: %s", rule, fmt.Sprintf(format, args...))
}
