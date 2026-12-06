package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	maxReleaseItems     = 2000
	maxItemsFileBytes   = 256 << 10
	maxSummaryFileBytes = 64 << 10
)

func newArchiveReleaseCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "release",
		Short: "Create and show release indexes (named sets of pinned archived item revisions)",
	}
	c.AddCommand(newReleaseCreateCmd(), newReleaseShowCmd())
	return c
}

func newReleaseCreateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "create <name> [identity@revision ...]",
		Short: "Create a release index; items are pinned identity@revision (positional or --items-file)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			f := cmd.Flags()
			name, positional := args[0], args[1:]
			summary, _ := f.GetString("summary")
			summaryFile, _ := f.GetString("summary-file")
			itemsFile, _ := f.GetString("items-file")
			if (summary == "") == (summaryFile == "") {
				return emitError(cmd, asJSON, usageErr("give --summary or --summary-file, not both and not neither"))
			}
			if summaryFile == "-" && itemsFile == "-" {
				return emitError(cmd, asJSON, usageErr("at most one of --summary-file and --items-file may read stdin (-)"))
			}
			if itemsFile != "" && len(positional) > 0 {
				return emitError(cmd, asJSON, usageErr("give items as arguments or with --items-file, not both"))
			}
			if summaryFile != "" {
				b, err := readLimited(cmd.InOrStdin(), summaryFile, maxSummaryFileBytes)
				if err != nil {
					return emitError(cmd, asJSON, err)
				}
				summary = string(b)
			}
			refs := positional
			if itemsFile != "" {
				b, err := readLimited(cmd.InOrStdin(), itemsFile, maxItemsFileBytes)
				if err != nil {
					return emitError(cmd, asJSON, err)
				}
				if err := json.Unmarshal(b, &refs); err != nil {
					return emitError(cmd, asJSON, usageErr("%s must be a JSON array of identity@revision strings", itemsFile))
				}
			}
			if len(refs) > maxReleaseItems {
				return emitError(cmd, asJSON, usageErr("a release names at most %d items", maxReleaseItems))
			}
			items := make([]archive.ReleaseItem, 0, len(refs))
			for _, r := range refs {
				id, err := archive.ParseIdentity(r)
				if err != nil {
					return emitError(cmd, asJSON, err)
				}
				if id.Revision == "" {
					return emitError(cmd, asJSON, usageErr("%s needs @revision (repair: forgia archive resolve %s)", r, r))
				}
				items = append(items, archive.ReleaseItem{Identity: id.Base(), ItemRevision: id.Revision})
			}
			return runArchive(cmd, true, func(ctx context.Context, store *vault.Store, k archive.Kit, now time.Time) (archiveOutcome, error) {
				res, err := archive.CreateRelease(ctx, store, k, archive.ReleaseRequest{Name: name, Summary: summary, Items: items, Now: now})
				if err != nil {
					return archiveOutcome{}, err
				}
				return archiveOutcome{result: archive.ReleaseView(res), text: func(w io.Writer) {
					if res.Written {
						fmt.Fprintf(w, "release %s created with %d item(s)\n", res.Release.Release, len(res.Items))
					} else {
						fmt.Fprintf(w, "release %s already exists with the same content; nothing written\n", res.Release.Release)
					}
				}}, nil
			})
		},
	}
	c.Flags().String("summary", "", "release summary text")
	c.Flags().String("summary-file", "", "read the summary from FILE or - for stdin")
	c.Flags().String("items-file", "", "read the items (JSON array of identity@revision) from FILE or - for stdin")
	lockWaitFlag(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newReleaseShowCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "show <name>",
		Short: "Show a release index: summary and the pinned item revisions",
		Args:  argsRange(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArchive(cmd, false, func(ctx context.Context, store *vault.Store, k archive.Kit, _ time.Time) (archiveOutcome, error) {
				v, err := mcp.ReleaseShowView(ctx, store, k, archive.NewResolver(store, k), args[0])
				if err != nil {
					return archiveOutcome{}, err
				}
				return archiveOutcome{result: v, text: func(w io.Writer) {
					fmt.Fprintf(w, "release %v created %v\n%v\n", v["release"], v["created_at"], v["summary"])
					items, _ := v["items"].([]map[string]any)
					for _, it := range items {
						fmt.Fprintf(w, "  %v@%v %v\n", it["identity"], it["item_revision"], it["terminal"])
					}
				}}, nil
			})
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}
