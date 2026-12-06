package cmd

import (
	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/mcp"
)

func init() {
	rootCmd.AddCommand(newSDDCmd())
}

// newSDDCmd is the group of SDD result commands; it holds only finalize.
func newSDDCmd() *cobra.Command {
	c := &cobra.Command{Use: "sdd", Short: "SDD result commands"}
	c.AddCommand(newPayloadCmd("finalize", "Finalize an SDD whose latest attempt is accepted", mcp.RecordsOps.Finalize,
		"Records finalization.json with the retrospective once the latest attempt is accepted.\nThe actor is inside the payload; there is no --actor flag."))
	return c
}
