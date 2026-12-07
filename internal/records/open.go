package records

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"sort"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Open opens an attempt (attempt_open): it recomputes the bundle, checks every
// guard of FD-012 section 7 and writes, in order, the contract copies,
// bundle.json and attempt.json (the commit marker). A directory without
// attempt.json is incomplete and invisible; a repeated identical Open completes
// it. See the write order table of SDD-004 for the crash states.
func Open(ctx context.Context, tx *vault.Tx, k Kit, r OpenRequest) (*Result, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	if err := validateSDDRef(r.FD, r.SDD); err != nil {
		return nil, err
	}
	if err := ValidateAttemptID(r.Attempt); err != nil {
		return nil, err
	}
	if r.Now.IsZero() {
		return nil, invalid("", "", "now is required: the recording time is taken from the request only")
	}
	payload := map[string]any{"attempt": r.Attempt, "contract_revision": r.ContractRevision, "actor": r.Actor}
	if r.BundleSHA256 != "" {
		payload["bundle_sha256"] = r.BundleSHA256
	}
	if r.Supersedes != "" {
		payload["supersedes"] = r.Supersedes
	}
	raw, err := contract.CanonicalOf(payload)
	if err != nil {
		return nil, invalid("", "", "the request cannot be encoded")
	}
	tree, canon, err := k.Schemas.parsePayload(KindAttempt, raw)
	if err != nil {
		return nil, err
	}
	c := &wctx{ctx: ctx, tx: tx, k: k, fd: r.FD, sdd: r.SDD, attempt: r.Attempt, tree: tree, canon: canon, now: r.Now}
	dir := attemptDir(r.FD, r.SDD, r.Attempt)
	rel := path.Join(dir, fileAttempt)
	if res, done, err := c.existing(KindAttempt, rel); done || err != nil {
		if res != nil {
			fillOpenResult(res)
		}
		return res, err
	}
	if err := scanError(ScanPayload(KindAttempt, tree)); err != nil {
		return nil, err
	}
	if err := c.loadPairs(); err != nil {
		return nil, err
	}
	if c.st, err = strictState(ctx, tx.Store, k.Schemas, r.FD, r.SDD); err != nil {
		return nil, err
	}
	bundle, blockers, err := openGuards(c, r)
	if err != nil {
		return nil, err
	}
	if err := blockersError(blockers); err != nil {
		return nil, err
	}

	// O1: directories (Mkdir creates attempts/, attempts/<id> and contract/).
	if err := tx.Mkdir(ctx, path.Join(dir, dirContract)); err != nil {
		return nil, err
	}
	// O2-O6: contract copies, then bundle.json
	files := []struct {
		name string
		data []byte
	}{
		{dirContract + "/" + r.SDD + ".json", c.sp.JSON},
		{dirContract + "/" + r.SDD + ".md", c.sp.Markdown},
		{dirContract + "/" + r.FD + ".json", c.fp.JSON},
		{dirContract + "/" + r.FD + ".md", c.fp.Markdown},
		{fileBundle, bundle},
	}
	var digests []FileDigest
	for _, f := range files {
		if err := putExact(ctx, tx, path.Join(dir, f.name), f.data); err != nil {
			return nil, err
		}
		digests = append(digests, FileDigest{Path: f.name, SHA256: vault.Revision(f.data)})
	}
	sort.Slice(digests, func(i, j int) bool { return digests[i].Path < digests[j].Path })
	seq := c.st.maxSequence() + 1
	consumed := Consumed{ContractRevision: c.sp.ContractRevision, FDContractRevision: c.fp.ContractRevision,
		BundleSHA256: contract.BundleSHA256(bundle), Files: digests}
	data, err := buildRecord(KindAttempt, r.FD, r.SDD, canon, r.Now, map[string]any{"sequence": seq, "consumed": consumed})
	if err != nil {
		return nil, err
	}
	// O7: the commit marker; O8: the view
	res, err := c.finish(KindAttempt, rel, data)
	if err != nil {
		return nil, err
	}
	fillOpenResult(res)
	return res, nil
}

// fillOpenResult adds sequence and bundle_sha256 of attempt.json to a result.
func fillOpenResult(res *Result) {
	if res.Record == nil {
		return
	}
	switch v := res.Record["sequence"].(type) {
	case int64:
		res.Sequence = int(v)
	}
	if cons, ok := res.Record["consumed"].(map[string]any); ok {
		res.BundleSHA256, _ = cons["bundle_sha256"].(string)
	}
}

// putExact creates rel with data, or accepts an existing file with exactly
// these bytes (completion of an incomplete attempt); other bytes are conflict.
func putExact(ctx context.Context, tx *vault.Tx, rel string, data []byte) error {
	doc, err := tx.ReadFile(ctx, rel, 2<<20)
	switch {
	case err == nil:
		if !bytes.Equal(doc.Data, data) {
			return vault.Errorf(vault.CodeConflict, "an incomplete attempt directory holds a different %s: run forgia attempt repair", path.Base(rel))
		}
		return nil
	case vault.IsNotFound(err):
		_, err := tx.Create(ctx, rel, data)
		return err
	}
	return err
}

// openGuards evaluates every guard of attempt_open and returns the recomputed
// bundle bytes (nil when the bundle is refused) with all blockers.
func openGuards(c *wctx, r OpenRequest) ([]byte, []contract.Issue, error) {
	var out []contract.Issue
	st := c.st
	bundle, err := contract.Bundle(c.ctx, c.tx.Store, c.k.Env, r.FD, r.SDD)
	if err != nil {
		var pe *contract.PreconditionError
		if !asPrecondition(err, &pe) {
			return nil, nil, err
		}
		out = append(out, pe.Details...)
		bundle = nil
	}
	if c.sp != nil && c.sp.JSON != nil && r.ContractRevision != c.sp.ContractRevision {
		out = append(out, issue(RuleContractRevisionStale, c.sp.Paths.JSON, "/contract_revision",
			"contract_revision is not the current contract revision", "read the current contract revision with contract_get and retry"))
	}
	for _, a := range st.Attempts {
		if a.Decision == nil {
			out = append(out, issue(RuleAttemptUndecided, a.Dir, "", fmt.Sprintf("attempt %s has no decision yet: one attempt at a time", a.ID), "decide the open attempt first (attempt_decide)"))
		}
	}
	for _, d := range st.Incomplete {
		if d.ID != r.Attempt {
			out = append(out, issue(RuleAttemptIncomplete, d.Dir, "", fmt.Sprintf("the incomplete attempt directory %s blocks a new open", d.ID), "forgia attempt repair"))
		} else if unknown := unknownEntries(d, r); len(unknown) > 0 {
			out = append(out, issue(RuleAttemptIncomplete, d.Dir+"/"+unknown[0], "", "the incomplete attempt directory holds an entry that is not part of an open", "forgia attempt repair"))
		}
	}
	if c.sp != nil && c.sp.JSON != nil && st.acceptedFor(c.sp.ContractRevision) {
		out = append(out, issue(RuleAlreadyAccepted, sddDir(r.FD, r.SDD), "", "an accepted decision is bound to the current contract revision", "sdd_finalize"))
	}
	if c.sp != nil && c.sp.SDD != nil {
		if max := c.sp.SDD.Limits.MaxAttempts; st.committedCount() >= max {
			out = append(out, issue(RuleMaxAttempts, c.sp.Paths.JSON, "/limits/max_attempts",
				fmt.Sprintf("%d attempts exist and limits.max_attempts is %d", st.committedCount(), max),
				"raise the limit with contract_update and mark the SDD ready again, or cancel the SDD"))
		}
	}
	if latest := st.latest(); latest != nil {
		switch {
		case r.Supersedes == "":
			out = append(out, issue(RuleSupersedesRequired, "", "/supersedes", "supersedes is required once an attempt exists", "supersedes "+latest.ID))
		case r.Supersedes != latest.ID:
			out = append(out, issue(RuleSupersedesMismatch, "", "/supersedes", "supersedes must name the latest attempt, "+latest.ID, "supersedes "+latest.ID))
		}
	} else if r.Supersedes != "" {
		out = append(out, issue(RuleSupersedesMismatch, "", "/supersedes", "the first attempt supersedes nothing", "omit supersedes"))
	}
	if bundle != nil && r.BundleSHA256 != "" && r.BundleSHA256 != contract.BundleSHA256(bundle) {
		out = append(out, issue(RuleBundleMismatch, "", "/bundle_sha256", "bundle_sha256 is not the digest of the recomputed bundle", "export the bundle again with contract_export"))
	}
	return bundle, out, nil
}

// unknownEntries lists the entries of an incomplete directory of the same id
// that an open would not write.
func unknownEntries(d *incompleteDir, r OpenRequest) []string {
	known := map[string]bool{fileBundle: true, dirContract: true}
	var out []string
	for _, e := range d.Entries {
		if known[e.Name] || (tempRe.MatchString(e.Name) && e.Kind == vault.KindFile) {
			continue
		}
		out = append(out, e.Name)
	}
	cknown := map[string]bool{r.SDD + ".json": true, r.SDD + ".md": true, r.FD + ".json": true, r.FD + ".md": true}
	for _, e := range d.ContractEntries {
		if cknown[e.Name] || (tempRe.MatchString(e.Name) && e.Kind == vault.KindFile) {
			continue
		}
		out = append(out, dirContract+"/"+e.Name)
	}
	return out
}

func asPrecondition(err error, target **contract.PreconditionError) bool {
	for err != nil {
		if pe, ok := err.(*contract.PreconditionError); ok {
			*target = pe
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
