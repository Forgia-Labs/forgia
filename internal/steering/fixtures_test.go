package steering

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

var bg = context.Background()

// fixtureDigest is the package digest of the revision 1 fixture
// (.forgia/fd/drafts/FD-014/fixtures/pcb-example-1.0.0/steering.json).
const fixtureDigest = "7dd9e63c0bd01ddf157632b015686a0b3e540ff48f12077d0853662a25ec1375"

func newVault(t testing.TB) (*vault.Store, string) {
	t.Helper()
	s, err := vault.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if res, err := s.InitVault(bg, forgia.VaultTemplateFS(), "Demo", "en"); err != nil || !res.Created {
		t.Fatalf("init vault: %+v %v", res, err)
	}
	return s, s.RootPath()
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// entry is one ZIP entry; hdr may change the header after the defaults (store
// method, true sizes and CRC) are set.
type entry struct {
	name string
	data []byte
	hdr  func(*zip.FileHeader)
}

func zipOf(t testing.TB, comment string, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store, CRC32: crc32.ChecksumIEEE(e.data),
			CompressedSize64: uint64(len(e.data)), UncompressedSize64: uint64(len(e.data))}
		if e.hdr != nil {
			e.hdr(h)
		}
		fw, err := w.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// deflated is an entry whose data is the deflate stream of plain.
func deflated(t testing.TB, name string, plain []byte) entry {
	t.Helper()
	var buf bytes.Buffer
	fw, _ := flate.NewWriter(&buf, flate.BestCompression)
	if _, err := fw.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	return entry{name: name, data: buf.Bytes(), hdr: func(h *zip.FileHeader) {
		h.Method, h.CRC32, h.UncompressedSize64 = zip.Deflate, crc32.ChecksumIEEE(plain), uint64(len(plain))
	}}
}

// doc is a document (with an id) or an example (without) of a test package.
type doc struct {
	id, title, path, body string
	phases, scopes        []string
}

type spec struct {
	id, version string
	scopes      []Scope
	docs        []doc
	examples    []doc
}

func (s spec) manifest(t testing.TB) []byte {
	t.Helper()
	m := map[string]any{"schema": SchemaPackage, "id": s.id, "version": s.version,
		"title":       "PCB example steering (synthetic fixture)",
		"description": "Synthetic package for format, install and contract tests. Not domain guidance.",
		"license":     "MIT"}
	scopes := []map[string]any{}
	for _, sc := range s.scopes {
		scopes = append(scopes, map[string]any{"id": sc.ID, "title": sc.Title})
	}
	m["scopes"] = scopes
	docs := []map[string]any{}
	for _, d := range s.docs {
		docs = append(docs, map[string]any{"id": d.id, "title": d.title, "path": d.path, "phases": d.phases,
			"scopes": d.scopes, "sha256": sum([]byte(d.body)), "size": len(d.body)})
	}
	m["documents"] = docs
	ex := []map[string]any{}
	for _, d := range s.examples {
		ex = append(ex, map[string]any{"path": d.path, "sha256": sum([]byte(d.body)), "size": len(d.body)})
	}
	m["examples"] = ex
	b, err := canonicalLine(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (s spec) entries(t testing.TB) []entry {
	out := []entry{{name: ManifestName, data: s.manifest(t)}}
	for _, d := range append(append([]doc{}, s.docs...), s.examples...) {
		out = append(out, entry{name: d.path, data: []byte(d.body)})
	}
	return out
}

func (s spec) zip(t testing.TB) ([]byte, string) {
	b := zipOf(t, "", s.entries(t)...)
	return b, sum(b)
}

func (s spec) pkg(t testing.TB) *Package {
	t.Helper()
	b, d := s.zip(t)
	p, err := ReadPackage(b, d)
	if err != nil {
		t.Fatalf("ReadPackage: %v", err)
	}
	return p
}

// fixture is the synthetic package of the FD-014 revision 1 fixtures at the
// given version. At 1.0.0 its manifest is byte-equal to that fixture.
func fixture(t testing.TB, version string) spec {
	t.Helper()
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "pcb-example-1.0.0", filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	d := func(id, title, p string, phases []string, scope string) doc {
		return doc{id: id, title: title, path: p, body: read(p), phases: phases, scopes: []string{scope}}
	}
	return spec{id: "pcb-example", version: version,
		scopes: []Scope{{"cad", "Schematic capture and board layout"}, {"firmware", "Firmware that depends on the board"},
			{"fabrication", "Fabrication and panelization"}},
		docs: []doc{
			d("cad-layout-rules", "CAD layout rules", "guides/cad/layout-rules.md", []string{"design", "implement"}, "cad"),
			d("cad-review-checklist", "CAD review checklist", "guides/cad/review-checklist.md", []string{"verify"}, "cad"),
			d("firmware-pin-map", "Firmware pin map conventions", "guides/firmware/pin-map.md", []string{"implement", "verify"}, "firmware"),
			d("fabrication-panel-notes", "Fabrication panel notes", "guides/fabrication/panel-notes.md", []string{"design"}, "fabrication"),
		},
		examples: []doc{{path: "examples/sdd-excerpt.md", body: read("examples/sdd-excerpt.md")}}}
}

// Indexes of the fixture documents.
const (
	docLayout = iota
	docChecklist
	docPinMap
	docPanel
)

func install(t testing.TB, s *vault.Store, sp spec) Receipt {
	t.Helper()
	rec, _, err := Install(bg, s, sp.pkg(t))
	if err != nil {
		t.Fatalf("install %s@%s: %v", sp.id, sp.version, err)
	}
	return rec
}

func activate(t testing.TB, s *vault.Store, id, version string, scopes ...string) PinResult {
	t.Helper()
	res, err := Activate(bg, s, PinRequest{ID: id, Version: version, Scopes: scopes})
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	return res
}

// active returns a vault with the fixture 1.0.0 installed and pinned with the
// scopes cad and firmware.
func active(t testing.TB) (*vault.Store, string) {
	s, root := newVault(t)
	install(t, s, fixture(t, "1.0.0"))
	activate(t, s, "pcb-example", "1.0.0", "cad", "firmware")
	return s, root
}

// tree lists path and SHA-256 of every entry below rel (the lock file apart).
func tree(t testing.TB, root, rel string) string {
	t.Helper()
	var lines []string
	base := filepath.Join(root, filepath.FromSlash(rel))
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		r, _ := filepath.Rel(root, p)
		r = filepath.ToSlash(r)
		if r == ".forgia/.authoring.lock" {
			return nil
		}
		line := r + " dir"
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			line = r + " " + sum(b)
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func write(t testing.TB, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t testing.TB, root, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// rules returns the rule IDs of a precondition failure (nil for another error).
func rules(err error) []string {
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) {
		return nil
	}
	var out []string
	for _, d := range pe.Details {
		out = append(out, d.Rule)
	}
	return out
}

func wantRule(t testing.TB, err error, rule string) {
	t.Helper()
	if got := rules(err); len(got) == 0 || got[0] != rule {
		t.Fatalf("want rule %s, got %v (%v)", rule, got, err)
	}
}

func wantCode(t testing.TB, err error, code vault.ErrorCode, text string) {
	t.Helper()
	if err == nil || vault.CodeOf(err) != code || !strings.Contains(err.Error(), text) {
		t.Fatalf("want %s containing %q, got %v", code, text, err)
	}
}

// failAt returns a store that fails at the n-th fault point reached (1-based)
// and a function that reports the point it failed at ("" when never reached).
func failAt(s *vault.Store, n int, only string) (*vault.Store, func() string) {
	count, hit := 0, ""
	return s.WithFaultHook(func(point string) error {
		if only != "" && point != only {
			return nil
		}
		count++
		if count == n {
			hit = point
			return errors.New("injected fault at " + point)
		}
		return nil
	}), func() string { return hit }
}
