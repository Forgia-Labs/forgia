//go:build unix

package migration

import (
	"syscall"
	"testing"
)

// makeFIFO creates a named pipe at path: an entry that is neither a regular
// file, a directory nor a symbolic link. Opening it for reading would block,
// so a test that plans beside it also shows that it is never opened.
func makeFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}
