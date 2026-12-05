package planning

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/config"
)

// Adapters.
const (
	AdapterClaude  = "claude"
	AdapterCommand = "command"
)

// Timeout bounds.
const (
	DefaultTimeout = 900 * time.Second
	MinTimeout     = time.Second
	MaxTimeout     = 86400 * time.Second
)

// Profile is a resolved, validated planning profile. Command is an absolute
// path to an existing executable regular file.
type Profile struct {
	Name, Adapter, Command, Model string
	Args                          []string
	InheritProviderEnv            bool
}

// Selection carries the CLI overrides. Empty/zero means "not given".
type Selection struct {
	Profile string
	Model   string
	Timeout time.Duration
}

var (
	profileNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	modelRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)
	placeholderRe = regexp.MustCompile(`\{[^{}]*\}`)
)

var knownPlaceholders = map[string]bool{"{model}": true, "{mcp_config}": true, "{project_root}": true}

// ErrNoProfile is returned when neither --profile nor default_profile selects
// a profile. Forgia never probes PATH for a default.
var ErrNoProfile = errors.New("no planning profile selected")

// Resolve selects and validates a profile from the user's [planning] table and
// the CLI overrides. userConfigPath is only used in messages. Nothing is
// executed. The returned timeout is the effective one.
func Resolve(cfg *config.PlanningConfig, userConfigPath string, sel Selection) (Profile, time.Duration, error) {
	if cfg == nil {
		cfg = &config.PlanningConfig{}
	}
	timeout, err := resolveTimeout(cfg, sel)
	if err != nil {
		return Profile{}, 0, err
	}
	name := sel.Profile
	if name == "" {
		name = cfg.DefaultProfile
	}
	if name == "" {
		return Profile{}, 0, fmt.Errorf("%w: pass --profile NAME or set planning.default_profile in the user config %s", ErrNoProfile, userConfigPath)
	}
	if !profileNameRe.MatchString(name) {
		return Profile{}, 0, fmt.Errorf("invalid profile name %q: want %s", name, profileNameRe)
	}
	raw, ok := cfg.Profiles[name]
	if !ok {
		return Profile{}, 0, fmt.Errorf("planning profile %q is not defined in the user config %s", name, userConfigPath)
	}
	p := Profile{
		Name: name, Adapter: raw.Adapter, Command: raw.Command, Model: raw.Model,
		Args: append([]string(nil), raw.Args...), InheritProviderEnv: raw.InheritProviderEnv,
	}
	if sel.Model != "" {
		p.Model = sel.Model
	}
	if err := p.resolveAndValidate(); err != nil {
		return Profile{}, 0, fmt.Errorf("planning profile %q: %w", name, err)
	}
	return p, timeout, nil
}

func resolveTimeout(cfg *config.PlanningConfig, sel Selection) (time.Duration, error) {
	t := DefaultTimeout
	if cfg.TimeoutSeconds != nil {
		s := *cfg.TimeoutSeconds
		if s < 1 || s > 86400 {
			return 0, fmt.Errorf("planning.timeout_seconds %d out of range 1..86400", s)
		}
		t = time.Duration(s) * time.Second
	}
	if sel.Timeout != 0 {
		t = sel.Timeout
		if t < MinTimeout || t > MaxTimeout {
			return 0, fmt.Errorf("--timeout %s out of range 1s..24h", t)
		}
	}
	return t, nil
}

// resolveAndValidate validates every field and replaces Command with its
// absolute resolved path.
func (p *Profile) resolveAndValidate() error {
	switch p.Adapter {
	case AdapterClaude, AdapterCommand:
	default:
		return fmt.Errorf("unsupported adapter %q (supported: claude, command)", p.Adapter)
	}
	if p.Model != "" && !modelRe.MatchString(p.Model) {
		return fmt.Errorf("invalid model %q: want %s", p.Model, modelRe)
	}
	if p.Adapter == AdapterClaude {
		if p.Model == "" {
			return errors.New("adapter claude requires a model")
		}
		if len(p.Args) > 0 {
			return errors.New("args are only allowed for adapter command")
		}
	}
	cmd, err := resolveCommand(p.Command)
	if err != nil {
		return err
	}
	p.Command = cmd
	if p.Adapter == AdapterClaude {
		base := filepath.Base(cmd)
		if runtime.GOOS == "windows" {
			base = strings.TrimSuffix(strings.ToLower(base), ".exe")
		}
		if base != "claude" {
			return fmt.Errorf("adapter claude requires an executable named claude, got %q", filepath.Base(cmd))
		}
	}
	for _, a := range p.Args {
		for _, tok := range placeholderRe.FindAllString(a, -1) {
			if !knownPlaceholders[tok] {
				return fmt.Errorf("unknown placeholder %s in args (known: {model}, {mcp_config}, {project_root})", tok)
			}
			if tok == "{model}" && p.Model == "" {
				return errors.New("args use {model} but no model is configured")
			}
		}
	}
	return nil
}

// resolveCommand returns the absolute path to execute. An absolute path must
// name an existing regular executable file; a bare name (no path separator) is
// resolved on PATH exactly once. A relative path containing a separator is an
// error.
func resolveCommand(command string) (string, error) {
	if command == "" {
		return "", errors.New("command is required")
	}
	if strings.ContainsRune(command, 0) {
		return "", errors.New("command contains a NUL byte")
	}
	var path string
	switch {
	case filepath.IsAbs(command):
		path = filepath.Clean(command)
	case strings.ContainsAny(command, `/\`):
		return "", fmt.Errorf("command %q must be an absolute path or a bare executable name", command)
	default:
		found, err := exec.LookPath(command)
		if err != nil {
			return "", fmt.Errorf("command %q not found on PATH: %w", command, err)
		}
		abs, err := filepath.Abs(found)
		if err != nil {
			return "", fmt.Errorf("resolve command %q: %w", command, err)
		}
		path = abs
	}
	if err := checkExecutable(path); err != nil {
		return "", err
	}
	return path, nil
}

func checkExecutable(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("command %s: %w", path, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("command %s is not a regular file", path)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("command %s is not executable", path)
	}
	return nil
}

// SubstituteArgs replaces the known placeholders in each argument. Each element
// stays exactly one argv entry.
func SubstituteArgs(args []string, model, mcpConfig, projectRoot string) []string {
	r := strings.NewReplacer("{model}", model, "{mcp_config}", mcpConfig, "{project_root}", projectRoot)
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = r.Replace(a)
	}
	return out
}
