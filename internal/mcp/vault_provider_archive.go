package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// archiveWindowMax is the default and maximum window of archive_get: a base64
// window of this size stays under 1 MiB.
const archiveWindowMax = 786432

// maxArchiveRef bounds the ref argument of archive_resolve.
const maxArchiveRef = 400

// archiveState holds what the archive read tools share. The zero value is
// usable. The Resolver is not safe for concurrent use (005A), so every call
// that touches it (Item, Locate, ReadFile, Release, Reload, Warnings) runs
// under mu for its whole duration.
type archiveState struct {
	kitOnce sync.Once
	kit     archive.Kit
	kitErr  error
	trace   func(archive.Event) // test seam: observes lock and hash events

	mu sync.Mutex
	rs *archive.Resolver
}

// archiveKit returns the archive Kit of this provider (built once): the
// records Kit of the provider with the archive schemas.
func (p *VaultProvider) archiveKit() (archive.Kit, error) {
	st := &p.archive
	st.kitOnce.Do(func() {
		env, err := p.env()
		if err != nil {
			st.kitErr = err
			return
		}
		sc, err := p.recordSchemas()
		if err != nil {
			st.kitErr = err
			return
		}
		asc, err := archiveSchemas()
		if err != nil {
			st.kitErr = err
			return
		}
		st.kit = archive.Kit{Records: records.Kit{Env: env, Schemas: sc}, Schemas: asc, Trace: st.trace}
	})
	return st.kit, st.kitErr
}

// archiveResolver returns the long-lived Resolver of the provider and its Kit.
// The caller holds archiveState.mu (see withResolver) for as long as it uses
// the Resolver.
func (p *VaultProvider) archiveResolver(_ context.Context) (*archive.Resolver, archive.Kit, error) {
	k, err := p.archiveKit()
	if err != nil {
		return nil, archive.Kit{}, err
	}
	if p.archive.rs == nil {
		p.archive.rs = archive.NewResolver(p.store, k)
	}
	return p.archive.rs, k, nil
}

// withResolver runs fn with the shared Resolver under the archiveState mutex.
func (p *VaultProvider) withResolver(ctx context.Context, fn func(rs *archive.Resolver, k archive.Kit) error) error {
	p.archive.mu.Lock()
	defer p.archive.mu.Unlock()
	rs, k, err := p.archiveResolver(ctx)
	if err != nil {
		return err
	}
	return fn(rs, k)
}

// archiveTools is the registration seam of the archive read tools (SDD-006);
// ordinary mode only.
func (p *VaultProvider) archiveTools() []ToolDefinition {
	return []ToolDefinition{
		tool("archive_resolve", "Locate an archived item by identity (fd:FD-x, sdd:FD-x/SDD-y, legacy-fd:FD-x), optionally pinned to @item_revision, or every item of a release; lists files with digests, packs and members. Read-only.",
			strictSchema(map[string]any{
				"ref":     prop("string", "Identity with or without @item_revision (at most 400 bytes); exclusive with release"),
				"release": prop("string", "Release name; exclusive with ref"),
			})),
		tool("archive_get", "Read one file of an archived item revision: a digest-verified window of the bytes, after the current read policy was re-checked. Read-only.",
			strictSchema(map[string]any{
				"ref":    prop("string", "Identity pinned to the item revision: identity@item_revision"),
				"path":   prop("string", "Logical path relative to .forgia, for example fd/FD-3fa2/sdd/SDD-001/finalization.json"),
				"offset": map[string]any{"type": "integer", "minimum": 0, "description": "First byte of the window (default 0)"},
				"length": map[string]any{"type": "integer", "minimum": 1, "maximum": archiveWindowMax, "description": "Window size in bytes (default and maximum 786432)"},
			}, "ref", "path")),
		tool("release_get", "Read a release index: its summary and the cited item revisions with their terminal state. Read-only.",
			strictSchema(map[string]any{"name": prop("string", "Release name")}, "name")),
	}
}

// dispatchArchive routes the archive tools (ordinary mode only).
func (p *VaultProvider) dispatchArchive(ctx context.Context, tool string, a args) (result any, handled bool, err error) {
	var fn func(context.Context, args) (any, error)
	switch tool {
	case "archive_resolve":
		fn = p.callArchiveResolve
	case "archive_get":
		fn = p.callArchiveGet
	case "release_get":
		fn = p.callReleaseGet
	default:
		return nil, false, nil
	}
	if p.authoring() {
		return nil, false, nil
	}
	res, err := fn(ctx, a)
	return res, true, ArchiveError(err)
}

// --- shared error mapping ---

// archiveRuleCodes holds the rules whose client code differs from
// precondition_failed. Every other rule is precondition_failed (fail closed,
// CLI exit 1).
var archiveRuleCodes = map[string]vault.ErrorCode{
	"item_not_found":       vault.CodeInvalidInput,
	"release_not_found":    vault.CodeInvalidInput,
	"path_not_in_item":     vault.CodeInvalidInput,
	"path_invalid":         vault.CodeInvalidInput,
	"catalog_conflict":     vault.CodeConflict,
	"index_conflict":       vault.CodeConflict,
	"journal_conflict":     vault.CodeConflict,
	"release_conflict":     vault.CodeConflict,
	"archive_locked":       vault.CodeConflict,
	"secret_detected":      vault.CodePolicyDenied,
	"unsupported_platform": vault.CodeIO,
}

// archiveRepairs holds the repair text of rules whose error carries none.
var archiveRepairs = map[string]string{
	"journal_unfinished": "forgia archive recover",
	"archive_locked":     "wait for it to finish, or run 'forgia archive recover' after a crash",
	"item_unresolved":    "forgia archive recover",
	"item_not_found":     "forgia archive resolve <identity> lists the revision",
}

// ArchiveErrorEnvelope classifies an error produced by the archive library:
// the client code (invalid_input, conflict, policy_denied, io_error, else
// precondition_failed) and the details {rule, path, message, repair}. ok is
// false for an error without a rule (policy, I/O, platform and input errors
// keep their vault classification; the caller falls back to ErrorBody).
func ArchiveErrorEnvelope(err error) (code string, details []contract.Issue, ok bool) {
	if err == nil {
		return "", nil, false
	}
	rule, has := archive.RuleOf(err)
	if !has {
		return "", nil, false
	}
	c, found := archiveRuleCodes[rule]
	if !found {
		c = vault.CodePreconditionFailed
	}
	var ae *archive.Error
	msg := err.Error()
	var ve *vault.Error
	if errors.As(err, &ve) {
		msg = ve.Message
	}
	if errors.As(err, &ae) && len(ae.Issues) > 0 {
		// The inner findings follow the error's own rule; when none of them
		// carries it (catalog_corrupt names schema findings) it leads.
		if !slices.ContainsFunc(ae.Issues, func(i contract.Issue) bool { return i.Rule == rule }) {
			details = append(details, contract.Issue{Rule: rule, Severity: contract.SeverityError, Message: msg, Repair: archiveRepairs[rule]})
		}
		details = append(details, ae.Issues...)
		return string(c), details, true
	}
	if rest, cut := strings.CutPrefix(msg, "no catalog item matches "); cut && rule == "item_not_found" {
		msg = "no archived item for " + rest
	}
	return string(c), []contract.Issue{{Rule: rule, Severity: contract.SeverityError, Message: msg, Repair: archiveRepairs[rule]}}, true
}

// ArchiveError returns err as an error that ErrorBody classifies with the
// archive mapping: a rule-carrying library error becomes an *records.IssueError
// with the mapped code and the rule details; any other error is unchanged.
func ArchiveError(err error) error {
	code, details, ok := ArchiveErrorEnvelope(err)
	if !ok {
		return err
	}
	return &records.IssueError{Code: vault.ErrorCode(code), Details: details}
}

// --- archive_resolve ---

func (p *VaultProvider) callArchiveResolve(ctx context.Context, a args) (any, error) {
	if err := a.only("ref", "release"); err != nil {
		return nil, err
	}
	hasRef, hasRel := a.has("ref"), a.has("release")
	if hasRef == hasRel {
		return nil, invalid("exactly one of ref and release is required")
	}
	if hasRel {
		name, err := a.required("release")
		if err != nil {
			return nil, err
		}
		return p.resolveRelease(ctx, name)
	}
	ref, err := a.required("ref")
	if err != nil {
		return nil, err
	}
	if len(ref) > maxArchiveRef {
		return nil, invalid("ref exceeds %d bytes", maxArchiveRef)
	}
	if _, err := archive.ParseIdentity(ref); err != nil {
		return nil, err
	}
	var out map[string]any
	err = p.withResolver(ctx, func(rs *archive.Resolver, _ archive.Kit) error {
		it, err := rs.Item(ctx, ref)
		if err != nil {
			return err
		}
		l, err := p.locateFresh(ctx, rs, it)
		if err != nil {
			return err
		}
		out = archive.ResolveView(l, rs.Warnings())
		return nil
	})
	return out, ResolveFailure(err)
}

// locateFresh locates an item and makes the answer current for a long-lived
// Resolver: an item archived after the index set was loaded (item_unresolved)
// and a pack retired since (a located pack that no longer exists) each reload
// the index set once. The caller holds the archiveState mutex.
func (p *VaultProvider) locateFresh(ctx context.Context, rs *archive.Resolver, it *archive.Item) (*archive.Located, error) {
	l, err := rs.Locate(ctx, it)
	if rule, _ := archive.RuleOf(err); err != nil && rule == "item_unresolved" {
		rs.Reload()
		return rs.Locate(ctx, it)
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, f := range l.Files {
		if seen[f.Pack] {
			continue
		}
		seen[f.Pack] = true
		if ok, serr := p.store.Exists(archive.PackRel(f.Pack)); serr == nil && !ok {
			rs.Reload()
			return rs.Locate(ctx, it)
		}
	}
	return l, nil
}

func (p *VaultProvider) resolveRelease(ctx context.Context, name string) (any, error) {
	var out map[string]any
	err := p.withResolver(ctx, func(rs *archive.Resolver, _ archive.Kit) error {
		rr, err := rs.Release(ctx, name)
		if err != nil {
			if rule, _ := archive.RuleOf(err); rule == "item_unresolved" {
				rs.Reload()
				rr, err = rs.Release(ctx, name)
			}
		}
		if err != nil {
			return err
		}
		out = ReleaseResolvedView(rr, rs.Warnings())
		return nil
	})
	return out, err
}

// ReleaseResolvedView renders a resolved release (shared by the CLI and the MCP
// tool): {release, items_resolved, items[{identity, item_revision}], warnings[]}.
func ReleaseResolvedView(rr *archive.ReleaseResolved, warnings []contract.Issue) map[string]any {
	items := make([]map[string]any, 0, len(rr.Items))
	for _, it := range rr.Items {
		items = append(items, map[string]any{"identity": it.Identity, "item_revision": it.ItemRevision})
	}
	return map[string]any{"release": rr.Release, "items_resolved": len(rr.Items), "items": items, "warnings": archive.IssuesView(warnings)}
}

// --- archive_get ---

func (p *VaultProvider) callArchiveGet(ctx context.Context, a args) (any, error) {
	if err := a.only("ref", "path", "offset", "length"); err != nil {
		return nil, err
	}
	ref, err := a.required("ref")
	if err != nil {
		return nil, err
	}
	path, err := a.required("path")
	if err != nil {
		return nil, err
	}
	offset, err := windowArg(a, "offset", 0, 0, maxSafeInteger)
	if err != nil {
		return nil, err
	}
	length, err := windowArg(a, "length", archiveWindowMax, 1, archiveWindowMax)
	if err != nil {
		return nil, err
	}
	if len(ref) > maxArchiveRef {
		return nil, invalid("ref exceeds %d bytes", maxArchiveRef)
	}
	id, err := archive.ParseIdentity(ref)
	if err != nil {
		return nil, err
	}
	if id.Revision == "" {
		return nil, invalid("ref must be identity@item_revision; archive_resolve returns the revision")
	}
	if err := archive.ValidLogicalPath(path); err != nil {
		return nil, err
	}
	var out map[string]any
	err = p.withResolver(ctx, func(rs *archive.Resolver, _ archive.Kit) error {
		it, err := rs.Item(ctx, ref)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(it.Files, func(f archive.File) bool { return f.LogicalPath == path }) {
			return invalid("path is not a member of the item")
		}
		l, err := p.locateFresh(ctx, rs, it)
		if err != nil {
			return err
		}
		data, err := rs.ReadFile(ctx, l, path)
		if err != nil {
			return err
		}
		var lf archive.LocatedFile
		for _, f := range l.Files {
			if f.LogicalPath == path {
				lf = f
			}
		}
		out = archiveWindow(it, lf, data, offset, length)
		return nil
	})
	return out, err
}

// windowArg reads an optional integer argument within [lo, hi].
func windowArg(a args, key string, def, lo, hi int64) (int64, error) {
	raw, ok := a.m[key]
	if !ok {
		return def, nil
	}
	var v float64
	switch x := raw.(type) {
	case float64:
		v = x
	case int:
		v = float64(x)
	case int64:
		v = float64(x)
	default:
		return 0, invalid("%s must be an integer", key)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || math.Abs(v) > maxSafeInteger {
		return 0, invalid("%s must be an integer", key)
	}
	if v < float64(lo) || v > float64(hi) {
		return 0, invalid("%s must be between %d and %d", key, lo, hi)
	}
	return int64(v), nil
}

// archiveWindow builds the archive_get result for the window [offset,
// offset+length) of the verified bytes of one file.
func archiveWindow(it *archive.Item, lf archive.LocatedFile, data []byte, offset, length int64) map[string]any {
	size := int64(len(data))
	var win []byte
	if offset < size {
		end := min(offset+length, size)
		win = data[offset:end]
	}
	enc, content := "utf-8", string(win)
	if !utf8.Valid(win) || slices.Contains(win, 0) {
		enc, content = "base64", base64.StdEncoding.EncodeToString(win)
	}
	return map[string]any{"identity": it.Identity, "item_revision": it.ItemRevision, "path": lf.LogicalPath,
		"size": lf.Size, "sha256": lf.SHA256, "pack": lf.Pack, "member": lf.Member,
		"offset": offset, "length": int64(len(win)), "truncated": offset+int64(len(win)) < size,
		"encoding": enc, "content": content, "digest_verified": true}
}

// --- release_get ---

func (p *VaultProvider) callReleaseGet(ctx context.Context, a args) (any, error) {
	if err := a.only("name"); err != nil {
		return nil, err
	}
	name, err := a.required("name")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = p.withResolver(ctx, func(rs *archive.Resolver, k archive.Kit) error {
		var rerr error
		out, rerr = ReleaseShowView(ctx, p.store, k, rs, name)
		return rerr
	})
	return out, err
}

// ReleaseShowView reads a release index and renders it as the ReleaseView of a
// read (written and view_written false); the terminal state of every cited item
// comes from the catalog. The caller serializes use of rs.
func ReleaseShowView(ctx context.Context, s *vault.Store, k archive.Kit, rs *archive.Resolver, name string) (map[string]any, error) {
	doc, err := archive.GetRelease(ctx, s, k, name)
	if err != nil {
		return nil, err
	}
	res := &archive.ReleaseResult{Release: *doc}
	for _, ri := range doc.Items {
		it, err := rs.Item(ctx, ri.Identity+"@"+ri.ItemRevision)
		if err != nil {
			return nil, err
		}
		res.Items = append(res.Items, archive.ReleaseResultItem{Identity: ri.Identity, ItemRevision: ri.ItemRevision, Terminal: it.Terminal})
	}
	return archive.ReleaseView(res), nil
}

// resolveNotFoundRepair is the repair of item_not_found when the failing command
// is itself resolve (the shared repair would send the caller back to resolve).
const resolveNotFoundRepair = "check the identity and revision; an item is archived once 'forgia archive pack' completed (after an interrupted pack run 'forgia archive recover')"

// ResolveFailure returns err with a repair that is not circular when it is an
// item_not_found of a resolve command; any other error is unchanged.
func ResolveFailure(err error) error {
	code, details, ok := ArchiveErrorEnvelope(err)
	if !ok || len(details) == 0 || details[0].Rule != "item_not_found" {
		return err
	}
	details[0].Repair = resolveNotFoundRepair
	return &records.IssueError{Code: vault.ErrorCode(code), Details: details}
}
