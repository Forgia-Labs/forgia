//go:build unix

package vault

import (
	"context"
	"io"
	"runtime"
	"syscall"
	"testing"
)

// withUmask sets the process umask to 022 for the test (tests using it are not parallel).
func withUmask(t *testing.T) {
	t.Helper()
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
}

func mkfifo(t *testing.T, p string) bool {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	return true
}

func TestPlatformCheckHost(t *testing.T) {
	supported := runtime.GOOS == "darwin" || runtime.GOOS == "linux"
	if err := platformCheck(); (err == nil) != supported {
		t.Fatalf("platformCheck on %s: %v", runtime.GOOS, err)
	}
}

// TestEveryExtensionMutationSucceedsOnHost runs each new mutation once on a
// valid vault (darwin and linux; other unix hosts must refuse them).
func TestEveryExtensionMutationSucceedsOnHost(t *testing.T) {
	s, _ := initProject(t)
	ctx := context.Background()
	supported := runtime.GOOS == "darwin" || runtime.GOOS == "linux"
	check := func(name string, err error) {
		t.Helper()
		if supported && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !supported && (err == nil || CodeOf(err) != CodeIO) {
			t.Errorf("%s: want io_error on unsupported host, got %v", name, err)
		}
	}
	w := func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }
	err := s.WithLock(ctx, func(tx *Tx) error {
		check("Mkdir", tx.Mkdir(ctx, "p/q"))
		_, err := tx.CreateStream(ctx, "p/a", 1, "", w)
		check("CreateStream", err)
		_, err = tx.CreateStream(ctx, "p/b", 1, "", w)
		check("CreateStream b", err)
		check("RenameNoReplace", tx.RenameNoReplace(ctx, "p/a", "p/q/a"))
		check("RenameReplace", tx.RenameReplace(ctx, "p/b", "p/q/a", sum("x"), 10))
		_, err = tx.RemoveTemps(ctx, "p")
		check("RemoveTemps", err)
		check("Remove", tx.Remove(ctx, "p/q/a", sum("x"), 10, false))
		check("RemoveEmptyDir", tx.RemoveEmptyDir(ctx, "p/q"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if supported {
		if err := s.WithNamedLock(ctx, archiveLockRel, func(context.Context) error { return nil }); err == nil {
			t.Fatal("missing parent must be refused")
		}
	}
}
