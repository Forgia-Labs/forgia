package migration

import (
	"fmt"
	"strings"

	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

// The ignore-file rule of the new vault. Patterns are judged only by the
// evaluator of internal/steering (FD-017 SDD-001), called unchanged.

const steeringIgnorePath = steering.VaultIgnorePath // .forgia/.gitignore

// Actions of the rule.
const (
	ignoreActionTemplate = "template"
	ignoreActionCarry    = "carry"
	ignoreActionBlocked  = "blocked"
)

const ownedIgnoreStatement = "Forgia owns " + OwnedSteeringIgnore + ". It re-includes every path below " + SteeringDir +
	"/, so below that directory it also re-includes names that the carried ignore file excludes everywhere. " +
	"The directory did not exist before the migration, so no existing file is affected. The carried ignore file is not edited."

// ignoreState is what the rule leaves for the judgement of single items.
type ignoreState struct {
	// old is the original ignore file when it exists and every line of it
	// can be evaluated; next is the ignore file against which a newly exposed
	// path is judged. With a carried custom file both are the same file.
	old, next *steering.IgnoreFile
	// nested are the paths of the entries named .gitignore below the vault
	// directory, the vault's own ignore file aside.
	nested []string
}

// read returns the bytes of one file through the store and its policy. The
// bytes must be those that the source head lists: a file that changed while
// the plan was computed fails the plan, which is then simply run again.
func (b *builder) read(p string, max int64) (vault.Document, error) {
	doc, err := b.s.ReadFile(b.ctx, p, max)
	if err != nil {
		b.trace("refused", p)
		return doc, err
	}
	b.trace("read", p)
	if e := b.inv.get(p); e != nil && e.readable() && e.SHA256 != doc.Revision {
		return vault.Document{}, vault.Errorf(vault.CodeIO, "%s changed while the plan was computed; run forgia migration plan again", p)
	}
	return doc, nil
}

// patternLines returns the lines of an ignore file that are neither blank
// nor a comment.
func patternLines(data []byte) []string {
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// ignoreRule decides the ignore file of the new vault.
//
//   - absent, or a known generated variant: the template;
//   - the template already: nothing changes;
//   - anything else is custom: carried byte-identical when it excludes both
//     lock paths and excludes none of steering.toml, migration.json,
//     migration-complete.json and the directory steering/; otherwise the
//     migration is blocked with the exact lines.
func (b *builder) ignoreRule() error {
	rep := &b.plan.Gitignore
	template, ok := b.tmpl[steeringIgnorePath]
	if !ok {
		return vault.Errorf(vault.CodeIO, "the embedded vault template has no ignore file")
	}
	templateFile := steering.ParseIgnoreFile(template)
	templateSum := vault.Revision(template)
	for _, e := range b.inv.entries {
		if baseName(e.Path) == ignoreFileName && e.Path != steeringIgnorePath && !e.Outside {
			b.ignore.nested = append(b.ignore.nested, e.Path)
		}
	}
	b.ignore.next = templateFile

	e := b.inv.get(steeringIgnorePath)
	if e == nil {
		rep.Kind, rep.Action = string(steering.VaultIgnoreAbsent), ignoreActionTemplate
		b.plan.Scaffold = append(b.plan.Scaffold, ScaffoldFile{Path: steeringIgnorePath, Reason: scaffoldNew, SHA256: templateSum})
		return nil
	}
	unreadable := func(why string) {
		rep.Kind, rep.Action = string(steering.VaultIgnoreCustom), ignoreActionBlocked
		b.block(Block{Rule: RuleIgnoreUnsupported, Path: steeringIgnorePath,
			Detail: "the ignore file of the vault cannot be evaluated: " + why})
		if !e.Denied {
			b.manual(ManualItem{Path: steeringIgnorePath, Kind: "ignore-file", Form: "vault-ignore-file", Reason: RuleIgnoreUnsupported, Detail: why}, steeringIgnorePath)
		}
	}
	if !e.readable() {
		switch {
		case e.Denied:
			unreadable("the policy denies reading it")
		default:
			unreadable("it is not a regular file that Forgia can read")
		}
		return nil
	}
	doc, err := b.read(steeringIgnorePath, steering.MaxVaultIgnoreBytes)
	if err != nil {
		if !softFailure(err) {
			return err
		}
		unreadable(fmt.Sprintf("it cannot be read (%s)", vault.CodeOf(err)))
		return nil
	}
	report := steering.ClassifyVaultIgnore(doc.Data, true)
	rep.Kind, rep.Variant, rep.SHA256 = string(report.Kind), report.Variant, report.SHA256
	original := steering.ParseIgnoreFile(doc.Data)

	switch report.Kind {
	case steering.VaultIgnoreTemplate:
		rep.Action = ignoreActionTemplate
		b.disp[steeringIgnorePath] = dispIdentical
		b.ignore.old = original
	case steering.VaultIgnoreGenerated:
		rep.Action = ignoreActionTemplate
		kept := map[string]bool{}
		for _, line := range patternLines(template) {
			kept[line] = true
		}
		for _, line := range patternLines(doc.Data) {
			if !kept[line] && kept["/"+line] {
				rep.Narrowed = append(rep.Narrowed, Narrowed{From: line, To: "/" + line})
			}
		}
		b.plan.Scaffold = append(b.plan.Scaffold, ScaffoldFile{Path: steeringIgnorePath, Reason: scaffoldReplaces, SHA256: templateSum})
		b.disp[steeringIgnorePath] = CategoryTemplates
		b.ignore.old = original
	default:
		switch {
		case len(report.Unsupported) > 0:
			rep.Action = ignoreActionBlocked
			var parts []string
			for _, l := range report.Unsupported {
				rep.Lines = append(rep.Lines, Line{Number: l.Number, Text: l.Text})
				parts = append(parts, fmt.Sprintf("line %d %q cannot be evaluated", l.Number, l.Text))
			}
			b.block(Block{Rule: RuleIgnoreUnsupported, Path: steeringIgnorePath, Lines: rep.Lines, Detail: strings.Join(parts, "; ")})
			b.manual(ManualItem{Path: steeringIgnorePath, Kind: "ignore-file", Form: "vault-ignore-file", Reason: RuleIgnoreUnsupported,
				Detail: strings.Join(parts, "; ")}, steeringIgnorePath)
			// The original cannot be evaluated, so no path is judged against it.
		case len(report.Blocking) > 0:
			rep.Action = ignoreActionBlocked
			var parts []string
			seen := map[int]bool{}
			for _, f := range report.Blocking {
				parts = append(parts, f.Text())
				if f.Line.Number != 0 && !seen[f.Line.Number] {
					seen[f.Line.Number] = true
					rep.Lines = append(rep.Lines, Line{Number: f.Line.Number, Text: f.Line.Text})
				}
			}
			detail := strings.Join(parts, "; ") + ". Forgia never edits a custom ignore file; use the lines of the current template (" +
				strings.Join(patternLines(template), ", ") + ")"
			b.block(Block{Rule: RuleIgnoreBlocksResume, Path: steeringIgnorePath, Lines: rep.Lines, Detail: detail})
			b.manual(ManualItem{Path: steeringIgnorePath, Kind: "ignore-file", Form: "vault-ignore-file", Reason: RuleIgnoreBlocksResume,
				Detail: strings.Join(parts, "; ")}, steeringIgnorePath)
			// Until the file is repaired there is no new ignore file. Items are
			// judged against the template, which the repair names.
			b.ignore.old = original
		default:
			rep.Action = ignoreActionCarry
			rep.OwnedFiles = []string{OwnedSteeringIgnore}
			rep.Statement = ownedIgnoreStatement
			b.plan.Carry = append(b.plan.Carry, FileRef{Path: steeringIgnorePath, SHA256: e.SHA256})
			b.disp[steeringIgnorePath] = dispCarry
			b.present[steeringIgnorePath] = e.SHA256
			b.plan.Scaffold = append(b.plan.Scaffold, ScaffoldFile{Path: OwnedSteeringIgnore, Reason: scaffoldNew})
			// The same file before and after: no path becomes exposed.
			b.ignore.old, b.ignore.next = original, original
		}
	}
	return nil
}

// exposed reports a file that the original ignore file excluded and that the
// ignore file of the new vault does not exclude.
func (b *builder) exposed(p string) bool {
	if b.ignore.old == nil || b.ignore.next == nil || b.ignore.old == b.ignore.next {
		return false
	}
	rel := ignoreRel(p)
	before, err := b.ignore.old.Ignored(rel, false)
	if err != nil || !before.Ignored {
		return false
	}
	after, err := b.ignore.next.Ignored(rel, false)
	return err != nil || !after.Ignored
}

// exposedAmong returns the files of an item that would become exposed.
func (b *builder) exposedAmong(paths []string) []string {
	var out []string
	for _, p := range paths {
		if b.exposed(p) {
			out = append(out, p)
		}
	}
	return out
}

// nestedIgnore returns the nested ignore files in whose scope an item lies:
// those in a directory above the path and, for a directory item, those in it
// or below it.
func (b *builder) nestedIgnore(p string, isDir bool) []string {
	var out []string
	for _, f := range b.ignore.nested {
		dir := parentDir(f)
		switch {
		case strings.HasPrefix(p, dir+"/"):
			out = append(out, f)
		case isDir && (dir == p || strings.HasPrefix(dir, p+"/")):
			out = append(out, f)
		}
	}
	return out
}
