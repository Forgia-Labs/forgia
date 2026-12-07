//go:build fd012crash && unix

package cmd

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestArchiveCrashHookParsing(t *testing.T) {
	for spec, wantHook := range map[string]bool{
		"": false, "pack.plan.after_journal": true, "pack.plan.after_journal:3": true,
		"pack.plan.after_journal:0": false, "pack.plan.after_journal:-1": false, "pack.plan.after_journal:x": false,
	} {
		t.Run(spec, func(t *testing.T) {
			t.Setenv("FORGIA_TEST_CRASH_AT", spec)
			if got := archiveStepHook() != nil; got != wantHook {
				t.Fatalf("hook present = %v, want %v", got, wantHook)
			}
		})
	}
}

func TestArchiveCrashHookCountsOnlyItsPoint(t *testing.T) {
	t.Setenv("FORGIA_TEST_CRASH_AT", "pack.build.after_pack:2")
	h := archiveStepHook()
	for _, p := range []string{"pack.plan.after_journal", "pack.build.after_pack:1", "other", "pack.build.after_pack"} {
		if err := h.Step(p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	// the first call of the exact point is call 1 of 2: still alive
	if err := h.Step("pack.plan.after_journal"); err != nil {
		t.Fatal(err)
	}
}

// The child process calls the hook until it kills itself.
func TestArchiveCrashHookChild(t *testing.T) {
	if os.Getenv("FORGIA_HOOK_CHILD") != "1" {
		t.Skip("child of TestArchiveCrashHookKills")
	}
	h := archiveStepHook()
	_ = h.Step("pack.plan.after_journal")
	_ = h.Step("pack.plan.after_journal")
	os.Exit(0) // not reached when the hook fires at call 2
}

func TestArchiveCrashHookKills(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestArchiveCrashHookChild$")
	cmd.Env = append(os.Environ(), "FORGIA_HOOK_CHILD=1", "FORGIA_TEST_CRASH_AT=pack.plan.after_journal:2")
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("the child was not killed: %v", err)
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("child status %v", ee)
	}
}
