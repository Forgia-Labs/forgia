package steering

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const pinsFile = ".forgia/steering/pins.json"

// next returns the fixture at a later version with one changed document.
func next(t testing.TB, version string, changed int) spec {
	sp := fixture(t, version)
	sp.docs[changed].body += "\nRevised in " + version + ".\n"
	return sp
}

func upgrade(t testing.TB, s *vault.Store, version string) PinResult {
	t.Helper()
	res, err := Upgrade(bg, s, PinRequest{ID: "pcb-example", Version: version})
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	return res
}

// T7: activate and upgrade write pins.json once, or not at all.
func TestActivateAndUpgradeAtomic(t *testing.T) {
	s, root := newVault(t)
	install(t, s, fixture(t, "1.0.0"))
	install(t, s, next(t, "1.1.0", docChecklist))
	versions := tree(t, root, ".forgia/steering/pcb-example")
	req := PinRequest{ID: "pcb-example", Version: "1.0.0", Scopes: []string{"firmware", "cad", "cad"}}

	// Refusals change nothing.
	_, err := Activate(bg, s, PinRequest{ID: "pcb-example", Version: "2.0.0"})
	wantRule(t, err, "steering_not_installed")
	_, err = Activate(bg, s, PinRequest{ID: "pcb-example", Version: "1.0.0", Scopes: []string{"thermal"}})
	wantRule(t, err, "steering_scope_unknown")
	_, err = Activate(bg, s, PinRequest{ID: "pcb-example", Version: "1.0.0", Scopes: []string{"cad"}, AllScopes: true})
	wantCode(t, err, vault.CodeInvalidInput, "not both")
	_, err = Activate(bg, s, PinRequest{ID: "pcb-example", Version: "1.0.0", ExpectedRevision: strings.Repeat("0", 64)})
	wantCode(t, err, vault.CodeConflict, "steering_pins_changed")
	_, err = Upgrade(bg, s, PinRequest{ID: "pcb-example", Version: "1.1.0"})
	wantRule(t, err, "steering_not_active")
	if _, err := os.Stat(filepath.Join(root, pinsFile)); !os.IsNotExist(err) {
		t.Fatal("a refused change created pins.json")
	}

	// A fault after the first pins file was linked: the file is complete.
	faulty, hit := failAt(s, 1, "create.after_link")
	if _, err := Activate(bg, faulty, req); err == nil || hit() == "" {
		t.Fatalf("fault not reached: %v", err)
	}
	set, err := readPins(bg, s)
	if err != nil || len(set.pins) != 1 || set.pins[0].Version != "1.0.0" || strings.Join(set.pins[0].Scopes, ",") != "cad,firmware" {
		t.Fatalf("pins after the fault: %+v %v", set, err)
	}
	if set.pins[0].PackageDigest != fixtureDigest || set.pins[0].ArchiveSHA256 == fixtureDigest || len(set.pins[0].ArchiveSHA256) != 64 {
		t.Fatalf("the pin does not hold both digests: %+v", set.pins[0])
	}

	// The identical request writes nothing.
	before := read(t, root, pinsFile)
	res, err := Activate(bg, s, req)
	if err != nil || res.Changed || res.PinsRevision != set.revision || !bytes.Equal(read(t, root, pinsFile), before) {
		t.Fatalf("identical activate: %+v %v", res, err)
	}
	// Another selection for an active package is refused.
	_, err = Activate(bg, s, PinRequest{ID: "pcb-example", Version: "1.0.0", AllScopes: true})
	wantRule(t, err, "steering_already_active")
	_, err = Activate(bg, s, PinRequest{ID: "pcb-example", Version: "1.1.0"})
	wantRule(t, err, "steering_already_active")

	// Upgrade: a stale revision, a target that does not verify and a version
	// that is not higher change nothing.
	_, err = Upgrade(bg, s, PinRequest{ID: "pcb-example", Version: "1.1.0", ExpectedRevision: strings.Repeat("0", 64)})
	wantCode(t, err, vault.CodeConflict, "steering_pins_changed")
	_, err = Upgrade(bg, s, PinRequest{ID: "pcb-example", Version: "1.0.0"})
	wantRule(t, err, "steering_not_higher")
	guide := ".forgia/steering/pcb-example/1.1.0/examples/sdd-excerpt.md"
	orig := read(t, root, guide)
	write(t, root, guide, []byte("edited\n"))
	_, err = Upgrade(bg, s, PinRequest{ID: "pcb-example", Version: "1.1.0"})
	wantRule(t, err, "steering_modified")
	write(t, root, guide, orig)
	if !bytes.Equal(read(t, root, pinsFile), before) {
		t.Fatal("a refused upgrade changed pins.json")
	}

	// A fault after the replacement was renamed: the new file is complete.
	faulty, hit = failAt(s, 1, "replace.after_rename")
	if _, err := Upgrade(bg, faulty, PinRequest{ID: "pcb-example", Version: "1.1.0", ExpectedRevision: set.revision}); err == nil || hit() == "" {
		t.Fatalf("fault not reached: %v", err)
	}
	set2, err := readPins(bg, s)
	if err != nil || len(set2.pins) != 1 || set2.pins[0].Version != "1.1.0" || strings.Join(set2.pins[0].Scopes, ",") != "cad,firmware" {
		t.Fatalf("pins after the fault: %+v %v", set2, err)
	}
	if got := tree(t, root, ".forgia/steering/pcb-example"); got != versions {
		t.Fatal("activate or upgrade changed an installed file")
	}
}

// T8: an upgrade keeps every installed file and the selected scopes.
func TestUpgradeKeepsPriorVersion(t *testing.T) {
	s, root := active(t)
	install(t, s, next(t, "1.1.0", docChecklist))
	noFirmware := next(t, "1.2.0", docPinMap)
	noFirmware.scopes = noFirmware.scopes[:1]
	noFirmware.docs = noFirmware.docs[:2]
	install(t, s, noFirmware)
	versions := tree(t, root, ".forgia/steering/pcb-example")

	res := upgrade(t, s, "1.1.0")
	if !res.Changed || res.FromVersion != "1.0.0" || res.Pin.Version != "1.1.0" || strings.Join(res.Pin.Scopes, ",") != "cad,firmware" {
		t.Fatalf("upgrade: %+v", res)
	}
	if res.PinsRevision != sum(read(t, root, pinsFile)) {
		t.Fatal("the result does not carry the new pins revision")
	}
	// A kept scope that the target does not declare is refused; naming the
	// scopes again is accepted.
	_, err := Upgrade(bg, s, PinRequest{ID: "pcb-example", Version: "1.2.0"})
	wantRule(t, err, "steering_scope_unknown")
	res, err = Upgrade(bg, s, PinRequest{ID: "pcb-example", Version: "1.2.0", AllScopes: true})
	if err != nil || res.FromVersion != "1.1.0" || strings.Join(res.Pin.Scopes, ",") != "cad" {
		t.Fatalf("upgrade with scopes: %+v %v", res, err)
	}
	if got := tree(t, root, ".forgia/steering/pcb-example"); got != versions {
		t.Fatalf("an upgrade changed an installed file\n%s\n--- want\n%s", got, versions)
	}
	for _, v := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		in, err := loadVersion(bg, s, "pcb-example", v)
		if err != nil || in == nil {
			t.Fatalf("%s is no longer installed: %v", v, err)
		}
		if issues, err := verifyTree(bg, s, in); err != nil || len(issues) > 0 {
			t.Fatalf("%s no longer verifies: %v %v", v, issues, err)
		}
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs\n got %s\nwant %s", name, got, want)
	}
}

func resolved(t *testing.T, s *vault.Store, phase string) []byte {
	t.Helper()
	list, err := Resolve(bg, s, phase)
	if err != nil {
		t.Fatalf("resolve %q: %v", phase, err)
	}
	if issues := contract.ValidateSteeringResolved(contract.SteeringResolved{Schema: list.Schema, PinsRevision: list.PinsRevision,
		Packages: list.Packages, Documents: list.Documents}); len(issues) > 0 {
		t.Fatalf("the list is not a valid resolved list: %v", issues)
	}
	b, err := canonicalLine(list)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// T9: the resolved list is deterministic and has the shape of the fixtures.
func TestResolveGoldens(t *testing.T) {
	empty, emptyRoot := newVault(t)
	before := tree(t, emptyRoot, ".")
	golden(t, "resolved.empty.json", resolved(t, empty, ""))
	if tree(t, emptyRoot, ".") != before {
		t.Fatal("a read changed a vault without steering")
	}

	s, root := active(t)
	before = tree(t, root, ".")
	all, impl := resolved(t, s, ""), resolved(t, s, "implement")
	golden(t, "resolved.json", all)
	golden(t, "resolved.implement.json", impl)
	if !bytes.Equal(resolved(t, s, ""), all) || !bytes.Equal(resolved(t, s, "implement"), impl) {
		t.Fatal("two calls differ")
	}
	if tree(t, root, ".") != before {
		t.Fatal("a read changed the vault")
	}
	if strings.Count(string(all), "null") != 1 || !strings.Contains(string(all), `"filter":{"phase":null}`) || strings.Contains(string(impl), "null") {
		t.Fatalf("a list is encoded as null: %s", all)
	}
	list, _ := Resolve(bg, s, "")
	if len(list.Documents) != 3 || list.PinsRevision != sum(read(t, root, pinsFile)) || list.Packages[0].PackageDigest != fixtureDigest {
		t.Fatalf("list %+v", list)
	}
	if _, err := Resolve(bg, s, "deploy"); vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Fatalf("unknown phase: %v", err)
	}

	// A package without selected scopes resolves its unscoped documents only;
	// an empty active set is an empty list with a revision.
	other := fixture(t, "1.0.0")
	other.id = "other"
	other.docs[docPanel].scopes = []string{}
	install(t, s, other)
	activate(t, s, "other", "1.0.0")
	list, err := Resolve(bg, s, "")
	if err != nil || len(list.Packages) != 2 || list.Packages[0].ID != "other" || len(list.Documents) != 4 ||
		list.Documents[0].Document != "fabrication-panel-notes" || list.Packages[0].Scopes == nil {
		t.Fatalf("two packages: %+v %v", list, err)
	}
}

// T10: any disagreement fails the whole resolution; no partial list.
func TestResolveFailsClosed(t *testing.T) {
	pin := func(old, new string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) {
			b := read(t, root, pinsFile)
			if !bytes.Contains(b, []byte(old)) {
				t.Fatalf("%q not in pins", old)
			}
			write(t, root, pinsFile, bytes.Replace(b, []byte(old), []byte(new), 1))
		}
	}
	rm := func(rel string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
		}
	}
	put := func(rel string, data []byte) func(t *testing.T, root string) {
		return func(t *testing.T, root string) { write(t, root, rel, data) }
	}
	zeros := strings.Repeat("0", 64)
	cases := []struct {
		name, rule string
		break_     func(t *testing.T, root string)
	}{
		{"receipt missing", "steering_not_installed", rm(fxDir + ".json")},
		{"receipt not canonical", "steering_modified", put(fxDir+".json", []byte("{}\n"))},
		{"pin package digest differs", "steering_pin_mismatch", pin(`"package_digest":"`+fixtureDigest, `"package_digest":"`+zeros)},
		{"pin archive digest differs", "steering_pin_mismatch", func(t *testing.T, root string) {
			// replace the whole value, keeping the file canonical
			b, key := read(t, root, pinsFile), []byte(`"archive_sha256":"`)
			i := bytes.Index(b, key) + len(key)
			write(t, root, pinsFile, append(append(append([]byte{}, b[:i]...), zeros...), b[i+64:]...))
		}},
		{"pin scope not declared", "steering_pin_mismatch", pin(`"firmware"`, `"thermal"`)},
		{"pin version not installed", "steering_not_installed", pin(`"version":"1.0.0"`, `"version":"3.0.0"`)},
		{"pins not canonical", "steering_pins_invalid", pin(`{"packages"`, `{ "packages"`)},
		{"pins with another member", "steering_pins_invalid", pin(`"schema"`, `"previous":{},"schema"`)},
		{"pins not a file", "steering_pins_invalid", func(t *testing.T, root string) {
			rm(pinsFile)(t, root)
			write(t, root, pinsFile+"/x", []byte("x"))
		}},
		{"manifest edited", "steering_modified", put(fxDir+"/steering.json", []byte("{}\n"))},
		{"manifest missing", "steering_modified", rm(fxDir + "/steering.json")},
		{"guide edited", "steering_modified", put(fxDir+"/guides/cad/layout-rules.md", []byte("edited\n"))},
		{"guide missing", "steering_modified", rm(fxDir + "/guides/firmware/pin-map.md")},
		{"guide too large", "steering_modified", put(fxDir+"/guides/firmware/pin-map.md", make([]byte, MaxMemberBytes+1))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, root := active(t)
			c.break_(t, root)
			list, err := Resolve(bg, s, "")
			wantRule(t, err, c.rule)
			if list.Schema != "" || list.Packages != nil || list.Documents != nil {
				t.Fatalf("a failed resolution returned a list: %+v", list)
			}
			if _, err := (View{}).Resolved(bg, s); err == nil || vault.CodeOf(err) != vault.CodePreconditionFailed {
				t.Fatalf("the view did not fail closed: %v", err)
			}
		})
	}
	t.Run("a file that is not resolved does not block", func(t *testing.T) {
		s, root := active(t)
		write(t, root, fxDir+"/guides/fabrication/panel-notes.md", []byte("edited\n"))
		if _, err := Resolve(bg, s, ""); err != nil {
			t.Fatal(err)
		}
		// but it blocks a new pin of that version
		_, err := Activate(bg, s, PinRequest{ID: "pcb-example", Version: "1.0.0", AllScopes: true})
		wantRule(t, err, "steering_modified")
	})
	t.Run("every finding is reported", func(t *testing.T) {
		s, root := active(t)
		write(t, root, fxDir+"/guides/cad/layout-rules.md", []byte("edited\n"))
		write(t, root, fxDir+"/guides/firmware/pin-map.md", []byte("edited\n"))
		_, err := Resolve(bg, s, "")
		if got := rules(err); len(got) != 2 {
			t.Fatalf("findings %v", got)
		}
	})
}

func guideline(d contract.SteeringDocument) contract.Guideline {
	return contract.Guideline{Path: d.Path, SHA256: d.SHA256, Applies: strings.Join(d.Phases, ",")}
}

// T11: the view satisfies the consumer of FD-015 on real trees.
func TestViewAgainstContract(t *testing.T) {
	s, root := active(t)
	var view contract.SteeringView = View{}
	list, err := view.Resolved(bg, s)
	if err != nil {
		t.Fatal(err)
	}
	if issues := contract.ValidateSteeringResolved(list); len(issues) > 0 || len(list.Documents) != 3 || list.Filter.Phase != nil {
		t.Fatalf("resolved list: %v %+v", issues, list)
	}
	// A contract consumed the three resolved guides at 1.0.0.
	var consumed []contract.Guideline
	for _, d := range list.Documents {
		consumed = append(consumed, guideline(d))
	}
	states := func() (string, contract.SteeringDriftResult) {
		d := contract.SteeringDrift(bg, s, view, consumed)
		var out []string
		for _, r := range d.Records {
			out = append(out, r.Document+"="+r.State)
		}
		return strings.Join(out, " "), d
	}
	got, drift := states()
	if got != "cad-layout-rules=same cad-review-checklist=same firmware-pin-map=same" || !drift.Selected || drift.Unknown || drift.NeedsRebind() {
		t.Fatalf("at 1.0.0: %s %+v", got, drift)
	}

	// 1.1.0 changes only the verify-only checklist.
	install(t, s, next(t, "1.1.0", docChecklist))
	upgrade(t, s, "1.1.0")
	got, drift = states()
	if got != "cad-layout-rules=same cad-review-checklist=verify-changed firmware-pin-map=same" || drift.Unknown || drift.NeedsRebind() {
		t.Fatalf("at 1.1.0: %s %+v", got, drift)
	}
	changed := drift.Changed()
	if len(changed) != 1 || changed[0].Path != ".forgia/steering/pcb-example/1.1.0/guides/cad/review-checklist.md" || changed[0].SHA256 == consumed[1].SHA256 {
		t.Fatalf("changed set: %+v", changed)
	}
	if ok, err := contract.VerifySteeringGuides(bg, s, changed); err != nil || !ok {
		t.Fatalf("the selected guide does not verify: %v %v", ok, err)
	}

	// 1.2.0 changes a guide that also applies to implementation.
	sp := next(t, "1.2.0", docPinMap)
	sp.docs[docChecklist] = next(t, "1.1.0", docChecklist).docs[docChecklist]
	install(t, s, sp)
	upgrade(t, s, "1.2.0")
	got, drift = states()
	if got != "cad-layout-rules=same cad-review-checklist=verify-changed firmware-pin-map=rebind" || !drift.NeedsRebind() {
		t.Fatalf("at 1.2.0: %s %+v", got, drift)
	}

	// A consumed historical guide that was edited: no claim.
	write(t, root, consumed[0].Path, []byte("edited\n"))
	if _, drift = states(); !drift.Unknown || len(drift.Records) != 0 {
		t.Fatalf("after an edit of a consumed guide: %+v", drift)
	}
}

// T12: Installed answers for the exact path of any installed version.
func TestViewInstalledHistorical(t *testing.T) {
	s, root := active(t)
	install(t, s, next(t, "1.1.0", docChecklist))
	upgrade(t, s, "1.1.0")
	view := View{}
	old := fxDir + "/guides/cad/review-checklist.md"
	doc, ok, err := view.Installed(bg, s, old)
	if err != nil || !ok {
		t.Fatalf("historical guide: %v %v", ok, err)
	}
	want := contract.SteeringDocument{Document: "cad-review-checklist", Package: "pcb-example", PackageDigest: fixtureDigest, Path: old,
		Phases: []string{"verify"}, Ref: "steering:pcb-example@1.0.0#cad-review-checklist", Scopes: []string{"cad"},
		SHA256: sum(read(t, root, old)), Size: int64(len(read(t, root, old))), Title: "CAD review checklist", Version: "1.0.0"}
	if got, _ := canonicalLine(doc); string(got) != string(mustLine(t, want)) {
		t.Fatalf("got %s\nwant %s", got, mustLine(t, want))
	}
	cur, ok, err := view.Installed(bg, s, strings.Replace(old, "1.0.0", "1.1.0", 1))
	if err != nil || !ok || cur.Version != "1.1.0" || cur.SHA256 == doc.SHA256 || cur.PackageDigest == doc.PackageDigest || cur.Document != doc.Document {
		t.Fatalf("current guide: %+v %v %v", cur, ok, err)
	}
	// A guide of a scope the pin does not select is still an installed document.
	if _, ok, err := view.Installed(bg, s, fxDir+"/guides/fabrication/panel-notes.md"); err != nil || !ok {
		t.Fatalf("unselected guide: %v %v", ok, err)
	}

	for _, p := range []string{
		fxDir + "/examples/sdd-excerpt.md", // an example
		fxDir + "/steering.json",           // the manifest
		fxDir + "/guides/cad/none.md",      // not listed
		fxDir + ".json",                    // the receipt
		fxDir,
		".forgia/steering/pcb-example/9.9.9/guides/cad/review-checklist.md", // not installed
		".forgia/steering/other/1.0.0/guides/cad/review-checklist.md",
		".forgia/steering/pcb-example/1.0.0/../1.0.0/guides/cad/review-checklist.md",
		".forgia/steering/pcb-example/1.0/guides/cad/review-checklist.md",
		".forgia/steering/PCB-example/1.0.0/guides/cad/review-checklist.md",
		".forgia/steering/pins.json",
		".forgia/guardrails/deny.toml",
		"/" + old, old + "/", "",
	} {
		if d, ok, err := view.Installed(bg, s, p); ok || err != nil || d.Path != "" {
			t.Errorf("%q: %+v %v %v", p, d, ok, err)
		}
	}

	// A version without a receipt is not installed, whatever files exist.
	es := fixture(t, "5.0.0").entries(t)
	for _, e := range es {
		write(t, root, ".forgia/steering/pcb-example/5.0.0/"+e.name, e.data)
	}
	if _, ok, err := view.Installed(bg, s, ".forgia/steering/pcb-example/5.0.0/guides/cad/review-checklist.md"); ok || err != nil {
		t.Fatalf("incomplete version: %v %v", ok, err)
	}
	// A receipt of another identity does not vouch for this path.
	write(t, root, ".forgia/steering/pcb-example/5.0.0.json", read(t, root, fxDir+".json"))
	_, ok, err = view.Installed(bg, s, ".forgia/steering/pcb-example/5.0.0/guides/cad/review-checklist.md")
	if ok {
		t.Fatal("a receipt of another version was accepted")
	}
	wantRule(t, err, "steering_modified")

	// An edited historical guide, and an edited historical manifest, are errors.
	orig := read(t, root, old)
	write(t, root, old, []byte("edited\n"))
	_, ok, err = view.Installed(bg, s, old)
	if ok {
		t.Fatal("an edited guide was described")
	}
	wantRule(t, err, "steering_modified")
	write(t, root, old, orig)
	write(t, root, fxDir+"/steering.json", bytes.Replace(read(t, root, fxDir+"/steering.json"), []byte("CAD review"), []byte("CAD REVIEW"), 1))
	_, ok, err = view.Installed(bg, s, old)
	if ok {
		t.Fatal("a guide of an edited manifest was described")
	}
	wantRule(t, err, "steering_modified")
}

func mustLine(t testing.TB, v any) []byte {
	t.Helper()
	b, err := canonicalLine(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
