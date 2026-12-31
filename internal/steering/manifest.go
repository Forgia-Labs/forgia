package steering

import (
	"bytes"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/forgia-labs/forgia/internal/contract"
)

// Scope is one scope a package declares.
type Scope struct{ ID, Title string }

// Document is one guide of a package.
type Document struct {
	ID, Title, Path string
	Phases, Scopes  []string
	SHA256          string
	Size            int64
}

// File is one example file of a package: installed, never resolved.
type File struct {
	Path, SHA256 string
	Size         int64
}

// Manifest is a built steering.json.
type Manifest struct {
	Schema, ID, Version, Title, Description, License string
	Scopes                                           []Scope
	Documents                                        []Document
	Examples                                         []File
}

// files returns every member the manifest lists: documents, then examples.
func (m Manifest) files() []File {
	out := make([]File, 0, len(m.Documents)+len(m.Examples))
	for _, d := range m.Documents {
		out = append(out, File{d.Path, d.SHA256, d.Size})
	}
	return append(out, m.Examples...)
}

func (m Manifest) scopeIDs() map[string]bool {
	out := make(map[string]bool, len(m.Scopes))
	for _, s := range m.Scopes {
		out[s.ID] = true
	}
	return out
}

var (
	idRE      = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	versionRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	segmentRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	sha256RE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	deviceRE  = regexp.MustCompile(`^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)
)

// ValidID reports a package, document or scope identifier.
func ValidID(s string) bool { return len(s) <= 64 && idRE.MatchString(s) }

// ValidVersion reports an exact MAJOR.MINOR.PATCH version.
func ValidVersion(s string) bool { return len(s) <= 32 && versionRE.MatchString(s) }

// compareVersions compares two valid versions part by part, numerically.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range pa {
		// no leading zeros: a longer part is a larger number
		if len(pa[i]) != len(pb[i]) {
			if len(pa[i]) < len(pb[i]) {
				return -1
			}
			return 1
		}
		if c := strings.Compare(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	return 0
}

// ValidPackagePath reports a package-relative member path: at most 200 bytes
// and 8 segments, each segment ASCII, starting with a letter or digit, not
// ending with a dot and not a Windows device name.
func ValidPackagePath(p string) bool {
	if p == "" || len(p) > 200 || !fs.ValidPath(p) {
		return false
	}
	segs := strings.Split(p, "/")
	if len(segs) > 8 {
		return false
	}
	for _, s := range segs {
		if !segmentRE.MatchString(s) || strings.HasSuffix(s, ".") {
			return false
		}
		stem, _, _ := strings.Cut(strings.ToLower(s), ".")
		if deviceRE.MatchString(stem) {
			return false
		}
	}
	return true
}

func validTitle(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 200 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// manifestCheck collects the findings of one manifest.
type manifestCheck struct{ issues []contract.Issue }

func (c *manifestCheck) bad(ptr, format string, args ...any) {
	is := issue("steering_manifest_invalid", ManifestName, format, args...)
	is.Pointer = ptr
	c.issues = append(c.issues, is)
}

// object requires v to be an object whose members are all named in required
// or optional, with every required one present.
func (c *manifestCheck) object(v *contract.Value, ptr string, required []string, optional ...string) bool {
	if v == nil || v.Kind != contract.KindObject {
		c.bad(ptr, "an object is required")
		return false
	}
	known := map[string]bool{}
	for _, k := range append(append([]string{}, required...), optional...) {
		known[k] = true
	}
	ok := true
	for _, m := range v.Members {
		if !known[m.Key] {
			c.bad(ptr+"/"+m.Key, "the member is not part of the schema")
			ok = false
		}
	}
	for _, k := range required {
		if v.Get(k) == nil {
			c.bad(ptr+"/"+k, "the member is required")
			ok = false
		}
	}
	return ok
}

func (c *manifestCheck) str(v *contract.Value, ptr, key string) string {
	m := v.Get(key)
	if m == nil {
		return ""
	}
	if m.Kind != contract.KindString {
		c.bad(ptr+"/"+key, "a string is required")
		return ""
	}
	return m.Str
}

func (c *manifestCheck) list(v *contract.Value, ptr, key string, max int) []*contract.Value {
	m := v.Get(key)
	if m == nil {
		return nil
	}
	if m.Kind != contract.KindArray {
		c.bad(ptr+"/"+key, "an array is required")
		return nil
	}
	if len(m.Items) > max {
		c.bad(ptr+"/"+key, "more than %d entries", max)
		return nil
	}
	return m.Items
}

func (c *manifestCheck) strings(v *contract.Value, ptr, key string, max int) []string {
	out := []string{}
	for i, it := range c.list(v, ptr, key, max) {
		if it.Kind != contract.KindString {
			c.bad(fmt.Sprintf("%s/%s/%d", ptr, key, i), "a string is required")
			continue
		}
		out = append(out, it.Str)
	}
	return out
}

// file reads the path, sha256 and size members of a document or example.
func (c *manifestCheck) file(v *contract.Value, ptr string) File {
	f := File{Path: c.str(v, ptr, "path"), SHA256: c.str(v, ptr, "sha256")}
	if !ValidPackagePath(f.Path) {
		c.bad(ptr+"/path", "the path is not a valid package path")
	}
	if !sha256RE.MatchString(f.SHA256) {
		c.bad(ptr+"/sha256", "a lowercase SHA-256 is required")
	}
	if n := v.Get("size"); n == nil || n.Kind != contract.KindInt || n.Int < 0 || n.Int > MaxMemberBytes {
		c.bad(ptr+"/size", "a size from 0 to %d is required", MaxMemberBytes)
	} else {
		f.Size = n.Int
	}
	return f
}

// ParseManifest reads a built manifest as untrusted input. The bytes must be
// canonical JSON followed by one newline. Any issue means the manifest is not
// used; every issue has the rule steering_manifest_invalid.
func ParseManifest(raw []byte) (Manifest, []contract.Issue) {
	var m Manifest
	c := &manifestCheck{}
	if len(raw) > MaxManifestBytes {
		c.bad("", "the manifest exceeds %d bytes", MaxManifestBytes)
		return m, c.issues
	}
	tree, err := contract.ParseStrict(raw)
	if err != nil {
		c.bad("", "the manifest is not strict JSON (%v)", err)
		return m, c.issues
	}
	if !bytes.Equal(append(tree.Serialize(), '\n'), raw) {
		c.bad("", "the manifest is not canonical JSON followed by one newline")
		return m, c.issues
	}
	if !c.object(tree, "", []string{"schema", "id", "version", "title", "documents"},
		"description", "license", "scopes", "examples", "extensions") {
		return m, c.issues
	}
	m.Schema, m.ID, m.Version = c.str(tree, "", "schema"), c.str(tree, "", "id"), c.str(tree, "", "version")
	m.Title, m.Description, m.License = c.str(tree, "", "title"), c.str(tree, "", "description"), c.str(tree, "", "license")
	if m.Schema != SchemaPackage {
		c.bad("/schema", "the schema is not %s", SchemaPackage)
	}
	if !ValidID(m.ID) {
		c.bad("/id", "the package identifier is not valid")
	}
	if !ValidVersion(m.Version) {
		c.bad("/version", "the version is not MAJOR.MINOR.PATCH")
	}
	if !validTitle(m.Title) {
		c.bad("/title", "a one-line title of at most 200 characters is required")
	}
	if e := tree.Get("extensions"); e != nil && e.Kind != contract.KindObject {
		c.bad("/extensions", "an object is required")
	}

	declared := map[string]bool{}
	for i, v := range c.list(tree, "", "scopes", maxScopes) {
		ptr := fmt.Sprintf("/scopes/%d", i)
		if !c.object(v, ptr, []string{"id", "title"}) {
			continue
		}
		s := Scope{ID: c.str(v, ptr, "id"), Title: c.str(v, ptr, "title")}
		if !ValidID(s.ID) || declared[s.ID] {
			c.bad(ptr+"/id", "the scope identifier is not valid or is repeated")
		}
		if !validTitle(s.Title) {
			c.bad(ptr+"/title", "a one-line title of at most 200 characters is required")
		}
		declared[s.ID] = true
		m.Scopes = append(m.Scopes, s)
	}

	docs := c.list(tree, "", "documents", MaxMembers)
	if len(docs) == 0 && len(c.issues) == 0 {
		c.bad("/documents", "at least one document is required")
	}
	ids := map[string]bool{}
	for i, v := range docs {
		ptr := fmt.Sprintf("/documents/%d", i)
		if !c.object(v, ptr, []string{"id", "title", "path", "phases", "scopes", "sha256", "size"}) {
			continue
		}
		f := c.file(v, ptr)
		d := Document{ID: c.str(v, ptr, "id"), Title: c.str(v, ptr, "title"), Path: f.Path, SHA256: f.SHA256, Size: f.Size,
			Phases: c.strings(v, ptr, "phases", 3), Scopes: c.strings(v, ptr, "scopes", maxScopes)}
		if !ValidID(d.ID) || ids[d.ID] {
			c.bad(ptr+"/id", "the document identifier is not valid or is repeated")
		}
		ids[d.ID] = true
		if !validTitle(d.Title) {
			c.bad(ptr+"/title", "a one-line title of at most 200 characters is required")
		}
		if !strings.HasSuffix(d.Path, ".md") {
			c.bad(ptr+"/path", "a document path ends in .md")
		}
		if !validPhases(d.Phases) {
			c.bad(ptr+"/phases", "the phases are not distinct known phases in canonical order")
		}
		seen := map[string]bool{}
		for _, s := range d.Scopes {
			if !declared[s] || seen[s] {
				c.bad(ptr+"/scopes", "a scope is not declared by the package or is repeated")
			}
			seen[s] = true
		}
		m.Documents = append(m.Documents, d)
	}
	for i, v := range c.list(tree, "", "examples", MaxMembers) {
		ptr := fmt.Sprintf("/examples/%d", i)
		if !c.object(v, ptr, []string{"path", "sha256", "size"}) {
			continue
		}
		m.Examples = append(m.Examples, c.file(v, ptr))
	}

	// Paths are unique without regard to case, and no path is the manifest or
	// lies below another member (a file cannot also be a directory).
	paths := map[string]bool{ManifestName: true}
	for _, f := range m.files() {
		low := strings.ToLower(f.Path)
		if paths[low] {
			c.bad("", "the path %q is listed twice or is reserved", f.Path)
		}
		paths[low] = true
	}
	for _, f := range m.files() {
		low := strings.ToLower(f.Path)
		for i := strings.IndexByte(low, '/'); i >= 0; {
			if paths[low[:i]] {
				c.bad("", "the path %q lies below another member", f.Path)
			}
			next := strings.IndexByte(low[i+1:], '/')
			if next < 0 {
				break
			}
			i += 1 + next
		}
	}
	return m, c.issues
}

// validPhases reports distinct known phases in canonical order.
func validPhases(phases []string) bool {
	for _, p := range phases {
		if strings.Contains(p, ",") {
			return false
		}
	}
	_, ok := contract.ParsePhases(strings.Join(phases, ","))
	return ok
}
