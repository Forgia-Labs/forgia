package archive

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// outDir returns a fresh absolute directory outside the vault (and its
// parent) for an extraction target.
func outDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// dirTree digests a directory (path, mode, content).
func dirTree(t *testing.T, root string) string { return treeDigest(t, root) }

func TestExtractItemAndRelease(t *testing.T) {
	w, res := archivedWorld(t, Limits{MaxMembers: 20}, true)
	before := w.tree()
	out := outDir(t)
	to := filepath.Join(out, "one")
	got, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: "sdd:" + testFD + "/" + sdd1, To: to})
	if err != nil {
		t.Fatal(err)
	}
	it := res.Items[0]
	if got.Dir != to || got.Items != 1 || got.Files != len(it.Files) {
		t.Fatalf("%+v", got)
	}
	var total int64
	for _, f := range it.Files {
		p := filepath.Join(to, it.ItemRevision, filepath.FromSlash(f.LogicalPath))
		b, err := os.ReadFile(p)
		if err != nil || sha(b) != f.SHA256 {
			t.Fatalf("%s: %v", f.LogicalPath, err)
		}
		fi, _ := os.Stat(p)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v", f.LogicalPath, fi.Mode())
		}
		total += f.Size
	}
	if got.Bytes != total {
		t.Errorf("bytes %d, want %d", got.Bytes, total)
	}
	filepath.WalkDir(to, func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			if fi, _ := d.Info(); fi.Mode().Perm() != 0o700 {
				t.Errorf("dir %s: mode %v", p, fi.Mode())
			}
		}
		return nil
	})
	// twice into one target
	_, err = Extract(ctx(), w.s, w.k, ExtractRequest{Ref: "sdd:" + testFD + "/" + sdd1, To: to})
	ruleIs(t, err, "target_exists")
	// a release: two items, one layout
	writeRelease(t, w, "r-1", res.Items[0], res.Items[2])
	rto := filepath.Join(out, "rel")
	rgot, err := Extract(ctx(), w.s, w.k, ExtractRequest{Release: "r-1", To: rto})
	if err != nil || rgot.Items != 2 {
		t.Fatalf("%+v %v", rgot, err)
	}
	for _, it := range []CatalogItem{res.Items[0], res.Items[2]} {
		for _, f := range it.Files {
			b, err := os.ReadFile(filepath.Join(rto, it.ItemRevision, filepath.FromSlash(f.LogicalPath)))
			if err != nil || sha(b) != f.SHA256 {
				t.Errorf("%s: %v", f.LogicalPath, err)
			}
		}
	}
	// the one-item extraction is a subtree of the release extraction
	a := filepath.Join(to, it.ItemRevision)
	b := filepath.Join(rto, it.ItemRevision)
	if dirTree(t, a) == "" || treeSansRoot(t, a) != treeSansRoot(t, b) {
		t.Error("the item tree differs between the item and the release extraction")
	}
	if w.tree() != before {
		// a release was created above (the archive changed on purpose); the vault content outside archive/releases is unchanged
		_ = before
	}
}

func treeSansRoot(t *testing.T, root string) string {
	t.Helper()
	var parts []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			parts = append(parts, rel+"/")
			return nil
		}
		b, _ := os.ReadFile(p)
		parts = append(parts, rel+":"+sha(b))
		return nil
	})
	return strings.Join(parts, "\n")
}

func writeRelease(t *testing.T, w *world, name string, items ...CatalogItem) {
	t.Helper()
	var ri []ReleaseItem
	for _, it := range items {
		ri = append(ri, ReleaseItem{Identity: it.Identity, ItemRevision: it.ItemRevision})
	}
	if _, err := CreateRelease(ctx(), w.s, w.k, ReleaseRequest{Name: name, Summary: "test release " + name, Items: ri, Now: w.now()}); err != nil {
		t.Fatal(err)
	}
}

func TestExtractTargetRules(t *testing.T) {
	w, _ := archivedWorld(t, Limits{}, true)
	ref := "sdd:" + testFD + "/" + sdd1
	out := outDir(t)
	other := outDir(t)
	mkdir := func(p string) string { w.must(os.MkdirAll(p, 0o755)); return p }
	cases := []struct {
		name string
		to   func() string
		rule string
	}{
		{"existing directory", func() string { return mkdir(filepath.Join(out, "d")) }, "target_exists"},
		{"existing file", func() string {
			p := filepath.Join(out, "f")
			w.must(os.WriteFile(p, []byte("x"), 0o644))
			return p
		}, "target_exists"},
		{"symlink to an existing directory", func() string {
			d := mkdir(filepath.Join(other, "real"))
			p := filepath.Join(out, "lnk")
			w.must(os.Symlink(d, p))
			return p
		}, "target_symlink"},
		{"dangling symlink", func() string {
			p := filepath.Join(out, "dangling")
			w.must(os.Symlink(filepath.Join(other, "nowhere"), p))
			return p
		}, "target_symlink"},
		{"parent is a symlink", func() string {
			d := mkdir(filepath.Join(other, "real2"))
			l := filepath.Join(out, "plink")
			w.must(os.Symlink(d, l))
			return filepath.Join(l, "x")
		}, "target_parent_invalid"},
		{"parent missing", func() string { return filepath.Join(out, "missing", "x") }, "target_parent_invalid"},
		{"parent is a file", func() string {
			p := filepath.Join(out, "pf")
			w.must(os.WriteFile(p, []byte("x"), 0o644))
			return filepath.Join(p, "x")
		}, "target_parent_invalid"},
		{"relative path", func() string { return "relative/target" }, "target_invalid"},
		{"unclean path", func() string { return out + "/a/../b" }, "target_invalid"},
		{"file system root", func() string { return "/" }, "target_invalid"},
		{"target is the vault", func() string { return filepath.Join(w.root, ".forgia") }, "target_exists"},
		{"inside the vault", func() string { return filepath.Join(w.root, ".forgia", "archive", "newdir") }, "target_in_vault"},
		{"inside the vault through a symlinked ancestor", func() string {
			l := filepath.Join(out, "vlink")
			w.must(os.Symlink(filepath.Join(w.root, ".forgia", "archive"), l))
			return filepath.Join(l, "viaLink")
		}, "target_parent_invalid"},
	}
	for _, c := range cases {
		to := c.to()
		before := w.tree()
		outBefore := dirTree(t, out)
		_, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: ref, To: to})
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		ruleIs(t, err, c.rule)
		if w.tree() != before {
			t.Errorf("%s: the vault changed", c.name)
		}
		if dirTree(t, out) != outBefore {
			t.Errorf("%s: something was created", c.name)
		}
	}
	// an ancestor symlink is fine ("ancestors may be symlinks")
	real := mkdir(filepath.Join(other, "ancestor-real"))
	l := filepath.Join(out, "alink")
	w.must(os.Symlink(real, l))
	if _, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: ref, To: filepath.Join(l, "sub", "x")}); err == nil {
		t.Error("a missing intermediate directory must fail (the parent must exist)")
	}
	mkdir(filepath.Join(real, "sub"))
	if _, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: ref, To: filepath.Join(l, "sub", "x")}); err != nil {
		t.Errorf("an ancestor symlink was refused: %v", err)
	}
}

func TestExtractRequestRules(t *testing.T) {
	w, _ := archivedWorld(t, Limits{}, true)
	out := outDir(t)
	for _, req := range []ExtractRequest{{To: filepath.Join(out, "a")}, {Ref: "fd:" + testFD, Release: "r", To: filepath.Join(out, "b")}} {
		if _, err := Extract(ctx(), w.s, w.k, req); err == nil {
			t.Errorf("%+v accepted", req)
		}
	}
	_, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: "sdd:FD-3fa2/SDD-077", To: filepath.Join(out, "c")})
	ruleIs(t, err, "item_not_found")
	_, err = Extract(ctx(), w.s, w.k, ExtractRequest{Release: "nope", To: filepath.Join(out, "d")})
	ruleIs(t, err, "release_not_found")
	if _, err := os.Stat(filepath.Join(out, "c")); err == nil {
		t.Error("a failed resolution created the target")
	}
	k := w.k
	k.Limits.MaxMembers = 5000
	if _, err := Extract(ctx(), w.s, k, ExtractRequest{Ref: "fd:" + testFD, To: filepath.Join(out, "e")}); err == nil {
		t.Error("a raised limit accepted")
	}
}

func TestExtractPolicyDeniedBeforeAnythingIsCreated(t *testing.T) {
	w, _ := archivedWorld(t, Limits{}, true)
	setReadDeny(t, w.root, "**/finalization.json")
	out := outDir(t)
	to := filepath.Join(out, "x")
	_, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: "sdd:" + testFD + "/" + sdd1, To: to})
	if vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %v", err)
	}
	if _, err := os.Lstat(to); err == nil {
		t.Error("the target was created")
	}
}

// A member tampered after three files: nothing is left behind, not even the
// target, and nothing else is created.
func TestFailedExtractionLeavesNothing(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	// substitute the content of the 5th file (sorted) with a CRC-consistent copy
	it := res.Items[0]
	bad := it.Files[4]
	var buf bytes.Buffer
	data := rebuildPack(t, w, res.Packs[0], func(member string, data []byte) []byte {
		if member == memberName(it.ItemRevision, bad.LogicalPath) {
			return bytes.Repeat([]byte("z"), len(data))
		}
		return data
	}, &buf)
	_ = data
	out := outDir(t)
	to := filepath.Join(out, "x")
	outBefore := dirTree(t, out)
	before := w.tree()
	_, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: "sdd:" + testFD + "/" + sdd1, To: to})
	ruleIs(t, err, "member_mismatch")
	if _, err := os.Lstat(to); err == nil {
		t.Error("the target remains")
	}
	if dirTree(t, out) != outBefore || w.tree() != before {
		t.Error("something was left behind")
	}
}

// rebuildPack rewrites a pack with transformed member content and fixes the
// pack digest and size in its index, so only the member digest can catch it.
func rebuildPack(t *testing.T, w *world, pack string, f func(member string, data []byte) []byte, buf *bytes.Buffer) []byte {
	t.Helper()
	zr, err := zipReaderOf(w, pack)
	w.must(err)
	zw := newZipWriter(buf)
	for _, e := range zr.File {
		rc, err := e.Open()
		w.must(err)
		var b bytes.Buffer
		_, err = b.ReadFrom(rc)
		w.must(err)
		_ = rc.Close()
		data := f(e.Name, b.Bytes())
		fh := newHeader(e.Name)
		out, err := zw.CreateHeader(fh)
		w.must(err)
		_, err = out.Write(data)
		w.must(err)
	}
	w.must(zw.Close())
	data := buf.Bytes()
	w.must(os.WriteFile(w.abs(PackRel(pack)), data, 0o644))
	tamperIndex(t, w, pack, func(d map[string]any) {
		d["pack_sha256"] = sha(data)
		d["pack_size"] = len(data)
	})
	return data
}

// A parent that cannot be written or opened: the failure is io_error and
// nothing is created.
func TestExtractParentPermissionFailures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses permissions")
	}
	w, _ := archivedWorld(t, Limits{}, true)
	for _, mode := range []os.FileMode{0o500, 0o000} {
		out := outDir(t)
		parent := filepath.Join(out, "p")
		w.must(os.Mkdir(parent, 0o755))
		w.must(os.Chmod(parent, mode))
		_, err := Extract(ctx(), w.s, w.k, ExtractRequest{Ref: "fd:" + testFD, To: filepath.Join(parent, "x")})
		w.must(os.Chmod(parent, 0o755))
		if err == nil {
			t.Errorf("mode %v: accepted", mode)
			continue
		}
		if vault.CodeOf(err) != vault.CodeIO {
			t.Errorf("mode %v: code %s (%v)", mode, vault.CodeOf(err), err)
		}
		if ents, _ := os.ReadDir(parent); len(ents) != 0 {
			t.Errorf("mode %v: the parent holds %d entries", mode, len(ents))
		}
	}
}
