package contract

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// This file is the selection side of FD-015 (steering recheck core): the port
// through which a steering selection is read, the comparison of consumed
// guideline records with that selection, and the one function that derives the
// verification status of an attempt. Nothing here is called by validation,
// lifecycle, export or the write pipeline of contracts.

// MaxGuidelineBytes is the size limit of a guideline file that is hashed (the
// limit of the pins, under an exported name for the records package).
const MaxGuidelineBytes = maxGuidelineBytes

const (
	// SteeringPrefix is the directory of materialized steering packages.
	SteeringPrefix = ".forgia/steering/"
	// SchemaSteeringResolved is the schema name of a resolved list.
	SchemaSteeringResolved = "forgia.steering-resolved/v1"

	// RuleSteeringUnresolved: the selection could not be obtained or is
	// inconsistent. RuleSteeringUnselected: the project selects no steering.
	RuleSteeringUnresolved = "steering_unresolved"
	RuleSteeringUnselected = "steering_unselected"
)

// Phases of a steering document.
const (
	PhaseDesign    = "design"
	PhaseImplement = "implement"
	PhaseVerify    = "verify"
)

// CanonicalPhases returns the phases in their canonical order.
func CanonicalPhases() []string { return []string{PhaseDesign, PhaseImplement, PhaseVerify} }

// ParsePhases parses a phase list: one or more distinct phases in canonical
// order, joined by ",". Any other text is not a phase list (ok false).
func ParsePhases(applies string) (phases []string, ok bool) {
	if applies == "" {
		return nil, false
	}
	parts := strings.Split(applies, ",")
	if !canonicalPhaseList(parts) {
		return nil, false
	}
	return parts, true
}

// canonicalPhaseList reports a non-empty list of known, distinct phases in
// canonical order.
func canonicalPhaseList(phases []string) bool {
	if len(phases) == 0 {
		return false
	}
	order := map[string]int{PhaseDesign: 0, PhaseImplement: 1, PhaseVerify: 2}
	last := -1
	for _, p := range phases {
		n, known := order[p]
		if !known || n <= last {
			return false
		}
		last = n
	}
	return true
}

func verifyOnly(phases []string) bool { return len(phases) == 1 && phases[0] == PhaseVerify }

func samePhases(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// SteeringPackage is one active package of a resolved list.
type SteeringPackage struct {
	ID            string   `json:"id"`
	PackageDigest string   `json:"package_digest"`
	Scopes        []string `json:"scopes"`
	Version       string   `json:"version"`
}

// SteeringDocument is one document of a resolved list, or one materialized
// document as its own built manifest describes it.
type SteeringDocument struct {
	Document      string   `json:"document"`
	Package       string   `json:"package"`
	PackageDigest string   `json:"package_digest"`
	Path          string   `json:"path"`
	Phases        []string `json:"phases"`
	Ref           string   `json:"ref"`
	Scopes        []string `json:"scopes"`
	SHA256        string   `json:"sha256"`
	Size          int64    `json:"size"`
	Title         string   `json:"title"`
	Version       string   `json:"version"`
}

// SteeringFilter is the filter of a resolved list; the consumer always asks
// for the unfiltered list, so Phase must be nil.
type SteeringFilter struct {
	Phase *string `json:"phase"`
}

// SteeringResolved is a resolved list in the producer's field names. An empty
// PinsRevision means the project selects no steering.
type SteeringResolved struct {
	Documents    []SteeringDocument `json:"documents"`
	Filter       SteeringFilter     `json:"filter"`
	Packages     []SteeringPackage  `json:"packages"`
	PinsRevision string             `json:"pins_revision"`
	Schema       string             `json:"schema"`
}

// SteeringView is the selection port. An adapter over the steering packages
// implements it; nil means no steering.
type SteeringView interface {
	// Resolved returns the resolved list, unfiltered.
	Resolved(ctx context.Context, s *vault.Store) (SteeringResolved, error)
	// Installed describes one materialized document path from the built
	// manifest of its version; ok is false when the path is not a document of
	// an installed version.
	Installed(ctx context.Context, s *vault.Store, path string) (SteeringDocument, bool, error)
}

// StaticSteering is a SteeringView over fixed values.
type StaticSteering struct {
	List SteeringResolved
	// Docs are the installed documents by path.
	Docs map[string]SteeringDocument
	// Err, when set, is returned by Resolved; InstalledErr by Installed.
	Err, InstalledErr error
}

// Resolved returns the fixed list or Err.
func (v StaticSteering) Resolved(context.Context, *vault.Store) (SteeringResolved, error) {
	if v.Err != nil {
		return SteeringResolved{}, v.Err
	}
	return v.List, nil
}

// Installed returns the fixed document of path.
func (v StaticSteering) Installed(_ context.Context, _ *vault.Store, p string) (SteeringDocument, bool, error) {
	if v.InstalledErr != nil {
		return SteeringDocument{}, false, v.InstalledErr
	}
	d, ok := v.Docs[p]
	return d, ok, nil
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ValidateSteeringResolved checks a resolved list as untrusted input. Every
// issue has the rule steering_unresolved; a list with an issue is never used,
// not even in part. A list with an empty PinsRevision must be empty.
func ValidateSteeringResolved(r SteeringResolved) []Issue {
	var out []Issue
	bad := func(ptr, format string, args ...any) {
		out = append(out, Issue{Rule: RuleSteeringUnresolved, Severity: SeverityError, Pointer: ptr, Message: fmt.Sprintf(format, args...)})
	}
	if r.Schema != SchemaSteeringResolved {
		bad("/schema", "the resolved list does not name the schema %s", SchemaSteeringResolved)
	}
	if r.Filter.Phase != nil {
		bad("/filter/phase", "the resolved list is filtered by phase")
	}
	if r.PinsRevision == "" {
		if len(r.Packages) > 0 || len(r.Documents) > 0 {
			bad("/pins_revision", "a list without a pins revision holds packages or documents")
		}
		return out
	}
	if !isSHA256Hex(r.PinsRevision) {
		bad("/pins_revision", "the pins revision is not a SHA-256")
	}
	pkgs := map[string]SteeringPackage{}
	for i, p := range r.Packages {
		ptr := fmt.Sprintf("/packages/%d", i)
		if p.ID == "" || p.Version == "" || strings.ContainsAny(p.ID+p.Version, "/\\\x00") {
			bad(ptr, "a package has no usable id or version")
			continue
		}
		if !isSHA256Hex(p.PackageDigest) {
			bad(ptr+"/package_digest", "a package digest is not a SHA-256")
		}
		if _, dup := pkgs[p.ID]; dup {
			bad(ptr+"/id", "a package is listed twice")
		}
		pkgs[p.ID] = p
	}
	paths, ids := map[string]bool{}, map[[2]string]bool{}
	for i, d := range r.Documents {
		ptr := fmt.Sprintf("/documents/%d", i)
		p, ok := pkgs[d.Package]
		if !ok {
			bad(ptr+"/package", "a document names a package that is not listed")
			continue
		}
		if d.Version != p.Version || d.PackageDigest != p.PackageDigest {
			bad(ptr+"/version", "a document differs from its package entry in version or digest")
		}
		if d.Document == "" {
			bad(ptr+"/document", "a document has no identifier")
		}
		prefix := SteeringPrefix + p.ID + "/" + p.Version + "/"
		if d.Path == "" || path.Clean(d.Path) != d.Path || strings.ContainsAny(d.Path, "\\\x00") || !strings.HasPrefix(d.Path, prefix) {
			bad(ptr+"/path", "a document path is not a clean path under its package version")
		}
		if !isSHA256Hex(d.SHA256) {
			bad(ptr+"/sha256", "a document digest is not a SHA-256")
		}
		if !canonicalPhaseList(d.Phases) {
			bad(ptr+"/phases", "the phases of a document are not known phases in canonical order")
		}
		if paths[d.Path] {
			bad(ptr+"/path", "a document path is listed twice")
		}
		paths[d.Path] = true
		id := [2]string{d.Package, d.Document}
		if ids[id] {
			bad(ptr+"/document", "a document identity is listed twice")
		}
		ids[id] = true
	}
	return out
}

// States of one consumed steering record against the selection.
const (
	SteeringSame          = "same"
	SteeringVerifyChanged = "verify-changed"
	SteeringRebind        = "rebind"
)

// SteeringGuide names one document revision: identity (package, document),
// path and digest.
type SteeringGuide struct {
	Package, Document, Path, SHA256 string
}

// SteeringRecordDrift is one consumed steering record compared with the
// selection. Selected is the resolved document of the same identity (zero
// when the identity is not resolved).
type SteeringRecordDrift struct {
	Path, SHA256, Applies string
	Package, Document     string
	State                 string
	Selected              SteeringGuide
}

// SteeringDriftResult is the comparison of the steering records of one
// consumed bundle with the selection.
type SteeringDriftResult struct {
	// Selected is false when there is no view or no pins revision.
	Selected     bool
	PinsRevision string
	// Unknown: the selection could not be obtained, is inconsistent, or does
	// not know a consumed path. Reason is a message without file content.
	Unknown bool
	Reason  string
	Records []SteeringRecordDrift
	// Missing are documents of the required set that have no record.
	Missing []SteeringGuide
}

// Changed returns the changed set: the verify-changed records, each with the
// selected package, document, path and digest.
func (d SteeringDriftResult) Changed() []SteeringGuide {
	var out []SteeringGuide
	for _, r := range d.Records {
		if r.State == SteeringVerifyChanged {
			out = append(out, r.Selected)
		}
	}
	return out
}

// NeedsRebind reports a record in state rebind or a missing required document.
func (d SteeringDriftResult) NeedsRebind() bool {
	if len(d.Missing) > 0 {
		return true
	}
	for _, r := range d.Records {
		if r.State == SteeringRebind {
			return true
		}
	}
	return false
}

// SteeringDrift classifies the guideline records under .forgia/steering/ of
// one consumed bundle against the selection of view. Identity is package plus
// document; the version in a path is never compared. A failure of the view is
// a result (Unknown), never an empty selection.
func SteeringDrift(ctx context.Context, s *vault.Store, view SteeringView, guidelines []Guideline) SteeringDriftResult {
	var out SteeringDriftResult
	if view == nil {
		return out
	}
	unknown := func(reason string) SteeringDriftResult {
		return SteeringDriftResult{Selected: true, PinsRevision: out.PinsRevision, Unknown: true, Reason: reason}
	}
	list, err := view.Resolved(ctx, s)
	if err != nil {
		return unknown("the steering selection could not be resolved (" + string(vault.CodeOf(err)) + ")")
	}
	if is := ValidateSteeringResolved(list); len(is) > 0 {
		return unknown("the resolved steering list is inconsistent: " + is[0].Message)
	}
	if list.PinsRevision == "" {
		return out
	}
	out.Selected, out.PinsRevision = true, list.PinsRevision
	resolved := map[[2]string]SteeringDocument{}
	for _, d := range list.Documents {
		resolved[[2]string{d.Package, d.Document}] = d
	}
	bound := map[[2]string]bool{}
	claimedPkg := map[string]bool{}
	claimedScope := map[[2]string]bool{}
	for _, g := range guidelines {
		if !strings.HasPrefix(g.Path, SteeringPrefix) {
			continue
		}
		doc, ok, err := view.Installed(ctx, s, g.Path)
		if err != nil {
			return unknown("a consumed steering path could not be checked (" + string(vault.CodeOf(err)) + ")")
		}
		if !ok || doc.Package == "" || doc.Document == "" || !canonicalPhaseList(doc.Phases) {
			return unknown("a consumed steering path is not a document of an installed version")
		}
		id := [2]string{doc.Package, doc.Document}
		bound[id] = true
		claimedPkg[doc.Package] = true
		for _, sc := range doc.Scopes {
			claimedScope[[2]string{doc.Package, sc}] = true
		}
		rec := SteeringRecordDrift{Path: g.Path, SHA256: g.SHA256, Applies: g.Applies, Package: doc.Package, Document: doc.Document}
		sel, found := resolved[id]
		switch {
		case !found:
			rec.State = SteeringRebind
		default:
			rec.Selected = SteeringGuide{Package: sel.Package, Document: sel.Document, Path: sel.Path, SHA256: sel.SHA256}
			applies, isList := ParsePhases(g.Applies)
			switch {
			case sel.SHA256 == g.SHA256 && samePhases(sel.Phases, doc.Phases):
				rec.State = SteeringSame
			case sel.SHA256 != g.SHA256 && isList && verifyOnly(applies) && verifyOnly(doc.Phases) && verifyOnly(sel.Phases):
				rec.State = SteeringVerifyChanged
			default:
				rec.State = SteeringRebind
			}
		}
		out.Records = append(out.Records, rec)
	}
	for _, d := range list.Documents {
		id := [2]string{d.Package, d.Document}
		if bound[id] || !claimedPkg[d.Package] {
			continue
		}
		required := len(d.Scopes) == 0
		for _, sc := range d.Scopes {
			if claimedScope[[2]string{d.Package, sc}] {
				required = true
			}
		}
		if required {
			out.Missing = append(out.Missing, SteeringGuide{Package: d.Package, Document: d.Document, Path: d.Path, SHA256: d.SHA256})
		}
	}
	sort.SliceStable(out.Missing, func(i, j int) bool { return out.Missing[i].Path < out.Missing[j].Path })
	return out
}

// VerifySteeringGuides reports that every guide file hashes to its digest now,
// read through the store. A missing, oversized, denied or non-regular file is
// false; other failures are errors.
func VerifySteeringGuides(ctx context.Context, s *vault.Store, guides []SteeringGuide) (bool, error) {
	for _, g := range guides {
		res, err := s.HashFile(ctx, g.Path, MaxGuidelineBytes)
		if err != nil {
			switch {
			case vault.IsNotFound(err), vault.CodeOf(err) == vault.CodeInvalidInput, vault.CodeOf(err) == vault.CodePolicyDenied,
				vault.CodeOf(err) == vault.CodeConflict:
				return false, nil
			}
			return false, err
		}
		if res.SHA256 != g.SHA256 {
			return false, nil
		}
	}
	return true, nil
}

// SteeringRecheckGuide is one guide of a stored recheck. Passed means it has
// at least one check and every check has the result pass.
type SteeringRecheckGuide struct {
	Package, Document, Path, SHA256 string
	Passed                          bool
}

// SteeringRecheck is one valid stored recheck.
type SteeringRecheck struct {
	Sequence     int
	Path, SHA256 string
	Guides       []SteeringRecheckGuide
}

// SteeringEvidence is the recheck evidence of the latest attempt of an SDD
// (the answer of Derived.SteeringEvidence). The zero value is "no attempt".
type SteeringEvidence struct {
	// Attempt is the latest committed attempt; State its state.
	Attempt, State string
	// Eligible: the attempt has a delivered report, consumed the contract
	// revision asked for, has no decision or an accepted one, and the SDD is
	// not finalized, archived or terminal.
	Eligible     bool
	ReportSHA256 string
	// ArtifactsVerified: every reported local artifact hashes to its reported
	// digest now, and at least one of them is not a reading receipt.
	ArtifactsVerified bool
	// Invalid: a recheck record of the attempt fails a load rule, or the
	// attempt records are corrupt.
	Invalid bool
	// Rechecks are the valid rechecks in sequence order.
	Rechecks []SteeringRecheck
}

// Steering verification statuses.
const (
	SteeringCurrent         = "current"
	SteeringRecheckRequired = "recheck-required"
	SteeringRebindRequired  = "rebind-required"
	SteeringUnknown         = "unknown"
	SteeringNotApplicable   = "not-applicable"
	SteeringHistorical      = "historical"
)

// SteeringFlags are the inputs of the status that neither the drift nor the
// evidence carries. Historical: the SDD is finalized, archived or terminal, or
// the attempt is rejected, not the latest, or consumed another revision than
// the current SDD. GuidesVerified: the files of the changed set hash to their
// selected digests now (VerifySteeringGuides).
type SteeringFlags struct {
	Historical     bool
	GuidesVerified bool
}

// SteeringStatus is the derived status. Status is "" when no steering is
// selected (no projection). Record is the recheck that established current,
// when one did.
type SteeringStatus struct {
	Status string
	Record *SteeringRecheck
}

// SteeringVerification is the one status function. It is pure. The status
// says which steering revision the evidence of an attempt refers to; it does
// not attest that a reviewer or executor performed the steps they declared.
func SteeringVerification(d SteeringDriftResult, ev SteeringEvidence, f SteeringFlags) SteeringStatus {
	switch {
	case !d.Selected:
		return SteeringStatus{}
	case f.Historical:
		return SteeringStatus{Status: SteeringHistorical}
	case d.Unknown || ev.Invalid:
		return SteeringStatus{Status: SteeringUnknown}
	case len(d.Records) == 0:
		return SteeringStatus{Status: SteeringNotApplicable}
	}
	changed := d.Changed()
	switch {
	case d.NeedsRebind():
		return SteeringStatus{Status: SteeringRebindRequired}
	case len(changed) > 0 && !ev.Eligible:
		return SteeringStatus{Status: SteeringRebindRequired}
	case len(changed) == 0 && !ev.Eligible:
		// nothing changed and nothing was delivered: there is no evidence to
		// call current
		return SteeringStatus{Status: SteeringNotApplicable}
	case len(changed) == 0:
		return SteeringStatus{Status: SteeringCurrent}
	}
	member := map[SteeringGuide]bool{}
	for _, g := range changed {
		member[g] = true
	}
	var latest *SteeringRecheck
	for i := range ev.Rechecks {
		r := &ev.Rechecks[i]
		compatible := len(r.Guides) > 0
		for _, g := range r.Guides {
			if !member[SteeringGuide{Package: g.Package, Document: g.Document, Path: g.Path, SHA256: g.SHA256}] {
				compatible = false
			}
		}
		if compatible && (latest == nil || r.Sequence > latest.Sequence) {
			latest = r
		}
	}
	if latest == nil {
		return SteeringStatus{Status: SteeringRecheckRequired}
	}
	covered := map[SteeringGuide]bool{}
	for _, g := range latest.Guides {
		if !g.Passed {
			return SteeringStatus{Status: SteeringRecheckRequired}
		}
		covered[SteeringGuide{Package: g.Package, Document: g.Document, Path: g.Path, SHA256: g.SHA256}] = true
	}
	for _, g := range changed {
		if !covered[g] {
			return SteeringStatus{Status: SteeringRecheckRequired}
		}
	}
	if !ev.ArtifactsVerified {
		return SteeringStatus{Status: SteeringRecheckRequired}
	}
	if !f.GuidesVerified {
		// the evidence would say current, but the selected guide bytes are
		// not the bytes on disk (or cannot be read): no claim
		return SteeringStatus{Status: SteeringUnknown}
	}
	rec := *latest
	return SteeringStatus{Status: SteeringCurrent, Record: &rec}
}

// StoredTerminal reports that the stored lifecycle of ref is terminal (an SDD
// that is cancelled; an FD that is closed, rejected or abandoned). It reads
// lifecycle.json through the store without the schema validator, for readers
// that hold none. A missing file is not terminal. A file that is not a JSON
// object with a string status is reported as terminal: the caller treats the
// item as closed (fail closed). I/O and policy failures are errors.
func StoredTerminal(ctx context.Context, s *vault.Store, ref Ref) (bool, error) {
	if err := ref.Validate(); err != nil {
		return false, err
	}
	doc, err := s.ReadFile(ctx, ref.Paths().Lifecycle, MaxContractBytes)
	if err != nil {
		if vault.IsNotFound(err) {
			return false, nil
		}
		if vault.CodeOf(err) == vault.CodeInvalidInput {
			return true, nil
		}
		return false, err
	}
	tree, perr := ParseStrict(doc.Data)
	if perr != nil || tree.Kind != KindObject {
		return true, nil
	}
	st := tree.Get("status")
	if st == nil || st.Kind != KindString {
		return true, nil
	}
	return terminalStatus(ref.Kind, st.Str), nil
}
