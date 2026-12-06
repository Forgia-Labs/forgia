package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/guardrails"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/spf13/cobra"
)

var validateCmd = newValidateCmd()

// newValidateCmd builds the validate command (a constructor so tests can run
// it with fresh flag state).
func newValidateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "validate <sdd-file | FD-NNN>",
		Short: "Validate an SDD contract",
		Long:  "Checks frontmatter, required sections, guardrails, and boundaries.",
		Args:  cobra.ExactArgs(1),
		RunE:  runValidate,
	}
	c.Flags().Bool("json", false, "print one canonical JSON line (legacy and paired targets)")
	return c
}

func init() {
	rootCmd.AddCommand(validateCmd)
}

// ValidationError represents a single validation failure.
type ValidationError struct {
	Category string // frontmatter, section, guardrail, boundary
	Message  string
}

func (e ValidationError) String() string {
	return fmt.Sprintf("[%s] %s", e.Category, e.Message)
}

func runValidate(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	target := args[0]
	asJSON := wantJSON(cmd)

	if handled, err := runPairedValidate(cmd, target, asJSON); handled {
		return err
	}

	// fail reports a setup failure of a legacy target: unchanged without
	// --json, one JSON error line (exit 1, as before) with it.
	fail := func(err error) error {
		if !asJSON {
			return err
		}
		body := map[string]any{"code": string(vault.CodeInvalidInput), "message": err.Error()}
		_ = writeJSONLine(cmd.OutOrStdout(), map[string]any{"ok": false, "error": body})
		return &ExitError{Code: exitInvalid, Err: err, Reported: true}
	}

	v, err := vault.Open(".")
	if err != nil {
		return fail(fmt.Errorf("vault: %w", err))
	}

	// Load guardrails. An unreadable or malformed policy must stop validation:
	// falling back to an empty policy would report unchecked SDDs as valid.
	guardrailsData, err := v.GuardrailsRaw(ctx)
	if err != nil {
		return fail(fmt.Errorf("validate: cannot read guardrails policy: %w", err))
	}
	g, err := guardrails.Parse(guardrailsData)
	if err != nil {
		return fail(fmt.Errorf("validate: cannot parse guardrails policy: %w", err))
	}

	// Determine mode: single file or FD directory.
	var sddFiles []string
	if strings.HasPrefix(target, "FD-") {
		// FD directory mode.
		sddDir := filepath.Join(v.Dir(), "sdd", target)
		entries, err := os.ReadDir(sddDir)
		if err != nil {
			return fail(fmt.Errorf("read SDD directory %s: %w", target, err))
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") && strings.HasPrefix(e.Name(), "SDD-") {
				sddFiles = append(sddFiles, filepath.Join(sddDir, e.Name()))
			}
		}
		if len(sddFiles) == 0 {
			return fail(fmt.Errorf("no SDD files found in %s", sddDir))
		}
	} else {
		// Single file mode.
		sddFiles = []string{target}
	}

	// Validate each SDD.
	// The report goes through the command's writer so tests can capture it;
	// by default that writer is stdout.
	var report strings.Builder
	var jsonFiles []any
	totalErrors := 0
	for _, f := range sddFiles {
		errors := validateSDD(ctx, v, g, f)
		name := filepath.Base(f)
		if asJSON {
			jsonErrors := []any{}
			for _, e := range errors {
				jsonErrors = append(jsonErrors, map[string]any{"category": e.Category, "message": e.Message})
			}
			jsonFiles = append(jsonFiles, map[string]any{"file": name, "path": f, "valid": len(errors) == 0, "errors": jsonErrors})
		}
		if len(errors) == 0 {
			fmt.Fprintf(&report, "✓ %s — valid\n", name)
		} else {
			fmt.Fprintf(&report, "✗ %s — %d error(s):\n", name, len(errors))
			for _, e := range errors {
				fmt.Fprintf(&report, "    %s\n", e)
			}
			totalErrors += len(errors)
		}
	}
	if asJSON {
		if werr := writeJSONLine(cmd.OutOrStdout(), map[string]any{"ok": totalErrors == 0, "result": map[string]any{"files": jsonFiles}}); werr != nil {
			return fmt.Errorf("validate: write report: %w", werr)
		}
		if totalErrors > 0 {
			return &ExitError{Code: exitInvalid, Err: fmt.Errorf("validation failed: %d error(s) in %d file(s)", totalErrors, len(sddFiles)), Reported: true}
		}
		return nil
	}
	if _, err := fmt.Fprint(cmd.OutOrStdout(), report.String()); err != nil {
		return fmt.Errorf("validate: write report: %w", err)
	}

	if totalErrors > 0 {
		return fmt.Errorf("validation failed: %d error(s) in %d file(s)", totalErrors, len(sddFiles))
	}
	return nil
}

// validateSDD checks a single SDD file and returns all errors found.
func validateSDD(ctx context.Context, v vault.Vault, g *guardrails.Guardrails, path string) []ValidationError {
	var errors []ValidationError

	data, err := os.ReadFile(path)
	if err != nil {
		return []ValidationError{{Category: "file", Message: fmt.Sprintf("cannot read: %v", err)}}
	}

	content := string(data)

	// Check frontmatter.
	if !strings.Contains(content, "---") {
		errors = append(errors, ValidationError{"frontmatter", "missing YAML frontmatter delimiters (---)"})
		return errors // Can't proceed without frontmatter.
	}

	requiredFields := []string{"id:", "fd:", "title:", "status:"}
	for _, field := range requiredFields {
		if !containsFrontmatterField(content, field) {
			errors = append(errors, ValidationError{"frontmatter", fmt.Sprintf("missing required field: %s", field)})
		}
	}

	// Check required sections.
	requiredSections := []string{
		"## Scope",
		"## Interfaces",
		"## Constraints",
		"## Test Requirements",
		"## Acceptance Criteria",
		"## Context",
		"## Constitution Check",
		"## Work Log",
	}
	for _, section := range requiredSections {
		if !strings.Contains(content, section) {
			errors = append(errors, ValidationError{"section", fmt.Sprintf("missing required section: %s", section)})
		}
	}

	// Check parent FD exists.
	fdID := extractFrontmatterValue(content, "fd:")
	if fdID != "" {
		fdID = strings.Trim(fdID, "\"' ")
		fds, _ := v.ListFDs(ctx)
		found := false
		for _, fd := range fds {
			if fd.ID == fdID {
				found = true
				break
			}
		}
		if !found {
			errors = append(errors, ValidationError{"reference", fmt.Sprintf("parent FD %q not found in vault", fdID)})
		}
	}

	// Guardrails check on context files.
	if g != nil {
		contextPaths := extractContextPaths(content)
		if len(contextPaths) > 0 {
			violations := g.CheckFilePaths(ctx, contextPaths)
			for _, v := range violations {
				errors = append(errors, ValidationError{"guardrail", v.Error()})
			}
		}
	}

	return errors
}

// containsFrontmatterField checks if a field exists in the frontmatter section.
func containsFrontmatterField(content, field string) bool {
	parts := strings.SplitN(content, "---", 3)
	if len(parts) < 3 {
		return false
	}
	frontmatter := parts[1]
	return strings.Contains(frontmatter, field)
}

// extractFrontmatterValue extracts a value from a frontmatter field.
func extractFrontmatterValue(content, field string) string {
	parts := strings.SplitN(content, "---", 3)
	if len(parts) < 3 {
		return ""
	}
	for _, line := range strings.Split(parts[1], "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, field) {
			return strings.TrimSpace(strings.TrimPrefix(line, field))
		}
	}
	return ""
}

// extractContextPaths extracts file paths from the Context section.
func extractContextPaths(content string) []string {
	idx := strings.Index(content, "## Context")
	if idx < 0 {
		return nil
	}
	section := content[idx:]
	// Find next section.
	nextSection := strings.Index(section[1:], "\n## ")
	if nextSection > 0 {
		section = section[:nextSection+1]
	}

	var paths []string
	for _, line := range strings.Split(section, "\n") {
		line = strings.TrimSpace(line)
		// Extract paths from "- [ ] `path/to/file`" format.
		if strings.Contains(line, "`") {
			start := strings.Index(line, "`")
			end := strings.LastIndex(line, "`")
			if start < end {
				p := line[start+1 : end]
				if !strings.HasPrefix(p, "http") && !strings.Contains(p, " ") {
					paths = append(paths, p)
				}
			}
		}
	}
	return paths
}

// pairedTarget decides whether a validate target names a paired document: an
// FD id whose folder .forgia/fd/<FD>/ exists, or the canonical path of a
// Markdown or JSON file inside a paired folder. Anything else is legacy.
func pairedTarget(target string) (ref contract.Ref, ok bool) {
	if vault.ValidateID(vault.DocFD, target) == nil {
		if fi, err := os.Lstat(filepath.Join(".forgia", "fd", target)); err == nil && fi.IsDir() {
			return contract.Ref{Kind: vault.DocFD, FD: target}, true
		}
		return ref, false
	}
	if !strings.HasSuffix(target, ".md") && !strings.HasSuffix(target, ".json") {
		return ref, false
	}
	fd, sdd, ok := vault.PairedPathIDs(target)
	if !ok {
		return ref, false
	}
	if sdd != "" {
		return contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: sdd}, true
	}
	return contract.Ref{Kind: vault.DocFD, FD: fd}, true
}

// runPairedValidate validates a paired target (an FD target also validates
// every SDD found on disk). handled is false for a legacy target, which then
// runs the unchanged legacy code.
func runPairedValidate(cmd *cobra.Command, target string, asJSON bool) (handled bool, err error) {
	ref, ok := pairedTarget(target)
	if !ok {
		return false, nil
	}
	ctx := cmd.Context()
	s, err := openSurface(ctx, ".")
	if err != nil {
		return true, emitError(cmd, asJSON, err)
	}
	defer s.close()

	// The same identity in the legacy layout is a conflict, never a choice.
	fds, err := vault.ListFDs(ctx, s.store)
	if err != nil {
		return true, emitError(cmd, asJSON, err)
	}
	legacySDDs, err := vault.ListSDDs(ctx, s.store, ref.FD, false)
	if err != nil {
		return true, emitError(cmd, asJSON, err)
	}
	if vault.IDOccupied(fds, ref.FD) || len(legacySDDs) > 0 {
		return true, emitError(cmd, asJSON, vault.Errorf(vault.CodeConflict,
			"%s exists in the legacy and the paired layout; resolve the duplicate identity first", ref.FD))
	}

	refs := []contract.Ref{ref}
	if ref.Kind == vault.DocFD {
		p, err := contract.Load(ctx, s.store, s.env.Validator, ref)
		if err != nil {
			return true, emitError(cmd, asJSON, err)
		}
		slots, _, err := contract.EnumerateSDDs(ctx, s.store, p)
		if err != nil {
			return true, emitError(cmd, asJSON, err)
		}
		for _, sl := range slots {
			if sl.OnDisk {
				refs = append(refs, contract.Ref{Kind: vault.DocSDD, FD: ref.FD, SDD: sl.ID})
			}
		}
	}
	reps := make([]contract.Report, 0, len(refs))
	files := make([]any, 0, len(refs))
	for _, r := range refs {
		var rep contract.Report
		if r.Kind == vault.DocFD {
			rep, err = contract.ValidateFD(ctx, s.store, s.env, r.FD)
		} else {
			rep, err = contract.ValidateSDD(ctx, s.store, s.env, r.FD, r.SDD)
		}
		if err != nil {
			return true, emitError(cmd, asJSON, err)
		}
		reps = append(reps, rep)
		var errs, warns []contract.Issue
		for _, i := range rep.Issues {
			if i.Severity == contract.SeverityError {
				errs = append(errs, i)
			} else {
				warns = append(warns, i)
			}
		}
		view := contract.ReportView(rep)
		files = append(files, map[string]any{"file": r.ID() + ".json", "path": r.Paths().JSON, "valid": rep.Valid, "stale": rep.Stale,
			"status": view["status"], "errors": issueObjects(errs), "warnings": issueObjects(warns)})
	}
	totalErrors := 0
	text := func(w io.Writer) {
		for i, rep := range reps {
			totalErrors += writeReportText(w, refs[i].ID(), rep)
		}
		writeLimitations(w, reps)
	}
	failed := false
	for _, rep := range reps {
		failed = failed || !rep.Valid
	}
	lim := []string{}
	for _, rep := range reps {
		for _, l := range rep.Limitations {
			if !slices.Contains(lim, l) {
				lim = append(lim, l)
			}
		}
	}
	if rerr := emitOutcome(cmd, asJSON, !failed, map[string]any{"files": files, "limitations": lim}, text); rerr != nil {
		return true, rerr
	}
	if failed {
		if totalErrors == 0 {
			for _, rep := range reps {
				for _, i := range rep.Issues {
					if i.Severity == contract.SeverityError {
						totalErrors++
					}
				}
			}
		}
		ve := validationFailed(totalErrors, len(refs))
		if asJSON {
			return true, &ExitError{Code: exitInvalid, Err: ve, Reported: true}
		}
		return true, &ExitError{Code: exitInvalid, Err: ve}
	}
	return true, nil
}

// issueObjects renders issues as {rule, path, message, repair} (the paired
// shape of validate; the legacy shape carries categories instead).
func issueObjects(is []contract.Issue) []any {
	out := []any{}
	for _, i := range is {
		out = append(out, map[string]any{"rule": i.Rule, "path": i.Location(), "message": i.Message, "repair": i.Repair})
	}
	return out
}
