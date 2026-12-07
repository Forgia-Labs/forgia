package archive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

type rec struct{ events []Event }

func (r *rec) trace(e Event) { r.events = append(r.events, e) }
func (r *rec) ops() []string {
	var o []string
	for _, e := range r.events {
		o = append(o, e.Op)
	}
	return o
}

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestEnsureAndWithArchiveTrace(t *testing.T) {
	s, root := testStore(t)
	r := &rec{}
	k := Kit{Schemas: testSchemas(t), Trace: r.trace}
	if exists(root, ".forgia/archive") {
		t.Fatal("archive directory exists before use")
	}
	called := false
	err := WithArchive(ctx(), s, k, func(ctx context.Context) error {
		called = true
		return withVault(ctx, s, k, "x.label", func(tx *vault.Tx) error { return nil })
	})
	if err != nil || !called {
		t.Fatalf("%v %v", err, called)
	}
	want := []string{"vault.begin", "vault.end", "archive.begin", "vault.begin", "vault.end", "archive.end"}
	if !eqStrings(r.ops(), want) {
		t.Errorf("events %v, want %v", r.ops(), want)
	}
	if r.events[0].Name != "archive.ensure" || r.events[3].Name != "x.label" {
		t.Errorf("labels: %+v", r.events)
	}
	if !exists(root, ".forgia/archive/.archive.lock") {
		t.Error("lock file missing")
	}
	// a second run does not take the vault lock for the directory
	r.events = nil
	if err := WithArchive(ctx(), s, k, func(ctx context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !eqStrings(r.ops(), []string{"archive.begin", "archive.end"}) {
		t.Errorf("second run: %v", r.ops())
	}
	// errors of fn propagate
	boom := errors.New("boom")
	if err := WithArchive(ctx(), s, k, func(ctx context.Context) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("%v", err)
	}
}

func TestArchiveLockContention(t *testing.T) {
	s, _ := testStore(t)
	k := testKit(t)
	hold := make(chan struct{})
	started := make(chan struct{})
	done := make(chan error, 1)
	s2 := s
	go func() {
		done <- WithArchive(ctx(), s2, k, func(ctx context.Context) error {
			close(started)
			<-hold
			return nil
		})
	}()
	<-started
	short, cancel := context.WithTimeout(ctx(), 50*time.Millisecond)
	defer cancel()
	err := WithArchive(short, s, k, func(ctx context.Context) error { t.Error("ran under a held lock"); return nil })
	if vault.CodeOf(err) != vault.CodeConflict {
		t.Errorf("want conflict, got %v", err)
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestReadHelpersTraceAndPolicy(t *testing.T) {
	s, root := testStore(t)
	r := &rec{}
	k := Kit{Schemas: testSchemas(t), Trace: r.trace}
	writeFile(t, root, ".forgia/archive/packs/x.bin", []byte("hello"))
	res, err := hashFile(ctx(), s, k, "h.label", ".forgia/archive/packs/x.bin", 100)
	if err != nil || res.SHA256 != sha([]byte("hello")) || res.Size != 5 {
		t.Fatalf("%+v %v", res, err)
	}
	h, err := openFile(ctx(), s, k, "o.label", ".forgia/archive/packs/x.bin", 100)
	if err != nil || h.Size() != 5 {
		t.Fatalf("%v", err)
	}
	_ = h.Close()
	if !eqStrings(r.ops(), []string{"hash", "open"}) || r.events[0].Path != ".forgia/archive/packs/x.bin" || r.events[1].Name != "o.label" {
		t.Errorf("events %+v", r.events)
	}
	if _, err := hashFile(ctx(), s, k, "h", ".forgia/archive/packs/x.bin", 3); err == nil {
		t.Error("size limit not applied")
	}
	setReadDeny(t, root, ".forgia/archive/packs/**")
	if _, err := hashFile(ctx(), s, k, "h", ".forgia/archive/packs/x.bin", 100); vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Errorf("policy not applied to hash: %v", err)
	}
	if _, err := openFile(ctx(), s, k, "h", ".forgia/archive/packs/x.bin", 100); vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Errorf("policy not applied to open: %v", err)
	}
}

func TestTxRemoveTracesAndRemoves(t *testing.T) {
	s, root := testStore(t)
	r := &rec{}
	k := Kit{Schemas: testSchemas(t), Trace: r.trace}
	rel := ".forgia/archive/tmp/tx/p.zip"
	writeFile(t, root, rel, []byte("data"))
	err := withVault(ctx(), s, k, "recover.tmp_clean", func(tx *vault.Tx) error {
		if err := txRemove(ctx(), tx, k, "recover.tmp_clean", rel, hex64('f'), 100, false); vault.CodeOf(err) != vault.CodeConflict {
			t.Errorf("wrong digest: %v", err)
		}
		return txRemove(ctx(), tx, k, "recover.tmp_clean", rel, sha([]byte("data")), 100, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	if exists(root, rel) {
		t.Error("file not removed")
	}
	found := 0
	for _, e := range r.events {
		if e.Op == "remove.hash" && e.Path == rel {
			found++
		}
	}
	if found != 2 {
		t.Errorf("remove.hash events: %d", found)
	}
}

// Kit.Trace == nil changes no behavior.
func TestNilTraceChangesNothing(t *testing.T) {
	run := func(trace func(Event)) string {
		s, root := testStore(t)
		k := Kit{Schemas: testSchemas(t), Trace: trace}
		if err := WithArchive(ctx(), s, k, func(ctx context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		return treeDigestWithoutLock(t, root)
	}
	r := &rec{}
	if run(nil) != run(r.trace) || len(r.events) == 0 {
		t.Error("a trace recorder changes the tree")
	}
}

func treeDigestWithoutLock(t *testing.T, root string) string {
	return treeDigest(t, root)
}

func TestStepHook(t *testing.T) {
	var k Kit
	if err := k.step("x"); err != nil {
		t.Error(err)
	}
	boom := errors.New("boom")
	var got []string
	k.Step = StepFunc(func(p string) error { got = append(got, p); return boom })
	if err := k.step("release.after_json"); !errors.Is(err, boom) || len(got) != 1 || got[0] != "release.after_json" {
		t.Errorf("%v %v", err, got)
	}
}

func TestLimitsResolution(t *testing.T) {
	var k Kit
	if k.EffectiveLimits() != DefaultLimits() {
		t.Error("zero Limits is not the default")
	}
	d := DefaultLimits()
	if d.MaxMembers != 2000 || d.MaxMemberBytes != 32<<20 || d.MaxTotalBytes != 1<<30 || d.MaxRatio != 1000 || d.MaxItemFiles != 2000 || d.MaxTxnItems != 2000 {
		t.Errorf("%+v", d)
	}
	if MaxLogicalPath != 240 || MaxMemberName != 305 || MaxPackBytes != 1<<30+16<<20 || MaxDepth != 8 || LockWait != 15*time.Second {
		t.Error("constants")
	}
	k.Limits = Limits{MaxMembers: 3, MaxTotalBytes: 100}
	e := k.EffectiveLimits()
	if e.MaxMembers != 3 || e.MaxTotalBytes != 100 || e.MaxRatio != 1000 {
		t.Errorf("%+v", e)
	}
	for _, bad := range []Limits{{MaxMembers: 2001}, {MaxItemFiles: 2001}, {MaxTxnItems: 2001}, {MaxRatio: 1001}, {MaxMemberBytes: 33 << 20}, {MaxTotalBytes: 1<<30 + 1}, {MaxMembers: -1}} {
		if _, err := bad.resolve(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
		if (Kit{Limits: bad}).EffectiveLimits() != DefaultLimits() {
			t.Errorf("%+v is not ignored by EffectiveLimits", bad)
		}
		if _, err := (Kit{Limits: bad}).limits(); err == nil {
			t.Errorf("%+v accepted by limits()", bad)
		}
	}
}

func TestErrorsAndRuleOf(t *testing.T) {
	if _, ok := RuleOf(errors.New("x")); ok {
		t.Error("rule of a foreign error")
	}
	if _, ok := RuleOf(nil); ok {
		t.Error("rule of nil")
	}
	e := errf(vault.CodeConflict, "r1", "msg %d", 1)
	if r, ok := RuleOf(e); !ok || r != "r1" || vault.CodeOf(e) != vault.CodeConflict || e.Error() == "" {
		t.Errorf("%v", e)
	}
	w := errCause(vault.CodeIO, "", errors.New("cause"), "wrapped")
	if _, ok := RuleOf(w); ok || vault.CodeOf(w) != vault.CodeIO || !errors.Is(w, w.V.Err) {
		t.Errorf("%v", w)
	}
	if invalid("x").V.Code != vault.CodeInvalidInput {
		t.Error("invalid")
	}
	if w.Error() == "" {
		t.Error("message")
	}
}

// assertLockDiscipline applies the trace assertions of section 6 (a) and (b).
func assertLockDiscipline(t *testing.T, events []Event) {
	t.Helper()
	inVault, inArchive := 0, 0
	ensure := true
	for i, e := range events {
		switch e.Op {
		case "archive.begin":
			inArchive++
		case "archive.end":
			inArchive--
		case "vault.begin":
			// (b) every vault.begin lies inside an archive section, except the directory creation before the lock exists
			if inArchive == 0 && !(e.Name == "archive.ensure" && ensure) {
				t.Errorf("event %d: vault lock outside the archive lock: %+v", i, e)
			}
			inVault++
		case "vault.end":
			inVault--
		case "hash", "open":
			// (a) no archive content is read under the vault lock
			if inVault > 0 && underArchiveContent(e.Path) {
				t.Errorf("event %d: %s of %s under the vault lock", i, e.Op, e.Path)
			}
		}
		if e.Op == "archive.begin" {
			ensure = false
		}
	}
}

func underArchiveContent(p string) bool {
	for _, d := range []string{packsDir, tmpDir, retiredDir, quarantine, catalogDir} {
		if strings.HasPrefix(p, d+"/") {
			return true
		}
	}
	return false
}
