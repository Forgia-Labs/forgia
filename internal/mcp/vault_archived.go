package mcp

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// ArchivedRefusal asks the catalog (through rs.Item only: no pack is read)
// whether an ID that the active lookup did not find is archived. A found item
// is the answer: a *contract.PreconditionError with the rule archived. An
// error with rule item_not_found means "not archived" (nil); any other error is
// returned (fail closed). surfaceRepair names the tool or command that reads
// the item; the revision is appended. Identities tried: fd:ID then
// legacy-fd:ID for an FD, sdd:FD/ID then legacy-fd:FD for an SDD.
func ArchivedRefusal(ctx context.Context, s *vault.Store, rs *archive.Resolver, kind vault.DocKind, fd, id, surfaceRepair string) error {
	var identities []string
	if kind == vault.DocFD {
		identities = []string{"fd:" + id, "legacy-fd:" + id}
	} else {
		identities = []string{"sdd:" + fd + "/" + id}
		// A legacy SDD is archived with its legacy FD; the FD item decides only
		// when the legacy FD file is gone (an unpruned FD is still active).
		if fds, err := vault.ListFDs(ctx, s); err == nil && !vault.IDOccupied(fds, fd) {
			identities = append(identities, "legacy-fd:"+fd)
		}
	}
	for _, identity := range identities {
		if _, err := archive.ParseIdentity(identity); err != nil {
			continue
		}
		it, err := rs.Item(ctx, identity)
		if err != nil {
			if rule, _ := archive.RuleOf(err); rule == "item_not_found" {
				continue
			}
			return ArchiveError(err)
		}
		is := archive.ArchivedIssue(identity, it.Summary())
		is.Repair = strings.ReplaceAll(surfaceRepair, "<ref>", identity+"@"+it.ItemRevision)
		return &contract.PreconditionError{Details: []contract.Issue{is}}
	}
	return nil
}

const mcpArchivedRepair = "read it with archive_get ref=<ref> path=<logical path>; archive_resolve lists the paths"

// archivedRefusal runs ArchivedRefusal with a catalog-only Resolver of its own
// (no pack is read, nothing is shared with the long-lived Resolver).
func (p *VaultProvider) archivedRefusal(ctx context.Context, kind vault.DocKind, fd, id string) error {
	k, err := p.archiveKit()
	if err != nil {
		return err
	}
	return ArchivedRefusal(ctx, p.store, archive.NewResolver(p.store, k), kind, fd, id, mcpArchivedRepair)
}

// archivedAbsent is the not-found hook of the fd_* and sdd_* handlers: when err
// is the handler's own "not found", an archived ID is refused instead. Any other
// error, and nil, pass through.
func (p *VaultProvider) archivedAbsent(ctx context.Context, kind vault.DocKind, fd, id string, err error) error {
	var ve *vault.Error
	if err == nil || !errors.As(err, &ve) || ve.Code != vault.CodeInvalidInput || ve.Err != nil || !strings.HasSuffix(ve.Message, " not found") {
		return err
	}
	if aerr := p.archivedRefusal(ctx, kind, fd, id); aerr != nil {
		return aerr
	}
	return err
}

// ArchivedGuard is the hook of the contract and lifecycle operations: when the
// pair of ref is absent (no file, no pending file, no folder) and no active
// legacy document has the ID, an archived ID is refused. An archived item that
// was not pruned still has its pair and passes (active wins). Failures of the
// active lookup are not this hook's to report: the operation reports them.
func ArchivedGuard(ctx context.Context, s *vault.Store, env contract.Env, rs *archive.Resolver, ref contract.Ref, surfaceRepair string) error {
	pair, err := contract.Load(ctx, s, env.Validator, ref)
	if err != nil || !pair.Absent() {
		return nil
	}
	dir := ref.Paths().Dir
	if s.CheckRead(dir) != nil {
		return nil
	}
	if ok, err := s.Exists(dir); err != nil || ok {
		return nil
	}
	if ref.Kind == vault.DocFD {
		fds, err := vault.ListFDs(ctx, s)
		if err != nil || vault.IDOccupied(fds, ref.FD) {
			return nil
		}
	} else {
		sdds, err := vault.ListSDDs(ctx, s, ref.FD, false)
		if err != nil || vault.IDOccupied(sdds, ref.SDD) {
			return nil
		}
	}
	return ArchivedRefusal(ctx, s, rs, ref.Kind, ref.FD, ref.ID(), surfaceRepair)
}

func (p *VaultProvider) archivedGuard(ctx context.Context, ref contract.Ref) error {
	env, err := p.contractEnv()
	if err != nil {
		return nil
	}
	k, err := p.archiveKit()
	if err != nil {
		return nil
	}
	return ArchivedGuard(ctx, p.store, env, archive.NewResolver(p.store, k), ref, mcpArchivedRepair)
}

// archivedCounts is the extra key of the status tool: nil when the catalog is
// empty; {"error": {rule, message}} when the catalog cannot be counted.
func (p *VaultProvider) archivedCounts(ctx context.Context) map[string]any {
	k, err := p.archiveKit()
	if err == nil {
		var c archive.CatalogCounts
		if c, err = archive.Counts(ctx, p.store, k); err == nil {
			if c.FDs+c.SDDs+c.LegacyFDs == 0 {
				return nil
			}
			return archive.CountsView(c)
		}
	}
	rule, ok := archive.RuleOf(err)
	if !ok {
		rule = "archive_unavailable"
	}
	msg := "the archive catalog cannot be read"
	var ve *vault.Error
	if errors.As(err, &ve) {
		msg = ve.Message
	}
	return map[string]any{"error": map[string]any{"rule": rule, "message": msg}}
}

// archivedPairedSDD is the hook of sdd_update on a paired FD: when the SDD has
// no folder any more and the catalog holds it, the archived refusal replaces
// the paired refusal; otherwise refusal passes through.
func (p *VaultProvider) archivedPairedSDD(ctx context.Context, fd, id string, refusal error) error {
	ids, err := vault.PairedSDDIDs(ctx, p.store, fd)
	if err != nil || slices.Contains(ids, id) {
		return refusal
	}
	if aerr := p.archivedRefusal(ctx, vault.DocSDD, fd, id); aerr != nil {
		return aerr
	}
	return refusal
}
