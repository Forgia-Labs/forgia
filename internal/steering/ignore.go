package steering

import (
	"bytes"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Ignore-file evaluator (FD-017).
//
// FD-017 SDD-001 owns this file and ignore_vault.go. Other code (SDD-002,
// the migration plan) calls the exported functions and does not change them;
// a defect found later is fixed here, by a new attempt of SDD-001.
//
// The evaluator answers one question for one .gitignore file: is a path,
// given relative to the directory of that file, ignored by the patterns of
// that file alone. It follows the gitignore pattern rules as Git implements
// them (dir.c and wildmatch.c of Git 2.43): comments, blank lines, the
// trailing-space rule, escapes, negation, anchored and unanchored patterns,
// directory-only patterns, "*", "?", "[...]", "**", last match wins, and a
// path below an excluded directory cannot be re-included. Matching is by
// byte and case-sensitive. No other ignore source is read (parent or nested
// ignore files, .git/info/exclude, user configuration), and neither the index
// nor the file system is consulted: the caller says whether the path is a
// directory. The table test TestIgnoreEvaluatorEqualsGitCheckIgnore (case
// N-08) runs every row through `git check-ignore` and requires equality.
//
// A line the evaluator cannot evaluate is reported by Unsupported and is
// never guessed: Ignored then refuses to answer for every path. That includes
// a pattern that released versions of Git read differently (see
// versionDependentStars): the answer would depend on the Git that later reads
// the file, so none is given.

// IgnoreLine is one line of an ignore file: its 1-based number and its exact
// text without the line terminator (a line feed, or a carriage return and a
// line feed). Trailing spaces are part of the text.
type IgnoreLine struct {
	Number int
	Text   string
}

// IgnoreVerdict is the answer for one path. Line is the line that decided:
// the last pattern that matched the path or, when a parent directory is
// excluded, the pattern that excluded that directory. Line.Number is 0 when
// no pattern matched.
type IgnoreVerdict struct {
	Ignored bool
	Line    IgnoreLine
}

// IgnoreFile is one parsed ignore file.
type IgnoreFile struct {
	rules       []ignoreRule
	unsupported []IgnoreLine
}

// ignoreRule is one pattern in the form Git keeps it (parse_path_pattern).
type ignoreRule struct {
	line      IgnoreLine
	pattern   []byte // without "!" and without the one trailing "/"
	negative  bool
	dirOnly   bool // the line ended in "/"
	noSlash   bool // no "/" in pattern: matched against the base name at any depth
	literalTo int  // length of the leading part without "*", "?", "[" or "\"
}

// ParseIgnoreFile parses the content of one ignore file. It never fails: a
// line that cannot be evaluated is kept in Unsupported.
func ParseIgnoreFile(data []byte) *IgnoreFile {
	f := &IgnoreFile{}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // Git skips a UTF-8 byte order mark
	number := 0
	for len(data) > 0 {
		number++
		raw := data
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			raw, data = data[:i], data[i+1:]
		} else {
			data = nil
		}
		if len(raw) == 0 || raw[0] == '#' {
			continue // a blank line or a comment
		}
		// Git drops one carriage return before the line feed, then the
		// trailing spaces that are not quoted.
		raw = bytes.TrimSuffix(raw, []byte("\r"))
		line := IgnoreLine{Number: number, Text: string(raw)}
		entry := trimTrailingSpaces(raw)
		rule, state := parseIgnoreRule(entry)
		switch state {
		case ruleUnsupported:
			f.unsupported = append(f.unsupported, line)
		case ruleUsable:
			rule.line = line
			f.rules = append(f.rules, rule)
		}
	}
	return f
}

// Unsupported returns the lines the evaluator cannot evaluate, in file order.
func (f *IgnoreFile) Unsupported() []IgnoreLine {
	return append([]IgnoreLine(nil), f.unsupported...)
}

// Ignored reports whether rel is ignored by this file. rel is a slash-
// separated path relative to the directory of the ignore file, without "."
// or ".." components; isDir says whether it names a directory. The call is
// refused with invalid_input for another path form, and with
// unsupported_format when the file holds a line that cannot be evaluated.
func (f *IgnoreFile) Ignored(rel string, isDir bool) (IgnoreVerdict, error) {
	if len(f.unsupported) > 0 {
		return IgnoreVerdict{}, vault.Errorf(vault.CodeUnsupportedFormat,
			"the ignore file has %d line(s) that cannot be evaluated; the first is line %d", len(f.unsupported), f.unsupported[0].Number)
	}
	if !validIgnorePath(rel) {
		return IgnoreVerdict{}, vault.Errorf(vault.CodeInvalidInput, "the path must be relative, slash-separated and without empty, \".\" or \"..\" components")
	}
	path := []byte(rel)
	// A parent directory that is excluded decides, whatever follows it.
	for i, c := range path {
		if c != '/' {
			continue
		}
		if r := f.lastMatch(path[:i], true); r != nil && !r.negative {
			return IgnoreVerdict{Ignored: true, Line: r.line}, nil
		}
	}
	r := f.lastMatch(path, isDir)
	if r == nil {
		return IgnoreVerdict{}, nil
	}
	return IgnoreVerdict{Ignored: !r.negative, Line: r.line}, nil
}

func validIgnorePath(rel string) bool {
	if rel == "" || strings.ContainsRune(rel, 0) {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// lastMatch returns the last rule that matches path (last match wins).
func (f *IgnoreFile) lastMatch(path []byte, isDir bool) *ignoreRule {
	base := path
	if i := bytes.LastIndexByte(path, '/'); i >= 0 {
		base = path[i+1:]
	}
	for i := len(f.rules) - 1; i >= 0; i-- {
		r := &f.rules[i]
		if r.dirOnly && !isDir {
			continue
		}
		if r.noSlash {
			// without a slash the pattern is matched against the base name
			if wildmatch(r.pattern, base, false) {
				return r
			}
			continue
		}
		if r.matchPath(path) {
			return r
		}
	}
	return nil
}

// matchPath is Git's match_pathname: one leading "/" is dropped, the literal
// head of the pattern is compared first and only the rest goes through the
// wildcard matcher. For the patterns that reach this function the split does
// not change the answer: the one class for which it does, a run of stars
// that the split would put at the start of the rest ("a**/b"), is refused by
// parseIgnoreRule as unsupported (versionDependentStars).
func (r *ignoreRule) matchPath(name []byte) bool {
	pattern, prefix := r.pattern, r.literalTo
	if len(pattern) > 0 && pattern[0] == '/' {
		pattern = pattern[1:]
		prefix--
	}
	if prefix > 0 {
		if prefix > len(name) || !bytes.Equal(pattern[:prefix], name[:prefix]) {
			return false
		}
		pattern, name = pattern[prefix:], name[prefix:]
		if len(pattern) == 0 && len(name) == 0 {
			return true
		}
	}
	return wildmatch(pattern, name, true)
}

// trimTrailingSpaces removes trailing spaces that are not quoted with a
// backslash (Git's trim_trailing_spaces). Tabs are kept.
func trimTrailingSpaces(b []byte) []byte {
	last := -1
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case ' ':
			if last < 0 {
				last = i
			}
		case '\\':
			i++
			if i >= len(b) {
				return b
			}
			last = -1
		default:
			last = -1
		}
	}
	if last >= 0 {
		return b[:last]
	}
	return b
}

type ruleState int

const (
	ruleUsable ruleState = iota
	ruleNeverMatches
	ruleUnsupported
)

func globSpecial(c byte) bool { return c == '*' || c == '?' || c == '[' || c == '\\' }

// parseIgnoreRule turns one trimmed line into a rule (Git's
// parse_path_pattern). A pattern that is empty after the "!" and the trailing
// "/" matches nothing in Git and is dropped.
func parseIgnoreRule(entry []byte) (ignoreRule, ruleState) {
	var r ignoreRule
	if bytes.IndexByte(entry, 0) >= 0 {
		return r, ruleUnsupported // Git reads the line as a C string; not reproduced
	}
	p := entry
	if len(p) > 0 && p[0] == '!' {
		r.negative = true
		p = p[1:]
	}
	literal := 0
	for literal < len(p) && !globSpecial(p[literal]) {
		literal++
	}
	if len(p) > 0 && p[len(p)-1] == '/' {
		p = p[:len(p)-1]
		r.dirOnly = true
	}
	if len(p) == 0 {
		return r, ruleNeverMatches
	}
	r.pattern = p
	r.noSlash = bytes.IndexByte(p, '/') < 0
	r.literalTo = min(literal, len(p))
	if !evaluable(p) {
		return r, ruleUnsupported
	}
	if !r.noSlash && versionDependentStars(p, r.literalTo) {
		return r, ruleUnsupported
	}
	return r, ruleUsable
}

// versionDependentStars reports a pattern that released versions of Git read
// in two ways. p is the pattern of a rule that is matched against the whole
// path (it holds a slash), without the "!" and without the trailing "/";
// literal is the length of its literal head.
//
// Git's match_pathname compares the literal head of such a pattern first and
// gives only the rest to the wildcard matcher. Up to Git 2.50 the whole head
// was cut off, so a run of two or more stars directly after it became the
// start of what the matcher saw, where "**" followed by a slash or by the end
// of the pattern has its directory meaning: "a**/b" matched "ax/y/b". Later
// versions (seen with 2.56.1) keep one byte of the head, the run is no longer
// at the start of a path component, and it is read as ordinary stars: "a**/b"
// matches "ax/b" and not "ax/y/b". The documentation of gitignore says the
// latter ("other consecutive asterisks are considered regular asterisks").
//
// The class is exactly: after one leading "/" is dropped, a literal head that
// is not empty and does not end in "/", directly followed by a run of two or
// more "*", directly followed by the end of the pattern, by "/" or by an
// escaped "/". Such a line is not evaluated, because either answer would be
// wrong for one of the two: a file that the plan takes as excluded could be
// exposed in a clone, or the other way round, depending on the Git in use.
//
// Not in the class, and read alike by both: "**/b", "/a/**/b", "a/**"
// (the head ends in "/" or is empty), "a*/b" (one star), "a**x/b" (the run is
// followed by another byte), and a pattern without a slash such as "foo**bar"
// or "a**/" (matched against the base name, where stars never cross a
// slash).
func versionDependentStars(p []byte, literal int) bool {
	start := 0
	if len(p) > 0 && p[0] == '/' {
		start = 1
	}
	if literal <= start || literal >= len(p) || p[literal-1] == '/' {
		return false
	}
	end := literal
	for end < len(p) && p[end] == '*' {
		end++
	}
	if end-literal < 2 {
		return false
	}
	return end == len(p) || p[end] == '/' || p[end] == '\\' && end+1 < len(p) && p[end+1] == '/'
}

// evaluable reports whether the wildcard syntax of a pattern is one this
// evaluator reproduces. Not reproduced, and therefore unsupported: a pattern
// that ends in an unquoted backslash, a bracket expression without its closing
// "]", and a "[:" inside a bracket expression (POSIX character classes).
func evaluable(p []byte) bool {
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			i++
			if i >= len(p) {
				return false
			}
		case '[':
			i++
			if i < len(p) && (p[i] == '!' || p[i] == '^') {
				i++
			}
			for first := true; ; first = false {
				if i >= len(p) {
					return false
				}
				c := p[i]
				if c == ']' && !first {
					break
				}
				if c == '[' && i+1 < len(p) && p[i+1] == ':' {
					return false
				}
				if c == '\\' {
					i++
					if i >= len(p) {
						return false
					}
				}
				i++
			}
		}
	}
	return true
}

// wildmatch results (Git's wildmatch.c).
const (
	wmMatch = iota
	wmNoMatch
	wmAbortAll
	wmAbortToStarStar
)

// wildmatch reports whether text matches pattern. With pathname set, "*" and
// "?" do not match "/" and "**" has its directory meaning (WM_PATHNAME).
func wildmatch(pattern, text []byte, pathname bool) bool {
	return dowild(pattern, 0, text, 0, pathname) == wmMatch
}

// at returns b[i], or 0 past the end (the terminator of the C original).
func at(b []byte, i int) byte {
	if i < len(b) {
		return b[i]
	}
	return 0
}

// dowild is a transcription of dowild in Git's wildmatch.c without case
// folding and without POSIX classes (evaluable refuses those patterns).
func dowild(pat []byte, p int, text []byte, t int, pathname bool) int {
	start := p
	for ; at(pat, p) != 0; t, p = t+1, p+1 {
		pc := at(pat, p)
		tc := at(text, t)
		if tc == 0 && pc != '*' {
			return wmAbortAll
		}
		switch pc {
		case '\\':
			p++
			if tc != at(pat, p) {
				return wmNoMatch
			}
		default:
			if tc != pc {
				return wmNoMatch
			}
		case '?':
			if pathname && tc == '/' {
				return wmNoMatch
			}
		case '*':
			matchSlash := false
			p++
			if at(pat, p) == '*' {
				prev := p
				for p++; at(pat, p) == '*'; p++ {
				}
				switch {
				case !pathname:
					matchSlash = true
				case (prev-start < 2 || pat[prev-2] == '/') &&
					(at(pat, p) == 0 || at(pat, p) == '/' || (at(pat, p) == '\\' && at(pat, p+1) == '/')):
					// "**/" also matches no directory at all
					if at(pat, p) == '/' && dowild(pat, p+1, text, t, pathname) == wmMatch {
						return wmMatch
					}
					matchSlash = true
				}
			} else {
				matchSlash = !pathname
			}
			if at(pat, p) == 0 {
				// a trailing "**" matches everything, a trailing "*" only up to a slash
				if !matchSlash && bytes.IndexByte(text[min(t, len(text)):], '/') >= 0 {
					return wmAbortToStarStar
				}
				return wmMatch
			}
			if !matchSlash && at(pat, p) == '/' {
				// one asterisk followed by a slash matches the rest of this component
				i := bytes.IndexByte(text[min(t, len(text)):], '/')
				if i < 0 {
					return wmAbortAll
				}
				t += i
				continue // the slash is consumed by the loop
			}
			for {
				if tc == 0 {
					break
				}
				if !globSpecial(at(pat, p)) {
					// skip ahead to the next occurrence of the literal that follows
					pc = at(pat, p)
					for {
						tc = at(text, t)
						if tc == 0 || (!matchSlash && tc == '/') || tc == pc {
							break
						}
						t++
					}
					if tc != pc {
						if matchSlash {
							return wmAbortAll
						}
						return wmAbortToStarStar
					}
				}
				if m := dowild(pat, p, text, t, pathname); m != wmNoMatch {
					if !matchSlash || m != wmAbortToStarStar {
						return m
					}
				} else if !matchSlash && tc == '/' {
					return wmAbortToStarStar
				}
				t++
				tc = at(text, t)
			}
			return wmAbortAll
		case '[':
			p++
			pc = at(pat, p)
			if pc == '^' {
				pc = '!'
			}
			negated := pc == '!'
			if negated {
				p++
				pc = at(pat, p)
			}
			var prev byte
			matched := false
			for {
				switch {
				case pc == 0:
					return wmAbortAll
				case pc == '\\':
					p++
					pc = at(pat, p)
					if pc == 0 {
						return wmAbortAll
					}
					if tc == pc {
						matched = true
					}
				case pc == '-' && prev != 0 && at(pat, p+1) != 0 && at(pat, p+1) != ']':
					p++
					pc = at(pat, p)
					if pc == '\\' {
						p++
						pc = at(pat, p)
						if pc == 0 {
							return wmAbortAll
						}
					}
					if tc <= pc && tc >= prev {
						matched = true
					}
					pc = 0 // a range end is not the start of another range
				case tc == pc:
					matched = true
				}
				prev = pc
				p++
				pc = at(pat, p)
				if pc == ']' {
					break
				}
			}
			if matched == negated || (pathname && tc == '/') {
				return wmNoMatch
			}
		}
	}
	if at(text, t) != 0 {
		return wmNoMatch
	}
	return wmMatch
}
