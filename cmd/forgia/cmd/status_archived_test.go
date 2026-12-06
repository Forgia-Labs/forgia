package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/archive"
)

// captureStatus runs `forgia status` and returns what it printed on stdout.
func captureStatus(t *testing.T) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan string)
	go func() { b, _ := io.ReadAll(r); done <- string(b) }()
	runErr := runStatus(statusCmd, nil)
	os.Stdout = old
	_ = w.Close()
	out := <-done
	if runErr != nil {
		t.Fatalf("status: %v", runErr)
	}
	return out
}

func TestStatusArchivedLine(t *testing.T) {
	p := newArchProject(t)
	statusCmd.SetContext(t.Context())
	// no archive files: nothing is added
	plain := captureStatus(t)
	if strings.Contains(plain, "Archived") {
		t.Fatalf("a project without archive files prints %q", plain)
	}
	// 1 FD, 2 SDDs and 1 legacy FD with a second revision
	p.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "fd:"+aFD, "legacy-fd:"+aLeg1)
	p.write(".forgia/fd/"+aLeg1+".md", legacyDocCLI(aLeg1, "closed", "Changed body."))
	p.packJSON("legacy-fd:" + aLeg1)
	out := captureStatus(t)
	if !strings.Contains(out, "Archived: 1 FDs, 2 SDDs, 1 legacy FDs (5 item revisions)\n") || !strings.HasPrefix(out, plain[:20]) {
		t.Fatalf("status: %q", out)
	}
	if !strings.HasSuffix(out, "item revisions)\n") {
		t.Fatalf("the line is not last: %q", out)
	}
	// a corrupt catalog item never fails status
	id := archive.Identity{Kind: archive.KindLegacyFD, ID: aLeg1}
	it, err := archive.NewResolver(p.openStore(), archive.Kit{Schemas: mustSchemas(t)}).Item(t.Context(), "legacy-fd:"+aLeg1)
	if err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join(p.dir, filepath.FromSlash(archive.ItemRel(id, it.ItemRevision)))
	b, _ := os.ReadFile(rel)
	b[len(b)/2] ^= 0x20
	if err := os.WriteFile(rel, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if out := captureStatus(t); !strings.Contains(out, "Archived: unavailable (catalog_corrupt); run 'forgia archive verify'") {
		t.Fatalf("corrupt status: %q", out)
	}
}

func TestStatusArchivedAfterTheEmptyDashboard(t *testing.T) {
	p := newArchProject(t)
	statusCmd.SetContext(t.Context())
	p.packJSON("sdd:"+aFD+"/"+aSDD1, "sdd:"+aFD+"/"+aSDD2, "--prune")
	p.packJSON("fd:"+aFD, "legacy-fd:"+aLeg1, "legacy-fd:"+aLeg2, "legacy-fd:"+aLeg3, "--prune")
	if err := os.Remove(filepath.Join(p.dir, ".forgia/fd/"+aOpen+".md")); err != nil {
		t.Fatal(err)
	}
	out := captureStatus(t)
	if !strings.HasPrefix(out, "No Feature Designs found.\n") || !strings.HasSuffix(out, "Archived: 1 FDs, 2 SDDs, 3 legacy FDs (6 item revisions)\n") {
		t.Fatalf("status of an archive-only project: %q", out)
	}
}

func mustSchemas(t *testing.T) *archive.Schemas {
	t.Helper()
	sc, err := archiveSchemas()
	if err != nil {
		t.Fatal(err)
	}
	return sc
}
