package boardsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

type fakeSource struct {
	fds  []*vault.FD
	sdds map[string][]*vault.SDD
	err  error
}

func (f *fakeSource) PairedFDs(context.Context) ([]*vault.FD, error) { return f.fds, f.err }
func (f *fakeSource) PairedSDDs(_ context.Context, fd string) ([]*vault.SDD, error) {
	return f.sdds[fd], f.err
}

func digest(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, _ := d.Info()
		sum := ""
		if info.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			h := sha256.Sum256(b)
			sum = hex.EncodeToString(h[:])
		}
		rel, _ := filepath.Rel(root, p)
		lines = append(lines, rel+" "+info.Mode().String()+" "+sum)
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func pfd(dir, id string, st vault.FDStatus) *vault.FD {
	return &vault.FD{ID: id, Title: "paired " + id, Status: st, Author: "planner",
		FilePath: filepath.Join(dir, ".forgia", "fd", id, id+".md")}
}

// pairedProject has legacy FD-leg (with SDD-L1) and paired FD-p1 (with SDD-P1).
func pairedProject(t *testing.T, st vault.FDStatus, src *fakeSource) (string, vault.Vault) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	plain, err := vault.InitVault(ctx, dir, vault.InitOptions{ProjectName: "t", Author: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.CreateFD(ctx, &vault.FD{ID: "FD-leg", Title: "legacy", Status: vault.FDPlanned, Author: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := plain.CreateSDD(ctx, &vault.SDD{ID: "SDD-L1", FD: "FD-leg", Title: "ls", Status: vault.SDDPlanned}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".forgia", "fd", "FD-p1", "sdd", "SDD-P1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if src == nil {
		src = &fakeSource{fds: []*vault.FD{pfd(dir, "FD-p1", st)},
			sdds: map[string][]*vault.SDD{"FD-p1": {{ID: "SDD-P1", FD: "FD-p1", Title: "ps", Status: vault.SDDStatus("ready"),
				FilePath: filepath.Join(dir, ".forgia", "fd", "FD-p1", "sdd", "SDD-P1", "SDD-P1.md")}}}}
	}
	v, err := vault.OpenWithPaired(dir, src)
	if err != nil {
		t.Fatal(err)
	}
	return dir, v
}

func TestPushMapsPairedFDsAndSkipsPairedSDDs(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		in      vault.FDStatus
		column  string
		invalid bool
	}{
		{vault.FDPlanned, "planned", false}, {vault.FDApproved, "approved", false}, {vault.FDInProgress, "in-progress", false},
		{vault.FDComplete, "complete", false}, {vault.FDClosed, "closed", false}, {vault.FDRejected, "rejected", false},
		{vault.FDAbandoned, "abandoned", false}, {"unknown", "planned", true}, {"weird", "planned", true},
	}
	for _, tc := range cases {
		t.Run(string(tc.in), func(t *testing.T) {
			_, v := pairedProject(t, tc.in, nil)
			items, err := NewVaultAdapter(v).AllItems(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			var paired *struct{ col, inv string }
			for _, it := range items {
				ids = append(ids, it.ID)
				if it.ID == "FD-p1" {
					paired = &struct{ col, inv string }{it.Column, it.Fields["invalid"]}
				}
				if it.ID == "SDD-P1" {
					t.Fatal("a paired SDD must never be pushed")
				}
			}
			if paired == nil || paired.col != tc.column || (paired.inv == "true") != tc.invalid {
				t.Fatalf("paired card: %+v (items %v)", paired, ids)
			}
			// Legacy items are untouched: FD-leg then its SDD, then the paired FD.
			if strings.Join(ids[:2], ",") != "FD-leg,SDD-L1" {
				t.Fatalf("legacy first: %v", ids)
			}
		})
	}
}

// pull mirrors board.GitHubBoard.SyncToVault: a failed UpdateStatus is logged
// and the loop continues.
func pull(ctx context.Context, a *VaultAdapter, cards map[string]string) (updated int, errs map[string]error) {
	errs = map[string]error{}
	ids := make([]string, 0, len(cards))
	for id := range cards {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := a.UpdateStatus(ctx, id, cards[id]); err != nil {
			errs[id] = err
			continue
		}
		updated++
	}
	return updated, errs
}

func TestPullRefusesPairedItemsAndAppliesLegacyOnes(t *testing.T) {
	ctx := context.Background()
	dir, v := pairedProject(t, vault.FDApproved, nil)
	a := NewVaultAdapter(v)
	before := digest(t, filepath.Join(dir, ".forgia", "fd", "FD-p1"))

	updated, errs := pull(ctx, a, map[string]string{"FD-leg": "approved", "FD-p1": "complete", "SDD-P1": "done", "SDD-L1": "done"})
	if updated != 2 {
		t.Fatalf("legacy cards must apply: updated=%d errs=%v", updated, errs)
	}
	for _, id := range []string{"FD-p1", "SDD-P1"} {
		err := errs[id]
		if err == nil || vault.CodeOf(err) != vault.CodePreconditionFailed ||
			!strings.Contains(err.Error(), "contract_update") || !strings.Contains(err.Error(), "lifecycle_set") {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if digest(t, filepath.Join(dir, ".forgia", "fd", "FD-p1")) != before {
		t.Fatal("the paired folder changed")
	}
	fd, err := v.GetFD(ctx, "FD-leg")
	if err != nil || fd.Status != vault.FDApproved {
		t.Fatalf("legacy FD: %+v %v", fd, err)
	}
	s, err := v.GetSDD(ctx, "FD-leg", "SDD-L1")
	if err != nil || s.Status != vault.SDDDone {
		t.Fatalf("legacy SDD: %+v %v", s, err)
	}
}

func TestPairedCheckPrecedesStatusValidation(t *testing.T) {
	ctx := context.Background()
	_, v := pairedProject(t, vault.FDPlanned, nil)
	a := NewVaultAdapter(v)
	// "ready" is not a column of either vocabulary: a paired id still gets precondition_failed.
	for _, id := range []string{"FD-p1", "SDD-P1"} {
		for _, col := range []string{"ready", "nonsense", "done", "approved"} {
			if err := a.UpdateStatus(ctx, id, col); vault.CodeOf(err) != vault.CodePreconditionFailed {
				t.Fatalf("%s/%s: %v", id, col, err)
			}
		}
	}
	// A legacy id keeps its plain validation error.
	if err := a.UpdateStatus(ctx, "FD-leg", "ready"); err == nil || !strings.Contains(err.Error(), "invalid FD status") {
		t.Fatalf("legacy validation: %v", err)
	}
	// Unknown ids keep the legacy errors.
	if err := a.UpdateStatus(ctx, "FD-nope", "approved"); err == nil || !strings.Contains(err.Error(), "get FD FD-nope") {
		t.Fatalf("unknown FD: %v", err)
	}
	if err := a.UpdateStatus(ctx, "SDD-nope", "done"); err == nil || !strings.Contains(err.Error(), "not found in any FD") {
		t.Fatalf("unknown SDD: %v", err)
	}
}

func TestCrossLayoutConflictIsReturnedUnchanged(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	plain, err := vault.InitVault(ctx, dir, vault.InitOptions{ProjectName: "t", Author: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.CreateFD(ctx, &vault.FD{ID: "FD-dup", Title: "legacy", Status: vault.FDPlanned}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".forgia", "fd", "FD-dup"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{fds: []*vault.FD{pfd(dir, "FD-dup", vault.FDPlanned)}}
	v, err := vault.OpenWithPaired(dir, src)
	if err != nil {
		t.Fatal(err)
	}
	a := NewVaultAdapter(v)
	if err := a.UpdateStatus(ctx, "FD-dup", "approved"); vault.CodeOf(err) != vault.CodeConflict {
		t.Fatalf("FD conflict: %v", err)
	}
	if _, err := a.AllItems(ctx); err == nil {
		t.Fatal("AllItems must fail on a cross-layout duplicate")
	}
	// An SDD lookup that hits a conflicting legacy SDD directory under a paired FD.
	if err := os.MkdirAll(filepath.Join(dir, ".forgia", "fd", "FD-q"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := plain.CreateSDD(ctx, &vault.SDD{ID: "SDD-001", FD: "FD-q", Title: "x"}); err == nil {
		t.Fatal("creating a legacy SDD under a paired FD must be refused")
	}
}

func TestSourceErrorsDegradeQuietly(t *testing.T) {
	ctx := context.Background()
	dir, v := pairedProject(t, vault.FDPlanned, &fakeSource{err: errors.New("source down")})
	_ = dir
	a := NewVaultAdapter(v)
	if _, err := a.AllItems(ctx); err == nil {
		t.Fatal("AllItems must fail when the paired source fails")
	}
	// A failing lookup leaves the id to the legacy path, which reports its own error.
	if err := a.UpdateStatus(ctx, "SDD-L1", "done"); err == nil {
		t.Fatal("expected the legacy error")
	}
	if err := a.UpdateStatus(ctx, "FD-leg", "approved"); err == nil {
		t.Fatal("expected an error while the source is down")
	}
}

func TestLegacyOnlyAdapterOutputIsUnchanged(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	plain, err := vault.InitVault(ctx, dir, vault.InitOptions{ProjectName: "t", Author: "a"})
	if err != nil {
		t.Fatal(err)
	}
	_ = plain.CreateFD(ctx, &vault.FD{ID: "FD-a", Title: "A", Status: vault.FDApproved, Priority: "high", Author: "x", Tags: []string{"t"}})
	_ = plain.CreateSDD(ctx, &vault.SDD{ID: "SDD-001", FD: "FD-a", Title: "S", Status: vault.SDDPlanned, Complexity: "low"})
	withSrc, err := vault.OpenWithPaired(dir, &fakeSource{})
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewVaultAdapter(plain).AllItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewVaultAdapter(withSrc).AllItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != len(b) {
		t.Fatalf("%d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Column != b[i].Column || a[i].Assignee != b[i].Assignee || a[i].Priority != b[i].Priority ||
			len(a[i].Fields) != len(b[i].Fields) {
			t.Fatalf("item %d differs: %+v vs %+v", i, a[i], b[i])
		}
	}
	if err := NewVaultAdapter(withSrc).UpdateStatus(ctx, "FD-a", "complete"); err != nil {
		t.Fatalf("legacy update through the source vault: %v", err)
	}
}

// conflictVault answers GetFD for one id with a vault conflict, like a legacy
// duplicate id does elsewhere in the vault package.
type conflictVault struct {
	vault.Vault
	id string
}

func (c conflictVault) GetFD(ctx context.Context, id string) (*vault.FD, error) {
	if id == c.id {
		return nil, vault.Errorf(vault.CodeConflict, "2 documents declare FD %s; resolve the duplicate identity first", id)
	}
	return c.Vault.GetFD(ctx, id)
}

// TestLegacyOnlyDuplicateBehavesAsV080 pins N-3: a conflict on an id that has
// no paired folder (a legacy-only duplicate such as FD-dup) is not refused by
// refusePaired: the status check comes first and a valid status reaches the
// legacy path with its wrapped error, as in v0.8.0. A conflict on an id that
// also has a paired folder is still returned unchanged.
func TestLegacyOnlyDuplicateBehavesAsV080(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	plain, err := vault.InitVault(ctx, dir, vault.InitOptions{ProjectName: "t", Author: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".forgia", "fd", "FD-p1"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := NewVaultAdapter(conflictVault{Vault: plain, id: "FD-dup"})
	err = a.UpdateStatus(ctx, "FD-dup", "bogus")
	if err == nil || !strings.HasPrefix(err.Error(), "invalid FD status") {
		t.Errorf("invalid status must come first: %v", err)
	}
	err = a.UpdateStatus(ctx, "FD-dup", "approved")
	if err == nil || !strings.HasPrefix(err.Error(), "get FD FD-dup: ") || vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("legacy path wrapped error expected: %v", err)
	}
	if err := a.refusePaired(ctx, "FD-dup"); err != nil {
		t.Errorf("refusePaired on a legacy-only duplicate: %v", err)
	}
	// With a paired folder of the same id the conflict is returned unchanged.
	if err := os.MkdirAll(filepath.Join(dir, ".forgia", "fd", "FD-dup"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.refusePaired(ctx, "FD-dup"); vault.CodeOf(err) != vault.CodeConflict || strings.HasPrefix(err.Error(), "get FD") {
		t.Errorf("cross-layout conflict: %v", err)
	}
}
