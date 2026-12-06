package vault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Tests in this file are not parallel: several change the process umask.

var errInjected = errors.New("injected fault")

func sum(s string) string { return Revision([]byte(s)) }

func tx(t *testing.T, s *Store, fn func(ctx context.Context, tx *Tx)) {
	t.Helper()
	ctx := context.Background()
	if err := s.WithLock(ctx, func(tx *Tx) error { fn(ctx, tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, root, rel, content string, perm os.FileMode) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(p, perm)
}

func slurp(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func absent(t *testing.T, root, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s should be absent: %v", rel, err)
	}
}

func mode(t *testing.T, root, rel string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func tempsIn(t *testing.T, root, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			out = append(out, e.Name())
		}
	}
	return out
}

// setPolicy replaces the deny policy: paths under rd are read-denied, under wr
// write-denied.
func setPolicy(t *testing.T, root, rd, wr string) {
	t.Helper()
	body := "[read]\npatterns = [\"" + rd + "\"]\n[write]\npatterns = [\"" + wr + "\"]\n"
	if err := os.WriteFile(filepath.Join(root, ".forgia/guardrails/deny.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// bounded fails the test when fn does not return in time.
func bounded(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("operation did not finish within %s", d)
	}
}

func writeFn(content string) func(io.Writer) error {
	return func(w io.Writer) error { _, err := io.WriteString(w, content); return err }
}

func TestMkdir(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		if err := tx.Mkdir(ctx, "a/b/c"); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{"a", "a/b", "a/b/c"} {
			if m := mode(t, root, d); m != 0o700 {
				t.Errorf("%s mode %o", d, m)
			}
		}
		if err := tx.Mkdir(ctx, "a/b/c"); err != nil {
			t.Fatalf("idempotent: %v", err)
		}
		// Existing directories keep their mode.
		_ = os.Chmod(filepath.Join(root, "a"), 0o755)
		if err := tx.Mkdir(ctx, "a/b/d"); err != nil {
			t.Fatal(err)
		}
		if m := mode(t, root, "a"); m != 0o755 {
			t.Errorf("existing mode changed: %o", m)
		}
		put(t, root, "file", "x", 0o644)
		wantCode(t, tx.Mkdir(ctx, "file"), CodeConflict)
		wantCode(t, tx.Mkdir(ctx, "file/sub"), CodeConflict)
		_ = os.Symlink(".", filepath.Join(root, "link"))
		wantCode(t, tx.Mkdir(ctx, "link/x"), CodeConflict)
		wantCode(t, tx.Mkdir(ctx, "link"), CodeConflict)
		for _, bad := range []string{"", "../x", "/abs", "a//b", "."} {
			wantCode(t, tx.Mkdir(ctx, bad), CodeInvalidInput)
		}
	})
}

func TestMkdirPolicy(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	for _, tc := range []struct{ name, rd, wr string }{
		{"write", "nomatch/**", "denied/**"}, {"read", "denied/**", "nomatch/**"},
	} {
		setPolicy(t, root, tc.rd, tc.wr)
		tx(t, s, func(ctx context.Context, tx *Tx) {
			wantCode(t, tx.Mkdir(ctx, "denied/x"), CodePolicyDenied)
		})
		absent(t, root, "denied")
	}
}

func TestRemoveEmptyDir(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		if err := tx.Mkdir(ctx, "d/e"); err != nil {
			t.Fatal(err)
		}
		put(t, root, "d/e/f", "x", 0o644)
		wantCode(t, tx.RemoveEmptyDir(ctx, "d/e"), CodeConflict)
		put(t, root, "d/e/.tmp-0123456789abcdef", "x", 0o644)
		_ = os.Remove(filepath.Join(root, "d/e/f"))
		wantCode(t, tx.RemoveEmptyDir(ctx, "d/e"), CodeConflict) // temps count
		_ = os.Remove(filepath.Join(root, "d/e/.tmp-0123456789abcdef"))
		if err := tx.RemoveEmptyDir(ctx, "d/e"); err != nil {
			t.Fatal(err)
		}
		absent(t, root, "d/e")
		if err := tx.RemoveEmptyDir(ctx, "d/e"); err != nil { // idempotent
			t.Fatal(err)
		}
		wantCode(t, tx.RemoveEmptyDir(ctx, ".forgia"), CodeInvalidInput)
		wantCode(t, tx.RemoveEmptyDir(ctx, "."), CodeInvalidInput)
		wantCode(t, tx.RemoveEmptyDir(ctx, "../x"), CodeInvalidInput)
		put(t, root, "plain", "x", 0o644)
		wantCode(t, tx.RemoveEmptyDir(ctx, "plain"), CodeConflict)
		_ = os.Mkdir(filepath.Join(root, "real"), 0o700)
		_ = os.Symlink("real", filepath.Join(root, "lnk"))
		wantCode(t, tx.RemoveEmptyDir(ctx, "lnk"), CodeConflict)
		wantCode(t, tx.RemoveEmptyDir(ctx, "lnk/x"), CodeConflict)
		setPolicy(t, root, "nomatch/**", "real*")
		wantCode(t, tx.RemoveEmptyDir(ctx, "real"), CodePolicyDenied)
		if _, err := os.Lstat(filepath.Join(root, "real")); err != nil {
			t.Fatal("denied dir removed")
		}
	})
}

func TestCreateStream(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		res, err := tx.CreateStream(ctx, "out/a.bin", 5, "", writeFn("12345"))
		if err != nil || res.Size != 5 || res.SHA256 != sum("12345") || res.Path != "out/a.bin" {
			t.Fatalf("%+v %v", res, err)
		}
		if m := mode(t, root, "out/a.bin"); m != 0o644 {
			t.Errorf("mode %o", m)
		}
		if m := mode(t, root, "out"); m != 0o700 {
			t.Errorf("parent mode %o", m)
		}
		// Existing target.
		_, err = tx.CreateStream(ctx, "out/a.bin", 5, "", writeFn("zzzzz"))
		wantCode(t, err, CodeConflict)
		if slurp(t, root, "out/a.bin") != "12345" {
			t.Fatal("existing changed")
		}
		// Limit: max+1 refused, nothing published, even when the callback swallows the error.
		_, err = tx.CreateStream(ctx, "out/b.bin", 5, "", writeFn("123456"))
		wantCode(t, err, CodeInvalidInput)
		_, err = tx.CreateStream(ctx, "out/b.bin", 5, "", func(w io.Writer) error { _, _ = io.WriteString(w, "123456"); return nil })
		wantCode(t, err, CodeInvalidInput)
		absent(t, root, "out/b.bin")
		// Digest.
		_, err = tx.CreateStream(ctx, "out/c.bin", 5, sum("other"), writeFn("12345"))
		wantCode(t, err, CodeConflict)
		absent(t, root, "out/c.bin")
		res, err = tx.CreateStream(ctx, "out/c.bin", 5, sum("12345"), writeFn("12345"))
		if err != nil || res.SHA256 != sum("12345") {
			t.Fatal(err)
		}
		// Bad arguments.
		_, err = tx.CreateStream(ctx, "out/d.bin", 5, "ZZ", writeFn("1"))
		wantCode(t, err, CodeInvalidInput)
		_, err = tx.CreateStream(ctx, "out/d.bin", -1, "", writeFn("1"))
		wantCode(t, err, CodeInvalidInput)
		_, err = tx.CreateStream(ctx, "out/d.bin", 5, "", nil)
		wantCode(t, err, CodeInvalidInput)
		_, err = tx.CreateStream(ctx, "../d", 5, "", writeFn("1"))
		wantCode(t, err, CodeInvalidInput)
		// Source failure: plain error is io_error, *Error is preserved; temp removed.
		_, err = tx.CreateStream(ctx, "out/e.bin", 5, "", func(io.Writer) error { return errInjected })
		wantCode(t, err, CodeIO)
		_, err = tx.CreateStream(ctx, "out/e.bin", 5, "", func(io.Writer) error { return Errorf(CodeConflict, "x") })
		wantCode(t, err, CodeConflict)
		// Symlinks.
		_ = os.Symlink("out", filepath.Join(root, "lnk"))
		_, err = tx.CreateStream(ctx, "lnk/f", 5, "", writeFn("1"))
		wantCode(t, err, CodeConflict)
		_ = os.Symlink("a.bin", filepath.Join(root, "out/sl"))
		_, err = tx.CreateStream(ctx, "out/sl", 5, "", writeFn("1"))
		wantCode(t, err, CodeConflict)
		// Cancelled context aborts the stream.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err = tx.CreateStream(cctx, "out/g.bin", 5, "", writeFn("1"))
		if err == nil {
			t.Fatal("cancelled context accepted")
		}
		if got := tempsIn(t, root, "out"); len(got) != 0 {
			t.Fatalf("temps left: %v", got)
		}
		// Empty stream.
		res, err = tx.CreateStream(ctx, "out/empty", 0, "", writeFn(""))
		if err != nil || res.Size != 0 || res.SHA256 != sum("") {
			t.Fatalf("%+v %v", res, err)
		}
	})
}

func TestCreateStreamPolicy(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	for _, tc := range []struct{ rd, wr string }{{"nomatch/**", "denied/**"}, {"denied/**", "nomatch/**"}} {
		setPolicy(t, root, tc.rd, tc.wr)
		tx(t, s, func(ctx context.Context, tx *Tx) {
			called := false
			_, err := tx.CreateStream(ctx, "denied/f", 5, "", func(io.Writer) error { called = true; return nil })
			wantCode(t, err, CodePolicyDenied)
			if called {
				t.Fatal("write ran under a denied policy")
			}
		})
		absent(t, root, "denied")
	}
	// Policy changed while streaming: denied before publication, temp removed.
	setPolicy(t, root, "nomatch/**", "nomatch/**")
	tx(t, s, func(ctx context.Context, tx *Tx) {
		_, err := tx.CreateStream(ctx, "late/f", 5, "", func(w io.Writer) error {
			setPolicy(t, root, "nomatch/**", "late/**")
			_, err := io.WriteString(w, "1")
			return err
		})
		wantCode(t, err, CodePolicyDenied)
	})
	absent(t, root, "late/f")
	if got := tempsIn(t, root, "late"); len(got) != 0 {
		t.Fatalf("temps left: %v", got)
	}
}

func TestCreateStreamMemoryBound(t *testing.T) {
	if testing.Short() {
		t.Skip("memory bound test writes 256 MiB")
	}
	s, root := initProject(t)
	const total = 256 << 20
	chunk := bytes.Repeat([]byte{0xAB}, 32<<10)
	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	base := ms.HeapAlloc
	var peak uint64
	tx(t, s, func(ctx context.Context, tx *Tx) {
		res, err := tx.CreateStream(ctx, "big.bin", total, "", func(w io.Writer) error {
			for written := 0; written < total; written += len(chunk) {
				if _, err := w.Write(chunk); err != nil {
					return err
				}
				if written%(8<<20) == 0 {
					runtime.ReadMemStats(&ms)
					peak = max(peak, ms.HeapAlloc)
				}
			}
			return nil
		})
		if err != nil || res.Size != total {
			t.Fatalf("%+v %v", res, err)
		}
	})
	if peak > base && peak-base >= 8<<20 {
		t.Fatalf("heap grew by %d bytes", peak-base)
	}
	_ = root
}

func TestCreateStreamUnlocked(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	ctx := context.Background()
	tx(t, s, func(ctx context.Context, tx *Tx) {
		if err := tx.Mkdir(ctx, ".forgia/archive"); err != nil {
			t.Fatal(err)
		}
	})
	rel := ".forgia/archive/tmp/pack.part"
	// Without the held lock.
	_, err := s.CreateStreamUnlocked(ctx, rel, 10, "", writeFn("hi"))
	wantCode(t, err, CodeInvalidInput)
	// Other named-lock-like contexts do not count.
	_, err = s.CreateStreamUnlocked(context.WithValue(ctx, heldLockKey{}, heldLock{}), rel, 10, "", writeFn("hi"))
	wantCode(t, err, CodeInvalidInput)
	err = s.WithNamedLock(ctx, archiveLockRel, func(lctx context.Context) error {
		for _, bad := range []string{
			".forgia/archive/tmp", ".forgia/archive/tmp/", ".forgia/archive/other/x", ".forgia/sdd/x", "x/y", "../x", ".forgia/archive/tmpx/y",
		} {
			_, err := s.CreateStreamUnlocked(lctx, bad, 10, "", writeFn("hi"))
			wantCode(t, err, CodeInvalidInput)
		}
		res, err := s.CreateStreamUnlocked(lctx, rel, 10, sum("hi"), writeFn("hi"))
		if err != nil || res.Path != rel || res.SHA256 != sum("hi") {
			t.Fatalf("%+v %v", res, err)
		}
		if m := mode(t, root, rel); m != 0o644 {
			t.Errorf("mode %o", m)
		}
		if m := mode(t, root, ".forgia/archive/tmp"); m != 0o700 {
			t.Errorf("tmp mode %o", m)
		}
		_, err = s.CreateStreamUnlocked(lctx, rel, 10, "", writeFn("hi"))
		wantCode(t, err, CodeConflict)
		// A derived store sharing the binding is accepted.
		d := s.WithFaultHook(nil)
		if _, err := d.CreateStreamUnlocked(lctx, rel+"2", 10, "", writeFn("hi")); err != nil {
			t.Fatal(err)
		}
		// A different store (other root) is not.
		o, _ := newProject(t)
		_, err = o.CreateStreamUnlocked(lctx, rel+"3", 10, "", writeFn("hi"))
		wantCode(t, err, CodeInvalidInput)
		// Policy applied (read and write separately), no change.
		for _, p := range [][2]string{{"nomatch/**", ".forgia/archive/tmp/den*"}, {".forgia/archive/tmp/den*", "nomatch/**"}} {
			setPolicy(t, root, p[0], p[1])
			_, err = s.CreateStreamUnlocked(lctx, ".forgia/archive/tmp/denied", 10, "", writeFn("hi"))
			wantCode(t, err, CodePolicyDenied)
			absent(t, root, ".forgia/archive/tmp/denied")
		}
		// Symlinked parent refused.
		setPolicy(t, root, "nomatch/**", "nomatch/**")
		_ = os.Symlink("tmp", filepath.Join(root, ".forgia/archive/lnk"))
		_, err = s.CreateStreamUnlocked(lctx, ".forgia/archive/tmp/../x", 10, "", writeFn("hi"))
		wantCode(t, err, CodeInvalidInput)
		// State check: policy removed -> invalid_policy.
		_ = os.Remove(filepath.Join(root, ".forgia/guardrails/deny.toml"))
		_, err = s.CreateStreamUnlocked(lctx, ".forgia/archive/tmp/p", 10, "", writeFn("hi"))
		wantCode(t, err, CodeInvalidPolicy)
		return nil
	})
	// The marker does not survive outside fn's context chain.
	if err != nil {
		t.Fatal(err)
	}
}

func TestCreateStreamUnlockedVaultAbsent(t *testing.T) {
	s, _ := newProject(t)
	ctx := context.Background()
	wantCode(t, s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { return nil }), CodeNotInitialized)
	_, err := s.CreateStreamUnlocked(context.WithValue(ctx, heldLockKey{}, heldLock{root: s.root, rel: archiveLockRel, held: liveFlag()}),
		".forgia/archive/tmp/x", 1, "", writeFn("x"))
	wantCode(t, err, CodeNotInitialized)
}

func TestRemoveTemps(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		put(t, root, "w/.tmp-0123456789abcdef", "a", 0o644)
		put(t, root, "w/.tmp-fedcba9876543210", "b", 0o600)
		put(t, root, "w/.tmp-ABCDEF0123456789", "keep", 0o644) // upper case
		put(t, root, "w/.tmp-0123", "keep", 0o644)
		put(t, root, "w/.tmp-0123456789abcdef0", "keep", 0o644)
		put(t, root, "w/file.md", "keep", 0o644)
		_ = os.Mkdir(filepath.Join(root, "w/.tmp-aaaaaaaaaaaaaaaa"), 0o700) // directory
		_ = os.Symlink("file.md", filepath.Join(root, "w/.tmp-bbbbbbbbbbbbbbbb"))
		put(t, root, "w/sub/.tmp-0123456789abcdef", "nested keep", 0o644)
		res, err := tx.RemoveTemps(ctx, "w")
		if err != nil || strings.Join(res.Removed, ",") != ".tmp-0123456789abcdef,.tmp-fedcba9876543210" || len(res.Skipped) != 0 {
			t.Fatalf("%+v %v", res, err)
		}
		for _, k := range []string{"w/.tmp-ABCDEF0123456789", "w/.tmp-0123", "w/.tmp-0123456789abcdef0", "w/file.md", "w/sub/.tmp-0123456789abcdef"} {
			if _, err := os.Lstat(filepath.Join(root, k)); err != nil {
				t.Errorf("%s removed", k)
			}
		}
		if _, err := os.Lstat(filepath.Join(root, "w/.tmp-aaaaaaaaaaaaaaaa")); err != nil {
			t.Error("directory removed")
		}
		if _, err := os.Lstat(filepath.Join(root, "w/.tmp-bbbbbbbbbbbbbbbb")); err != nil {
			t.Error("symlink removed")
		}
		res, err = tx.RemoveTemps(ctx, "w")
		if err != nil || len(res.Removed) != 0 {
			t.Fatalf("idempotent: %+v %v", res, err)
		}
		res, err = tx.RemoveTemps(ctx, "missing")
		if err != nil || len(res.Removed) != 0 {
			t.Fatalf("missing: %+v %v", res, err)
		}
		put(t, root, "file", "x", 0o644)
		_, err = tx.RemoveTemps(ctx, "file")
		wantCode(t, err, CodeConflict)
		_, err = tx.RemoveTemps(ctx, "../x")
		wantCode(t, err, CodeInvalidInput)
		_ = os.Symlink("w", filepath.Join(root, "lnk"))
		_, err = tx.RemoveTemps(ctx, "lnk")
		wantCode(t, err, CodeConflict)
		// Policy: write-denied and read-denied temps are skipped, not removed.
		put(t, root, "p/.tmp-1111111111111111", "x", 0o644)
		put(t, root, "p/.tmp-2222222222222222", "x", 0o644)
		put(t, root, "p/.tmp-3333333333333333", "x", 0o644)
		body := "[read]\npatterns = [\"p/.tmp-1*\"]\n[write]\npatterns = [\"p/.tmp-2*\"]\n"
		_ = os.WriteFile(filepath.Join(root, ".forgia/guardrails/deny.toml"), []byte(body), 0o644)
		res, err = tx.RemoveTemps(ctx, "p")
		if err != nil || strings.Join(res.Removed, ",") != ".tmp-3333333333333333" ||
			strings.Join(res.Skipped, ",") != ".tmp-1111111111111111,.tmp-2222222222222222" {
			t.Fatalf("%+v %v", res, err)
		}
	})
}

func TestRemove(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		put(t, root, "d/f", "data", 0o644)
		wantCode(t, tx.Remove(ctx, "d/f", sum("other"), 100, false), CodeConflict)
		if slurp(t, root, "d/f") != "data" {
			t.Fatal("file changed")
		}
		wantCode(t, tx.Remove(ctx, "d/f", sum("data"), 3, false), CodeInvalidInput) // too big
		wantCode(t, tx.Remove(ctx, "d/f", "short", 100, false), CodeInvalidInput)
		if err := tx.Remove(ctx, "d/f", sum("data"), 100, false); err != nil {
			t.Fatal(err)
		}
		absent(t, root, "d/f")
		wantCode(t, tx.Remove(ctx, "d/f", sum("data"), 100, false), CodeInvalidInput)
		if err := tx.Remove(ctx, "d/f", sum("data"), 100, true); err != nil {
			t.Fatal(err)
		}
		// Refused targets.
		wantCode(t, tx.Remove(ctx, "d", sum(""), 100, false), CodeInvalidInput)
		wantCode(t, tx.Remove(ctx, "d", sum(""), 100, true), CodeInvalidInput)
		put(t, root, lockRel, "", 0o600)
		put(t, root, archiveLockRel, "", 0o600)
		for _, p := range []string{lockRel, archiveLockRel, policyRel} {
			wantCode(t, tx.Remove(ctx, p, sum(""), 100, true), CodeInvalidInput)
			if _, err := os.Lstat(filepath.Join(root, p)); err != nil {
				t.Fatalf("%s removed", p)
			}
		}
		// Symlinked parent and target.
		_ = os.Symlink("d", filepath.Join(root, "lnk"))
		wantCode(t, tx.Remove(ctx, "lnk/f", sum("x"), 100, true), CodeConflict)
		put(t, root, "d/g", "g", 0o644)
		_ = os.Symlink("g", filepath.Join(root, "d/sl"))
		wantCode(t, tx.Remove(ctx, "d/sl", sum("g"), 100, true), CodeConflict)
		put(t, root, "file", "x", 0o644)
		wantCode(t, tx.Remove(ctx, "file/x", sum("g"), 100, true), CodeConflict)
		wantCode(t, tx.Remove(ctx, "../x", sum("g"), 100, true), CodeInvalidInput)
		// Policy, read and write separately.
		put(t, root, "pol/f", "x", 0o644)
		for _, p := range [][2]string{{"nomatch/**", "pol/**"}, {"pol/**", "nomatch/**"}} {
			setPolicy(t, root, p[0], p[1])
			wantCode(t, tx.Remove(ctx, "pol/f", sum("x"), 100, true), CodePolicyDenied)
			if slurp(t, root, "pol/f") != "x" {
				t.Fatal("denied file removed")
			}
		}
	})
}

func TestRenameNoReplace(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		put(t, root, "a/src", "S", 0o640)
		put(t, root, "a/dst", "D", 0o644)
		wantCode(t, tx.RenameNoReplace(ctx, "a/src", "a/dst"), CodeConflict)
		if slurp(t, root, "a/src") != "S" || slurp(t, root, "a/dst") != "D" {
			t.Fatal("conflict changed files")
		}
		if err := tx.RenameNoReplace(ctx, "a/src", "b/c/moved"); err != nil {
			t.Fatal(err)
		}
		absent(t, root, "a/src")
		if slurp(t, root, "b/c/moved") != "S" || mode(t, root, "b/c/moved") != 0o640 || mode(t, root, "b") != 0o700 {
			t.Fatal("move wrong")
		}
		wantCode(t, tx.RenameNoReplace(ctx, "a/dst", "a/dst"), CodeInvalidInput)
		wantCode(t, tx.RenameNoReplace(ctx, "a", "z"), CodeInvalidInput)
		wantCode(t, tx.RenameNoReplace(ctx, "a/missing", "z"), CodeInvalidInput)
		wantCode(t, tx.RenameNoReplace(ctx, "../x", "z"), CodeInvalidInput)
		wantCode(t, tx.RenameNoReplace(ctx, "a/dst", "../z"), CodeInvalidInput)
		_ = os.Symlink("dst", filepath.Join(root, "a/sl"))
		wantCode(t, tx.RenameNoReplace(ctx, "a/sl", "z"), CodeConflict)
		_ = os.Symlink("a", filepath.Join(root, "lnk"))
		wantCode(t, tx.RenameNoReplace(ctx, "lnk/dst", "z"), CodeConflict)
		wantCode(t, tx.RenameNoReplace(ctx, "a/dst", "lnk/z"), CodeConflict)
		put(t, root, lockRel, "", 0o600)
		wantCode(t, tx.RenameNoReplace(ctx, lockRel, "z"), CodeInvalidInput)
		wantCode(t, tx.RenameNoReplace(ctx, "a/dst", policyRel), CodeInvalidInput)
		wantCode(t, tx.RenameNoReplace(ctx, "a/dst", archiveLockRel), CodeInvalidInput)
		// Policy on either path, read and write separately; nothing changes.
		for _, p := range [][2]string{{"nomatch/**", "den/**"}, {"den/**", "nomatch/**"}} {
			setPolicy(t, root, p[0], p[1])
			wantCode(t, tx.RenameNoReplace(ctx, "a/dst", "den/x"), CodePolicyDenied)
			put(t, root, "den/f", "x", 0o644)
			wantCode(t, tx.RenameNoReplace(ctx, "den/f", "ok/x"), CodePolicyDenied)
			absent(t, root, "ok/x")
			_ = os.Remove(filepath.Join(root, "den/f"))
		}
		if slurp(t, root, "a/dst") != "D" {
			t.Fatal("dst changed")
		}
	})
}

func TestRenameReplace(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		put(t, root, "n/new", "NEW", 0o600)
		put(t, root, "n/cur", "OLD", 0o644)
		wantCode(t, tx.RenameReplace(ctx, "n/new", "n/cur", sum("wrong"), 100), CodeConflict)
		if slurp(t, root, "n/new") != "NEW" || slurp(t, root, "n/cur") != "OLD" {
			t.Fatal("mismatch changed files")
		}
		err := tx.RenameReplace(ctx, "n/new", "n/cur", sum("wrong"), 100)
		if err == nil || !strings.Contains(err.Error(), sum("OLD")) {
			t.Fatalf("conflict must name current digest: %v", err)
		}
		if mode(t, root, "n/new") != 0o600 {
			t.Fatal("mode changed on mismatch")
		}
		wantCode(t, tx.RenameReplace(ctx, "n/new", "n/cur", sum("OLD"), 2), CodeInvalidInput)
		wantCode(t, tx.RenameReplace(ctx, "n/new", "n/cur", "short", 100), CodeInvalidInput)
		if err := tx.RenameReplace(ctx, "n/new", "n/cur", sum("OLD"), 100); err != nil {
			t.Fatal(err)
		}
		absent(t, root, "n/new")
		if slurp(t, root, "n/cur") != "NEW" || mode(t, root, "n/cur") != 0o644 {
			t.Fatalf("swap wrong: %q %o", slurp(t, root, "n/cur"), mode(t, root, "n/cur"))
		}
		wantCode(t, tx.RenameReplace(ctx, "n/cur", "n/cur", sum("NEW"), 100), CodeInvalidInput)
		wantCode(t, tx.RenameReplace(ctx, "n", "n/cur", sum("NEW"), 100), CodeInvalidInput)
		put(t, root, "n/x", "x", 0o644)
		wantCode(t, tx.RenameReplace(ctx, "n/x", "n", sum("NEW"), 100), CodeInvalidInput)
		wantCode(t, tx.RenameReplace(ctx, "n/x", "n/absent", sum("NEW"), 100), CodeInvalidInput)
		wantCode(t, tx.RenameReplace(ctx, "n/x", policyRel, sum("x"), 1<<20), CodeInvalidInput)
		wantCode(t, tx.RenameReplace(ctx, lockRel, "n/cur", sum("x"), 100), CodeInvalidInput)
		_ = os.Symlink("cur", filepath.Join(root, "n/sl"))
		wantCode(t, tx.RenameReplace(ctx, "n/x", "n/sl", sum("NEW"), 100), CodeConflict)
		wantCode(t, tx.RenameReplace(ctx, "n/sl", "n/cur", sum("NEW"), 100), CodeConflict)
		// Policy.
		for _, p := range [][2]string{{"nomatch/**", "n/cur"}, {"n/cur", "nomatch/**"}} {
			setPolicy(t, root, p[0], p[1])
			wantCode(t, tx.RenameReplace(ctx, "n/x", "n/cur", sum("NEW"), 100), CodePolicyDenied)
		}
		if slurp(t, root, "n/cur") != "NEW" || slurp(t, root, "n/x") != "x" {
			t.Fatal("denied rename changed files")
		}
	})
}

func TestOpenReadAndHashFile(t *testing.T) {
	s, root := initProject(t)
	ctx := context.Background()
	put(t, root, "r/f", "0123456789", 0o644)
	h, err := s.OpenRead(ctx, "r/f", 10)
	if err != nil {
		t.Fatal(err)
	}
	if h.Size() != 10 {
		t.Fatal(h.Size())
	}
	buf := make([]byte, 4)
	if n, err := h.ReadAt(buf, 3); n != 4 || err != nil || string(buf) != "3456" {
		t.Fatalf("%d %v %q", n, err, buf)
	}
	if n, err := h.ReadAt(buf, 8); n != 2 || err != io.EOF {
		t.Fatalf("%d %v", n, err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := make([]byte, 2)
			if _, err := h.ReadAt(b, 4); err != nil || string(b) != "45" {
				t.Error(err, b)
			}
		}()
	}
	wg.Wait()
	_ = os.WriteFile(filepath.Join(root, "r/f"), []byte("0123456789abc"), 0o644)
	if h.Size() != 10 {
		t.Fatal("size must be fixed at open")
	}
	_ = h.Close()
	_, err = s.OpenRead(ctx, "r/f", 10)
	wantCode(t, err, CodeInvalidInput)
	put(t, root, "r/f", "0123456789", 0o644)
	res, err := s.HashFile(ctx, "r/f", 10)
	if err != nil || res.Size != 10 || res.SHA256 != sum("0123456789") || res.Path != "r/f" {
		t.Fatalf("%+v %v", res, err)
	}
	_, err = s.HashFile(ctx, "r/f", 9)
	wantCode(t, err, CodeInvalidInput)
	_, err = s.HashFile(ctx, "r/f", -1)
	wantCode(t, err, CodeInvalidInput)
	_, err = s.HashFile(ctx, "r/none", 10)
	wantCode(t, err, CodeInvalidInput)
	_, err = s.HashFile(ctx, "r", 10)
	wantCode(t, err, CodeConflict)
	_, err = s.OpenRead(ctx, "r", 10)
	wantCode(t, err, CodeConflict)
	_, err = s.OpenRead(ctx, "../x", 10)
	wantCode(t, err, CodeInvalidInput)
	_ = os.Symlink("r", filepath.Join(root, "lnk"))
	_, err = s.HashFile(ctx, "lnk/f", 10)
	wantCode(t, err, CodeConflict)
	_ = os.Symlink("f", filepath.Join(root, "r/sl"))
	_, err = s.OpenRead(ctx, "r/sl", 10)
	wantCode(t, err, CodeConflict)
	if mkfifo(t, filepath.Join(root, "r/fifo")) {
		_, err = s.OpenRead(ctx, "r/fifo", 10)
		wantCode(t, err, CodeConflict)
	}
	// Read policy at open.
	setPolicy(t, root, "r/**", "nomatch/**")
	_, err = s.OpenRead(ctx, "r/f", 10)
	wantCode(t, err, CodePolicyDenied)
	_, err = s.HashFile(ctx, "r/f", 10)
	wantCode(t, err, CodePolicyDenied)
	// Cancelled context aborts hashing.
	setPolicy(t, root, "nomatch/**", "nomatch/**")
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.HashFile(cctx, "r/f", 10); err == nil {
		t.Fatal("cancelled hash succeeded")
	}
}

// --- fault injection ---

func faultAt(point string) FaultHook {
	return func(p string) error {
		if p == point {
			return errInjected
		}
		return nil
	}
}

func TestFaultDerivedStoreCloseIsNoop(t *testing.T) {
	s, root := initProject(t)
	d := s.WithFaultHook(faultAt("x"))
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	put(t, root, "f", "x", 0o644)
	if _, err := s.ReadFile(context.Background(), "f", 10); err != nil {
		t.Fatalf("original broken after derived close: %v", err)
	}
	tx(t, s, func(ctx context.Context, tx *Tx) {
		if _, err := tx.Create(ctx, "g", []byte("y")); err != nil {
			t.Fatal(err)
		}
	})
	if s.hook != nil {
		t.Fatal("original has a hook")
	}
}

func faultTx(t *testing.T, s *Store, point string, fn func(ctx context.Context, tx *Tx) error) error {
	t.Helper()
	d := s.WithFaultHook(faultAt(point))
	ctx := context.Background()
	return d.WithLock(ctx, func(tx *Tx) error { return fn(ctx, tx) })
}

func TestFaultPoints(t *testing.T) {
	withUmask(t)
	check := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, errInjected) {
			t.Fatalf("want injected fault, got %v", err)
		}
	}

	t.Run("create.after_link", func(t *testing.T) {
		s, root := initProject(t)
		check(t, faultTx(t, s, "create.after_link", func(ctx context.Context, tx *Tx) error {
			_, err := tx.Create(ctx, "d/f", []byte("data"))
			return err
		}))
		if slurp(t, root, "d/f") != "data" {
			t.Fatal("target not published")
		}
		if len(tempsIn(t, root, "d")) != 1 {
			t.Fatalf("temp must remain: %v", tempsIn(t, root, "d"))
		}
		tx(t, s, func(ctx context.Context, tx *Tx) {
			_, err := tx.CreateStream(ctx, "d/f", 10, "", writeFn("data"))
			wantCode(t, err, CodeConflict)
			if HashOf(t, root, "d/f") != sum("data") {
				t.Fatal("digest")
			}
			res, err := tx.RemoveTemps(ctx, "d")
			if err != nil || len(res.Removed) != 1 {
				t.Fatalf("%+v %v", res, err)
			}
		})
	})

	t.Run("replace.after_rename", func(t *testing.T) {
		s, root := initProject(t)
		put(t, root, "d/f", "old", 0o644)
		check(t, faultTx(t, s, "replace.after_rename", func(ctx context.Context, tx *Tx) error {
			_, err := tx.Replace(ctx, "d/f", sum("old"), []byte("new"))
			return err
		}))
		if slurp(t, root, "d/f") != "new" {
			t.Fatal("new bytes expected")
		}
		tx(t, s, func(ctx context.Context, tx *Tx) {
			_, err := tx.Replace(ctx, "d/f", sum("new"), []byte("newer"))
			if err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("create_stream.after_temp_write", func(t *testing.T) {
		s, root := initProject(t)
		check(t, faultTx(t, s, "create_stream.after_temp_write", func(ctx context.Context, tx *Tx) error {
			_, err := tx.CreateStream(ctx, "d/f", 10, "", writeFn("data"))
			return err
		}))
		absent(t, root, "d/f")
		temps := tempsIn(t, root, "d")
		if len(temps) != 1 || slurp(t, root, "d/"+temps[0]) != "data" {
			t.Fatalf("complete temp expected: %v", temps)
		}
		tx(t, s, func(ctx context.Context, tx *Tx) {
			if res, err := tx.CreateStream(ctx, "d/f", 10, "", writeFn("data")); err != nil || res.Size != 4 {
				t.Fatalf("%+v %v", res, err)
			}
			if res, err := tx.RemoveTemps(ctx, "d"); err != nil || len(res.Removed) != 1 {
				t.Fatalf("%+v %v", res, err)
			}
		})
	})

	t.Run("create_stream.after_publish", func(t *testing.T) {
		s, root := initProject(t)
		check(t, faultTx(t, s, "create_stream.after_publish", func(ctx context.Context, tx *Tx) error {
			_, err := tx.CreateStream(ctx, "d/f", 10, "", writeFn("data"))
			return err
		}))
		if slurp(t, root, "d/f") != "data" || len(tempsIn(t, root, "d")) != 0 {
			t.Fatal("published file expected, no temp")
		}
		tx(t, s, func(ctx context.Context, tx *Tx) {
			_, err := tx.CreateStream(ctx, "d/f", 10, "", writeFn("data"))
			wantCode(t, err, CodeConflict)
		})
	})

	t.Run("remove.before_unlink", func(t *testing.T) {
		s, root := initProject(t)
		put(t, root, "d/f", "data", 0o644)
		check(t, faultTx(t, s, "remove.before_unlink", func(ctx context.Context, tx *Tx) error {
			return tx.Remove(ctx, "d/f", sum("data"), 10, false)
		}))
		if slurp(t, root, "d/f") != "data" {
			t.Fatal("file must be intact")
		}
		tx(t, s, func(ctx context.Context, tx *Tx) {
			if err := tx.Remove(ctx, "d/f", sum("data"), 10, false); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("rename_no_replace.before_rename", func(t *testing.T) {
		s, root := initProject(t)
		put(t, root, "d/a", "A", 0o644)
		check(t, faultTx(t, s, "rename_no_replace.before_rename", func(ctx context.Context, tx *Tx) error {
			return tx.RenameNoReplace(ctx, "d/a", "d/b")
		}))
		if slurp(t, root, "d/a") != "A" {
			t.Fatal("source changed")
		}
		absent(t, root, "d/b")
		tx(t, s, func(ctx context.Context, tx *Tx) {
			if err := tx.RenameNoReplace(ctx, "d/a", "d/b"); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("rename_no_replace.after_rename", func(t *testing.T) {
		s, root := initProject(t)
		put(t, root, "d/a", "A", 0o644)
		check(t, faultTx(t, s, "rename_no_replace.after_rename", func(ctx context.Context, tx *Tx) error {
			return tx.RenameNoReplace(ctx, "d/a", "d/b")
		}))
		absent(t, root, "d/a")
		if slurp(t, root, "d/b") != "A" {
			t.Fatal("target expected")
		}
		tx(t, s, func(ctx context.Context, tx *Tx) {
			wantCode(t, tx.RenameNoReplace(ctx, "d/a", "d/b"), CodeInvalidInput) // source gone
		})
	})

	t.Run("rename_replace.before_rename", func(t *testing.T) {
		s, root := initProject(t)
		put(t, root, "d/new", "N", 0o600)
		put(t, root, "d/cur", "C", 0o644)
		check(t, faultTx(t, s, "rename_replace.before_rename", func(ctx context.Context, tx *Tx) error {
			return tx.RenameReplace(ctx, "d/new", "d/cur", sum("C"), 10)
		}))
		if slurp(t, root, "d/new") != "N" || slurp(t, root, "d/cur") != "C" {
			t.Fatal("both must be unchanged")
		}
		tx(t, s, func(ctx context.Context, tx *Tx) {
			if err := tx.RenameReplace(ctx, "d/new", "d/cur", sum("C"), 10); err != nil {
				t.Fatal(err)
			}
		})
		if slurp(t, root, "d/cur") != "N" {
			t.Fatal("retry did not swap")
		}
	})

	t.Run("rename_replace.after_rename", func(t *testing.T) {
		s, root := initProject(t)
		put(t, root, "d/new", "N", 0o600)
		put(t, root, "d/cur", "C", 0o644)
		check(t, faultTx(t, s, "rename_replace.after_rename", func(ctx context.Context, tx *Tx) error {
			return tx.RenameReplace(ctx, "d/new", "d/cur", sum("C"), 10)
		}))
		absent(t, root, "d/new")
		if slurp(t, root, "d/cur") != "N" || mode(t, root, "d/cur") != 0o644 {
			t.Fatal("swap expected")
		}
	})

	t.Run("mkdir.after_component", func(t *testing.T) {
		s, root := initProject(t)
		check(t, faultTx(t, s, "mkdir.after_component", func(ctx context.Context, tx *Tx) error {
			return tx.Mkdir(ctx, "a/b/c")
		}))
		if _, err := os.Lstat(filepath.Join(root, "a")); err != nil {
			t.Fatal("first component must remain")
		}
		absent(t, root, "a/b")
		tx(t, s, func(ctx context.Context, tx *Tx) {
			if err := tx.Mkdir(ctx, "a/b/c"); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("named_lock.after_acquire", func(t *testing.T) {
		s, root := initProject(t)
		tx(t, s, func(ctx context.Context, tx *Tx) {
			if err := tx.Mkdir(ctx, ".forgia/archive"); err != nil {
				t.Fatal(err)
			}
		})
		ran := false
		d := s.WithFaultHook(faultAt("named_lock.after_acquire"))
		err := d.WithNamedLock(context.Background(), archiveLockRel, func(context.Context) error { ran = true; return nil })
		check(t, err)
		if ran {
			t.Fatal("fn must not run")
		}
		if _, err := os.Lstat(filepath.Join(root, archiveLockRel)); err != nil {
			t.Fatal("lock file must remain")
		}
		// Lock was released: a normal call succeeds immediately.
		bounded(t, 2*lockWait, func() {
			if err := s.WithNamedLock(context.Background(), archiveLockRel, func(context.Context) error { return nil }); err != nil {
				t.Error(err)
			}
		})
	})
}

func HashOf(t *testing.T, root, rel string) string {
	t.Helper()
	return sum(slurp(t, root, rel))
}

func TestPrimitivesFailClosedWhenPolicyDisappears(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	put(t, root, "f", "x", 0o644)
	put(t, root, "g", "y", 0o644)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		if err := os.Remove(filepath.Join(root, policyRel)); err != nil {
			t.Fatal(err)
		}
		wantCode(t, tx.Mkdir(ctx, "m"), CodeInvalidPolicy)
		wantCode(t, tx.RemoveEmptyDir(ctx, "m"), CodeInvalidPolicy)
		_, err := tx.CreateStream(ctx, "n", 1, "", writeFn("x"))
		wantCode(t, err, CodeInvalidPolicy)
		wantCode(t, tx.Remove(ctx, "f", sum("x"), 10, false), CodeInvalidPolicy)
		_, err = tx.RemoveTemps(ctx, "w")
		wantCode(t, err, CodeInvalidPolicy)
		wantCode(t, tx.RenameNoReplace(ctx, "f", "h"), CodeInvalidPolicy)
		wantCode(t, tx.RenameReplace(ctx, "f", "g", sum("y"), 10), CodeInvalidPolicy)
		_, err = tx.Store.OpenRead(ctx, "f", 10)
		wantCode(t, err, CodeInvalidPolicy)
		_, err = tx.Store.HashFile(ctx, "f", 10)
		wantCode(t, err, CodeInvalidPolicy)
	})
	wantCode(t, s.WithNamedLock(context.Background(), archiveLockRel, func(context.Context) error { return nil }), CodeInvalidPolicy)
}

func TestStreamCancelledMidWrite(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		cctx, cancel := context.WithCancel(ctx)
		_, err := tx.CreateStream(cctx, "d/f", 100, "", func(w io.Writer) error {
			if _, err := w.Write([]byte("a")); err != nil {
				return err
			}
			cancel()
			_, err := w.Write([]byte("b"))
			return err
		})
		if err == nil {
			t.Fatal("cancel ignored")
		}
		absent(t, root, "d/f")
		if len(tempsIn(t, root, "d")) != 0 {
			t.Fatal("temp left")
		}
	})
}

func TestNamedLockFileProblems(t *testing.T) {
	s, root := archiveProject(t)
	ctx := context.Background()
	noop := func(context.Context) error { t.Error("fn ran"); return nil }
	_ = os.Mkdir(filepath.Join(root, archiveLockRel), 0o700)
	wantCode(t, s.WithNamedLock(ctx, archiveLockRel, noop), CodeConflict)
	_ = os.Remove(filepath.Join(root, archiveLockRel))
	_ = os.Symlink("x", filepath.Join(root, archiveLockRel))
	wantCode(t, s.WithNamedLock(ctx, archiveLockRel, noop), CodeConflict)
}

func TestLimitArithmeticR1(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		put(t, root, "m/f", "hello", 0o644)
		res, err := s.HashFile(ctx, "m/f", math.MaxInt64)
		if err != nil || res.Size != 5 || res.SHA256 != sum("hello") {
			t.Fatalf("HashFile max=MaxInt64: %+v %v", res, err)
		}
		wantCode(t, tx.Remove(ctx, "m/f", sum(""), math.MaxInt64, false), CodeConflict)
		if slurp(t, root, "m/f") != "hello" {
			t.Fatal("Remove with a wrong digest changed the file")
		}
		for _, bad := range []int64{0, -1, math.MinInt64} {
			_, err := s.HashFile(ctx, "m/f", bad)
			wantCode(t, err, CodeInvalidInput)
			_, err = s.OpenRead(ctx, "m/f", bad)
			wantCode(t, err, CodeInvalidInput)
			wantCode(t, tx.Remove(ctx, "m/f", sum("hello"), bad, false), CodeInvalidInput)
			wantCode(t, tx.RenameReplace(ctx, "m/f", "m/f2", sum("hello"), bad), CodeInvalidInput)
		}
		if _, err := hashStream(ctx, strings.NewReader("x"), 0); err == nil {
			t.Fatal("hashStream max=0 accepted")
		}
		r, err := tx.CreateStream(ctx, "m/g", math.MaxInt64, sum("abc"), writeFn("abc"))
		if err != nil || r.Size != 3 {
			t.Fatalf("CreateStream max=MaxInt64: %+v %v", r, err)
		}
		if err := tx.Remove(ctx, "m/f", sum("hello"), math.MaxInt64, false); err != nil {
			t.Fatal(err)
		}
	})
}

func TestProtectedCaseInsensitiveN2(t *testing.T) {
	withUmask(t)
	s, _ := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		wantCode(t, tx.Remove(ctx, ".forgia/guardrails/DENY.TOML", sum("x"), 100, true), CodeInvalidInput)
		wantCode(t, tx.RenameReplace(ctx, ".forgia/guardrails/Deny.toml", "a", sum("x"), 100), CodeInvalidInput)
		wantCode(t, tx.RenameReplace(ctx, "a", ".FORGIA/guardrails/deny.toml", sum("x"), 100), CodeInvalidInput)
	})
}

func TestHeldMarkerExpiresN1(t *testing.T) {
	withUmask(t)
	s, _ := initProject(t)
	ctx := context.Background()
	tx(t, s, func(ctx context.Context, tx *Tx) {
		if err := tx.Mkdir(ctx, ".forgia/archive"); err != nil {
			t.Fatal(err)
		}
	})
	var kept context.Context
	if err := s.WithNamedLock(ctx, archiveLockRel, func(lctx context.Context) error {
		kept = lctx
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateStreamUnlocked(kept, ".forgia/archive/tmp/late.part", 10, "", writeFn("hi"))
	wantCode(t, err, CodeInvalidInput)
}

func TestRenameReplaceSymlinkSourceN3(t *testing.T) {
	withUmask(t)
	s, root := initProject(t)
	tx(t, s, func(ctx context.Context, tx *Tx) {
		put(t, root, "n/cur", "OLD", 0o644)
		put(t, root, "n/target", "TGT", 0o600)
		if err := os.Symlink("target", filepath.Join(root, "n/new")); err != nil {
			t.Skip("symlink unavailable")
		}
		wantCode(t, tx.RenameReplace(ctx, "n/new", "n/cur", sum("OLD"), 100), CodeConflict)
		if fi, _ := os.Stat(filepath.Join(root, "n/target")); fi.Mode().Perm() != 0o600 {
			t.Fatal("symlink target mode changed")
		}
	})
}

func liveFlag() *atomic.Bool {
	b := &atomic.Bool{}
	b.Store(true)
	return b
}
