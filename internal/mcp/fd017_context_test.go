package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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

// FD-017 SDD-001, cases C-02 to C-12: authoring_context in a managed vault.
//
// Two properties are tested apart. Integrity (C-06, C-11): the resolver
// hashes every indexed guide, and a guide that changed fails the call.
// No exposure (C-04, C-12): the bytes of a guide are read for content once and
// only when the caller named it, and no byte of another guide is returned or
// logged. Reads are recorded twice: at the seam (steeringtest.Reads, with the
// kind of each read) and, on Linux, by the kernel's count of opens of every
// guide file, which a read that bypassed the seam could not avoid.

// fd017World is a managed vault with an authoring provider whose guide
// access is recorded.
type fd017World struct {
	t     *testing.T
	root  string
	store *vault.Store
	p     *VaultProvider
	reads *steeringtest.Reads
	opens *steeringtest.OpenCounter
	pkgs  []steeringtest.Package
	logs  *bytes.Buffer
}

// newFD017World builds the vault (templates, architecture and contexts of the
// base fixture, no Dev Guide), activates pkgs and captures the log output.
func newFD017World(t *testing.T, pkgs ...steeringtest.Package) *fd017World {
	t.Helper()
	root := t.TempDir()
	fd017UnmanagedVault(t, root)
	if err := os.RemoveAll(filepath.Join(root, ".forgia", "dev-guide")); err != nil {
		t.Fatal(err)
	}
	w := &fd017World{t: t, root: root, reads: &steeringtest.Reads{}, pkgs: pkgs, logs: &bytes.Buffer{}}
	w.store = steeringtest.ManagedVault(t, root, pkgs...)
	w.p = NewVaultProvider(w.store, ModeAuthoring, nil, WithGuideIndex(steering.View{}))
	w.p.guides = w.reads.Wrap(w.p.guides)
	var files []string
	for _, p := range pkgs {
		for _, g := range p.Spec.Guides {
			files = append(files, filepath.Join(root, filepath.FromSlash(p.Path(g.ID))))
		}
	}
	w.opens = steeringtest.WatchOpens(t, files...)
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(w.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return w
}

func fd017TwoPackages(t *testing.T) (alpha, beta steeringtest.Package) {
	t.Helper()
	return steeringtest.Build(t, steeringtest.MarkedSpec("alpha-guides", "1.0.0", "one", "two")),
		steeringtest.Build(t, steeringtest.MarkedSpec("beta-guides", "2.1.0", "one", "two"))
}

// text calls authoring_context and returns the exact serialized result.
func (w *fd017World) text(args map[string]any) (string, bool) {
	w.t.Helper()
	res, err := w.p.Call(context.Background(), "authoring_context", args)
	if err != nil {
		w.t.Fatalf("protocol-level error: %v", err)
	}
	env := res.(map[string]any)
	isErr, _ := env["isError"].(bool)
	return env["content"].([]map[string]any)[0]["text"].(string), isErr
}

func (w *fd017World) ok(args map[string]any) map[string]any {
	w.t.Helper()
	return mustOK(w.t, call(w.t, w.p, "authoring_context", args))
}

// opened returns how often the kernel saw the guide file opened, or -1 where
// that count is not available.
func (w *fd017World) opened(p steeringtest.Package, guide string) int {
	if w.opens == nil {
		return -1
	}
	return w.opens.Counts()[filepath.Join(w.root, filepath.FromSlash(p.Path(guide)))]
}

// wantReads requires, for every guide, the recorded integrity and content
// reads, and the kernel's count of opens (their sum).
func (w *fd017World) wantReads(calls int, named map[string]int) {
	w.t.Helper()
	for _, p := range w.pkgs {
		for _, g := range p.Spec.Guides {
			path, content := p.Path(g.ID), named[p.Ref(g.ID)]
			if got := w.reads.Count(steeringtest.Integrity, path); got != calls {
				w.t.Errorf("%s: %d integrity reads recorded, want %d", path, got, calls)
			}
			if got := w.reads.Count(steeringtest.Content, path); got != content {
				w.t.Errorf("%s: %d content reads recorded, want %d", path, got, content)
			}
			if got := w.opened(p, g.ID); got >= 0 && got != calls+content {
				w.t.Errorf("%s: the kernel saw %d opens, want %d (one per integrity read, one per content read)", path, got, calls+content)
			}
		}
	}
}

func docPaths(r map[string]any) []string {
	out := []string{}
	for _, d := range r["documents"].([]any) {
		out = append(out, d.(map[string]any)["path"].(string))
	}
	return out
}

func steeringMember(t *testing.T, r map[string]any) (string, []any) {
	t.Helper()
	st, ok := r["steering"].(map[string]any)
	if !ok || len(st) != 2 {
		t.Fatalf("steering member: %v", r["steering"])
	}
	guides, ok := st["guides"].([]any)
	if !ok {
		t.Fatalf("steering.guides is not an array: %v", st["guides"])
	}
	return st["pins_revision"].(string), guides
}

// markersIn returns the guide markers that text holds.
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

var fd017Kinds = []string{"architecture", "fd", "sdd", "contract"}

// C-02 and C-08: a managed vault without packages, with and without a
// leftover Dev Guide. Nothing below dev-guide is listed, read or even opened;
// the index is empty and carries the pins revision of `steering resolve`; a
// leftover Dev Guide gives exactly one warning that names the migration plan.
func TestFD017ContextManagedWithoutPackages(t *testing.T) {
	// "watched": the Dev Guide is readable and the kernel counts every open
	// below it (Linux). "unreadable": it has no permission bit at all, so a
	// listing or a read that is attempted fails the call (not as root).
	for _, mode := range []string{"none", "watched", "unreadable"} {
		t.Run("leftover="+mode, func(t *testing.T) {
			w := newFD017World(t)
			leftover := mode != "none"
			var watched *steeringtest.OpenCounter
			if leftover {
				dirs := []string{".forgia/dev-guide", ".forgia/dev-guide/principles", ".forgia/dev-guide/lang"}
				files := []string{".forgia/dev-guide/top.md", ".forgia/dev-guide/principles/solid.md", ".forgia/dev-guide/lang/go.md"}
				for _, f := range files {
					write(t, w.root, f, "DEV-GUIDE-MARKER\n")
				}
				var paths []string
				for _, rel := range append(slices.Clone(dirs), files...) {
					paths = append(paths, filepath.Join(w.root, filepath.FromSlash(rel)))
				}
				if mode == "watched" {
					watched = steeringtest.WatchOpens(t, paths...)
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
			}
			want, err := steering.Resolve(context.Background(), w.store, "")
			if err != nil || want.PinsRevision == "" {
				t.Fatalf("resolve: %+v %v", want, err)
			}
			for _, kind := range fd017Kinds {
				text, isErr := w.text(map[string]any{"kind": kind})
				if isErr {
					t.Fatalf("%s: %s", kind, text)
				}
				var r map[string]any
				if err := json.Unmarshal([]byte(text), &r); err != nil {
					t.Fatal(err)
				}
				rev, guides := steeringMember(t, r)
				if rev != want.PinsRevision || len(guides) != 0 {
					t.Errorf("%s: steering %v, want the empty index at %s", kind, r["steering"], want.PinsRevision)
				}
				if !strings.Contains(text, `"steering":{"pins_revision":"`+want.PinsRevision+`","guides":[]}`) {
					t.Errorf("%s: the empty index is not serialized as an empty array: %s", kind, text[len(text)-200:])
				}
				if strings.Contains(text, "dev-guide/") && !leftover || strings.Contains(text, "DEV-GUIDE-MARKER") {
					t.Errorf("%s: the result names or holds the Dev Guide", kind)
				}
				for _, p := range docPaths(r) {
					if strings.HasPrefix(p, ".forgia/dev-guide") {
						t.Errorf("%s: document %s", kind, p)
					}
				}
				warnings, _ := r["warnings"].([]any)
				switch {
				case !leftover && r["warnings"] != nil:
					t.Errorf("%s: warnings without a Dev Guide: %v", kind, r["warnings"])
				case leftover && (len(warnings) != 1 || !strings.Contains(warnings[0].(string), "forgia migration plan") ||
					!strings.Contains(warnings[0].(string), ".forgia/dev-guide/")):
					t.Errorf("%s: want one warning naming forgia migration plan, got %v", kind, r["warnings"])
				}
			}
			if watched != nil {
				if got := watched.Counts(); len(got) != 0 {
					t.Errorf("entries below dev-guide were opened: %v", got)
				}
			}
			if n := len(w.reads.Paths(steeringtest.Integrity)) + len(w.reads.Paths(steeringtest.Content)); n != 0 {
				t.Errorf("guide reads recorded in a vault without packages: %d", n)
			}
		})
	}
}

// C-03: with two packages active the index equals the resolved list of the
// FD-016 resolver, field by field, and documents holds no guide.
func TestFD017ContextIndexEqualsResolve(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	results := map[string]map[string]any{}
	for i, kind := range fd017Kinds {
		results[kind] = w.ok(map[string]any{"kind": kind})
		w.wantReads(i+1, nil)
	}
	// the reference: the resolver itself (this is one more integrity read)
	list, err := steering.Resolve(context.Background(), w.store, "")
	if err != nil || len(list.Documents) != 4 {
		t.Fatalf("resolve: %+v %v", list, err)
	}
	raw, _ := json.Marshal(list.Documents)
	var want []any
	_ = json.Unmarshal(raw, &want)
	for _, d := range want {
		delete(d.(map[string]any), "package_digest") // the index has the ten fields of FD-017
	}
	for _, kind := range fd017Kinds {
		r := results[kind]
		rev, guides := steeringMember(t, r)
		if rev != list.PinsRevision || !reflect.DeepEqual(guides, want) {
			t.Fatalf("%s: index\n got %v\nwant %v", kind, guides, want)
		}
		for _, g := range guides {
			if m := g.(map[string]any); len(m) != 10 {
				t.Fatalf("%s: an index entry has %d fields: %v", kind, len(m), m)
			}
		}
		for _, p := range docPaths(r) {
			if strings.HasPrefix(p, contract.SteeringPrefix) {
				t.Errorf("%s: documents holds the guide %s that nobody named", kind, p)
			}
		}
		if r["warnings"] != nil {
			t.Errorf("%s: warnings %v", kind, r["warnings"])
		}
	}
}

// C-04: guides names one ref (then two): exactly those guides are appended,
// each with the revision of the index; the named guide has the integrity read
// and one content read, every other guide the integrity read only.
func TestFD017ContextNamedGuide(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	base := docPaths(w.ok(map[string]any{"kind": "sdd"}))
	w.wantReads(1, nil)

	r := w.ok(map[string]any{"kind": "sdd", "guides": []any{beta.Ref("one")}})
	if got, want := docPaths(r), append(slices.Clone(base), beta.Path("one")); !slices.Equal(got, want) {
		t.Fatalf("documents\n got %v\nwant %v", got, want)
	}
	docs := r["documents"].([]any)
	doc := docs[len(docs)-1].(map[string]any)
	// (the expected revision is computed from the body: reading the file here
	// would be one more open in the kernel's count)
	body := "# one\n\n" + steeringtest.Marker("beta-guides", "one") + "\n"
	if len(doc) != 3 || doc["content"] != body || doc["revision"] != vault.Revision([]byte(body)) {
		t.Fatalf("the named guide: %v", doc)
	}
	_, guides := steeringMember(t, r)
	for _, g := range guides {
		if m := g.(map[string]any); m["ref"] == beta.Ref("one") && m["sha256"] != doc["revision"] {
			t.Fatalf("the revision of the document differs from the index: %v", m)
		}
	}
	w.wantReads(2, map[string]int{beta.Ref("one"): 1})

	// two refs, in the order named, for another kind
	r = w.ok(map[string]any{"kind": "contract", "guides": []any{alpha.Ref("two"), beta.Ref("one")}})
	paths := docPaths(r)
	if got := paths[len(paths)-2:]; !slices.Equal(got, []string{alpha.Path("two"), beta.Path("one")}) {
		t.Fatalf("the named guides are not the last documents in order: %v", got)
	}
	w.wantReads(3, map[string]int{beta.Ref("one"): 2, alpha.Ref("two"): 1})
}

// C-05: an unknown ref, a ref named twice, more refs than the bound and a
// malformed argument are invalid_input; nothing partial is returned and no
// guide is read for content. In an unmanaged vault the argument is refused.
func TestFD017ContextRefusedGuideArguments(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	many := []any{}
	for i := 0; i <= steering.MaxContextGuides; i++ {
		many = append(many, fmt.Sprintf("steering:alpha-guides@1.0.0#g%d", i))
	}
	for name, guides := range map[string]any{
		"unknown ref":         []any{"steering:alpha-guides@1.0.0#three"},
		"unknown after known": []any{alpha.Ref("one"), "steering:gamma@1.0.0#one"},
		"version not active":  []any{"steering:alpha-guides@9.9.9#one"},
		"path instead of ref": []any{alpha.Path("one")},
		"twice":               []any{alpha.Ref("one"), beta.Ref("one"), alpha.Ref("one")},
		"too many":            many,
		"not an array":        alpha.Ref("one"),
		"not strings":         []any{1},
		"empty ref":           []any{""},
		"two lines":           []any{alpha.Ref("one") + "\n" + beta.Ref("one")},
	} {
		text, isErr := w.text(map[string]any{"kind": "fd", "guides": guides})
		var r map[string]any
		_ = json.Unmarshal([]byte(text), &r)
		e, _ := r["error"].(map[string]any)
		if !isErr || e["code"] != "invalid_input" || len(r) != 1 {
			t.Errorf("%s: want invalid_input and nothing else, got %s", name, text)
		}
		if got := w.markersIn(text); len(got) != 0 {
			t.Errorf("%s: the refusal holds guide text: %v", name, got)
		}
	}
	if got := w.reads.Paths(steeringtest.Content); len(got) != 0 {
		t.Errorf("content reads behind refused calls: %v", got)
	}
	if got := w.markersIn(w.logs.String()); len(got) != 0 {
		t.Errorf("the log holds guide text: %v", got)
	}

	// unmanaged vault: the argument does not apply
	s, err := vault.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	fd017UnmanagedVault(t, s.RootPath())
	p := NewVaultProvider(s, ModeAuthoring, nil, WithGuideIndex(steering.View{}))
	wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "fd", "guides": []any{}}), "invalid_input")
	wantErr(t, call(t, p, "authoring_context", map[string]any{"kind": "fd", "guides": []any{alpha.Ref("one")}}), "invalid_input")
}

// wantRule requires a refusal with the resolver's rule and nothing else.
func wantRule(t *testing.T, text string, isErr bool, rule, path string) {
	t.Helper()
	var r map[string]any
	_ = json.Unmarshal([]byte(text), &r)
	e, _ := r["error"].(map[string]any)
	details, _ := e["details"].([]any)
	if !isErr || len(r) != 1 || e["code"] != "precondition_failed" || len(details) != 1 {
		t.Fatalf("want precondition_failed with one detail and nothing else, got %s", text)
	}
	if d := details[0].(map[string]any); d["rule"] != rule || d["path"] != path {
		t.Fatalf("want rule %s at %s, got %v", rule, path, d)
	}
}

// C-06: an installed guide modified on disk fails the call with the rule of
// the resolver, for every kind; the answer is never an empty index. A provider
// without a steering index refuses a managed vault too.
func TestFD017ContextFailsWhenAGuideChanged(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	write(t, w.root, alpha.Path("two"), "# two\n\nchanged\n")
	for _, kind := range fd017Kinds {
		text, isErr := w.text(map[string]any{"kind": kind})
		wantRule(t, text, isErr, "steering_modified", alpha.Path("two"))
		if strings.Contains(text, "steering\":") || strings.Contains(text, "documents") {
			t.Fatalf("%s: a failed resolve returned a result: %s", kind, text)
		}
	}
	if got := w.reads.Paths(steeringtest.Content); len(got) != 0 {
		t.Errorf("content reads after a failed resolve: %v", got)
	}

	plain := NewVaultProvider(w.store, ModeAuthoring, nil)
	tr := call(t, plain, "authoring_context", map[string]any{"kind": "fd"})
	if !tr.isError || tr.code != "io_error" || tr.data["steering"] != nil {
		t.Fatalf("a provider without an index answered a managed vault: %v", tr.data)
	}
	withNil := NewVaultProvider(w.store, ModeAuthoring, nil, WithGuideIndex(nil))
	if tr := call(t, withNil, "authoring_context", map[string]any{"kind": "fd"}); !tr.isError {
		t.Fatalf("a nil index answered a managed vault: %v", tr.data)
	}
}

// C-07: named guides that exceed 2 MiB together with the rest give the
// existing size error; nothing is truncated, and the guide that does not fit
// is not read for content.
func TestFD017ContextSizeBound(t *testing.T) {
	big := func(id string) steeringtest.Guide {
		return steeringtest.Guide{ID: id, Title: "Large " + id, Path: "guides/" + id + ".md",
			Body: steeringtest.Marker("large-guides", id) + "\n" + strings.Repeat("x", 1100<<10)}
	}
	large := steeringtest.Build(t, steeringtest.Spec{ID: "large-guides", Version: "1.0.0", Guides: []steeringtest.Guide{big("one"), big("two")}})
	w := newFD017World(t, large)
	r := w.ok(map[string]any{"kind": "fd", "guides": []any{large.Ref("one")}})
	docs := r["documents"].([]any)
	if got := docs[len(docs)-1].(map[string]any)["content"].(string); got != large.Spec.Guides[0].Body {
		t.Fatalf("one large guide was not returned whole: %d bytes", len(got))
	}
	w.reads.Reset()
	text, isErr := w.text(map[string]any{"kind": "fd", "guides": []any{large.Ref("one"), large.Ref("two")}})
	if !isErr || text != `{"error":{"code":"invalid_input","message":"authoring context exceeds 2 MiB; nothing was truncated"}}` {
		t.Fatalf("size error: %.300s", text)
	}
	if got := w.reads.Count(steeringtest.Content, large.Path("two")); got != 0 {
		t.Errorf("the guide that does not fit was read for content %d time(s)", got)
	}
}

// C-10: a guide path that the policy denies gives policy_denied and its
// content is not disclosed, in the result, the error or the log. The content
// read is policy-checked on its own: with an index that skips the integrity
// read, the named guide is still refused.
func TestFD017ContextPolicyDeniedGuide(t *testing.T) {
	secret := steeringtest.Build(t, steeringtest.Spec{ID: "alpha-guides", Version: "1.0.0", Guides: []steeringtest.Guide{
		{ID: "one", Title: "One", Path: "guides/one.md", Body: steeringtest.Marker("alpha-guides", "one") + "\n"},
		{ID: "two", Title: "Two", Path: "guides/private-two.md", Body: steeringtest.Marker("alpha-guides", "two") + "\n"},
	}})
	w := newFD017World(t, secret)
	write(t, w.root, ".forgia/guardrails/deny.toml", "[read]\npatterns = [\"**/private-*.md\"]\n")

	for name, args := range map[string]map[string]any{
		"named":     {"kind": "fd", "guides": []any{secret.Ref("two")}},
		"not named": {"kind": "fd"},
	} {
		text, isErr := w.text(args)
		if !isErr || !strings.Contains(text, `"code":"policy_denied"`) {
			t.Fatalf("%s: want policy_denied, got %s", name, text)
		}
		if got := w.markersIn(text); len(got) != 0 {
			t.Fatalf("%s: the refusal discloses %v", name, got)
		}
	}
	list := contract.SteeringResolved{Schema: contract.SchemaSteeringResolved, PinsRevision: strings.Repeat("a", 64),
		Packages: []contract.SteeringPackage{{ID: "alpha-guides", Version: "1.0.0", PackageDigest: secret.PackageDigest, Scopes: []string{}}},
		Documents: []contract.SteeringDocument{{Document: "two", Package: "alpha-guides", PackageDigest: secret.PackageDigest,
			Path: secret.Path("two"), Phases: []string{"design"}, Ref: secret.Ref("two"), Scopes: []string{},
			SHA256: hashOf(t, w.root, secret.Path("two")), Size: int64(len(secret.Spec.Guides[1].Body)), Title: "Two", Version: "1.0.0"}}}
	static := NewVaultProvider(w.store, ModeAuthoring, nil, WithGuideIndex(contract.StaticSteering{List: list}))
	tr := call(t, static, "authoring_context", map[string]any{"kind": "fd", "guides": []any{secret.Ref("two")}})
	wantErr(t, tr, "policy_denied")
	if got := w.markersIn(toJSON(tr.data) + w.logs.String()); len(got) != 0 {
		t.Fatalf("a denied guide is disclosed: %v", got)
	}
}

// C-11, property 1 (integrity): a guide that the caller did not name is
// modified, removed or grown on disk while guides names another guide. The
// call fails with the rule of the resolver and returns nothing.
func TestFD017ContextIntegrityOfUnnamedGuides(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, path string){
		"modified": func(t *testing.T, path string) {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			b[0] ^= 0x01 // same size, other bytes
			if err := os.WriteFile(path, b, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"removed": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
		"grown": func(t *testing.T, path string) {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString("one more line\n"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			alpha, beta := fd017TwoPackages(t)
			w := newFD017World(t, alpha, beta)
			damage(t, filepath.Join(w.root, filepath.FromSlash(beta.Path("two"))))
			for _, kind := range fd017Kinds {
				text, isErr := w.text(map[string]any{"kind": kind, "guides": []any{alpha.Ref("one")}})
				wantRule(t, text, isErr, "steering_modified", beta.Path("two"))
				if got := w.markersIn(text); len(got) != 0 {
					t.Fatalf("%s: the refusal holds guide text: %v", kind, got)
				}
			}
			// the named guide was never read for content: the resolve failed first
			if got := w.reads.Paths(steeringtest.Content); len(got) != 0 {
				t.Errorf("content reads behind a failed resolve: %v", got)
			}
			if got := w.opened(alpha, "one"); got >= 0 && got != len(fd017Kinds) {
				t.Errorf("the named guide was opened %d times, want %d (integrity reads only)", got, len(fd017Kinds))
			}
			if got := w.markersIn(w.logs.String()); len(got) != 0 {
				t.Errorf("the log holds guide text: %v", got)
			}
		})
	}
}

// C-12, property 2 (no exposure): every guide holds a unique marker. Without
// guides no marker is in the serialized result; with one named guide only its
// marker is. No log line and no error text holds another marker, and no
// content read of a guide that was not named is recorded.
func TestFD017ContextExposesOnlyNamedGuides(t *testing.T) {
	alpha, beta := fd017TwoPackages(t)
	w := newFD017World(t, alpha, beta)
	calls := 0
	for _, kind := range fd017Kinds {
		text, isErr := w.text(map[string]any{"kind": kind})
		calls++
		if got := w.markersIn(text); isErr || len(got) != 0 {
			t.Fatalf("%s without guides: markers %v in %.200s", kind, got, text)
		}
	}
	w.wantReads(calls, nil)
	named := map[string]int{}
	for _, kind := range fd017Kinds {
		text, isErr := w.text(map[string]any{"kind": kind, "guides": []any{alpha.Ref("two")}})
		calls++
		named[alpha.Ref("two")]++
		if got := w.markersIn(text); isErr || !slices.Equal(got, []string{steeringtest.Marker("alpha-guides", "two")}) {
			t.Fatalf("%s with one named guide: markers %v", kind, got)
		}
		if n := strings.Count(text, steeringtest.Marker("alpha-guides", "two")); n != 1 {
			t.Fatalf("%s: the named guide is in the result %d times", kind, n)
		}
	}
	w.wantReads(calls, named)
	// error texts of a call that names one guide and fails on another argument
	for _, args := range []map[string]any{
		{"kind": "other", "guides": []any{alpha.Ref("two")}},
		{"kind": "fd", "guides": []any{alpha.Ref("two"), "steering:beta-guides@2.1.0#three"}},
	} {
		text, isErr := w.text(args)
		if got := w.markersIn(text); !isErr || len(got) != 0 {
			t.Fatalf("refusal %v: markers %v in %s", args, got, text)
		}
	}
	if got := w.reads.Paths(steeringtest.Content); !slices.Equal(got, []string{alpha.Path("two")}) {
		t.Fatalf("content reads of guides that were not named: %v", got)
	}
	if got := w.markersIn(w.logs.String()); len(got) != 0 {
		t.Fatalf("the log holds guide text: %v", got)
	}
	if w.logs.Len() == 0 {
		t.Fatal("the log was not captured (the refusals above log a line)")
	}
}

// C-09, catalogue half: 20 authoring and 31 ordinary tools; the definition of
// authoring_context has kind and the optional guides, nothing else.
func TestFD017ContextToolDefinition(t *testing.T) {
	auth := NewVaultProvider(nil, ModeAuthoring, nil)
	ord := NewVaultProvider(nil, ModeOrdinary, nil)
	if a, o := len(auth.Tools()), len(ord.Tools()); a != 20 || o != 31 {
		t.Fatalf("catalogues: %d authoring, %d ordinary tools", a, o)
	}
	if slices.Contains(ord.toolNames(), "authoring_context") {
		t.Fatal("the ordinary catalogue serves authoring_context")
	}
	for _, d := range auth.Tools() {
		if d.Name != "authoring_context" {
			continue
		}
		got, _ := json.Marshal(d.Parameters)
		want := `{"properties":{"guides":{"description":"Managed vault only: refs from steering.guides of an earlier result; exactly these guides are added to documents","items":{"type":"string"},"type":"array"},"kind":{"description":"Context family","enum":["architecture","fd","sdd","contract"],"type":"string"}},"required":["kind"],"type":"object"}`
		if string(got) != want {
			t.Fatalf("authoring_context definition:\n%s", got)
		}
		return
	}
	t.Fatal("no authoring_context tool")
}

// The contract environment of authoring mode still has no steering view: the
// index option does not set it (FD-015 behaviour kept).
func TestFD017GuideIndexDoesNotSetTheContractSteeringView(t *testing.T) {
	for _, mode := range []VaultMode{ModeAuthoring, ModeOrdinary} {
		p := NewVaultProvider(nil, mode, nil, WithGuideIndex(steering.View{}))
		if env, err := p.env(); err != nil || env.Steering != nil {
			t.Fatalf("mode %v: the guide index reached the contract environment: %v %v", mode, env.Steering, err)
		}
	}
}
