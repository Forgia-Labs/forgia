package contract

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/forgia-labs/forgia/internal/guardrails"
)

// Pattern limits (decision 2): they bound the coverage DP and the brute-force
// universe of the tests.
const (
	maxPatternBytes    = 256
	maxPatternSegments = 16
)

// SegKind is the kind of one pattern segment.
type SegKind int

// Segment kinds.
const (
	SegLiteral SegKind = iota // text
	SegStar                   // *
	SegSuffix                 // *<suffix>
	SegDouble                 // **
)

// Segment is one segment of a pattern. Text is the literal or the suffix.
type Segment struct {
	Kind SegKind
	Text string
}

// Pattern is a parsed contract permission pattern: root-relative and
// "/"-separated. A segment is a literal, "*" (one or more characters other
// than "/"), "*<suffix>" (a segment that ends with the suffix and is strictly
// longer than it) or "**" (zero or more whole segments).
type Pattern struct {
	Raw  string
	Segs []Segment
}

// PatternError is a refused pattern. Reason is one of: empty, absolute,
// backslash, empty_segment, dot_segment, dotdot, forbidden_char, bad_star,
// too_long, too_many_segments, invalid_utf8.
type PatternError struct{ Pattern, Reason string }

func (e *PatternError) Error() string {
	return fmt.Sprintf("invalid permission pattern %q: %s", e.Pattern, e.Reason)
}

func perr(s, reason string) error { return &PatternError{Pattern: s, Reason: reason} }

// ParsePattern parses a permission pattern. See Pattern for the grammar.
// Literals and suffixes are non-empty and contain none of ? [ ] { } \ or /, no
// NUL or control characters. At most 256 bytes and 16 segments. "." and ".."
// segments, a leading or trailing "/" and empty segments are refused; "a*b",
// "**x", "***" and "*a*" are bad_star.
func ParsePattern(s string) (Pattern, error) {
	switch {
	case s == "":
		return Pattern{}, perr(s, "empty")
	case len(s) > maxPatternBytes:
		return Pattern{}, perr(s, "too_long")
	case !utf8.ValidString(s):
		return Pattern{}, perr(s, "invalid_utf8")
	case strings.Contains(s, `\`):
		return Pattern{}, perr(s, "backslash")
	case s[0] == '/':
		return Pattern{}, perr(s, "absolute")
	}
	parts := strings.Split(s, "/")
	if len(parts) > maxPatternSegments {
		return Pattern{}, perr(s, "too_many_segments")
	}
	segs := make([]Segment, len(parts))
	for i, part := range parts {
		switch part {
		case "":
			return Pattern{}, perr(s, "empty_segment")
		case ".":
			return Pattern{}, perr(s, "dot_segment")
		case "..":
			return Pattern{}, perr(s, "dotdot")
		}
		for _, r := range part {
			if unicode.IsControl(r) || strings.ContainsRune("?[]{}", r) {
				return Pattern{}, perr(s, "forbidden_char")
			}
		}
		switch {
		case part == "*":
			segs[i] = Segment{Kind: SegStar}
		case part == "**":
			segs[i] = Segment{Kind: SegDouble}
		case part[0] == '*' && !strings.Contains(part[1:], "*"):
			segs[i] = Segment{Kind: SegSuffix, Text: part[1:]}
		case strings.Contains(part, "*"):
			return Pattern{}, perr(s, "bad_star")
		default:
			segs[i] = Segment{Kind: SegLiteral, Text: part}
		}
	}
	return Pattern{Raw: s, Segs: segs}, nil
}

// Literal reports whether every segment is a literal.
func (p Pattern) Literal() bool {
	for _, s := range p.Segs {
		if s.Kind != SegLiteral {
			return false
		}
	}
	return len(p.Segs) > 0
}

func (p Pattern) hasDouble() bool {
	for _, s := range p.Segs {
		if s.Kind == SegDouble {
			return true
		}
	}
	return false
}

// validPath reports whether path is "" or a "/"-separated concrete path with
// no empty, "." or ".." segment, no leading "/" and no backslash. Anything else
// is not a concrete root-relative path and matches nothing, so a caller that
// did not normalize cannot step around a Forbidden pattern.
func validPath(path string) bool {
	if path == "" {
		return true
	}
	if strings.IndexByte(path, '\\') >= 0 {
		return false
	}
	for start := 0; ; {
		end := strings.IndexByte(path[start:], '/')
		var seg string
		if end < 0 {
			seg = path[start:]
		} else {
			seg = path[start : start+end]
		}
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		if end < 0 {
			return true
		}
		start += end + 1
	}
}

func segMatch(s Segment, name string) bool {
	switch s.Kind {
	case SegLiteral:
		return name == s.Text
	case SegStar:
		return name != ""
	case SegSuffix:
		return len(name) > len(s.Text) && strings.HasSuffix(name, s.Text)
	}
	return false
}

// Match reports whether path matches the pattern. A path is a "/"-separated
// string without empty, "." or ".." segments, leading "/" or backslash; the
// empty string is the root. Any other path matches nothing. Linear time with the usual one-star
// backtracking: "**" matches zero or more whole segments. It does not
// allocate.
func (p Pattern) Match(path string) bool {
	if !validPath(path) {
		return false
	}
	end := len(path) + 1 // offset meaning "no segment left"
	next := func(j int) int {
		if k := strings.IndexByte(path[j:], '/'); k >= 0 {
			return j + k + 1
		}
		return end
	}
	seg := func(j int) string {
		if k := strings.IndexByte(path[j:], '/'); k >= 0 {
			return path[j : j+k]
		}
		return path[j:]
	}
	j := 0
	if path == "" {
		j = end
	}
	i := 0
	starI, starJ := -1, 0
	for j != end {
		switch {
		case i < len(p.Segs) && p.Segs[i].Kind == SegDouble:
			starI, starJ = i, j
			i++
		case i < len(p.Segs) && segMatch(p.Segs[i], seg(j)):
			i++
			j = next(j)
		case starI >= 0:
			starJ = next(starJ)
			j = starJ
			i = starI + 1
		default:
			return false
		}
	}
	for i < len(p.Segs) && p.Segs[i].Kind == SegDouble {
		i++
	}
	return i == len(p.Segs)
}

// mutation switches off one rule of the coverage DP; tests use it to prove the
// property suite kills every wrong implementation. Production passes nil.
type mutation struct {
	never, always    bool
	suffixEqual      bool // *s covers the literal s
	noDoubleZero     bool // parent ** never matches zero segments
	starCoversDouble bool // parent * covers child **
	suffixCoversStar bool // *s covers *
}

// segCovers reports whether the language of parent segment a includes that of
// child segment b (neither is "**"), apart from mutation switches.
func segCovers(a, b Segment, m *mutation) bool {
	switch a.Kind {
	case SegLiteral:
		return b.Kind == SegLiteral && a.Text == b.Text
	case SegStar:
		return b.Kind == SegLiteral || b.Kind == SegStar || b.Kind == SegSuffix
	case SegSuffix:
		switch b.Kind {
		case SegLiteral:
			if m != nil && m.suffixEqual {
				return strings.HasSuffix(b.Text, a.Text)
			}
			return len(b.Text) > len(a.Text) && strings.HasSuffix(b.Text, a.Text)
		case SegSuffix:
			return strings.HasSuffix(b.Text, a.Text)
		case SegStar:
			return m != nil && m.suffixCoversStar
		}
	}
	return false
}

// Covers reports whether every path matched by child is matched by parent. It
// is a memoized dynamic program over (parent segment, child segment): the rule
// is sound (true implies inclusion) and complete for fixed-length parents and
// literal children. Anything not proven is not covered. It does not claim
// coverage by a union of parents, nor children with "**" under a parent with
// "**" when the child's "**" matching zero segments is what makes the
// inclusion true (class child_double_zero, for example "*/**" under "**/*").
func Covers(parent, child Pattern) bool { return coverDP(parent.Segs, child.Segs, nil) }

func coverDP(P, C []Segment, m *mutation) bool {
	if m != nil {
		if m.never {
			return false
		}
		if m.always {
			return true
		}
	}
	n, k := len(P), len(C)
	memo := make([]int8, (n+1)*(k+1)) // 0 unknown, 1 true, 2 false
	var cover func(i, j int) bool
	cover = func(i, j int) bool {
		idx := i*(k+1) + j
		if memo[idx] != 0 {
			return memo[idx] == 1
		}
		r := coverStep(P, C, i, j, m, cover)
		if r {
			memo[idx] = 1
		} else {
			memo[idx] = 2
		}
		return r
	}
	return cover(0, 0)
}

func coverStep(P, C []Segment, i, j int, m *mutation, cover func(i, j int) bool) bool {
	if i == len(P) {
		return j == len(C)
	}
	if P[i].Kind == SegDouble {
		if !(m != nil && m.noDoubleZero) && cover(i+1, j) {
			return true
		}
		return j < len(C) && cover(i, j+1)
	}
	if j == len(C) {
		return false
	}
	if C[j].Kind == SegDouble {
		return m != nil && m.starCoversDouble && P[i].Kind == SegStar && cover(i+1, j+1)
	}
	return segCovers(P[i], C[j], m) && cover(i+1, j+1)
}

// EffectivePermissions is the permission view of one contract: Write and
// Forbidden are sorted and de-duplicated; DenyWrite is a copy of the vault's
// write deny policy in policy order.
type EffectivePermissions struct{ Write, Forbidden, DenyWrite []string }

func sortedUnique(in ...[]string) []string {
	out := []string{}
	for _, l := range in {
		out = append(out, l...)
	}
	sort.Strings(out)
	w := 0
	for i, s := range out {
		if i == 0 || s != out[i-1] {
			out[w] = s
			w++
		}
	}
	return out[:w]
}

// Effective computes the effective permissions. It is list based, not set
// arithmetic. With sdd nil (FD level) Write and Forbidden are the FD lists.
// For an SDD, Write is its own list and Forbidden is the union of its own and
// the FD forbidden lists, so inheritance is automatic. g may be nil (no deny
// policy). Nothing is read from the vault.
func Effective(fd Permissions, sdd *Permissions, g *guardrails.Guardrails) EffectivePermissions {
	var e EffectivePermissions
	if sdd == nil {
		e.Write, e.Forbidden = sortedUnique(fd.Write), sortedUnique(fd.Forbidden)
	} else {
		e.Write, e.Forbidden = sortedUnique(sdd.Write), sortedUnique(fd.Forbidden, sdd.Forbidden)
	}
	e.DenyWrite = []string{}
	if g != nil {
		e.DenyWrite = append(e.DenyWrite, g.Write.Patterns...)
	}
	return e
}

// Allows reports whether a write to path is within the permissions: some Write
// pattern matches, no Forbidden pattern matches (forbidden always wins) and the
// deny policy g (nil for none) does not deny the path. A Write pattern that
// does not parse grants nothing; a Forbidden pattern that does not parse
// forbids everything (fail closed). A path with an empty, "." or ".." segment,
// a leading "/" or a backslash is refused outright (no caller normalization is
// assumed). Coverage proofs never use the deny matcher.
func (e EffectivePermissions) Allows(ctx context.Context, g *guardrails.Guardrails, path string) bool {
	if !validPath(path) {
		return false
	}
	for _, f := range e.Forbidden {
		p, err := ParsePattern(f)
		if err != nil || p.Match(path) {
			return false
		}
	}
	granted := false
	for _, w := range e.Write {
		if p, err := ParsePattern(w); err == nil && p.Match(path) {
			granted = true
			break
		}
	}
	if !granted {
		return false
	}
	return g == nil || len(g.CheckWritePaths(ctx, []string{path})) == 0
}

func patternIssue(path, ptr string, who string, err error) Issue {
	reason := "invalid"
	if pe, ok := err.(*PatternError); ok {
		reason = pe.Reason
	}
	return Issue{Rule: "permission_pattern_invalid", Severity: SeverityError, Path: path, Pointer: ptr,
		Message: fmt.Sprintf("%s pattern %q is not valid: %s", who, shorten(patternRaw(err), 64), reason),
		Repair:  "use a root-relative pattern of literals, *, *suffix and ** segments"}
}

func patternRaw(err error) string {
	if pe, ok := err.(*PatternError); ok {
		return pe.Pattern
	}
	return ""
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// narrowing implements CheckNarrowing with the JSON paths of the two documents
// put on the issues.
func narrowing(fd, sdd Permissions, fdPath, sddPath string) []Issue {
	var out []Issue
	var fdWrite []Pattern
	for i, s := range fd.Write {
		p, err := ParsePattern(s)
		if err != nil {
			out = append(out, patternIssue(fdPath, fmt.Sprintf("/permissions/write/%d", i), "parent FD write", err))
			continue
		}
		fdWrite = append(fdWrite, p)
	}
	for i, s := range fd.Forbidden {
		if _, err := ParsePattern(s); err != nil {
			out = append(out, patternIssue(fdPath, fmt.Sprintf("/permissions/forbidden/%d", i), "parent FD forbidden", err))
		}
	}
	for i, s := range sdd.Forbidden {
		if _, err := ParsePattern(s); err != nil {
			out = append(out, patternIssue(sddPath, fmt.Sprintf("/permissions/forbidden/%d", i), "SDD forbidden", err))
		}
	}
	for i, s := range sdd.Write {
		ptr := fmt.Sprintf("/permissions/write/%d", i)
		p, err := ParsePattern(s)
		if err != nil {
			out = append(out, patternIssue(sddPath, ptr, "SDD write", err))
			continue
		}
		covered := false
		for _, f := range fdWrite {
			if Covers(f, p) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		names := make([]string, 0, 10)
		for j, f := range fdWrite {
			if j == 10 {
				names = append(names, fmt.Sprintf("and %d more", len(fdWrite)-10))
				break
			}
			names = append(names, fmt.Sprintf("%q", shorten(f.Raw, 64)))
		}
		cmp := "no FD write pattern exists"
		if len(names) > 0 {
			cmp = "compared with the FD write patterns " + strings.Join(names, ", ")
		}
		out = append(out, Issue{Rule: "permission_widening", Severity: SeverityError, Path: sddPath, Pointer: ptr,
			Message: fmt.Sprintf("the SDD write pattern %q is not covered by any FD write pattern (%s)", shorten(s, 64), cmp),
			Repair:  "narrow the SDD pattern to lie within an FD write pattern, or widen the FD with contract_update first"})
	}
	return out
}

// CheckNarrowing returns permission_widening (error) for every SDD write
// pattern that no FD write pattern covers, at /permissions/write/<i>; the
// message names the pattern and the FD patterns compared (at most 10, then
// "and N more"). A pattern that does not parse (FD write or forbidden, SDD
// forbidden or write) is permission_pattern_invalid. The issues carry no Path.
func CheckNarrowing(fd, sdd Permissions) []Issue { return narrowing(fd, sdd, "", "") }

// DenyWarnings returns a permission_denied_by_policy warning at
// /permissions/write/<i> for every literal write pattern that the write deny
// policy denies; wildcard patterns are never claimed denied. Forgia never
// states that a grant overrides the deny policy. g may be nil.
func DenyWarnings(ctx context.Context, g *guardrails.Guardrails, perms Permissions) []Issue {
	if g == nil {
		return nil
	}
	var out []Issue
	for i, s := range perms.Write {
		p, err := ParsePattern(s)
		if err != nil || !p.Literal() {
			continue
		}
		if vs := g.CheckWritePaths(ctx, []string{p.Raw}); len(vs) > 0 {
			out = append(out, Issue{Rule: "permission_denied_by_policy", Severity: SeverityWarning,
				Pointer: fmt.Sprintf("/permissions/write/%d", i),
				Message: fmt.Sprintf("the write pattern %q is denied by the vault write policy (deny pattern %q); the grant does not override it", shorten(p.Raw, 64), shorten(vs[0].Pattern, 64)),
				Repair:  "choose another path or change the policy; a contract never overrides the deny policy"})
		}
	}
	return out
}

// syntaxIssues returns permission_pattern_invalid for every write and forbidden
// pattern of perms that does not parse.
func syntaxIssues(perms Permissions, path, who string) []Issue {
	var out []Issue
	for i, s := range perms.Write {
		if _, err := ParsePattern(s); err != nil {
			out = append(out, patternIssue(path, fmt.Sprintf("/permissions/write/%d", i), who+" write", err))
		}
	}
	for i, s := range perms.Forbidden {
		if _, err := ParsePattern(s); err != nil {
			out = append(out, patternIssue(path, fmt.Sprintf("/permissions/forbidden/%d", i), who+" forbidden", err))
		}
	}
	return out
}
