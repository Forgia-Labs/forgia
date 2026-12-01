// Package config handles Forgia configuration loading and management.
// Loads config.toml (team) + config.local.toml (personal override).
package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	toml "github.com/pelletier/go-toml/v2"
)

// Config is the root configuration structure.
type Config struct {
	Board     BoardConfig     `toml:"board"`
	MCP       MCPConfig       `toml:"mcp"`
	Beads     BeadsConfig     `toml:"beads"`
	Knowledge KnowledgeConfig `toml:"knowledge"`
}

// BoardConfig selects the project board backend.
type BoardConfig struct {
	Provider string            `toml:"provider"` // github, gitlab, local
	GitHub   GitHubBoardConfig `toml:"github"`
	GitLab   GitLabBoardConfig `toml:"gitlab"`
}

// GitHubBoardConfig for GitHub Projects.
type GitHubBoardConfig struct {
	ProjectNumber int    `toml:"project_number"`
	Owner         string `toml:"owner"`
}

// GitLabBoardConfig for GitLab Boards.
type GitLabBoardConfig struct {
	ProjectID int `toml:"project_id"`
	BoardID   int `toml:"board_id"`
}

// MCPConfig configures MCP provider chaining.
type MCPConfig struct {
	Providers map[string]MCPProviderConfig `toml:"providers"`
}

// MCPProviderConfig defines an MCP subprocess provider.
type MCPProviderConfig struct {
	Command        string   `toml:"command"`
	Args           []string `toml:"args"`
	Lazy           bool     `toml:"lazy"`
	RestartOnCrash bool     `toml:"restart_on_crash"`
	HealthCheck    string   `toml:"health_check"`
	ExposeTools    []string `toml:"expose_tools"`
	Namespace      string   `toml:"namespace"`
}

// BeadsConfig for local cache integration.
type BeadsConfig struct {
	Enabled bool `toml:"enabled"`
}

// KnowledgeConfig for Tier 3 knowledge layer.
type KnowledgeConfig struct {
	Provider  string `toml:"provider"` // codebase-memory-mcp
	AutoIndex bool   `toml:"auto_index"`
	AutoSync  bool   `toml:"auto_sync"`
}

// LoadConfig reads config.toml + config.local.toml with merge.
// Priority: CLI flags > env vars > config.local.toml > config.toml > defaults.
func LoadConfig(_ context.Context, vaultDir string) (*Config, error) {
	cfg := DefaultConfig()

	// Load team config.
	teamPath := filepath.Join(vaultDir, "config.toml")
	if err := loadTOMLInto(teamPath, cfg); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("load %s: %w", teamPath, err)
	}

	// Load personal override (not committed to git).
	localPath := filepath.Join(vaultDir, "config.local.toml")
	if err := loadTOMLInto(localPath, cfg); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("load %s: %w", localPath, err)
	}

	return cfg, nil
}

// loadTOMLInto reads a TOML file and decodes it into dst.
// Returns os.ErrNotExist if the file doesn't exist (caller decides if that's ok).
func loadTOMLInto(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return toml.Unmarshal(data, dst)
}

// DefaultConfig returns sensible defaults. There are no runtime defaults:
// Forgia no longer runs agents.
func DefaultConfig() *Config {
	return &Config{}
}

// ObsoleteKeys lists the obsolete runtime keys/tables present in the config
// file at path, sorted: "docker", "runner", "watcher", "beads.<key>". A missing
// file yields no keys and no error. The keys are ignored by LoadConfig.
func ObsoleteKeys(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	// Top-level tables and [beads] keys of the removed SDD execution runtime.
	obsoleteTables := []string{"runner", "watcher", "docker"}
	obsoleteBeadsKeys := []string{"auto_close_tasks", "auto_create_tasks", "dependency_aware_batch"}
	var found []string
	for _, t := range obsoleteTables {
		if _, ok := raw[t]; ok {
			found = append(found, t)
		}
	}
	if beads, ok := raw["beads"].(map[string]any); ok {
		for _, k := range obsoleteBeadsKeys {
			if _, ok := beads[k]; ok {
				found = append(found, "beads."+k)
			}
		}
	}
	sort.Strings(found)
	return found, nil
}
