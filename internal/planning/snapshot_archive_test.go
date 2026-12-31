//go:build unix

package planning

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

var fixedTime = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

// archiveFiles are one file of every archive tree, with the treatment they get.
var archiveFiles = []struct {
	path string
	meta bool
}{
	{".forgia/archive/packs/pack-20261205-00000001.zip", true},
	{".forgia/archive/packs/pack-20261205-00000001.index.json", true},
	{".forgia/archive/retired/tx-20261205T100000Z-00000001/pack-20261205-00000002.zip", true},
	{".forgia/archive/quarantine/tx-20261205T100000Z-00000002/pack-20261205-00000003.zip", true},
	{".forgia/archive/tmp/tx-20261205T100000Z-00000003/pack-20261205-00000004.zip", true},
	{".forgia/archive/journal/tx-20261205T100000Z-00000003.json", false},
	{".forgia/archive/catalog/fd/FD-aa/" + strings.Repeat("a", 64) + ".json", false},
	{".forgia/archive/releases/r-1.json", false},
	{".forgia/archive/.archive.lock", false},
}

func (p *project) abs(rel string) string { return filepath.Join(p.root, filepath.FromSlash(rel)) }

func (p *project) snap() snapshot {
	p.t.Helper()
	s, err := takeSnapshot(p.root, false)
	if err != nil {
		p.t.Fatal(err)
	}
	return s
}

func (p *project) chtimes(rel string, at time.Time) {
	p.t.Helper()
	if err := os.Chtimes(p.abs(rel), at, at); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) appendTo(rel, extra string) {
	p.t.Helper()
	f, err := os.OpenFile(p.abs(rel), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		p.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(extra); err != nil {
		p.t.Fatal(err)
	}
}

func archiveProject(t *testing.T) *project {
	t.Helper()
	p := newProject(t)
	for _, f := range archiveFiles {
		p.write(f.path, "content of "+filepath.Base(f.path)+"\n")
		p.chtimes(f.path, fixedTime)
	}
	return p
}

func changeOf(changes []Change, path string) (Change, bool) {
	for _, c := range changes {
		if c.Path == path {
			return c, true
		}
	}
	return Change{}, false
}

func TestSnapshotArchiveEntryKinds(t *testing.T) {
	p := archiveProject(t)
	s := p.snap()
	for _, f := range archiveFiles {
		e, ok := s.entries[f.path]
		if !ok {
			t.Fatalf("%s is not in the snapshot", f.path)
		}
		if e.meta != f.meta || (f.meta && (e.sum != "" || e.size == 0 || e.mtime != fixedTime.UnixNano())) || (!f.meta && e.sum == "") {
			t.Errorf("%s: entry %+v, want meta=%v", f.path, e, f.meta)
		}
	}
}

func TestSnapshotNeverOpensMetadataOnlyFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can open any file")
	}
	p := archiveProject(t)
	for _, f := range archiveFiles {
		if f.meta {
			if err := os.Chmod(p.abs(f.path), 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() {
		for _, f := range archiveFiles {
			_ = os.Chmod(p.abs(f.path), 0o644)
		}
	})
	s := p.snap() // hashing an unreadable file would fail the walk
	if len(s.entries) < len(archiveFiles) {
		t.Fatalf("%d entries", len(s.entries))
	}
}

func TestSnapshotMetadataChangesAreModifiedWithoutRevision(t *testing.T) {
	pack := ".forgia/archive/packs/pack-20261205-00000001.zip"
	for name, c := range map[string]struct {
		mutate func(p *project)
		want   string // "" means no change
	}{
		"append changes the size": {func(p *project) { p.appendTo(pack, "more") }, ChangeModified},
		"new mtime, same size":    {func(p *project) { p.chtimes(pack, fixedTime.Add(90*time.Minute)) }, ChangeModified},
		"same size and mtime is not detected": {func(p *project) {
			b, _ := os.ReadFile(p.abs(pack))
			b[0] ^= 0xff
			if err := os.WriteFile(p.abs(pack), b, 0o644); err != nil {
				t.Fatal(err)
			}
			p.chtimes(pack, fixedTime)
		}, ""},
		"deleted": {func(p *project) { p.remove(pack) }, ChangeDeleted},
		"added":   {func(p *project) { p.write(".forgia/archive/packs/pack-20261205-00000009.zip", "new") }, ChangeAdded},
		"growing temp file under tmp": {func(p *project) {
			p.appendTo(".forgia/archive/tmp/tx-20261205T100000Z-00000003/pack-20261205-00000004.zip", "grown")
		}, ChangeModified},
		"quarantined pack changed": {func(p *project) {
			p.appendTo(".forgia/archive/quarantine/tx-20261205T100000Z-00000002/pack-20261205-00000003.zip", "x")
		}, ChangeModified},
		"retired pack changed": {func(p *project) {
			p.chtimes(".forgia/archive/retired/tx-20261205T100000Z-00000001/pack-20261205-00000002.zip", fixedTime.Add(time.Hour))
		}, ChangeModified},
	} {
		t.Run(name, func(t *testing.T) {
			p := archiveProject(t)
			before := p.snap()
			c.mutate(p)
			changes, warnings := diffSnapshots(before, p.snap(), "fd-new")
			if c.want == "" {
				if len(changes) != 0 {
					t.Fatalf("changes: %+v", changes)
				}
				return
			}
			if len(changes) != 1 || changes[0].Change != c.want || changes[0].Revision != "" {
				t.Fatalf("changes: %+v", changes)
			}
			if len(warnings) != 0 {
				t.Fatalf("an archive change added warnings: %v", warnings)
			}
			if b, _ := json.Marshal(changes[0]); strings.Contains(string(b), "revision") {
				t.Fatalf("the change carries a revision: %s", b)
			}
		})
	}
}

func TestSnapshotHashedArchiveFilesReportRevisions(t *testing.T) {
	for _, f := range archiveFiles {
		if f.meta {
			continue
		}
		t.Run(f.path, func(t *testing.T) {
			p := archiveProject(t)
			before := p.snap()
			b, _ := os.ReadFile(p.abs(f.path))
			b[0] ^= 0x01 // one byte, same size
			if err := os.WriteFile(p.abs(f.path), b, 0o644); err != nil {
				t.Fatal(err)
			}
			p.chtimes(f.path, fixedTime) // same size and mtime: only the content differs
			changes, warnings := diffSnapshots(before, p.snap(), "arch-update")
			c, ok := changeOf(changes, f.path)
			if !ok || c.Change != ChangeModified || len(c.Revision) != 64 || len(warnings) != 0 {
				t.Fatalf("changes %+v warnings %v", changes, warnings)
			}
		})
	}
}

// sparse creates a 300 MiB file without allocating it; the test is skipped on a
// file system without sparse files.
func sparse(t *testing.T, p *project, rel string) {
	t.Helper()
	full := p.abs(rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(300 << 20); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int64(st.Blocks)*512 > 64<<20 {
		t.Skip("the file system has no sparse files")
	}
}

func heap() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func TestSnapshotBigPackKeepsChangeDetectionActive(t *testing.T) {
	if maxSnapshotBytes != 256<<20 {
		t.Fatalf("maxSnapshotBytes is %d", maxSnapshotBytes)
	}
	p := archiveProject(t)
	pack := ".forgia/archive/packs/pack-20261205-0000000a.zip"
	sparse(t, p, pack)
	h0 := heap()
	start := time.Now()
	before := p.snap()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the snapshot took %v", d)
	}
	if grown := int64(heap()) - int64(h0); grown > 32<<20 {
		t.Fatalf("the heap grew by %d bytes", grown)
	}
	if before.skipped || len(before.entries) == 0 || before.entries[pack].size != 300<<20 {
		t.Fatalf("change detection is not active: skipped=%v", before.skipped)
	}
	// an ordinary vault change is still seen next to the 300 MiB pack
	p.write(".forgia/fd/FD-9.md", "---\nid: FD-9\nstatus: planned\n---\n")
	changes, _ := diffSnapshots(before, p.snap(), "fd-new")
	if _, ok := changeOf(changes, ".forgia/fd/FD-9.md"); !ok {
		t.Fatalf("changes: %+v", changes)
	}
	p.appendTo(pack, "x")
	changes, _ = diffSnapshots(before, p.snap(), "fd-new")
	if c, ok := changeOf(changes, pack); !ok || c.Change != ChangeModified || c.Revision != "" {
		t.Fatalf("the grown pack: %+v", changes)
	}
}

func TestSnapshotBigHashedFileExceedsTheBudget(t *testing.T) {
	p := archiveProject(t)
	sparse(t, p, ".forgia/archive/catalog/fd/FD-bb/big.json")
	if s := p.snap(); !s.skipped || len(s.entries) != 0 {
		t.Fatalf("300 MiB under a hashed path must set skipped as before: %v %d", s.skipped, len(s.entries))
	}
}

func TestSnapshotFileLimitCountsPackFiles(t *testing.T) {
	old := maxSnapshotFiles
	maxSnapshotFiles = 3
	t.Cleanup(func() { maxSnapshotFiles = old })
	p := newProject(t)
	for i := 0; i < 4; i++ {
		p.write(".forgia/archive/packs/pack-20261205-0000000"+string(rune('1'+i))+".zip", "x")
	}
	if s := p.snap(); !s.skipped {
		t.Fatal("pack files do not count toward the file limit")
	}
}

func TestSnapshotArchiveSymlinkKeepsItsTarget(t *testing.T) {
	p := archiveProject(t)
	link := ".forgia/archive/packs/link.zip"
	if err := os.Symlink("pack-20261205-00000001.zip", p.abs(link)); err != nil {
		t.Fatal(err)
	}
	before := p.snap()
	if e := before.entries[link]; !e.symlink || e.target != "pack-20261205-00000001.zip" || e.meta {
		t.Fatalf("symlink entry: %+v", e)
	}
	if err := os.Remove(p.abs(link)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere.zip", p.abs(link)); err != nil {
		t.Fatal(err)
	}
	changes, _ := diffSnapshots(before, p.snap(), "fd-new")
	if c, ok := changeOf(changes, link); !ok || c.Change != ChangeSymlink {
		t.Fatalf("retargeted symlink: %+v", changes)
	}
}

func TestSnapshotArchiveChangesAreNeverGated(t *testing.T) {
	p := archiveProject(t)
	before := p.snap()
	for _, f := range archiveFiles {
		p.appendTo(f.path, "changed")
	}
	p.write(".forgia/archive/journal/tx-20261205T100000Z-00000004.json", "{}")
	for _, method := range []string{"fd-new", "fd-sdd", "arch-update", "fd-review"} {
		changes, warnings := diffSnapshots(before, p.snap(), method)
		if len(changes) < len(archiveFiles) || len(warnings) != 0 {
			t.Fatalf("%s: %d changes, warnings %v", method, len(changes), warnings)
		}
	}
}
