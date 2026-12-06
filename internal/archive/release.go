package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/guardrails"
	"github.com/forgia-labs/forgia/internal/vault"
)

var releaseNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ReleaseItem cites one item revision: the identity without @revision and the
// item revision.
type ReleaseItem struct{ Identity, ItemRevision string }

// ReleaseRequest is the input of CreateRelease; Now is the creation time.
type ReleaseRequest struct {
	Name, Summary string
	Items         []ReleaseItem
	Now           time.Time
}

// ReleaseDoc is the mapping of a release index.
type ReleaseDoc struct {
	Release, Summary, CreatedAt string
	Items                       []ReleaseItem
}

// ReleaseResultItem is one cited item with its terminal state.
type ReleaseResultItem struct{ Identity, ItemRevision, Terminal string }

// ReleaseResult is the outcome of CreateRelease. Written is false for an
// identical repeat; ViewWritten reports that the generated view was created or
// replaced by this call.
type ReleaseResult struct {
	Release              ReleaseDoc
	Items                []ReleaseResultItem
	Written, ViewWritten bool
}

type releaseJSON struct {
	Schema    string            `json:"schema"`
	Release   string            `json:"release"`
	Summary   string            `json:"summary"`
	CreatedAt string            `json:"created_at"`
	Items     []releaseItemJSON `json:"items"`
}

type releaseItemJSON struct {
	Identity     string `json:"identity"`
	ItemRevision string `json:"item_revision"`
}

func releaseRel(name string) string     { return releasesDir + "/" + name + ".json" }
func releaseViewRel(name string) string { return releasesDir + "/" + name + ".md" }

func relErr(rule, format string, args ...any) error {
	return errf(vault.CodeInvalidInput, rule, format, args...)
}

// validateRelease applies the field forms and Go rules of a release document.
func validateRelease(d *ReleaseDoc) error {
	if !releaseNameRE.MatchString(d.Release) {
		return relErr("release_name", "the release name must match [a-z0-9][a-z0-9._-]{0,63}")
	}
	if n := len(d.Summary); n < 1 || n > 2048 || strings.TrimSpace(d.Summary) == "" || !utf8.ValidString(d.Summary) {
		return relErr("release_summary", "the summary must be 1 to 2048 bytes of non-blank UTF-8")
	}
	if strings.ContainsRune(d.Summary, 0) {
		return relErr("release_summary", "the summary contains a NUL")
	}
	if !validTime(d.CreatedAt) {
		return relErr("release_time", "created_at is not a canonical UTC time")
	}
	if n := len(d.Items); n < 1 || n > MaxTxnItems {
		return relErr("release_items", "a release cites 1 to %d items", MaxTxnItems)
	}
	for i, it := range d.Items {
		id, err := ParseIdentity(it.Identity)
		if err != nil || id.Revision != "" {
			return relErr("release_items", "item %d has an invalid identity", i)
		}
		if !validRev(it.ItemRevision) {
			return relErr("release_items", "item %d has an invalid item revision", i)
		}
		if i > 0 {
			switch prev := d.Items[i-1].Identity; {
			case prev == it.Identity:
				return relErr("release_duplicate", "identity %s is cited twice", it.Identity)
			case prev > it.Identity:
				return relErr("release_sorted", "items are not sorted by identity")
			}
		}
	}
	return nil
}

func releaseBytes(d ReleaseDoc) ([]byte, error) {
	doc := releaseJSON{Schema: SchemaReleaseIndex, Release: d.Release, Summary: d.Summary, CreatedAt: d.CreatedAt,
		Items: make([]releaseItemJSON, len(d.Items))}
	for i, it := range d.Items {
		doc.Items[i] = releaseItemJSON{it.Identity, it.ItemRevision}
	}
	c, err := contract.CanonicalOf(doc)
	if err != nil {
		return nil, invalid("the release cannot be encoded")
	}
	c = append(c, '\n')
	if len(c) > maxStoredDoc {
		return nil, errf(vault.CodeInvalidInput, "document_too_large", "the release exceeds the %d byte limit", maxStoredDoc)
	}
	return c, nil
}

// ParseRelease validates a stored release index; any defect is release_corrupt.
func ParseRelease(sc *Schemas, name string, b []byte) (*ReleaseDoc, error) {
	rel := releaseRel(name)
	fail := func(err error) error {
		e := errf(vault.CodeConflict, "release_corrupt", "the release index %s is corrupt", rel)
		e.Issues = issuesOf(err, rel)
		e.V.Err = err
		return e
	}
	if err := sc.check(SchemaReleaseIndex, rel, b, "schema"); err != nil {
		return nil, fail(err)
	}
	var d releaseJSON
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fail(err)
	}
	doc := &ReleaseDoc{Release: d.Release, Summary: d.Summary, CreatedAt: d.CreatedAt}
	for _, it := range d.Items {
		doc.Items = append(doc.Items, ReleaseItem{it.Identity, it.ItemRevision})
	}
	if doc.Release != name {
		return nil, fail(relErr("release_name", "the release names %s but the file is %s", doc.Release, name))
	}
	if err := validateRelease(doc); err != nil {
		return nil, fail(err)
	}
	return doc, nil
}

// GetRelease reads and validates releases/<name>.json. It takes no lock.
func GetRelease(ctx context.Context, s *vault.Store, k Kit, name string) (*ReleaseDoc, error) {
	if !releaseNameRE.MatchString(name) {
		return nil, relErr("release_name", "the release name must match [a-z0-9][a-z0-9._-]{0,63}")
	}
	doc, err := s.ReadFile(ctx, releaseRel(name), maxStoredDoc)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, errf(vault.CodeInvalidInput, "release_not_found", "no release named %s", name)
		}
		var ve *vault.Error
		if asVault(err, &ve) && ve.Code == vault.CodeInvalidInput && ve.Err == nil {
			return nil, errf(vault.CodeConflict, "release_corrupt", "the release index exceeds the document limit")
		}
		return nil, err
	}
	return ParseRelease(k.Schemas, name, doc.Data)
}

// releaseView renders the generated Markdown view: a title, the summary as
// blockquote lines (it cannot forge a heading) and the item table.
func releaseView(d ReleaseDoc, terminals map[string]string) []byte {
	var b bytes.Buffer
	b.WriteString("# Release " + d.Release + "\n\n")
	for _, line := range strings.Split(strings.ReplaceAll(d.Summary, "\r\n", "\n"), "\n") {
		b.WriteString("> " + line + "\n")
	}
	b.WriteString("\nCreated: " + d.CreatedAt + "\n\n")
	b.WriteString("| Identity | Item revision | Terminal |\n|---|---|---|\n")
	for _, it := range d.Items {
		b.WriteString("| `" + it.Identity + "` | `" + it.ItemRevision + "` | " + terminals[it.Identity] + " |\n")
	}
	return b.Bytes()
}

// CreateRelease creates a release index (create-once) and its generated view.
// Under the archive lock every cited item is read from the catalog and located
// (pack hashing happens here, before the vault lock); then one short vault lock
// creates the JSON, fires release.after_json, writes the view and fires
// release.after_view. An identical repeat returns the existing release and
// completes a missing view; any other input for an existing name is conflict.
func CreateRelease(ctx context.Context, s *vault.Store, k Kit, req ReleaseRequest) (*ReleaseResult, error) {
	if k.Schemas == nil {
		return nil, invalid("the kit has no archive schemas")
	}
	if _, err := k.limits(); err != nil {
		return nil, err
	}
	if req.Now.IsZero() {
		return nil, invalid("now is required: the creation time is taken from the request only")
	}
	doc := ReleaseDoc{Release: req.Name, Summary: req.Summary, CreatedAt: req.Now.UTC().Truncate(time.Second).Format(time.RFC3339)}
	doc.Items = append(doc.Items, req.Items...)
	sort.SliceStable(doc.Items, func(i, j int) bool { return doc.Items[i].Identity < doc.Items[j].Identity })
	if err := validateRelease(&doc); err != nil {
		return nil, err
	}
	if len(guardrails.ScanText("summary", doc.Summary)) > 0 {
		return nil, errf(vault.CodePolicyDenied, "secret_detected", "the summary matches a secret pattern")
	}
	var res *ReleaseResult
	err := WithArchive(ctx, s, k, func(ctx context.Context) error {
		rs := NewResolver(s, k)
		terminals := map[string]string{}
		res = &ReleaseResult{Release: doc}
		for _, ri := range doc.Items {
			it, err := rs.Item(ctx, ri.Identity+"@"+ri.ItemRevision)
			if err != nil {
				return err
			}
			if _, err := rs.Locate(ctx, it); err != nil {
				return err
			}
			terminals[ri.Identity] = it.Terminal
			res.Items = append(res.Items, ReleaseResultItem{ri.Identity, ri.ItemRevision, it.Terminal})
		}
		return withVault(ctx, s, k, "release.create", func(tx *vault.Tx) error {
			return createReleaseFiles(ctx, tx, k, res, terminals)
		})
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func createReleaseFiles(ctx context.Context, tx *vault.Tx, k Kit, res *ReleaseResult, terminals map[string]string) error {
	doc := res.Release
	rel := releaseRel(doc.Release)
	existing, err := tx.ReadFile(ctx, rel, maxStoredDoc)
	switch {
	case err == nil:
		old, perr := ParseRelease(k.Schemas, doc.Release, existing.Data)
		if perr != nil {
			return perr
		}
		if !sameRelease(*old, doc) {
			return errf(vault.CodeConflict, "release_conflict", "release %s already exists with different content", doc.Release)
		}
		res.Release = *old // the stored created_at stands
		doc = *old
	case vault.IsNotFound(err):
		data, err := releaseBytes(doc)
		if err != nil {
			return err
		}
		if _, err := tx.Create(ctx, rel, data); err != nil {
			return err
		}
		res.Written = true
		if err := k.step("release.after_json"); err != nil {
			return err
		}
	default:
		return err
	}
	view := releaseView(doc, terminals)
	vrel := releaseViewRel(doc.Release)
	cur, err := tx.ReadFile(ctx, vrel, maxStoredDoc)
	switch {
	case err == nil:
		if bytes.Equal(cur.Data, view) {
			return nil
		}
		if _, err := tx.Replace(ctx, vrel, cur.Revision, view); err != nil {
			return err
		}
	case vault.IsNotFound(err):
		if _, err := tx.Create(ctx, vrel, view); err != nil {
			return err
		}
	default:
		return err
	}
	res.ViewWritten = true
	return k.step("release.after_view")
}

func sameRelease(a, b ReleaseDoc) bool {
	if a.Release != b.Release || a.Summary != b.Summary || len(a.Items) != len(b.Items) {
		return false
	}
	for i := range a.Items {
		if a.Items[i] != b.Items[i] {
			return false
		}
	}
	return true
}
