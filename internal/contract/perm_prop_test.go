package contract

import (
	"bufio"
	"encoding/json"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- the universe U of testdata/perm/universe.json ----

type universeCfg struct {
	PathSegments    []string `json:"path_segments"`
	PatternSegments []string `json:"pattern_segments"`
	PathDepth       int      `json:"path_depth"`
	PatternDepth    int      `json:"pattern_depth"`
	Paths           int      `json:"paths"`
	Patterns        int      `json:"patterns"`
	Pairs           int      `json:"pairs"`
	Cells           int      `json:"cells"`
}

type upat struct {
	Pattern
	double  bool
	literal bool
	bits    []uint64 // paths of U matched by the production matcher
}

type universe struct {
	cfg   universeCfg
	paths []string
	pats  []upat
	words int
}

func (u *universe) subset(c, p *upat) bool {
	for i, w := range c.bits {
		if w&^p.bits[i] != 0 {
			return false
		}
	}
	return true
}

func enumerate(segs []string, minDepth, maxDepth int) []string {
	var out []string
	level := []string{""}
	if minDepth == 0 {
		out = append(out, "")
	}
	for d := 1; d <= maxDepth; d++ {
		var nxt []string
		for _, pre := range level {
			for _, s := range segs {
				if pre == "" {
					nxt = append(nxt, s)
				} else {
					nxt = append(nxt, pre+"/"+s)
				}
			}
		}
		level = nxt
		if d >= minDepth {
			out = append(out, nxt...)
		}
	}
	return out
}

func loadUniverse(t testing.TB, short bool) *universe {
	t.Helper()
	raw, err := os.ReadFile("testdata/perm/universe.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg universeCfg
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if short {
		cfg.PatternDepth, cfg.PathDepth = 2, 3
	}
	u := &universe{cfg: cfg}
	u.paths = enumerate(cfg.PathSegments, 0, cfg.PathDepth)
	u.words = (len(u.paths) + 63) / 64
	for _, raw := range enumerate(cfg.PatternSegments, 1, cfg.PatternDepth) {
		p, err := ParsePattern(raw)
		if err != nil {
			t.Fatalf("universe pattern %q: %v", raw, err)
		}
		up := upat{Pattern: p, literal: p.Literal()}
		for _, s := range p.Segs {
			if s.Kind == SegDouble {
				up.double = true
			}
		}
		up.bits = make([]uint64, u.words)
		u.pats = append(u.pats, up)
	}
	return u
}

var (
	fullU     *universe
	fullUOnce sync.Once
)

// theUniverse builds U once and checks the production matcher against the
// independent reference on every (pattern, path) cell.
func theUniverse(t testing.TB) *universe {
	t.Helper()
	fullUOnce.Do(func() {
		short := testing.Short()
		u := loadUniverse(t, short)
		if !short && (len(u.paths) != u.cfg.Paths || len(u.pats) != u.cfg.Patterns ||
			len(u.paths)*len(u.pats) != u.cfg.Cells || len(u.pats)*len(u.pats) != u.cfg.Pairs) {
			t.Errorf("universe sizes: %d paths, %d patterns, %d cells, %d pairs", len(u.paths), len(u.pats),
				len(u.paths)*len(u.pats), len(u.pats)*len(u.pats))
		}
		mismatch := 0
		for i := range u.pats {
			up := &u.pats[i]
			for k, path := range u.paths {
				got := up.Match(path)
				if got != refMatch(up.Raw, path) {
					if mismatch++; mismatch <= 5 {
						t.Errorf("Match(%q, %q) = %v, reference says %v", up.Raw, path, got, !got)
					}
				}
				if got {
					up.bits[k/64] |= 1 << (k % 64)
				}
			}
		}
		if mismatch > 0 {
			t.Fatalf("%d cells differ from the reference matcher", mismatch)
		}
		fullU = u
	})
	if fullU == nil {
		t.Fatal("the universe is not available")
	}
	return fullU
}

// ---- separation check of U ----

type segTable struct {
	PathSegments []string            `json:"path_segments"`
	Languages    map[string][]string `json:"languages"`
	Rows         []struct {
		Parent, Child string
		Covers        bool
	} `json:"rows"`
}

var sepOnce sync.Once

// requireSeparation fails the suite before the property tests when the
// universe does not separate the nine single-segment languages.
func requireSeparation(t *testing.T) {
	t.Helper()
	failed := false
	sepOnce.Do(func() { failed = !runSeparation(t) })
	if failed || t.Failed() {
		t.Fatal("the separation check of U failed; the property tests are not meaningful")
	}
}

func lang(pattern string, pathSegs []string) map[string]bool {
	out := map[string]bool{}
	for _, x := range pathSegs {
		if refMatch(pattern, x) {
			out[x] = true
		}
	}
	return out
}

func runSeparation(t *testing.T) bool {
	t.Helper()
	raw, err := os.ReadFile("testdata/perm/segments.json")
	if err != nil {
		t.Fatal(err)
	}
	var tab segTable
	if err := json.Unmarshal(raw, &tab); err != nil {
		t.Fatal(err)
	}
	ok := true
	fail := func(f string, a ...any) { ok = false; t.Errorf(f, a...) }
	var ucfg universeCfg
	rawU, _ := os.ReadFile("testdata/perm/universe.json")
	_ = json.Unmarshal(rawU, &ucfg)
	if strings.Join(tab.PathSegments, ",") != strings.Join(ucfg.PathSegments, ",") {
		fail("segments.json and universe.json disagree on the path segments")
	}
	if len(tab.Rows) != 81 {
		fail("segments.json has %d rows, want 81", len(tab.Rows))
	}
	var pats []string
	for _, s := range ucfg.PatternSegments {
		if s != "**" {
			pats = append(pats, s)
		}
	}
	// (1) the stated languages, and pairwise distinct
	langs := map[string]map[string]bool{}
	for _, p := range pats {
		l := lang(p, tab.PathSegments)
		langs[p] = l
		var got []string
		for x := range l {
			got = append(got, x)
		}
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(tab.Languages[p], ",") {
			fail("language of %q is %v, the table says %v", p, got, tab.Languages[p])
		}
	}
	for i, a := range pats {
		for _, b := range pats[i+1:] {
			if sameSet(langs[a], langs[b]) {
				fail("the languages of %q and %q are equal over the path segments", a, b)
			}
		}
	}
	// (2) brute force and (3) the DP equal the table on every row
	for _, r := range tab.Rows {
		la, lb := langs[r.Parent], langs[r.Child]
		brute := true
		for x := range lb {
			if !la[x] {
				brute = false
			}
		}
		if brute != r.Covers {
			fail("brute force (%q, %q) = %v, table %v", r.Parent, r.Child, brute, r.Covers)
		}
		pp, err1 := ParsePattern(r.Parent)
		cp, err2 := ParsePattern(r.Child)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if Covers(pp, cp) != r.Covers {
			fail("Covers(%q, %q) = %v, table %v", r.Parent, r.Child, !r.Covers, r.Covers)
		}
	}
	// (4) the single-segment counterexamples with named witnesses: the witness
	// is matched by the child and not by the parent when want is false.
	for _, c := range []struct {
		parent, child string
		want          bool
		witness       string
	}{
		{"*.go", "*o", false, ".go"}, {"*o", "*.go", true, ""},
		{"ab", "*b", false, "xb"}, {"*b", "ab", true, ""},
		{"*.go", ".go", false, ".go"}, {".go", "*.go", false, "a.go"}, {".go", "*.go", false, "x.go"},
		{"*", "*.go", true, ""}, {"*.go", "*", false, "a"}, {"*o", ".go", true, ""},
	} {
		pp, _ := ParsePattern(c.parent)
		cp, _ := ParsePattern(c.child)
		if got := Covers(pp, cp); got != c.want {
			fail("Covers(%q, %q) = %v, want %v", c.parent, c.child, got, c.want)
		}
		if c.witness != "" && !(refMatch(c.child, c.witness) && !refMatch(c.parent, c.witness)) {
			fail("witness %q does not separate %q from %q", c.witness, c.child, c.parent)
		}
	}
	return ok
}

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func TestUniverseSeparation(t *testing.T) { requireSeparation(t) }

// ---- the property checks, shared by the real run and the mutant run ----

type coverFn func(p, c *upat) bool

func pairName(p, c *upat) string { return "(" + p.Raw + ", " + c.Raw + ")" }

type propCheck struct {
	name string
	run  func(u *universe, cov coverFn) string // "" or the first failure
}

func propChecks(golden map[string]bool) []propCheck {
	return []propCheck{
		{"Reflexive", func(u *universe, cov coverFn) string {
			for i := range u.pats {
				if !cov(&u.pats[i], &u.pats[i]) {
					return "Covers(p,p) false for " + u.pats[i].Raw
				}
			}
			return ""
		}},
		{"TierA_exact", func(u *universe, cov coverFn) string {
			for i := range u.pats {
				for j := range u.pats {
					p, c := &u.pats[i], &u.pats[j]
					if !p.double && !c.double && cov(p, c) != u.subset(c, p) {
						return "tier A differs from brute force at " + pairName(p, c)
					}
				}
			}
			return ""
		}},
		{"TierB_never", func(u *universe, cov coverFn) string {
			for i := range u.pats {
				for j := range u.pats {
					p, c := &u.pats[i], &u.pats[j]
					if !p.double && c.double && (cov(p, c) || u.subset(c, p)) {
						return "tier B covered or contained at " + pairName(p, c)
					}
				}
			}
			return ""
		}},
		{"TierC_literal_child", func(u *universe, cov coverFn) string {
			for i := range u.pats {
				for j := range u.pats {
					p, c := &u.pats[i], &u.pats[j]
					if c.literal && cov(p, c) != p.Match(c.Raw) {
						return "tier C differs from Match at " + pairName(p, c)
					}
				}
			}
			return ""
		}},
		{"Sound", func(u *universe, cov coverFn) string {
			for i := range u.pats {
				for j := range u.pats {
					p, c := &u.pats[i], &u.pats[j]
					if cov(p, c) && !u.subset(c, p) {
						return "unsound at " + pairName(p, c)
					}
				}
			}
			return ""
		}},
		{"TierCprime_no_incompleteness", func(u *universe, cov coverFn) string {
			for i := range u.pats {
				for j := range u.pats {
					p, c := &u.pats[i], &u.pats[j]
					if p.double && !c.double && !c.literal && cov(p, c) != u.subset(c, p) {
						return "tier C' differs from brute force at " + pairName(p, c)
					}
				}
			}
			return ""
		}},
		{"TierD_incomplete_set", func(u *universe, cov coverFn) string {
			if golden == nil {
				return ""
			}
			n := 0
			for i := range u.pats {
				for j := range u.pats {
					p, c := &u.pats[i], &u.pats[j]
					if p.double && c.double && !cov(p, c) && u.subset(c, p) {
						n++
						if !golden[p.Raw+"\t"+c.Raw] {
							return "incomplete pair outside the list: " + pairName(p, c)
						}
					}
				}
			}
			if n != len(golden) {
				return "the incomplete pairs number " + strconv.Itoa(n) + ", the list has " + strconv.Itoa(len(golden))
			}
			return ""
		}},
	}
}

func prodCover(p, c *upat) bool { return Covers(p.Pattern, c.Pattern) }

// ---- incomplete.golden ----

type incompleteLine struct{ parent, child, witness, class string }

func readIncomplete(t testing.TB) ([]incompleteLine, []string) {
	t.Helper()
	f, err := os.Open("testdata/perm/incomplete.golden")
	if err != nil {
		t.Fatalf("incomplete.golden: %v (the file is frozen and reviewed; this test never writes it)", err)
	}
	defer f.Close()
	var out []incompleteLine
	var raw []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		raw = append(raw, sc.Text())
		parts := strings.Split(sc.Text(), "\t")
		if len(parts) != 4 {
			t.Fatalf("incomplete.golden line %d: want 4 tab-separated fields", len(raw))
		}
		out = append(out, incompleteLine{parts[0], parts[1], parts[2], parts[3]})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out, raw
}

// witnessOf returns the lexicographically smallest shortest path of U matched
// by the child with every child ** matching zero segments.
func witnessOf(u *universe, child Pattern) string {
	k := 0
	for _, s := range child.Segs {
		if s.Kind != SegDouble {
			k++
		}
	}
	best, found := "", false
	for _, path := range u.paths {
		n := 0
		if path != "" {
			n = strings.Count(path, "/") + 1
		}
		if n != k || !child.Match(path) {
			continue
		}
		if !found || path < best {
			best, found = path, true
		}
	}
	return best
}

const wantIncompleteLines = 1314

func TestIncompleteList(t *testing.T) {
	if testing.Short() {
		t.Skip("the incompleteness list is defined for the full universe")
	}
	requireSeparation(t)
	u := theUniverse(t)
	lines, raw := readIncomplete(t)
	if len(lines) != wantIncompleteLines {
		t.Fatalf("incomplete.golden has %d lines, want exactly %d (escalate; do not edit the expectation)", len(lines), wantIncompleteLines)
	}
	if !sort.StringsAreSorted(raw) {
		t.Error("incomplete.golden is not sorted")
	}
	listed := map[string]bool{}
	byRaw := map[string]*upat{}
	for i := range u.pats {
		byRaw[u.pats[i].Raw] = &u.pats[i]
	}
	for n, l := range lines {
		key := l.parent + "\t" + l.child
		if listed[key] {
			t.Fatalf("line %d: duplicate pair", n+1)
		}
		listed[key] = true
		p, c := byRaw[l.parent], byRaw[l.child]
		if p == nil || c == nil {
			t.Fatalf("line %d: pattern outside the universe", n+1)
		}
		if l.class != "child_double_zero" || !p.double || !c.double {
			t.Errorf("line %d: class %q, both patterns must contain **", n+1, l.class)
		}
		if !c.Match(l.witness) || !p.Match(l.witness) {
			t.Errorf("line %d: witness %q must be matched by child and parent", n+1, l.witness)
		}
		segs := 0
		if l.witness != "" {
			segs = strings.Count(l.witness, "/") + 1
		}
		nonDouble := 0
		for _, s := range c.Segs {
			if s.Kind != SegDouble {
				nonDouble++
			}
		}
		if segs != nonDouble {
			t.Errorf("line %d: witness has %d segments, the child has %d non-** segments", n+1, segs, nonDouble)
		}
		if w := witnessOf(u, c.Pattern); w != l.witness {
			t.Errorf("line %d: witness %q, the smallest shortest is %q", n+1, l.witness, w)
		}
		if Covers(p.Pattern, c.Pattern) {
			t.Errorf("line %d: Covers is true, the pair is not incomplete", n+1)
		}
	}
	// set equality with the enumerated incomplete pairs is TierD_incomplete_set
	golden := map[string]bool{}
	for k := range listed {
		golden[k] = true
	}
	for _, pc := range propChecks(golden) {
		if pc.name == "TierD_incomplete_set" {
			if msg := pc.run(u, prodCover); msg != "" {
				t.Error(msg)
			}
		}
	}
}

// ---- the property suite ----

func TestPermissionProperties(t *testing.T) {
	start := time.Now()
	requireSeparation(t)
	u := theUniverse(t)
	var golden map[string]bool
	if !testing.Short() {
		golden = map[string]bool{}
		lines, _ := readIncomplete(t)
		for _, l := range lines {
			golden[l.parent+"\t"+l.child] = true
		}
	}
	for _, pc := range propChecks(golden) {
		t.Run(pc.name, func(t *testing.T) {
			if msg := pc.run(u, prodCover); msg != "" {
				t.Error(msg)
			}
		})
	}
	t.Run("Supplement", func(t *testing.T) { supplement(t) })
	elapsed := time.Since(start)
	t.Logf("property suite runtime %v (universe %d paths, %d patterns)", elapsed, len(u.paths), len(u.pats))
	if elapsed > 30*time.Second {
		t.Errorf("the property suite took %v, hard limit 30s", elapsed)
	}
	if elapsed > 10*time.Second {
		t.Logf("WARNING: the property suite took %v, the budget is 10s", elapsed)
	}
}

// supplement checks soundness only on seeded random patterns (up to depth 5)
// against random paths (up to depth 6), and Match against the reference and a
// regexp translation.
func supplement(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x464f52474941, 12))
	var psegs, xsegs []string
	{
		raw, _ := os.ReadFile("testdata/perm/universe.json")
		var cfg universeCfg
		_ = json.Unmarshal(raw, &cfg)
		psegs, xsegs = cfg.PatternSegments, cfg.PathSegments
	}
	pairs, pathsPer, patDepth, pathDepth := 20000, 2000, 5, 6
	if testing.Short() {
		pairs, pathsPer, patDepth, pathDepth = 2000, 200, 2, 3
	}
	gen := func(segs []string, lo, hi int) string {
		n := lo + rng.IntN(hi-lo+1)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = segs[rng.IntN(len(segs))]
		}
		return strings.Join(parts, "/")
	}
	covered := 0
	for n := 0; n < pairs; n++ {
		pr, cr := gen(psegs, 1, patDepth), gen(psegs, 1, patDepth)
		p, err1 := ParsePattern(pr)
		c, err2 := ParsePattern(cr)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if !Covers(p, c) {
			continue
		}
		covered++
		for k := 0; k < pathsPer; k++ {
			path := gen(xsegs, 0, pathDepth)
			if c.Match(path) && !p.Match(path) {
				t.Fatalf("unsound: Covers(%q, %q) but %q is matched by the child only", pr, cr, path)
			}
		}
	}
	if covered == 0 {
		t.Error("the supplement found no covering pair")
	}
	// the regexp translation as a second opinion on 5,000 seeded pairs
	for n := 0; n < 5000; n++ {
		pr := gen(psegs, 1, 3)
		path := gen(xsegs, 0, 4)
		p, _ := ParsePattern(pr)
		want := refRegexpMatch(refRegexp(pr), path)
		if got := p.Match(path); got != want || refMatch(pr, path) != want {
			t.Fatalf("Match(%q, %q) = %v, regexp %v, reference %v", pr, path, got, want, refMatch(pr, path))
		}
	}
}

// ---- mutation checks ----

func TestMutantsAreKilled(t *testing.T) {
	requireSeparation(t)
	u := theUniverse(t)
	var golden map[string]bool
	if !testing.Short() {
		golden = map[string]bool{}
		lines, _ := readIncomplete(t)
		for _, l := range lines {
			golden[l.parent+"\t"+l.child] = true
		}
	}
	mutants := []struct {
		name string
		m    mutation
	}{
		{"never covers", mutation{never: true}},
		{"always covers", mutation{always: true}},
		{"*s covers s (strictness off by one)", mutation{suffixEqual: true}},
		{"parent ** zero branch removed", mutation{noDoubleZero: true}},
		{"parent * covers **", mutation{starCoversDouble: true}},
		{"*s covers * (extra)", mutation{suffixCoversStar: true}},
	}
	for _, mu := range mutants {
		t.Run(mu.name, func(t *testing.T) {
			m := mu.m
			cov := func(p, c *upat) bool { return coverDP(p.Segs, c.Segs, &m) }
			var killedBy []string
			for _, pc := range propChecks(golden) {
				if msg := pc.run(u, cov); msg != "" {
					killedBy = append(killedBy, "TestPermissionProperties/"+pc.name)
				}
			}
			// the separation table and the listed cases are further tests
			if !listedCasesHold(func(p, c Pattern) bool { return coverDP(p.Segs, c.Segs, &m) }) {
				killedBy = append(killedBy, "TestListedCoverCases")
			}
			if len(killedBy) == 0 {
				t.Fatalf("mutant %q survived every property and listed case", mu.name)
			}
			t.Logf("mutant %q is killed by: %s", mu.name, strings.Join(killedBy, ", "))
		})
	}
}
