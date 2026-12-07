package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

func init() {
	rootCmd.AddCommand(newContractCmd(), newLifecycleCmd())
}

// opFunc is one contract operation: it returns the result map (shapes are built
// in internal/contract) and its text rendering.
type opFunc func(ctx context.Context, s *surface, ops mcp.ContractOps) (map[string]any, func(io.Writer), error)

// runOp opens the project, reads the clock once and runs the operation.
func runOp(cmd *cobra.Command, fn opFunc) error {
	asJSON := wantJSON(cmd)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	s, err := openSurface(ctx, ".")
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	defer s.close()
	t := commandTime()
	ops := mcp.ContractOps{Store: s.store, Env: s.env, Now: func() time.Time { return t }}
	res, text, err := fn(ctx, s, ops)
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	return emitResult(cmd, asJSON, res, text)
}

func newContractCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "contract",
		Short: "Create, update, show, validate, export, revalidate and repair paired contracts",
		Long: `Paired contracts are an FD or SDD stored as <ID>.json (authoritative), a generated
<ID>.md and a lifecycle.json under .forgia/fd/<FD>/ (SDDs under sdd/<SDD>/).

Every command takes <FD> or <FD> <SDD> and supports --json (one canonical JSON
line on stdout). Exit codes: 0 success, 1 validation invalid or precondition
failed, 2 usage or invalid input, 3 conflict (including a stale revision),
4 policy, vault, format or I/O failure.`,
	}
	c.AddCommand(newContractCreateCmd(), newContractUpdateCmd(), newContractShowCmd(), newContractValidateCmd(),
		newContractExportCmd(), newContractRevalidateCmd(), newContractRepairCmd())
	return c
}

// inputFlags reads --contract and the rationale flags (create and update).
type contractInputs struct {
	contract  contract.Input
	rationale *string
}

func contractFlags(c *cobra.Command) {
	c.Flags().String("contract", "", "contract in input form: a JSON file or - for stdin (required)")
	c.Flags().String("rationale", "", "rationale Markdown text")
	c.Flags().String("rationale-file", "", "rationale Markdown file or - for stdin")
}

func readContractInputs(cmd *cobra.Command, rationaleRequired bool) (contractInputs, error) {
	f := cmd.Flags()
	file, _ := f.GetString("contract")
	rat, _ := f.GetString("rationale")
	ratFile, _ := f.GetString("rationale-file")
	if file == "" {
		return contractInputs{}, usageErr("--contract is required")
	}
	if file == "-" && ratFile == "-" {
		return contractInputs{}, usageErr("--contract - and --rationale-file - cannot both read stdin")
	}
	if f.Changed("rationale") && f.Changed("rationale-file") {
		return contractInputs{}, usageErr("use either --rationale or --rationale-file")
	}
	if rationaleRequired && !f.Changed("rationale") && !f.Changed("rationale-file") {
		return contractInputs{}, usageErr("--rationale or --rationale-file is required")
	}
	in, err := readStrictObject(cmd.InOrStdin(), file)
	if err != nil {
		return contractInputs{}, err
	}
	out := contractInputs{contract: in}
	switch {
	case f.Changed("rationale-file"):
		b, err := readLimited(cmd.InOrStdin(), ratFile, maxRationaleFileBytes)
		if err != nil {
			return contractInputs{}, err
		}
		s := string(b)
		out.rationale = &s
	case f.Changed("rationale"):
		out.rationale = &rat
	}
	if out.rationale != nil {
		if err := vault.ValidateBody(*out.rationale); err != nil {
			return contractInputs{}, err
		}
	}
	return out, nil
}

// pairSummary renders the PairView shape.
func pairSummary(w io.Writer, v map[string]any) {
	title := ""
	if c, ok := v["contract"].(map[string]any); ok {
		title, _ = c["title"].(string)
	}
	fmt.Fprintf(w, "%s  %s\n", refLabel(v), title)
	fmt.Fprintf(w, "  status:    %s\n", statusText(v))
	fmt.Fprintf(w, "  author:    %s\n", str(v, "author"))
	fmt.Fprintf(w, "  contract:  %s (revision %s)\n", str(v, "path"), str(v, "contract_revision"))
	fmt.Fprintf(w, "  markdown:  %s (revision %s)\n", str(v, "markdown_path"), str(v, "markdown_revision"))
	fmt.Fprintf(w, "  lifecycle: revision %s\n", str(v, "lifecycle_revision"))
	if written, ok := v["written"].(bool); ok {
		fmt.Fprintf(w, "  written:   %t\n", written)
	}
	writeIssueLines(w, "issue", v["issues"])
	writeIssueLines(w, "warning", v["warnings"])
}

func writeIssueLines(w io.Writer, label string, v any) {
	items, _ := v.([]map[string]any)
	for _, it := range items {
		repair := ""
		if r := str(it, "repair"); r != "" {
			repair = " (repair: " + r + ")"
		}
		fmt.Fprintf(w, "  %s [%s] %s: %s%s\n", label, str(it, "rule"), str(it, "path"), str(it, "message"), repair)
	}
}

func newContractCreateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "create <FD> [<SDD>]",
		Short: "Create the pair of an FD or SDD from a contract file",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			in, err := readContractInputs(cmd, true)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			actor, err := readActor(cmd)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runOp(cmd, func(ctx context.Context, _ *surface, ops mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				v, err := ops.Create(ctx, ref, in.contract, *in.rationale, actor)
				return v, func(w io.Writer) { pairSummary(w, v) }, err
			})
		},
	}
	contractFlags(c)
	actorFlags(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newContractUpdateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "update <FD> [<SDD>]",
		Short: "Replace the contract of a pair under the expected revision",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			expected, _ := cmd.Flags().GetString("expected-revision")
			if expected == "" {
				return emitError(cmd, asJSON, usageErr("--expected-revision is required"))
			}
			if err := vault.ValidateRevision(expected); err != nil {
				return emitError(cmd, asJSON, err)
			}
			expectedMD, _ := cmd.Flags().GetString("expected-markdown-revision")
			if expectedMD != "" {
				if err := vault.ValidateRevision(expectedMD); err != nil {
					return emitError(cmd, asJSON, err)
				}
			}
			in, err := readContractInputs(cmd, false)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			actor, err := readActor(cmd)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runOp(cmd, func(ctx context.Context, s *surface, ops mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				if err := archivedGuard(ctx, s, ref); err != nil {
					return nil, nil, err
				}
				v, err := ops.Update(ctx, ref, in.contract, in.rationale, expected, expectedMD, actor)
				return v, func(w io.Writer) { pairSummary(w, v) }, err
			})
		},
	}
	contractFlags(c)
	c.Flags().String("expected-revision", "", "current contract JSON revision (required)")
	c.Flags().String("expected-markdown-revision", "", "revision of the Markdown as seen; with a rationale it acknowledges a hand edit")
	actorFlags(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newContractShowCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "show <FD> [<SDD>]",
		Short: "Show a pair; --part prints the exact stored bytes of one file",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			part, _ := cmd.Flags().GetString("part")
			switch part {
			case "", "contract", "markdown", "lifecycle":
			default:
				return emitError(cmd, asJSON, usageErr("--part must be contract, markdown or lifecycle"))
			}
			return runOp(cmd, func(ctx context.Context, s *surface, _ mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				if err := archivedGuard(ctx, s, ref); err != nil {
					return nil, nil, err
				}
				if part == "lifecycle" && asJSON {
					v, err := contract.LifecycleView(ctx, s.store, s.env, ref)
					return v, nil, err
				}
				v, err := contract.PairView(ctx, s.store, s.env, ref)
				if err != nil {
					return nil, nil, err
				}
				if part == "" || asJSON {
					return v, func(w io.Writer) { pairSummary(w, v) }, nil
				}
				paths := ref.Paths()
				rel := map[string]string{"contract": paths.JSON, "markdown": paths.Markdown, "lifecycle": paths.Lifecycle}[part]
				doc, err := s.store.ReadFile(ctx, rel, vault.MaxStoredDocumentBytes)
				if err != nil {
					return nil, nil, err
				}
				return v, func(w io.Writer) { _, _ = w.Write(doc.Data) }, nil
			})
		},
	}
	c.Flags().String("part", "", "print the exact stored bytes of contract, markdown or lifecycle")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

// writeReportText renders one validation report in the legacy line style.
func writeReportText(w io.Writer, label string, rep contract.Report) (errs int) {
	var errors, warnings []contract.Issue
	for _, i := range rep.Issues {
		if i.Severity == contract.SeverityError {
			errors = append(errors, i)
		} else {
			warnings = append(warnings, i)
		}
	}
	if len(errors) == 0 {
		fmt.Fprintf(w, "✓ %s — valid\n", label)
	} else {
		fmt.Fprintf(w, "✗ %s — %d error(s):\n", label, len(errors))
		for _, i := range errors {
			fmt.Fprintf(w, "    %s\n", issueLine(i))
		}
	}
	for _, i := range warnings {
		fmt.Fprintf(w, "    warning %s\n", issueLine(i))
	}
	return len(errors)
}

func issueLine(i contract.Issue) string {
	line := fmt.Sprintf("[%s] %s: %s", i.Rule, i.Location(), i.Message)
	if i.Repair != "" {
		line += " (repair: " + i.Repair + ")"
	}
	return line
}

func writeLimitations(w io.Writer, reps []contract.Report) {
	seen := map[string]bool{}
	for _, r := range reps {
		for _, l := range r.Limitations {
			if !seen[l] {
				seen[l] = true
				fmt.Fprintf(w, "limitation: %s\n", l)
			}
		}
	}
}

func validationFailed(errs, files int) error {
	return fmt.Errorf(invalidReportFmt, errs, files)
}

func newContractValidateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "validate <FD> [<SDD>]",
		Short: "Validate a pair read-only; exit 1 when it is invalid",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			ctx := cmd.Context()
			s, err := openSurface(ctx, ".")
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			defer s.close()
			if err := archivedGuard(ctx, s, ref); err != nil {
				return emitError(cmd, asJSON, err)
			}
			var rep contract.Report
			if ref.Kind == vault.DocFD {
				rep, err = contract.ValidateFD(ctx, s.store, s.env, ref.FD)
			} else {
				rep, err = contract.ValidateSDD(ctx, s.store, s.env, ref.FD, ref.SDD)
			}
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			var errs int
			if rerr := emitOutcome(cmd, asJSON, rep.Valid, contract.ReportView(rep), func(w io.Writer) {
				errs = writeReportText(w, ref.ID(), rep)
				writeLimitations(w, []contract.Report{rep})
			}); rerr != nil {
				return rerr
			}
			if !rep.Valid {
				if errs == 0 {
					errs = 1
				}
				ve := validationFailed(errs, 1)
				if !asJSON {
					fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", ve)
				}
				return &ExitError{Code: exitInvalid, Err: ve, Reported: true}
			}
			return nil
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newContractExportCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "export <FD> <SDD>",
		Short: "Export the dispatch bundle of a ready SDD (exact bytes; digest on stderr)",
		Args:  argsRange(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			out, _ := cmd.Flags().GetString("out")
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runOp(cmd, func(ctx context.Context, s *surface, ops mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				if err := archivedGuard(ctx, s, ref); err != nil {
					return nil, nil, err
				}
				v, err := ops.Export(ctx, ref.FD, ref.SDD)
				if err != nil {
					return nil, nil, err
				}
				bundle := str(v, "bundle_json")
				if out != "" {
					f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
					if err != nil {
						return nil, nil, usageErr("cannot create %s exclusively", out)
					}
					_, werr := f.WriteString(bundle)
					if cerr := f.Close(); werr == nil {
						werr = cerr
					}
					if werr != nil {
						return nil, nil, vault.Errorf(vault.CodeIO, "write %s", out)
					}
				}
				return v, func(w io.Writer) {
					if out == "" {
						_, _ = io.WriteString(w, bundle)
					}
					fmt.Fprintf(cmd.ErrOrStderr(), "bundle_sha256: %s\n", str(v, "bundle_sha256"))
				}, nil
			})
		},
	}
	c.Flags().String("out", "", "write the bundle to FILE (exclusive create, never overwrites)")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newContractRevalidateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "revalidate <FD> [<SDD>]",
		Short: "Re-pin a stale contract under the expected revision",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			expected, _ := cmd.Flags().GetString("expected-revision")
			if expected == "" {
				return emitError(cmd, asJSON, usageErr("--expected-revision is required"))
			}
			if err := vault.ValidateRevision(expected); err != nil {
				return emitError(cmd, asJSON, err)
			}
			actor, err := readActor(cmd)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runOp(cmd, func(ctx context.Context, s *surface, ops mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				if err := archivedGuard(ctx, s, ref); err != nil {
					return nil, nil, err
				}
				v, err := ops.Revalidate(ctx, ref, expected, actor)
				return v, func(w io.Writer) { revalidateText(w, v) }, err
			})
		},
	}
	c.Flags().String("expected-revision", "", "current contract JSON revision (required)")
	actorFlags(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func revalidateText(w io.Writer, v map[string]any) {
	changes, _ := v["changes"].([]map[string]any)
	if v["changed"] != true {
		fmt.Fprintln(w, "no pin changed; nothing written")
	}
	for _, c := range changes {
		fmt.Fprintf(w, "%s: %s -> %s (%s)\n", str(c, "ref"), str(c, "recorded"), str(c, "current"), str(c, "reason"))
	}
	if pair, ok := v["pair"].(map[string]any); ok {
		pairSummary(w, pair)
	}
}

func newContractRepairCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "repair <FD> [<SDD>]",
		Short: "Recover an interrupted write; removes an empty or incomplete pair folder",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runOp(cmd, func(ctx context.Context, s *surface, ops mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				if err := archivedGuard(ctx, s, ref); err != nil {
					return nil, nil, err
				}
				v, err := ops.Repair(ctx, ref)
				return v, func(w io.Writer) { repairText(w, v) }, err
			})
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func repairText(w io.Writer, v map[string]any) {
	fmt.Fprintf(w, "%s: %s (before: %s)\n", str(v, "ref"), str(v, "outcome"), str(v, "before"))
	actions, _ := v["actions"].([]map[string]any)
	for _, a := range actions {
		fmt.Fprintf(w, "  %s %s\n", str(a, "action"), str(a, "path"))
	}
	writeIssueLines(w, "blocker", v["blockers"])
	if d := str(v, "replaced_markdown_sha256"); d != "" {
		fmt.Fprintf(w, "  replaced markdown sha256: %s\n", d)
	}
}
