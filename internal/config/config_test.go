package config

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadConfig_Defaults(t *testing.T) {
	cfg, err := LoadConfig(context.Background(), "/nonexistent")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !reflect.DeepEqual(cfg, &Config{}) {
		t.Errorf("defaults must be the zero config (no runtime fields), got %+v", cfg)
	}
}

func TestLoadConfig_TeamConfig(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.toml", `
[board]
provider = "github"

[board.github]
owner = "Deepzima"
project_number = 5

[beads]
enabled = true

[knowledge]
provider = "codebase-memory-mcp"
`)

	cfg, err := LoadConfig(context.Background(), dir)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Board.Provider != "github" {
		t.Errorf("Board.Provider = %q, want 'github'", cfg.Board.Provider)
	}
	if cfg.Board.GitHub.Owner != "Deepzima" {
		t.Errorf("Board.GitHub.Owner = %q, want 'Deepzima'", cfg.Board.GitHub.Owner)
	}
	if cfg.Board.GitHub.ProjectNumber != 5 {
		t.Errorf("Board.GitHub.ProjectNumber = %d, want 5", cfg.Board.GitHub.ProjectNumber)
	}
	if !cfg.Beads.Enabled {
		t.Error("Beads.Enabled should be true")
	}
	if cfg.Knowledge.Provider != "codebase-memory-mcp" {
		t.Errorf("Knowledge.Provider = %q", cfg.Knowledge.Provider)
	}
}

func TestLoadConfig_LocalOverride(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.toml", "[board]\nprovider = \"github\"\n[beads]\nenabled = true\n")
	writeFile(t, dir, "config.local.toml", "[board]\nprovider = \"local\"\n")

	cfg, err := LoadConfig(context.Background(), dir)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Board.Provider != "local" {
		t.Errorf("Board.Provider = %q, want 'local' (local override)", cfg.Board.Provider)
	}
	if !cfg.Beads.Enabled {
		t.Error("team value Beads.Enabled should be preserved")
	}
}

func TestLoadConfig_OldRuntimeTablesStillLoad(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.toml", `
[runner]
default = "openhands"
[runner.claude]
max_turns = 500
[docker]
host = "unix:///var/run/docker.sock"
[watcher]
enabled = true
[beads]
enabled = true
auto_create_tasks = true
[board]
provider = "github"
`)
	cfg, err := LoadConfig(context.Background(), dir)
	if err != nil {
		t.Fatalf("old config must still load: %v", err)
	}
	if cfg.Board.Provider != "github" || !cfg.Beads.Enabled {
		t.Errorf("retained fields not loaded: %+v", cfg)
	}
}

func TestLoadConfig_InvalidTOML(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.toml", "not valid [[[toml")
	if _, err := LoadConfig(context.Background(), dir); err == nil {
		t.Fatal("expected error for invalid TOML")
	}
}

func TestObsoleteKeys(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string
		wantErr bool
	}{
		{"clean", "[board]\nprovider = \"local\"\n[beads]\nenabled = true\n", nil, false},
		{"all", "[runner]\ndefault=\"claude\"\n[runner.claude]\nmax_turns=1\n[docker]\nhost=\"x\"\n[watcher]\nenabled=true\n[beads]\nenabled=true\nauto_close_tasks=true\nauto_create_tasks=true\ndependency_aware_batch=true\n",
			[]string{"beads.auto_close_tasks", "beads.auto_create_tasks", "beads.dependency_aware_batch", "docker", "runner", "watcher"}, false},
		{"beads only", "[beads]\nauto_create_tasks = true\n", []string{"beads.auto_create_tasks"}, false},
		{"invalid", "[[[", nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := writeFile(t, t.TempDir(), "config.toml", tc.content)
			got, err := ObsoleteKeys(p)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestObsoleteKeys_MissingFile(t *testing.T) {
	got, err := ObsoleteKeys(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil || got != nil {
		t.Errorf("missing file: got %v, %v; want nil, nil", got, err)
	}
}
