package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/config"
	"github.com/forgia-labs/forgia/internal/guardrails"
	"github.com/forgia-labs/forgia/internal/planning"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/spf13/cobra"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check system health",
	Long:  "Verifies vault, tools, and configuration are set up correctly.",
	RunE:  runDoctor,
}

func init() {
	rootCmd.AddCommand(doctorCmd)
}

type checkResult struct {
	name   string
	status string // "pass", "fail", "skip"
	detail string
}

func runDoctor(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	logger := slog.With("command", "doctor")

	fmt.Println("=== Forgia Doctor ===")
	fmt.Println()

	results := doctorResults(ctx)

	// Print results.
	var failures int
	for _, r := range results {
		icon := "✓"
		if r.status == "fail" {
			icon = "✗"
			failures++
		} else if r.status == "skip" {
			icon = "○"
		}
		if r.detail != "" {
			fmt.Printf("  %s %s — %s\n", icon, r.name, r.detail)
		} else {
			fmt.Printf("  %s %s\n", icon, r.name)
		}
	}

	fmt.Println()
	if failures > 0 {
		fmt.Printf("%d issue(s) found.\n", failures)
		logger.WarnContext(ctx, "doctor found issues", "failures", failures)
	} else {
		fmt.Println("All checks passed.")
	}

	// Doctor always exits 0 — it reports, doesn't fail.
	return nil
}

// doctorResults runs every doctor check, in display order.
func doctorResults(ctx context.Context) []checkResult {
	var results []checkResult

	// 1. Vault exists and is valid.
	results = append(results, checkVault(ctx))

	// 2. Config parseable.
	results = append(results, checkConfig(ctx))

	// 3. Obsolete runtime keys (informational).
	results = append(results, checkObsoleteKeys()...)

	// 3b. Planning harness profile (resolution only, never launched).
	results = append(results, checkPlanning(".forgia")...)

	// 4. Guardrails parseable.
	results = append(results, checkGuardrails(ctx))

	// 5. Required tools. Forgia no longer launches agents, so only git is required.
	results = append(results, checkTool("git", true))

	// 6. Optional tools.
	results = append(results, checkTool("bd", false))
	results = append(results, checkTool("yq", false))

	// 7. Claude Code slash commands.
	results = append(results, checkClaudeCommands())

	// 8. Beads circuit breaker.
	results = append(results, checkBeadsCircuitBreaker())

	// 9. Knowledge layer health. Forgia never needs or reads provider credentials.
	results = append(results, checkKnowledgeLayer(ctx))

	return results
}

// checkObsoleteKeys reports obsolete runtime keys found in the project config
// files. They are ignored, never an error.
func checkObsoleteKeys() []checkResult {
	return checkObsoleteKeysIn(".forgia")
}

func checkObsoleteKeysIn(vaultDir string) []checkResult {
	var results []checkResult
	for _, name := range []string{"config.toml", "config.local.toml"} {
		keys, err := config.ObsoleteKeys(filepath.Join(vaultDir, name))
		if err != nil || len(keys) == 0 {
			continue // an unparsable file is reported by the config check
		}
		results = append(results, checkResult{
			name:   "obsolete keys",
			status: "skip",
			detail: fmt.Sprintf(".forgia/%s: %s — obsolete, ignored", name, strings.Join(keys, ", ")),
		})
	}
	return results
}

// checkPlanning reports project-level [planning] tables (ignored by design)
// and resolves the default planning profile of the user config to its
// executable. It validates and resolves only; it never launches anything.
func checkPlanning(vaultDir string) []checkResult {
	var results []checkResult
	for _, name := range config.ProjectPlanningFiles(vaultDir) {
		results = append(results, checkResult{
			name:   "planning config",
			status: "skip",
			detail: fmt.Sprintf(".forgia/%s: [planning] is ignored — configure planning only in the user config", name),
		})
	}
	cfg, path, err := config.LoadUserPlanning()
	if err != nil {
		return append(results, checkResult{"planning profile", "fail", err.Error()})
	}
	if cfg.DefaultProfile == "" {
		return append(results, checkResult{"planning profile", "skip",
			fmt.Sprintf("no default_profile in %s (pass --profile to forgia skill)", path)})
	}
	p, _, err := planning.Resolve(cfg, path, planning.Selection{})
	if err != nil {
		return append(results, checkResult{"planning profile", "fail", err.Error()})
	}
	return append(results, checkResult{"planning profile", "pass",
		fmt.Sprintf("%s: %s (adapter %s)", p.Name, p.Command, p.Adapter)})
}

func checkVault(ctx context.Context) checkResult {
	_, err := vault.Open(".")
	if err != nil {
		return checkResult{"vault", "fail", "not found — run 'forgia init'"}
	}
	return checkResult{"vault", "pass", ".forgia/ found and valid"}
}

func checkConfig(ctx context.Context) checkResult {
	_, err := config.LoadConfig(ctx, ".forgia")
	if err != nil {
		return checkResult{"config", "fail", fmt.Sprintf("config.toml: %v", err)}
	}
	return checkResult{"config", "pass", "config.toml parsed"}
}

func checkGuardrails(ctx context.Context) checkResult {
	v, err := vault.Open(".")
	if err != nil {
		return checkResult{"guardrails", "skip", "vault not available"}
	}
	data, err := v.GuardrailsRaw(ctx)
	if err != nil {
		return checkResult{"guardrails", "fail", fmt.Sprintf("deny.toml: %v", err)}
	}
	_, err = guardrails.Parse(data)
	if err != nil {
		return checkResult{"guardrails", "fail", fmt.Sprintf("deny.toml parse: %v", err)}
	}
	return checkResult{"guardrails", "pass", "deny.toml parsed"}
}

func checkTool(name string, required bool) checkResult {
	_, err := exec.LookPath(name)
	if err != nil {
		if required {
			return checkResult{name, "fail", "not found in PATH"}
		}
		return checkResult{name, "skip", "not found (optional)"}
	}
	return checkResult{name, "pass", ""}
}

// checkClaudeCommands verifies Claude Code slash commands are installed.
func checkClaudeCommands() checkResult {
	return checkClaudeCommandsIn(os.Getenv("HOME"))
}

// checkClaudeCommandsIn checks for Claude commands in the given home directory.
func checkClaudeCommandsIn(home string) checkResult {
	if home == "" {
		return checkResult{"claude-commands", "fail", "HOME not set"}
	}

	cmdDir := filepath.Join(home, ".claude", "commands")
	var count int

	for _, pattern := range []string{"fd-*.md", "sdd-*.md"} {
		matches, err := filepath.Glob(filepath.Join(cmdDir, pattern))
		if err != nil {
			continue
		}
		count += len(matches)
	}

	if count == 0 {
		return checkResult{"claude-commands", "fail", "not installed (run: mise run claude:install)"}
	}
	return checkResult{"claude-commands", "pass", fmt.Sprintf("%d commands", count)}
}

// circuitBreakerState represents the state field in a Beads circuit breaker JSON file.
type circuitBreakerState struct {
	State string `json:"state"`
}

// parseCircuitBreakerState parses a circuit breaker JSON and returns the state.
func parseCircuitBreakerState(data []byte) (string, error) {
	var cb circuitBreakerState
	if err := json.Unmarshal(data, &cb); err != nil {
		return "", fmt.Errorf("parse circuit breaker: %w", err)
	}
	return cb.State, nil
}

// checkBeadsCircuitBreaker checks for tripped Beads circuit breakers.
func checkBeadsCircuitBreaker() checkResult {
	// Check both /tmp and /private/tmp (macOS).
	patterns := []string{
		"/tmp/beads-dolt-circuit-*.json",
		"/private/tmp/beads-dolt-circuit-*.json",
	}

	var found bool
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, m := range matches {
			found = true
			data, err := os.ReadFile(m)
			if err != nil {
				continue
			}
			state, err := parseCircuitBreakerState(data)
			if err != nil {
				continue
			}
			if state == "open" {
				return checkResult{"beads circuit-breaker", "fail", "OPEN (run: mise run bd:reset)"}
			}
		}
	}

	if !found {
		return checkResult{"beads circuit-breaker", "skip", "no circuit breaker files"}
	}
	return checkResult{"beads circuit-breaker", "pass", "closed"}
}

// checkKnowledgeLayer verifies codebase-memory-mcp is installed and reports stats.
func checkKnowledgeLayer(ctx context.Context) checkResult {
	if _, err := exec.LookPath("codebase-memory-mcp"); err != nil {
		return checkResult{"codebase-memory-mcp", "skip", "not installed (optional)"}
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, "codebase-memory-mcp", "cli", "list_projects")
	output, err := cmd.Output()
	if err != nil {
		return checkResult{"codebase-memory-mcp", "skip", "installed but query failed"}
	}

	var projects []KnowledgeProject
	if err := json.Unmarshal(output, &projects); err != nil {
		return checkResult{"codebase-memory-mcp", "skip", "installed but invalid response"}
	}

	if len(projects) == 0 {
		return checkResult{"codebase-memory-mcp", "skip", "installed but no index (run forgia init)"}
	}

	p := projects[0]
	if p.NodeCount == 0 && p.EdgeCount == 0 {
		return checkResult{"codebase-memory-mcp", "skip", "installed but no index (run forgia init)"}
	}

	msg := fmt.Sprintf("%d symbols  %d edges", p.NodeCount, p.EdgeCount)
	if p.LastIndexed != "" {
		t, err := time.Parse(time.RFC3339, p.LastIndexed)
		if err == nil {
			msg += fmt.Sprintf("  synced %s", formatRelativeTime(time.Since(t)))
		}
	}
	return checkResult{"codebase-memory-mcp", "pass", msg}
}
