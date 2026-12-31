// Package testfixture provides deterministic synthetic integration inputs.
package testfixture

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	SteeringPackageID  = "test-steering"
	SteeringVerifyPath = "guides/verification.md"
	SteeringVerifyID   = "verification"
)

type SteeringFixture struct {
	Archive       []byte
	ArchiveSHA256 string
	PackageDigest string
}

// SteeringPackage keeps the integration suite independent of registry
// availability and the separately distributed reference packages.
func SteeringPackage(t *testing.T, version, verifyGuide string) SteeringFixture {
	t.Helper()
	type entry struct {
		path, text string
	}
	files := []entry{
		{"guides/common.md", "# Work from the pinned contract.\n"},
		{"guides/build.md", "# Record the build result.\n"},
		{SteeringVerifyPath, verifyGuide},
		{"guides/review.md", "# Review the design.\n"},
		{"examples/run/logs/result.md", "# Example validation result\n"},
	}
	describe := func(file entry) map[string]any {
		return map[string]any{"path": file.path, "sha256": vault.Revision([]byte(file.text)), "size": len(file.text)}
	}
	guide := func(file entry, id, title string, phases, scopes []string) map[string]any {
		fields := describe(file)
		fields["id"], fields["title"] = id, title
		fields["phases"], fields["scopes"] = phases, scopes
		return fields
	}
	manifest, err := contract.CanonicalOf(map[string]any{
		"schema": steering.SchemaPackage, "id": SteeringPackageID, "version": version,
		"title": "Synthetic steering", "description": "Fixture for offline Forgia integration tests.", "license": "MIT",
		"scopes": []map[string]string{{"id": "bench", "title": "Verification"}, {"id": "build", "title": "Build"}, {"id": "review", "title": "Review"}},
		"documents": []map[string]any{
			guide(files[0], "common", "Common", []string{"design", "implement", "verify"}, []string{}),
			guide(files[1], "build", "Build", []string{"implement"}, []string{"build"}),
			guide(files[2], SteeringVerifyID, "Verification", []string{"verify"}, []string{"bench"}),
			guide(files[3], "review", "Review", []string{"design"}, []string{"review"}),
		},
		"examples": []map[string]any{describe(files[4])},
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest = append(manifest, '\n')
	files = append(files, entry{"steering.json", string(manifest)})
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, file := range files {
		dest, err := w.Create(file.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dest.Write([]byte(file.text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	return SteeringFixture{Archive: archive, ArchiveSHA256: vault.Revision(archive), PackageDigest: vault.Revision(manifest)}
}
