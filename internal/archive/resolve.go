package archive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Item is a catalog item with its project-relative path.
type Item struct {
	CatalogItem
	Rel string
}

// Summary maps the item to an ItemSummary (Identity is the base identity).
func (it *Item) Summary() ItemSummary {
	return ItemSummary{Identity: it.Identity, ItemRevision: it.ItemRevision, Terminal: it.Terminal,
		ContractRevision: it.ContractRevision, ArchivedAt: it.ArchivedAt, Sequence: it.Sequence, Files: len(it.Files)}
}

// LocatedFile is a file of an item found in a valid pack.
type LocatedFile struct {
	File
	Pack, Member string
}

// Located is an item whose files were all found in valid packs.
type Located struct {
	Item  *Item
	Files []LocatedFile
}

// ReleaseResolvedItem is one release item with its located files.
type ReleaseResolvedItem struct {
	Identity, ItemRevision string
	Files                  []LocatedFile
}

// ReleaseResolved is a release whose items all resolved.
type ReleaseResolved struct {
	Release string
	Items   []ReleaseResolvedItem
}

// Resolver resolves items through the catalog and the pack indexes. It takes
// neither the vault lock nor the archive lock. It is not safe for concurrent
// use: a caller sharing one Resolver serializes every method call.
type Resolver struct {
	s       *vault.Store
	k       Kit
	ix      *IndexSet
	packOK  map[string]error // per-pack verification cache (nil error: usable)
	warn    []contract.Issue
	warned  map[string]bool
	shallow bool // size-only pack checks (Verify's shallow mode)
	loads   int  // index set loads (a test observes reloads)
}

// NewResolver returns a Resolver over s.
func NewResolver(s *vault.Store, k Kit) *Resolver {
	return &Resolver{s: s, k: k, packOK: map[string]error{}, warned: map[string]bool{}}
}

// Reload drops the index set and the verification cache.
func (r *Resolver) Reload() {
	r.ix = nil
	r.packOK = map[string]error{}
	r.warn = nil
	r.warned = map[string]bool{}
}

// Warnings returns the warnings collected so far (skipped packs and indexes).
func (r *Resolver) Warnings() []contract.Issue { return append([]contract.Issue(nil), r.warn...) }

func (r *Resolver) addWarning(is contract.Issue) {
	key := is.Rule + "|" + is.Path + "|" + is.Message
	if r.warned[key] {
		return
	}
	r.warned[key] = true
	r.warn = append(r.warn, is)
}

func (r *Resolver) indexes(ctx context.Context) (*IndexSet, error) {
	if r.ix != nil {
		return r.ix, nil
	}
	ix, err := LoadIndexes(ctx, r.s, r.k)
	if err != nil {
		return nil, err
	}
	r.loads++
	for _, w := range ix.Warnings {
		r.addWarning(w)
	}
	r.ix = ix
	return ix, nil
}

func notFound(ref string) error {
	return errf(vault.CodeInvalidInput, "item_not_found", "no catalog item matches %s", ref)
}

// Item resolves identity[@revision] to a catalog item; without a revision the
// selection rule applies (finalized wins, then the greatest sequence).
func (r *Resolver) Item(ctx context.Context, ref string) (*Item, error) {
	id, err := ParseIdentity(ref)
	if err != nil {
		return nil, err
	}
	items, err := ReadCatalog(ctx, r.s, r.k, id)
	if err != nil {
		return nil, err
	}
	var pick CatalogItem
	found := false
	if id.Revision == "" {
		pick, found = selectItem(items)
	} else {
		for _, it := range items {
			if it.ItemRevision == id.Revision {
				pick, found = it, true
			}
		}
	}
	if !found {
		return nil, notFound(ref)
	}
	return &Item{CatalogItem: pick, Rel: ItemRel(Identity{Kind: pick.Kind, FD: pick.FD, ID: pick.ID}, pick.ItemRevision)}, nil
}

// usablePack checks a pack once per Resolver (cache): present, size equal to
// the index and (unless shallow) SHA-256 equal; otherwise a warning and false.
func (r *Resolver) usablePack(ctx context.Context, name string, ix *PackIndex) (bool, error) {
	if err, ok := r.packOK[name]; ok {
		return err == nil, nil
	}
	rel := PackRel(name)
	fail := func(rule, msg string) (bool, error) {
		e := errf(vault.CodeConflict, rule, "%s", msg)
		r.packOK[name] = e
		r.addWarning(warning(rule, rel, msg, "forgia archive recover"))
		return false, nil
	}
	h, err := openFile(ctx, r.s, r.k, "resolve.pack.open", rel, MaxPackBytes)
	if err != nil {
		if vault.IsNotFound(err) {
			return fail("pack_missing", "the pack of an index is missing")
		}
		if code := vault.CodeOf(err); code == vault.CodeInvalidInput || code == vault.CodeConflict {
			var ve *vault.Error
			msg := "the pack is not usable"
			if errors.As(err, &ve) {
				msg += ": " + ve.Message
			}
			return fail("pack_mismatch", msg)
		}
		return false, err
	}
	size := h.Size()
	_ = h.Close()
	if size != ix.PackSize {
		return fail("pack_mismatch", fmt.Sprintf("the pack has %d bytes, the index records %d", size, ix.PackSize))
	}
	if !r.shallow {
		res, err := hashFile(ctx, r.s, r.k, "resolve.pack.hash", rel, MaxPackBytes)
		if err != nil {
			if code := vault.CodeOf(err); code == vault.CodeInvalidInput || code == vault.CodeConflict {
				return fail("pack_mismatch", "the pack is not usable")
			}
			return false, err
		}
		if res.SHA256 != ix.PackSHA256 || res.Size != ix.PackSize {
			return fail("pack_mismatch", "the pack SHA-256 differs from the index")
		}
	}
	r.packOK[name] = nil
	return true, nil
}

// Locate finds every file of an item in a valid pack (digest first, the member
// named <item_revision>/<logical_path> preferred, packs in name order). A file
// without a usable candidate makes the item item_unresolved.
func (r *Resolver) Locate(ctx context.Context, it *Item) (*Located, error) {
	set, err := r.indexes(ctx)
	if err != nil {
		return nil, err
	}
	out := &Located{Item: it}
	var missing []string
	for _, f := range it.Files {
		hits := set.Find(f.SHA256, f.Size)
		want := memberName(it.ItemRevision, f.LogicalPath)
		ordered := make([]IndexHit, 0, len(hits))
		for _, h := range hits {
			if h.Member.Member == want {
				ordered = append(ordered, h)
			}
		}
		for _, h := range hits {
			if h.Member.Member != want {
				ordered = append(ordered, h)
			}
		}
		done := false
		for _, h := range ordered {
			ix, _ := set.Pack(h.Pack)
			ok, err := r.usablePack(ctx, h.Pack, ix)
			if err != nil {
				return nil, err
			}
			if ok {
				out.Files = append(out.Files, LocatedFile{File: f, Pack: h.Pack, Member: h.Member.Member})
				done = true
				break
			}
		}
		if !done {
			missing = append(missing, f.LogicalPath)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		e := errf(vault.CodeConflict, "item_unresolved", "%s cannot be resolved: %d file(s) are in no valid pack: %s",
			it.Identity+"@"+it.ItemRevision, len(missing), joinLimited(missing, 10))
		for _, m := range missing {
			e.Issues = append(e.Issues, issue("item_unresolved", ".forgia/"+m, "the file is in no valid pack", "forgia archive recover"))
		}
		return nil, e
	}
	return out, nil
}

func joinLimited(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, ", ")
	}
	return strings.Join(list[:n], ", ") + fmt.Sprintf(" (+%d more)", len(list)-n)
}

func (l *Located) file(logical string) (LocatedFile, bool) {
	for _, f := range l.Files {
		if f.LogicalPath == logical {
			return f, true
		}
	}
	return LocatedFile{}, false
}

// openLocated opens one located file as a digest-checked stream. If the pack
// vanished since Locate, the index set is reloaded and the item is located
// again once; failing that the item is item_unresolved.
func (r *Resolver) openLocated(ctx context.Context, l *Located, logical string) (io.ReadCloser, LocatedFile, error) {
	lf, ok := l.file(logical)
	if !ok {
		return nil, LocatedFile{}, errf(vault.CodeInvalidInput, "path_not_in_item", "%q is not a file of %s", logical, l.Item.Identity)
	}
	if err := r.s.CheckRead(vault.VaultDir + "/" + logical); err != nil {
		return nil, LocatedFile{}, err
	}
	for attempt := 0; ; attempt++ {
		rc, err := OpenPackMember(ctx, r.s, r.k, PackRel(lf.Pack), MemberRef{Member: lf.Member, LogicalPath: lf.LogicalPath, SHA256: lf.SHA256, Size: lf.Size}, r.k.Limits)
		if err == nil {
			return rc, lf, nil
		}
		if !vault.IsNotFound(err) || attempt > 0 {
			if vault.IsNotFound(err) {
				return nil, LocatedFile{}, errf(vault.CodeConflict, "item_unresolved", "%s: the pack of %q vanished", l.Item.Identity, logical)
			}
			return nil, LocatedFile{}, err
		}
		r.Reload()
		nl, lerr := r.Locate(ctx, l.Item)
		if lerr != nil {
			return nil, LocatedFile{}, lerr
		}
		nf, ok := nl.file(logical)
		if !ok {
			return nil, LocatedFile{}, errf(vault.CodeConflict, "item_unresolved", "%s: %q is in no valid pack", l.Item.Identity, logical)
		}
		lf = nf
	}
}

// ReadFile returns the bytes of one file of a located item, digest-checked
// against the catalog, after re-checking the deny policy on the logical path.
func (r *Resolver) ReadFile(ctx context.Context, l *Located, logicalPath string) ([]byte, error) {
	rc, lf, err := r.openLocated(ctx, l, logicalPath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, lf.Size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != lf.Size {
		return nil, errf(vault.CodeConflict, "member_mismatch", "member %q differs from its recorded size", lf.Member)
	}
	return data, nil
}

// releaseLocated reads a release and locates every item (the shared part of
// Release and Extract).
func (r *Resolver) releaseLocated(ctx context.Context, name string) (*ReleaseDoc, []*Located, error) {
	doc, err := GetRelease(ctx, r.s, r.k, name)
	if err != nil {
		return nil, nil, err
	}
	var out []*Located
	for _, ri := range doc.Items {
		it, err := r.Item(ctx, ri.Identity+"@"+ri.ItemRevision)
		if err != nil {
			if rule, _ := RuleOf(err); rule == "item_not_found" {
				return nil, nil, errf(vault.CodeInvalidInput, "item_not_found", "release %s cites %s@%s which is not in the catalog", name, ri.Identity, ri.ItemRevision)
			}
			return nil, nil, err
		}
		l, err := r.Locate(ctx, it)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, l)
	}
	return doc, out, nil
}

// Release reads and validates a release index and resolves every item by
// {identity, item_revision}; one unresolvable item fails the call naming it.
func (r *Resolver) Release(ctx context.Context, name string) (*ReleaseResolved, error) {
	doc, ls, err := r.releaseLocated(ctx, name)
	if err != nil {
		return nil, err
	}
	out := &ReleaseResolved{Release: doc.Release}
	for i, ri := range doc.Items {
		out.Items = append(out.Items, ReleaseResolvedItem{Identity: ri.Identity, ItemRevision: ri.ItemRevision, Files: ls[i].Files})
	}
	return out, nil
}
