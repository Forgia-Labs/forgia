package migration

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/forgia-labs/forgia/internal/guardrails"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Dispositions of a leaf entry of the head. Every entry gets exactly one; a
// category of not_imported is a disposition too.
const (
	dispCarry     = "carry"
	dispRecover   = "recover"
	dispManual    = "manual"
	dispIdentical = "identical" // the scaffold writes the same bytes at the same path
)

// Scaffold reasons.
const (
	scaffoldNew        = "new"
	scaffoldReplaces   = "replaces_different"
	scaffoldUnreadable = "replaces_unreadable"
)

// anchored reports whether a deny pattern is bound to the vault directory.
func anchored(pattern string) bool {
	return pattern == vault.VaultDir || strings.HasPrefix(pattern, vaultPrefix)
}

// patternMatcher returns the match function of one deny pattern. Matching is
// the one of internal/guardrails: the pattern is loaded as a policy of its
// own and paths are checked against it.
func (b *builder) patternMatcher(pattern string) (func(path string) bool, error) {
	doc, err := toml.Marshal(map[string]any{"read": map[string]any{"patterns": []string{pattern}}})
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "a policy pattern cannot be encoded")
	}
	g, err := guardrails.Parse(doc)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "a policy pattern cannot be loaded")
	}
	return func(path string) bool { return len(g.CheckReadPaths(b.ctx, []string{path})) > 0 }, nil
}

// gatePattern is one policy pattern anchored at .forgia/ with its matcher.
type gatePattern struct {
	kind      string // read | write
	pattern   string // without the "!" of an exception
	exception bool
	match     func(path string) bool
	// literal is the plain start of the pattern (literalPrefix).
	literal string
}

// loadGate collects the patterns of the policy that are anchored at .forgia/,
// in the order of the policy: the read patterns, then the write patterns.
func (b *builder) loadGate() error {
	b.gate = nil
	lists := []struct {
		kind     string
		patterns []string
	}{{"read", b.g.Read.Patterns}, {"write", b.g.Write.Patterns}}
	for _, l := range lists {
		for _, raw := range l.patterns {
			pattern, exception := strings.CutPrefix(raw, "!")
			if !anchored(pattern) {
				continue
			}
			match, err := b.patternMatcher(pattern)
			if err != nil {
				return err
			}
			b.gate = append(b.gate, gatePattern{kind: l.kind, pattern: pattern, exception: exception,
				match: match, literal: literalPrefix(pattern)})
		}
	}
	return nil
}

// literalPrefix returns the longest start of a pattern that holds only plain
// characters: ASCII letters and digits, ".", "_", "-" and "/". It is a list of
// what is known to be plain, not a list of wildcards: any other character ends
// the prefix, whatever internal/guardrails does with it, so a pattern syntax
// that this package does not know can only shorten the prefix.
func literalPrefix(pattern string) string {
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		plain := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '.' || c == '_' || c == '-' || c == '/'
		if !plain {
			return pattern[:i]
		}
	}
	return pattern
}

// reaches reports whether the pattern can match a path below dir. This rule
// decides where the plan lists names and when a count is incomplete (designer
// decision D-2). No glob is interpreted here:
//
//   - The matcher of internal/guardrails is asked about two probe paths below
//     dir. A match shows that the pattern reaches dir.
//   - Otherwise the pattern is cleared only when its plain start proves that
//     it cannot match there. Every path that an anchored pattern matches
//     starts with that prefix: both matchers of internal/guardrails compare
//     plain characters one to one from the start of the path, and the
//     comparison with the base name alone cannot succeed for a pattern that
//     holds a slash (the pattern ".forgia" itself is a prefix of every path of
//     the vault). Every path below dir starts with dir+"/". When neither
//     string is a prefix of the other, no path satisfies both.
//   - In every other case the pattern is treated as reaching dir, although a
//     closer look at its wildcards might show that it does not. The plan then
//     lists more names than needed, never fewer.
func (g *gatePattern) reaches(dir string) bool {
	below := dir + "/"
	if g.match(below+"x") || g.match(below+"x/x") {
		return true
	}
	return strings.HasPrefix(g.literal, below) || strings.HasPrefix(below, g.literal)
}

// reached reports whether at least one anchored pattern, read or write, can
// match a path below dir.
func (b *builder) reached(dir string) bool {
	for i := range b.gate {
		if b.gate[i].reaches(dir) {
			return true
		}
	}
	return false
}

// blockedBelow reports whether a read pattern that blocks (anchored, not an
// exception) can match a path below dir.
func (b *builder) blockedBelow(dir string) bool {
	for i := range b.gate {
		if g := &b.gate[i]; g.kind == "read" && !g.exception && g.reaches(dir) {
			return true
		}
	}
	return false
}

// policyReport lists every pattern anchored at .forgia/ with the number of
// existing entries of the original tree that it matches. The count is not the
// one of the source head: it includes the entries below .forgia/logs and
// .forgia/run, and it leaves out only the two lock files, which are Forgia's
// own artifacts. Counting takes path names only; no file is opened for it.
// An anchored read pattern that matches an entry blocks the migration: the
// same bytes under forgia/ would no longer be covered. An anchored write
// pattern is listed only.
//
// A count is incomplete when a directory that the pattern can reach could not
// be listed. The plan does not pass an incomplete count as a count: the
// pattern is listed with incomplete true, and a read pattern blocks, with the
// path of the directory.
func (b *builder) policyReport() error {
	if e := b.inv.get(policyPath); e != nil && e.readable() {
		b.plan.Policy.SHA256 = e.SHA256
	}
	for i := range b.gate {
		g := &b.gate[i]
		n := 0
		for _, e := range b.inv.entries {
			if !lockFiles[e.Path] && g.match(e.Path) {
				n++
			}
		}
		for _, p := range b.runtime {
			if g.match(p) {
				n++
			}
		}
		var unlisted []string
		for _, dir := range b.unlistable {
			if g.reaches(dir) {
				unlisted = append(unlisted, dir)
			}
		}
		sort.Strings(unlisted)
		b.plan.Policy.AnchoredPatterns = append(b.plan.Policy.AnchoredPatterns,
			AnchoredPattern{Kind: g.kind, Pattern: g.pattern, Matches: n, Exception: g.exception, Incomplete: len(unlisted) > 0})
		if g.kind != "read" || g.exception {
			continue
		}
		switch {
		case len(unlisted) > 0:
			more := ""
			if len(unlisted) > 1 {
				more = fmt.Sprintf(" (and %d more director%s)", len(unlisted)-1, plural(len(unlisted)-1, "y", "ies"))
			}
			b.block(Block{Rule: RulePolicyAnchoredRead, Path: unlisted[0], Pattern: g.pattern,
				Detail: fmt.Sprintf("the read pattern is anchored at .forgia/ and the count of the existing entries that it matches is incomplete: %s cannot be listed%s and the pattern can match below it; %d matching entr%s seen; the same bytes under %s/ would no longer be covered by it",
					unlisted[0], more, n, plural(n, "y was", "ies were"), BackupName)})
		case n > 0:
			b.block(Block{Rule: RulePolicyAnchoredRead, Pattern: g.pattern,
				Detail: fmt.Sprintf("the read pattern is anchored at .forgia/ and matches %d existing entr%s; the same bytes under %s/ would no longer be covered by it", n, plural(n, "y", "ies"), BackupName)})
		}
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// isBasePath reports a path that is carried and never scaffolded: the
// constitution, the configuration and everything under guardrails/.
func isBasePath(p string) bool {
	return p == vault.VaultDir+"/constitution.md" || p == vault.VaultDir+"/config.toml" ||
		p == guardrailsDir || strings.HasPrefix(p, guardrailsDir+"/")
}

// baseFiles carries the constitution, the configuration and every regular
// file under guardrails/ byte-identical at the same path. A base file that
// the policy denies to read blocks the migration.
func (b *builder) baseFiles() error {
	var candidates []*entry
	for _, p := range []string{vault.VaultDir + "/constitution.md", vault.VaultDir + "/config.toml"} {
		if e := b.inv.get(p); e != nil {
			candidates = append(candidates, e)
		}
	}
	if dir := b.inv.get(guardrailsDir); dir != nil && dir.Denied {
		b.block(Block{Rule: RulePolicyDeniedBase, Path: guardrailsDir, Detail: "the policy denies reading the guardrails directory, whose files must be carried"})
	}
	candidates = append(candidates, b.inv.under(guardrailsDir)...)
	nested := b.nestedIgnore(guardrailsDir, true)
	for _, e := range candidates {
		if e.Kind != vault.KindFile {
			continue // a directory, or an entry that is not a regular file: not a base file
		}
		if e.Denied {
			b.block(Block{Rule: RulePolicyDeniedBase, Path: e.Path, Detail: "the policy denies reading this base file, so it cannot be carried"})
			continue // listed as manual policy_denied by the final sweep
		}
		if e.Unreadable {
			continue
		}
		// The deny policy itself is always carried: it is the restriction that
		// must not change.
		if e.Path != policyPath && strings.HasPrefix(e.Path, guardrailsDir+"/") {
			if len(nested) > 0 {
				b.manual(ManualItem{Path: e.Path, Kind: "base", Form: "guardrails-file", Reason: ReasonNestedIgnoreFile,
					Detail: "the guardrails directory holds its own ignore file: " + strings.Join(nested, ", ")}, e.Path)
				continue
			}
		}
		if e.Path != policyPath && b.exposed(e.Path) {
			b.manual(ManualItem{Path: e.Path, Kind: "base", Form: "base-file", Reason: ReasonIgnoreWouldExpose,
				Detail: "the original ignore file excluded this file and the ignore file of the new vault does not"}, e.Path)
			continue
		}
		b.plan.Carry = append(b.plan.Carry, FileRef{Path: e.Path, SHA256: e.SHA256})
		b.disp[e.Path] = dispCarry
		b.present[e.Path] = e.SHA256
	}
	return nil
}

// manual adds one manual item and gives every listed path the manual
// disposition. A directory path covers everything below it.
func (b *builder) manual(item ManualItem, paths ...string) {
	if item.BackupPath == "" && item.Path != "" {
		item.BackupPath = backupPath(item.Path)
	}
	b.plan.Manual = append(b.plan.Manual, item)
	for _, p := range paths {
		b.cover(p, dispManual)
	}
}

// cover gives p, and every leaf below it when it is a directory, a
// disposition, unless it already has one.
func (b *builder) cover(p, disposition string) {
	e := b.inv.get(p)
	if e == nil {
		return
	}
	if e.leaf() {
		if _, done := b.disp[p]; !done {
			b.disp[p] = disposition
		}
		return
	}
	for _, c := range b.inv.under(p) {
		if c.leaf() && !c.Outside {
			if _, done := b.disp[c.Path]; !done {
				b.disp[c.Path] = disposition
			}
		}
	}
}

// scaffoldFiles compares every scaffold file with the original at the same
// path. Base paths are never scaffolded, the ignore file follows its own rule
// and the six architecture slots are decided with their judgement.
func (b *builder) scaffoldFiles() error {
	slots := map[string]bool{}
	for _, rel := range vault.ArchitecturePaths {
		slots[vaultPrefix+rel] = true
	}
	for _, p := range sortedKeys(b.tmpl) {
		if isBasePath(p) || p == steeringIgnorePath || slots[p] {
			continue
		}
		b.scaffold(p)
	}
	// The three files that only a managed, migrated vault holds.
	for _, p := range []string{ManifestPath, RecordPath, CompletionPath} {
		b.plan.Scaffold = append(b.plan.Scaffold, ScaffoldFile{Path: p, Reason: scaffoldNew})
	}
	return nil
}

// scaffold records the scaffold file at p when its bytes are new or differ
// from the original, and gives the original its disposition.
func (b *builder) scaffold(p string) {
	data := b.tmpl[p]
	sum := vault.Revision(data)
	e := b.inv.get(p)
	switch {
	case e == nil:
		b.plan.Scaffold = append(b.plan.Scaffold, ScaffoldFile{Path: p, Reason: scaffoldNew, SHA256: sum})
	case e.readable() && e.SHA256 == sum:
		b.disp[p] = dispIdentical
	case e.Kind == vault.KindFile && (e.Denied || e.Unreadable):
		// The original cannot be compared, so the scaffold file counts as
		// different bytes.
		b.plan.Scaffold = append(b.plan.Scaffold, ScaffoldFile{Path: p, Reason: scaffoldUnreadable, SHA256: sum})
	default:
		b.plan.Scaffold = append(b.plan.Scaffold, ScaffoldFile{Path: p, Reason: scaffoldReplaces, SHA256: sum})
		if e.leaf() {
			if _, done := b.disp[p]; !done {
				b.disp[p] = CategoryTemplates
			}
		}
	}
}

// writeGate applies the policy to every file of the staged vault whose bytes
// differ from the original at the same path or whose path is new: that is the
// scaffold list. An identity carry is not a write. Every write of the store
// is read back, so a read pattern on such a path blocks as well.
func (b *builder) writeGate() error {
	for _, f := range b.plan.Scaffold {
		if v := b.g.CheckWritePaths(b.ctx, []string{f.Path}); len(v) > 0 {
			b.block(Block{Rule: RulePolicyDeniesWrite, Path: f.Path, Pattern: v[0].Pattern,
				Detail: "the policy denies writing this file of the new vault (" + f.Reason + ")"})
			continue
		}
		if v := b.g.CheckReadPaths(b.ctx, []string{f.Path}); len(v) > 0 {
			b.block(Block{Rule: RulePolicyDeniesWrite, Path: f.Path, Pattern: v[0].Pattern,
				Detail: "the policy denies reading this file of the new vault (" + f.Reason + "), and every write is read back"})
		}
	}
	return nil
}
