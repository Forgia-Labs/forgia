package vault

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MaxBodyBytes is the largest Markdown body accepted for authoring.
const MaxBodyBytes = 1 << 20

// DocKind identifies the document family of a Record.
type DocKind string

// Document families.
const (
	DocFD  DocKind = "fd"
	DocSDD DocKind = "sdd"
)

var (
	fdIDPattern  = regexp.MustCompile(`^FD-[A-Za-z0-9]{1,10}$`)
	sddIDPattern = regexp.MustCompile(`^SDD-[A-Za-z0-9]{1,10}$`)
	sddNumber    = regexp.MustCompile(`^SDD-(\d+)`)
	revisionForm = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidateID checks a kind-prefixed identifier with the existing bounded suffix.
func ValidateID(kind DocKind, id string) error {
	re := fdIDPattern
	if kind == DocSDD {
		re = sddIDPattern
	}
	if !re.MatchString(id) {
		return newError(CodeInvalidInput, nil, "invalid %s ID %q", strings.ToUpper(string(kind)), id)
	}
	return nil
}

// ValidateRevision checks the lowercase SHA-256 revision form.
func ValidateRevision(rev string) error {
	if !revisionForm.MatchString(rev) {
		return newError(CodeInvalidInput, nil, "expected_revision must be a lowercase SHA-256 hex digest")
	}
	return nil
}

// ValidateBody enforces the authoring body contract: nonempty UTF-8 Markdown of
// at most 1 MiB whose first significant line is not a frontmatter delimiter.
func ValidateBody(body string) error {
	switch {
	case strings.TrimSpace(body) == "":
		return newError(CodeInvalidInput, nil, "body must not be empty")
	case len(body) > MaxBodyBytes:
		return newError(CodeInvalidInput, nil, "body exceeds 1 MiB")
	case !utf8.ValidString(body):
		return newError(CodeInvalidInput, nil, "body must be valid UTF-8")
	case strings.ContainsRune(body, 0):
		return newError(CodeInvalidInput, nil, "body must not contain NUL")
	}
	significant := strings.TrimLeft(strings.TrimPrefix(body, "\ufeff"), " \t\r\n")
	first, _, _ := strings.Cut(significant, "\n")
	if strings.TrimRight(first, " \t\r") == "---" {
		return newError(CodeInvalidInput, nil, "body must not start with a frontmatter delimiter")
	}
	return nil
}

// ValidateLine checks a single-line metadata string.
func ValidateLine(field, v string, max int) error {
	if strings.TrimSpace(v) == "" {
		return newError(CodeInvalidInput, nil, "%s must not be empty", field)
	}
	if utf8.RuneCountInString(v) > max || !utf8.ValidString(v) {
		return newError(CodeInvalidInput, nil, "%s must be valid UTF-8 of at most %d characters", field, max)
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return newError(CodeInvalidInput, nil, "%s must be a single line without control characters", field)
		}
	}
	return nil
}

// KV is one ordered frontmatter entry. Value is a Go value (string, bool,
// []string, map, ...) encoded by the YAML encoder.
type KV struct {
	Key   string
	Value any
}

type docParts struct {
	open    []byte // optional BOM + opening delimiter line
	yaml    []byte
	closing []byte // closing delimiter line, with its newline
	body    []byte
}

func trimLineEnd(b []byte) []byte { return bytes.TrimRight(b, " \t\r\n") }

// splitDocument locates the frontmatter block without altering any byte.
func splitDocument(data []byte) (docParts, error) {
	bom := 0
	if bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		bom = 3
	}
	nl := bytes.IndexByte(data[bom:], '\n')
	if nl < 0 || string(trimLineEnd(data[bom:bom+nl])) != "---" {
		return docParts{}, newError(CodeInvalidInput, nil, "document has no frontmatter")
	}
	openEnd := bom + nl + 1
	for pos := openEnd; pos < len(data); {
		end := len(data)
		if i := bytes.IndexByte(data[pos:], '\n'); i >= 0 {
			end = pos + i + 1
		}
		if string(trimLineEnd(data[pos:end])) == "---" {
			return docParts{
				open:    data[:openEnd],
				yaml:    data[openEnd:pos],
				closing: data[pos:end],
				body:    data[end:],
			}, nil
		}
		pos = end
	}
	return docParts{}, newError(CodeInvalidInput, nil, "document frontmatter is not closed")
}

// YAML safety limits for untrusted frontmatter.
const (
	maxYAMLDepth = 64
	maxYAMLNodes = 100_000 // total visited nodes including alias expansion
)

// parseMapping decodes YAML into a mapping node, rejecting duplicate keys in
// every mapping at any depth.
func parseMapping(src []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, newError(CodeInvalidInput, err, "frontmatter is not valid YAML")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, newError(CodeInvalidInput, nil, "frontmatter must be a YAML mapping")
	}
	if err := checkDuplicateKeys(doc.Content[0], 0, map[*yaml.Node]bool{}); err != nil {
		return nil, err
	}
	return &doc, nil
}

// checkDuplicateKeys walks every mapping once (anchors are visited once, so
// alias cycles terminate) and rejects non-scalar or repeated keys.
func checkDuplicateKeys(n *yaml.Node, depth int, seenNode map[*yaml.Node]bool) error {
	if depth > maxYAMLDepth {
		return newError(CodeInvalidInput, nil, "frontmatter nesting is too deep")
	}
	if n.Kind == yaml.AliasNode {
		n = n.Alias
		if n == nil {
			return newError(CodeInvalidInput, nil, "frontmatter alias has no anchor")
		}
	}
	if seenNode[n] {
		return nil
	}
	seenNode[n] = true
	if len(seenNode) > maxYAMLNodes {
		return newError(CodeInvalidInput, nil, "frontmatter is too large")
	}
	if n.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				return newError(CodeInvalidInput, nil, "frontmatter keys must be scalars")
			}
			if seen[k.Value] {
				return newError(CodeInvalidInput, nil, "duplicate frontmatter key %q", k.Value)
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if err := checkDuplicateKeys(c, depth+1, seenNode); err != nil {
			return err
		}
	}
	return nil
}

// nodeToValue converts YAML into JSON-safe Go values. Timestamps and unknown
// scalar kinds keep their source spelling; nested data is preserved. Alias
// cycles, excessive depth and excessive alias expansion are rejected.
func nodeToValue(n *yaml.Node) (any, error) {
	budget := maxYAMLNodes
	return convertNode(n, 0, &budget, map[*yaml.Node]bool{})
}

func convertNode(n *yaml.Node, depth int, budget *int, path map[*yaml.Node]bool) (any, error) {
	if depth > maxYAMLDepth {
		return nil, newError(CodeInvalidInput, nil, "frontmatter nesting is too deep")
	}
	if *budget--; *budget < 0 {
		return nil, newError(CodeInvalidInput, nil, "frontmatter alias expansion is too large")
	}
	switch n.Kind {
	case yaml.AliasNode:
		if n.Alias == nil || path[n.Alias] {
			return nil, newError(CodeInvalidInput, nil, "frontmatter contains a cyclic or dangling alias")
		}
		return convertNode(n.Alias, depth+1, budget, path)
	case yaml.DocumentNode:
		if len(n.Content) == 1 {
			return convertNode(n.Content[0], depth+1, budget, path)
		}
		return nil, nil
	case yaml.MappingNode, yaml.SequenceNode:
		path[n] = true
		defer delete(path, n)
		if n.Kind == yaml.SequenceNode {
			out := make([]any, 0, len(n.Content))
			for _, c := range n.Content {
				v, err := convertNode(c, depth+1, budget, path)
				if err != nil {
					return nil, err
				}
				out = append(out, v)
			}
			return out, nil
		}
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			v, err := convertNode(n.Content[i+1], depth+1, budget, path)
			if err != nil {
				return nil, err
			}
			out[n.Content[i].Value] = v
		}
		return out, nil
	}
	switch n.ShortTag() {
	case "!!null":
		return nil, nil
	case "!!bool":
		var b bool
		if n.Decode(&b) == nil {
			return b, nil
		}
	case "!!int":
		var i int64
		if n.Decode(&i) == nil {
			return i, nil
		}
	case "!!float":
		var f float64
		if n.Decode(&f) == nil {
			return f, nil
		}
	}
	return n.Value, nil
}

func mappingGet(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mappingSet(m *yaml.Node, key string, v any) error {
	var val yaml.Node
	if err := val.Encode(v); err != nil {
		return newError(CodeInvalidInput, err, "encode frontmatter field %q", key)
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			val.HeadComment, val.LineComment, val.FootComment =
				m.Content[i+1].HeadComment, m.Content[i+1].LineComment, m.Content[i+1].FootComment
			m.Content[i+1] = &val
			return nil
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &val)
	return nil
}

func encodeNode(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, newError(CodeIO, err, "encode frontmatter")
	}
	if err := enc.Close(); err != nil {
		return nil, newError(CodeIO, err, "encode frontmatter")
	}
	return buf.Bytes(), nil
}

// BuildDocument assembles a new document: frontmatter from kvs, then the body
// bytes exactly as supplied.
func BuildDocument(kvs []KV, body string) ([]byte, error) {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, kv := range kvs {
		if err := mappingSet(m, kv.Key, kv.Value); err != nil {
			return nil, err
		}
	}
	y, err := encodeNode(m)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(y)
	buf.WriteString("---\n")
	buf.WriteString(body)
	return buf.Bytes(), nil
}

// PatchDocument applies metadata fields and/or a new body to stored bytes. A
// body-only change copies the original frontmatter bytes verbatim; a
// metadata-only change copies the original body bytes verbatim. Unknown and
// nested frontmatter data is preserved by editing the parsed mapping in place.
func PatchDocument(data []byte, set []KV, body *string) ([]byte, error) {
	parts, err := splitDocument(data)
	if err != nil {
		return nil, err
	}
	head := bytes.Join([][]byte{parts.open, parts.yaml, parts.closing}, nil)
	if len(set) > 0 {
		doc, err := parseMapping(parts.yaml)
		if err != nil {
			return nil, err
		}
		for _, kv := range set {
			if err := mappingSet(doc.Content[0], kv.Key, kv.Value); err != nil {
				return nil, err
			}
		}
		y, err := encodeNode(doc.Content[0])
		if err != nil {
			return nil, err
		}
		head = bytes.Join([][]byte{parts.open, y, parts.closing}, nil)
	}
	newBody := parts.body
	if body != nil {
		newBody = []byte(*body)
	}
	return append(append([]byte{}, head...), newBody...), nil
}

// ConstitutionMetadata reads the project labels from constitution frontmatter.
// A constitution without frontmatter yields nil labels (legacy vault).
func ConstitutionMetadata(data []byte) (name, lang *string, err error) {
	parts, serr := splitDocument(data)
	if serr != nil {
		if bytes.HasPrefix(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), []byte("---")) {
			return nil, nil, serr
		}
		return nil, nil, nil
	}
	doc, err := parseMapping(parts.yaml)
	if err != nil {
		return nil, nil, err
	}
	get := func(key string) (*string, error) {
		n := mappingGet(doc.Content[0], key)
		if n == nil {
			return nil, nil
		}
		if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" {
			return nil, newError(CodeInvalidInput, nil, "constitution %s must be a string", key)
		}
		v := n.Value
		return &v, nil
	}
	if name, err = get("project_name"); err != nil {
		return nil, nil, err
	}
	if lang, err = get("document_language"); err != nil {
		return nil, nil, err
	}
	return name, lang, nil
}

// Record is a parsed FD or SDD document with its actual path and revision.
type Record struct {
	Kind        DocKind
	ID          string
	FD          string // parent FD directory (SDD only)
	Path        string
	Revision    string
	Format      string // "md" or "yaml"
	Frontmatter map[string]any
	Body        string
	Ambiguous   bool
	Raw         []byte
	Layout      string   // LayoutPaired for a contract pair, "" for legacy
	Flags       []string // derived flags of a paired item; empty for legacy
}

// String returns a frontmatter string field ("" when absent or non-string).
func (r *Record) String(key string) string {
	s, _ := r.Frontmatter[key].(string)
	return s
}

// Reader is the read surface shared by Store and Tx.
type Reader interface {
	ReadFile(ctx context.Context, rel string, max int64) (Document, error)
	ReadDir(ctx context.Context, rel string) ([]DirEntry, error)
}

func loadRecord(kind DocKind, fd string, doc Document) (*Record, error) {
	rec := &Record{Kind: kind, FD: fd, Path: doc.Path, Revision: doc.Revision, Raw: doc.Data}
	switch {
	case strings.HasSuffix(doc.Path, ".yaml") || strings.HasSuffix(doc.Path, ".yml"):
		rec.Format = "yaml"
		node, err := parseMapping(doc.Data)
		if err != nil {
			return nil, corrupt(doc.Path, err)
		}
		meta := mappingGet(node.Content[0], "meta")
		if meta == nil || meta.Kind != yaml.MappingNode {
			return nil, corrupt(doc.Path, nil)
		}
		v, err := nodeToValue(meta)
		if err != nil {
			return nil, corrupt(doc.Path, err)
		}
		rec.Frontmatter, _ = v.(map[string]any)
		rec.Body = string(doc.Data)
	default:
		rec.Format = "md"
		parts, err := splitDocument(doc.Data)
		if err != nil {
			return nil, corrupt(doc.Path, err)
		}
		node, err := parseMapping(parts.yaml)
		if err != nil {
			return nil, corrupt(doc.Path, err)
		}
		v, err := nodeToValue(node.Content[0])
		if err != nil {
			return nil, corrupt(doc.Path, err)
		}
		rec.Frontmatter, _ = v.(map[string]any)
		rec.Body = string(parts.body)
	}
	id, _ := rec.Frontmatter["id"].(string)
	if id == "" {
		return nil, corrupt(doc.Path, nil)
	}
	rec.ID = id
	return rec, nil
}

func corrupt(p string, cause error) error {
	return newError(CodeInvalidInput, cause, "candidate document %s is corrupt or has no valid id", p)
}

func markAmbiguous(recs []*Record) {
	count := make(map[string]int, len(recs))
	for _, r := range recs {
		count[r.ID]++
	}
	for _, r := range recs {
		r.Ambiguous = count[r.ID] > 1
	}
}

// ListFDs reads every FD candidate (FD-*.md excluding threat models). A denied,
// unreadable or corrupt candidate fails the whole listing; none is skipped.
func ListFDs(ctx context.Context, r Reader) ([]*Record, error) {
	dir := VaultDir + "/fd"
	entries, err := r.ReadDir(ctx, dir)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var recs []*Record
	for _, e := range entries {
		n := e.Name
		if !strings.HasPrefix(n, "FD-") || !strings.HasSuffix(n, ".md") || strings.HasSuffix(n, "-threat-model.md") {
			continue
		}
		if e.Kind != KindFile {
			return nil, newError(CodeConflict, nil, "candidate %s is not a regular file", path.Join(dir, n))
		}
		doc, err := r.ReadFile(ctx, path.Join(dir, n), MaxStoredDocumentBytes)
		if err != nil {
			return nil, err
		}
		rec, err := loadRecord(DocFD, "", doc)
		if err != nil {
			return nil, err
		}
		recs = append(recs, rec)
	}
	markAmbiguous(recs)
	return recs, nil
}

// ListSDDs reads every SDD candidate under a parent FD directory. YAML
// candidates fail with unsupported_format when markdownOnly is set (authoring);
// otherwise they are read through the legacy "meta" wrapper.
func ListSDDs(ctx context.Context, r Reader, fdID string, markdownOnly bool) ([]*Record, error) {
	if err := ValidateID(DocFD, fdID); err != nil {
		return nil, err
	}
	dir := VaultDir + "/sdd/" + fdID
	entries, err := r.ReadDir(ctx, dir)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var recs []*Record
	for _, e := range entries {
		n := e.Name
		if strings.HasPrefix(n, "_") || strings.HasPrefix(n, ".") || e.Kind == KindDir {
			continue
		}
		isYAML := strings.HasSuffix(n, ".yaml") || strings.HasSuffix(n, ".yml")
		if !strings.HasPrefix(n, "SDD-") || (!isYAML && !strings.HasSuffix(n, ".md")) {
			continue
		}
		if isYAML && markdownOnly {
			return nil, newError(CodeUnsupportedFormat, nil, "YAML SDD %s is not supported by authoring", path.Join(dir, n))
		}
		if e.Kind != KindFile {
			return nil, newError(CodeConflict, nil, "candidate %s is not a regular file", path.Join(dir, n))
		}
		doc, err := r.ReadFile(ctx, path.Join(dir, n), MaxStoredDocumentBytes)
		if err != nil {
			return nil, err
		}
		rec, err := loadRecord(DocSDD, fdID, doc)
		if err != nil {
			return nil, err
		}
		recs = append(recs, rec)
	}
	markAmbiguous(recs)
	return recs, nil
}

// FindUnique resolves a declared ID among candidates: none is not-found and
// more than one is a conflict; the first match is never chosen.
func FindUnique(recs []*Record, kind DocKind, id string) (*Record, error) {
	var match []*Record
	for _, r := range recs {
		if r.ID == id {
			match = append(match, r)
		}
	}
	switch len(match) {
	case 0:
		return nil, newError(CodeInvalidInput, nil, "%s %s not found", strings.ToUpper(string(kind)), id)
	case 1:
		return match[0], nil
	}
	return nil, newError(CodeConflict, nil, "%d documents declare %s %s; resolve the duplicate identity first", len(match), strings.ToUpper(string(kind)), id)
}

// IDOccupied reports whether an ID is declared by, or is the file stem of, any
// candidate (including slugged names such as FD-006-title.md).
func IDOccupied(recs []*Record, id string) bool {
	for _, r := range recs {
		if r.ID == id {
			return true
		}
		stem := strings.TrimSuffix(path.Base(r.Path), path.Ext(r.Path))
		if stem == id || strings.HasPrefix(stem, id+"-") {
			return true
		}
	}
	return false
}

// NextSDDID returns the next sequential SDD-NNN identifier for a parent.
func NextSDDID(recs []*Record) string {
	max := 0
	for _, r := range recs {
		for _, s := range []string{r.ID, strings.TrimSuffix(path.Base(r.Path), path.Ext(r.Path))} {
			if m := sddNumber.FindStringSubmatch(s); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n > max {
					max = n
				}
			}
		}
	}
	return fmt.Sprintf("SDD-%03d", max+1)
}

// ParseRecord parses stored bytes as an FD or SDD record.
func ParseRecord(kind DocKind, fd string, doc Document) (*Record, error) {
	return loadRecord(kind, fd, doc)
}

// FrontmatterOf returns the parsed frontmatter mapping of a Markdown document.
func FrontmatterOf(data []byte) (map[string]any, error) {
	parts, err := splitDocument(data)
	if err != nil {
		return nil, err
	}
	node, err := parseMapping(parts.yaml)
	if err != nil {
		return nil, err
	}
	v, err := nodeToValue(node.Content[0])
	if err != nil {
		return nil, err
	}
	fm, _ := v.(map[string]any)
	return fm, nil
}
