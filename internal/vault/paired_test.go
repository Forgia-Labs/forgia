package vault

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mkdirs(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, r := range rels {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(r)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func touch(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPairedFDIDsAndSDDIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cases := []struct {
		name    string
		dirs    []string
		files   []string
		links   map[string]string
		want    []string
		wantErr ErrorCode
	}{
		{name: "none", want: nil},
		{name: "valid sorted", dirs: []string{".forgia/fd/FD-b2", ".forgia/fd/FD-a1"}, want: []string{"FD-a1", "FD-b2"}},
		{name: "invalid names ignored", dirs: []string{".forgia/fd/FD-", ".forgia/fd/FD-toolongtoolong1", ".forgia/fd/_templates", ".forgia/fd/fd-1", ".forgia/fd/FD-1-slug"}, want: nil},
		{name: "legacy files ignored", files: []string{".forgia/fd/FD-001.md", ".forgia/fd/FD-002-title.md", ".forgia/fd/FD-001-threat-model.md"}, want: nil},
		{name: "empty folder reserved", dirs: []string{".forgia/fd/FD-9"}, want: []string{"FD-9"}},
		{name: "file named like an id is conflict", files: []string{".forgia/fd/FD-7"}, wantErr: CodeConflict},
		{name: "symlink named like an id is conflict", links: map[string]string{".forgia/fd/FD-8": "elsewhere"}, wantErr: CodeConflict},
		{name: "dir beside legacy", dirs: []string{".forgia/fd/FD-5"}, files: []string{".forgia/fd/FD-006.md"}, want: []string{"FD-5"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, root := initProject(t)
			mkdirs(t, root, tc.dirs...)
			for _, f := range tc.files {
				touch(t, root, f)
			}
			for l, target := range tc.links {
				if err := os.Symlink(target, filepath.Join(root, filepath.FromSlash(l))); err != nil {
					t.Skip("symlinks unavailable")
				}
			}
			got, err := PairedFDIDs(ctx, s)
			if tc.wantErr != "" {
				wantCode(t, err, tc.wantErr)
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v err %v want %v", got, err, tc.want)
			}
		})
	}

	t.Run("no fd directory", func(t *testing.T) {
		s, root := newProject(t)
		_ = root
		if got, err := PairedFDIDs(ctx, s); err != nil || got != nil {
			t.Fatalf("got %v %v", got, err)
		}
	})
	t.Run("sdd ids", func(t *testing.T) {
		s, root := initProject(t)
		mkdirs(t, root, ".forgia/fd/FD-1/sdd/SDD-002", ".forgia/fd/FD-1/sdd/SDD-001", ".forgia/fd/FD-1/sdd/notes")
		touch(t, root, ".forgia/fd/FD-1/sdd/SDD-003.md")
		got, err := PairedSDDIDs(ctx, s, "FD-1")
		if err != nil || !reflect.DeepEqual(got, []string{"SDD-001", "SDD-002"}) {
			t.Fatalf("got %v %v", got, err)
		}
		if got, err := PairedSDDIDs(ctx, s, "FD-2"); err != nil || got != nil {
			t.Fatalf("missing sdd dir: %v %v", got, err)
		}
	})
	t.Run("sdd ids invalid fd", func(t *testing.T) {
		s, _ := initProject(t)
		_, err := PairedSDDIDs(ctx, s, "../x")
		wantCode(t, err, CodeInvalidInput)
	})
	t.Run("sdd entry symlink conflict", func(t *testing.T) {
		s, root := initProject(t)
		mkdirs(t, root, ".forgia/fd/FD-1/sdd")
		if err := os.Symlink("x", filepath.Join(root, ".forgia/fd/FD-1/sdd/SDD-001")); err != nil {
			t.Skip("symlinks unavailable")
		}
		_, err := PairedSDDIDs(ctx, s, "FD-1")
		wantCode(t, err, CodeConflict)
	})
}

func rec(id, p string) *Record { return &Record{ID: id, Path: p} }

func TestIDOccupiedAnyNextSDDIDAnyPairedConflicts(t *testing.T) {
	t.Parallel()
	recs := []*Record{rec("FD-006", ".forgia/fd/FD-006-title.md"), rec("FD-007", ".forgia/fd/FD-007.md"), rec("OTHER", ".forgia/fd/FD-008-slug.md")}
	sdds := []*Record{rec("SDD-001", ".forgia/sdd/FD-006/SDD-001.md"), rec("SDD-004", ".forgia/sdd/FD-006/SDD-004-x.md")}

	occ := []struct {
		name   string
		recs   []*Record
		paired []string
		id     string
		want   bool
	}{
		{"legacy declared", recs, nil, "FD-007", true},
		{"legacy slugged stem", recs, nil, "FD-006", true},
		{"legacy stem differs from declared", recs, nil, "FD-008", true},
		{"free", recs, nil, "FD-009", false},
		{"paired folder", recs, []string{"FD-9"}, "FD-9", true},
		{"paired folder slugged prefix", nil, []string{"FD-9-x"}, "FD-9", true},
		{"paired other", nil, []string{"FD-91"}, "FD-9", false},
		{"nothing", nil, nil, "FD-1", false},
		{"both layouts", recs, []string{"FD-006"}, "FD-006", true},
		{"prefix is not substring", recs, []string{"FD-0061"}, "FD-006", true},
		{"sdd legacy", sdds, nil, "SDD-004", true},
		{"sdd paired", nil, []string{"SDD-010"}, "SDD-010", true},
		{"sdd free with paired", sdds, []string{"SDD-010"}, "SDD-011", false},
	}
	for _, tc := range occ {
		t.Run("occupied/"+tc.name, func(t *testing.T) {
			if got := IDOccupiedAny(tc.recs, tc.paired, tc.id); got != tc.want {
				t.Fatalf("IDOccupiedAny(%s) = %v", tc.id, got)
			}
		})
	}
	next := []struct {
		name   string
		recs   []*Record
		paired []string
		want   string
	}{
		{"empty", nil, nil, "SDD-001"},
		{"legacy only", sdds, nil, "SDD-005"},
		{"paired only", nil, []string{"SDD-002", "SDD-007"}, "SDD-008"},
		{"paired beats legacy", sdds, []string{"SDD-009"}, "SDD-010"},
		{"legacy beats paired", sdds, []string{"SDD-002"}, "SDD-005"},
		{"non numeric ignored", nil, []string{"SDD-abc"}, "SDD-001"},
	}
	for _, tc := range next {
		t.Run("next/"+tc.name, func(t *testing.T) {
			if got := NextSDDIDAny(tc.recs, tc.paired); got != tc.want {
				t.Fatalf("NextSDDIDAny = %s want %s", got, tc.want)
			}
			if len(tc.paired) == 0 && NextSDDID(tc.recs) != tc.want {
				t.Fatal("legacy NextSDDID changed")
			}
		})
	}
	conf := []struct {
		name   string
		recs   []*Record
		paired []string
		want   []string
	}{
		{"none", recs, []string{"FD-1"}, nil},
		{"declared", recs, []string{"FD-007", "FD-1"}, []string{"FD-007"}},
		{"slugged", recs, []string{"FD-006"}, []string{"FD-006"}},
		{"sorted unique", recs, []string{"FD-007", "FD-006"}, []string{"FD-006", "FD-007"}},
		{"no paired", recs, nil, nil},
	}
	for _, tc := range conf {
		t.Run("conflicts/"+tc.name, func(t *testing.T) {
			if got := PairedConflicts(tc.recs, tc.paired); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("PairedConflicts = %v want %v", got, tc.want)
			}
		})
	}
}

func TestPairedPathHelpers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path   string
		paired bool
		fd     string
		sdd    string
	}{
		{".forgia/fd/FD-1/FD-1.md", true, "FD-1", ""},
		{".forgia/fd/FD-1/lifecycle.json", true, "FD-1", ""},
		{".forgia/fd/FD-1/sdd/SDD-2/SDD-2.json", true, "FD-1", "SDD-2"},
		{"/tmp/p/.forgia/fd/FD-1/FD-1.md", true, "FD-1", ""},
		{`C:\p\.forgia\fd\FD-1\FD-1.md`, true, "FD-1", ""},
		{".forgia/fd/FD-1.md", false, "", ""},
		{".forgia/fd/FD-1-slug.md", false, "", ""},
		{".forgia/fd/_templates/x.md", false, "", ""},
		{".forgia/sdd/FD-1/SDD-1.md", false, "", ""},
		{".forgia/fd/FD-1", false, "", ""},
		{"/tmp/fd/FD-9/x/.forgia/fd/FD-1.md", false, "", ""},
		{"fd/FD-3/FD-3.md", true, "FD-3", ""},
	}
	for _, tc := range cases {
		if got := IsPairedPath(tc.path); got != tc.paired {
			t.Errorf("IsPairedPath(%q) = %v", tc.path, got)
		}
		if (LayoutOf(tc.path) == LayoutPaired) != tc.paired {
			t.Errorf("LayoutOf(%q)", tc.path)
		}
		fd, sdd, ok := PairedPathIDs(tc.path)
		if ok != tc.paired || fd != tc.fd || sdd != tc.sdd {
			t.Errorf("PairedPathIDs(%q) = %q %q %v", tc.path, fd, sdd, ok)
		}
	}
	if pairedFolderExists(t.TempDir(), "") || pairedFolderExists(t.TempDir(), "a/b") || pairedFolderExists(t.TempDir(), "..") {
		t.Error("unsafe folder names must not exist")
	}
}
