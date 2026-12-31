package steering

import (
	"bytes"
	"context"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func restoreFixture(t *testing.T, root string, from ProjectSource) (ProjectManifest, []byte, []byte) {
	t.Helper()
	sp := fixture(t, "1.0.0")
	archive, digest := sp.zip(t)
	m := ProjectManifest{
		Schema: projectManifestSchema, ForgiaRelease: "0.9.2", CatalogSource: "example",
		Sources: map[string]ProjectSource{"example": from},
		Packages: []LockedPackage{{
			ID: sp.id, Version: sp.version, State: "active", Scopes: []string{"cad"},
			ArchiveSHA256: digest, PackageDigest: sum(sp.manifest(t)), Source: "example", Asset: "board.zip",
		}},
	}
	if from.Kind != "local-directory" {
		m.Packages[0].ReleaseTag = "v1.0.0"
	}
	raw, err := encodeProjectManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, ProjectManifestPath, raw)
	return m, raw, archive
}

func TestRestoreManagedFromLocalArchive(t *testing.T) {
	s, root := newVault(t)
	_, raw, archive := restoreFixture(t, root, ProjectSource{Kind: "local-directory", Path: "vendor/steering"})
	write(t, root, "vendor/steering/board.zip", archive)
	first, err := RestoreProject(t.Context(), s, RestoreRequest{})
	if err != nil || len(first.Packages) != 1 || first.Packages[0].From != "local" {
		t.Fatalf("restore from local source: %+v, %v", first, err)
	}
	bound := tree(t, root, ".forgia/steering")
	second, err := RestoreProject(t.Context(), s, RestoreRequest{})
	if err != nil || len(second.Packages) != 1 || second.Packages[0].From != "installed" ||
		bound != tree(t, root, ".forgia/steering") || !bytes.Equal(raw, read(t, root, ProjectManifestPath)) {
		t.Fatalf("repeat restore: %+v, %v", second, err)
	}
	resolved, err := Resolve(t.Context(), s, "verify")
	if err != nil || len(resolved.Documents) != 1 || resolved.Documents[0].Document != "cad-review-checklist" {
		t.Fatalf("restored selection: %+v, %v", resolved, err)
	}
}

func TestRestoreUsesArchiveCacheBeforeNetwork(t *testing.T) {
	s, root := newVault(t)
	m, raw, archive := restoreFixture(t, root, ProjectSource{Kind: "github-release", Repository: defaultRepository})
	cachePath := ".forgia/steering/archives/" + m.Packages[0].ArchiveSHA256 + ".zip"
	write(t, root, cachePath, archive)
	got, err := RestoreProject(t.Context(), s, RestoreRequest{})
	if err != nil || len(got.Packages) != 1 || got.Packages[0].From != "cache" ||
		!bytes.Equal(raw, read(t, root, ProjectManifestPath)) {
		t.Fatalf("cache restore: %+v, %v", got, err)
	}
}

func TestRestoreRejectsARepackedInstalledVersion(t *testing.T) {
	s, root := newVault(t)
	ctx := t.Context()
	m, raw, _ := restoreFixture(t, root, ProjectSource{Kind: "local-directory", Path: "vendor/steering"})
	sp := fixture(t, m.Packages[0].Version)
	entries := sp.entries(t)
	entries[0] = deflated(t, entries[0].name, entries[0].data)
	exactManifest, otherZIP := sp.manifest(t), zipOf(t, "", entries...)
	otherDigest := sum(otherZIP)
	if otherDigest == m.Packages[0].ArchiveSHA256 || sum(exactManifest) != m.Packages[0].PackageDigest {
		t.Fatal("fixture changed the wrong digest")
	}
	pkg, err := ReadPackage(otherZIP, otherDigest)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Install(ctx, s, pkg); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root, ".forgia/steering")
	if _, err := RestoreProject(ctx, s, RestoreRequest{}); vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("a receipt for a differently packed archive was accepted: %v", err)
	}
	if before != tree(t, root, ".forgia/steering") || !bytes.Equal(raw, read(t, root, ProjectManifestPath)) {
		t.Fatal("refusal changed the package or its selection")
	}
}

func TestRestoreDetectsAConcurrentManifestEdit(t *testing.T) {
	s, root := newVault(t)
	_, raw, archive := restoreFixture(t, root, ProjectSource{Kind: "github-release", Repository: defaultRepository})
	edited := append(append([]byte{}, raw...), []byte("\n# Changed while downloading.\n")...)
	fetch := func(_ context.Context, access SourceAccess, source ProjectSource, tag, asset string, limit int64) ([]byte, error) {
		target, err := sourceTarget(access, source, tag, asset)
		if err != nil {
			t.Fatal(err)
		}
		if target.asset.String() != "https://github.com/Forgia-Labs/forgia/releases/download/v1.0.0/board.zip" || limit != MaxArchiveBytes {
			t.Fatalf("unexpected asset request: %+v", target)
		}
		write(t, root, ProjectManifestPath, edited)
		return archive, nil
	}
	_, err := restoreProject(t.Context(), s, RestoreRequest{Access: SourceAccess{Network: true}}, fetch)
	if vault.CodeOf(err) != vault.CodeConflict || !bytes.Equal(edited, read(t, root, ProjectManifestPath)) {
		t.Fatalf("restore did not preserve the concurrent edit: %v", err)
	}
}

func TestRestoreBadArchivePreservesSelection(t *testing.T) {
	s, root := newVault(t)
	_, raw, _ := restoreFixture(t, root, ProjectSource{Kind: "local-directory", Path: "vendor/steering"})
	write(t, root, "vendor/steering/board.zip", []byte("damaged archive"))
	_, err := RestoreProject(t.Context(), s, RestoreRequest{})
	wantRule(t, err, "steering_archive_digest")
	if !bytes.Equal(raw, read(t, root, ProjectManifestPath)) {
		t.Fatal("a bad archive changed the active selection")
	}
}

func TestSteeringRemoteAuthorizationAndRedirects(t *testing.T) {
	firstParty := ProjectSource{Kind: "github-release", Repository: defaultRepository}
	thirdParty := ProjectSource{Kind: "github-release", Repository: "other/steering"}
	https := ProjectSource{Kind: "https-directory", URL: "https://steering.example/assets"}
	cases := []struct {
		name   string
		access SourceAccess
		source ProjectSource
		want   bool
	}{
		{"offline first-party", SourceAccess{}, firstParty, false},
		{"first-party", SourceAccess{Network: true}, firstParty, true},
		{"unauthorized repository", SourceAccess{Network: true}, thirdParty, false},
		{"authorized repository", SourceAccess{Network: true, AllowedOrigins: []string{"github.com/other/steering"}}, thirdParty, true},
		{"unauthorized HTTPS", SourceAccess{Network: true}, https, false},
		{"allow HTTPS", SourceAccess{Network: true, AllowedOrigins: []string{"https://steering.example"}}, https, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			target, err := sourceTarget(c.access, c.source, "v1.0.0", "board.zip")
			if (err == nil) != c.want {
				t.Fatalf("target: %+v, error: %v", target, err)
			}
		})
	}
	target, err := sourceTarget(SourceAccess{Network: true}, firstParty, "v1.0.0", "board.zip")
	if err != nil {
		t.Fatal(err)
	}
	for _, targetURL := range []string{
		"https://github.com/other/repo/releases/download/v1.0.0/board.zip",
		"https://release-assets.githubusercontent.com.invalid/signed",
		"http://release-assets.githubusercontent.com/signed",
		"https://release-assets.githubusercontent.com:8443/signed",
		"https://192.168.10.1/board.zip",
	} {
		req, err := http.NewRequest(http.MethodGet, targetURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := target.checkRedirect(req, nil); err == nil {
			t.Fatalf("allowed unexpected redirect %q", targetURL)
		}
	}
	req, err := http.NewRequest(http.MethodGet, "https://release-assets.githubusercontent.com/signed?q=sample", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Referer", target.asset.String())
	if err := target.checkRedirect(req, nil); err != nil || req.Header.Get("Referer") != "" {
		t.Fatalf("approved asset redirect: %v, %v", err, req.Header)
	}
	if err := target.checkRedirect(req, make([]*http.Request, 4)); err == nil {
		t.Fatal("an unbounded redirect was accepted")
	}
}

func TestSteeringRemoteAddressPolicy(t *testing.T) {
	refused := strings.Fields("127.0.0.1 10.1.1.1 169.254.169.254 100.64.0.1 192.0.2.1 224.1.1.1 ::1 ::ffff:127.0.0.1 fc00::1 fe80::1 2001:db8::1 2002:7f00:1::1 64:ff9b::a00:1")
	for _, raw := range refused {
		if publicAssetAddress(netip.MustParseAddr(raw)) {
			t.Errorf("permitted address %s", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !publicAssetAddress(netip.MustParseAddr(raw)) {
			t.Errorf("refused public address %s", raw)
		}
	}
}
