package archive

import (
	"context"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// VerifyRequest selects the depth: Deep also hashes every pack and every member.
type VerifyRequest struct{ Deep bool }

// VerifyCounts are the counters of a report.
type VerifyCounts struct{ Packs, Indexes, Items, Releases, JournalsUnfinished, Quarantined, Retired int }

// VerifyReport is the result of Verify; Verified is true without error issues.
type VerifyReport struct {
	Verified bool
	Issues   []contract.Issue
	Counts   VerifyCounts
}

// Verify checks the archive read-only under the archive lock (decision 16): a
// run during a transaction waits (or conflicts at the context deadline), so
// the transient state of a running transaction is never reported. An absent
// archive is a clean result and nothing is created.
func Verify(ctx context.Context, s *vault.Store, k Kit, req VerifyRequest) (*VerifyReport, error) {
	return verify(ctx, s, k, req, namedLockSupported())
}

// verify is Verify with the platform capability as an argument (a test runs
// the unlocked path on every platform).
func verify(ctx context.Context, s *vault.Store, k Kit, req VerifyRequest, locked bool) (*VerifyReport, error) {
	if k.Schemas == nil {
		return nil, invalid("the kit has no archive schemas")
	}
	if _, err := k.limits(); err != nil {
		return nil, err
	}
	exists, err := s.Exists(archiveDir)
	if err != nil {
		return nil, err
	}
	if !exists {
		return &VerifyReport{Verified: true, Issues: []contract.Issue{}}, nil
	}
	v := &verifier{s: s, k: k, deep: req.Deep}
	if locked {
		err = WithArchive(ctx, s, k, v.run)
	} else {
		v.add("verify_unlocked", "info", archiveDir, "this platform has no archive lock: the run is not isolated from a transaction", "")
		err = v.run(ctx)
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(v.rep.Issues, func(i, j int) bool {
		a, b := v.rep.Issues[i], v.rep.Issues[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Rule < b.Rule
	})
	v.rep.Verified = !contract.HasErrors(v.rep.Issues)
	return &v.rep, nil
}

type verifier struct {
	s    *vault.Store
	k    Kit
	deep bool
	rep  VerifyReport
}

func (v *verifier) add(rule, severity, path, msg, repair string) {
	v.rep.Issues = append(v.rep.Issues, contract.Issue{Rule: rule, Severity: severity, Path: path, Message: msg, Repair: repair})
}

func (v *verifier) err(rule, path, msg, repair string) {
	v.add(rule, contract.SeverityError, path, msg, repair)
}
func (v *verifier) warn(rule, path, msg, repair string) {
	v.add(rule, contract.SeverityWarning, path, msg, repair)
}

func (v *verifier) list(ctx context.Context, rel string) ([]vault.DirEntry, error) {
	ents, err := v.s.ReadDir(ctx, rel)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return ents, nil
}

func (v *verifier) run(ctx context.Context) error {
	top, err := v.list(ctx, archiveDir)
	if err != nil {
		return err
	}
	known := map[string]bool{"packs": true, "catalog": true, "releases": true, "journal": true, "tmp": true, "quarantine": true, "retired": true}
	for _, e := range top {
		switch {
		case e.Name == ".archive.lock" && e.Kind == vault.KindFile:
		case known[e.Name] && e.Kind == vault.KindDir:
		case isTempName(e.Name):
			v.warn("temp_leftover", archiveDir+"/"+e.Name, "a temporary file in the archive directory", "forgia archive recover")
		default:
			v.warn("unexpected_entry", archiveDir+"/"+e.Name, "the entry does not belong to the archive layout", "")
		}
	}
	unfinished, err := v.journals(ctx)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.packs(ctx); err != nil {
		return err
	}
	if err := v.catalog(ctx); err != nil {
		return err
	}
	if err := v.releases(ctx); err != nil {
		return err
	}
	if err := v.tmp(ctx, unfinished); err != nil {
		return err
	}
	for _, d := range []struct {
		name string
		n    *int
	}{{"quarantine", &v.rep.Counts.Quarantined}, {"retired", &v.rep.Counts.Retired}} {
		ents, err := v.list(ctx, archiveDir+"/"+d.name)
		if err != nil {
			return err
		}
		*d.n = len(ents)
	}
	return nil
}

func (v *verifier) journals(ctx context.Context) (map[string]bool, error) {
	unfinished := map[string]bool{}
	ents, err := v.list(ctx, journalDir)
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		stem, isJSON := strings.CutSuffix(e.Name, ".json")
		rel := journalDir + "/" + e.Name
		switch {
		case isTempName(e.Name):
			v.warn("temp_leftover", rel, "a temporary file of an interrupted journal write", "forgia archive recover")
		case !isJSON || !ValidTxn(stem) || e.Kind != vault.KindFile:
			v.warn("unexpected_entry", rel, "the entry is not a journal", "")
		}
	}
	files, err := ListJournals(ctx, v.s, v.k)
	if err != nil {
		return nil, err
	}
	for _, jf := range files {
		if jf.Journal == nil {
			for _, is := range jf.Issues {
				v.err(is.Rule, jf.Rel, is.Message, "forgia archive recover")
			}
			unfinished[jf.Txn] = true
			continue
		}
		if st := jf.Journal.State; st != "done" && st != "aborted" {
			unfinished[jf.Txn] = true
			v.rep.Counts.JournalsUnfinished++
			v.err("journal_unfinished", jf.Rel, "the transaction is "+st+", not finished", "forgia archive recover")
		}
	}
	return unfinished, nil
}

func (v *verifier) packs(ctx context.Context) error {
	ents, err := v.list(ctx, packsDir)
	if err != nil {
		return err
	}
	zips, idx := map[string]bool{}, map[string]bool{}
	for _, e := range ents {
		rel := packsDir + "/" + e.Name
		if isTempName(e.Name) {
			v.warn("temp_leftover", rel, "a temporary file of an interrupted pack write", "forgia archive recover")
			continue
		}
		if stem, ok := strings.CutSuffix(e.Name, ".zip"); ok && ValidPackName(stem) && e.Kind == vault.KindFile {
			zips[stem] = true
			continue
		}
		if stem, ok := strings.CutSuffix(e.Name, ".index.json"); ok && ValidPackName(stem) && e.Kind == vault.KindFile {
			idx[stem] = true
			continue
		}
		v.warn("unexpected_entry", rel, "the entry is neither a pack nor a pack index", "")
	}
	v.rep.Counts.Packs, v.rep.Counts.Indexes = len(zips), len(idx)
	for name := range zips {
		if !idx[name] {
			v.err("pack_without_index", PackRel(name), "the pack has no index (no commit marker); it is ignored by resolution", "forgia archive recover")
		}
	}
	for name := range idx {
		if !zips[name] {
			v.err("index_without_pack", IndexRel(name), "the index has no pack", "forgia archive recover")
		}
	}
	set, err := LoadIndexes(ctx, v.s, v.k)
	if err != nil {
		return err
	}
	for _, w := range set.Warnings {
		v.err(w.Rule, w.Path, w.Message, w.Repair)
	}
	for _, ix := range set.Indexes {
		if !zips[ix.Pack] {
			continue
		}
		rel := PackRel(ix.Pack)
		h, err := openFile(ctx, v.s, v.k, "verify.pack.size", rel, MaxPackBytes)
		if err != nil {
			if vault.CodeOf(err) == vault.CodeInvalidInput {
				v.err("pack_mismatch", rel, "the pack cannot be opened", "forgia archive recover")
				continue
			}
			return err
		}
		size := h.Size()
		_ = h.Close()
		if size != ix.PackSize {
			v.err("pack_mismatch", rel, "the pack size differs from its index", "forgia archive recover")
			continue
		}
		if !v.deep {
			continue
		}
		if _, err := VerifyPack(ctx, v.s, v.k, rel, PackExpect{SHA256: ix.PackSHA256, Size: ix.PackSize, Members: ix.Members}, v.k.Limits); err != nil {
			rule, ok := RuleOf(err)
			if !ok {
				return err
			}
			v.err(rule, rel, "the pack does not verify against its index", "forgia archive recover")
		}
	}
	return nil
}

func (v *verifier) catalog(ctx context.Context) error {
	items, issues, err := scanCatalog(ctx, v.s, v.k)
	if err != nil {
		return err
	}
	for _, is := range issues {
		v.add(is.Rule, is.Severity, is.Path, is.Message, is.Repair)
	}
	rs := NewResolver(v.s, v.k)
	rs.shallow = !v.deep
	v.rep.Counts.Items = len(items)
	for _, si := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		it := &Item{CatalogItem: si.Item, Rel: si.Rel}
		if _, err := rs.Locate(ctx, it); err != nil {
			if rule, ok := RuleOf(err); ok && rule == "item_unresolved" {
				v.err("item_unresolved", si.Rel, err.Error(), "forgia archive recover")
				continue
			}
			return err
		}
	}
	return nil
}

func (v *verifier) releases(ctx context.Context) error {
	ents, err := v.list(ctx, releasesDir)
	if err != nil {
		return err
	}
	jsons := map[string]bool{}
	for _, e := range ents {
		rel := releasesDir + "/" + e.Name
		if stem, ok := strings.CutSuffix(e.Name, ".json"); ok && releaseNameRE.MatchString(stem) && e.Kind == vault.KindFile {
			jsons[stem] = true
			continue
		}
		if stem, ok := strings.CutSuffix(e.Name, ".md"); ok && releaseNameRE.MatchString(stem) && e.Kind == vault.KindFile {
			continue
		}
		if isTempName(e.Name) {
			v.warn("temp_leftover", rel, "a temporary file of an interrupted release write", "")
			continue
		}
		v.warn("unexpected_entry", rel, "the entry is neither a release index nor its view", "")
	}
	for _, e := range ents {
		if stem, ok := strings.CutSuffix(e.Name, ".md"); ok && releaseNameRE.MatchString(stem) && !jsons[stem] {
			v.warn("unexpected_entry", releasesDir+"/"+e.Name, "a release view without its release index", "")
		}
	}
	names := make([]string, 0, len(jsons))
	for n := range jsons {
		names = append(names, n)
	}
	sort.Strings(names)
	v.rep.Counts.Releases = len(names)
	rs := NewResolver(v.s, v.k)
	rs.shallow = !v.deep
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := releaseRel(name)
		doc, err := GetRelease(ctx, v.s, v.k, name)
		if err != nil {
			rule, ok := RuleOf(err)
			if !ok {
				return err
			}
			v.err(rule, rel, "the release index is not valid", "restore the release index")
			continue
		}
		terminals := map[string]string{}
		resolved := true
		for _, ri := range doc.Items {
			it, err := rs.Item(ctx, ri.Identity+"@"+ri.ItemRevision)
			if err == nil {
				_, err = rs.Locate(ctx, it)
			}
			if err != nil {
				if rule, ok := RuleOf(err); ok {
					v.err("release_item_unresolved", rel, "item "+ri.Identity+"@"+ri.ItemRevision+" does not resolve ("+rule+")", "forgia archive recover")
					resolved = false
					continue
				}
				return err
			}
			terminals[ri.Identity] = it.Terminal
		}
		if !resolved {
			continue
		}
		view, err := v.s.ReadFile(ctx, releaseViewRel(name), maxStoredDoc)
		switch {
		case err == nil && string(view.Data) == string(releaseView(*doc, terminals)):
		case err == nil || vault.IsNotFound(err):
			v.warn("release_view_stale", releaseViewRel(name), "the generated view is missing or does not match the release index", "repeat the identical release create")
		default:
			return err
		}
	}
	return nil
}

// tmp reports tmp/<txn> directories that no unfinished journal accounts for.
func (v *verifier) tmp(ctx context.Context, unfinished map[string]bool) error {
	ents, err := v.list(ctx, tmpDir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if !unfinished[e.Name] {
			v.err("tmp_orphan", tmpDir+"/"+e.Name, "temporary transaction data without an unfinished journal", "forgia archive recover")
		}
	}
	return nil
}
