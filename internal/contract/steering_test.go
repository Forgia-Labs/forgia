package contract

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// steeringFixture is testdata/steering/resolved-pcb.json: the producer's
// resolved list by value, derived variants, and the installed view of 1.0.0.
type steeringFixture struct {
	Resolved map[string]struct {
		Value SteeringResolved `json:"value"`
	} `json:"resolved"`
	Installed map[string]json.RawMessage `json:"installed"`
}

func loadSteeringFixture(t *testing.T) (steeringFixture, map[string]SteeringDocument) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "steering", "resolved-pcb.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx steeringFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var inst struct {
		PackageDigest string             `json:"package_digest"`
		Documents     []SteeringDocument `json:"documents"`
	}
	if err := json.Unmarshal(fx.Installed["pcb-example@1.0.0"], &inst); err != nil {
		t.Fatal(err)
	}
	docs := map[string]SteeringDocument{}
	for _, d := range inst.Documents {
		d.Package, d.Version, d.PackageDigest = "pcb-example", "1.0.0", inst.PackageDigest
		docs[d.Path] = d
	}
	if len(docs) < 4 {
		t.Fatalf("installed view has %d documents", len(docs))
	}
	return fx, docs
}

const (
	fxLayout    = ".forgia/steering/pcb-example/1.0.0/guides/cad/layout-rules.md"
	fxChecklist = ".forgia/steering/pcb-example/1.0.0/guides/cad/review-checklist.md"
	fxPinMap    = ".forgia/steering/pcb-example/1.0.0/guides/firmware/pin-map.md"
)

// cadBundle and firmwareBundle are the guideline records of two consumed
// bundles bound to version 1.0.0, plus one record outside steering.
func cadBundle(docs map[string]SteeringDocument) []Guideline {
	return []Guideline{
		{Path: ".forgia/architecture/constraints.yaml", SHA256: strings.Repeat("0", 64), Applies: "all"},
		{Path: fxLayout, SHA256: docs[fxLayout].SHA256, Applies: "design,implement"},
		{Path: fxChecklist, SHA256: docs[fxChecklist].SHA256, Applies: "verify"},
	}
}

func firmwareBundle(docs map[string]SteeringDocument) []Guideline {
	return []Guideline{{Path: fxPinMap, SHA256: docs[fxPinMap].SHA256, Applies: "implement,verify"}}
}

func TestPhaseGrammar(t *testing.T) {
	if got := CanonicalPhases(); !reflect.DeepEqual(got, []string{"design", "implement", "verify"}) {
		t.Fatalf("canonical phases %v", got)
	}
	for in, want := range map[string][]string{
		"verify":                  {"verify"},
		"design,implement":        {"design", "implement"},
		"design,implement,verify": {"design", "implement", "verify"},
		"implement,verify":        {"implement", "verify"},
	} {
		got, ok := ParsePhases(in)
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "all", "verify,design", "verify,verify", "design, verify", "review", "design,", "Verify"} {
		if got, ok := ParsePhases(in); ok {
			t.Errorf("%q parsed as a phase list: %v", in, got)
		}
	}
}

// M1: the fixture loads by value in the producer's field names, and every
// malformed list is refused whole.
func TestSteeringResolvedFixtureAndValidation(t *testing.T) {
	fx, _ := loadSteeringFixture(t)
	for name, v := range fx.Resolved {
		if is := ValidateSteeringResolved(v.Value); len(is) != 0 {
			t.Errorf("fixture %s rejected: %+v", name, is)
		}
	}
	base := fx.Resolved["base"].Value
	if base.Schema != SchemaSteeringResolved || len(base.Packages) != 1 || len(base.Documents) != 3 || base.Filter.Phase != nil {
		t.Fatalf("base did not load by value: %+v", base)
	}
	d0 := base.Documents[0]
	if d0.Document != "cad-layout-rules" || d0.Package != "pcb-example" || d0.Version != "1.0.0" || d0.Ref == "" ||
		d0.Title == "" || d0.Size == 0 || len(d0.Scopes) != 1 || len(d0.Phases) != 2 || d0.PackageDigest != base.Packages[0].PackageDigest {
		t.Fatalf("a producer field was not read: %+v", d0)
	}
	clone := func() SteeringResolved {
		var c SteeringResolved
		b, _ := json.Marshal(base)
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	phase := "verify"
	cases := map[string]func(r *SteeringResolved){
		"schema":              func(r *SteeringResolved) { r.Schema = "forgia.steering-resolved/v2" },
		"filtered":            func(r *SteeringResolved) { r.Filter.Phase = &phase },
		"pins not a digest":   func(r *SteeringResolved) { r.PinsRevision = "abc" },
		"no pins with docs":   func(r *SteeringResolved) { r.PinsRevision = "" },
		"package twice":       func(r *SteeringResolved) { r.Packages = append(r.Packages, r.Packages[0]) },
		"package no version":  func(r *SteeringResolved) { r.Packages[0].Version = "" },
		"package digest":      func(r *SteeringResolved) { r.Packages[0].PackageDigest = "x" },
		"document package":    func(r *SteeringResolved) { r.Documents[0].Package = "other" },
		"document version":    func(r *SteeringResolved) { r.Documents[0].Version = "9.9.9" },
		"document pkg digest": func(r *SteeringResolved) { r.Documents[0].PackageDigest = strings.Repeat("a", 64) },
		"document no id":      func(r *SteeringResolved) { r.Documents[0].Document = "" },
		"path outside":        func(r *SteeringResolved) { r.Documents[0].Path = ".forgia/architecture/x.md" },
		"path other version": func(r *SteeringResolved) {
			r.Documents[0].Path = strings.Replace(r.Documents[0].Path, "1.0.0", "2.0.0", 1)
		},
		"path traversal": func(r *SteeringResolved) { r.Documents[0].Path = ".forgia/steering/pcb-example/1.0.0/../x.md" },
		"path backslash": func(r *SteeringResolved) { r.Documents[0].Path += `\x` },
		"sha upper":      func(r *SteeringResolved) { r.Documents[0].SHA256 = strings.ToUpper(r.Documents[0].SHA256) },
		"phases empty":   func(r *SteeringResolved) { r.Documents[0].Phases = nil },
		"phases unknown": func(r *SteeringResolved) { r.Documents[0].Phases = []string{"review"} },
		"phases order":   func(r *SteeringResolved) { r.Documents[0].Phases = []string{"implement", "design"} },
		"path twice":     func(r *SteeringResolved) { r.Documents[1].Path = r.Documents[0].Path },
		"identity twice": func(r *SteeringResolved) { r.Documents[1].Document = r.Documents[0].Document },
	}
	_, docs := loadSteeringFixture(t)
	for name, mut := range cases {
		r := clone()
		mut(&r)
		is := ValidateSteeringResolved(r)
		if len(is) == 0 {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, i := range is {
			if i.Rule != RuleSteeringUnresolved || i.Severity != SeverityError {
				t.Errorf("%s: issue %+v", name, i)
			}
		}
		// never used in part: the drift is unknown and names no record
		d := SteeringDrift(context.Background(), nil, StaticSteering{List: r, Docs: docs}, cadBundle(docs))
		if !d.Selected || !d.Unknown || len(d.Records) != 0 || d.Reason == "" {
			t.Errorf("%s: a malformed list was used: %+v", name, d)
		}
	}
}

// M2 (X1): the comparison per fixture variant. Identity is package plus
// document: a record bound at version 1.0.0 is compared with the document of
// the same identity under another version directory.
func TestSteeringDriftVariants(t *testing.T) {
	fx, docs := loadSteeringFixture(t)
	ctx := context.Background()
	drift := func(variant string, bundle []Guideline) SteeringDriftResult {
		t.Helper()
		v, ok := fx.Resolved[variant]
		if !ok {
			t.Fatalf("no variant %s", variant)
		}
		return SteeringDrift(ctx, nil, StaticSteering{List: v.Value, Docs: docs}, bundle)
	}
	states := func(d SteeringDriftResult) map[string]string {
		m := map[string]string{}
		for _, r := range d.Records {
			m[r.Document] = r.State
		}
		return m
	}
	cad, fw := cadBundle(docs), firmwareBundle(docs)

	for _, variant := range []string{"base", "upgrade-identical"} {
		d := drift(variant, cad)
		if !d.Selected || d.Unknown || d.NeedsRebind() || len(d.Changed()) != 0 ||
			!reflect.DeepEqual(states(d), map[string]string{"cad-layout-rules": SteeringSame, "cad-review-checklist": SteeringSame}) {
			t.Errorf("%s: %+v", variant, d)
		}
	}
	// a renamed version directory with the same package and document is the
	// same identity: the selected path differs from the pinned one
	d := drift("upgrade-identical", cad)
	for _, r := range d.Records {
		if r.Selected.Path == r.Path || !strings.Contains(r.Selected.Path, "/1.1.0/") || r.Selected.SHA256 != r.SHA256 || r.Package != "pcb-example" {
			t.Errorf("identity across versions: %+v", r)
		}
	}

	d = drift("upgrade-verify-changed", cad)
	if d.NeedsRebind() || !reflect.DeepEqual(states(d), map[string]string{"cad-layout-rules": SteeringSame, "cad-review-checklist": SteeringVerifyChanged}) {
		t.Fatalf("upgrade-verify-changed: %+v", d)
	}
	sel := fx.Resolved["upgrade-verify-changed"].Value.Documents[1]
	want := []SteeringGuide{{Package: "pcb-example", Document: "cad-review-checklist", Path: sel.Path, SHA256: sel.SHA256}}
	if !reflect.DeepEqual(d.Changed(), want) {
		t.Fatalf("changed set %+v, want %+v", d.Changed(), want)
	}
	if d2 := drift("upgrade-verify-changed", fw); d2.NeedsRebind() || len(d2.Changed()) != 0 || states(d2)["firmware-pin-map"] != SteeringSame {
		t.Errorf("the firmware bundle is touched by a CAD checklist change: %+v", d2)
	}

	for variant, bundle := range map[string][]Guideline{
		"upgrade-cad-changed":        cad,
		"upgrade-verify-phase-moved": cad,
		"upgrade-cad-added":          cad,
		"scope-firmware-dropped":     fw,
		"selected-empty":             cad,
	} {
		d := drift(variant, bundle)
		if !d.Selected || d.Unknown || !d.NeedsRebind() || len(d.Changed()) != 0 {
			t.Errorf("%s: want rebind and no recheck: %+v", variant, d)
		}
	}
	if d := drift("upgrade-cad-added", cad); len(d.Missing) != 1 || d.Missing[0].Document != "cad-stackup" {
		t.Errorf("the added document of a claimed scope is not missing: %+v", d.Missing)
	}
	if d := drift("upgrade-cad-added", fw); d.NeedsRebind() {
		t.Errorf("a firmware bundle is asked for a CAD document: %+v", d)
	}
	if d := drift("scope-firmware-dropped", cad); d.NeedsRebind() {
		t.Errorf("a CAD bundle is touched by the dropped firmware scope: %+v", d)
	}
	// a record whose applies is not exactly verify is never verify-changed,
	// even when both manifests say verify
	odd := []Guideline{{Path: fxChecklist, SHA256: docs[fxChecklist].SHA256, Applies: "all"}}
	if d := drift("upgrade-verify-changed", odd); !d.NeedsRebind() || len(d.Changed()) != 0 {
		t.Errorf("free-text applies was treated as verify-only: %+v", d)
	}
	// the same digest with other phases is a rebind
	moved := fx.Resolved["upgrade-identical"].Value
	moved.Documents = append([]SteeringDocument(nil), moved.Documents...)
	moved.Documents[1].Phases = []string{"implement", "verify"}
	if d := SteeringDrift(ctx, nil, StaticSteering{List: moved, Docs: docs}, cad); states(d)["cad-review-checklist"] != SteeringRebind {
		t.Errorf("same digest, other phases: %+v", d)
	}

	// not selected
	for name, view := range map[string]SteeringView{
		"nil view": nil,
		"none":     StaticSteering{List: fx.Resolved["none"].Value, Docs: docs},
	} {
		if d := SteeringDrift(ctx, nil, view, cad); d.Selected || d.Unknown || len(d.Records) != 0 {
			t.Errorf("%s: %+v", name, d)
		}
	}
	// a selection without steering records: selected, nothing to compare
	if d := drift("base", cad[:1]); !d.Selected || d.Unknown || len(d.Records) != 0 || d.NeedsRebind() {
		t.Errorf("no steering record: %+v", d)
	}
	// unknown, never an empty selection
	boom := vault.Errorf(vault.CodeIO, "resolver failed")
	for name, view := range map[string]SteeringView{
		"failing view":      StaticSteering{Err: boom},
		"failing installed": StaticSteering{List: fx.Resolved["base"].Value, Docs: docs, InstalledErr: boom},
		"unknown path":      StaticSteering{List: fx.Resolved["base"].Value, Docs: map[string]SteeringDocument{}},
		"plain error":       StaticSteering{Err: errors.New("x")},
	} {
		d := SteeringDrift(ctx, nil, view, cad)
		if !d.Selected || !d.Unknown || d.Reason == "" || len(d.Records) != 0 {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

func guideOf(g SteeringGuide, passed bool) SteeringRecheckGuide {
	return SteeringRecheckGuide{Package: g.Package, Document: g.Document, Path: g.Path, SHA256: g.SHA256, Passed: passed}
}

// M3 (G6, G7): one case per status row, and one per way a row 7 candidate
// fails.
func TestSteeringVerificationRows(t *testing.T) {
	g1 := SteeringGuide{Package: "p", Document: "checklist", Path: ".forgia/steering/p/2/c.md", SHA256: strings.Repeat("1", 64)}
	g2 := SteeringGuide{Package: "p", Document: "signoff", Path: ".forgia/steering/p/2/s.md", SHA256: strings.Repeat("2", 64)}
	old := SteeringGuide{Package: "p", Document: "checklist", Path: ".forgia/steering/p/1.5/c.md", SHA256: strings.Repeat("9", 64)}
	rec := func(state string, sel SteeringGuide) SteeringRecordDrift {
		return SteeringRecordDrift{Path: ".forgia/steering/p/1/" + sel.Document, SHA256: strings.Repeat("0", 64), Applies: "verify",
			Package: sel.Package, Document: sel.Document, State: state, Selected: sel}
	}
	same := SteeringDriftResult{Selected: true, Records: []SteeringRecordDrift{rec(SteeringSame, g1)}}
	changed := SteeringDriftResult{Selected: true, Records: []SteeringRecordDrift{rec(SteeringVerifyChanged, g1), rec(SteeringVerifyChanged, g2)}}
	pass := func(seq int, gs ...SteeringRecheckGuide) SteeringRecheck {
		return SteeringRecheck{Sequence: seq, Path: "attempts/a-1/r.json", SHA256: strings.Repeat("a", 64), Guides: gs}
	}
	full := pass(1, guideOf(g1, true), guideOf(g2, true))
	evOf := func(rs ...SteeringRecheck) SteeringEvidence {
		return SteeringEvidence{Attempt: "a-1", State: "accepted", Eligible: true, ArtifactsVerified: true, Rechecks: rs}
	}
	ok := SteeringFlags{GuidesVerified: true}

	cases := []struct {
		name string
		d    SteeringDriftResult
		ev   SteeringEvidence
		f    SteeringFlags
		want string
		rec  int // sequence of the deciding record, 0 for none
	}{
		{"row 1: not selected", SteeringDriftResult{}, evOf(full), ok, "", 0},
		{"row 2: historical", changed, evOf(full), SteeringFlags{Historical: true, GuidesVerified: true}, SteeringHistorical, 0},
		{"row 2 before row 3", SteeringDriftResult{Selected: true, Unknown: true}, evOf(), SteeringFlags{Historical: true}, SteeringHistorical, 0},
		{"row 3: unknown selection", SteeringDriftResult{Selected: true, Unknown: true}, evOf(full), ok, SteeringUnknown, 0},
		{"row 3: invalid recheck", changed, func() SteeringEvidence { e := evOf(full); e.Invalid = true; return e }(), ok, SteeringUnknown, 0},
		{"row 3: invalid recheck, nothing changed", same, func() SteeringEvidence { e := evOf(); e.Invalid = true; return e }(), ok, SteeringUnknown, 0},
		{"row 4: no steering record", SteeringDriftResult{Selected: true}, evOf(), ok, SteeringNotApplicable, 0},
		{"row 5: a record needs a rebind", SteeringDriftResult{Selected: true, Records: []SteeringRecordDrift{rec(SteeringVerifyChanged, g1), rec(SteeringRebind, g2)}},
			evOf(pass(1, guideOf(g1, true))), ok, SteeringRebindRequired, 0},
		{"row 5: a required document is missing", SteeringDriftResult{Selected: true, Records: []SteeringRecordDrift{rec(SteeringSame, g1)}, Missing: []SteeringGuide{g2}},
			evOf(), ok, SteeringRebindRequired, 0},
		{"row 5: changed and no delivered report", changed, SteeringEvidence{Attempt: "a-1", State: "open"}, ok, SteeringRebindRequired, 0},
		{"row 6: all same, delivered", same, evOf(), ok, SteeringCurrent, 0},
		{"row 6: all same, nothing delivered", same, SteeringEvidence{Attempt: "a-1", State: "open"}, ok, SteeringNotApplicable, 0},
		{"row 6: all same, no attempt", same, SteeringEvidence{}, ok, SteeringNotApplicable, 0},
		{"row 7: full pass", changed, evOf(full), ok, SteeringCurrent, 1},
		{"row 7: pass in two guides of the latest record", changed, evOf(pass(1, guideOf(g1, false)), pass(2, guideOf(g1, true), guideOf(g2, true))), ok, SteeringCurrent, 2},
		{"row 8: no recheck", changed, evOf(), ok, SteeringRecheckRequired, 0},
		{"row 8: a member not named", changed, evOf(pass(1, guideOf(g1, true))), ok, SteeringRecheckRequired, 0},
		{"row 8: one check failed or not run", changed, evOf(pass(1, guideOf(g1, true), guideOf(g2, false))), ok, SteeringRecheckRequired, 0},
		{"row 8: artifacts unverified", changed, func() SteeringEvidence { e := evOf(full); e.ArtifactsVerified = false; return e }(), ok, SteeringRecheckRequired, 0},
		{"row 8: a later compatible failure after a pass", changed, evOf(full, pass(2, guideOf(g1, false), guideOf(g2, true))), ok, SteeringRecheckRequired, 0},
		{"row 8: a later compatible partial record after a pass", changed, evOf(full, pass(2, guideOf(g1, true))), ok, SteeringRecheckRequired, 0},
		{"row 7: a later record for another digest is ignored", changed, evOf(full, pass(2, guideOf(old, false))), ok, SteeringCurrent, 1},
		{"row 8: only a record for another digest", changed, evOf(pass(1, guideOf(old, true))), ok, SteeringRecheckRequired, 0},
		{"row 8: a record mixing a member with a foreign guide is not compatible", changed, evOf(pass(1, guideOf(g1, true), guideOf(g2, true), guideOf(old, true))), ok, SteeringRecheckRequired, 0},
		{"selected guide bytes not verified: no claim", changed, evOf(full), SteeringFlags{}, SteeringUnknown, 0},
	}
	for _, c := range cases {
		got := SteeringVerification(c.d, c.ev, c.f)
		if got.Status != c.want {
			t.Errorf("%s: status %q, want %q", c.name, got.Status, c.want)
		}
		switch {
		case c.rec == 0 && got.Record != nil:
			t.Errorf("%s: unexpected deciding record %+v", c.name, got.Record)
		case c.rec != 0 && (got.Record == nil || got.Record.Sequence != c.rec):
			t.Errorf("%s: deciding record %+v, want sequence %d", c.name, got.Record, c.rec)
		}
	}
}

// A guide passes only when every one of its checks passed; the evidence
// carries that as Passed, and the status never upgrades it.
func TestSteeringVerificationNeverCurrentWithoutEvidence(t *testing.T) {
	g := SteeringGuide{Package: "p", Document: "c", Path: ".forgia/steering/p/2/c.md", SHA256: strings.Repeat("1", 64)}
	d := SteeringDriftResult{Selected: true, Records: []SteeringRecordDrift{{State: SteeringVerifyChanged, Selected: g}}}
	for _, ev := range []SteeringEvidence{
		{},
		{Eligible: true},
		{Eligible: true, ArtifactsVerified: true},
		{Eligible: true, ArtifactsVerified: true, Rechecks: []SteeringRecheck{{Sequence: 1}}},
		{Eligible: true, ArtifactsVerified: true, Rechecks: []SteeringRecheck{{Sequence: 1, Guides: []SteeringRecheckGuide{guideOf(g, false)}}}},
		{Eligible: false, ArtifactsVerified: true, Rechecks: []SteeringRecheck{{Sequence: 1, Guides: []SteeringRecheckGuide{guideOf(g, true)}}}},
	} {
		if got := SteeringVerification(d, ev, SteeringFlags{GuidesVerified: true}); got.Status == SteeringCurrent {
			t.Errorf("current from %+v", ev)
		}
	}
}

func TestStoredOnlyAndEnvHaveNoSteering(t *testing.T) {
	ev, err := StoredOnly{}.SteeringEvidence("FD-1", "SDD-1", strings.Repeat("a", 64))
	if err != nil || !reflect.DeepEqual(ev, SteeringEvidence{}) {
		t.Fatalf("StoredOnly: %+v %v", ev, err)
	}
	e, err := NewEnv(os.DirFS("../../schemas/v1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Steering != nil {
		t.Fatal("NewEnv set a steering view")
	}
	if limit := int64(MaxGuidelineBytes); limit != int64(maxGuidelineBytes) {
		t.Fatalf("guideline limit %d differs from the limit of the pins", limit)
	}
}

func TestVerifySteeringGuidesAndStoredTerminal(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rel := ".forgia/steering/p/1/c.md"
	e.writeFile(rel, "check the board\n")
	sum := vault.Revision([]byte("check the board\n"))
	g := SteeringGuide{Package: "p", Document: "c", Path: rel, SHA256: sum}
	if ok, err := VerifySteeringGuides(ctx, e.s, []SteeringGuide{g}); err != nil || !ok {
		t.Fatalf("matching guide: %v %v", ok, err)
	}
	if ok, err := VerifySteeringGuides(ctx, e.s, nil); err != nil || !ok {
		t.Fatalf("no guide: %v %v", ok, err)
	}
	e.writeFile(rel, "check the board twice\n")
	if ok, err := VerifySteeringGuides(ctx, e.s, []SteeringGuide{g}); err != nil || ok {
		t.Fatalf("edited guide verified: %v %v", ok, err)
	}
	g.Path = ".forgia/steering/p/1/missing.md"
	if ok, err := VerifySteeringGuides(ctx, e.s, []SteeringGuide{g}); err != nil || ok {
		t.Fatalf("missing guide verified: %v %v", ok, err)
	}
	// a guide the read policy denies is not verified (and is no error)
	e.writeFile(rel, "check the board\n")
	g.Path = rel
	e.setReadDeny(".forgia/steering/**")
	if ok, err := VerifySteeringGuides(ctx, e.reopen(), []SteeringGuide{g}); err != nil || ok {
		t.Fatalf("denied guide verified: %v %v", ok, err)
	}
	e.setReadDeny("nothing-denied/**")

	sref := Ref{Kind: vault.DocSDD, FD: "FD-1", SDD: "SDD-1"}
	fref := Ref{Kind: vault.DocFD, FD: "FD-1"}
	if term, err := StoredTerminal(ctx, e.s, sref); err != nil || term {
		t.Fatalf("absent lifecycle: %v %v", term, err)
	}
	for status, want := range map[string]bool{"ready": false, "planned": false, "cancelled": true} {
		e.writeFile(sref.Paths().Lifecycle, `{"status":"`+status+`"}`)
		if term, err := StoredTerminal(ctx, e.s, sref); err != nil || term != want {
			t.Errorf("SDD %s: %v %v", status, term, err)
		}
	}
	for status, want := range map[string]bool{"approved": false, "closed": true, "rejected": true, "abandoned": true} {
		e.writeFile(fref.Paths().Lifecycle, `{"status":"`+status+`"}`)
		if term, err := StoredTerminal(ctx, e.s, fref); err != nil || term != want {
			t.Errorf("FD %s: %v %v", status, term, err)
		}
	}
	// unreadable as a lifecycle: closed, fail closed
	for _, bad := range []string{"{not json", `["x"]`, `{"status":5}`, `{}`} {
		e.writeFile(sref.Paths().Lifecycle, bad)
		if term, err := StoredTerminal(ctx, e.s, sref); err != nil || !term {
			t.Errorf("%q: %v %v", bad, term, err)
		}
	}
}
