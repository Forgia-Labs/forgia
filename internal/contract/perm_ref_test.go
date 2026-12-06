package contract

import (
	"regexp"
	"strings"
)

// The reference matcher below is written from the grammar text of SDD-002B and
// shares no code with perm.go: a plain backtracking recursion over
// strings.Split results, and a regexp translation used as a second opinion.

// refMatch reports whether path matches pattern. Pattern and path are
// "/"-separated; the empty path is the root.
func refMatch(pattern, path string) bool {
	return refRec(refSplit(pattern), refSplit(path))
}

func refSplit(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "/")
}

func refRec(ps, xs []string) bool {
	if len(ps) == 0 {
		return len(xs) == 0
	}
	if ps[0] == "**" {
		for k := 0; k <= len(xs); k++ {
			if refRec(ps[1:], xs[k:]) {
				return true
			}
		}
		return false
	}
	if len(xs) == 0 {
		return false
	}
	return refSeg(ps[0], xs[0]) && refRec(ps[1:], xs[1:])
}

func refSeg(p, x string) bool {
	switch {
	case p == "*":
		return len(x) >= 1
	case p[0] == '*':
		suf := p[1:]
		return len(x) > len(suf) && x[len(x)-len(suf):] == suf
	}
	return p == x
}

// refRegexp translates a pattern into a regexp over "/"+path (every segment is
// preceded by a slash; the root is the empty string).
func refRegexp(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for _, seg := range refSplit(pattern) {
		switch {
		case seg == "**":
			b.WriteString("(?:/[^/]+)*")
		case seg == "*":
			b.WriteString("/[^/]+")
		case seg[0] == '*':
			b.WriteString("/[^/]+" + regexp.QuoteMeta(seg[1:]))
		default:
			b.WriteString("/" + regexp.QuoteMeta(seg))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

func refRegexpMatch(re *regexp.Regexp, path string) bool {
	if path == "" {
		return re.MatchString("")
	}
	return re.MatchString("/" + path)
}
