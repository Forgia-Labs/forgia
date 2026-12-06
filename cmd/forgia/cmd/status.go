package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/beads"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show FD and SDD dashboard",
	Long:  "Displays all Feature Designs and their SDDs with current status.",
	RunE:  runStatus,
}

func init() {
	rootCmd.AddCommand(statusCmd)
}

func runStatus(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()

	v, err := vault.Open(".")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}

	paired, err := pairedStatusRows(ctx)
	if err != nil {
		return fmt.Errorf("list paired FDs: %w", err)
	}
	if err := printDashboardWith(ctx, v, paired); err != nil {
		return err
	}
	return printArchivedLine(ctx)
}

// printArchivedLine prints the archived counts after the dashboard, only when
// the catalog holds items. A project without .forgia/archive prints nothing and
// never opens the store; a catalog that cannot be counted is reported on one
// line and never fails the command.
func printArchivedLine(ctx context.Context) error {
	if fi, err := os.Stat(filepath.Join(".forgia", "archive")); err != nil || !fi.IsDir() {
		return nil
	}
	store, err := vault.OpenStore(".")
	if err != nil {
		return nil
	}
	defer store.Close()
	var c archive.CatalogCounts
	asc, err := archiveSchemas()
	if err == nil {
		c, err = archive.Counts(ctx, store, archive.Kit{Schemas: asc})
	}
	if err != nil {
		rule, ok := archive.RuleOf(err)
		if !ok {
			rule = "archive_unavailable"
		}
		fmt.Printf("Archived: unavailable (%s); run 'forgia archive verify'\n", rule)
		return nil
	}
	if c.FDs+c.SDDs+c.LegacyFDs > 0 {
		fmt.Printf("Archived: %d FDs, %d SDDs, %d legacy FDs (%d item revisions)\n", c.FDs, c.SDDs, c.LegacyFDs, c.Revisions)
	}
	return nil
}

func printDashboard(ctx context.Context, v vault.Vault) error {
	return printDashboardWith(ctx, v, nil)
}

// pairedFD is one paired feature with its SDDs for the dashboard.
type pairedFD struct {
	item contract.Item
	sdds []contract.Item
}

// pairedStatusRows lists the paired FDs and their SDDs; a project without
// paired folders costs one directory read and yields nothing.
func pairedStatusRows(ctx context.Context) ([]pairedFD, error) {
	// A legacy-only project (even a partial one without a deny policy) never
	// reaches the store: look for a paired folder name first.
	entries, err := os.ReadDir(filepath.Join(".forgia", "fd"))
	if err != nil {
		return nil, nil
	}
	found := false
	for _, e := range entries {
		found = found || (e.IsDir() && vault.ValidateID(vault.DocFD, e.Name()) == nil)
	}
	if !found {
		return nil, nil
	}
	s, err := openSurface(ctx, ".")
	if err != nil {
		return nil, err
	}
	defer s.close()
	ids, err := vault.PairedFDIDs(ctx, s.store)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	items, err := contract.ListFDs(ctx, s.store, s.env)
	if err != nil {
		return nil, err
	}
	out := make([]pairedFD, 0, len(items))
	for _, it := range items {
		sdds, err := contract.ListSDDs(ctx, s.store, s.env, it.Ref.FD)
		if err != nil {
			return nil, err
		}
		out = append(out, pairedFD{item: it, sdds: sdds})
	}
	return out, nil
}

// pairedStatusText is the status column of a paired row: the effective status,
// then the flags in brackets.
func pairedStatusText(it contract.Item) string {
	out := it.Status.Value
	for _, f := range it.Status.Flags {
		out += " [" + f + "]"
	}
	return out
}

func printDashboardWith(ctx context.Context, v vault.Vault, paired []pairedFD) error {
	fds, err := v.ListFDs(ctx)
	if err != nil {
		return fmt.Errorf("list FDs: %w", err)
	}

	if len(fds) == 0 && len(paired) == 0 {
		fmt.Println("No Feature Designs found.")
		fmt.Println("Create one with: forgia skill fd-new --profile NAME (configure a planning profile in the user config first)")
		return nil
	}

	fmt.Println("=== Forgia Dashboard ===")
	fmt.Println()

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "ID\tTITLE\tSTATUS\tPRIORITY\tAUTHOR\n")
	fmt.Fprintf(w, "──\t─────\t──────\t────────\t──────\n")

	// Group competing FDs together.
	// Uses upstream_issue when available, otherwise builds a stable key
	// from the sorted set of competing FD IDs.
	groups := make(map[string][]*vault.FD)
	grouped := make(map[string]bool)
	var ungrouped []*vault.FD

	for _, fd := range fds {
		isCompetitive := len(fd.CompetesWith) > 0 || (fd.UpstreamIssue != "" && countByUpstream(fds, fd.UpstreamIssue) > 1)
		if isCompetitive {
			key := fd.UpstreamIssue
			if key == "" {
				// Build stable key from sorted competing IDs.
				ids := append(append([]string{}, fd.CompetesWith...), fd.ID)
				sort.Strings(ids)
				key = "competing:" + strings.Join(ids, ",")
			}
			groups[key] = append(groups[key], fd)
			grouped[fd.ID] = true
		}
	}

	for _, fd := range fds {
		if !grouped[fd.ID] {
			ungrouped = append(ungrouped, fd)
		}
	}

	// Print ungrouped FDs first.
	for _, fd := range ungrouped {
		printFDRow(ctx, w, v, fd, "")
	}

	// Print competitive groups (sorted keys for deterministic output).
	sortedKeys := make([]string, 0, len(groups))
	for k := range groups {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, key := range sortedKeys {
		group := groups[key]
		if len(group) > 1 {
			label := key
			if strings.HasPrefix(label, "competing:") {
				label = "linked FDs"
			}
			fmt.Fprintf(w, "\t── competing for %s ──\t\t\t\n", label)
		}
		for _, fd := range group {
			prefix := ""
			if fd.Status == vault.FDRejected {
				prefix = "[rejected] "
			}
			printFDRow(ctx, w, v, fd, prefix)
		}
	}

	// Paired features follow the legacy rows.
	for _, p := range paired {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", p.item.Ref.FD, p.item.Title, pairedStatusText(p.item), "", p.item.Author)
		for _, sdd := range p.sdds {
			fmt.Fprintf(w, "  └ %s\t%s\t%s\t\t\n", sdd.Ref.SDD, sdd.Title, pairedStatusText(sdd))
		}
	}

	w.Flush()

	// New enrichment sections — each degrades gracefully.
	printOPSTasks(ctx, v.Dir())
	printBeadsReady(ctx)
	printKnowledgeStats(ctx)

	return nil
}

// countByUpstream counts FDs sharing the same upstream_issue.
func countByUpstream(fds []*vault.FD, issue string) int {
	n := 0
	for _, fd := range fds {
		if fd.UpstreamIssue == issue {
			n++
		}
	}
	return n
}

func printFDRow(ctx context.Context, w *tabwriter.Writer, v vault.Vault, fd *vault.FD, prefix string) {
	fmt.Fprintf(w, "%s%s\t%s\t%s\t%s\t%s\n",
		prefix, fd.ID, fd.Title, fd.Status, fd.Priority, fd.Author)

	sdds, err := v.ListSDDs(ctx, fd.ID)
	if err != nil {
		slog.WarnContext(ctx, "failed to list SDDs", "fd", fd.ID, "error", err)
		return
	}
	for _, sdd := range sdds {
		fmt.Fprintf(w, "  └ %s\t%s\t%s\t\t\n",
			sdd.ID, sdd.Title, sdd.Status)
	}
}

// OPSFrontmatter holds parsed frontmatter from an OPS markdown file.
type OPSFrontmatter struct {
	ID       string `yaml:"id"`
	Title    string `yaml:"title"`
	Priority string `yaml:"priority"`
}

// parseOPSFile reads an OPS markdown file and extracts YAML frontmatter.
func parseOPSFile(data []byte) (OPSFrontmatter, error) {
	var ops OPSFrontmatter

	content := strings.TrimSpace(string(data))
	if !strings.HasPrefix(content, "---") {
		return ops, fmt.Errorf("no frontmatter found")
	}

	rest := content[3:] // skip opening "---"
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return ops, fmt.Errorf("unclosed frontmatter")
	}

	fm := strings.TrimSpace(rest[:idx])
	if err := yaml.Unmarshal([]byte(fm), &ops); err != nil {
		return ops, fmt.Errorf("parse frontmatter: %w", err)
	}
	return ops, nil
}

// printOPSTasks reads .forgia/ops/active/OPS-*.md and displays a table.
func printOPSTasks(ctx context.Context, vaultDir string) {
	opsDir := filepath.Join(vaultDir, "ops", "active")
	entries, err := os.ReadDir(opsDir)
	if err != nil {
		// Directory doesn't exist or can't be read — skip silently.
		return
	}

	var tasks []OPSFrontmatter
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "OPS-") || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(opsDir, e.Name()))
		if err != nil {
			slog.WarnContext(ctx, "failed to read OPS file", "file", e.Name(), "error", err)
			continue
		}
		ops, err := parseOPSFile(data)
		if err != nil {
			slog.WarnContext(ctx, "failed to parse OPS file", "file", e.Name(), "error", err)
			continue
		}
		tasks = append(tasks, ops)
	}

	if len(tasks) == 0 {
		return
	}

	fmt.Println()
	fmt.Println("--- Active Tasks ---")

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "ID\tTITLE\tPRIORITY\n")
	fmt.Fprintf(w, "──\t─────\t────────\n")
	for _, t := range tasks {
		fmt.Fprintf(w, "%s\t%s\t%s\n", t.ID, t.Title, t.Priority)
	}
	w.Flush()
}

// printBeadsReady calls `bd ready` via beads.Client and displays the output.
func printBeadsReady(ctx context.Context) {
	bc := beads.NewClient()
	if !bc.Available() {
		return
	}

	output, err := bc.Call(ctx, "ready")
	if err != nil {
		slog.WarnContext(ctx, "beads ready call failed", "error", err)
		return
	}

	output = strings.TrimSpace(output)
	if output == "" {
		return
	}

	fmt.Println()
	fmt.Println("--- Beads (ready tasks) ---")
	fmt.Println(output)
}

// KnowledgeProject holds fields from codebase-memory-mcp list_projects output.
type KnowledgeProject struct {
	NodeCount   int    `json:"node_count"`
	EdgeCount   int    `json:"edge_count"`
	LastIndexed string `json:"last_indexed"`
}

// formatRelativeTime converts a duration to a human-readable relative string.
func formatRelativeTime(d time.Duration) string {
	secs := max(int(d.Seconds()), 0)
	switch {
	case secs < 60:
		return fmt.Sprintf("%ds ago", secs)
	case secs < 3600:
		return fmt.Sprintf("%dm ago", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%dh ago", secs/3600)
	default:
		return fmt.Sprintf("%dd ago", secs/86400)
	}
}

// printKnowledgeStats calls codebase-memory-mcp and displays index statistics.
func printKnowledgeStats(ctx context.Context) {
	if _, err := exec.LookPath("codebase-memory-mcp"); err != nil {
		return
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, "codebase-memory-mcp", "cli", "list_projects")
	output, err := cmd.Output()
	if err != nil {
		slog.WarnContext(ctx, "knowledge layer stats failed", "error", err)
		return
	}

	var projects []KnowledgeProject
	if err := json.Unmarshal(output, &projects); err != nil {
		slog.WarnContext(ctx, "parse knowledge stats", "error", err)
		return
	}
	if len(projects) == 0 {
		return
	}

	p := projects[0]
	fmt.Println()
	fmt.Println("--- Knowledge Layer ---")

	msg := fmt.Sprintf("%d symbols  %d edges", p.NodeCount, p.EdgeCount)
	if p.LastIndexed != "" {
		t, err := time.Parse(time.RFC3339, p.LastIndexed)
		if err == nil {
			msg += fmt.Sprintf("  synced %s", formatRelativeTime(time.Since(t)))
		}
	}
	fmt.Printf("  Tier 3: codebase-memory-mcp  %s\n", msg)
}
