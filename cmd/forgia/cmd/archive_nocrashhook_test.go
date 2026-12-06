//go:build !(fd012crash && unix)

package cmd

import "testing"

// Without the fd012crash tag the hook does not exist, whatever the environment says.
func TestArchiveStepHookIsNilWithoutTheTag(t *testing.T) {
	t.Setenv("FORGIA_TEST_CRASH_AT", "pack.plan.after_journal")
	if archiveStepHook() != nil {
		t.Fatal("the shipped build has a step hook")
	}
}
