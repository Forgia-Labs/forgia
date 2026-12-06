package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	legacyFD  = "FD-100"
	legacyFD2 = "FD-200"
	bigFD     = "FD-300"
)

// archWorld is a vault with a finished paired FD (SDD-001 finalized, SDD-002
// cancelled), closed legacy FDs and the real archive libraries behind a Kit.
type archWorld struct {
	*recWorld
	kit   archive.Kit
	clock time.Time
}

func legacyDoc(id, status, body string) string {
	return "---\nid: " + id + "\ntitle: Legacy " + id + "\nstatus: " + status + "\n---\n\n" + body + "\n"
}

func newArchWorld(t *testing.T) *archWorld {
	t.Helper()
	w := &archWorld{recWorld: newRecWorld(t, "SDD-001", "SDD-002"), clock: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)}
	sha := w.accept("SDD-001", "a-1", "")
	mustOK(t, w.finalize("SDD-001", "a-1", sha))
	ref := sddRefArgs(recFD, "SDD-002")
	mustOK(t, call(t, w.ord, "lifecycle_set", merge(ref, kv("to", "cancelled", "expected_revision", w.lifecycleRev(ref), "actor", plannerActor, "reason", "not needed"))))
	fref := fdRefArgs(recFD)
	mustOK(t, call(t, w.ord, "lifecycle_set", merge(fref, kv("to", "closed", "expected_revision", w.lifecycleRev(fref), "actor", plannerActor, "reason", "done"))))
	write(t, w.root, ".forgia/fd/"+legacyFD+".md", legacyDoc(legacyFD, "closed", "Body of the first legacy FD."))
	write(t, w.root, ".forgia/sdd/"+legacyFD+"/SDD-001.md", legacyDoc("SDD-001", "done", "Legacy task."))
	write(t, w.root, ".forgia/fd/"+legacyFD2+".md", legacyDoc(legacyFD2, "closed", "Body of the second legacy FD."))
	k, err := w.ord.archiveKit()
	if err != nil {
		t.Fatal(err)
	}
	w.kit = k
	return w
}

func (w *archWorld) now() time.Time {
	w.clock = w.clock.Add(time.Minute)
	return w.clock
}

// pack runs archive.Pack through the real library.
func (w *archWorld) pack(prune bool, ids ...string) *archive.PackResult {
	w.t.Helper()
	res, err := archive.Pack(context.Background(), w.ord.store, w.kit, archive.PackRequest{Identities: ids, Prune: prune, Now: w.now()})
	if err != nil {
		w.t.Fatalf("pack %v: %v", ids, err)
	}
	return res
}

// revisionOf returns the item revision of an archived identity.
func (w *archWorld) revisionOf(identity string) string {
	w.t.Helper()
	it, err := archive.NewResolver(w.ord.store, w.kit).Item(context.Background(), identity)
	if err != nil {
		w.t.Fatal(err)
	}
	return it.ItemRevision
}

// fresh returns a new provider over the same store (no cached Resolver).
func (w *archWorld) fresh() *VaultProvider { return NewVaultProvider(w.ord.store, ModeOrdinary, nil) }

func (w *archWorld) release(name string, items ...string) {
	w.t.Helper()
	var its []archive.ReleaseItem
	for _, r := range items {
		id, err := archive.ParseIdentity(r)
		if err != nil {
			w.t.Fatal(err)
		}
		its = append(its, archive.ReleaseItem{Identity: id.Base(), ItemRevision: id.Revision})
	}
	if _, err := archive.CreateRelease(context.Background(), w.ord.store, w.kit, archive.ReleaseRequest{Name: name, Summary: "Release " + name, Items: its, Now: w.now()}); err != nil {
		w.t.Fatal(err)
	}
}

const sdd1Path = "fd/" + recFD + "/sdd/SDD-001/finalization.json"

// packedAll archives everything of the world without pruning.
func newPackedWorld(t *testing.T) *archWorld {
	t.Helper()
	w := newArchWorld(t)
	w.pack(false, "sdd:"+recFD+"/SDD-001", "sdd:"+recFD+"/SDD-002", "fd:"+recFD, "legacy-fd:"+legacyFD)
	return w
}

func sdd1Ref(w *archWorld) string {
	return "sdd:" + recFD + "/SDD-001@" + w.revisionOf("sdd:"+recFD+"/SDD-001")
}

func shaOf(b []byte) string { return hashBytes(b) }

func hashBytes(b []byte) string {
	return vault.Revision(b)
}

func TestArchiveCatalogOrdinaryOnly(t *testing.T) {
	w := newWorld(t)
	names := func(p *VaultProvider) []string {
		var out []string
		for _, d := range p.Tools() {
			out = append(out, d.Name)
		}
		return out
	}
	ord, auth := names(w.ord), names(w.auth)
	for _, n := range []string{"archive_resolve", "archive_get", "release_get"} {
		if !slices.Contains(ord, n) {
			t.Errorf("ordinary catalog lacks %s", n)
		}
		if slices.Contains(auth, n) {
			t.Errorf("authoring catalog has %s", n)
		}
		if _, err := w.auth.Call(context.Background(), n, map[string]any{}); !errors.Is(err, ErrUnknownTool) {
			t.Errorf("authoring Call(%s) = %v, want ErrUnknownTool", n, err)
		}
	}
	if got := len(w.ord.archiveTools()); got != 3 {
		t.Fatalf("len(archiveTools()) = %d, want 3", got)
	}
	want := len(w.ord.ordinaryTools()) + len(contractSharedTools()) + len(contractOrdinaryTools()) + len(w.ord.recordsTools()) + len(w.ord.archiveTools())
	if len(ord) != want {
		t.Fatalf("ordinary catalog has %d tools, formula gives %d", len(ord), want)
	}
	for _, d := range w.ord.archiveTools() {
		if d.Parameters["additionalProperties"] != false || d.Namespace != "vault" || strings.TrimSpace(d.Description) == "" {
			t.Errorf("%s: schema or description is not strict", d.Name)
		}
	}
}

func TestArchiveToolsSuccess(t *testing.T) {
	w := newPackedWorld(t)
	ref := sdd1Ref(w)
	res := mustOK(t, call(t, w.ord, "archive_resolve", kv("ref", ref)))
	for _, k := range []string{"identity", "item_revision", "kind", "id", "fd", "sequence", "terminal", "archived_at", "files", "warnings"} {
		if _, ok := res[k]; !ok {
			t.Errorf("archive_resolve lacks key %s", k)
		}
	}
	if res["identity"] != "sdd:"+recFD+"/SDD-001" || res["terminal"] != "finalized" {
		t.Fatalf("resolve: %v", res)
	}
	files := res["files"].([]any)
	var fin map[string]any
	for _, f := range files {
		if f.(map[string]any)["logical_path"] == sdd1Path {
			fin = f.(map[string]any)
		}
	}
	if fin == nil {
		t.Fatalf("finalization.json is not among the files: %v", files)
	}
	// Without a revision the selection rule picks the same item.
	if got := mustOK(t, call(t, w.ord, "archive_resolve", kv("ref", "sdd:"+recFD+"/SDD-001"))); got["item_revision"] != res["item_revision"] {
		t.Fatalf("unpinned resolve chose %v", got["item_revision"])
	}
	get := mustOK(t, call(t, w.ord, "archive_get", kv("ref", ref, "path", sdd1Path)))
	for _, k := range []string{"identity", "item_revision", "path", "size", "sha256", "pack", "member", "offset", "length", "truncated", "encoding", "content", "digest_verified"} {
		if _, ok := get[k]; !ok {
			t.Errorf("archive_get lacks key %s", k)
		}
	}
	if get["sha256"] != fin["sha256"] || get["digest_verified"] != true || get["truncated"] != false || get["encoding"] != "utf-8" {
		t.Fatalf("get: %v", get)
	}
	if shaOf([]byte(get["content"].(string))) != get["sha256"] {
		t.Fatal("content digest differs from the catalog digest")
	}
	// The same bytes are still readable from the closed legacy FD.
	lref := "legacy-fd:" + legacyFD + "@" + w.revisionOf("legacy-fd:"+legacyFD)
	lget := mustOK(t, call(t, w.ord, "archive_get", kv("ref", lref, "path", "fd/"+legacyFD+".md")))
	if !strings.Contains(lget["content"].(string), "Body of the first legacy FD.") {
		t.Fatalf("legacy content: %v", lget["content"])
	}
	w.release("r-1", ref, lref)
	rel := mustOK(t, call(t, w.ord, "release_get", kv("name", "r-1")))
	if rel["release"] != "r-1" || rel["written"] != false || rel["view_written"] != false || len(rel["items"].([]any)) != 2 {
		t.Fatalf("release_get: %v", rel)
	}
	if it := rel["items"].([]any)[0].(map[string]any); it["terminal"] == nil || it["item_revision"] == nil {
		t.Fatalf("release item: %v", it)
	}
	rr := mustOK(t, call(t, w.ord, "archive_resolve", kv("release", "r-1")))
	if rr["release"] != "r-1" || rr["items_resolved"] != float64(2) || rr["warnings"] == nil {
		t.Fatalf("release resolve: %v", rr)
	}
}

func TestArchiveToolsErrors(t *testing.T) {
	w := newPackedWorld(t)
	ref := sdd1Ref(w)
	bare := "sdd:" + recFD + "/SDD-001"
	w.release("r-1", ref)
	cases := []struct {
		name, tool string
		args       map[string]any
		code       string
		rule       string
	}{
		{"resolve unknown key", "archive_resolve", kv("ref", ref, "x", 1), "invalid_input", ""},
		{"resolve neither", "archive_resolve", kv(), "invalid_input", ""},
		{"resolve both", "archive_resolve", kv("ref", ref, "release", "r-1"), "invalid_input", ""},
		{"resolve ref wrong type", "archive_resolve", kv("ref", 5), "invalid_input", ""},
		{"resolve release wrong type", "archive_resolve", kv("release", true), "invalid_input", ""},
		{"resolve bad identity", "archive_resolve", kv("ref", "nonsense"), "invalid_input", ""},
		{"resolve ref too long", "archive_resolve", kv("ref", "fd:FD-"+strings.Repeat("a", 500)), "invalid_input", ""},
		{"resolve unknown item", "archive_resolve", kv("ref", "fd:FD-zzz"), "invalid_input", "item_not_found"},
		{"resolve unknown revision", "archive_resolve", kv("ref", bare+"@"+strings.Repeat("0", 64)), "invalid_input", "item_not_found"},
		{"resolve unknown release", "archive_resolve", kv("release", "nope"), "invalid_input", "release_not_found"},
		{"resolve bad release name", "archive_resolve", kv("release", "../x"), "precondition_failed", "release_name"},
		{"get unknown key", "archive_get", kv("ref", ref, "path", sdd1Path, "x", 1), "invalid_input", ""},
		{"get missing ref", "archive_get", kv("path", sdd1Path), "invalid_input", ""},
		{"get missing path", "archive_get", kv("ref", ref), "invalid_input", ""},
		{"get missing revision", "archive_get", kv("ref", bare, "path", sdd1Path), "invalid_input", ""},
		{"get bad identity", "archive_get", kv("ref", "x@y", "path", sdd1Path), "invalid_input", ""},
		{"get path outside grammar", "archive_get", kv("ref", ref, "path", "../etc/passwd"), "invalid_input", ""},
		{"get absolute path", "archive_get", kv("ref", ref, "path", "/etc/passwd"), "invalid_input", ""},
		{"get path outside item", "archive_get", kv("ref", ref, "path", "fd/"+legacyFD+".md"), "invalid_input", ""},
		{"get unknown item", "archive_get", kv("ref", "sdd:FD-zzz/SDD-001@"+strings.Repeat("0", 64), "path", sdd1Path), "invalid_input", "item_not_found"},
		{"get negative offset", "archive_get", kv("ref", ref, "path", sdd1Path, "offset", -1), "invalid_input", ""},
		{"get fractional offset", "archive_get", kv("ref", ref, "path", sdd1Path, "offset", 1.5), "invalid_input", ""},
		{"get offset wrong type", "archive_get", kv("ref", ref, "path", sdd1Path, "offset", "1"), "invalid_input", ""},
		{"get zero length", "archive_get", kv("ref", ref, "path", sdd1Path, "length", 0), "invalid_input", ""},
		{"get length too big", "archive_get", kv("ref", ref, "path", sdd1Path, "length", archiveWindowMax+1), "invalid_input", ""},
		{"release_get unknown key", "release_get", kv("name", "r-1", "x", 1), "invalid_input", ""},
		{"release_get missing name", "release_get", kv(), "invalid_input", ""},
		{"release_get wrong type", "release_get", kv("name", 7), "invalid_input", ""},
		{"release_get unknown release", "release_get", kv("name", "nope"), "invalid_input", "release_not_found"},
		{"release_get bad name", "release_get", kv("name", "A B"), "precondition_failed", "release_name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := call(t, w.ord, c.tool, c.args)
			wantErr(t, tr, c.code)
			if c.rule != "" && !hasRule(tr, c.rule) {
				t.Fatalf("want rule %s, got %v", c.rule, tr.data)
			}
		})
	}
}

func TestArchiveGetWindows(t *testing.T) {
	w := newArchWorld(t)
	var b strings.Builder
	for b.Len() < 2_000_000 {
		b.WriteString("0123456789abcdef é\n")
	}
	body := b.String()
	doc := legacyDoc(bigFD, "closed", body)
	write(t, w.root, ".forgia/fd/"+bigFD+".md", doc)
	w.pack(false, "legacy-fd:"+bigFD)
	ref := "legacy-fd:" + bigFD + "@" + w.revisionOf("legacy-fd:"+bigFD)
	path := "fd/" + bigFD + ".md"
	var got []byte
	var offset int64
	for i := 0; i < 3; i++ {
		res := mustOK(t, call(t, w.ord, "archive_get", kv("ref", ref, "path", path, "offset", offset)))
		if int64(len(doc)) != int64(res["size"].(float64)) {
			t.Fatalf("size %v != %d", res["size"], len(doc))
		}
		chunk := res["content"].(string)
		if res["encoding"] == "base64" {
			d, err := base64.StdEncoding.DecodeString(chunk)
			if err != nil {
				t.Fatal(err)
			}
			chunk = string(d)
		}
		got = append(got, chunk...)
		offset += int64(res["length"].(float64))
		if want := i < 2; res["truncated"] != want {
			t.Fatalf("window %d truncated=%v", i, res["truncated"])
		}
		if res["length"].(float64) > archiveWindowMax {
			t.Fatalf("window %d too large", i)
		}
	}
	if !bytes.Equal(got, []byte(doc)) {
		t.Fatal("three windows do not concatenate to the original")
	}
	past := mustOK(t, call(t, w.ord, "archive_get", kv("ref", ref, "path", path, "offset", len(doc)+10)))
	if past["length"] != float64(0) || past["content"] != "" || past["truncated"] != false {
		t.Fatalf("offset past the end: %v", past)
	}
	// A one-byte window inside a two-byte rune is not valid UTF-8: base64.
	idx := strings.Index(doc, "é")
	mid := mustOK(t, call(t, w.ord, "archive_get", kv("ref", ref, "path", path, "offset", idx, "length", 1)))
	if mid["encoding"] != "base64" || mid["content"] != base64.StdEncoding.EncodeToString([]byte{0xc3}) || mid["truncated"] != true {
		t.Fatalf("mid-rune window: %v", mid)
	}
	whole := mustOK(t, call(t, w.ord, "archive_get", kv("ref", ref, "path", path, "offset", idx, "length", 2)))
	if whole["encoding"] != "utf-8" || whole["content"] != "é" {
		t.Fatalf("whole-rune window: %v", whole)
	}
}

func TestArchiveWindowBinaryAndSizes(t *testing.T) {
	it := &archive.Item{CatalogItem: archive.CatalogItem{Identity: "fd:FD-x", ItemRevision: strings.Repeat("a", 64)}}
	lf := archive.LocatedFile{File: archive.File{LogicalPath: "fd/FD-x/FD-x.md", SHA256: strings.Repeat("b", 64), Size: 4}, Pack: "pack-1", Member: "m"}
	res := archiveWindow(it, lf, []byte{'a', 0, 'b', 'c'}, 0, 10)
	if res["encoding"] != "base64" || res["content"] != base64.StdEncoding.EncodeToString([]byte{'a', 0, 'b', 'c'}) {
		t.Fatalf("NUL window: %v", res)
	}
	big := make([]byte, 2*archiveWindowMax)
	for i := range big {
		big[i] = byte(i*7 + 1)
	}
	res = archiveWindow(it, lf, big, 0, archiveWindowMax)
	b, _ := json.Marshal(res)
	if len(b) > 1_100_000 {
		t.Fatalf("maximum window is %d bytes", len(b))
	}
}

func TestArchiveGetPolicyChangedAfterArchive(t *testing.T) {
	w := newPackedWorld(t)
	ref := sdd1Ref(w)
	write(t, w.root, ".forgia/guardrails/deny.toml", "[read]\npatterns = [\"**/finalization.json\"]\n")
	tr := call(t, w.fresh(), "archive_get", kv("ref", ref, "path", sdd1Path))
	wantErr(t, tr, "policy_denied")
	if _, has := tr.data["content"]; has || strings.Contains(toJSON(tr.data), "finalization\":") {
		t.Fatalf("a denied read leaked: %v", tr.data)
	}
	// Other files of the item stay readable.
	mustOK(t, call(t, w.fresh(), "archive_get", kv("ref", ref, "path", "fd/"+recFD+"/sdd/SDD-001/lifecycle.json")))
}

func TestArchiveTamperedPack(t *testing.T) {
	w := newPackedWorld(t)
	ref := sdd1Ref(w)
	ents, err := os.ReadDir(filepath.Join(w.root, ".forgia/archive/packs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".zip") {
			p := filepath.Join(w.root, ".forgia/archive/packs", e.Name())
			b, _ := os.ReadFile(p)
			b[len(b)/2] ^= 0xff
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	tr := call(t, w.fresh(), "archive_get", kv("ref", ref, "path", sdd1Path))
	wantErr(t, tr, "precondition_failed")
	if !hasRule(tr, "item_unresolved") {
		t.Fatalf("want item_unresolved: %v", tr.data)
	}
	tr = call(t, w.fresh(), "archive_resolve", kv("ref", ref))
	wantErr(t, tr, "precondition_failed")
}

func TestArchiveAbsentCatalog(t *testing.T) {
	w := newWorld(t)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"archive_resolve", kv("ref", "fd:FD-aa")},
		{"archive_resolve", kv("release", "r-1")},
		{"archive_get", kv("ref", "fd:FD-aa@"+strings.Repeat("0", 64), "path", "fd/FD-aa/FD-aa.md")},
		{"release_get", kv("name", "r-1")},
	} {
		before := treeDigest(t, w.root)
		wantErr(t, call(t, w.ord, tc.tool, tc.args), "invalid_input")
		if treeDigest(t, w.root) != before {
			t.Fatalf("%s created or changed files", tc.tool)
		}
	}
	if _, err := os.Stat(filepath.Join(w.root, ".forgia/archive")); !os.IsNotExist(err) {
		t.Fatal("a read created the archive directory")
	}
}

func TestArchiveRetiredPackUnderLiveServer(t *testing.T) {
	w := newPackedWorld(t)
	w.pack(false, "legacy-fd:"+legacyFD2)
	ref := sdd1Ref(w)
	live := w.fresh()
	first := mustOK(t, call(t, live, "archive_get", kv("ref", ref, "path", sdd1Path)))
	res, err := archive.Repack(context.Background(), w.ord.store, w.kit, archive.RepackRequest{All: true, Now: w.now()})
	if err != nil || !res.Written {
		t.Fatalf("repack: %+v %v", res, err)
	}
	again := mustOK(t, call(t, live, "archive_get", kv("ref", ref, "path", sdd1Path)))
	if again["content"] != first["content"] || again["pack"] == first["pack"] {
		t.Fatalf("after retire: pack %v -> %v", first["pack"], again["pack"])
	}
	rs := mustOK(t, call(t, live, "archive_resolve", kv("ref", ref)))
	for _, f := range rs["files"].([]any) {
		if f.(map[string]any)["pack"] == first["pack"] {
			t.Fatal("resolve still names the retired pack")
		}
	}
}

func TestArchiveNewItemUnderLiveServer(t *testing.T) {
	w := newPackedWorld(t)
	live := w.fresh()
	mustOK(t, call(t, live, "archive_resolve", kv("ref", sdd1Ref(w))))
	w.pack(false, "legacy-fd:"+legacyFD2)
	mustOK(t, call(t, live, "archive_resolve", kv("ref", "legacy-fd:"+legacyFD2)))
}

func TestArchiveReadsAreReadOnly(t *testing.T) {
	w := newPackedWorld(t)
	w.release("r-1", sdd1Ref(w))
	p := w.fresh()
	var mu sync.Mutex
	var events []archive.Event
	p.archive.trace = func(e archive.Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}
	before := treeDigest(t, w.root)
	ref := sdd1Ref(w)
	for i := 0; i < 100; i++ {
		mustOK(t, call(t, p, "archive_get", kv("ref", ref, "path", sdd1Path)))
	}
	mustOK(t, call(t, p, "archive_resolve", kv("ref", ref)))
	mustOK(t, call(t, p, "archive_resolve", kv("release", "r-1")))
	mustOK(t, call(t, p, "release_get", kv("name", "r-1")))
	if treeDigest(t, w.root) != before {
		t.Fatal("the tree changed")
	}
	hashes := map[string]int{}
	for _, e := range events {
		switch e.Op {
		case "vault.begin", "archive.begin":
			t.Fatalf("a read tool took a lock: %+v", e)
		case "hash":
			hashes[e.Path]++
		}
	}
	if len(hashes) == 0 {
		t.Fatal("no pack was hashed")
	}
	for path, n := range hashes {
		if n != 1 {
			t.Errorf("%s hashed %d times by 100+ calls, want once", path, n)
		}
	}
}

func TestArchiveConcurrentCalls(t *testing.T) {
	w := newPackedWorld(t)
	w.release("r-1", sdd1Ref(w))
	p := w.fresh()
	ref := sdd1Ref(w)
	var wg sync.WaitGroup
	errs := make(chan string, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var tr toolResult
			switch i % 4 {
			case 0:
				tr = call(t, p, "archive_get", kv("ref", ref, "path", sdd1Path))
			case 1:
				tr = call(t, p, "archive_resolve", kv("ref", ref))
			case 2:
				tr = call(t, p, "archive_resolve", kv("release", "r-1"))
			default:
				tr = call(t, p, "release_get", kv("name", "r-1"))
			}
			if tr.isError {
				errs <- toJSON(tr.data)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

func TestArchiveSurfaceSizes(t *testing.T) {
	w := newArchWorld(t)
	var files strings.Builder
	_ = files
	// 2,000 files in one legacy FD item: the largest resolve result.
	for i := 0; i < 1999; i++ {
		write(t, w.root, ".forgia/sdd/"+bigFD+"/SDD-"+pad(i)+".md", legacyDoc("SDD-"+pad(i), "done", "x"))
	}
	write(t, w.root, ".forgia/fd/"+bigFD+".md", legacyDoc(bigFD, "closed", "big"))
	w.pack(false, "legacy-fd:"+bigFD)
	rev := w.revisionOf("legacy-fd:" + bigFD)
	b, _ := json.Marshal(mustOK(t, call(t, w.fresh(), "archive_resolve", kv("ref", "legacy-fd:"+bigFD+"@"+rev))))
	if len(b) > 600_000 {
		t.Fatalf("a 2,000 file resolve is %d bytes", len(b))
	}
	if n := len(mustOK(t, call(t, w.fresh(), "archive_resolve", kv("ref", "legacy-fd:"+bigFD+"@"+rev)))["files"].([]any)); n != 2000 {
		t.Fatalf("resolved %d files", n)
	}
}

func pad(i int) string {
	s := "00000" + itoa(i)
	return s[len(s)-5:]
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func TestArchiveReleaseOf2000Items(t *testing.T) {
	if testing.Short() {
		t.Skip("scale row")
	}
	w := newArchWorld(t)
	var ids []string
	for i := 0; i < 2000; i++ {
		id := "FD-s" + pad(i)[1:]
		write(t, w.root, ".forgia/fd/"+id+".md", legacyDoc(id, "closed", "x"))
		ids = append(ids, "legacy-fd:"+id)
	}
	w.pack(false, ids...)
	var refs []string
	for _, id := range ids {
		refs = append(refs, id+"@"+w.revisionOf(id))
	}
	w.release("big", refs...)
	p := w.fresh()
	rel := mustOK(t, call(t, p, "release_get", kv("name", "big")))
	b, _ := json.Marshal(rel)
	if len(rel["items"].([]any)) != 2000 || len(b) > 400_000 {
		t.Fatalf("release_get of 2000 items: %d items, %d bytes", len(rel["items"].([]any)), len(b))
	}
	rr, _ := json.Marshal(mustOK(t, call(t, p, "archive_resolve", kv("release", "big"))))
	if len(rr) > 600_000 {
		t.Fatalf("resolve of a 2000 item release is %d bytes", len(rr))
	}
}
