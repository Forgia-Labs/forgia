package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// BundleSHA256 is the digest of the exact bundle bytes: the store revision of
// the future bundle.json.
func BundleSHA256(b []byte) string { return vault.Revision(b) }

// resolveDependency resolves one dependency target of an SDD of feature fd.
// On disk and Finalized: finalized/active; on disk with stored cancelled:
// cancelled/active; on disk otherwise: not-finalized/active; not on disk and
// found in the catalog: its terminal (finalized, cancelled, else
// not-finalized)/archive with the item revision; otherwise missing/none.
func resolveDependency(ctx context.Context, s *vault.Store, env Env, fd, target string) (state, source, itemRev string, err error) {
	d := env.derived()
	ref := Ref{Kind: vault.DocSDD, FD: fd, SDD: target}
	if err := ref.Validate(); err != nil {
		return "missing", "none", "", nil
	}
	dir := ref.Paths().Dir
	if err := s.CheckRead(dir); err != nil {
		return "", "", "", err
	}
	onDisk, err := s.Exists(dir)
	if err != nil {
		return "", "", "", err
	}
	if onDisk {
		fin, err := d.Finalized(fd, target)
		if err != nil {
			return "", "", "", err
		}
		if fin {
			return StatusFinalized, "active", "", nil
		}
		lc, _, _, err := LoadLifecycle(ctx, s, env.Validator, ref)
		if err != nil {
			return "", "", "", err
		}
		if lc != nil && lc.Status == StatusCancelled {
			return StatusCancelled, "active", "", nil
		}
		return "not-finalized", "active", "", nil
	}
	rev, term, ok, err := d.Archived(sddIdentity(fd, target))
	if err != nil {
		return "", "", "", err
	}
	if !ok {
		return "missing", "none", "", nil
	}
	switch term {
	case StatusFinalized, StatusCancelled:
		return term, "archive", rev, nil
	}
	return "not-finalized", "archive", rev, nil
}

func dedupeIssues(is []Issue) []Issue {
	out := is[:0:0]
	for i, v := range is {
		if i == 0 || v != is[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Bundle returns the exact bytes of the forgia.bundle/v1 document of a ready
// SDD: Canonical(doc)+"\n", with no timestamp, Forgia version or host data. It
// refuses with a *PreconditionError listing every blocker, sorted: an SDD that
// is exempt (finalized, archived or terminal) is refused alone with
// not_dispatchable; otherwise pair or schema problems of the SDD or the FD,
// stale pins (pin_stale, fd_stale), permission_widening and other Checks
// errors, the FD not approved bound (fd_not_approved, fd_approval_stale), the
// SDD not stored ready bound to its current revision (sdd_not_ready,
// approval_stale; derived statuses never satisfy this), a missing or corrupt
// lifecycle, and dependency_unresolved for a dependency in state missing.
// contract is the parsed tree of the stored SDD file (extensions survive);
// effective_permissions is Effective(fd, &sdd, policy); guidelines and pins are
// the stored guidelines and inputs; dependencies keep the SDD's order. The
// result is validated against the bundle schema (an over-limit bundle is the bundle_too_large precondition; any other failure is io_error, a bug).
// Read-only.
func Bundle(ctx context.Context, s *vault.Store, env Env, fd, sdd string) ([]byte, error) {
	if err := env.validate(); err != nil {
		return nil, err
	}
	sref := Ref{Kind: vault.DocSDD, FD: fd, SDD: sdd}
	if err := sref.Validate(); err != nil {
		return nil, err
	}
	fref := Ref{Kind: vault.DocFD, FD: fd}
	d := env.derived()
	sp, err := Load(ctx, s, env.Validator, sref)
	if err != nil {
		return nil, err
	}
	if sp.JSON == nil {
		return nil, &PreconditionError{Details: pairProblems(sp)}
	}
	slc, _, sblock, err := lifecycleLoad(ctx, s, env.Validator, sref)
	if err != nil {
		return nil, err
	}
	if slc != nil {
		if sblock = checkHistory(slc, sref); len(sblock) > 0 {
			slc = nil
		}
	}
	exempt, err := exemptFor(sref, slc, d)
	if err != nil {
		return nil, err
	}
	if exempt {
		return nil, &PreconditionError{Details: []Issue{blocker("not_dispatchable", sref.Paths().Lifecycle, "",
			"the SDD is finalized, cancelled or archived and is never dispatched again", "nothing to do")}}
	}
	fp, err := Load(ctx, s, env.Validator, fref)
	if err != nil {
		return nil, err
	}
	blockers := append([]Issue(nil), sblock...)
	ce, err := evaluate(ctx, s, env, sp, fp)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, ce.blockers()...)
	if slc != nil {
		switch {
		case slc.Status != StatusReady:
			blockers = append(blockers, blocker("sdd_not_ready", sref.Paths().Lifecycle, "",
				fmt.Sprintf("the SDD is stored %s: only a ready SDD is exported", slc.Status), "mark the SDD ready"))
		case !bound(slc, sp.ContractRevision):
			blockers = append(blockers, blocker("approval_stale", sref.Paths().Lifecycle, "",
				"the readiness is bound to an older contract revision", "mark the SDD ready again"))
		}
	}
	more, err := parentApproval(ctx, s, env, fp)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, more...)
	var deps []map[string]any
	if sp.SDD != nil {
		for i, dep := range sp.SDD.Dependencies {
			state, source, rev, err := resolveDependency(ctx, s, env, fd, dep.SDD)
			if err != nil {
				return nil, err
			}
			if state == "missing" {
				blockers = append(blockers, blocker("dependency_unresolved", sp.Paths.JSON, fmt.Sprintf("/dependencies/%d/sdd", i),
					fmt.Sprintf("the dependency %s is neither on disk nor archived", dep.SDD), "create the SDD or remove the dependency"))
			}
			item := map[string]any{"sdd": dep.SDD, "requires": dep.Requires, "state": state, "source": source}
			if source == "archive" {
				item["item_revision"] = rev
			}
			deps = append(deps, item)
		}
	}
	if len(blockers) > 0 {
		sortIssueList(blockers)
		return nil, &PreconditionError{Details: dedupeIssues(blockers)}
	}
	if sp.SDD == nil || fp.FD == nil {
		return nil, vault.Errorf(vault.CodeIO, "the bundle inputs are not loaded")
	}
	tree, err := ParseStrict(sp.JSON)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the stored SDD cannot be reread")
	}
	policy, err := s.Policy()
	if err != nil {
		return nil, err
	}
	eff := Effective(fp.FD.Permissions, &sp.SDD.Permissions, policy)
	if deps == nil {
		deps = []map[string]any{}
	}
	doc := map[string]any{
		"schema": SchemaBundle, "fd": fd, "sdd": sdd,
		"contract_revision": sp.ContractRevision, "markdown_sha256": sp.MarkdownRevision,
		"fd_contract_revision": fp.ContractRevision,
		"contract":             json.RawMessage(tree.Serialize()),
		"effective_permissions": map[string]any{
			"write": nonNilStrings(eff.Write), "forbidden": nonNilStrings(eff.Forbidden), "deny_write": nonNilStrings(eff.DenyWrite),
		},
		"guidelines": sp.SDD.Guidelines, "pins": sp.SDD.Inputs, "dependencies": deps,
	}
	c, err := CanonicalOfLimit(doc, MaxBundleDepth)
	if err != nil {
		return nil, bundleCanonicalError(err, sref.Paths().JSON)
	}
	c = append(c, '\n')
	if is := env.Validator.Validate(SchemaBundle, c); len(is) > 0 {
		if err := bundleLimitError(is, sref.Paths().JSON); err != nil {
			return nil, err
		}
		return nil, vault.Errorf(vault.CodeIO, "the computed bundle is invalid (a bug): %s %s", is[0].Pointer, is[0].Message)
	}
	return c, nil
}

// bundleTooLarge is the named precondition of a bundle that exceeds
// MaxBundleBytes or MaxBundleDepth: the stored SDD is too large to export.
func bundleTooLarge(msg, path string) error {
	return &PreconditionError{Details: []Issue{blocker("bundle_too_large", path, "", msg,
		"reduce the size or nesting of the SDD contract (extensions)")}}
}

// bundleCanonicalError maps a canonicalization failure: a depth over
// MaxBundleDepth is the bundle_too_large precondition, anything else io_error.
func bundleCanonicalError(err error, path string) error {
	var pe *ParseError
	if errors.As(err, &pe) && pe.Code == "depth" {
		return bundleTooLarge(fmt.Sprintf("the bundle nesting exceeds depth %d", MaxBundleDepth), path)
	}
	return vault.Errorf(vault.CodeIO, "the bundle cannot be canonicalized: %v", err)
}

// bundleLimitError returns the bundle_too_large precondition when one of the
// bundle schema issues is a size or nesting limit, else nil (a genuine bug,
// reported as io_error by the caller).
func bundleLimitError(is []Issue, path string) error {
	for _, i := range is {
		if i.Rule == "document_too_large" || (i.Rule == "schema" && strings.Contains(i.Message, "nesting exceeds")) ||
			(i.Rule == "json_invalid" && strings.HasPrefix(i.Message, "depth ")) {
			return bundleTooLarge("the bundle exceeds its size or nesting limit ("+i.Message+")", path)
		}
	}
	return nil
}
