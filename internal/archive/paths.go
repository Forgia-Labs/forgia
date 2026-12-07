package archive

import (
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/forgia-labs/forgia/internal/vault"
)

// ValidLogicalPath applies the path rules of decision 1 (rule path_invalid),
// without the case-collision rule: at most 240 bytes, valid UTF-8, none of
// '"', '\', ':' or a control character, fs.ValidPath, segments of at most 255
// bytes and at most MaxDepth segments.
func ValidLogicalPath(p string) error {
	bad := func(why string) error {
		return errf(vault.CodeInvalidInput, "path_invalid", "logical path %q is invalid: %s", p, why)
	}
	switch {
	case p == "":
		return bad("empty")
	case len(p) > MaxLogicalPath:
		return bad("longer than 240 bytes")
	case !utf8.ValidString(p):
		return bad("not valid UTF-8")
	}
	for _, r := range p {
		if r == '"' || r == '\\' || r == ':' || unicode.IsControl(r) {
			return bad("forbidden character")
		}
	}
	if !fs.ValidPath(p) || p == "." {
		return bad("not a clean relative path")
	}
	segs := strings.Split(p, "/")
	if len(segs) > MaxDepth {
		return bad("deeper than 8 segments")
	}
	for _, s := range segs {
		if len(s) > 255 {
			return bad("segment longer than 255 bytes")
		}
	}
	return nil
}

// CheckCaseCollisions refuses two paths that differ only by case
// (strings.ToLower keys; rule path_case_collision).
func CheckCaseCollisions(paths []string) error {
	seen := make(map[string]string, len(paths))
	for _, p := range paths {
		k := strings.ToLower(p)
		if prev, ok := seen[k]; ok && prev != p {
			return errf(vault.CodeInvalidInput, "path_case_collision", "paths %q and %q differ only by case", prev, p)
		}
		seen[k] = p
	}
	return nil
}

// memberName returns "<rev>/<logical>".
func memberName(rev, logical string) string { return rev + "/" + logical }

// splitMember splits a member name into its item revision and logical path
// and validates both (the member name rules of ZIP section 8).
func splitMember(name string) (rev, logical string, err error) {
	bad := func(why string) error {
		return errf(vault.CodeInvalidInput, "zip_name", "member name %q is invalid: %s", name, why)
	}
	if len(name) > MaxMemberName {
		return "", "", bad("longer than 305 bytes")
	}
	if len(name) < 66 || name[64] != '/' || !validRev(name[:64]) {
		return "", "", bad("not <64 lowercase hex>/<logical path>")
	}
	rev, logical = name[:64], name[65:]
	if err := ValidLogicalPath(logical); err != nil {
		return "", "", bad("logical path rejected")
	}
	return rev, logical, nil
}
