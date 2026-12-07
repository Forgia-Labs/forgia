package cmd

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

func newLifecycleCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "lifecycle",
		Short: "Show and set the stored lifecycle of paired contracts",
		Long: `The stored lifecycle of a paired contract lives in lifecycle.json: planned,
approved, rejected, abandoned and closed for an FD; planned, ready and cancelled
for an SDD. Derived statuses (in-progress, accepted, finalized, complete) are
computed, never stored.`,
	}
	c.AddCommand(newLifecycleShowCmd(), newLifecycleSetCmd())
	return c
}

// lifecycleText renders the LifecycleView shape as a status block.
func lifecycleText(w io.Writer, v map[string]any) {
	fmt.Fprintf(w, "%s\n", refLabel(v))
	fmt.Fprintf(w, "  status:    %s (stored: %s)\n", statusText(v), str(v, "stored_status"))
	fmt.Fprintf(w, "  bound:     %v\n", v["bound"])
	if rev := str(v, "contract_revision"); rev != "" {
		fmt.Fprintf(w, "  binding:   %s\n", rev)
	}
	fmt.Fprintf(w, "  author:    %s\n", str(v, "author"))
	fmt.Fprintf(w, "  lifecycle: revision %s\n", str(v, "lifecycle_revision"))
	writeIssueLines(w, "issue", v["issues"])
	if hist, _ := v["history"].([]any); len(hist) > 0 {
		fmt.Fprintln(w, "  history:")
		for _, h := range hist {
			m, _ := h.(map[string]any)
			from := "null"
			if f, ok := m["from"].(string); ok {
				from = f
			}
			actor, _ := m["actor"].(map[string]any)
			fmt.Fprintf(w, "    %v  %s -> %v  by %v %v", m["at"], from, m["to"], actor["kind"], actor["name"])
			if r, ok := m["reason"].(string); ok && r != "" {
				fmt.Fprintf(w, "  (%s)", r)
			}
			fmt.Fprintln(w)
		}
	}
}

func newLifecycleShowCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "show <FD> [<SDD>]",
		Short: "Show the stored and effective status, binding and history",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return runOp(cmd, func(ctx context.Context, s *surface, _ mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				if err := archivedGuard(ctx, s, ref); err != nil {
					return nil, nil, err
				}
				v, err := contract.LifecycleView(ctx, s.store, s.env, ref)
				return v, func(w io.Writer) { lifecycleText(w, v) }, err
			})
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newLifecycleSetCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "set <FD> [<SDD>]",
		Short: "Apply one stored lifecycle transition under the expected revision",
		Args:  argsRange(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			f := cmd.Flags()
			ref, err := refFromArgs(args)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			to, _ := f.GetString("to")
			if to == "" {
				return emitError(cmd, asJSON, usageErr("--to is required"))
			}
			expected, _ := f.GetString("expected-revision")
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
			reason, _ := f.GetString("reason")
			name, _ := f.GetString("reviewer")
			kind, _ := f.GetString("reviewer-kind")
			refPath, _ := f.GetString("review-ref")
			if name == "" && (refPath != "" || f.Changed("reviewer-kind")) {
				return emitError(cmd, asJSON, usageErr("--review-ref and --reviewer-kind need --reviewer"))
			}
			if kind != "human" && kind != "agent" && kind != "service" {
				return emitError(cmd, asJSON, usageErr("--reviewer-kind must be human, agent or service"))
			}
			return runOp(cmd, func(ctx context.Context, s *surface, ops mcp.ContractOps) (map[string]any, func(io.Writer), error) {
				if err := archivedGuard(ctx, s, ref); err != nil {
					return nil, nil, err
				}
				var reviewer *contract.Reviewer
				if name != "" {
					reviewer = &contract.Reviewer{Actor: contract.Actor{Kind: kind, Name: name}}
					if refPath != "" {
						sum, err := mcp.HashReviewRef(ctx, s.store, refPath, "")
						if err != nil {
							return nil, nil, err
						}
						reviewer.Ref = &contract.ReviewerRef{Path: refPath, SHA256: sum}
					}
				}
				v, err := ops.SetLifecycle(ctx, ref, to, reason, reviewer, expected, actor)
				return v, func(w io.Writer) { lifecycleText(w, v) }, err
			})
		},
	}
	c.Flags().String("to", "", "target stored status (required)")
	c.Flags().String("expected-revision", "", "current lifecycle.json revision (required)")
	c.Flags().String("reason", "", "reason of the transition")
	c.Flags().String("reviewer", "", "name of the reviewer (an FD approval needs one)")
	c.Flags().String("reviewer-kind", "human", "reviewer kind: human, agent or service")
	c.Flags().String("review-ref", "", "project-relative review record; its SHA-256 is recorded")
	actorFlags(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}
