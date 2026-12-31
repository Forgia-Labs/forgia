//go:build !unix

package vault

import (
	"context"
	"errors"
	"testing"
)

// The stubs report the unsupported-platform error by construction; this file
// is compiled by the cross-platform vet and runs on non-unix hosts.
func withUmask(t *testing.T) { t.Helper() }

func mkfifo(t *testing.T, _ string) bool { t.Helper(); return false }

func TestStubsReportUnsupported(t *testing.T) {
	if _, err := tryLockFile(nil); !errors.Is(err, errUnsupportedPlatform) {
		t.Errorf("tryLockFile: %v", err)
	}
	if err := unlockFile(nil); !errors.Is(err, errUnsupportedPlatform) {
		t.Errorf("unlockFile: %v", err)
	}
	if err := renameNoReplace(0, "a", "b"); !errors.Is(err, errUnsupportedPlatform) {
		t.Errorf("renameNoReplace: %v", err)
	}
	// FD-017 SDD-003, case A-29: the exchange and the cross-directory
	// no-replace rename are unsupported here, so a migration fails at its probe.
	if err := renameExchange(0, "a", 0, "b"); !errors.Is(err, errUnsupportedPlatform) {
		t.Errorf("renameExchange: %v", err)
	}
	if err := renameNoReplaceAt(0, "a", 0, "b"); !errors.Is(err, errUnsupportedPlatform) {
		t.Errorf("renameNoReplaceAt: %v", err)
	}
	if err := platformCheck(); !errors.Is(err, errUnsupportedPlatform) || CodeOf(err) != CodeIO {
		t.Errorf("platformCheck: %v", err)
	}
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = s.WithNamedLock(context.Background(), archiveLockRel, func(context.Context) error { return nil })
	if !errors.Is(err, errUnsupportedPlatform) {
		t.Errorf("WithNamedLock: %v", err)
	}
}
