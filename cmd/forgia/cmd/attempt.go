package cmd

import (
	"context"
	"fmt"
	"io"
	"path"
	"regexp"
	"time"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

func init() {
	rootCmd.AddCommand(newAttemptCmd())
}

// maxPayloadFileBytes bounds a record payload file (a record is at most 1 MiB).
const maxPayloadFileBytes = 1 << 20

// recordOp is one record operation: it returns the result map and its text.
type recordOp func(ctx context.Context, s *surface, ops mcp.RecordsOps) (map[string]any, func(io.Writer), error)

// runRecordOp opens the project, reads the clock once and runs the operation.
func runRecordOp(cmd *cobra.Command, fn recordOp) error {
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
	ops := mcp.RecordsOps{Store: s.store, Kit: s.kit, Now: func() time.Time { return t }}
	res, text, err := fn(ctx, s, ops)
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	// show and list results carry verified; a result that did not verify is
	// ok:false (the caller then exits 1), like a validation report.
	ok := true
	if v, has := res["verified"].(bool); has {
		ok = v
	}
	return emitOutcome(cmd, asJSON, ok, res, text)
}

func newAttemptCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "attempt",
		Short: "Open, record, show, list, render and repair attempts of an SDD",
		Long: `An attempt records one execution of a ready SDD under
.forgia/fd/<FD>/sdd/<SDD>/attempts/<ID>/: the consumed contract copies, the
bundle, the executor report, the reviews and the decision. Forgia stores and
gates records; it never executes, dispatches or verifies identities (every
record is a recorded claim). WORKLOG.md is a generated view of the records.

Every command takes <FD> <SDD> and supports --json (one canonical JSON line on
stdout). Exit codes: 0 success, 1 precondition failed or records not verified,
2 usage or invalid input, 3 conflict, 4 policy, vault, format or I/O failure.`,
	}
	c.AddCommand(newAttemptOpenCmd(),
		newAttemptPayloadCmd("report", "Record the executor report of an attempt", mcp.RecordsOps.Report),
		newAttemptPayloadCmd("review", "Record one review round of an attempt", mcp.RecordsOps.Review),
		newAttemptPayloadCmd("decide", "Record the accept or reject decision of an attempt", mcp.RecordsOps.Decide),
		newAttemptPayloadCmd("steering-recheck", "Record a steering recheck of a delivered attempt (needs a steering selection)", mcp.RecordsOps.SteeringRecheck),
		newAttemptShowCmd(), newAttemptListCmd(), newAttemptRenderCmd(), newAttemptRepairCmd())
	return c
}

// readPayload reads --payload (a file or - for stdin) and parses it strictly.
func readPayload(cmd *cobra.Command) ([]byte, error) {
	file, _ := cmd.Flags().GetString("payload")
	if file == "" {
		return nil, usageErr("--payload is required")
	}
	b, err := readLimited(cmd.InOrStdin(), file, maxPayloadFileBytes)
	if err != nil {
		return nil, err
	}
	tree, perr := contract.ParseStrict(b)
	if perr != nil {
		return nil, usageErr("the payload is not strict JSON: %v", perr)
	}
	if tree.Kind != contract.KindObject {
		return nil, usageErr("the payload must be a JSON object")
	}
	return b, nil
}

type payloadOp = func(mcp.RecordsOps, context.Context, string, string, []byte) (map[string]any, error)

func newAttemptPayloadCmd(use, short string, op payloadOp) *cobra.Command {
	return newPayloadCmd(use, short, op, "The actor is inside the payload; there is no --actor flag.")
}

func newPayloadCmd(use, short string, op payloadOp, long string) *cobra.Command {
	c := &cobra.Command{
		Use:   use + " <FD> <SDD>",
		Short: short,
		Long:  long,
		Args:  argsRange(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			payload, err := readPayload(cmd)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runRecordOp(cmd, func(ctx context.Context, _ *surface, ops mcp.RecordsOps) (map[string]any, func(io.Writer), error) {
				v, err := op(ops, ctx, args[0], args[1], payload)
				return v, func(w io.Writer) { writeText(w, v) }, err
			})
		},
	}
	c.Flags().String("payload", "", "payload JSON file or - for stdin (required)")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newAttemptOpenCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "open <FD> <SDD>",
		Short: "Open an attempt of a ready SDD",
		Args:  argsRange(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			f := cmd.Flags()
			attempt, _ := f.GetString("attempt")
			rev, _ := f.GetString("contract-revision")
			bundle, _ := f.GetString("bundle-sha256")
			supersedes, _ := f.GetString("supersedes")
			if attempt == "" {
				return emitError(cmd, asJSON, usageErr("--attempt is required"))
			}
			if rev == "" {
				return emitError(cmd, asJSON, usageErr("--contract-revision is required"))
			}
			if vault.ValidateRevision(rev) != nil {
				return emitError(cmd, asJSON, usageErr("--contract-revision must be a lowercase SHA-256 hex digest"))
			}
			actor, err := readActor(cmd)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runRecordOp(cmd, func(ctx context.Context, _ *surface, ops mcp.RecordsOps) (map[string]any, func(io.Writer), error) {
				v, err := ops.Open(ctx, records.OpenRequest{FD: args[0], SDD: args[1], Attempt: attempt, ContractRevision: rev,
					BundleSHA256: bundle, Supersedes: supersedes, Actor: actor})
				return v, func(w io.Writer) { writeText(w, v) }, err
			})
		},
	}
	c.Flags().String("attempt", "", "attempt identifier (required)")
	c.Flags().String("contract-revision", "", "current SDD contract revision (required)")
	c.Flags().String("bundle-sha256", "", "digest of the exported bundle; a stale digest is a conflict")
	c.Flags().String("supersedes", "", "the previous attempt; required once a committed attempt exists")
	actorFlags(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

// writeText renders a write result (records.ResultView shape) as text.
func writeText(w io.Writer, v map[string]any) {
	label := fmt.Sprintf("%s/%s", str(v, "fd"), str(v, "sdd"))
	if a := str(v, "attempt"); a != "" {
		label += "/" + a
	}
	state := "unchanged (identical repeat)"
	if written, _ := v["written"].(bool); written {
		state = "written"
	}
	fmt.Fprintf(w, "%s  %s: %s\n", label, str(v, "kind"), state)
	fmt.Fprintf(w, "  file:          %s\n", str(v, "path"))
	fmt.Fprintf(w, "  record_sha256: %s\n", str(v, "record_sha256"))
	fmt.Fprintf(w, "  recorded_at:   %s\n", str(v, "recorded_at"))
	if n, ok := v["sequence"]; ok {
		fmt.Fprintf(w, "  sequence:      %v\n", n)
	}
	if b := str(v, "bundle_sha256"); b != "" {
		fmt.Fprintf(w, "  bundle_sha256: %s\n", b)
	}
	if stale, _ := v["view_stale"].(bool); stale {
		fmt.Fprintln(w, "  view_stale:    true (run forgia attempt render)")
	}
	if ws, _ := v["warnings"].([]string); len(ws) > 0 {
		for _, m := range ws {
			fmt.Fprintf(w, "  warning: %s\n", m)
		}
	}
}

// writeRecordIssues prints one line per issue of an issues view.
func writeRecordIssues(w io.Writer, v any) {
	items, _ := v.([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		loc := str(m, "path")
		if p := str(m, "pointer"); p != "" {
			loc += "#" + p
		}
		line := fmt.Sprintf("  %v [%s] %s: %s", m["severity"], str(m, "rule"), loc, str(m, "message"))
		if r := str(m, "repair"); r != "" {
			line += " (repair: " + r + ")"
		}
		fmt.Fprintln(w, line)
	}
}

var reviewPart = regexp.MustCompile(`^review-[0-9]{2}$`)

// partFile maps --part to the stored file name of an attempt directory.
func partFile(part string) (string, error) {
	switch part {
	case "attempt":
		return "attempt.json", nil
	case "report":
		return "executor-report.json", nil
	case "decision":
		return "decision.json", nil
	case "bundle":
		return "bundle.json", nil
	}
	if reviewPart.MatchString(part) {
		return part + ".json", nil
	}
	return "", usageErr("--part must be attempt, report, review-NN, decision or bundle")
}

// verifiedOrExit prints nothing; it returns the exit error of an unverified
// result (warnings alone do not fail).
func unverified(cmd *cobra.Command, asJSON bool, v map[string]any) error {
	if ok, _ := v["verified"].(bool); ok {
		return nil
	}
	err := fmt.Errorf("the records of %s/%s are not verified", str(v, "fd"), str(v, "sdd"))
	if !asJSON {
		fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", err)
	}
	return &ExitError{Code: exitInvalid, Err: err, Reported: true}
}

func newAttemptShowCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "show <FD> <SDD> <ATTEMPT>",
		Short: "Show an attempt; --part prints the exact stored bytes of one file",
		Args:  argsRange(3, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			part, _ := cmd.Flags().GetString("part")
			file := ""
			if part != "" && asJSON {
				// The SDD defines no JSON shape for a part (the stored bytes are the
				// output of --part): refuse rather than silently drop it.
				return emitError(cmd, asJSON, usageErr("--part prints stored bytes and cannot be combined with --json"))
			}
			if part != "" {
				var err error
				if file, err = partFile(part); err != nil {
					return emitError(cmd, asJSON, err)
				}
			}
			var view map[string]any
			err := runRecordOp(cmd, func(ctx context.Context, s *surface, ops mcp.RecordsOps) (map[string]any, func(io.Writer), error) {
				v, err := ops.Show(ctx, args[0], args[1], args[2])
				if err != nil {
					return nil, nil, err
				}
				view = v
				text := func(w io.Writer) { showText(w, v) }
				if part != "" && !asJSON {
					rel := path.Join(contract.SDDFiles(args[0], args[1]).Dir, "attempts", args[2], file)
					doc, err := s.store.ReadFile(ctx, rel, vault.MaxStoredDocumentBytes)
					if err != nil {
						return nil, nil, err
					}
					text = func(w io.Writer) { _, _ = w.Write(doc.Data) }
				}
				return v, text, nil
			})
			if err != nil {
				return err
			}
			return unverified(cmd, asJSON, view)
		},
	}
	c.Flags().String("part", "", "print the exact stored bytes of attempt, report, review-NN, decision or bundle")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func showText(w io.Writer, v map[string]any) {
	fmt.Fprintf(w, "%s/%s/%s  %s (sequence %v)\n", str(v, "fd"), str(v, "sdd"), str(v, "attempt"), str(v, "state"), v["sequence"])
	recs, _ := v["records"].([]any)
	for _, r := range recs {
		m, _ := r.(map[string]any)
		fmt.Fprintf(w, "  %-22s %s\n", str(m, "file"), str(m, "sha256"))
	}
	fmt.Fprintf(w, "  verified: %v\n", v["verified"])
	if sv, ok := v["steering_verification"].(map[string]any); ok {
		fmt.Fprintf(w, "  steering verification: %s\n", str(sv, "status"))
	}
	if stale, _ := v["view_stale"].(bool); stale {
		fmt.Fprintln(w, "  view_stale: true (run forgia attempt render)")
	}
	writeRecordIssues(w, v["issues"])
}

func newAttemptListCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "list <FD> <SDD>",
		Short: "List the attempts of an SDD with state and verification result",
		Args:  argsRange(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			var view map[string]any
			err := runRecordOp(cmd, func(ctx context.Context, _ *surface, ops mcp.RecordsOps) (map[string]any, func(io.Writer), error) {
				v, err := ops.List(ctx, args[0], args[1])
				view = v
				return v, func(w io.Writer) { listText(w, v) }, err
			})
			if err != nil {
				return err
			}
			return unverified(cmd, asJSON, view)
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func listText(w io.Writer, v map[string]any) {
	fmt.Fprintf(w, "%s/%s\n", str(v, "fd"), str(v, "sdd"))
	atts, _ := v["attempts"].([]any)
	for _, a := range atts {
		m, _ := a.(map[string]any)
		extra := ""
		if o := str(m, "outcome"); o != "" {
			extra += " outcome " + o
		}
		fmt.Fprintf(w, "  %-16s %-9s sequence %v rounds %v verified %v%s\n", str(m, "attempt"), str(m, "state"), m["sequence"], m["rounds"], m["verified"], extra)
	}
	if inc, _ := v["incomplete"].([]any); len(inc) > 0 {
		fmt.Fprintf(w, "  incomplete: %v (forgia attempt repair)\n", inc)
	}
	if v["finalization"] != nil {
		fmt.Fprintln(w, "  finalized")
	}
	fmt.Fprintf(w, "  verified: %v\n", v["verified"])
	if stale, _ := v["view_stale"].(bool); stale {
		fmt.Fprintln(w, "  view_stale: true (run forgia attempt render)")
	}
	writeRecordIssues(w, v["issues"])
}

func newAttemptRenderCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "render <FD> <SDD>",
		Short: "Regenerate WORKLOG.md from the records",
		Args:  argsRange(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRecordOp(cmd, func(ctx context.Context, _ *surface, ops mcp.RecordsOps) (map[string]any, func(io.Writer), error) {
				v, err := ops.Render(ctx, args[0], args[1])
				return v, func(w io.Writer) {
					if written, _ := v["written"].(bool); written {
						fmt.Fprintf(w, "%s regenerated\n", str(v, "path"))
					} else {
						fmt.Fprintf(w, "%s is current\n", str(v, "path"))
					}
				}, err
			})
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newAttemptRepairCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "repair <FD> <SDD>",
		Short: "Remove uncommitted attempt directories and .tmp-* leftovers",
		Long: `Removes only Forgia's own uncommitted files: .tmp-* leftovers, the known files
of an attempt directory without attempt.json and the empty directories. A
committed record is never touched; an unexpected entry is reported as a blocker
and never removed. Running it twice is a no-op.`,
		Args: argsRange(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRecordOp(cmd, func(ctx context.Context, _ *surface, ops mcp.RecordsOps) (map[string]any, func(io.Writer), error) {
				v, err := ops.Repair(ctx, args[0], args[1])
				return v, func(w io.Writer) { repairRecordsText(w, v) }, err
			})
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func repairRecordsText(w io.Writer, v map[string]any) {
	removed, _ := v["removed"].([]any)
	if len(removed) == 0 {
		fmt.Fprintln(w, "nothing to repair")
	}
	for _, r := range removed {
		fmt.Fprintf(w, "removed %v\n", r)
	}
	writeRecordIssues(w, v["blockers"])
}
