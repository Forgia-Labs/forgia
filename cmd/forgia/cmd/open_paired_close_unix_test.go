//go:build unix

package cmd

import (
	"path/filepath"
	"runtime/debug"
	"syscall"
	"testing"
)

// openFDs counts the open descriptors of this process below 1024.
func openFDs() int {
	n := 0
	for fd := 0; fd < 1024; fd++ {
		if d, err := syscall.Dup(fd); err == nil {
			_ = syscall.Close(d)
			n++
		}
	}
	return n
}

// TestOpenPairedVaultClosesItsStore pins 003 N-5: the Store opened by
// openPairedVault is closed by the returned function, and on the error paths
// nothing stays open.
func TestOpenPairedVaultClosesItsStore(t *testing.T) {
	p := newCLIProject(t)
	p.createFD("FD-t1")
	_, c, err := openPairedVault(p.dir) // warm up
	if err != nil {
		t.Fatal(err)
	}
	c()
	defer debug.SetGCPercent(debug.SetGCPercent(-1)) // a leaked handle must not be reclaimed by a finalizer mid-test
	before := openFDs()
	for i := 0; i < 20; i++ {
		_, c, err := openPairedVault(p.dir)
		if err != nil {
			t.Fatal(err)
		}
		c()
	}
	for i := 0; i < 5; i++ {
		if _, c, err := openPairedVault(filepath.Join(p.dir, "nowhere")); err == nil || c != nil {
			t.Fatal("a missing vault must fail without a close function")
		}
	}
	if after := openFDs(); after > before {
		t.Errorf("descriptors grew from %d to %d: the Store is not closed", before, after)
	}
}
