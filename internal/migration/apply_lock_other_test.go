//go:build !unix

package migration

import "testing"

func lockHeld(t *testing.T, _ string) bool {
	t.Helper()
	t.Skip("advisory locks are not available on this platform")
	return false
}
