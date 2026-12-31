//go:build !linux

package steeringtest

import "testing"

// OpenCounter is not available on this platform; WatchOpens returns nil and
// the tests that use it rely on the recorded reads alone.
type OpenCounter struct{}

// WatchOpens returns nil: there is no kernel report of opens here.
func WatchOpens(testing.TB, ...string) *OpenCounter { return nil }

// Counts returns nothing.
func (c *OpenCounter) Counts() map[string]int { return nil }
