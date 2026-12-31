package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/config"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/planning"
	"github.com/forgia-labs/forgia/internal/skill"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var skillCmd = &cobra.Command{
	Use:   "skill <method> [flags] [-- method-args...]",
	Short: "Run a planning method with the configured planning harness",
	Long: `Runs a planning method (arch-init, arch-update, fd-new, fd-review, fd-sdd) with the
policy-checked project context on the explicitly configured planning harness.

The harness is selected from the user config ($XDG_CONFIG_HOME/forgia/config.toml,
default ~/.config/forgia/config.toml), table [planning]; a [planning] table in a
project file is ignored. Pass --profile NAME or set planning.default_profile.
The harness writes only through the Forgia authoring MCP server; Forgia reports
the changes it finds under .forgia/. Completion never means review approval.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runSkill,
}

var skillShowCmd = &cobra.Command{
	Use:   "show <method> [method-args...]",
	Short: "Print a method's rendered text (no vault access, no harness)",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runSkillShow,
}

var skillsCmd = &cobra.Command{
	Use:   "skills",
	Short: "List all available skills (slash commands + MCP tools)",
	RunE:  runSkills,
}

func init() {
	rootCmd.AddCommand(skillCmd)
	rootCmd.AddCommand(skillsCmd)
	skillCmd.AddCommand(skillShowCmd)
	f := skillCmd.Flags()
	f.String("profile", "", "planning profile name from the user config")
	f.String("model", "", "model override for the selected profile")
	f.Duration("timeout", 0, "harness timeout, 1s..24h (default: planning.timeout_seconds or 15m)")
	f.String("project-root", "", "absolute project root (default: current directory; no parent search)")
	f.Bool("json", false, "print exactly one JSON report object on stdout")
	f.StringArray("guide", nil, "include the resolved steering guide `REF` in the context (repeatable; managed vault only)")
}

func loadRegistry() (*skill.Registry, error) {
	reg := skill.NewRegistry()
	if err := reg.LoadEmbedded(forgia.SlashCommandFS()); err != nil {
		return nil, fmt.Errorf("load embedded skills: %w", err)
	}
	return reg, nil
}

// loadFullRegistry loads embedded skills and, if a vault + config exist,
// also registers composite skills backed by MCP providers.
func loadFullRegistry(ctx context.Context) (*skill.Registry, error) {
	reg, err := loadRegistry()
	if err != nil {
		return nil, err
	}

	v, vErr := vault.Open(".")
	if vErr != nil {
		return reg, nil
	}

	cfg, cfgErr := config.LoadConfig(ctx, v.Dir())
	if cfgErr != nil {
		return reg, nil
	}

	providers := mcp.NewProviderRegistry()
	// Register providers without starting them — we only need tool metadata for listing.
	for name, pcfg := range cfg.MCP.Providers {
		if pcfg.Namespace == "" {
			pcfg.Namespace = name
		}
		providers.Register(mcp.NewMetadataProvider(name, pcfg.Namespace))
	}
	if cfg.Knowledge.Provider != "" {
		if _, exists := cfg.MCP.Providers["code"]; !exists {
			providers.Register(mcp.NewMetadataProvider("code", "code"))
		}
	}

	_ = skill.RegisterCompositeSkills(reg, providers, v.(skill.VaultReader))
	return reg, nil
}

func runSkills(cmd *cobra.Command, args []string) error {
	reg, err := loadFullRegistry(cmd.Context())
	if err != nil {
		return err
	}

	fmt.Println("=== Available Skills ===")
	fmt.Println()

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "NAME\tMODE\tCATEGORY\tDESCRIPTION\n")
	fmt.Fprintf(w, "────\t────\t────────\t───────────\n")

	for _, s := range reg.All() {
		mode := "Slash Command"
		if s.Mode() == skill.ModeMCPTool {
			mode = "MCP Tool"
		} else if s.Mode() == skill.ModeBoth {
			mode = "Both"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Name(), mode, s.Category(), s.Description())
	}
	w.Flush()

	fmt.Printf("\nTotal: %d skills\n", len(reg.All()))
	fmt.Println("Usage: forgia skill <name> [args]")
	return nil
}

// skillOptions are the parsed `forgia skill` flags.
type skillOptions struct {
	profile, model, projectRoot string
	timeout                     time.Duration
	json                        bool
	guides                      []string // --guide REF, in the order given
}

func parseSkillOptions(cmd *cobra.Command) (skillOptions, error) {
	f := cmd.Flags()
	var o skillOptions
	o.profile, _ = f.GetString("profile")
	o.model, _ = f.GetString("model")
	o.timeout, _ = f.GetDuration("timeout")
	o.projectRoot, _ = f.GetString("project-root")
	o.json, _ = f.GetBool("json")
	if f.Changed("guide") {
		// the values as given: GetStringArray drops a single empty value
		if list, ok := f.Lookup("guide").Value.(pflag.SliceValue); ok {
			o.guides = list.GetSlice()
		}
	}
	if f.Changed("timeout") && (o.timeout < planning.MinTimeout || o.timeout > planning.MaxTimeout) {
		return o, fmt.Errorf("--timeout %s out of range 1s..24h", o.timeout)
	}
	if f.Changed("project-root") && !filepath.IsAbs(o.projectRoot) {
		return o, fmt.Errorf("--project-root %q must be an absolute path", o.projectRoot)
	}
	return o, nil
}

// embeddedMethod returns the embedded method text with args substituted.
func embeddedMethod(name string, args []string) (string, error) {
	reg, err := loadRegistry()
	if err != nil {
		return "", err
	}
	s, ok := reg.Get(name)
	if !ok {
		return "", fmt.Errorf("skill %q not found (see `forgia skills`)", name)
	}
	embedded, ok := s.(*skill.EmbeddedSkill)
	if !ok {
		return "", fmt.Errorf("skill %q is not an embedded method", name)
	}
	return embedded.Content(strings.Join(args, " ")), nil
}

// runSkillShow prints the rendered method text. It touches no vault, starts no
// process and writes no file.
func runSkillShow(cmd *cobra.Command, args []string) error {
	text, err := embeddedMethod(args[0], args[1:])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), strings.TrimRight(text, "\n"))
	return err
}

func runSkill(cmd *cobra.Command, args []string) error {
	res := planning.Result{Outcome: planning.OutcomeFailed, Method: args[0], ExitCode: planning.ExitFailed}
	opts, err := parseSkillOptions(cmd)
	if err != nil {
		// Option validation failed: with --json stdout still carries one report.
		if j, _ := cmd.Flags().GetBool("json"); j {
			res.Message = err.Error()
			if jerr := printJSON(cmd.OutOrStdout(), res); jerr != nil {
				return jerr
			}
		}
		return &ExitError{Code: planning.ExitFailed, Err: err}
	}
	err = planAndRun(cmd, opts, args, &res)
	if err == nil {
		return finishSkill(cmd, opts, res)
	}
	// A failure before or around the launch. With --json stdout still carries
	// exactly one report object.
	res.Outcome, res.ExitCode, res.Message = planning.OutcomeFailed, planning.ExitFailed, err.Error()
	if opts.json {
		if jerr := printJSON(cmd.OutOrStdout(), res); jerr != nil {
			return jerr
		}
	}
	// A guide that cannot be named (unmanaged vault, unknown or repeated ref)
	// is a usage error.
	var usage *planning.UsageError
	if errors.As(err, &usage) {
		return &ExitError{Code: exitUsage, Err: err}
	}
	return &ExitError{Code: planning.ExitFailed, Err: err}
}

// planAndRun validates everything, resolves the harness and runs it. It fills
// res; a non-nil error means no run report exists (or the run never launched).
func planAndRun(cmd *cobra.Command, opts skillOptions, args []string, res *planning.Result) error {
	method := args[0]
	if _, err := planning.CheckShellMethod(method); err != nil {
		return err
	}
	text, err := embeddedMethod(method, args[1:])
	if err != nil {
		return err
	}
	root, err := resolveProjectRoot(opts.projectRoot)
	if err != nil {
		return err
	}
	// --guide is checked as far as it can be before a profile is resolved:
	// the form of the refs and the vault kind. Whether a ref is in the
	// resolved index is decided once, when the context is composed.
	if len(opts.guides) > 0 {
		if err := steering.CheckGuideRefs(opts.guides); err != nil {
			return &planning.UsageError{Err: fmt.Errorf("--guide: %w", err)}
		}
		if !managedVault(filepath.Join(root, ".forgia")) {
			return &planning.UsageError{Err: fmt.Errorf("--guide needs a managed vault (one with %s)", steering.ProjectManifestPath)}
		}
	}
	for _, name := range config.ProjectPlanningFiles(filepath.Join(root, ".forgia")) {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: ignoring [planning] in %s: planning is configured only in the user config\n",
			filepath.Join(root, ".forgia", name))
	}

	userCfg, userPath, err := config.LoadUserPlanning()
	if err != nil {
		return fmt.Errorf("load user planning config: %w", err)
	}
	profile, timeout, err := planning.Resolve(userCfg, userPath, planning.Selection{
		Profile: opts.profile, Model: opts.model, Timeout: opts.timeout,
	})
	if err != nil {
		return err
	}
	res.Profile, res.Adapter, res.RequestedModel = profile.Name, profile.Adapter, profile.Model

	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the forgia executable: %w", err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return fmt.Errorf("resolve the forgia executable: %w", err)
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	out, runErr := planning.Run(ctx, planning.Request{
		Method: method, Prompt: text, ProjectRoot: root, Profile: profile, Timeout: timeout,
		ToolNames: authoringToolNames(), ForgiaPath: self, JSON: opts.json, Guides: opts.guides,
		Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(),
	})
	*res = out
	return runErr
}

// finishSkill prints the report of a launched run and maps its exit code.
func finishSkill(cmd *cobra.Command, opts skillOptions, res planning.Result) error {
	var err error
	if opts.json {
		err = printJSON(cmd.OutOrStdout(), res)
	} else {
		err = printReport(cmd.OutOrStdout(), res)
	}
	if err != nil {
		return err
	}
	if res.ExitCode != planning.ExitCompleted {
		return &ExitError{Code: res.ExitCode, Reported: true,
			Err: fmt.Errorf("planning %s: %s", res.Outcome, res.Message)}
	}
	return nil
}

func printJSON(w io.Writer, res planning.Result) error {
	data, err := res.JSON()
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func printReport(w io.Writer, res planning.Result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "\nOutcome:      %s\n", res.Outcome)
	fmt.Fprintf(&b, "Method:       %s\n", res.Method)
	fmt.Fprintf(&b, "Profile:      %s (adapter %s)\n", res.Profile, res.Adapter)
	model := "requested " + res.RequestedModel
	if res.RequestedModel == "" {
		model = "none requested"
	}
	if res.ReportedModel != "" {
		model += ", reported " + res.ReportedModel
	}
	fmt.Fprintf(&b, "Model:        %s\n", model)
	if res.SessionID != "" {
		fmt.Fprintf(&b, "Session:      %s\n", res.SessionID)
	}
	fmt.Fprintf(&b, "Process env:  %s\n", res.ProcessEnv)
	if res.Message != "" {
		fmt.Fprintf(&b, "Message:      %s\n", res.Message)
	}
	if len(res.VaultChanges) == 0 {
		b.WriteString("Vault changes: none detected\n")
	} else {
		b.WriteString("Vault changes:\n")
		for _, c := range res.VaultChanges {
			if c.Revision != "" {
				fmt.Fprintf(&b, "  %-9s %s (revision %s)\n", c.Change, c.Path, c.Revision)
			} else {
				fmt.Fprintf(&b, "  %-9s %s\n", c.Change, c.Path)
			}
		}
	}
	for _, warn := range res.Warnings {
		fmt.Fprintf(&b, "warning: %s\n", warn)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// resolveProjectRoot returns the absolute root: the flag value or the current
// directory. There is no parent search; the root must contain .forgia/.
func resolveProjectRoot(flagValue string) (string, error) {
	root := flagValue
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("determine the current directory: %w", err)
		}
		root = wd
	}
	fi, err := os.Lstat(filepath.Join(root, ".forgia"))
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("no Forgia vault at %s (.forgia/ not found): run `forgia init` there or pass --project-root", root)
	}
	return root, nil
}

// authoringToolNames returns the wire names of the authoring tool catalog,
// e.g. forgia_vault_fd_get, generated from the authoring registry.
func authoringToolNames() []string {
	tools := mcp.NewVaultProvider(nil, mcp.ModeAuthoring, nil).Tools()
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, mcp.ToolName(t.Namespace, t.Name))
	}
	return names
}
