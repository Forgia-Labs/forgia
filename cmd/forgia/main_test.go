package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMain lets the test binary act as the forgia binary: with
// FORGIA_TEST_RUN_MAIN=1 it runs the real main() with the given arguments.
func TestMain(m *testing.M) {
	if os.Getenv("FORGIA_TEST_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func runMain(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	c := exec.Command(os.Args[0], args...)
	c.Env = append(os.Environ(), "FORGIA_TEST_RUN_MAIN=1", "XDG_CONFIG_HOME="+t.TempDir(), "HOME="+t.TempDir())
	c.Dir = t.TempDir()
	var so, se bytes.Buffer
	c.Stdout, c.Stderr = &so, &se
	err := c.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return so.String(), se.String(), code
}

func TestUnknownCommandIsReported(t *testing.T) {
	for _, name := range []string{"exec", "batch", "watch"} {
		_, stderr, code := runMain(t, name)
		if code != 1 {
			t.Errorf("%s: exit code %d, want 1", name, code)
		}
		if !strings.Contains(stderr, "Error:") || !strings.Contains(stderr, "unknown command") || !strings.Contains(stderr, name) {
			t.Errorf("%s: stderr = %q, want an unknown-command error", name, stderr)
		}
	}
}

func TestSkillConfigurationErrorExitsOneWithMessage(t *testing.T) {
	_, stderr, code := runMain(t, "skill", "fd-new")
	if code != 1 || !strings.Contains(stderr, "Error:") {
		t.Errorf("code=%d stderr=%q", code, stderr)
	}
}

func TestMCPServeFailureReportedOnce(t *testing.T) {
	_, stderr, code := runMain(t, "mcp", "serve", "--authoring")
	if code != 1 || strings.Count(stderr, "--authoring requires an explicit --project-root") != 1 {
		t.Errorf("code=%d stderr=%q", code, stderr)
	}
}

func TestMCPServeUnknownFlagReportedOnce(t *testing.T) {
	_, stderr, code := runMain(t, "mcp", "serve", "--bogus")
	if code != 1 || strings.Count(stderr, "unknown flag: --bogus") != 1 {
		t.Errorf("code=%d stderr=%q", code, stderr)
	}
}
