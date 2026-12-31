package vault

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
)

// FD-017 SDD-002, case R-10: the validation-only wrappers
// ValidateArchitectureContent and ValidateContextContent give, for the same
// bytes, the verdict and the error code of architecture_write and
// context_write (Artifacts.WriteArchitecture and Artifacts.WriteContext), and
// calling them leaves a vault without a lock file and without any new entry.
//
// The write methods run on a separate scratch vault: they take the lock and
// publish, which the wrappers never do.

// treeListing lists every entry below root with its type, permission bits,
// size and modification time (nanoseconds), plus the digest of regular files.
func treeListing(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		digest := "-"
		if fi.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			digest = Revision(data)
		}
		fmt.Fprintf(&b, "%s %s %d %d %s\n", rel, fi.Mode(), fi.Size(), fi.ModTime().UnixNano(), digest)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

const validContainersDoc = `containers:
  - name: api
    technology: Go
    description: Serves the reservation API.
    bounded_context: reservations
    ports: ["8080"]
    depends_on: []
`

// validArchitecture holds bytes that the write validation of each slot accepts.
var validArchitecture = map[string]string{
	"architecture/constraints.yaml":          "constraints:\n  - name: budget\n    type: budget\n    description: Fixed budget.\n    impact: Small team.\n",
	"architecture/containers.yaml":           validContainersDoc,
	"architecture/glossary.yaml":             "terms:\n  - term: reservation\n    meaning: A booked time slot.\n",
	"architecture/quality-attributes.yaml":   "attributes:\n  - name: latency\n    description: Response time.\n    target: p99 < 200ms\n    priority: high\n    rationale: Interactive use.\n",
	"architecture/system-context.yaml":       systemContextDoc,
	"architecture/technology-decisions.yaml": "decisions:\n  - id: TD-001\n    title: Go\n    status: accepted\n    date: 2026-01-01\n    context: One binary.\n    decision: Use Go.\n    alternatives: []\n    consequences: []\n",
}

// invalidArchitecture holds bytes that the write validation of each slot refuses.
var invalidArchitecture = map[string]string{
	"architecture/constraints.yaml":          "constraints: not-a-sequence\n",
	"architecture/containers.yaml":           "containers:\n  - name: 7\n",
	"architecture/glossary.yaml":             "words: []\n",
	"architecture/quality-attributes.yaml":   "attributes:\n  - name: a\n    name: b\n",
	"architecture/system-context.yaml":       "name: only a name\n",
	"architecture/technology-decisions.yaml": "- not\n- a mapping\n",
}

// sameVerdict requires that both errors are nil, or that both carry the same
// code and the same client message.
func sameVerdict(t *testing.T, what string, wrapper, write error) {
	t.Helper()
	if (wrapper == nil) != (write == nil) {
		t.Fatalf("%s: wrapper verdict %v, write verdict %v", what, wrapper, write)
	}
	if wrapper == nil {
		return
	}
	if CodeOf(wrapper) != CodeOf(write) {
		t.Fatalf("%s: wrapper code %s, write code %s", what, CodeOf(wrapper), CodeOf(write))
	}
	var we, re *Error
	if !errors.As(wrapper, &we) || !errors.As(write, &re) || we.Message != re.Message {
		t.Fatalf("%s: wrapper message %v, write message %v", what, wrapper, write)
	}
}

func TestValidationOnlyWrapperEqualsWriteValidation(t *testing.T) { // R-10
	ctx := context.Background()

	// The observed vault: the wrappers are called on bytes read from it.
	_, observed := initProject(t)
	for rel, content := range validArchitecture {
		if err := os.WriteFile(filepath.Join(observed, VaultDir, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(observed, VaultDir, "contexts", "reservations.yaml"), []byte(reservationsContext), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(observed, filepath.FromSlash(lockRel))
	if _, err := os.Lstat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the observed vault must start without a lock file: %v", err)
	}
	before := treeListing(t, observed)

	// The scratch vault: the real write methods run here.
	scratchStore, scratch := initProject(t)
	writer := NewArtifacts(scratchStore, forgia.VaultTemplateFS())
	currentRevision := func(rel string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(scratch, VaultDir, filepath.FromSlash(rel)))
		if errors.Is(err, fs.ErrNotExist) {
			return AbsentRevision
		}
		if err != nil {
			t.Fatal(err)
		}
		return Revision(data)
	}

	for _, rel := range ArchitecturePaths {
		// Valid bytes, as stored in the observed vault.
		stored, err := os.ReadFile(filepath.Join(observed, VaultDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		wrapperErr := ValidateArchitectureContent(rel, stored)
		_, writeErr := writer.WriteArchitecture(ctx, rel, string(stored), currentRevision(rel), string(ModeUpdate))
		sameVerdict(t, rel+" valid", wrapperErr, writeErr)
		if wrapperErr != nil {
			t.Fatalf("%s: valid bytes refused: %v", rel, wrapperErr)
		}

		// Invalid bytes.
		bad := invalidArchitecture[rel]
		wrapperErr = ValidateArchitectureContent(rel, []byte(bad))
		_, writeErr = writer.WriteArchitecture(ctx, rel, bad, currentRevision(rel), string(ModeUpdate))
		sameVerdict(t, rel+" invalid", wrapperErr, writeErr)
		if CodeOf(wrapperErr) != CodeInvalidInput {
			t.Fatalf("%s: invalid bytes: %v", rel, wrapperErr)
		}

		// Bytes that are not a document at all: empty, not UTF-8, NUL, oversize.
		for name, raw := range map[string]string{
			"empty": "", "not utf-8": "name: \xff\xfe\n", "nul": "name: a\x00b\n",
			"oversize": "# " + strings.Repeat("x", MaxArtifactBytes) + "\n",
		} {
			wrapperErr = ValidateArchitectureContent(rel, []byte(raw))
			_, writeErr = writer.WriteArchitecture(ctx, rel, raw, currentRevision(rel), string(ModeUpdate))
			sameVerdict(t, rel+" "+name, wrapperErr, writeErr)
			if wrapperErr == nil {
				t.Fatalf("%s %s: accepted", rel, name)
			}
		}
	}

	// A path that is not one of the six slots.
	for _, rel := range []string{"architecture/system.yaml", "architecture/contexts/a.yaml", "contexts/a.yaml", ""} {
		wrapperErr := ValidateArchitectureContent(rel, []byte(validContainersDoc))
		_, writeErr := writer.WriteArchitecture(ctx, rel, validContainersDoc, AbsentRevision, string(ModeInitialize))
		sameVerdict(t, "slot "+rel, wrapperErr, writeErr)
		if CodeOf(wrapperErr) != CodeInvalidInput {
			t.Fatalf("slot %q: %v", rel, wrapperErr)
		}
	}

	// Contexts: valid bytes, invalid bytes, a name that differs from the
	// document, and names that break the name rule.
	storedContext, err := os.ReadFile(filepath.Join(observed, VaultDir, "contexts", "reservations.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	contextCases := []struct {
		what, name, content string
		valid               bool
	}{
		{"valid", "reservations", string(storedContext), true},
		{"missing responsibilities", "billing", "name: billing\n", false},
		{"wrong field type", "billing", "name: billing\nresponsibilities: one\n", false},
		{"name differs from the document", "billing", string(storedContext), false},
		{"duplicate key", "billing", "name: billing\nname: billing\nresponsibilities: []\n", false},
		{"not utf-8", "billing", "name: billing\nresponsibilities: [\"\xff\"]\n", false},
		{"empty", "billing", "", false},
		{"bad name: upper case", "Billing", "name: Billing\nresponsibilities: []\n", false},
		{"bad name: underscore", "_template", "name: _template\nresponsibilities: []\n", false},
		{"bad name: path", "a/b", "name: a/b\nresponsibilities: []\n", false},
		{"bad name: empty", "", "name: \"\"\nresponsibilities: []\n", false},
		{"bad name: too long", strings.Repeat("a", 81), "name: x\nresponsibilities: []\n", false},
	}
	for _, tc := range contextCases {
		wrapperErr := ValidateContextContent(tc.name, []byte(tc.content))
		_, writeErr := writer.WriteContext(ctx, tc.name, tc.content, AbsentRevision, string(ModeInitialize))
		sameVerdict(t, "context "+tc.what, wrapperErr, writeErr)
		if (wrapperErr == nil) != tc.valid {
			t.Fatalf("context %s: verdict %v, want valid %v", tc.what, wrapperErr, tc.valid)
		}
		if !tc.valid && CodeOf(wrapperErr) != CodeInvalidInput {
			t.Fatalf("context %s: code %s", tc.what, CodeOf(wrapperErr))
		}
	}

	// The wrappers touched nothing: the observed vault has the same entries,
	// modes, sizes, times and bytes, and still no lock file.
	if after := treeListing(t, observed); after != before {
		t.Fatalf("the wrapper calls changed the observed vault:\n--- before\n%s--- after\n%s", before, after)
	}
	if _, err := os.Lstat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a lock file exists in the observed vault after the wrapper calls: %v", err)
	}
	// The scratch vault shows that the comparison ran the real write path: it
	// took the lock there.
	if _, err := os.Lstat(filepath.Join(scratch, filepath.FromSlash(lockRel))); err != nil {
		t.Fatalf("the write methods did not run on the scratch vault: %v", err)
	}
}
