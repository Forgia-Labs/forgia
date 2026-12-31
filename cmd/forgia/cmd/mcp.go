package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/signal"
	"strings"
	"syscall"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/config"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/skill"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/spf13/cobra"
)

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "MCP server commands",
}

var mcpServeCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start Forgia as an MCP server on stdio",
	Long:  "Starts a JSON-RPC 2.0 MCP server reading from stdin and writing to stdout. Blocks until SIGINT/SIGTERM or stdin EOF.",
	RunE:  runMCPServeReported,
}

func init() {
	rootCmd.AddCommand(mcpCmd)
	mcpCmd.AddCommand(mcpServeCmd)
	addServeFlags(mcpServeCmd)
}

func addServeFlags(cmd *cobra.Command) {
	cmd.Flags().String("project-root", "", "existing project directory to bind (requires --authoring)")
	cmd.Flags().Bool("authoring", false, "serve the root-bound native authoring tools (requires --project-root)")
	cmd.Flags().String("role", "", "restrict the ordinary vault tools to one role: executor, reviewer or coordinator (a convenience, not a security boundary)")
}

// wireProviders is the provider wiring of the ordinary server; tests replace it
// to prove that a --role server never wires a provider.
var wireProviders = mcp.WireProviders

// serveOptions is the validated startup selection.
type serveOptions struct {
	projectRoot string
	authoring   bool
	role        mcp.Role // empty: no role restriction
}

// parseServeOptions enforces the paired-flag contract before any filesystem
// access: both flags together select authoring, neither keeps ordinary
// current-directory mode, and any other combination is a usage error.
func parseServeOptions(cmd *cobra.Command) (serveOptions, error) {
	flags := cmd.Flags()
	root, _ := flags.GetString("project-root")
	authoring, _ := flags.GetBool("authoring")
	rootSet := flags.Changed("project-root")
	var role mcp.Role
	if flags.Changed("role") {
		raw, _ := flags.GetString("role")
		if authoring {
			return serveOptions{}, errors.New("mcp serve: --role applies to the ordinary server and cannot be combined with --authoring")
		}
		r, err := mcp.ParseRole(raw)
		if err != nil {
			return serveOptions{}, fmt.Errorf("mcp serve: %w", err)
		}
		role = r
	}
	switch {
	case rootSet && strings.TrimSpace(root) == "":
		return serveOptions{}, errors.New("mcp serve: --project-root must not be empty")
	case rootSet && !authoring:
		return serveOptions{}, errors.New("mcp serve: --project-root requires --authoring")
	case authoring && !rootSet:
		return serveOptions{}, errors.New("mcp serve: --authoring requires an explicit --project-root")
	}
	return serveOptions{projectRoot: root, authoring: authoring, role: role}, nil
}

// runMCPServeReported runs the server and writes a startup/serve failure and
// its cause exactly once to stderr. The root command silences Cobra's own error
// printing for every command, so this surface reports its own; stdout stays
// reserved for protocol frames.
func runMCPServeReported(cmd *cobra.Command, args []string) error {
	err := runMCPServe(cmd, args)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "forgia: %v\n", err)
		return &ExitError{Code: 1, Err: err, Reported: true}
	}
	return nil
}

func runMCPServe(cmd *cobra.Command, args []string) error {
	opts, err := parseServeOptions(cmd)
	if err != nil {
		return err
	}

	// Context with signal-based cancellation.
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if opts.authoring {
		return serveAuthoring(ctx, opts.projectRoot, cmd.InOrStdin(), cmd.OutOrStdout())
	}
	return serveOrdinaryRole(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), opts.role)
}

// serveAuthoring binds one project root and exposes only the native authoring
// tools. Providers, composite skills, enrichment and every optional process are
// bypassed; an existing vault's policy must load before anything is served.
func serveAuthoring(ctx context.Context, root string, in io.Reader, out io.Writer) error {
	logger := slog.With("command", "mcp-serve", "mode", "authoring")
	store, err := vault.OpenStore(root)
	if err != nil {
		return fmt.Errorf("mcp serve: bind project root: %w", err)
	}
	defer store.Close()
	if _, err := store.State(ctx); err != nil {
		return fmt.Errorf("mcp serve: inspect vault: %w", err)
	}
	registry := mcp.NewProviderRegistry()
	// The authoring context of a managed vault lists the verified steering
	// index (FD-017); the contract environment of authoring mode still has no
	// steering view.
	registry.Register(mcp.NewVaultProvider(store, mcp.ModeAuthoring, nil, mcp.WithGuideIndex(steeringFor(ctx))))
	server := mcp.NewMCPServer(mcp.NewStdioTransport(in, out), registry, nil, Version)
	logger.InfoContext(ctx, "starting MCP server on stdio", "root", store.RootPath())
	return finishServe(ctx, logger, server.Serve(ctx))
}

func serveOrdinary(ctx context.Context, in io.Reader, out io.Writer) error {
	return serveOrdinaryRole(ctx, in, out, "")
}

// serveOrdinaryRole serves the ordinary tools. With a role only the vault
// provider is served, filtered by the role: no provider is wired (so no
// subprocess is spawned and hidden afterwards) and no skill is registered.
func serveOrdinaryRole(ctx context.Context, in io.Reader, out io.Writer, role mcp.Role) error {
	logger := slog.With("command", "mcp-serve", "mode", "ordinary")

	// 1. Open vault and bind the safe store to the current directory.
	v, err := vault.Open(".")
	if err != nil {
		return fmt.Errorf("mcp serve: open vault: %w", err)
	}
	logger.InfoContext(ctx, "vault opened", "dir", v.Dir())
	store, err := vault.OpenStore(".")
	if err != nil {
		return fmt.Errorf("mcp serve: bind project root: %w", err)
	}
	defer store.Close()

	// 2. The actual deny policy must load and parse before any provider starts.
	state, err := store.State(ctx)
	if err != nil {
		return fmt.Errorf("mcp serve: load guardrails policy: %w", err)
	}
	if state != vault.VaultPresent {
		return errors.New("mcp serve: vault not found")
	}
	logger.InfoContext(ctx, "guardrails policy loaded")

	if role != "" {
		registry := mcp.NewProviderRegistry()
		registry.Register(mcp.NewVaultProvider(store, mcp.ModeOrdinary, nil, mcp.WithSteering(defaultSteering())))
		restricted, err := mcp.RestrictRole(registry, role)
		if err != nil {
			return fmt.Errorf("mcp serve: %w", err)
		}
		server := mcp.NewMCPServer(mcp.NewStdioTransport(in, out), restricted, nil, Version)
		logger.InfoContext(ctx, "starting MCP server on stdio", "role", string(role))
		return finishServe(ctx, logger, server.Serve(ctx))
	}

	// 3. Load config.
	cfg, err := config.LoadConfig(ctx, v.Dir())
	if err != nil {
		return fmt.Errorf("mcp serve: load config: %w", err)
	}
	logger.InfoContext(ctx, "config loaded")

	// 4. Wire providers (create + start).
	providers, err := wireProviders(ctx, cfg)
	if err != nil {
		return fmt.Errorf("mcp serve: wire providers: %w", err)
	}
	defer providers.StopAll()
	logger.InfoContext(ctx, "providers wired")

	// 5. Load skill registry with embedded slash commands.
	skills := skill.NewRegistry()
	if err := skills.LoadEmbedded(forgia.SlashCommandFS()); err != nil {
		return fmt.Errorf("mcp serve: load embedded skills: %w", err)
	}
	logger.InfoContext(ctx, "embedded skills loaded")

	// 6. Register composite skills (knowledge graph wrappers).
	if err := skill.RegisterCompositeSkills(skills, providers, v.(skill.VaultReader)); err != nil {
		return fmt.Errorf("mcp serve: register composite skills: %w", err)
	}
	logger.InfoContext(ctx, "composite skills registered")

	// 7. Register the policy-aware vault provider (FD/SDD tools).
	providers.Register(mcp.NewVaultProvider(store, mcp.ModeOrdinary, providers, mcp.WithSteering(defaultSteering())))
	logger.InfoContext(ctx, "vault provider registered")

	// 8. Create MCP server and serve until signal or stdin EOF.
	server := mcp.NewMCPServer(mcp.NewStdioTransport(in, out), providers, skills, Version)
	logger.InfoContext(ctx, "starting MCP server on stdio")
	return finishServe(ctx, logger, server.Serve(ctx))
}

func finishServe(ctx context.Context, logger *slog.Logger, serveErr error) error {
	if serveErr != nil {
		if ctx.Err() != nil {
			logger.InfoContext(ctx, "MCP server stopped (signal)")
			return nil
		}
		return fmt.Errorf("mcp serve: %w", serveErr)
	}
	logger.InfoContext(ctx, "MCP server stopped (stdin EOF)")
	return nil
}
