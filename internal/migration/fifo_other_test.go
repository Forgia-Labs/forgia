//go:build !unix

package migration

import "testing"

// makeFIFO skips the test where the system has no named pipes.
func makeFIFO(t *testing.T, _ string) {
	t.Helper()
	t.Skip("named pipes need a Unix system")
}
