package vault

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
)

const reservationsContext = `# Reservations bounded context
name: reservations
responsibilities:
  - accept and cancel equipment reservations
interfaces:
  - with: api
    protocol: http
    contract: openapi/reservations.yaml
    direction: inbound
x_owner: platform-team # unknown extension field
`

const systemContextDoc = `# C4 level 1
name: Equipment Reservation Service
description: Lets staff reserve shared lab equipment.
actors:
  - name: Staff member
    type: person
    description: Reserves equipment
    interactions:
      - target: api
        protocol: http
        description: creates reservations
x_extension:
  keep: me
`

func newArtifacts(t *testing.T) (*Artifacts, *Store, string) {
	t.Helper()
	s, root := initProject(t)
	return NewArtifacts(s, forgia.VaultTemplateFS()), s, root
}

// contentSnapshot is snapshot without the lock file, which any locked attempt
// (even a refused one) legitimately creates once.
func contentSnapshot(t *testing.T, root string) string {
	t.Helper()
	var keep []string
	for _, l := range strings.Split(snapshot(t, root), "\n") {
		if !strings.Contains(l, ".authoring.lock") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func readArch(t *testing.T, a *Artifacts) map[string]Artifact {
	t.Helper()
	set, err := a.Architecture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Artifact{}
	for _, art := range set.Artifacts {
		out[art.Path] = art
	}
	return out
}

func TestArchitectureReadIsFixedOrderTemplateState(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	set, err := a.Architecture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, art := range set.Artifacts {
		got = append(got, art.Path)
		if art.State != StateTemplate || art.Revision != fileRevision(t, filepath.Join(root, ".forgia", art.Path)) {
			t.Errorf("%s: state %s revision %s", art.Path, art.State, art.Revision)
		}
	}
	if strings.Join(got, ",") != strings.Join(ArchitecturePaths, ",") || len(got) != 6 {
		t.Fatalf("order: %v", got)
	}
	if set.Conflict || len(set.Legacy) != 0 || set.Legacy == nil {
		t.Fatalf("legacy: %+v", set)
	}
}

func fileRevision(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return Revision(b)
}

func TestMissingSlotAndExactTemplateEquality(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	path := filepath.Join(root, ".forgia/architecture/glossary.yaml")
	tmpl, _ := os.ReadFile(path)
	// A near-template (one added byte) is authored, not template.
	if err := os.WriteFile(path, append(tmpl, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readArch(t, a)["architecture/glossary.yaml"]; got.State != StateAuthored {
		t.Fatalf("near-template state %s", got.State)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got := readArch(t, a)["architecture/glossary.yaml"]
	if got.State != StateMissing || got.Content != "" || got.Revision != "absent" {
		t.Fatalf("missing slot: %+v", got)
	}
	set, err := a.Contexts(ctx, "reservations")
	if err != nil || len(set.Artifacts) != 1 || set.Artifacts[0].State != StateMissing || set.Artifacts[0].Path != "contexts/reservations.yaml" {
		t.Fatalf("missing context: %+v %v", set, err)
	}
}

func TestInitializeAuthoredUpdateAndStaleRevisions(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	rel := "architecture/system-context.yaml"
	file := filepath.Join(root, ".forgia", rel)
	tmplRev := fileRevision(t, file)

	// Stale/wrong revision on a template: no write.
	_, err := a.WriteArchitecture(ctx, rel, systemContextDoc, strings.Repeat("0", 64), "initialize")
	wantCode(t, err, CodeConflict)
	if fileRevision(t, file) != tmplRev {
		t.Fatal("stale initialize wrote")
	}
	_, err = a.WriteArchitecture(ctx, rel, systemContextDoc, "absent", "initialize")
	wantCode(t, err, CodeConflict)

	res, err := a.WriteArchitecture(ctx, rel, systemContextDoc, tmplRev, "initialize")
	if err != nil || res.Created || res.Path != rel {
		t.Fatalf("initialize over template: %+v %v", res, err)
	}
	disk, _ := os.ReadFile(file)
	if string(disk) != systemContextDoc || res.Revision != Revision(disk) {
		t.Fatal("bytes (comments, extension fields) were not preserved exactly")
	}

	// Initialize can never overwrite authored content, even with the right revision.
	_, err = a.WriteArchitecture(ctx, rel, strings.Replace(systemContextDoc, "Equipment", "Other", 1), res.Revision, "initialize")
	wantCode(t, err, CodeConflict)
	if fileRevision(t, file) != res.Revision {
		t.Fatal("initialize overwrote authored content")
	}

	upd := strings.Replace(systemContextDoc, "Equipment Reservation Service", "Lab Booking", 1)
	res2, err := a.WriteArchitecture(ctx, rel, upd, res.Revision, "update")
	if err != nil || res2.Created || res2.Revision == res.Revision {
		t.Fatalf("update: %+v %v", res2, err)
	}
	// The previous revision is now stale.
	_, err = a.WriteArchitecture(ctx, rel, systemContextDoc, res.Revision, "update")
	wantCode(t, err, CodeConflict)
	if got := readArch(t, a)[rel]; got.Content != upd || got.State != StateAuthored || got.Revision != res2.Revision {
		t.Fatalf("readback: %+v", got)
	}
}

func TestContextCreateAbsentAndModes(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	res, err := a.WriteContext(ctx, "reservations", reservationsContext, "absent", "initialize")
	if err != nil || !res.Created || res.Path != "contexts/reservations.yaml" {
		t.Fatalf("create: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, ".forgia/contexts/reservations.yaml")); string(b) != reservationsContext {
		t.Fatal("context bytes differ")
	}
	_, err = a.WriteContext(ctx, "reservations", reservationsContext, "absent", "initialize")
	wantCode(t, err, CodeConflict) // already exists: "absent" is stale
	// update may also create when the caller proves absence.
	if res, err := a.WriteContext(ctx, "billing", strings.Replace(reservationsContext, "reservations", "billing", 1), "absent", "update"); err != nil || !res.Created {
		t.Fatalf("update create: %+v %v", res, err)
	}
	set, err := a.Contexts(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, art := range set.Artifacts {
		names = append(names, art.Path)
	}
	if strings.Join(names, ",") != "contexts/billing.yaml,contexts/reservations.yaml" { // no _template.yaml
		t.Fatalf("list: %v", names)
	}
}

func TestValidationRejectsBadContentWithoutWriting(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	rel := "architecture/containers.yaml"
	file := filepath.Join(root, ".forgia", rel)
	before := fileRevision(t, file)
	rev := before
	cases := map[string]string{
		"duplicate key":        "containers: []\ncontainers: []\n",
		"nested duplicate":     "containers:\n  - name: a\n    name: b\n",
		"not a mapping":        "- a\n- b\n",
		"scalar":               "just text\n",
		"two documents":        "containers: []\n---\ncontainers: []\n",
		"missing required":     "other: 1\n",
		"wrong root type":      "containers: nope\n",
		"element not mapping":  "containers:\n  - plain\n",
		"known field type":     "containers:\n  - name: 5\n",
		"known list type":      "containers:\n  - name: a\n    depends_on: db\n",
		"null known field":     "containers:\n  - name:\n",
		"invalid YAML":         "containers: [\n",
		"empty":                "",
		"comment only":         "# nothing\n",
		"NUL":                  "containers: []\n\x00",
		"invalid UTF-8":        "containers: []\n# \xff\n",
		"oversize":             "containers: []\n# " + strings.Repeat("x", MaxArtifactBytes) + "\n",
		"alias to missing key": "containers: *nope\n",
	}
	for name, content := range cases {
		_, err := a.WriteArchitecture(ctx, rel, content, rev, "update")
		wantCode(t, err, CodeInvalidInput)
		if fileRevision(t, file) != before {
			t.Fatalf("%s: file changed", name)
		}
	}
	ok := "containers:\n  - name: api\n    ports: [8080]\n    depends_on: [db]\n"
	if _, err := a.WriteArchitecture(ctx, rel, ok, rev, "update"); err != nil {
		t.Fatalf("valid containers rejected: %v", err)
	}
}

func TestPathAndNameAndModeEnums(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	snap := contentSnapshot(t, root)
	valid := "terms:\n  - term: a\n    meaning: b\n"
	for _, p := range []string{
		"architecture/system.yaml", "architecture/../constitution.md", "../x.yaml", "/etc/passwd",
		"architecture/glossary.yml", "architecture/Glossary.yaml", ".forgia/architecture/glossary.yaml",
		"contexts/a.yaml", "architecture/contexts/a.yaml", "architecture/glossary.yaml/", "",
	} {
		_, err := a.WriteArchitecture(ctx, p, valid, "absent", "update")
		wantCode(t, err, CodeInvalidInput)
	}
	for _, n := range []string{"", "_template", "Upper", "a_b", "a--b", "-a", "a-", "1a", "a/b", "../a", "a.yaml", strings.Repeat("a", 81)} {
		_, err := a.WriteContext(ctx, n, "name: x\nresponsibilities: []\n", "absent", "initialize")
		wantCode(t, err, CodeInvalidInput)
		_, err = a.Contexts(ctx, n)
		if n != "" {
			wantCode(t, err, CodeInvalidInput)
		}
	}
	if _, err := a.WriteContext(ctx, strings.Repeat("a", 80), "name: "+strings.Repeat("a", 80)+"\nresponsibilities: []\n", "absent", "initialize"); err != nil {
		t.Fatalf("80-character name rejected: %v", err)
	}
	_ = os.Remove(filepath.Join(root, ".forgia/contexts/"+strings.Repeat("a", 80)+".yaml"))
	for _, mode := range []string{"", "Initialize", "replace", "delete"} {
		_, err := a.WriteArchitecture(ctx, "architecture/glossary.yaml", valid, fileRevision(t, filepath.Join(root, ".forgia/architecture/glossary.yaml")), mode)
		wantCode(t, err, CodeInvalidInput)
	}
	for _, rev := range []string{"", "ABSENT", "abc", strings.Repeat("A", 64)} {
		_, err := a.WriteArchitecture(ctx, "architecture/glossary.yaml", valid, rev, "update")
		wantCode(t, err, CodeInvalidInput)
	}
	// Name mismatch between the requested context and the YAML.
	_, err := a.WriteContext(ctx, "billing", "name: reservations\nresponsibilities: []\n", "absent", "initialize")
	wantCode(t, err, CodeInvalidInput)
	_, err = a.WriteContext(ctx, "billing", "name: billing\n", "absent", "initialize")
	wantCode(t, err, CodeInvalidInput) // responsibilities required
	_, err = a.WriteContext(ctx, "billing", "name: billing\nresponsibilities: []\nstatus:\n  reviewed: yes-please\n", "absent", "initialize")
	wantCode(t, err, CodeInvalidInput)
	if contentSnapshot(t, root) != snap {
		t.Fatal("refused requests changed files")
	}
}

func TestLegacyDataBlocksWritesAndIsPreserved(t *testing.T) {
	t.Parallel()
	a, s, root := newArtifacts(t)
	ctx := context.Background()
	legacy := filepath.Join(root, ".forgia/architecture/system.yaml")
	if err := os.WriteFile(legacy, []byte("system_context:\n  name: Old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, err := a.Architecture(ctx)
	if err != nil || !set.Conflict || len(set.Legacy) != 1 || set.Legacy[0].Path != "architecture/system.yaml" ||
		set.Legacy[0].Revision != fileRevision(t, legacy) {
		t.Fatalf("legacy read: %+v %v", set, err)
	}
	before := contentSnapshot(t, root)
	rev := fileRevision(t, filepath.Join(root, ".forgia/architecture/glossary.yaml"))
	_, err = a.WriteArchitecture(ctx, "architecture/glossary.yaml", "terms: []\n", rev, "initialize")
	wantCode(t, err, CodeConflict)
	_, err = a.WriteContext(ctx, "reservations", reservationsContext, "absent", "initialize")
	wantCode(t, err, CodeConflict)
	if contentSnapshot(t, root) != before {
		t.Fatal("legacy conflict changed files")
	}
	if cs, err := a.Contexts(ctx, ""); err != nil || !cs.Conflict {
		t.Fatalf("contexts read must report the conflict: %+v %v", cs, err)
	}
	_ = s

	// Legacy contexts directory entries are reported by path and revision.
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".forgia/architecture/contexts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".forgia/architecture/contexts/old.yaml"), []byte("name: old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, err = a.Architecture(ctx)
	if err != nil || !set.Conflict || len(set.Legacy) != 1 || set.Legacy[0].Path != "architecture/contexts/old.yaml" {
		t.Fatalf("legacy contexts: %+v %v", set, err)
	}
	// An empty legacy file carries no authored data: reported, not blocking.
	if err := os.WriteFile(filepath.Join(root, ".forgia/architecture/contexts/old.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	set, err = a.Architecture(ctx)
	if err != nil || set.Conflict || len(set.Legacy) != 1 {
		t.Fatalf("empty legacy: %+v %v", set, err)
	}
}

func TestLegacyUnreadableOrDeniedIsAnErrorNotAbsence(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(root, ".forgia/architecture/system.yaml"), []byte("x: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(root, ".forgia/guardrails/deny.toml")
	if err := os.WriteFile(policy, []byte("[read]\npatterns = [\".forgia/architecture/system.yaml\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := a.Architecture(ctx)
	wantCode(t, err, CodePolicyDenied)
	_, err = a.WriteArchitecture(ctx, "architecture/glossary.yaml", "terms: []\n", fileRevision(t, filepath.Join(root, ".forgia/architecture/glossary.yaml")), "update")
	wantCode(t, err, CodePolicyDenied)

	// A directory where the legacy file would be, and a symlink inside contexts/.
	if err := os.WriteFile(policy, []byte("# empty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, ".forgia/architecture/system.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".forgia/architecture/contexts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "outside"), filepath.Join(root, ".forgia/architecture/contexts/link.yaml")); err != nil {
		t.Fatal(err)
	}
	_, err = a.Architecture(ctx)
	wantCode(t, err, CodeUnsupportedFormat)
}

func TestDeniedWriteAndSymlinkTargetsAreRejected(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	rel := "architecture/constraints.yaml"
	file := filepath.Join(root, ".forgia", rel)
	rev := fileRevision(t, file)
	policy := filepath.Join(root, ".forgia/guardrails/deny.toml")

	for name, pol := range map[string]string{
		"write denied":     "[write]\npatterns = [\".forgia/architecture/*.yaml\"]\n",
		"read denied":      "[read]\npatterns = [\".forgia/architecture/constraints.yaml\"]\n",
		"context denied":   "[write]\npatterns = [\".forgia/contexts/*\"]\n",
		"malformed policy": "[read\n",
	} {
		if err := os.WriteFile(policy, []byte(pol), 0o644); err != nil {
			t.Fatal(err)
		}
		before := contentSnapshot(t, root)
		_, err := a.WriteArchitecture(ctx, rel, "constraints: []\n", rev, "update")
		if name == "context denied" {
			if err != nil {
				t.Fatalf("%s: unrelated write blocked: %v", name, err)
			}
			rev = fileRevision(t, file)
			_, err = a.WriteContext(ctx, "reservations", reservationsContext, "absent", "initialize")
			wantCode(t, err, CodePolicyDenied)
			continue
		}
		if err == nil || (CodeOf(err) != CodePolicyDenied && CodeOf(err) != CodeInvalidPolicy) {
			t.Fatalf("%s: got %v", name, err)
		}
		if contentSnapshot(t, root) != before {
			t.Fatalf("%s: denied write changed files", name)
		}
	}
	if err := os.WriteFile(policy, []byte("# empty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlink target: the slot becomes a link to a file outside the vault.
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	if err := os.WriteFile(outside, []byte("constraints: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	_, err := a.WriteArchitecture(ctx, rel, "constraints: []\n# changed\n", "absent", "update")
	if err == nil {
		t.Fatal("write through symlink accepted")
	}
	if b, _ := os.ReadFile(outside); string(b) != "constraints: []\n" {
		t.Fatal("symlink target was modified")
	}
	if _, err := a.Architecture(ctx); err == nil {
		t.Fatal("read through symlink accepted")
	}
	// A symlinked contexts directory is rejected too.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, ".forgia/contexts"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "moved"), filepath.Join(root, ".forgia/contexts")); err != nil {
		t.Fatal(err)
	}
	_, err = a.WriteContext(ctx, "reservations", reservationsContext, "absent", "initialize")
	wantCode(t, err, CodeConflict)
	if _, err := os.Stat(filepath.Join(root, "moved/reservations.yaml")); err == nil {
		t.Fatal("context written through directory symlink")
	}
}

func TestRequiresVaultAndUnicodeContent(t *testing.T) {
	t.Parallel()
	s, _ := newProject(t)
	a := NewArtifacts(s, forgia.VaultTemplateFS())
	_, err := a.WriteArchitecture(context.Background(), "architecture/glossary.yaml", "terms: []\n", "absent", "initialize")
	wantCode(t, err, CodeNotInitialized)

	a2, _, root := newArtifacts(t)
	uni := "terms:\n  - term: prenotazione\n    meaning: \"Riserva di un’attrezzatura 日本語 🚀\"   \n"
	rev := fileRevision(t, filepath.Join(root, ".forgia/architecture/glossary.yaml"))
	res, err := a2.WriteArchitecture(context.Background(), "architecture/glossary.yaml", uni, rev, "initialize")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, ".forgia/architecture/glossary.yaml")); string(b) != uni || res.Revision != Revision(b) {
		t.Fatal("unicode/trailing whitespace not preserved")
	}
}

func TestAliasExpansionIsBoundedButBenignAliasesWork(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	rel := "architecture/system-context.yaml"
	file := filepath.Join(root, ".forgia", rel)
	rev := fileRevision(t, file)

	// Benign: one shared interaction list reused by a few actors.
	benign := "name: S\ndescription: d\nx_shared: &i\n  - {target: api, protocol: http, description: d}\nactors:\n" +
		"  - {name: a, interactions: *i}\n  - {name: b, interactions: *i}\n"
	res, err := a.WriteArchitecture(ctx, rel, benign, rev, "initialize")
	if err != nil {
		t.Fatalf("benign aliases rejected: %v", err)
	}

	// Hostile: 600 shared interactions referenced by 300 actors = 180k validated values.
	var b strings.Builder
	b.WriteString("name: S\ndescription: d\nx_shared: &i\n")
	for i := 0; i < 600; i++ {
		b.WriteString("  - {target: t, protocol: p, description: d}\n")
	}
	b.WriteString("actors:\n")
	for i := 0; i < 300; i++ {
		b.WriteString("  - {name: a, interactions: *i}\n")
	}
	before := contentSnapshot(t, root)
	start := time.Now()
	_, err = a.WriteArchitecture(ctx, rel, b.String(), res.Revision, "update")
	wantCode(t, err, CodeInvalidInput)
	if !strings.Contains(err.Error(), "alias reuse") {
		t.Fatalf("unexpected rejection reason: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("bounded rejection took %v", d)
	}
	if contentSnapshot(t, root) != before {
		t.Fatal("rejected content changed files")
	}
}

func TestMergeKeysCannotBypassKnownFieldTypes(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	rel := "architecture/containers.yaml"
	file := filepath.Join(root, ".forgia", rel)
	rev := fileRevision(t, file)
	for name, doc := range map[string]string{
		"typed bypass":   "x: &bad {name: 42}\ncontainers:\n  - {<<: *bad}\n",
		"valid merge":    "x: &ok {name: api}\ncontainers:\n  - {<<: *ok}\n",
		"extension only": "x_ext:\n  <<: {a: 1}\ncontainers: []\n",
	} {
		_, err := a.WriteArchitecture(ctx, rel, doc, rev, "update")
		wantCode(t, err, CodeInvalidInput)
		if !strings.Contains(err.Error(), "merge keys") {
			t.Errorf("%s: %v", name, err)
		}
		if fileRevision(t, file) != rev {
			t.Fatalf("%s: file changed", name)
		}
	}
}

func TestCorruptLegacyIsAnErrorValidUnfamiliarLegacyIsConflict(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	legacy := filepath.Join(root, ".forgia/architecture/system.yaml")
	glossary := ".forgia/architecture/glossary.yaml"
	for name, data := range map[string]string{
		"unterminated flow": "broken: [unfinished",
		"invalid UTF-8":     "name: \xff\xfe\n",
		"bad second doc":    "a: 1\n---\n: : [\n",
		"tab indentation":   "a:\n\t- b\n",
	} {
		if err := os.WriteFile(legacy, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		before := contentSnapshot(t, root)
		_, err := a.Architecture(ctx)
		wantCode(t, err, CodeUnsupportedFormat)
		_, err = a.Contexts(ctx, "")
		wantCode(t, err, CodeUnsupportedFormat)
		_, err = a.WriteArchitecture(ctx, "architecture/glossary.yaml", "terms: []\n", fileRevision(t, filepath.Join(root, glossary)), "update")
		wantCode(t, err, CodeUnsupportedFormat)
		if contentSnapshot(t, root) != before {
			t.Fatalf("%s: bytes changed", name)
		}
	}
	// Valid but unfamiliar legacy YAML (any shape) remains a conflict, not an error.
	if err := os.WriteFile(legacy, []byte("- just\n- a list\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, err := a.Architecture(ctx)
	if err != nil || !set.Conflict || len(set.Legacy) != 1 {
		t.Fatalf("valid unfamiliar legacy: %+v %v", set, err)
	}
}

// A wide shared mapping (many unknown keys) reused by many actors costs one key
// scan per reference even though few shape entries are visited.
func TestWideMappingReuseIsBounded(t *testing.T) {
	t.Parallel()
	a, _, root := newArtifacts(t)
	ctx := context.Background()
	rel := "architecture/system-context.yaml"
	rev := fileRevision(t, filepath.Join(root, ".forgia", rel))

	build := func(keys, refs int) string {
		var b strings.Builder
		b.WriteString("name: S\ndescription: d\nx_wide: &w\n  name: actor\n")
		for i := 0; i < keys; i++ {
			fmt.Fprintf(&b, "  k%d: v\n", i)
		}
		b.WriteString("actors:\n")
		for i := 0; i < refs; i++ {
			b.WriteString("  - *w\n")
		}
		return b.String()
	}
	before := contentSnapshot(t, root)
	_, err := a.WriteArchitecture(ctx, rel, build(1000, 200), rev, "initialize") // ~200k key scans
	wantCode(t, err, CodeInvalidInput)
	if !strings.Contains(err.Error(), "alias reuse") {
		t.Fatalf("unexpected reason: %v", err)
	}
	if contentSnapshot(t, root) != before {
		t.Fatal("rejected content changed files")
	}
	// Benign: wide unknown extension without heavy reuse, and modest reuse.
	if _, err := a.WriteArchitecture(ctx, rel, build(1000, 5), rev, "initialize"); err != nil {
		t.Fatalf("benign wide extension rejected: %v", err)
	}
}
