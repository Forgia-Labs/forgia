package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

var timeRE = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)

// validTime reports whether s is a real UTC time in the canonical form.
func validTime(s string) bool {
	if !timeRE.MatchString(s) {
		return false
	}
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}

// IndexRel returns the project-relative path of a pack index.
func IndexRel(pack string) string { return packsDir + "/" + pack + ".index.json" }

// PackRel returns the project-relative path of a pack.
func PackRel(pack string) string { return packsDir + "/" + pack + ".zip" }

// PackIndex is the immutable index of one pack (the commit marker).
type PackIndex struct {
	Pack, PackSHA256 string
	PackSize         int64
	Txn, CreatedAt   string
	Members          []MemberRef // sorted by Member
}

type memberJSON struct {
	Member      string `json:"member"`
	LogicalPath string `json:"logical_path"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

type indexJSON struct {
	Schema     string       `json:"schema"`
	Pack       string       `json:"pack"`
	PackSHA256 string       `json:"pack_sha256"`
	PackSize   int64        `json:"pack_size"`
	Txn        string       `json:"txn"`
	CreatedAt  string       `json:"created_at"`
	Members    []memberJSON `json:"members"`
}

// NewPackIndex validates the fields, sorts the members and checks uniqueness,
// case collisions and the 2,000 member bound.
func NewPackIndex(pack, packSHA256 string, packSize int64, txn, createdAt string, members []MemberRef) (PackIndex, error) {
	ix := PackIndex{Pack: pack, PackSHA256: packSHA256, PackSize: packSize, Txn: txn, CreatedAt: createdAt,
		Members: append([]MemberRef(nil), members...)}
	sort.Slice(ix.Members, func(i, j int) bool { return ix.Members[i].Member < ix.Members[j].Member })
	if err := validateIndex(ix); err != nil {
		return PackIndex{}, err
	}
	return ix, nil
}

func validateIndex(ix PackIndex) error {
	switch {
	case !ValidPackName(ix.Pack):
		return errf(vault.CodeInvalidInput, "index_pack_name", "pack name %q is invalid", ix.Pack)
	case !validRev(ix.PackSHA256):
		return invalid("pack_sha256 must be 64 lowercase hex characters")
	case ix.PackSize < 1 || ix.PackSize > 1<<53-1:
		return invalid("pack_size is out of range")
	case !ValidTxn(ix.Txn):
		return invalid("txn %q is invalid", ix.Txn)
	case !validTime(ix.CreatedAt):
		return invalid("created_at is not a canonical UTC time")
	case len(ix.Members) < 1:
		return invalid("an index needs at least one member")
	case len(ix.Members) > MaxMembers:
		return errf(vault.CodeInvalidInput, "zip_too_many", "an index holds at most %d members", MaxMembers)
	}
	names := make([]string, len(ix.Members))
	for i, m := range ix.Members {
		if i > 0 && ix.Members[i-1].Member >= m.Member {
			return errf(vault.CodeInvalidInput, "index_sorted", "members are not strictly sorted by member name at %d", i)
		}
		_, logical, err := splitMember(m.Member)
		if err != nil || logical != m.LogicalPath {
			return errf(vault.CodeInvalidInput, "index_member_name", "member %d is not <item revision>/<logical_path>", i)
		}
		if !validRev(m.SHA256) || m.Size < 0 || m.Size > MaxMemberBytes {
			return invalid("member %d has an invalid digest or size", i)
		}
		names[i] = m.Member
	}
	return CheckCaseCollisions(names)
}

// MarshalIndex returns the canonical index document plus a newline, size
// checked against the stored document limit.
func MarshalIndex(ix PackIndex) ([]byte, error) {
	if err := validateIndex(ix); err != nil {
		return nil, err
	}
	doc := indexJSON{Schema: SchemaPackIndex, Pack: ix.Pack, PackSHA256: ix.PackSHA256, PackSize: ix.PackSize,
		Txn: ix.Txn, CreatedAt: ix.CreatedAt, Members: make([]memberJSON, len(ix.Members))}
	for i, m := range ix.Members {
		doc.Members[i] = memberJSON{m.Member, m.LogicalPath, m.SHA256, m.Size}
	}
	c, err := contract.CanonicalOf(doc)
	if err != nil {
		return nil, invalid("the index cannot be encoded")
	}
	c = append(c, '\n')
	if len(c) > maxStoredDoc {
		return nil, errf(vault.CodeInvalidInput, "document_too_large", "the index exceeds the %d byte limit", maxStoredDoc)
	}
	return c, nil
}

// ParseIndex validates b against the schema and the Go rules; name is the
// pack name the file stem promises.
func ParseIndex(sc *Schemas, name string, b []byte) (*PackIndex, error) {
	if err := sc.check(SchemaPackIndex, IndexRel(name), b, "schema"); err != nil {
		return nil, err
	}
	var doc indexJSON
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, errCause(vault.CodeConflict, "json_invalid", err, "the index does not decode")
	}
	if doc.Pack != name {
		return nil, errf(vault.CodeConflict, "index_pack_name", "index names pack %s but the file is %s", doc.Pack, name)
	}
	ix := &PackIndex{Pack: doc.Pack, PackSHA256: doc.PackSHA256, PackSize: doc.PackSize, Txn: doc.Txn,
		CreatedAt: doc.CreatedAt, Members: make([]MemberRef, len(doc.Members))}
	for i, m := range doc.Members {
		ix.Members[i] = MemberRef{Member: m.Member, LogicalPath: m.LogicalPath, SHA256: m.SHA256, Size: m.Size}
	}
	if err := validateIndex(*ix); err != nil {
		return nil, asConflict(err)
	}
	return ix, nil
}

// asConflict reclassifies a validation error of stored data as conflict.
func asConflict(err error) error {
	if e, ok := err.(*Error); ok {
		c := *e
		v := *e.V
		v.Code = vault.CodeConflict
		c.V = &v
		return &c
	}
	return err
}

// CreateIndex publishes the index create-once; identical bytes are accepted,
// different bytes are index_conflict.
func CreateIndex(tx *vault.Tx, ix PackIndex) error {
	data, err := MarshalIndex(ix)
	if err != nil {
		return err
	}
	return createOnce(tx, IndexRel(ix.Pack), data, "index_conflict")
}

// createOnce creates rel; an existing file with identical bytes is success,
// different bytes are a conflict carrying rule.
func createOnce(tx *vault.Tx, rel string, data []byte, rule string) error {
	ctx := context.Background()
	_, err := tx.Create(ctx, rel, data)
	if err == nil {
		return nil
	}
	if vault.CodeOf(err) != vault.CodeConflict {
		return err
	}
	cur, rerr := tx.ReadFile(ctx, rel, maxStoredDoc)
	if rerr != nil {
		return err
	}
	if bytes.Equal(cur.Data, data) {
		return nil
	}
	return errf(vault.CodeConflict, rule, "%s already exists with different content", rel)
}

// IndexHit is one index entry found by digest.
type IndexHit struct {
	Pack   string
	Member MemberRef
}

// IndexSet is the set of valid indexes under packs/.
type IndexSet struct {
	Indexes  []*PackIndex // sorted by Pack
	Warnings []contract.Issue
	byName   map[string]*PackIndex
	byDigest map[string][]IndexHit
}

// Pack returns the index of a pack.
func (is *IndexSet) Pack(name string) (*PackIndex, bool) {
	ix, ok := is.byName[name]
	return ix, ok
}

// Find returns the entries with the digest and size, packs in name order.
func (is *IndexSet) Find(sha256 string, size int64) []IndexHit {
	return is.byDigest[digestKey(sha256, size)]
}

func digestKey(sha string, size int64) string {
	return sha + ":" + itoa64(size)
}

// LoadIndexes reads every index under packs/. A malformed one is skipped with
// warning index_invalid; policy and I/O failures are errors. A missing
// directory is an empty set. It takes no lock.
func LoadIndexes(ctx context.Context, s *vault.Store, k Kit) (*IndexSet, error) {
	set := &IndexSet{byName: map[string]*PackIndex{}, byDigest: map[string][]IndexHit{}}
	entries, err := s.ReadDir(ctx, packsDir)
	if err != nil {
		if vault.IsNotFound(err) {
			return set, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name, ".index.json") || strings.HasPrefix(e.Name, ".") {
			continue
		}
		rel := packsDir + "/" + e.Name
		stem := strings.TrimSuffix(e.Name, ".index.json")
		if e.Kind != vault.KindFile || !ValidPackName(stem) {
			set.Warnings = append(set.Warnings, warning("index_invalid", rel, "index entry is not a regular file named after a pack", "forgia archive recover"))
			continue
		}
		doc, err := s.ReadFile(ctx, rel, maxStoredDoc)
		if err != nil {
			return nil, err
		}
		ix, err := ParseIndex(k.Schemas, stem, doc.Data)
		if err != nil {
			rule, _ := RuleOf(err)
			set.Warnings = append(set.Warnings, warning("index_invalid", rel, "index skipped ("+rule+")", "forgia archive recover"))
			continue
		}
		set.Indexes = append(set.Indexes, ix)
	}
	sort.Slice(set.Indexes, func(i, j int) bool { return set.Indexes[i].Pack < set.Indexes[j].Pack })
	for _, ix := range set.Indexes {
		set.byName[ix.Pack] = ix
		for _, m := range ix.Members {
			key := digestKey(m.SHA256, m.Size)
			set.byDigest[key] = append(set.byDigest[key], IndexHit{Pack: ix.Pack, Member: m})
		}
	}
	return set, nil
}
