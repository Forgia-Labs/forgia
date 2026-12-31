//go:build unix

package planning

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-001: the snapshots of `forgia skill` in a managed vault. The
// resolver has verified every indexed guide during composition; the two
// snapshots record the files under .forgia/steering/ and under a leftover
// .forgia/dev-guide/ by path, size and mtime and never open them. In an
// unmanaged vault every file is hashed as before.

// fd017SnapshotFiles are one file of each kind, with the treatment a managed
// snapshot gives it.
var fd017SnapshotFiles = []struct {
	path string
	meta bool
}{
	{".forgia/steering/alpha-guides/1.0.0/docs/one.md", true},
	{".forgia/steering/alpha-guides/1.0.0/manifest.json", true},
	{".forgia/steering/pins.json", true},
	{".forgia/dev-guide/coding-conventions.md", true},
	{".forgia/dev-guide/lang/go.md", true},
	{".forgia/steering.toml", false},
	{".forgia/steering-notes.md", false}, // not below steering/
	{".forgia/dev-guide.md", false},      // not below dev-guide/
	{".forgia/constitution.md", false},
	{".forgia/fd/FD-001-topic.md", false},
	{".forgia/architecture/dev-guide/x.yaml", false},
}

func fd017SnapshotProject(t *testing.T) *project {
	t.Helper()
	p := newProject(t)
	for _, f := range fd017SnapshotFiles {
		p.write(f.path, "content of "+f.path+"\n")
		p.chtimes(f.path, fixedTime)
	}
	return p
}

func (p *project) snapManaged() snapshot {
	p.t.Helper()
	s, err := takeSnapshot(p.root, true)
	if err != nil {
		p.t.Fatal(err)
	}
	return s
}

// The two trees are metadata-only in a managed vault and only there;
// .forgia/steering.toml and everything outside the two trees is hashed.
func TestFD017ManagedSnapshotTreatment(t *testing.T) {
	p := fd017SnapshotProject(t)
	managed, unmanaged := p.snapManaged(), p.snap()
	for _, f := range fd017SnapshotFiles {
		e, ok := managed.entries[f.path]
		if !ok {
			t.Fatalf("%s is not in the managed snapshot", f.path)
		}
		if e.meta != f.meta || (f.meta && (e.sum != "" || e.size == 0 || e.mtime != fixedTime.UnixNano())) || (!f.meta && e.sum == "") {
			t.Errorf("managed: %s: entry %+v, want meta=%v", f.path, e, f.meta)
		}
		u, ok := unmanaged.entries[f.path]
		if !ok || u.meta || u.sum != vault.Revision([]byte("content of "+f.path+"\n")) {
			t.Errorf("unmanaged: %s: entry %+v, want the SHA-256 of the file", f.path, u)
		}
	}
	if len(managed.entries) != len(unmanaged.entries) {
		t.Errorf("%d entries managed, %d unmanaged", len(managed.entries), len(unmanaged.entries))
	}
}

// A managed snapshot never opens a file of the two trees: files that cannot
// be opened do not fail it. The unmanaged snapshot of the same tree hashes
// them and fails.
func TestFD017ManagedSnapshotNeverOpensGuidesOrDevGuide(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can open any file")
	}
	p := fd017SnapshotProject(t)
	for _, f := range fd017SnapshotFiles {
		if f.meta {
			if err := os.Chmod(p.abs(f.path), 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() {
		for _, f := range fd017SnapshotFiles {
			_ = os.Chmod(p.abs(f.path), 0o644)
		}
	})
	if s := p.snapManaged(); len(s.entries) < len(fd017SnapshotFiles) {
		t.Fatalf("%d entries", len(s.entries))
	}
	if _, err := takeSnapshot(p.root, false); err == nil {
		t.Fatal("the unmanaged snapshot did not open the files of the two trees")
	}
}

// Additions, removals and metadata changes under the two trees are still
// reported in a managed vault, without a revision. A rewrite that keeps size
// and mtime is not noticed there (the resolver refuses such a guide at the
// next run); the same rewrite of .forgia/steering.toml, or of any of these
// files in an unmanaged vault, is noticed, because those are hashed.
func TestFD017ManagedSnapshotChanges(t *testing.T) {
	const guide, devGuide, manifest = ".forgia/steering/alpha-guides/1.0.0/docs/one.md", ".forgia/dev-guide/lang/go.md", ".forgia/steering.toml"
	sameSizeAndTime := func(p *project, rel string) {
		b, err := os.ReadFile(p.abs(rel))
		if err != nil {
			p.t.Fatal(err)
		}
		b[0] ^= 0x01
		if err := os.WriteFile(p.abs(rel), b, 0o644); err != nil {
			p.t.Fatal(err)
		}
		p.chtimes(rel, fixedTime)
	}
	type want struct{ path, change string }
	for name, c := range map[string]struct {
		mutate    func(p *project)
		managed   []want
		unmanaged []want
	}{
		"added": {
			func(p *project) {
				p.write(".forgia/steering/alpha-guides/1.0.0/docs/new.md", "new\n")
				p.write(".forgia/dev-guide/lang/new.md", "new\n")
			},
			[]want{{".forgia/dev-guide/lang/new.md", ChangeAdded}, {".forgia/steering/alpha-guides/1.0.0/docs/new.md", ChangeAdded}},
			[]want{{".forgia/dev-guide/lang/new.md", ChangeAdded}, {".forgia/steering/alpha-guides/1.0.0/docs/new.md", ChangeAdded}},
		},
		"removed": {
			func(p *project) {
				for _, rel := range []string{guide, devGuide} {
					if err := os.Remove(p.abs(rel)); err != nil {
						p.t.Fatal(err)
					}
				}
			},
			[]want{{devGuide, ChangeDeleted}, {guide, ChangeDeleted}},
			[]want{{devGuide, ChangeDeleted}, {guide, ChangeDeleted}},
		},
		"append changes the size": {
			func(p *project) { p.appendTo(guide, "more"); p.appendTo(devGuide, "more") },
			[]want{{devGuide, ChangeModified}, {guide, ChangeModified}},
			[]want{{devGuide, ChangeModified}, {guide, ChangeModified}},
		},
		"new mtime, same size": {
			func(p *project) {
				p.chtimes(guide, fixedTime.Add(90*time.Minute))
				p.chtimes(devGuide, fixedTime.Add(90*time.Minute))
			},
			[]want{{devGuide, ChangeModified}, {guide, ChangeModified}},
			nil, // hashed files: the same bytes are no change
		},
		"same size and mtime": {
			func(p *project) {
				sameSizeAndTime(p, guide)
				sameSizeAndTime(p, devGuide)
				sameSizeAndTime(p, manifest)
			},
			[]want{{manifest, ChangeModified}},
			[]want{{devGuide, ChangeModified}, {manifest, ChangeModified}, {guide, ChangeModified}},
		},
	} {
		for _, managed := range []bool{true, false} {
			kind, wants := "unmanaged", c.unmanaged
			if managed {
				kind, wants = "managed", c.managed
			}
			t.Run(name+"/"+kind, func(t *testing.T) {
				p := fd017SnapshotProject(t)
				before, err := takeSnapshot(p.root, managed)
				if err != nil {
					t.Fatal(err)
				}
				c.mutate(p)
				after, err := takeSnapshot(p.root, managed)
				if err != nil {
					t.Fatal(err)
				}
				changes, warnings := diffSnapshots(before, after, "fd-review")
				if len(warnings) != 0 {
					t.Errorf("warnings: %v", warnings)
				}
				if len(changes) != len(wants) {
					t.Fatalf("changes = %+v, want %+v", changes, wants)
				}
				for i, w := range wants {
					got := changes[i]
					if got.Path != w.path || got.Change != w.change {
						t.Fatalf("changes = %+v, want %+v", changes, wants)
					}
					meta := managed && got.Path != manifest
					hashed := got.Change != ChangeDeleted && !meta
					if (got.Revision != "") != hashed {
						t.Errorf("%s: revision %q, hashed=%v", got.Path, got.Revision, hashed)
					}
				}
			})
		}
	}
}

func fd017CommandProfile(f fake) Profile {
	return Profile{Name: "probe", Adapter: AdapterCommand, Command: f.path}
}

// The vault kind is resolved once, at composition, and both snapshots of a
// run use it. A harness that removes the manifest of a managed vault does not
// turn the second snapshot into a hashing one: the guide it made unreadable
// is not opened, and the run reports the removal.
func TestFD017RunKeepsTheVaultKindForBothSnapshots(t *testing.T) {
	alpha := steeringtest.Build(t, steeringtest.MarkedSpec("alpha-guides", "1.0.0", "one", "two"))

	t.Run("managed at composition", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can open any file")
		}
		p := newProject(t)
		steeringtest.ManagedVault(t, p.root, alpha)
		p.write(".forgia/dev-guide/lang/go.md", "DEV-GUIDE-MARKER\n")
		guide := p.abs(alpha.Path("two"))
		t.Cleanup(func() { _ = os.Chmod(guide, 0o644) })
		f := newFake(t, "harness", "rm .forgia/steering.toml\nchmod 000 '"+guide+"'\nchmod 000 .forgia/dev-guide/lang/go.md")
		t.Cleanup(func() { _ = os.Chmod(p.abs(".forgia/dev-guide/lang/go.md"), 0o644) })
		req := p.request(f, fd017CommandProfile(f))
		req.Method = "fd-review"
		res, err := Run(context.Background(), req)
		if err != nil || res.Outcome != OutcomeCompleted {
			t.Fatalf("run: %+v %v", res, err)
		}
		for _, w := range res.Warnings {
			if strings.Contains(w, "change detection") {
				t.Fatalf("the second snapshot opened a file of the two trees: %q", w)
			}
		}
		if len(res.VaultChanges) != 1 || res.VaultChanges[0] != (Change{Path: ".forgia/steering.toml", Change: ChangeDeleted}) {
			t.Fatalf("vault changes = %+v", res.VaultChanges)
		}
	})

	// The reverse: a harness that writes a manifest into an unmanaged vault
	// does not turn the second snapshot into a metadata one; the Dev Guide
	// file it rewrote with the same size and mtime is still noticed.
	t.Run("unmanaged at composition", func(t *testing.T) {
		p := newProject(t)
		p.write(".forgia/dev-guide/lang/go.md", "DEV-GUIDE-MARKER\n")
		p.chtimes(".forgia/dev-guide/lang/go.md", fixedTime)
		f := newFake(t, "harness", "printf 'schema = 1\\n' > .forgia/steering.toml\n"+
			"printf 'dev-guide-marker\\n' > .forgia/dev-guide/lang/go.md\n"+
			"TZ=UTC touch -t 202612051000.00 .forgia/dev-guide/lang/go.md")
		req := p.request(f, fd017CommandProfile(f))
		req.Method = "fd-review"
		res, err := Run(context.Background(), req)
		if err != nil || res.Outcome != OutcomeCompleted {
			t.Fatalf("run: %+v %v", res, err)
		}
		info, err := os.Stat(p.abs(".forgia/dev-guide/lang/go.md"))
		if err != nil || !info.ModTime().Equal(fixedTime) || info.Size() != int64(len("DEV-GUIDE-MARKER\n")) {
			t.Fatalf("the harness did not keep size and mtime: %v %v", info, err)
		}
		want := []Change{
			{Path: ".forgia/dev-guide/lang/go.md", Change: ChangeModified, Revision: vault.Revision([]byte("dev-guide-marker\n"))},
			{Path: ".forgia/steering.toml", Change: ChangeAdded, Revision: vault.Revision([]byte("schema = 1\n"))},
		}
		if len(res.VaultChanges) != 2 || res.VaultChanges[0] != want[0] || res.VaultChanges[1] != want[1] {
			t.Fatalf("vault changes = %+v, want %+v", res.VaultChanges, want)
		}
	})
}
