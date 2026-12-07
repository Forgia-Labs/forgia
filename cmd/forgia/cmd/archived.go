package cmd

import (
	"context"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
)

const cliArchivedRepair = "forgia archive extract <ref> --to DIR"

// archivedGuard is the not-found hook of the contract and lifecycle commands:
// when the pair of ref is absent and the catalog holds the identity, the command
// fails with precondition_failed (rule archived) before it reads or writes
// anything. It never fails for another reason (the operation reports those).
func archivedGuard(ctx context.Context, s *surface, ref contract.Ref) error {
	asc, err := archiveSchemas()
	if err != nil {
		return nil
	}
	k := archive.Kit{Records: s.kit, Schemas: asc}
	return mcp.ArchivedGuard(ctx, s.store, s.env, archive.NewResolver(s.store, k), ref, cliArchivedRepair)
}
