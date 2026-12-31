package planning

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-001, cases K-02, K-03, K-04 and K-06: the composed context of
// `forgia skill` in a managed vault. As for the MCP context, two properties
// are tested apart: the resolver's integrity read covers every indexed guide
// (K-06), and a content read happens once and only for a named guide, whose
// text alone reaches the composed context (K-02, K-03, K-06). Reads are
// recorded at the seam with their kind and, on Linux, counted by the kernel.

type fd017World struct {
	t     *testing.T
	root  string
	store *vault.Store
	reads *steeringtest.Reads
	opens *steeringtest.OpenCounter
	pkgs  []steeringtest.Package
}

func newFD017World(t *testing.T, pkgs ...steeringtest.Package) *fd017World {
	t.Helper()
	p := newProject(t)
	p.write(".forgia/architecture/system-context.yaml", "name: Managed\n")
	p.write(".forgia/contexts/billing.yaml", "name: billing\n")
	p.write("README.md", "# Project readme\n")
	w := &fd017World{t: t, root: p.root, reads: &steeringtest.Reads{}, pkgs: pkgs}
	w.store = steeringtest.ManagedVault(t, p.root, pkgs...)
	var files []string
	for _, pkg := range pkgs {
		for _, g := range pkg.Spec.Guides {
			files = append(files, filepath.Join(w.root, filepath.FromSlash(pkg.Path(g.ID))))
		}
	}
	w.opens = steeringtest.WatchOpens(t, files...)
	return w
}

func fd017TwoPackages(t *testing.T) (alpha, beta steeringtest.Package) {
	t.Helper()
	return steeringtest.Build(t, steeringtest.MarkedSpec("alpha-guides", "1.0.0", "one", "two")),
		steeringtest.Build(t, steeringtest.MarkedSpec("beta-guides", "2.1.0", "one", "two"))
}

func (w *fd017World) compose(m Method, guides ...string) (Composed, error) {
	w.t.Helper()
	mc := m.Context()
	mc.Guides = guides
	mc.GuideAccess = w.reads.Wrap(steering.ContextGuides{})
	return ComposeContext(context.Background(), w.store, mc)
}

func (w *fd017World) markersIn(text string) []string {
	out := []string{}
	for _, p := range w.pkgs {
		for _, g := range p.Spec.Guides {
			if m := steeringtest.Marker(p.Spec.ID, g.ID); strings.Contains(text, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// wantReads requires, for every guide, the recorded reads by kind and the
// kernel's count of opens (their sum).
func (w *fd017World) wantReads(calls int, named map[string]int) {
	w.t.Helper()
	var counts map[string]int
	if w.opens != nil {
		counts = w.opens.Counts()
	}
	for _, p := range w.pkgs {
		for _, g := range p.Spec.Guides {
			path, content := p.Path(g.ID), named[p.Ref(g.ID)]
			if got := w.reads.Count(steeringtest.Integrity, path); got != calls {
				w.t.Errorf("%s: %d integrity reads recorded, want %d", path, got, calls)
			}
			if got := w.reads.Count(steeringtest.Content, path); got != content {
				w.t.Errorf("%s: %d content reads recorded, want %d", path, got, content)
			}
			if got := counts[filepath.Join(w.root, filepath.FromSlash(path))]; counts != nil && got != calls+content {
				w.t.Errorf("%s: the kernel saw %d opens, want %d (one per integrity read, one per content read)", path, got, calls+content)
			}
		}
	}
}

// indexOf returns the index section of a composed text and its entries.
func indexOf(t *testing.T, text string) (section string, entries []map[string]any) {
	t.Helper()
	start := strings.Index(text, indexHeading+"\n")
	if start < 0 {
		t.Fatalf("no index section in:\n%s", text)
	}
	section = text[start:]
	if end := strings.Index(section, "\n\n## "); end >= 0 {
		section = section[:end]
	}
	for _, line := range strings.Split(section, "\n") {
		raw, ok := strings.CutPrefix(line, "- ")
		if !ok {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("index line %q: %v", line, err)
		}
		entries = append(entries, m)
	}
	return section, entries
}

// K-02: in a managed vault whose guides hold unique markers, every method
// gets the index section and no guide text; Inputs has no guide; only
// integrity reads happen. A leftover Dev Guide is neither listed nor opened
// and gives one notice that names the migration plan.
func TestFD017ComposeManagedListsTheIndexWithoutGuideText(t *testing.T) {
	// "watched": the leftover Dev Guide is readable and the kernel counts
	// every open below it (Linux). "unreadable": it has no permission bit at
	// all, so a listing or a read that is attempted fails (not as root).
	for _, mode := range []string{"watched", "unreadable"} {
		t.Run("leftover="+mode, func(t *testing.T) { fd017ComposeIndexOnly(t, mode) })
	}
}

func fd017ComposeIndexOnly(t *testing.T, mode string) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	dirs := []string{".forgia/dev-guide", ".forgia/dev-guide/principles", ".forgia/dev-guide/lang"}
	files := []string{".forgia/dev-guide/principles/solid.md", ".forgia/dev-guide/lang/go.md"}
	var paths []string
	for _, f := range files {
		steeringtest.WriteFile(t, w.root, f, []byte("DEV-GUIDE-MARKER\n"))
	}
	for _, rel := range append(slices.Clone(dirs), files...) {
		paths = append(paths, filepath.Join(w.root, filepath.FromSlash(rel)))
	}
	var devGuide *steeringtest.OpenCounter
	if mode == "watched" {
		devGuide = steeringtest.WatchOpens(t, paths...)
	} else {
		for i := len(paths) - 1; i >= 0; i-- {
			if err := os.Chmod(paths[i], 0); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			for _, p := range paths {
				_ = os.Chmod(p, 0o755)
			}
		})
	}

	var texts []string
	for i, m := range ShellMethods() {
		got, err := w.compose(m)
		if err != nil {
			t.Fatalf("%s: %v", m.Name, err)
		}
		texts = append(texts, got.Text)
		if found := w.markersIn(got.Text); len(found) != 0 || strings.Contains(got.Text, "DEV-GUIDE-MARKER") {
			t.Errorf("%s: guide text in the composed context: %v", m.Name, found)
		}
		for _, in := range got.Inputs {
			if strings.HasPrefix(in, contract.SteeringPrefix) || strings.HasPrefix(in, ".forgia/dev-guide") {
				t.Errorf("%s: Inputs lists %s", m.Name, in)
			}
		}
		wantInputs := []string{".forgia/constitution.md", ".forgia/guardrails/deny.toml"}
		if m.Architecture {
			wantInputs = append(wantInputs, ".forgia/architecture/system-context.yaml", ".forgia/contexts/billing.yaml")
		}
		if m.Overview {
			wantInputs = append(wantInputs, "README.md")
		}
		if !reflect.DeepEqual(got.Inputs, wantInputs) {
			t.Errorf("%s: Inputs %v, want %v", m.Name, got.Inputs, wantInputs)
		}
		if len(got.Notices) != 1 || !strings.Contains(got.Notices[0], "forgia migration plan") || len(got.Warnings) != 0 {
			t.Errorf("%s: notices %v warnings %v", m.Name, got.Notices, got.Warnings)
		}
		// the section sits after the deny policy and before any other input
		if !strings.Contains(got.Text, "forgia meta files.\n\n"+indexHeading+"\n") {
			t.Errorf("%s: the index section does not follow the guardrails:\n%.600s", m.Name, got.Text)
		}
		w.wantReads(i+1, nil)
	}
	if devGuide != nil {
		if got := devGuide.Counts(); len(got) != 0 {
			t.Errorf("entries below dev-guide were opened: %v", got)
		}
	}
	// the entries equal the resolved list of the FD-016 resolver, field by field
	list, err := steering.Resolve(context.Background(), w.store, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list.Documents)
	var want []map[string]any
	_ = json.Unmarshal(raw, &want)
	for _, d := range want {
		delete(d, "package_digest")
	}
	for _, text := range texts {
		section, entries := indexOf(t, text)
		if !reflect.DeepEqual(entries, want) || len(entries) != 4 {
			t.Fatalf("index entries\n got %v\nwant %v", entries, want)
		}
		if !strings.Contains(section, "Pins revision: "+list.PinsRevision+"\n") {
			t.Fatalf("the section lacks the pins revision:\n%s", section)
		}
	}
}

// K-02, empty selection: the section says so and names the pins revision.
func TestFD017ComposeManagedWithoutPackages(t *testing.T) {
	w := newFD017World(t)
	list, err := steering.Resolve(context.Background(), w.store, "")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := ShellMethodByName("fd-new")
	got, err := w.compose(m)
	if err != nil {
		t.Fatal(err)
	}
	section, entries := indexOf(t, got.Text)
	if len(entries) != 0 || section != indexHeading+"\nPins revision: "+list.PinsRevision+"\nNo guide is selected." || len(got.Notices) != 0 {
		t.Fatalf("section %q notices %v", section, got.Notices)
	}
}

// K-03: two named guides are included in the order named, after the index,
// and Inputs lists them; each is read for content exactly once.
func TestFD017ComposeIncludesNamedGuidesInOrder(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	m, _ := ShellMethodByName("fd-sdd")
	got, err := w.compose(m, beta.Ref("two"), alpha.Ref("one"))
	if err != nil {
		t.Fatal(err)
	}
	wantInputs := []string{".forgia/constitution.md", ".forgia/guardrails/deny.toml", beta.Path("two"), alpha.Path("one"),
		".forgia/architecture/system-context.yaml", ".forgia/contexts/billing.yaml"}
	if !reflect.DeepEqual(got.Inputs, wantInputs) {
		t.Fatalf("Inputs %v, want %v", got.Inputs, wantInputs)
	}
	first := "## " + beta.Path("two") + "\n# two\n\n" + steeringtest.Marker("beta-guides", "two") + "\n"
	second := "## " + alpha.Path("one") + "\n# one\n\n" + steeringtest.Marker("alpha-guides", "one") + "\n"
	index, i, j := strings.Index(got.Text, indexHeading), strings.Index(got.Text, first), strings.Index(got.Text, second)
	if index < 0 || i < index || j < i || j > strings.Index(got.Text, "## .forgia/architecture/system-context.yaml") {
		t.Fatalf("order of the sections (index %d, first %d, second %d):\n%s", index, i, j, got.Text)
	}
	if found := w.markersIn(got.Text); !slices.Equal(found, []string{steeringtest.Marker("alpha-guides", "one"), steeringtest.Marker("beta-guides", "two")}) {
		t.Fatalf("markers in the composed context: %v", found)
	}
	w.wantReads(1, map[string]int{beta.Ref("two"): 1, alpha.Ref("one"): 1})
}

// K-04: a guide named in an unmanaged vault, an unknown ref and a repeated
// ref are usage errors; nothing is read for content.
func TestFD017ComposeRefusesGuidesThatCannotBeNamed(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	m, _ := ShellMethodByName("fd-new")
	for name, guides := range map[string][]string{
		"unknown":   {"steering:alpha-guides@1.0.0#three"},
		"a path":    {alpha.Path("one")},
		"twice":     {alpha.Ref("one"), alpha.Ref("one")},
		"empty ref": {""},
		"too many":  slices.Repeat([]string{"x"}, steering.MaxContextGuides+1),
	} {
		got, err := w.compose(m, guides...)
		var usage *UsageError
		if !errors.As(err, &usage) || vault.CodeOf(err) != vault.CodeInvalidInput || got.Text != "" {
			t.Errorf("%s: want a usage error, got %v", name, err)
		}
		if err != nil && len(w.markersIn(err.Error())) != 0 {
			t.Errorf("%s: the error holds guide text: %v", name, err)
		}
	}
	if got := w.reads.Paths(steeringtest.Content); len(got) != 0 {
		t.Errorf("content reads behind refused compositions: %v", got)
	}

	unmanaged := fd017UnmanagedProject(t)
	mc := m.Context()
	mc.Guides = []string{alpha.Ref("one")}
	_, err := unmanaged.compose(mc)
	var usage *UsageError
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "managed vault") {
		t.Fatalf("a guide named in an unmanaged vault: %v", err)
	}
}

// K-06: a guide that was not named is modified on disk while another is
// named: the composition fails with the rule of the resolver. With intact
// guides and one named guide, only its marker is in the composed text and
// only it has a content read.
func TestFD017ComposeIntegrityAndExposure(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	m, _ := ShellMethodByName("fd-review")

	got, err := w.compose(m, alpha.Ref("two"))
	if err != nil {
		t.Fatal(err)
	}
	if found := w.markersIn(got.Text); !slices.Equal(found, []string{steeringtest.Marker("alpha-guides", "two")}) ||
		strings.Count(got.Text, steeringtest.Marker("alpha-guides", "two")) != 1 {
		t.Fatalf("markers in the composed context: %v", found)
	}
	w.wantReads(1, map[string]int{alpha.Ref("two"): 1})
	if paths := w.reads.Paths(steeringtest.Content); !slices.Equal(paths, []string{alpha.Path("two")}) {
		t.Fatalf("content reads: %v", paths)
	}

	// A fixed order: the second case runs with the damage of the first still
	// in place, so the resolver reports both guides.
	for _, tc := range []struct {
		name   string
		damage func(path string) error
	}{
		{"modified", func(path string) error { return os.WriteFile(path, []byte("# two\n\nchanged\n"), 0o644) }},
		{"removed", os.Remove},
	} {
		name, damage := tc.name, tc.damage
		w.reads.Reset()
		target := beta.Path("two")
		if name == "removed" {
			target = beta.Path("one")
		}
		if err := damage(filepath.Join(w.root, filepath.FromSlash(target))); err != nil {
			t.Fatal(err)
		}
		got, err := w.compose(m, alpha.Ref("two"))
		var pe *contract.PreconditionError
		named := false
		if errors.As(err, &pe) {
			for _, d := range pe.Details {
				named = named || d.Rule == "steering_modified" && d.Path == target
			}
		}
		if !named {
			t.Fatalf("%s: want steering_modified for %s, got %v", name, target, err)
		}
		if !strings.Contains(err.Error(), "steering_modified") || got.Text != "" || len(got.Inputs) != 0 {
			t.Fatalf("%s: the failure does not name the rule or returned a context: %v", name, err)
		}
		if found := w.markersIn(err.Error()); len(found) != 0 {
			t.Fatalf("%s: the error holds guide text: %v", name, found)
		}
		if paths := w.reads.Paths(steeringtest.Content); len(paths) != 0 {
			t.Fatalf("%s: content reads behind a failed resolve: %v", name, paths)
		}
	}
}

// A named guide that does not fit the per-file limit is an error and is not
// read for content; a guide whose bytes change between the integrity read and
// the content read is refused with the rule of the resolver.
func TestFD017ComposeNamedGuideLimitsAndRace(t *testing.T) {
	big := steeringtest.Build(t, steeringtest.Spec{ID: "large-guides", Version: "1.0.0", Guides: []steeringtest.Guide{
		{ID: "big", Title: "Big", Path: "guides/big.md", Body: strings.Repeat("x", MaxFileBytes+1)},
		{ID: "exact", Title: "Exact", Path: "guides/exact.md", Body: strings.Repeat("y", MaxFileBytes)},
	}})
	w := newFD017World(t, big)
	m, _ := ShellMethodByName("arch-init")
	if _, err := w.compose(m, big.Ref("big")); err == nil || !strings.Contains(err.Error(), "exceeds the 65536 byte limit") {
		t.Fatalf("a guide over the file limit: %v", err)
	}
	if n := w.reads.Count(steeringtest.Content, big.Path("big")); n != 0 {
		t.Fatalf("the guide that does not fit was read for content %d time(s)", n)
	}
	got, err := w.compose(m, big.Ref("exact"))
	if err != nil || !strings.Contains(got.Text, strings.Repeat("y", MaxFileBytes)) {
		t.Fatalf("a guide of exactly the file limit: %v", err)
	}

	// the bytes change after the resolver verified them
	mc := m.Context()
	mc.Guides = []string{big.Ref("exact")}
	mc.GuideAccess = steering.ContextGuides{ReadContent: func(ctx context.Context, s *vault.Store, rel string, max int64) (vault.Document, error) {
		if err := os.WriteFile(filepath.Join(w.root, filepath.FromSlash(rel)), []byte("LATE-CHANGE\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return s.ReadFile(ctx, rel, max)
	}}
	late, err := ComposeContext(context.Background(), w.store, mc)
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) || pe.Details[0].Rule != "steering_modified" || strings.Contains(late.Text, "LATE-CHANGE") {
		t.Fatalf("bytes changed after verification: %v", err)
	}
}
