package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	toml "github.com/pelletier/go-toml/v2"
)

// PlanningConfig is the [planning] table. It is read only from the user-level
// config file (UserConfigPath), never from a project file: no repository
// content may choose an executable, its arguments or the environment policy.
type PlanningConfig struct {
	DefaultProfile string                     `toml:"default_profile"`
	TimeoutSeconds *int                       `toml:"timeout_seconds"`
	Profiles       map[string]PlanningProfile `toml:"profiles"`
}

// PlanningProfile is one [planning.profiles.<name>] table.
type PlanningProfile struct {
	Adapter            string   `toml:"adapter"`
	Command            string   `toml:"command"`
	Args               []string `toml:"args"`
	Model              string   `toml:"model"`
	InheritProviderEnv bool     `toml:"inherit_provider_env"`
}

// userConfigFile wraps the only table Forgia reads from the user config.
type userConfigFile struct {
	Planning *PlanningConfig `toml:"planning"`
}

// UserConfigPath returns $XDG_CONFIG_HOME/forgia/config.toml, or
// ~/.config/forgia/config.toml when XDG_CONFIG_HOME is unset or not absolute.
func UserConfigPath() (string, error) {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "forgia", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot locate the user config: neither XDG_CONFIG_HOME nor HOME is usable")
	}
	return filepath.Join(home, ".config", "forgia", "config.toml"), nil
}

// LoadUserPlanning reads the [planning] table from the user config and returns
// it with the config path. A missing file or a file without [planning] yields
// an empty configuration and no error. Unknown keys inside [planning] are an
// error (no silent fallback).
func LoadUserPlanning() (*PlanningConfig, string, error) {
	path, err := UserConfigPath()
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &PlanningConfig{}, path, nil
		}
		return nil, path, fmt.Errorf("read %s: %w", path, err)
	}
	cfg, err := ParseUserPlanning(data)
	if err != nil {
		return nil, path, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, path, nil
}

var (
	planningKeys = map[string]bool{"default_profile": true, "timeout_seconds": true, "profiles": true}
	profileKeys  = map[string]bool{"adapter": true, "command": true, "args": true, "model": true, "inherit_provider_env": true}
)

// ParseUserPlanning decodes the [planning] table of a user config document.
func ParseUserPlanning(data []byte) (*PlanningConfig, error) {
	var f userConfigFile
	if err := toml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if rp, ok := raw["planning"].(map[string]any); ok {
		for _, k := range sortedKeys(rp) {
			if !planningKeys[k] {
				return nil, fmt.Errorf("unknown key planning.%s", k)
			}
		}
		if profiles, ok := rp["profiles"].(map[string]any); ok {
			for _, name := range sortedKeys(profiles) {
				pm, _ := profiles[name].(map[string]any)
				for _, k := range sortedKeys(pm) {
					if !profileKeys[k] {
						return nil, fmt.Errorf("unknown key planning.profiles.%s.%s", name, k)
					}
				}
			}
		}
	}
	if f.Planning == nil {
		return &PlanningConfig{}, nil
	}
	return f.Planning, nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var planningHeader = regexp.MustCompile(`(?m)^\s*\[\[?\s*planning\s*[.\]]`)

// ProjectPlanningFiles lists the project config files in vaultDir
// (config.toml, config.local.toml) that contain a [planning] table. Such a
// table is never honored; callers warn about it. An unparsable file is checked
// textually so that a hostile table cannot hide behind a syntax error.
func ProjectPlanningFiles(vaultDir string) []string {
	var found []string
	for _, name := range []string{"config.toml", "config.local.toml"} {
		data, err := os.ReadFile(filepath.Join(vaultDir, name))
		if err != nil {
			continue
		}
		var raw map[string]any
		if err := toml.Unmarshal(data, &raw); err == nil {
			if _, ok := raw["planning"]; ok {
				found = append(found, name)
			}
			continue
		}
		if planningHeader.Match(data) {
			found = append(found, name)
		}
	}
	return found
}
