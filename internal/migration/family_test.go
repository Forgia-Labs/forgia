package migration

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-002: families and forms (cases F-01 to F-20).

func fdRef(fd string) contract.Ref { return contract.Ref{Kind: vault.DocFD, FD: fd} }
func sddRef(fd, sdd string) contract.Ref {
	return contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: sdd}
}

func familyFiles(t *testing.T, p *Plan, id string) []string {
	t.Helper()
	r := recoveredItem(p, "fd-family", id)
	if r == nil {
		t.Fatalf("family %s is not recovered; manual list: %s", id, manualList(p))
	}
	var out []string
	for _, f := range r.Files {
		out = append(out, f.Path)
	}
	return out
}

func wantFamilyManual(t *testing.T, p *Plan, id string) {
	t.Helper()
	if r := recoveredItem(p, "fd-family", id); r != nil {
		t.Fatalf("family %s is recovered: %+v", id, r)
	}
}

func TestLegacyFamilyIsRecoveredAtTheSamePaths(t *testing.T) { // F-01
	root := newScaffold(t)
	write(t, root, ".forgia/fd/FD-001-tasks.md", testfixture.LegacyFD("FD-001", "in-progress"))
	write(t, root, ".forgia/sdd/FD-001/SDD-001-storage.md", testfixture.LegacySDD("FD-001", "SDD-001", "done", "Storage."))
	write(t, root, ".forgia/sdd/FD-001/SDD-002-cli.yaml", testfixture.LegacySDDYAML("FD-001", "SDD-002", "planned", ""))
	write(t, root, ".forgia/sdd/FD-001/SDD-003-docs.yml", testfixture.LegacySDDYAML("FD-001", "SDD-003", "in-progress", ""))
	write(t, root, ".forgia/sdd/FD-001/SDD-004-nofd.md", testfixture.LegacySDD("", "SDD-004", "planned", "No fd field: the parent is the folder."))
	write(t, root, ".forgia/fd/FD-002-alone.md", testfixture.LegacyFD("FD-002", "planned"))
	p := mustPlan(t, root)
	wantEnabled(t, p)
	want := []string{
		".forgia/fd/FD-001-tasks.md", ".forgia/sdd/FD-001/SDD-001-storage.md", ".forgia/sdd/FD-001/SDD-002-cli.yaml",
		".forgia/sdd/FD-001/SDD-003-docs.yml", ".forgia/sdd/FD-001/SDD-004-nofd.md",
	}
	if got := familyFiles(t, p, "FD-001"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("family files %v, want %v", got, want)
	}
	r := recoveredItem(p, "fd-family", "FD-001")
	if r.Layout != "legacy" || len(r.Notes) != 0 || r.ThreatModelBackup != "" {
		t.Fatalf("%+v", r)
	}
	// A legacy FD without SDDs is a family of one file.
	if got := familyFiles(t, p, "FD-002"); fmt.Sprint(got) != "[.forgia/fd/FD-002-alone.md]" {
		t.Fatalf("FD-002: %v", got)
	}
	if len(p.Manual) != 0 {
		t.Fatalf("manual: %s", manualList(p))
	}
}

func TestRootLevelLegacySDDsAreAlwaysManual(t *testing.T) { // F-02
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	write(t, root, ".forgia/sdd/SDD-007-loose.md", testfixture.LegacySDD("FD-001", "SDD-007", "done", "Loose."))
	write(t, root, ".forgia/sdd/SDD-008-loose.yaml", testfixture.LegacySDDYAML("FD-001", "SDD-008", "planned", ""))
	write(t, root, ".forgia/sdd/SDD-009-loose.yml", testfixture.LegacySDDYAML("FD-001", "SDD-009", "planned", ""))
	p := mustPlan(t, root)
	for _, path := range []string{".forgia/sdd/SDD-007-loose.md", ".forgia/sdd/SDD-008-loose.yaml", ".forgia/sdd/SDD-009-loose.yml"} {
		m := wantManual(t, p, path, ReasonLayoutWithoutReader)
		if m.Form != "legacy-sdd-root" || m.Kind != "sdd" {
			t.Fatalf("%+v", m)
		}
		// No target path: the only location named is the backup.
		raw, _ := json.Marshal(m)
		if strings.Contains(string(raw), "sdd/FD-001/") {
			t.Fatalf("a root-level SDD got a target path: %s", raw)
		}
		wantNotRecovered(t, p, path)
	}
	// The named family is recovered, without the root-level files.
	if got := familyFiles(t, p, "FD-001"); len(got) != 2 {
		t.Fatalf("family files %v", got)
	}
}

func TestRootLevelSDDWithTheIdentityOfANestedOne(t *testing.T) { // F-03
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	legacyFamily(t, root, "FD-002")
	write(t, root, ".forgia/sdd/SDD-001-copy.md", testfixture.LegacySDD("FD-001", "SDD-001", "done", "A second SDD-001 of FD-001."))
	p := mustPlan(t, root)
	wantManual(t, p, ".forgia/sdd/SDD-001-copy.md", ReasonLayoutWithoutReader)
	m := wantManual(t, p, ".forgia/sdd/FD-001/SDD-001-step.md", ReasonAmbiguousID)
	if !strings.Contains(m.Detail, ".forgia/sdd/SDD-001-copy.md") {
		t.Fatalf("the colliding file is not named: %s", m.Detail)
	}
	wantManual(t, p, ".forgia/fd/FD-001-feature.md", ReasonAmbiguousID)
	wantFamilyManual(t, p, "FD-001")
	// FD-002 has an SDD-001 too, but the root file names FD-001.
	if got := familyFiles(t, p, "FD-002"); len(got) != 2 {
		t.Fatalf("FD-002: %v", got)
	}
}

// independentFamily is the fixture of the independent preliminary review of
// SDD-002: the paired family FD-007 with SDD-001 and its open attempt a-1.
func independentFamily(t *testing.T) (root string, dir string) {
	t.Helper()
	root = newScaffold(t)
	fx := testfixture.NewPaired(t, root)
	fx.Family("FD-007", nil, nil, nil)
	fx.Open("FD-007", "SDD-001", "a-1", "")
	return root, ".forgia/fd/FD-007"
}

// The cases of TestIndependentPairedFamilyClassification of the independent
// preliminary review (independent_family_test.go), ported to the fixtures of
// this package, each with its opposite control.
func TestIndependentReviewPairedFamilyCases(t *testing.T) { // F-03, F-08, F-12
	attempt := ".forgia/fd/FD-007/sdd/SDD-001/attempts/a-1"
	t.Run("baseline", func(t *testing.T) {
		root, dir := independentFamily(t)
		p := mustPlan(t, root)
		wantEnabled(t, p)
		got := familyFiles(t, p, "FD-007")
		for _, want := range []string{dir + "/FD-007.json", dir + "/sdd/SDD-001/SDD-001.json", attempt + "/attempt.json", attempt + "/bundle.json"} {
			if !contains(got, want) {
				t.Errorf("the recovered family lacks %s", want)
			}
		}
		if r := recoveredItem(p, "fd-family", "FD-007"); r.Layout != "paired" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("root-level legacy SDD with the same FD and SDD id", func(t *testing.T) {
		root, dir := independentFamily(t)
		write(t, root, ".forgia/sdd/SDD-001-old.md", testfixture.LegacySDD("FD-007", "SDD-001", "draft", "Synthetic ID collision."))
		p := mustPlan(t, root)
		if recoveredItem(p, "fd-family", "FD-007") != nil {
			t.Fatal("the paired family is recovered despite the root-level SDD with its identity")
		}
		m := wantManual(t, p, dir+"/sdd/SDD-001", ReasonAmbiguousID)
		if m.ID != "FD-007/SDD-001" || m.Form != formPairedSDD || !strings.Contains(m.Detail, ".forgia/sdd/SDD-001-old.md") {
			t.Fatalf("the colliding file is not named: %+v", m)
		}
		// The whole family is manual with the same reason, and the root file
		// keeps its own.
		fd := wantManual(t, p, dir, ReasonAmbiguousID)
		if fd.ID != "FD-007" || !strings.Contains(fd.Detail, dir+"/sdd/SDD-001") {
			t.Fatalf("%+v", fd)
		}
		wantManual(t, p, ".forgia/sdd/SDD-001-old.md", ReasonLayoutWithoutReader)
		wantFamilyManual(t, p, "FD-007")
		wantNotRecovered(t, p, dir+"/FD-007.json", attempt+"/attempt.json", ".forgia/sdd/SDD-001-old.md")
	})
	t.Run("root-level legacy SDD in YAML with the same FD and SDD id", func(t *testing.T) {
		root, dir := independentFamily(t)
		write(t, root, ".forgia/sdd/SDD-001-old.yaml", testfixture.LegacySDDYAML("FD-007", "SDD-001", "draft", ""))
		p := mustPlan(t, root)
		wantManual(t, p, dir+"/sdd/SDD-001", ReasonAmbiguousID)
		wantManual(t, p, ".forgia/sdd/SDD-001-old.yaml", ReasonLayoutWithoutReader)
		wantFamilyManual(t, p, "FD-007")
	})
	t.Run("root-level legacy SDD with the same FD and another id", func(t *testing.T) {
		root, dir := independentFamily(t)
		base := mustPlan(t, root)
		write(t, root, ".forgia/sdd/SDD-009-old.md", testfixture.LegacySDD("FD-007", "SDD-009", "draft", "Another SDD of the same FD."))
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/sdd/SDD-009-old.md", ReasonLayoutWithoutReader)
		if got, want := familyFiles(t, p, "FD-007"), familyFiles(t, base, "FD-007"); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("the family changed: %v, want %v", got, want)
		}
		if manualAt(p, dir) != nil || manualAt(p, dir+"/sdd/SDD-001") != nil {
			t.Fatalf("the family is manual: %s", manualList(p))
		}
	})
	t.Run("root-level legacy SDD with the same id and another FD", func(t *testing.T) {
		root, _ := independentFamily(t)
		write(t, root, ".forgia/sdd/SDD-001-old.md", testfixture.LegacySDD("FD-008", "SDD-001", "draft", "SDD-001 of another FD."))
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/sdd/SDD-001-old.md", ReasonLayoutWithoutReader)
		familyFiles(t, p, "FD-007")
	})
	t.Run("plain JSON evidence in the attempt directory", func(t *testing.T) {
		root, _ := independentFamily(t)
		base := mustPlan(t, root)
		extra := attempt + "/evidence/readings.json"
		write(t, root, extra, "[12, 14, 16]")
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, p)
		wantEnabled(t, p)
		// The records are valid, so the family is recovered; the extra file is
		// a file of the paired folder: copied with the family, with its digest,
		// and part of the source head.
		got := familyFiles(t, p, "FD-007")
		if !contains(got, extra) || len(got) != len(familyFiles(t, base, "FD-007"))+1 {
			t.Fatalf("the family does not list the extra file: %v", got)
		}
		for _, f := range recoveredItem(p, "fd-family", "FD-007").Files {
			if f.Path == extra && f.SHA256 != digestOf(t, root, extra) {
				t.Fatalf("digest of %s: %s", extra, f.SHA256)
			}
		}
		if p.SourceHead == base.SourceHead || p.PlanDigest == base.PlanDigest {
			t.Fatal("the extra file is not in the source head")
		}
		// It was hashed for the head and never read as a record.
		for _, e := range seen.events {
			if e == "read "+extra {
				t.Fatalf("the plan parsed an ordinary JSON file of the attempt: %s", e)
			}
		}
		// The plan agrees with the existing verification, which is the only
		// verdict on the records.
		store, err := vault.OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		inv, err := records.InventoryOf(context.Background(), store, testfixture.MigrationKit(t, store), "FD-007", "SDD-001")
		if err != nil || !inv.Verified {
			t.Fatalf("records: %+v %v", inv, err)
		}
	})
	t.Run("other JSON files of the attempt are never read as records", func(t *testing.T) {
		root, _ := independentFamily(t)
		// None of these is a protocol document. One looks like a record with a
		// pin on a Dev Guide path, which the new vault does not hold; one is
		// not JSON at all.
		pinLike := `{"guidelines":[{"path":".forgia/dev-guide/lang/go.md","sha256":"` + strings.Repeat("0", 64) + `"}],` +
			`"payload":{"artifacts":[{"path":".forgia/ops/evidence.md","sha256":"` + strings.Repeat("0", 64) + `"}]}}`
		extras := map[string]string{
			attempt + "/evidence/pins.json":    pinLike,
			attempt + "/output.json":           pinLike,
			attempt + "/notes.json":            "not json at all",
			attempt + "/review-1.json":         pinLike, // not review-NN.json
			attempt + "/evidence/attempt.json": pinLike, // a protocol name at another depth
		}
		for rel, content := range extras {
			write(t, root, rel, content)
		}
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, p)
		got := familyFiles(t, p, "FD-007")
		for rel := range extras {
			if !contains(got, rel) {
				t.Errorf("the family does not list %s", rel)
			}
			if got := seen.content(rel); len(got) != 1 || got[0] != "hash "+rel {
				t.Errorf("%s: %v, want one hash and no read", rel, got)
			}
		}
		// The protocol documents are still read for their pins.
		for _, rel := range []string{attempt + "/attempt.json", attempt + "/bundle.json", attempt + "/contract/SDD-001.json", attempt + "/contract/FD-007.json"} {
			if !contains(seen.content(rel), "read "+rel) {
				t.Errorf("the protocol document %s was not read", rel)
			}
		}
	})
}

// From the independent review (independent_protocol_test.go,
// TestIndependentNonProtocolContractJSON, protocol-review.log): a file
// contract/readings.json with fields that look like stored pins made the
// family manual with pins_to_rebuild, although the native inventory does not
// take it for a record. The case is ported to the fixtures of this package
// and extended to the other names of designer decision D-3. For every file
// the native verdict is asserted as it is, and the plan follows it: the
// family is recovered when the records verify and records_unverified when
// they do not; the file is never parsed, and it stays a file of the paired
// folder, in the recover list and in the head.
func TestIndependentReviewNonProtocolFilesOfAnAttempt(t *testing.T) { // F-08, F-12, D-3
	const sddDir = ".forgia/fd/FD-007/sdd/SDD-001"
	attempt := sddDir + "/attempts/a-1"
	zero := strings.Repeat("0", 64)
	// Read as a record, each of these fields would make the family manual: a
	// consumed guideline on the Dev Guide and an artifact under ops/.
	pinLike := `{"guidelines":[{"path":".forgia/dev-guide/lang/go.md","sha256":"` + zero + `"}],` +
		`"contract":{"guidelines":[{"path":".forgia/dev-guide/lang/go.md","sha256":"` + zero + `"}]},` +
		`"payload":{"artifacts":[{"path":".forgia/ops/ordinary-data","sha256":"` + zero + `"}]}}`
	type nonRecord struct {
		// files are written with the pin-like content; the first one is the
		// file under test.
		files []string
		// issueAt is the path that the native finding names, and severity its
		// severity.
		issueAt, severity string
	}
	cases := map[string]nonRecord{
		"contract/readings.json, the reproduction of the review": {
			files: []string{attempt + "/contract/readings.json"}, issueAt: attempt + "/contract/readings.json", severity: contract.SeverityWarning},
		"the contract copy name of another FD": {
			files: []string{attempt + "/contract/FD-008.json"}, issueAt: attempt + "/contract/FD-008.json", severity: contract.SeverityWarning},
		"the contract copy name of another SDD": {
			files: []string{attempt + "/contract/SDD-002.json"}, issueAt: attempt + "/contract/SDD-002.json", severity: contract.SeverityWarning},
		"evidence/readings.json": {
			files: []string{attempt + "/evidence/readings.json"}, issueAt: attempt + "/evidence", severity: contract.SeverityWarning},
		"review-00.json": {
			files: []string{attempt + "/review-00.json"}, issueAt: attempt + "/review-00.json", severity: contract.SeverityWarning},
		"steering-recheck-000000.json": {
			files: []string{attempt + "/steering-recheck-000000.json"}, issueAt: attempt + "/steering-recheck-000000.json", severity: contract.SeverityWarning},
		"a folder with an invalid attempt identifier": {
			files: []string{
				sddDir + "/attempts/Not_An_Attempt/attempt.json", sddDir + "/attempts/Not_An_Attempt/bundle.json",
				sddDir + "/attempts/Not_An_Attempt/contract/SDD-001.json", sddDir + "/attempts/Not_An_Attempt/contract/FD-007.json",
				sddDir + "/attempts/Not_An_Attempt/executor-report.json", sddDir + "/attempts/Not_An_Attempt/review-01.json",
			},
			issueAt: sddDir + "/attempts/Not_An_Attempt", severity: contract.SeverityWarning},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root, dir := independentFamily(t)
			base := mustPlan(t, root)
			if recoveredItem(base, "fd-family", "FD-007") == nil {
				t.Fatal("the baseline paired family must be recovered")
			}
			for _, rel := range tc.files {
				write(t, root, rel, pinLike)
			}

			// The native verdict, as it is.
			store, err := vault.OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			kit := testfixture.MigrationKit(t, store)
			inv, err := records.InventoryOf(context.Background(), store, kit, "FD-007", "SDD-001")
			if err != nil {
				t.Fatal(err)
			}
			issues, err := records.Verify(context.Background(), store, kit, "FD-007", "SDD-001")
			if err != nil {
				t.Fatal(err)
			}
			var found []contract.Issue
			for _, i := range issues {
				if i.Path == tc.issueAt {
					found = append(found, i)
				}
			}
			if len(found) != 1 || found[0].Rule != records.RuleUnexpectedEntry || found[0].Severity != tc.severity {
				t.Fatalf("native findings at %s: %+v; all findings: %+v", tc.issueAt, found, issues)
			}
			if contract.HasErrors(issues) || !inv.Verified {
				t.Fatalf("the native inventory does not verify: verified %v, findings %+v", inv.Verified, issues)
			}
			// The inventory names one attempt and none of the files as a record.
			if len(inv.Attempts) != 1 || inv.Attempts[0].ID != "a-1" || len(inv.Incomplete) != 0 {
				t.Fatalf("attempts of the inventory: %+v, incomplete %v", inv.Attempts, inv.Incomplete)
			}
			for _, rec := range inv.Attempts[0].Files {
				if contains(tc.files, rec.Path) {
					t.Fatalf("the inventory lists %s as a record", rec.Path)
				}
			}

			// The plan follows the native verdict: the records verify, so the
			// family is recovered, with the files in it.
			var seen reads
			p, err := buildWith(t, root, Options{trace: seen.record})
			if err != nil {
				t.Fatal(err)
			}
			checkPlan(t, root, p)
			wantEnabled(t, p)
			if manualAt(p, dir) != nil || manualAt(p, sddDir) != nil {
				t.Fatalf("a file that is not a record made the family manual: %s", manualList(p))
			}
			got := familyFiles(t, p, "FD-007")
			if len(got) != len(familyFiles(t, base, "FD-007"))+len(tc.files) {
				t.Fatalf("the family lists %d files, the baseline %d", len(got), len(familyFiles(t, base, "FD-007")))
			}
			for _, rel := range tc.files {
				if !contains(got, rel) {
					t.Errorf("the family does not list %s", rel)
				}
				// Hashed once for the head, never read as a record.
				if ops := seen.content(rel); len(ops) != 1 || ops[0] != "hash "+rel {
					t.Errorf("%s: %v, want one hash and no read", rel, ops)
				}
			}
			if p.SourceHead == base.SourceHead || p.PlanDigest == base.PlanDigest {
				t.Fatal("the files are not in the source head")
			}
			if len(recoveredKinds(p, "family-support")) != 0 {
				t.Fatalf("a path of a file that is not a record was pulled in: %v", recoveredKinds(p, "family-support"))
			}
			// The true protocol documents are still read for their pins.
			for _, rel := range []string{attempt + "/attempt.json", attempt + "/bundle.json", attempt + "/contract/SDD-001.json", attempt + "/contract/FD-007.json"} {
				if !contains(seen.content(rel), "read "+rel) {
					t.Errorf("the protocol document %s was not read", rel)
				}
			}
		})
	}

	// The control: the same fields in a true record are read. The consumed
	// bundle of the attempt pins a Dev Guide path here, and the family is
	// manual with pins_to_rebuild.
	t.Run("the same pin in a consumed copy is read", func(t *testing.T) {
		root := newScaffold(t)
		fx := testfixture.NewPaired(t, root)
		fx.Family("FD-007", nil, pinning(".forgia/dev-guide/lang/go.md"), nil)
		fx.Open("FD-007", "SDD-001", "a-1", "")
		p := mustPlan(t, root)
		m := wantManual(t, p, sddDir, ReasonPinsToRebuild)
		for _, want := range []string{
			"attempt a-1 bundle.json guideline .forgia/dev-guide/lang/go.md",
			"attempt a-1 contract/SDD-001.json guideline .forgia/dev-guide/lang/go.md",
		} {
			if !strings.Contains(m.Detail, want) {
				t.Fatalf("the consumed guideline is not named (%s): %s", want, m.Detail)
			}
		}
		wantFamilyManual(t, p, "FD-007")
	})

	// An attempt directory without attempt.json is an incomplete attempt of
	// the native inventory. It holds no record; its bundle.json and its two
	// contract copies are still the consumed copies of an attempt, so they are
	// read, and nothing else in it is.
	t.Run("an incomplete attempt directory", func(t *testing.T) {
		root, dir := independentFamily(t)
		base := mustPlan(t, root)
		left := sddDir + "/attempts/a-0"
		for _, name := range []string{"bundle.json", "contract/SDD-001.json", "contract/FD-007.json"} {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(attempt+"/"+name)))
			if err != nil {
				t.Fatal(err)
			}
			write(t, root, left+"/"+name, string(data))
		}
		write(t, root, left+"/contract/readings.json", pinLike)
		write(t, root, left+"/review-01.json", pinLike) // no record without attempt.json
		store, err := vault.OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		inv, err := records.InventoryOf(context.Background(), store, testfixture.MigrationKit(t, store), "FD-007", "SDD-001")
		if err != nil || !inv.Verified || len(inv.Attempts) != 1 || fmt.Sprint(inv.Incomplete) != "[a-0]" {
			t.Fatalf("native inventory: %+v %v", inv, err)
		}
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, p)
		wantEnabled(t, p)
		if got := familyFiles(t, p, "FD-007"); len(got) != len(familyFiles(t, base, "FD-007"))+5 {
			t.Fatalf("family files: %v", got)
		}
		for name, read := range map[string]bool{"bundle.json": true, "contract/SDD-001.json": true, "contract/FD-007.json": true,
			"contract/readings.json": false, "review-01.json": false} {
			if got := contains(seen.content(left+"/"+name), "read "+left+"/"+name); got != read {
				t.Errorf("%s read: %v, want %v", name, got, read)
			}
		}
		// A consumed copy of the incomplete attempt that pins a path which the
		// new vault does not hold makes the family manual, as in an attempt.
		write(t, root, left+"/bundle.json", pinLike)
		p = mustPlan(t, root)
		m := wantManual(t, p, sddDir, ReasonPinsToRebuild)
		if !strings.Contains(m.Detail, "attempt a-0 bundle.json guideline .forgia/dev-guide/lang/go.md") {
			t.Fatalf("detail: %s", m.Detail)
		}
		wantManual(t, p, dir, ReasonPinsToRebuild)
	})

	// When the native verdict is false the family is records_unverified, with
	// or without such a file: the plan adds no check of its own and removes
	// none.
	t.Run("records that do not verify stay unverified beside such a file", func(t *testing.T) {
		root, dir := independentFamily(t)
		write(t, root, attempt+"/contract/readings.json", pinLike)
		// A review record with a valid name and a content that is not a record.
		write(t, root, attempt+"/review-01.json", pinLike)
		store, err := vault.OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		inv, err := records.InventoryOf(context.Background(), store, testfixture.MigrationKit(t, store), "FD-007", "SDD-001")
		if err != nil || inv.Verified {
			t.Fatalf("the native inventory verifies an invalid review record: %+v %v", inv, err)
		}
		p := mustPlan(t, root)
		m := wantManual(t, p, sddDir, ReasonRecordsUnverified)
		if !strings.Contains(m.Detail, "do not verify") {
			t.Fatalf("detail: %s", m.Detail)
		}
		wantManual(t, p, dir, ReasonRecordsUnverified)
		wantFamilyManual(t, p, "FD-007")
	})
}

// protocolDocuments takes the attempts and the record files from the native
// inventory and adds exactly three names to each attempt.
func TestProtocolDocumentsFollowTheNativeInventory(t *testing.T) { // F-08, F-12, D-3
	const sddDir = ".forgia/fd/FD-007/sdd/SDD-001"
	file := func(rel string) records.FileDigest { return records.FileDigest{Path: sddDir + "/attempts/" + rel} }
	inv := records.Inventory{
		Attempts: []records.AttemptInfo{
			{ID: "b-2", Files: []records.FileDigest{file("b-2/attempt.json")}},
			{ID: "a-1", Files: []records.FileDigest{
				file("a-1/attempt.json"), file("a-1/executor-report.json"), file("a-1/" + records.ReviewFile(1)),
				file("a-1/decision.json"), file("a-1/" + records.RecheckFile(1)),
			}},
		},
		Incomplete: []string{"a-0"},
	}
	got := protocolDocuments(inv, sddDir, "FD-007", "SDD-001")
	var lines []string
	for _, a := range got {
		if a.dir != sddDir+"/attempts/"+a.id {
			t.Fatalf("attempt %s: directory %s", a.id, a.dir)
		}
		for _, p := range a.paths {
			lines = append(lines, a.id+": "+strings.TrimPrefix(p, a.dir+"/"))
		}
	}
	want := []string{
		// An attempt directory without attempt.json: the consumed copies only.
		"a-0: bundle.json", "a-0: contract/FD-007.json", "a-0: contract/SDD-001.json",
		"a-1: attempt.json", "a-1: bundle.json", "a-1: contract/FD-007.json", "a-1: contract/SDD-001.json",
		"a-1: decision.json", "a-1: executor-report.json", "a-1: review-01.json", "a-1: steering-recheck-000001.json",
		"b-2: attempt.json", "b-2: bundle.json", "b-2: contract/FD-007.json", "b-2: contract/SDD-001.json",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("protocol documents:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	// Without an inventory (the records could not be read) nothing is parsed.
	if got := protocolDocuments(records.Inventory{}, sddDir, "FD-007", "SDD-001"); len(got) != 0 {
		t.Fatalf("documents without an inventory: %+v", got)
	}
}

func TestRootLevelSDDThatDoesNotParse(t *testing.T) { // F-04
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	write(t, root, ".forgia/sdd/SDD-001-plain.md", "# SDD-001 for FD-001\n\nNo front matter at all.\n")
	write(t, root, ".forgia/sdd/SDD-001-corrupt.md", "---\nid: \"SDD-001\"\nfd: [FD-001\n---\nBody.\n")
	write(t, root, ".forgia/sdd/SDD-001-binary.yaml", "meta:\n  id: \"SDD-001\"\n  fd: \"FD-001\"\n  title: \"\xff\xfe\"\n")
	p := mustPlan(t, root)
	for _, path := range []string{".forgia/sdd/SDD-001-plain.md", ".forgia/sdd/SDD-001-corrupt.md", ".forgia/sdd/SDD-001-binary.yaml"} {
		wantManual(t, p, path, ReasonLayoutWithoutReader)
	}
	// No parent is taken from a file name or a title: no family is affected.
	if got := familyFiles(t, p, "FD-001"); len(got) != 2 {
		t.Fatalf("FD-001: %v", got)
	}
	if len(p.Manual) != 3 {
		t.Fatalf("manual: %s", manualList(p))
	}
}

func TestNestedSDDThatNamesAnotherFD(t *testing.T) { // F-05
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	legacyFamily(t, root, "FD-002")
	write(t, root, ".forgia/sdd/FD-001/SDD-002-foreign.md", testfixture.LegacySDD("FD-002", "SDD-002", "done", "Names FD-002."))
	p := mustPlan(t, root)
	m := wantManual(t, p, ".forgia/sdd/FD-001/SDD-002-foreign.md", ReasonParentMismatch)
	if m.ID != "FD-001/SDD-002" {
		t.Fatalf("%+v", m)
	}
	// Its family is manual, every member with a reason; it is attached to no
	// other FD.
	wantManual(t, p, ".forgia/fd/FD-001-feature.md", ReasonParentMismatch)
	wantManual(t, p, ".forgia/sdd/FD-001/SDD-001-step.md", ReasonParentMismatch)
	wantFamilyManual(t, p, "FD-001")
	if got := familyFiles(t, p, "FD-002"); len(got) != 2 || contains(got, ".forgia/sdd/FD-001/SDD-002-foreign.md") {
		t.Fatalf("FD-002: %v", got)
	}
}

func TestSameIdentityTwice(t *testing.T) { // F-06
	t.Run("in two legacy files", func(t *testing.T) {
		root := newScaffold(t)
		legacyFamily(t, root, "FD-006")
		write(t, root, ".forgia/fd/FD-006-second.md", testfixture.LegacyFD("FD-006", "planned"))
		legacyFamily(t, root, "FD-007")
		p := mustPlan(t, root)
		for _, path := range []string{".forgia/fd/FD-006-feature.md", ".forgia/fd/FD-006-second.md", ".forgia/sdd/FD-006/SDD-001-step.md"} {
			wantManual(t, p, path, ReasonAmbiguousID)
		}
		wantFamilyManual(t, p, "FD-006")
		familyFiles(t, p, "FD-007")
	})
	t.Run("in the legacy and the paired layout", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-006", nil, nil, nil)
		// The legacy document is written beside the pair by hand: the write
		// path refuses to create one.
		write(t, root, ".forgia/fd/FD-006-old.md", testfixture.LegacyFD("FD-006", "closed"))
		write(t, root, ".forgia/sdd/FD-006/SDD-001-old.md", testfixture.LegacySDD("FD-006", "SDD-001", "done", "Old."))
		p := mustPlan(t, root)
		for _, path := range []string{".forgia/fd/FD-006", ".forgia/fd/FD-006/sdd/SDD-001", ".forgia/fd/FD-006-old.md", ".forgia/sdd/FD-006/SDD-001-old.md"} {
			wantManual(t, p, path, ReasonAmbiguousID)
		}
		wantFamilyManual(t, p, "FD-006")
		wantNotRecovered(t, p, ".forgia/fd/FD-006/FD-006.json", ".forgia/fd/FD-006-old.md")
	})
	t.Run("legacy SDDs under a paired FD", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-006", nil, nil, nil)
		write(t, root, ".forgia/sdd/FD-006/SDD-002-old.md", testfixture.LegacySDD("FD-006", "SDD-002", "done", "Old."))
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/fd/FD-006", ReasonAmbiguousID)
		wantManual(t, p, ".forgia/sdd/FD-006/SDD-002-old.md", ReasonAmbiguousID)
	})
	t.Run("a legacy file whose stem occupies a paired identifier", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-006", nil, nil, nil)
		write(t, root, ".forgia/fd/FD-006-renamed.md", testfixture.LegacyFD("FD-009", "closed"))
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/fd/FD-006", ReasonAmbiguousID)
		wantManual(t, p, ".forgia/fd/FD-006-renamed.md", ReasonAmbiguousID)
	})
	t.Run("two SDDs of one FD with the same id", func(t *testing.T) {
		root := newScaffold(t)
		legacyFamily(t, root, "FD-006")
		write(t, root, ".forgia/sdd/FD-006/SDD-001-again.yaml", testfixture.LegacySDDYAML("FD-006", "SDD-001", "planned", ""))
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/sdd/FD-006/SDD-001-step.md", ReasonAmbiguousID)
		wantManual(t, p, ".forgia/sdd/FD-006/SDD-001-again.yaml", ReasonAmbiguousID)
		wantManual(t, p, ".forgia/fd/FD-006-feature.md", ReasonAmbiguousID)
	})
}

func TestThreatModelIsBackupOnly(t *testing.T) { // F-07
	root := newScaffold(t)
	legacyFamily(t, root, "FD-006")
	write(t, root, ".forgia/fd/FD-006-threat-model.md", "# Threat model of FD-006\n")
	write(t, root, ".forgia/fd/FD-077-threat-model.md", "# Threat model beside no FD\n")
	testfixture.NewPaired(t, root).Family("FD-008", nil, nil, nil)
	write(t, root, ".forgia/fd/FD-008-threat-model.md", "# Threat model of a paired FD\n")
	p := mustPlan(t, root)
	wantEnabled(t, p)
	for _, id := range []string{"FD-006", "FD-077", "FD-008"} {
		path := ".forgia/fd/" + id + "-threat-model.md"
		m := wantManual(t, p, path, ReasonThreatModel)
		if m.ID != id || m.Kind != "threat-model" || m.BackupPath != "forgia/fd/"+id+"-threat-model.md" {
			t.Fatalf("%+v", m)
		}
		wantNotRecovered(t, p, path)
	}
	// The family is unaffected, and the plan names the backup path of the
	// threat model under each recovered FD.
	for _, id := range []string{"FD-006", "FD-008"} {
		r := recoveredItem(p, "fd-family", id)
		if r == nil || r.ThreatModelBackup != "forgia/fd/"+id+"-threat-model.md" {
			t.Fatalf("%s: %+v; manual: %s", id, r, manualList(p))
		}
	}
	if got := familyFiles(t, p, "FD-006"); len(got) != 2 {
		t.Fatalf("FD-006: %v", got)
	}
	if recoveredItem(p, "fd-family", "FD-077") != nil {
		t.Fatal("a threat model created a family")
	}
}

func TestPairedFamilyIsRecoveredWithItsRecords(t *testing.T) { // F-08
	root := newScaffold(t)
	// It pins only the constitution; its review record is a project file
	// outside .forgia, on which the migration puts no condition.
	write(t, root, "reviews/gate1.md", "# Gate 1\n\nApproved.\n")
	fx := testfixture.NewPaired(t, root)
	fx.Family("FD-008", nil, nil, &contract.ReviewerRef{Path: "reviews/gate1.md", SHA256: strings.Repeat("0", 64)})
	fx.Deliver("FD-008", "SDD-001", "a-1", nil)
	p := mustPlan(t, root)
	wantEnabled(t, p)
	got := familyFiles(t, p, "FD-008")
	dir := ".forgia/fd/FD-008/"
	for _, want := range []string{
		dir + "FD-008.json", dir + "FD-008.md", dir + "lifecycle.json",
		dir + "sdd/SDD-001/SDD-001.json", dir + "sdd/SDD-001/SDD-001.md", dir + "sdd/SDD-001/lifecycle.json",
		dir + "sdd/SDD-001/WORKLOG.md", dir + "sdd/SDD-001/finalization.json",
		dir + "sdd/SDD-001/attempts/a-1/attempt.json", dir + "sdd/SDD-001/attempts/a-1/bundle.json",
		dir + "sdd/SDD-001/attempts/a-1/contract/FD-008.json", dir + "sdd/SDD-001/attempts/a-1/contract/FD-008.md",
		dir + "sdd/SDD-001/attempts/a-1/contract/SDD-001.json", dir + "sdd/SDD-001/attempts/a-1/contract/SDD-001.md",
		dir + "sdd/SDD-001/attempts/a-1/executor-report.json", dir + "sdd/SDD-001/attempts/a-1/review-01.json",
		dir + "sdd/SDD-001/attempts/a-1/decision.json",
	} {
		if !contains(got, want) {
			t.Errorf("the recovered family lacks %s", want)
		}
	}
	// Every file of the folder is a member, byte-identical at the same path.
	var onDisk []string
	_ = filepath.WalkDir(filepath.Join(root, ".forgia", "fd", "FD-008"), func(full string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, full)
			onDisk = append(onDisk, filepath.ToSlash(rel))
		}
		return nil
	})
	if len(onDisk) != len(got) {
		t.Fatalf("the folder holds %d files, the family lists %d", len(onDisk), len(got))
	}
	r := recoveredItem(p, "fd-family", "FD-008")
	if r.Layout != "paired" {
		t.Fatalf("%+v", r)
	}
	if len(recoveredKinds(p, "family-support")) != 0 {
		t.Fatalf("a file outside .forgia was pulled in: %v", recoveredKinds(p, "family-support"))
	}
	// The plan agrees with the existing validation and verification.
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	kit := testfixture.MigrationKit(t, store)
	rep, err := contract.ValidateSDD(context.Background(), store, kit.Env, "FD-008", "SDD-001")
	if err != nil || !rep.Valid || rep.Stale {
		t.Fatalf("contract validation: %+v %v", rep, err)
	}
	inv, err := records.InventoryOf(context.Background(), store, kit, "FD-008", "SDD-001")
	if err != nil || !inv.Verified || !inv.Finalized || len(inv.Attempts) != 1 {
		t.Fatalf("records: %+v %v", inv, err)
	}
}

func TestGuidelineThatTheNewVaultDoesNotHold(t *testing.T) { // F-09
	t.Run("on the Dev Guide", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-009", pinning(".forgia/dev-guide/review-process.md"), nil, nil)
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-009", ReasonPinsToRebuild)
		if !strings.Contains(m.Detail, "guideline .forgia/dev-guide/review-process.md") {
			t.Fatalf("the pin is not named: %s", m.Detail)
		}
		wantFamilyManual(t, p, "FD-009")
	})
	t.Run("on the Dev Guide, in an SDD", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-009", nil, pinning(".forgia/dev-guide/lang/go.md"), nil)
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-009/sdd/SDD-001", ReasonPinsToRebuild)
		if !strings.Contains(m.Detail, "guideline .forgia/dev-guide/lang/go.md") {
			t.Fatalf("the pin is not named: %s", m.Detail)
		}
		wantManual(t, p, ".forgia/fd/FD-009", ReasonPinsToRebuild)
	})
	t.Run("on a customised guide elsewhere in .forgia", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/guides/team.md", "# Team guide\n")
		testfixture.NewPaired(t, root).Family("FD-009", pinning(".forgia/guides/team.md"), nil, nil)
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-009", ReasonPinsToRebuild)
		if !strings.Contains(m.Detail, "guideline .forgia/guides/team.md") {
			t.Fatalf("the pin is not named: %s", m.Detail)
		}
		// A guideline never pulls a file in.
		wantNotRecovered(t, p, ".forgia/guides/team.md")
		if c := category(p, CategoryUnrecognised); c == nil || !contains(c.Paths, ".forgia/guides/team.md") {
			t.Fatalf("the guide is not counted as not imported: %+v", c)
		}
	})
	t.Run("on an installed steering path", func(t *testing.T) {
		root := newScaffold(t)
		guide := ".forgia/steering/alpha/1.0.0/guides/build.md"
		write(t, root, guide, "# Build\n")
		fx := testfixture.NewPaired(t, root)
		fx.CreateFD("FD-009", pinning(guide))
		// Terminal, so that the contract is exempt from staleness and still
		// validates once the package directory is gone.
		fx.SetStatus(fdRef("FD-009"), contract.StatusAbandoned)
		remove(t, root, ".forgia/steering") // an unmanaged vault holds no steering directory
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-009", ReasonPinsToRebuild)
		if !strings.Contains(m.Detail, "guideline "+guide) {
			t.Fatalf("the pin is not named: %s", m.Detail)
		}
	})
}

func TestInputReferences(t *testing.T) { // F-10
	// The constitution input holds: it is a carried base file with the pinned
	// digest.
	root := newScaffold(t)
	writeArchitecture(t, root)
	write(t, root, ".forgia/ops/runbook.md", "# Runbook\n")
	fx := testfixture.NewPaired(t, root)
	fx.Family("FD-010", nil, nil, nil)
	p := mustPlan(t, root)
	familyFiles(t, p, "FD-010")

	// A guideline is the same rule on the other reference kind: recovered
	// architecture file with the pinned digest; a file under ops/.
	fx.Family("FD-011", pinning(".forgia/architecture/containers.yaml"), nil, nil)
	fx.Family("FD-012", pinning(".forgia/ops/runbook.md"), nil, nil)
	p = mustPlan(t, root)
	familyFiles(t, p, "FD-011")
	m := wantManual(t, p, ".forgia/fd/FD-012", ReasonPinsToRebuild)
	if !strings.Contains(m.Detail, "guideline .forgia/ops/runbook.md") {
		t.Fatalf("the pin is not named: %s", m.Detail)
	}

	// The rule itself, for an input of the form file:.forgia/…
	b := ruleBuilder(t, root)
	containers := vault.Revision([]byte(authored["architecture/containers.yaml"]))
	check := func(pin contract.Pin) []fault {
		f := &family{id: "FD-099", layout: layoutPaired, dir: ".forgia/fd/FD-099", contexts: map[string]bool{}}
		m := &member{id: "FD-099", kind: "fd", form: formPairedFD, path: f.dir}
		b.pins(f, m, "contract", nil, []contract.Pin{pin})
		return m.faults
	}
	if faults := check(contract.Pin{Ref: "file:.forgia/architecture/containers.yaml", SHA256: containers}); len(faults) != 0 {
		t.Fatalf("an input on a recovered architecture file with the pinned digest must hold: %+v", faults)
	}
	for name, pin := range map[string]contract.Pin{
		"another digest":    {Ref: "file:.forgia/architecture/containers.yaml", SHA256: strings.Repeat("0", 64)},
		"a file under ops/": {Ref: "file:.forgia/ops/runbook.md", SHA256: vault.Revision([]byte("# Runbook\n"))},
		"a missing file":    {Ref: "file:.forgia/nowhere.md", SHA256: strings.Repeat("0", 64)},
	} {
		faults := check(pin)
		if len(faults) != 1 || faults[0].reason != ReasonPinsToRebuild || !strings.Contains(faults[0].detail, "input "+pin.Ref) {
			t.Fatalf("%s: %+v", name, faults)
		}
	}
	// Outside .forgia/, and a reference that is not a file: no condition.
	for _, pin := range []contract.Pin{{Ref: "file:docs/guide.md", SHA256: strings.Repeat("0", 64)}, {Ref: "fd:/permissions/forbidden", SHA256: strings.Repeat("0", 64)}} {
		if faults := check(pin); len(faults) != 0 {
			t.Fatalf("%s: %+v", pin.Ref, faults)
		}
	}

	// A stored contract with such an input: the published schema fixes the
	// inputs of an FD to the constitution pin, so the existing validation
	// refuses the pair and the family is manual with contract_invalid.
	jsonPath := filepath.Join(root, ".forgia", "fd", "FD-011", "FD-011.json")
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["inputs"] = append(doc["inputs"].([]any), map[string]any{"ref": "file:.forgia/architecture/containers.yaml", "sha256": containers})
	edited, err := contract.CanonicalOf(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonPath, append(edited, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	p = mustPlan(t, root)
	m = wantManual(t, p, ".forgia/fd/FD-011", ReasonContractInvalid)
	if !strings.Contains(m.Detail, "schema") {
		t.Fatalf("the refusal is not the schema: %s", m.Detail)
	}
}

func TestLifecycleReviewReference(t *testing.T) { // F-11
	review := "# Review\n\nApproved by gate 1.\n"
	sum := vault.Revision([]byte(review))
	t.Run("digest matches", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/fd/_reviews/r.md", review)
		testfixture.NewPaired(t, root).Family("FD-011", nil, nil, &contract.ReviewerRef{Path: ".forgia/fd/_reviews/r.md", SHA256: sum})
		p := mustPlan(t, root)
		familyFiles(t, p, "FD-011")
		r := wantRecovered(t, p, "family-support", ".forgia/fd/_reviews/r.md")
		if r.ID != "FD-011" || len(r.Files) != 1 || r.Files[0].SHA256 != sum {
			t.Fatalf("%+v", r)
		}
		if c := category(p, CategoryUnrecognised); c != nil && contains(c.Paths, ".forgia/fd/_reviews/r.md") {
			t.Fatal("the recovered review is also counted as not imported")
		}
	})
	t.Run("shared by two families", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, ".forgia/fd/_reviews/r.md", review)
		fx := testfixture.NewPaired(t, root)
		fx.Family("FD-011", nil, nil, &contract.ReviewerRef{Path: ".forgia/fd/_reviews/r.md", SHA256: sum})
		fx.Family("FD-012", nil, nil, &contract.ReviewerRef{Path: ".forgia/fd/_reviews/r.md", SHA256: sum})
		p := mustPlan(t, root)
		if got := recoveredKinds(p, "family-support"); fmt.Sprint(got) != "[.forgia/fd/_reviews/r.md]" {
			t.Fatalf("the shared review is listed %v", got)
		}
	})
	refused := map[string]struct {
		path    string
		sha256  string
		prepare func(t *testing.T, root string)
		detail  string
	}{
		"digest differs": {".forgia/fd/_reviews/r.md", strings.Repeat("0", 64), func(t *testing.T, root string) {
			write(t, root, ".forgia/fd/_reviews/r.md", review)
		}, "the stored digest differs"},
		"file under logs": {".forgia/logs/review.md", sum, func(t *testing.T, root string) {
			write(t, root, ".forgia/logs/review.md", review)
		}, "never imported (logs)"},
		"file under the Dev Guide": {".forgia/dev-guide/review-process.md", "", nil, "never imported (dev-guide)"},
		"file inside another family": {".forgia/fd/FD-020/FD-020.md", "", func(t *testing.T, root string) {
			testfixture.NewPaired(t, root).Family("FD-020", nil, nil, nil)
		}, "inside another family (FD-020)"},
		"a legacy document of another family": {".forgia/fd/FD-021-feature.md", "", func(t *testing.T, root string) {
			legacyFamily(t, root, "FD-021")
		}, "a legacy FD"},
		"missing file":        {".forgia/fd/_reviews/gone.md", sum, nil, "does not exist"},
		"a scaffold template": {".forgia/fd/_templates/fd-template.md", "", nil, "a scaffold template"},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			if tc.prepare != nil {
				tc.prepare(t, root)
			}
			digest := tc.sha256
			if digest == "" {
				digest = digestOf(t, root, tc.path)
			}
			testfixture.NewPaired(t, root).Family("FD-011", nil, nil, &contract.ReviewerRef{Path: tc.path, SHA256: digest})
			p := mustPlan(t, root)
			m := wantManual(t, p, ".forgia/fd/FD-011", ReasonPinsToRebuild)
			if !strings.Contains(m.Detail, "reviewer.ref "+tc.path) || !strings.Contains(m.Detail, tc.detail) {
				t.Fatalf("detail: %s", m.Detail)
			}
			wantManual(t, p, ".forgia/fd/FD-011/sdd/SDD-001", ReasonPinsToRebuild)
			if len(recoveredKinds(p, "family-support")) != 0 {
				t.Fatalf("a refused review file is recovered: %v", recoveredKinds(p, "family-support"))
			}
		})
	}
}

// artifact returns an edit that adds artifacts with a path to a report.
func artifact(t *testing.T, root string, paths ...string) func(payload map[string]any) {
	return func(payload map[string]any) {
		var list []any
		for _, p := range paths {
			list = append(list, map[string]any{"path": p, "sha256": digestOf(t, root, p), "description": "evidence"})
		}
		payload["artifacts"] = list
	}
}

func TestPathsStoredInAttemptRecords(t *testing.T) { // F-12
	t.Run("artifact inside the family folder", func(t *testing.T) {
		root := newScaffold(t)
		fx := testfixture.NewPaired(t, root)
		fx.Family("FD-012", nil, nil, nil)
		inside := ".forgia/fd/FD-012/sdd/SDD-001/evidence/test-output.txt"
		write(t, root, inside, "PASS\n")
		fx.Deliver("FD-012", "SDD-001", "a-1", artifact(t, root, inside))
		p := mustPlan(t, root)
		if got := familyFiles(t, p, "FD-012"); !contains(got, inside) {
			t.Fatalf("the artifact is not part of the family: %v", got)
		}
		if len(recoveredKinds(p, "family-support")) != 0 {
			t.Fatal("a file of the family folder is listed as support")
		}
		// The stored digest must match.
		write(t, root, inside, "FAIL\n")
		p = mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-012/sdd/SDD-001", ReasonPinsToRebuild)
		if !strings.Contains(m.Detail, "attempt a-1 executor-report.json path "+inside) || !strings.Contains(m.Detail, "the stored digest differs") {
			t.Fatalf("detail: %s", m.Detail)
		}
	})
	t.Run("artifact elsewhere in .forgia follows the rule of a review reference", func(t *testing.T) {
		root := newScaffold(t)
		fx := testfixture.NewPaired(t, root)
		fx.Family("FD-012", nil, nil, nil)
		write(t, root, ".forgia/evidence/a-1.txt", "PASS\n")
		fx.Deliver("FD-012", "SDD-001", "a-1", artifact(t, root, ".forgia/evidence/a-1.txt"))
		p := mustPlan(t, root)
		familyFiles(t, p, "FD-012")
		wantRecovered(t, p, "family-support", ".forgia/evidence/a-1.txt")
	})
	t.Run("artifact under ops", func(t *testing.T) {
		root := newScaffold(t)
		fx := testfixture.NewPaired(t, root)
		fx.Family("FD-012", nil, nil, nil)
		write(t, root, ".forgia/ops/evidence.md", "# Evidence\n")
		fx.Deliver("FD-012", "SDD-001", "a-1", artifact(t, root, ".forgia/ops/evidence.md"))
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-012/sdd/SDD-001", ReasonPinsToRebuild)
		if !strings.Contains(m.Detail, "attempt a-1 executor-report.json path .forgia/ops/evidence.md") || !strings.Contains(m.Detail, "never imported (ops)") {
			t.Fatalf("detail: %s", m.Detail)
		}
		wantFamilyManual(t, p, "FD-012")
		wantNotRecovered(t, p, ".forgia/ops/evidence.md")
	})
	t.Run("consumed guideline on the Dev Guide", func(t *testing.T) {
		root := newScaffold(t)
		fx := testfixture.NewPaired(t, root)
		fx.Family("FD-012", nil, pinning(".forgia/dev-guide/lang/go.md"), nil)
		fx.Deliver("FD-012", "SDD-001", "a-1", nil)
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-012/sdd/SDD-001", ReasonPinsToRebuild)
		for _, want := range []string{
			"attempt a-1 bundle.json guideline .forgia/dev-guide/lang/go.md",
			"attempt a-1 contract/SDD-001.json guideline .forgia/dev-guide/lang/go.md",
		} {
			if !strings.Contains(m.Detail, want) {
				t.Fatalf("the consumed guideline is not named (%s): %s", want, m.Detail)
			}
		}
	})
	t.Run("stored digest of the constitution differs from the carried file", func(t *testing.T) {
		root := newScaffold(t)
		fx := testfixture.NewPaired(t, root)
		fx.Family("FD-012", nil, nil, nil)
		fx.Deliver("FD-012", "SDD-001", "a-1", nil)
		fx.SetStatus(fdRef("FD-012"), contract.StatusClosed)
		recovered := mustPlan(t, root)
		familyFiles(t, recovered, "FD-012")

		// The constitution changes after the attempt consumed it. The closed
		// FD and the finalized SDD are exempt from staleness and still
		// validate, but the digests they stored no longer match the file that
		// is carried.
		write(t, root, ".forgia/constitution.md", "# Constitution\n\nA later revision.\n")
		store, err := vault.OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		rep, err := contract.ValidateSDD(context.Background(), store, testfixture.MigrationKit(t, store).Env, "FD-012", "SDD-001")
		_ = store.Close()
		if err != nil || !rep.Valid || rep.Stale {
			t.Fatalf("the finalized SDD must still validate: %+v %v", rep, err)
		}
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-012/sdd/SDD-001", ReasonPinsToRebuild)
		for _, want := range []string{
			"attempt a-1 contract/SDD-001.json input file:.forgia/constitution.md: the pinned digest differs from the file",
			"attempt a-1 contract/FD-012.json input file:.forgia/constitution.md",
			"attempt a-1 bundle.json input file:.forgia/constitution.md",
		} {
			if !strings.Contains(m.Detail, want) {
				t.Fatalf("the stored digest is not named (%s): %s", want, m.Detail)
			}
		}
		wantManual(t, p, ".forgia/fd/FD-012", ReasonPinsToRebuild)
		if !carried(p, ".forgia/constitution.md") {
			t.Fatal("the constitution is still carried")
		}
	})
}

func TestPairedMemberThatDoesNotValidateOrVerify(t *testing.T) { // F-13
	t.Run("stale in the original", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-013", nil, nil, nil)
		write(t, root, ".forgia/constitution.md", "# Constitution\n\nChanged after the contracts were pinned.\n")
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-013", ReasonContractInvalid)
		if !strings.Contains(m.Detail, "pin_stale") && !strings.Contains(m.Detail, "stale") {
			t.Fatalf("detail: %s", m.Detail)
		}
		wantManual(t, p, ".forgia/fd/FD-013/sdd/SDD-001", ReasonContractInvalid)
		wantFamilyManual(t, p, "FD-013")
	})
	t.Run("invalid in the original", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-013", nil, nil, nil)
		md := filepath.Join(root, ".forgia", "fd", "FD-013", "sdd", "SDD-001", "SDD-001.md")
		data, err := os.ReadFile(md)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(md, append(data, []byte("\nA hand edit.\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-013/sdd/SDD-001", ReasonContractInvalid)
		if !strings.Contains(m.Detail, "pair_unbound") {
			t.Fatalf("detail: %s", m.Detail)
		}
		// The FD itself validates; it is manual because its family is.
		fd := wantManual(t, p, ".forgia/fd/FD-013", ReasonContractInvalid)
		if !strings.Contains(fd.Detail, "the family is manual because of .forgia/fd/FD-013/sdd/SDD-001") {
			t.Fatalf("detail: %s", fd.Detail)
		}
	})
	t.Run("an SDD folder without a contract", func(t *testing.T) {
		root := newScaffold(t)
		testfixture.NewPaired(t, root).Family("FD-013", nil, nil, nil)
		write(t, root, ".forgia/fd/FD-013/sdd/SDD-002/notes.md", "left over\n")
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/fd/FD-013/sdd/SDD-002", ReasonContractInvalid)
		wantFamilyManual(t, p, "FD-013")
	})
	t.Run("records that do not verify", func(t *testing.T) {
		root := newScaffold(t)
		pairedFamily(t, root, "FD-013")
		report := filepath.Join(root, ".forgia", "fd", "FD-013", "sdd", "SDD-001", "attempts", "a-1", "executor-report.json")
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		changed := strings.Replace(string(data), "all green", "all greed", 1)
		if changed == string(data) {
			t.Fatal("the fixture report does not hold the expected text")
		}
		if err := os.WriteFile(report, []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
		p := mustPlan(t, root)
		m := wantManual(t, p, ".forgia/fd/FD-013/sdd/SDD-001", ReasonRecordsUnverified)
		if !strings.Contains(m.Detail, "do not verify") {
			t.Fatalf("detail: %s", m.Detail)
		}
		wantManual(t, p, ".forgia/fd/FD-013", ReasonRecordsUnverified)
		wantFamilyManual(t, p, "FD-013")
	})
	t.Run("a missing consumed copy", func(t *testing.T) {
		root := newScaffold(t)
		pairedFamily(t, root, "FD-013")
		remove(t, root, ".forgia/fd/FD-013/sdd/SDD-001/attempts/a-1/bundle.json")
		p := mustPlan(t, root)
		wantManual(t, p, ".forgia/fd/FD-013/sdd/SDD-001", ReasonRecordsUnverified)
	})
	t.Run("no validator", func(t *testing.T) {
		root := newScaffold(t)
		pairedFamily(t, root, "FD-013")
		store, err := vault.OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		p, err := BuildPlan(context.Background(), store, Options{Tool: "t", Template: forgia.VaultTemplateFS(), Steering: defaultSteering})
		if err != nil {
			t.Fatal(err)
		}
		wantManual(t, p, ".forgia/fd/FD-013", ReasonContractInvalid)
	})
}

func TestLegacySDDThatRefersToTheDevGuide(t *testing.T) { // F-14
	const ref = ".forgia/dev-guide/lang/go.md"
	documents := map[string]func(status string) (name, content string){
		"markdown body": func(status string) (string, string) {
			return "SDD-001-step.md", testfixture.LegacySDD("FD-014", "SDD-001", status, "Follow `"+ref+"` for naming.")
		},
		"markdown front matter value": func(status string) (string, string) {
			doc := testfixture.LegacySDD("FD-014", "SDD-001", status, "Body.")
			return "SDD-001-step.md", strings.Replace(doc, "created:", "context:\n  - \""+ref+"\"\ncreated:", 1)
		},
		"yaml scalar value": func(status string) (string, string) {
			return "SDD-001-step.yaml", testfixture.LegacySDDYAML("FD-014", "SDD-001", status, "context:\n  - \""+ref+"\"\n")
		},
		"yaml nested value": func(status string) (string, string) {
			return "SDD-001-step.yaml", testfixture.LegacySDDYAML("FD-014", "SDD-001", status, "constraints:\n  patterns:\n    guide: "+ref+"\n")
		},
	}
	for name, build := range documents {
		for _, status := range []string{"done", "cancelled"} {
			t.Run(name+", terminal "+status, func(t *testing.T) {
				root := newScaffold(t)
				write(t, root, ".forgia/fd/FD-014-feature.md", testfixture.LegacyFD("FD-014", "closed"))
				file, content := build(status)
				write(t, root, ".forgia/sdd/FD-014/"+file, content)
				p := mustPlan(t, root)
				r := recoveredItem(p, "fd-family", "FD-014")
				if r == nil || len(r.Files) != 2 {
					t.Fatalf("a terminal SDD with a reference must be recovered; manual: %s", manualList(p))
				}
				if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], ".forgia/sdd/FD-014/"+file) || !strings.Contains(r.Notes[0], ".forgia/dev-guide/") {
					t.Fatalf("notes: %v", r.Notes)
				}
			})
		}
		for _, status := range []string{"planned", "validated", "in-progress", "failed", "blocked"} {
			t.Run(name+", active "+status, func(t *testing.T) {
				root := newScaffold(t)
				write(t, root, ".forgia/fd/FD-014-feature.md", testfixture.LegacyFD("FD-014", "in-progress"))
				file, content := build(status)
				write(t, root, ".forgia/sdd/FD-014/"+file, content)
				write(t, root, ".forgia/sdd/FD-014/SDD-002-other.md", testfixture.LegacySDD("FD-014", "SDD-002", "done", "No reference."))
				p := mustPlan(t, root)
				wantManual(t, p, ".forgia/sdd/FD-014/"+file, ReasonActiveGuideReference)
				wantManual(t, p, ".forgia/fd/FD-014-feature.md", ReasonActiveGuideReference)
				wantManual(t, p, ".forgia/sdd/FD-014/SDD-002-other.md", ReasonActiveGuideReference)
				wantFamilyManual(t, p, "FD-014")
			})
		}
	}
}

func TestLegacyYAMLCommentIsNotAReference(t *testing.T) { // F-15
	// The stock YAML template names the Dev Guide only in a comment.
	stock, err := fs.ReadFile(forgia.VaultTemplateFS(), "sdd/_templates/sdd-template.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stock), "# Loaded from .forgia/dev-guide/principles/") {
		t.Fatal("the stock template no longer holds the comment this case is about")
	}
	filled := strings.NewReplacer("{{SDD_ID}}", "SDD-001", "{{FD_ID}}", "FD-015", "{{TITLE}}", "From the stock template", "{{DATE}}", "2026-03-02").Replace(string(stock))
	root := newScaffold(t)
	write(t, root, ".forgia/fd/FD-015-feature.md", testfixture.LegacyFD("FD-015", "in-progress"))
	write(t, root, ".forgia/sdd/FD-015/SDD-001-from-template.yaml", filled) // status: planned, active
	write(t, root, ".forgia/sdd/FD-015/SDD-002-comments.yaml",
		testfixture.LegacySDDYAML("FD-015", "SDD-002", "in-progress", "# see .forgia/dev-guide/lang/go.md\nnotes: \"plain\" # .forgia/dev-guide/x.md\n"))
	p := mustPlan(t, root)
	r := recoveredItem(p, "fd-family", "FD-015")
	if r == nil || len(r.Files) != 3 || len(r.Notes) != 0 {
		t.Fatalf("a comment is not a value: %+v; manual: %s", r, manualList(p))
	}
}

func TestCandidateThatTheReaderCannotParse(t *testing.T) { // F-16
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001") // a healthy family beside the broken candidates
	write(t, root, ".forgia/fd/FD-016-corrupt.md", "---\nid: \"FD-016\"\ntitle: [unclosed\n---\nBody.\n")
	write(t, root, ".forgia/fd/FD-017-binary.md", "---\nid: \"FD-017\"\ntitle: \"\xff\xfe\"\n---\nBody.\n")
	write(t, root, ".forgia/fd/FD-018-noid.md", "---\ntitle: \"No id\"\n---\nBody.\n")
	write(t, root, ".forgia/fd/FD-019-plain.md", "# FD-019 without front matter\n")
	write(t, root, ".forgia/fd/FD-020-badid.md", "---\nid: \"not an id\"\n---\nBody.\n")
	if err := os.Symlink(filepath.Join(root, ".forgia", "fd", "FD-001-feature.md"), filepath.Join(root, ".forgia", "fd", "FD-021-link.md")); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".forgia/fd/FD-022-directory.md/inner.md", "inside a directory\n")
	// Broken SDD candidates make their family manual.
	write(t, root, ".forgia/fd/FD-030-feature.md", testfixture.LegacyFD("FD-030", "planned"))
	write(t, root, ".forgia/sdd/FD-030/SDD-001-ok.md", testfixture.LegacySDD("FD-030", "SDD-001", "done", "Fine."))
	write(t, root, ".forgia/sdd/FD-030/SDD-002-corrupt.yaml", "meta: [unclosed\n")
	write(t, root, ".forgia/sdd/FD-030/SDD-003-binary.md", "---\nid: \"SDD-003\"\n---\n\xff\xfe\n")
	if err := os.Symlink(filepath.Join(root, ".forgia", "sdd", "FD-030", "SDD-001-ok.md"), filepath.Join(root, ".forgia", "sdd", "FD-030", "SDD-004-link.md")); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".forgia/sdd/FD-030/SDD-005-directory.md/inner.md", "inside a directory\n")
	// An entry with the name of an FD identifier that is not a folder.
	write(t, root, ".forgia/fd/FD-040", "a file where a paired folder would be\n")

	p, err := buildWith(t, root, Options{})
	if err != nil {
		t.Fatalf("the listing failed as a whole: %v", err)
	}
	checkPlan(t, root, p)
	for _, path := range []string{
		".forgia/fd/FD-016-corrupt.md", ".forgia/fd/FD-017-binary.md", ".forgia/fd/FD-018-noid.md", ".forgia/fd/FD-019-plain.md",
		".forgia/fd/FD-020-badid.md", ".forgia/fd/FD-021-link.md", ".forgia/fd/FD-022-directory.md",
		".forgia/sdd/FD-030/SDD-002-corrupt.yaml", ".forgia/sdd/FD-030/SDD-003-binary.md", ".forgia/sdd/FD-030/SDD-004-link.md",
		".forgia/sdd/FD-030/SDD-005-directory.md", ".forgia/fd/FD-040",
	} {
		wantManual(t, p, path, ReasonUnsupportedFormat)
		wantNotRecovered(t, p, path)
	}
	wantManual(t, p, ".forgia/fd/FD-030-feature.md", ReasonUnsupportedFormat)
	wantManual(t, p, ".forgia/sdd/FD-030/SDD-001-ok.md", ReasonUnsupportedFormat)
	wantFamilyManual(t, p, "FD-030")
	if got := familyFiles(t, p, "FD-001"); len(got) != 2 {
		t.Fatalf("the healthy family: %v", got)
	}
}

func TestWhatIsNeverImported(t *testing.T) { // F-17
	root := newScaffold(t) // holds the stock Dev Guide
	legacyFamily(t, root, "FD-001")
	write(t, root, ".forgia/dev-guide/lang/go.md", "# Our own Go guide\n") // customised
	write(t, root, ".forgia/dev-guide/team/onboarding.md", "# Onboarding\n")
	write(t, root, ".forgia/logs/2026-12-01.log", "log line\n")
	write(t, root, ".forgia/run/forgia.pid", "4242\n")
	write(t, root, ".forgia/ops/OPS-001-rotate-keys.md", "# Rotate keys\n")
	write(t, root, ".forgia/learnings/2026-11-retro.yaml", "learning: something\n")
	write(t, root, ".forgia/archive/packs/FD-000.zip", "PK-not-a-real-pack")
	write(t, root, ".forgia/archive/catalog/items.json", "{}\n")
	write(t, root, ".forgia/fd/_templates/fd-template.md", "# Our own FD template\n") // customised
	write(t, root, ".forgia/sdd/_templates/extra-template.md", "# A template of our own\n")
	write(t, root, ".forgia/unknown/notes.md", "# Notes\n")
	write(t, root, ".forgia/unknown/deep/more.txt", "more\n")
	write(t, root, ".forgia/README.md", "# About this vault\n")
	p := mustPlan(t, root)
	wantEnabled(t, p)

	want := map[string][]string{
		CategoryDevGuide:     nil, // counted below: the stock guides and the two additions
		CategoryOps:          {".forgia/ops/OPS-001-rotate-keys.md"},
		CategoryLearnings:    {".forgia/learnings/2026-11-retro.yaml"},
		CategoryArchive:      {".forgia/archive/catalog/items.json", ".forgia/archive/packs/FD-000.zip"},
		CategoryTemplates:    {".forgia/.gitignore", ".forgia/fd/_templates/fd-template.md", ".forgia/sdd/_templates/extra-template.md"},
		CategoryUnrecognised: {".forgia/README.md", ".forgia/unknown/deep/more.txt", ".forgia/unknown/notes.md"},
	}
	for name, paths := range want {
		c := category(p, name)
		if c == nil || c.Count == nil || *c.Count != len(c.Paths) {
			t.Fatalf("category %s: %+v", name, c)
		}
		if paths != nil && fmt.Sprint(c.Paths) != fmt.Sprint(paths) {
			t.Fatalf("category %s: %v, want %v", name, c.Paths, paths)
		}
	}
	stock := 0
	_ = fs.WalkDir(forgia.VaultTemplateFS(), "dev-guide", func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			stock++
		}
		return nil
	})
	dev := category(p, CategoryDevGuide)
	if *dev.Count != stock+1 || !contains(dev.Paths, ".forgia/dev-guide/lang/go.md") || !contains(dev.Paths, ".forgia/dev-guide/team/onboarding.md") {
		t.Fatalf("dev-guide: %d entries, stock %d: %v", *dev.Count, stock, dev.Paths)
	}
	// logs/ and run/ are never imported and, being outside the head, are not
	// counted.
	for _, name := range []string{CategoryLogs, CategoryRun} {
		if c := category(p, name); c == nil || !c.OutsideHead || c.Count != nil {
			t.Fatalf("category %s: %+v", name, c)
		}
	}
	// The archive is also on the manual list, with the warning on its
	// identifiers.
	archive := category(p, CategoryArchive)
	m := wantManual(t, p, ".forgia/archive", ReasonNotImported)
	if !strings.Contains(archive.Warning, "do not reuse") || !strings.Contains(m.Detail, "do not reuse") {
		t.Fatalf("archive warning: %q / %q", archive.Warning, m.Detail)
	}
	// None of it is under recover.
	for _, r := range p.Recover {
		for _, f := range r.Files {
			for _, prefix := range []string{".forgia/dev-guide/", ".forgia/logs/", ".forgia/run/", ".forgia/ops/", ".forgia/learnings/", ".forgia/archive/", ".forgia/unknown/"} {
				if strings.HasPrefix(f.Path, prefix) || strings.Contains(f.Path, "/_templates/") {
					t.Fatalf("%s is recovered", f.Path)
				}
			}
		}
	}
	// The stock templates of ops/ and learnings/ are scaffold files: identical,
	// so neither scaffolded nor counted.
	for _, rel := range []string{".forgia/ops/_templates/ops-task.md", ".forgia/learnings/_template.yaml"} {
		if scaffoldAt(p, rel) != nil {
			t.Fatalf("%s is scaffolded although identical", rel)
		}
	}
	if s := scaffoldAt(p, ".forgia/fd/_templates/fd-template.md"); s == nil || s.Reason != "replaces_different" {
		t.Fatalf("the customised template is not replaced: %+v", s)
	}
	for _, s := range p.Scaffold {
		if strings.HasPrefix(s.Path, ".forgia/dev-guide/") {
			t.Fatalf("the scaffold holds a Dev Guide file: %s", s.Path)
		}
	}
}

func TestFDFileThatTheReaderSkipsByName(t *testing.T) { // F-18
	root := newScaffold(t)
	legacyFamily(t, root, "FD-003")
	write(t, root, ".forgia/fd/FD-005-fd-threat-model.md", testfixture.LegacyFD("FD-005", "closed"))
	sdds := []string{"SDD-001-command.md", "SDD-002-docs.md", "SDD-003-tests.yaml", "SDD-004-release.md"}
	for i, name := range sdds {
		id := fmt.Sprintf("SDD-%03d", i+1)
		content := testfixture.LegacySDD("FD-005", id, "done", "Step.")
		if strings.HasSuffix(name, ".yaml") {
			content = testfixture.LegacySDDYAML("FD-005", id, "done", "")
		}
		write(t, root, ".forgia/sdd/FD-005/"+name, content)
	}
	p := mustPlan(t, root)
	m := wantManual(t, p, ".forgia/fd/FD-005-fd-threat-model.md", ReasonNameSkippedByReader)
	if m.BackupPath != "forgia/fd/FD-005-fd-threat-model.md" {
		t.Fatalf("%+v", m)
	}
	for i, name := range sdds {
		m := wantManual(t, p, ".forgia/sdd/FD-005/"+name, ReasonParentUnreadable)
		if m.ID != fmt.Sprintf("FD-005/SDD-%03d", i+1) {
			t.Fatalf("%+v", m)
		}
		wantNotRecovered(t, p, ".forgia/sdd/FD-005/"+name)
	}
	// None is attached to another FD.
	if got := familyFiles(t, p, "FD-003"); len(got) != 2 {
		t.Fatalf("FD-003: %v", got)
	}
	if recoveredItem(p, "fd-family", "FD-005") != nil {
		t.Fatal("a family FD-005 was built from a skipped name")
	}
	// The existing reader agrees: it returns no FD-005.
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	fds, err := vault.ListFDs(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		if fd.ID == "FD-005" {
			t.Fatal("the FD reader returns FD-005")
		}
	}
}

func TestSDDFolderWithoutAnyFD(t *testing.T) { // F-19
	root := newScaffold(t)
	write(t, root, ".forgia/sdd/FD-042/SDD-001-a.md", testfixture.LegacySDD("FD-042", "SDD-001", "done", "A."))
	write(t, root, ".forgia/sdd/FD-042/SDD-002-b.yaml", testfixture.LegacySDDYAML("FD-042", "SDD-002", "planned", ""))
	write(t, root, ".forgia/sdd/FD-042/SDD-003-corrupt.md", "no front matter\n")
	write(t, root, ".forgia/sdd/FD-042/notes.txt", "not a candidate\n")
	// An FD file that does not parse returns no FD either.
	write(t, root, ".forgia/fd/FD-043-corrupt.md", "---\nid: [\n---\n")
	write(t, root, ".forgia/sdd/FD-043/SDD-001-a.md", testfixture.LegacySDD("FD-043", "SDD-001", "done", "A."))
	p := mustPlan(t, root)
	for _, path := range []string{".forgia/sdd/FD-042/SDD-001-a.md", ".forgia/sdd/FD-042/SDD-002-b.yaml", ".forgia/sdd/FD-042/SDD-003-corrupt.md", ".forgia/sdd/FD-043/SDD-001-a.md"} {
		wantManual(t, p, path, ReasonParentUnreadable)
	}
	wantManual(t, p, ".forgia/fd/FD-043-corrupt.md", ReasonUnsupportedFormat)
	if c := category(p, CategoryUnrecognised); c == nil || !contains(c.Paths, ".forgia/sdd/FD-042/notes.txt") {
		t.Fatalf("an entry the reader does not list is not counted: %+v", c)
	}
	for _, r := range p.Recover {
		if r.Kind == "fd-family" {
			t.Fatalf("a family was recovered: %+v", r)
		}
	}
}

// materialise builds, in a new project, the vault that a migration would
// leave according to the plan: the scaffold without the Dev Guide, the
// carried base files and the recovered items, each at its original path. It
// stands in for `forgia migration apply`, which is a later SDD.
func materialise(t *testing.T, root string, p *Plan) string {
	t.Helper()
	next, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmpl := forgia.VaultTemplateFS()
	err = fs.WalkDir(tmpl, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || rel == "dev-guide" || strings.HasPrefix(rel, "dev-guide/") {
			if err == nil && d.IsDir() && rel == "dev-guide" {
				return fs.SkipDir
			}
			return err
		}
		data, err := fs.ReadFile(tmpl, rel)
		if err != nil {
			return err
		}
		write(t, next, ".forgia/"+rel, string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	copyFile := func(rel string) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		write(t, next, rel, string(data))
	}
	for _, c := range p.Carry {
		copyFile(c.Path)
	}
	for _, r := range p.Recover {
		for _, f := range r.Files {
			copyFile(f.Path)
		}
	}
	return next
}

func TestThreatModelToolAnswersNullUntilTheFileIsCopiedBack(t *testing.T) { // F-20
	root := newScaffold(t)
	legacyFamily(t, root, "FD-006")
	const threat = "# Threat model of FD-006\n\nSpoofing: none.\n"
	write(t, root, ".forgia/fd/FD-006-threat-model.md", threat)
	p := mustPlan(t, root)
	r := recoveredItem(p, "fd-family", "FD-006")
	if r == nil || r.ThreatModelBackup != "forgia/fd/FD-006-threat-model.md" {
		t.Fatalf("%+v", r)
	}

	call := func(dir string) any {
		t.Helper()
		store, err := vault.OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		res, err := mcp.NewVaultProvider(store, mcp.ModeOrdinary, nil).Call(context.Background(), "threat_model_get", map[string]any{"fd": "FD-006"})
		if err != nil {
			t.Fatal(err)
		}
		env := res.(map[string]any)
		if isErr, _ := env["isError"].(bool); isErr {
			t.Fatalf("tool error: %v", env)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(env["content"].([]map[string]any)[0]["text"].(string)), &out); err != nil {
			t.Fatal(err)
		}
		return out["content"]
	}
	// In the original the tool returns the threat model.
	if got := call(root); got != threat {
		t.Fatalf("original: %v", got)
	}
	// In the vault built from the plan the FD is there and the tool answers
	// null: the threat model was not imported.
	next := materialise(t, root, p)
	if _, err := os.Lstat(filepath.Join(next, ".forgia", "fd", "FD-006-feature.md")); err != nil {
		t.Fatalf("the recovered FD is not in the new vault: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(next, ".forgia", "fd", "FD-006-threat-model.md")); err == nil {
		t.Fatal("the threat model is in the new vault")
	}
	if got := call(next); got != nil {
		t.Fatalf("new vault: %v, want null", got)
	}
	// Copied back by hand from the backup path that the plan names (the
	// original vault stands in for forgia/): the content, and no other change.
	before := projectTree(t, next)
	backup := strings.Replace(r.ThreatModelBackup, "forgia/", ".forgia/", 1)
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(backup)))
	if err != nil {
		t.Fatal(err)
	}
	write(t, next, ".forgia/fd/FD-006-threat-model.md", string(data))
	if got := call(next); got != threat {
		t.Fatalf("after the copy: %v", got)
	}
	after := projectTree(t, next)
	var changed []string
	seen := map[string]bool{}
	for _, l := range strings.Split(before, "\n") {
		seen[l] = true
	}
	for _, l := range strings.Split(after, "\n") {
		if !seen[l] {
			changed = append(changed, strings.Fields(l)[0])
		}
	}
	for _, c := range changed {
		// The copied file and the modification time of its directory.
		if c != ".forgia/fd/FD-006-threat-model.md" && c != ".forgia/fd" {
			t.Fatalf("the copy and the read changed %s", c)
		}
	}
}
