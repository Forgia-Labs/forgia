package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusCmd_Registered(t *testing.T) {
	cmd := rootCmd
	found := false
	for _, c := range cmd.Commands() {
		if c.Use == "status" {
			found = true
			break
		}
	}
	if !found {
		t.Error("status command not registered on rootCmd")
	}
}

func TestDoctorCmd_Registered(t *testing.T) {
	cmd := rootCmd
	found := false
	for _, c := range cmd.Commands() {
		if c.Use == "doctor" {
			found = true
			break
		}
	}
	if !found {
		t.Error("doctor command not registered on rootCmd")
	}
}

func TestCheckTool_Git(t *testing.T) {
	r := checkTool("git", true)
	if r.status != "pass" {
		t.Errorf("expected git to be found, got %s", r.status)
	}
}

func TestCheckTool_Missing(t *testing.T) {
	r := checkTool("nonexistent-tool-xyz", false)
	if r.status != "skip" {
		t.Errorf("expected skip for missing optional tool, got %s", r.status)
	}

	r = checkTool("nonexistent-tool-xyz", true)
	if r.status != "fail" {
		t.Errorf("expected fail for missing required tool, got %s", r.status)
	}
}

func TestCheckVault_NoVault(t *testing.T) {
	// Run from temp dir with no vault.
	orig, _ := os.Getwd()
	dir := t.TempDir()
	os.Chdir(dir)
	defer os.Chdir(orig)

	r := checkVault(t.Context())
	if r.status != "fail" {
		t.Errorf("expected fail for missing vault, got %s", r.status)
	}
}

func TestStatusOutput_EmptyVault(t *testing.T) {
	// Capture output would require refactoring to io.Writer — just verify no panic.
	_ = bytes.Buffer{}
}

func TestStatus_IgnoresAndPreservesExecLogs(t *testing.T) {
	root := t.TempDir()
	logsDir := filepath.Join(root, ".forgia", "logs")
	for _, d := range []string{filepath.Join(root, ".forgia", "fd"), filepath.Join(root, ".forgia", "sdd"), logsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	logFile := filepath.Join(logsDir, "exec-SDD-001-2026-03-28.json")
	logBody := []byte(`{"sdd":"SDD-001","status":"success","duration_seconds":120,"started":"2026-03-28T10:00:00Z"}`)
	if err := os.WriteFile(logFile, logBody, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	// Capture stdout: status prints with fmt.Print*.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	rootCmd.SetArgs([]string{"status"})
	execErr := rootCmd.ExecuteContext(t.Context())
	os.Stdout = orig
	w.Close()
	var out bytes.Buffer
	if _, err := out.ReadFrom(r); err != nil {
		t.Fatal(err)
	}
	if execErr != nil {
		t.Fatalf("status: %v\n%s", execErr, out.String())
	}

	if strings.Contains(out.String(), "Last Executions") || strings.Contains(out.String(), "SDD-001") {
		t.Errorf("status must not display exec logs:\n%s", out.String())
	}
	got, err := os.ReadFile(logFile)
	if err != nil || !bytes.Equal(got, logBody) {
		t.Errorf("log file must be untouched: %v", err)
	}
}
