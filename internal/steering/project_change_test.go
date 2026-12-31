package steering

import (
	"bytes"
	"encoding/json"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func lockReceipt(r Receipt, state string, scopes ...string) LockedPackage {
	return LockedPackage{ID: r.ID, Version: r.Version, State: state, Scopes: scopes, PackageDigest: r.PackageDigest, ArchiveSHA256: r.ArchiveSHA256}
}

func TestManagedSteeringUpgradesOnlyOnePackage(t *testing.T) {
	s, root := newVault(t)
	ctx := t.Context()
	pcb := install(t, s, fixture(t, "1.0.0"))
	control := fixture(t, "1.0.0")
	control.id = "frontend-example"
	frontend := install(t, s, control)
	newPCB := next(t, "1.1.0", docChecklist)
	archive, digest := newPCB.zip(t)
	catalogue := releaseCatalogue{
		Schema: catalogueSchema, Release: "0.9.2",
		Packages: []catalogueEntry{{Default: true, LockedPackage: LockedPackage{
			ID: newPCB.id, Version: newPCB.version, ArchiveSHA256: digest,
			PackageDigest: sum(newPCB.manifest(t)), Source: "mirror", Asset: "next-pcb.zip",
			Scopes: []string{"firmware"},
		}}},
	}
	catalogueData, err := json.Marshal(catalogue)
	if err != nil {
		t.Fatal(err)
	}
	first := ProjectManifest{
		Schema: projectManifestSchema, ForgiaRelease: "0.9.2", CatalogSource: "mirror", CatalogSHA256: sum(catalogueData),
		Sources:  map[string]ProjectSource{"mirror": {Kind: "local-directory", Path: "vendor/steering"}},
		Packages: []LockedPackage{lockReceipt(pcb, "active", "cad"), lockReceipt(frontend, "active", "cad")},
	}
	raw, err := encodeProjectManifest(first)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, ProjectManifestPath, raw)
	write(t, root, "vendor/steering/v0.9.2/"+catalogueAsset, catalogueData)
	write(t, root, "vendor/steering/next-pcb.zip", archive)
	pcbTree := tree(t, root, versionDir(pcb.ID, pcb.Version))
	frontendTree := tree(t, root, versionDir(frontend.ID, frontend.Version))
	env, err := contract.NewEnv(forgia.SchemasFS(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req := ProjectPackageChange{Target: LockedPackage{ID: pcb.ID, Version: newPCB.version}, Upgrade: true, ExpectedRevision: sum(raw)}
	got, err := ChangeProjectPackage(ctx, s, env, req)
	if err != nil || !got.Changed || got.FromVersion != pcb.Version || got.Package.Version != newPCB.version ||
		len(got.Package.Scopes) != 1 || got.Package.Scopes[0] != "cad" || len(got.Impact) != 0 {
		t.Fatalf("managed upgrade: %+v, %v", got, err)
	}
	if len(got.ManifestRevision) != 64 || got.ManifestRevision == sum(raw) {
		t.Fatalf("manifest revision did not advance: %q", got.ManifestRevision)
	}
	current, err := ReadProjectSelection(ctx, s)
	if err != nil || len(current.Manifest.Packages) != 3 || current.Manifest.Packages[0].State != "retained" ||
		!equalPackageLock(current.Manifest.Packages[1], first.Packages[1]) {
		t.Fatalf("unexpected selection change: %+v, %v", current, err)
	}
	if pcbTree != tree(t, root, versionDir(pcb.ID, pcb.Version)) ||
		frontendTree != tree(t, root, versionDir(frontend.ID, frontend.Version)) {
		t.Fatal("package upgrade changed unrelated or historical files")
	}
	if _, err := ChangeProjectPackage(ctx, s, env, req); vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("stale manifest revision was accepted: %v", err)
	}
	beforeReplay := read(t, root, ProjectManifestPath)
	req.ExpectedRevision = ""
	replay, err := ChangeProjectPackage(ctx, s, env, req)
	if err != nil || replay.Changed || !bytes.Equal(beforeReplay, read(t, root, ProjectManifestPath)) {
		t.Fatalf("replayed upgrade was not a no-op: %+v, %v", replay, err)
	}
}

type impactEvidence struct {
	contract.StoredOnly
	evidence contract.SteeringEvidence
}

func (d impactEvidence) SteeringEvidence(string, string, string) (contract.SteeringEvidence, error) {
	return d.evidence, nil
}

func TestManagedSteeringImpactClassifiesReviewActions(t *testing.T) {
	s, root := newVault(t)
	ctx := t.Context()
	old := install(t, s, fixture(t, "1.0.0"))
	verifyChanged := install(t, s, next(t, "1.1.0", docChecklist))
	designChanged := install(t, s, next(t, "1.2.0", docLayout))
	cases := []struct {
		name      string
		target    Receipt
		document  int
		phase     string
		delivered bool
		completed bool
		status    string
		expect    string
	}{
		{"verify-only change with evidence", verifyChanged, docChecklist, "verify", true, false, "accepted", contract.SteeringRecheckRequired},
		{"verify-only change already rechecked", verifyChanged, docChecklist, "verify", true, true, "accepted", contract.SteeringCurrent},
		{"verify-only change before delivery", verifyChanged, docChecklist, "verify", false, false, "ready", "review-required"},
		{"finalized history", verifyChanged, docChecklist, "verify", true, false, "finalized", contract.SteeringHistorical},
		{"design change", designChanged, docLayout, "design,implement", true, false, "accepted", contract.SteeringRebindRequired},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := fixture(t, "1.0.0").docs[c.document]
			guideline := contract.Guideline{Path: versionDir(old.ID, old.Version) + "/" + doc.path, SHA256: sum([]byte(doc.body)), Applies: c.phase}
			other, otherPhase := docLayout, "design,implement"
			if c.document == docLayout {
				other, otherPhase = docChecklist, "verify"
			}
			unchanged := fixture(t, "1.0.0").docs[other]
			otherGuide := contract.Guideline{Path: versionDir(old.ID, old.Version) + "/" + unchanged.path,
				SHA256: sum([]byte(unchanged.body)), Applies: otherPhase}
			raw, err := json.Marshal(contract.SDD{Guidelines: []contract.Guideline{guideline, otherGuide}})
			if err != nil {
				t.Fatal(err)
			}
			ref := contract.Ref{Kind: vault.DocSDD, FD: "FD-EX1", SDD: "SDD-001"}
			item := contract.Item{
				Ref: ref, Path: ".forgia/fd/FD-EX1/sdd/SDD-001/SDD-001.json", Valid: true,
				ContractRevision: sum(raw), Status: contract.Status{Value: c.status},
			}
			write(t, root, item.Path, raw)
			pin := lockReceipt(c.target, "active", "cad").asPin()
			selection, err := resolvePins(ctx, s, "", pinSet{pins: []Pin{pin}, revision: pin.PackageDigest})
			if err != nil {
				t.Fatal(err)
			}
			e := contract.SteeringEvidence{Attempt: "a-1", Eligible: c.delivered, ArtifactsVerified: c.delivered}
			if c.completed {
				for _, d := range selection.Documents {
					if d.Path == versionDir(c.target.ID, c.target.Version)+"/"+doc.path {
						e.Rechecks = []contract.SteeringRecheck{{Sequence: 1, Guides: []contract.SteeringRecheckGuide{{
							Package: d.Package, Document: d.Document, Path: d.Path, SHA256: d.SHA256, Passed: true,
						}}}}
					}
				}
			}
			impact, affected, err := impactForSDD(ctx, s, contract.Env{Derived: impactEvidence{evidence: e}}, selectionView{resolved: selection}, item, old.ID)
			if err != nil || !affected || impact.Action != c.expect || len(impact.Guides) == 0 {
				t.Fatalf("impact: %+v, %v, %v", impact, affected, err)
			}
			if impact.Guides[0].PreviousSHA256 != guideline.SHA256 || impact.Guides[0].SHA256 == guideline.SHA256 {
				t.Fatalf("missing revision evidence: %+v", impact.Guides)
			}
		})
	}
}
