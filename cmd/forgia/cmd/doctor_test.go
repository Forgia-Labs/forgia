package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCircuitBreakerState_Open(t *testing.T) {
	t.Parallel()

	data := []byte(`{"state":"open","failures":3,"last_failure":"2026-03-28T10:00:00Z"}`)
	state, err := parseCircuitBreakerState(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if state != "open" {
		t.Errorf("expected state 'open', got %q", state)
	}
}

func TestParseCircuitBreakerState_Closed(t *testing.T) {
	t.Parallel()

	data := []byte(`{"state":"closed","failures":0}`)
	state, err := parseCircuitBreakerState(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if state != "closed" {
		t.Errorf("expected state 'closed', got %q", state)
	}
}

func TestParseCircuitBreakerState_HalfOpen(t *testing.T) {
	t.Parallel()

	data := []byte(`{"state":"half-open"}`)
	state, err := parseCircuitBreakerState(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if state != "half-open" {
		t.Errorf("expected state 'half-open', got %q", state)
	}
}

func TestParseCircuitBreakerState_InvalidJSON(t *testing.T) {
	t.Parallel()

	data := []byte(`not json`)
	_, err := parseCircuitBreakerState(data)
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestParseCircuitBreakerState_EmptyState(t *testing.T) {
	t.Parallel()

	data := []byte(`{}`)
	state, err := parseCircuitBreakerState(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if state != "" {
		t.Errorf("expected empty state, got %q", state)
	}
}

func TestCheckClaudeCommandsIn_WithCommands(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cmdDir := filepath.Join(home, ".claude", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create mock command files.
	for _, name := range []string{"fd-new.md", "fd-review.md", "sdd-assign.md"} {
		if err := os.WriteFile(filepath.Join(cmdDir, name), []byte("# test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	r := checkClaudeCommandsIn(home)
	if r.status != "pass" {
		t.Errorf("expected pass, got %s: %s", r.status, r.detail)
	}
	if r.detail != "3 commands" {
		t.Errorf("expected '3 commands', got %q", r.detail)
	}
}

func TestCheckClaudeCommandsIn_NoCommands(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	// Don't create any command files.

	r := checkClaudeCommandsIn(home)
	if r.status != "fail" {
		t.Errorf("expected fail when no commands, got %s", r.status)
	}
}

func TestCheckClaudeCommandsIn_EmptyHome(t *testing.T) {
	t.Parallel()

	r := checkClaudeCommandsIn("")
	if r.status != "fail" {
		t.Errorf("expected fail when HOME empty, got %s", r.status)
	}
}

func TestCheckClaudeCommandsIn_OnlyFDCommands(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cmdDir := filepath.Join(home, ".claude", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(cmdDir, "fd-new.md"), []byte("# test"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := checkClaudeCommandsIn(home)
	if r.status != "pass" {
		t.Errorf("expected pass, got %s", r.status)
	}
	if r.detail != "1 commands" {
		t.Errorf("expected '1 commands', got %q", r.detail)
	}
}

func TestCheckBeadsCircuitBreaker_NoFiles(t *testing.T) {
	t.Parallel()

	// If no circuit breaker files exist, should skip.
	r := checkBeadsCircuitBreaker()
	// Result depends on system state, but it must not panic.
	if r.name != "beads circuit-breaker" {
		t.Errorf("expected name 'beads circuit-breaker', got %q", r.name)
	}
}

func TestDoctorResults_NoRuntimeChecks(t *testing.T) {
	// An empty PATH keeps every optional tool probe inert.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Chdir(t.TempDir())

	// Forgia never needs or reads provider credentials: the result list must
	// not depend on them.
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	for _, r := range doctorResults(t.Context()) {
		if strings.Contains(r.name, "api key") {
			t.Errorf("unexpected credential check %q", r.name)
		}
		for _, banned := range []string{"docker", "openhands", "fswatch", "claude"} {
			if strings.Contains(r.name, banned) && r.name != "claude-commands" {
				t.Errorf("unexpected runtime check %q", r.name)
			}
		}
	}
}

func TestCheckObsoleteKeysIn(t *testing.T) {
	dir := t.TempDir()
	if got := checkObsoleteKeysIn(dir); len(got) != 0 {
		t.Fatalf("no files: got %v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[runner]\ndefault=\"claude\"\n[docker]\nhost=\"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.local.toml"), []byte("[beads]\nauto_close_tasks=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := checkObsoleteKeysIn(dir)
	if len(got) != 2 {
		t.Fatalf("got %v, want 2 results", got)
	}
	if got[0].status == "fail" || !strings.Contains(got[0].detail, "config.toml: docker, runner") || !strings.Contains(got[0].detail, "obsolete, ignored") {
		t.Errorf("unexpected detail %q (%s)", got[0].detail, got[0].status)
	}
	if !strings.Contains(got[1].detail, "config.local.toml: beads.auto_close_tasks") {
		t.Errorf("unexpected detail %q", got[1].detail)
	}
}

func TestCheckKnowledgeLayer_NoTool(t *testing.T) {
	t.Parallel()

	// Should degrade gracefully if codebase-memory-mcp is not installed.
	r := checkKnowledgeLayer(t.Context())
	if r.name != "codebase-memory-mcp" {
		t.Errorf("expected name 'codebase-memory-mcp', got %q", r.name)
	}
}

func writeUserConfig(t *testing.T, content string) {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := os.MkdirAll(filepath.Join(xdg, "forgia"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "forgia", "config.toml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckPlanning(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	harness := filepath.Join(bin, "harness")
	if err := os.WriteFile(harness, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	vault := t.TempDir()

	t.Run("no config", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		got := checkPlanning(vault)
		if len(got) != 1 || got[0].status != "skip" {
			t.Errorf("got %+v", got)
		}
	})
	t.Run("default resolves without launching", func(t *testing.T) {
		writeUserConfig(t, "[planning]\ndefault_profile = \"p\"\n[planning.profiles.p]\nadapter = \"command\"\ncommand = \""+harness+"\"\n")
		got := checkPlanning(vault)
		if len(got) != 1 || got[0].status != "pass" || !strings.Contains(got[0].detail, harness) {
			t.Errorf("got %+v", got)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Error("doctor launched the harness")
		}
	})
	t.Run("unresolvable default fails", func(t *testing.T) {
		writeUserConfig(t, "[planning]\ndefault_profile = \"p\"\n[planning.profiles.p]\nadapter = \"command\"\ncommand = \"/nonexistent/h\"\n")
		got := checkPlanning(vault)
		if len(got) != 1 || got[0].status != "fail" {
			t.Errorf("got %+v", got)
		}
	})
	t.Run("project-level planning reported", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		v := t.TempDir()
		if err := os.WriteFile(filepath.Join(v, "config.local.toml"), []byte("[planning]\ndefault_profile=\"x\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got := checkPlanning(v)
		if len(got) != 2 || got[0].name != "planning config" || !strings.Contains(got[0].detail, "config.local.toml") {
			t.Errorf("got %+v", got)
		}
	})
}
