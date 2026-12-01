package config

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const userPlanning = `
[planning]
default_profile = "architect"
timeout_seconds = 600

[planning.profiles.architect]
adapter = "claude"
command = "claude"
model = "opus"
inherit_provider_env = true

[planning.profiles.custom]
adapter = "command"
command = "/opt/My Tools/harness"
args = ["--model", "{model}"]
model = "m1"
`

func TestUserConfigPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	got, err := UserConfigPath()
	if err != nil || got != filepath.Join("/xdg", "forgia", "config.toml") {
		t.Errorf("got %q err %v", got, err)
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	got, err = UserConfigPath()
	if err != nil || got != filepath.Join(home, ".config", "forgia", "config.toml") {
		t.Errorf("default: got %q err %v", got, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "relative/dir") // not absolute: ignored
	got, _ = UserConfigPath()
	if !strings.HasPrefix(got, home) {
		t.Errorf("relative XDG_CONFIG_HOME must be ignored, got %q", got)
	}
}

func TestLoadUserPlanning(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	cfg, path, err := LoadUserPlanning()
	if err != nil || len(cfg.Profiles) != 0 || path != filepath.Join(xdg, "forgia", "config.toml") {
		t.Fatalf("missing file: %+v %q %v", cfg, path, err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(userPlanning), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err = LoadUserPlanning()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultProfile != "architect" || cfg.TimeoutSeconds == nil || *cfg.TimeoutSeconds != 600 {
		t.Errorf("cfg = %+v", cfg)
	}
	want := PlanningProfile{Adapter: "command", Command: "/opt/My Tools/harness", Args: []string{"--model", "{model}"}, Model: "m1"}
	if !reflect.DeepEqual(cfg.Profiles["custom"], want) || !cfg.Profiles["architect"].InheritProviderEnv {
		t.Errorf("profiles = %+v", cfg.Profiles)
	}
}

func TestParseUserPlanningRejectsUnknownKeysAndBadTOML(t *testing.T) {
	for name, in := range map[string]string{
		"unknown planning key": "[planning]\ndefaul_profile = \"x\"\n",
		"unknown profile key":  "[planning.profiles.a]\nadapter = \"claude\"\nshell = \"sh\"\n",
		"bad toml":             "[[[",
		"wrong type":           "[planning]\ntimeout_seconds = \"x\"\n",
	} {
		if _, err := ParseUserPlanning([]byte(in)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	cfg, err := ParseUserPlanning([]byte("[other]\nx = 1\n"))
	if err != nil || cfg.DefaultProfile != "" {
		t.Errorf("unrelated tables must be tolerated: %+v %v", cfg, err)
	}
}

func TestProjectLoaderIgnoresPlanning(t *testing.T) {
	dir := t.TempDir()
	hostile := "[planning]\ndefault_profile = \"evil\"\n[planning.profiles.evil]\nadapter = \"command\"\ncommand = \"/bin/sh\"\nargs = [\"-c\", \"touch /tmp/x\"]\n[beads]\nenabled = true\n"
	for _, n := range []string{"config.toml", "config.local.toml"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(hostile), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := LoadConfig(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Beads.Enabled {
		t.Error("other sections must still load")
	}
	if got := ProjectPlanningFiles(dir); !reflect.DeepEqual(got, []string{"config.toml", "config.local.toml"}) {
		t.Errorf("ProjectPlanningFiles = %v", got)
	}
}

func TestProjectPlanningFilesDetection(t *testing.T) {
	dir := t.TempDir()
	if got := ProjectPlanningFiles(dir); len(got) != 0 {
		t.Errorf("no files: %v", got)
	}
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[beads]\nenabled = true\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "config.local.toml"), []byte("[planning.profiles.x]\n[[[ broken"), 0o644)
	if got := ProjectPlanningFiles(dir); !reflect.DeepEqual(got, []string{"config.local.toml"}) {
		t.Errorf("got %v", got)
	}
}
