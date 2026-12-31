package steering

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func TestManagedSteeringInitialization(t *testing.T) {
	s, root := newVault(t)
	ctx := t.Context()
	current, created, err := InitProjectSelection(ctx, s, ProjectInitOptions{Release: "0.9.2"})
	if err != nil || !created || current.Revision == "" {
		t.Fatalf("managed init: %+v, %v, %v", current, created, err)
	}
	stored := read(t, root, ProjectManifestPath)
	if current.Manifest.ForgiaRelease != "0.9.2" || current.Manifest.CatalogSHA256 != "" ||
		current.Manifest.Sources["forgia"].Repository != "Forgia-Labs/forgia" || len(current.Manifest.Packages) != 0 {
		t.Fatalf("unexpected defaults: %+v", current.Manifest)
	}
	same, created, err := InitProjectSelection(ctx, s, ProjectInitOptions{Release: "0.9.2"})
	if err != nil || created || same.Revision != current.Revision || !bytes.Equal(stored, read(t, root, ProjectManifestPath)) {
		t.Fatalf("repeat init: %+v, %v, %v", same, created, err)
	}
	if _, _, err := InitProjectSelection(ctx, s, ProjectInitOptions{Release: "0.9.3"}); vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("an existing release was implicitly changed: %v", err)
	}
}

func TestManagedSteeringFeedsResolver(t *testing.T) {
	s, root := newVault(t)
	ctx := t.Context()
	active := install(t, s, fixture(t, "1.0.0"))
	retained := install(t, s, next(t, "1.1.0", docChecklist))
	m := ProjectManifest{
		Schema: projectManifestSchema, ForgiaRelease: "0.9.2", CatalogSource: "local-cache",
		Sources: map[string]ProjectSource{"local-cache": {Kind: "local-directory", Path: "vendor/steering"}},
		Packages: []LockedPackage{
			{ID: active.ID, Version: active.Version, State: "active", Scopes: []string{"firmware", "cad"},
				ArchiveSHA256: active.ArchiveSHA256, PackageDigest: active.PackageDigest,
				Source: "local-cache", Asset: "board.zip"},
			{ID: retained.ID, Version: retained.Version, State: "retained",
				ArchiveSHA256: retained.ArchiveSHA256, PackageDigest: retained.PackageDigest},
		},
	}
	data, err := encodeProjectManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, ProjectManifestPath, data)
	resolved, err := (View{}).Resolved(ctx, s)
	if err != nil || resolved.PinsRevision != sum(data) || len(resolved.Packages) != 1 ||
		resolved.Packages[0].Version != active.Version || len(resolved.Documents) != 3 {
		t.Fatalf("managed resolve: %+v, %v", resolved, err)
	}
	if got := strings.Join(resolved.Packages[0].Scopes, ","); got != "cad,firmware" {
		t.Fatalf("non-canonical scopes: %s", got)
	}
	_, err = Upgrade(ctx, s, PinRequest{ID: active.ID, Version: retained.Version})
	wantRule(t, err, "steering_project_managed")
	if !bytes.Equal(data, read(t, root, ProjectManifestPath)) {
		t.Fatal("legacy upgrade changed the project manifest")
	}
}

func TestManagedSteeringFailsClosed(t *testing.T) {
	for name, damage := range map[string]func(*testing.T, string, []byte){
		"unknown TOML field": func(t *testing.T, root string, raw []byte) {
			write(t, root, ProjectManifestPath, append([]byte("unknown = true\n"), raw...))
		},
		"duplicate release": func(t *testing.T, root string, raw []byte) {
			write(t, root, ProjectManifestPath, append([]byte("forgia_release = '1.0.0'\n"), raw...))
		},
		"mixed active formats": func(t *testing.T, root string, _ []byte) {
			raw, err := encodePins(nil)
			if err != nil {
				t.Fatal(err)
			}
			write(t, root, PinsPath, raw)
		},
		"denied TOML": func(t *testing.T, root string, _ []byte) {
			write(t, root, ".forgia/guardrails/deny.toml", []byte("[read]\npatterns = [\".forgia/steering.toml\"]\n"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, root := newVault(t)
			if _, _, err := InitProjectSelection(t.Context(), s, ProjectInitOptions{Release: "0.9.2"}); err != nil {
				t.Fatal(err)
			}
			damage(t, root, read(t, root, ProjectManifestPath))
			if result, err := Resolve(t.Context(), s, ""); err == nil || result.Schema != "" {
				t.Fatalf("bad project manifest was treated as successful selection: %+v, %v", result, err)
			}
		})
	}
}

func TestManagedSteeringRefusesLegacyAdoption(t *testing.T) {
	s, root := active(t)
	before := read(t, root, PinsPath)
	if _, _, err := InitProjectSelection(t.Context(), s, ProjectInitOptions{Release: "0.9.2"}); vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("existing legacy selection was adopted without migration: %v", err)
	}
	result, err := Resolve(t.Context(), s, "")
	if err != nil || result.PinsRevision != sum(before) {
		t.Fatalf("legacy selection changed: %+v, %v", result, err)
	}
}

func TestSteeringDoesNotTreatMissingPolicyAsMissingSelection(t *testing.T) {
	for _, managed := range []bool{false, true} {
		name := "legacy-compatible"
		if managed {
			name = "managed"
		}
		t.Run(name, func(t *testing.T) {
			s, root := newVault(t)
			if managed {
				if _, _, err := InitProjectSelection(t.Context(), s, ProjectInitOptions{Release: "0.9.2"}); err != nil {
					t.Fatal(err)
				}
			}
			policy := filepath.Join(root, ".forgia", "guardrails", "deny.toml")
			if err := os.Rename(policy, policy+".disabled"); err != nil {
				t.Fatal(err)
			}
			resolved, err := Resolve(t.Context(), s, "")
			if vault.CodeOf(err) != vault.CodeInvalidPolicy || resolved.Schema != "" {
				t.Fatalf("missing policy became an empty selection: %+v, %v", resolved, err)
			}
		})
	}
}
