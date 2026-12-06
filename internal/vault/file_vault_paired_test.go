package vault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// fakeSource is a PairedSource over fixed items; err fails every call.
type fakeSource struct {
	fds  []*FD
	sdds map[string][]*SDD
	err  error
}

func (f *fakeSource) PairedFDs(context.Context) ([]*FD, error) { return f.fds, f.err }
func (f *fakeSource) PairedSDDs(_ context.Context, fd string) ([]*SDD, error) {
	return f.sdds[fd], f.err
}

func pairedFD(dir, id string) *FD {
	return &FD{ID: id, Title: "paired " + id, Status: FDPlanned,
		FilePath: filepath.Join(dir, ".forgia", "fd", id, id+".md")}
}

func pairedSDD(dir, fd, id string) *SDD {
	return &SDD{ID: id, FD: fd, Title: "paired " + id, Status: SDDPlanned,
		FilePath: filepath.Join(dir, ".forgia", "fd", fd, "sdd", id, id+".md")}
}

// pairedVault returns a project with legacy FD-001 (and SDD-001), a paired
// folder FD-p1 with SDD-p1, and a vault opened with a fake source over them.
func pairedVault(t *testing.T) string {
	t.Helper()
	dir, fv := setupTestVault(t)
	ctx := context.Background()
	if err := fv.CreateFD(ctx, &FD{ID: "FD-001", Title: "legacy", Status: FDPlanned, Author: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := fv.CreateSDD(ctx, &SDD{ID: "SDD-001", FD: "FD-001", Title: "legacy sdd", Status: SDDPlanned}); err != nil {
		t.Fatal(err)
	}
	mkdirs(t, dir, ".forgia/fd/FD-p1/sdd/SDD-p1", ".forgia/fd/FD-empty")
	return dir
}

func openBoth(t *testing.T, dir string, src PairedSource) (Vault, Vault) {
	t.Helper()
	plain, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	with, err := OpenWithPaired(dir, src)
	if err != nil {
		t.Fatal(err)
	}
	return plain, with
}

func ids(fds []*FD) []string {
	var out []string
	for _, f := range fds {
		out = append(out, f.ID)
	}
	return out
}

func TestFileVaultListingWithAndWithoutSource(t *testing.T) {
	ctx := context.Background()
	dir := pairedVault(t)
	src := &fakeSource{fds: []*FD{pairedFD(dir, "FD-p1")}, sdds: map[string][]*SDD{"FD-p1": {pairedSDD(dir, "FD-p1", "SDD-p1")}}}
	plain, with := openBoth(t, dir, src)

	legacy, err := plain.ListFDs(ctx)
	if err != nil || !reflect.DeepEqual(ids(legacy), []string{"FD-001"}) {
		t.Fatalf("plain: %v %v", ids(legacy), err)
	}
	all, err := with.ListFDs(ctx)
	if err != nil || !reflect.DeepEqual(ids(all), []string{"FD-001", "FD-p1"}) {
		t.Fatalf("with: %v %v", ids(all), err)
	}
	var iter []string
	for fd := range with.FDs() {
		iter = append(iter, fd.ID)
	}
	if !reflect.DeepEqual(iter, []string{"FD-001", "FD-p1"}) {
		t.Fatalf("FDs(): %v", iter)
	}
	// An empty source yields exactly the legacy output.
	_, empty := openBoth(t, dir, &fakeSource{})
	got, err := empty.ListFDs(ctx)
	if err != nil || !reflect.DeepEqual(got, legacy) {
		t.Fatalf("empty source differs: %v %v", got, err)
	}
	fd, err := with.GetFD(ctx, "FD-p1")
	if err != nil || fd.ID != "FD-p1" || LayoutOf(fd.FilePath) != LayoutPaired {
		t.Fatalf("GetFD paired: %+v %v", fd, err)
	}
	if fd, err = with.GetFD(ctx, "FD-001"); err != nil || fd.ID != "FD-001" {
		t.Fatalf("GetFD legacy: %+v %v", fd, err)
	}
	if _, err = with.GetFD(ctx, "FD-zzz"); err == nil {
		t.Fatal("missing FD must fail")
	}
	// SDDs: legacy under a legacy FD, paired under a paired FD.
	ls, err := with.ListSDDs(ctx, "FD-001")
	if err != nil || len(ls) != 1 || ls[0].ID != "SDD-001" {
		t.Fatalf("legacy SDDs: %v %v", ls, err)
	}
	ps, err := with.ListSDDs(ctx, "FD-p1")
	if err != nil || len(ps) != 1 || ps[0].ID != "SDD-p1" {
		t.Fatalf("paired SDDs: %v %v", ps, err)
	}
	var seq []string
	for s := range with.SDDs("FD-p1") {
		seq = append(seq, s.ID)
	}
	if !reflect.DeepEqual(seq, []string{"SDD-p1"}) {
		t.Fatalf("SDDs(): %v", seq)
	}
	if s, err := with.GetSDD(ctx, "FD-p1", "SDD-p1"); err != nil || s.ID != "SDD-p1" {
		t.Fatalf("GetSDD: %v %v", s, err)
	}
	if _, err := with.GetSDD(ctx, "FD-p1", "SDD-zz"); err == nil {
		t.Fatal("missing SDD must fail")
	}
}

func TestFileVaultCrossLayoutConflicts(t *testing.T) {
	ctx := context.Background()
	t.Run("same id", func(t *testing.T) {
		dir := pairedVault(t)
		_, with := openBoth(t, dir, &fakeSource{fds: []*FD{pairedFD(dir, "FD-001")}})
		_, err := with.ListFDs(ctx)
		wantCode(t, err, CodeConflict)
		_, err = with.GetFD(ctx, "FD-001")
		wantCode(t, err, CodeConflict)
	})
	t.Run("slugged legacy stem", func(t *testing.T) {
		dir, fv := setupTestVault(t)
		touchFD := filepath.Join(dir, ".forgia", "fd", "FD-abc-slug.md")
		if err := os.WriteFile(touchFD, []byte("---\nid: FD-other\ntitle: t\nstatus: planned\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = fv
		mkdirs(t, dir, ".forgia/fd/FD-abc")
		_, with := openBoth(t, dir, &fakeSource{fds: []*FD{pairedFD(dir, "FD-abc")}})
		_, err := with.ListFDs(ctx)
		wantCode(t, err, CodeConflict)
	})
	t.Run("legacy sdds under a paired fd", func(t *testing.T) {
		dir, fv := setupTestVault(t)
		if err := fv.CreateSDD(ctx, &SDD{ID: "SDD-001", FD: "FD-p1", Title: "x", Status: SDDPlanned}); err != nil {
			t.Fatal(err)
		}
		mkdirs(t, dir, ".forgia/fd/FD-p1")
		_, with := openBoth(t, dir, &fakeSource{})
		_, err := with.ListSDDs(ctx, "FD-p1")
		wantCode(t, err, CodeConflict)
		_, err = with.GetSDD(ctx, "FD-p1", "SDD-001")
		wantCode(t, err, CodeConflict)
	})
}

func TestFileVaultSourceErrors(t *testing.T) {
	ctx := context.Background()
	dir := pairedVault(t)
	boom := errors.New("boom")
	_, with := openBoth(t, dir, &fakeSource{err: boom})
	if _, err := with.ListFDs(ctx); !errors.Is(err, boom) {
		t.Fatalf("ListFDs: %v", err)
	}
	if _, err := with.GetFD(ctx, "FD-001"); !errors.Is(err, boom) {
		t.Fatalf("GetFD: %v", err)
	}
	if _, err := with.ListSDDs(ctx, "FD-p1"); !errors.Is(err, boom) {
		t.Fatalf("ListSDDs: %v", err)
	}
	// The iterators log and skip: legacy items remain.
	var got []string
	for fd := range with.FDs() {
		got = append(got, fd.ID)
	}
	if !reflect.DeepEqual(got, []string{"FD-001"}) {
		t.Fatalf("FDs() after a source error: %v", got)
	}
	n := 0
	for range with.SDDs("FD-p1") {
		n++
	}
	if n != 0 {
		t.Fatal("SDDs() must skip a failing source")
	}
}

func TestFileVaultPairedRefusalsLeaveTheTreeUnchanged(t *testing.T) {
	ctx := context.Background()
	dir := pairedVault(t)
	src := &fakeSource{fds: []*FD{pairedFD(dir, "FD-p1")}, sdds: map[string][]*SDD{"FD-p1": {pairedSDD(dir, "FD-p1", "SDD-p1")}}}
	plain, with := openBoth(t, dir, src)
	cases := []struct {
		name string
		do   func(v Vault) error
		code ErrorCode
	}{
		{"create FD on a paired folder", func(v Vault) error { return v.CreateFD(ctx, &FD{ID: "FD-p1", Title: "x"}) }, CodeConflict},
		{"create FD on an empty paired folder", func(v Vault) error { return v.CreateFD(ctx, &FD{ID: "FD-empty", Title: "x"}) }, CodeConflict},
		{"create SDD under a paired FD", func(v Vault) error { return v.CreateSDD(ctx, &SDD{ID: "SDD-009", FD: "FD-p1", Title: "x"}) }, CodePreconditionFailed},
		{"update paired FD by item", func(v Vault) error { return v.UpdateFD(ctx, pairedFD(dir, "FD-p1")) }, CodePreconditionFailed},
		{"update FD by id with paired folder", func(v Vault) error { return v.UpdateFD(ctx, &FD{ID: "FD-p1", Title: "x"}) }, CodePreconditionFailed},
		{"update FD with a path inside a paired folder", func(v Vault) error {
			return v.UpdateFD(ctx, &FD{ID: "FD-zz", FilePath: filepath.Join(dir, ".forgia/fd/FD-p1/FD-p1.md")})
		}, CodePreconditionFailed},
		{"update paired SDD by item", func(v Vault) error { return v.UpdateSDD(ctx, pairedSDD(dir, "FD-p1", "SDD-p1")) }, CodePreconditionFailed},
		{"update SDD by id under a paired FD", func(v Vault) error { return v.UpdateSDD(ctx, &SDD{ID: "SDD-001", FD: "FD-p1"}) }, CodePreconditionFailed},
		{"update SDD with a path inside a paired folder", func(v Vault) error {
			return v.UpdateSDD(ctx, &SDD{ID: "SDD-p1", FD: "FD-q", FilePath: filepath.Join(dir, ".forgia/fd/FD-p1/sdd/SDD-p1/SDD-p1.md")})
		}, CodePreconditionFailed},
	}
	for _, tc := range cases {
		for name, v := range map[string]Vault{"plain": plain, "source": with} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				before := snapshot(t, dir)
				wantCode(t, tc.do(v), tc.code)
				if after := snapshot(t, dir); after != before {
					t.Fatalf("tree changed by a refused write")
				}
			})
		}
	}
	// A legacy item is still writable on both vaults.
	for i, v := range []Vault{plain, with} {
		fd, err := v.GetFD(ctx, "FD-001")
		if err != nil {
			t.Fatal(err)
		}
		fd.Status = FDApproved
		if err := v.UpdateFD(ctx, fd); err != nil {
			t.Fatalf("legacy update: %v", err)
		}
		if err := v.CreateFD(ctx, &FD{ID: "FD-new" + string(rune('a'+i)), Title: "n"}); err != nil {
			t.Fatalf("legacy create: %v", err)
		}
	}
}
