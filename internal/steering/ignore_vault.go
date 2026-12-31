package steering

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"strings"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Classification of the ignore file of a vault, .forgia/.gitignore (FD-017).
// FD-017 SDD-001 owns this file; see ignore.go. Every path below is relative
// to .forgia/, the directory of that ignore file.

// VaultIgnorePath is the ignore file of a vault.
const VaultIgnorePath = vault.VaultDir + "/.gitignore"

// MaxVaultIgnoreBytes bounds the ignore file a caller reads for
// ClassifyVaultIgnore.
const MaxVaultIgnoreBytes = 1 << 20

// VaultIgnoreKind says which file a vault holds.
type VaultIgnoreKind string

const (
	// VaultIgnoreAbsent: the vault has no ignore file.
	VaultIgnoreAbsent VaultIgnoreKind = "absent"
	// VaultIgnoreTemplate: the bytes of the current embedded template.
	VaultIgnoreTemplate VaultIgnoreKind = "template"
	// VaultIgnoreGenerated: the bytes an earlier `forgia init` generated.
	VaultIgnoreGenerated VaultIgnoreKind = "generated"
	// VaultIgnoreCustom: anything else.
	VaultIgnoreCustom VaultIgnoreKind = "custom"
)

// Known generated variants, by the SHA-256 of their bytes.
const (
	VaultIgnoreVariantV070 = "v0.7.0"         // three lines
	VaultIgnoreVariantV080 = "v0.8.0..v0.9.1" // five lines
)

var generatedIgnoreVariants = map[string]string{
	"36e87883fac68545b31db95ab0996a9b16e2da7eb9e0e459a757477826780d3d": VaultIgnoreVariantV070,
	"7c44ce6781e5b2f98e37f5aebb4911d609a9ee449f556377779e4ece1d10f6f6": VaultIgnoreVariantV080,
}

// VaultIgnoreFindingKind names what a finding says.
type VaultIgnoreFindingKind string

const (
	// IgnoreLockNotExcluded: a lock file is not excluded, so a clone can carry
	// it. The finding has a path. Its line is the negation that re-includes the
	// lock, and is empty when no pattern excludes the lock at all. It blocks a
	// clone resume.
	IgnoreLockNotExcluded VaultIgnoreFindingKind = "lock_not_excluded"
	// IgnoreExcludesRequired: the line excludes a file or directory that a
	// clone needs. It blocks a clone resume.
	IgnoreExcludesRequired VaultIgnoreFindingKind = "excludes_required"
	// IgnoreNarrowOrReinclude: the pattern of the line is not bound to another
	// place of the vault root and can therefore match a path below steering/
	// (for example "run/", "logs/" or "*.pid"). It does not by itself fail the
	// two conditions; the caller decides to narrow the pattern or to
	// re-include the paths below steering/.
	IgnoreNarrowOrReinclude VaultIgnoreFindingKind = "narrow_or_reinclude"
)

// VaultIgnoreFinding is one finding. Path is relative to .forgia/. Line is
// the exact line of the file; its Number is 0 for a missing exclusion.
type VaultIgnoreFinding struct {
	Kind VaultIgnoreFindingKind
	Path string
	Line IgnoreLine
}

// VaultIgnoreReport is the classification of one vault ignore file.
type VaultIgnoreReport struct {
	Kind VaultIgnoreKind
	// Variant names the known generated variant; "" for another kind.
	Variant string
	// SHA256 is the digest of the bytes; "" when the file is absent.
	SHA256 string
	// Blocking holds what blocks a clone resume: a lock path that is not
	// excluded, and every line that excludes steering.toml, migration.json,
	// migration-complete.json or the directory steering/.
	Blocking []VaultIgnoreFinding
	// Narrow holds the lines whose pattern can match below steering/.
	Narrow []VaultIgnoreFinding
	// Unsupported holds the lines that cannot be evaluated. When it is not
	// empty nothing was judged: Blocking and Narrow are empty and the caller
	// must not read that as "no finding".
	Unsupported []IgnoreLine
}

// Paths of the two conditions, relative to .forgia/.
var (
	vaultLockPaths     = []string{".authoring.lock", "archive/.archive.lock"}
	vaultRequiredFiles = []string{"steering.toml", "migration.json", "migration-complete.json"}
)

const vaultSteeringDir = "steering"

// vaultIgnoreTemplate returns the bytes of the embedded template.
func vaultIgnoreTemplate() []byte {
	data, err := fs.ReadFile(forgia.VaultTemplateFS(), ".gitignore")
	if err != nil {
		panic("embedded vault ignore template missing: " + err.Error())
	}
	return data
}

// VaultIgnoreTemplateLines returns the pattern lines of the current template
// (no comment, no blank line), in file order: the lines a repair uses.
func VaultIgnoreTemplateLines() []string {
	var out []string
	for _, line := range strings.Split(string(vaultIgnoreTemplate()), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// ClassifyVaultIgnore classifies the ignore file of a vault and reports what
// blocks resuming the vault from a clone. present is false when the vault
// has no ignore file; data is then not read. The function reads no file.
//
// The two conditions of FD-017 are judged with the evaluator of this package:
// the file must exclude .authoring.lock and archive/.archive.lock, and must
// exclude none of steering.toml, migration.json, migration-complete.json and
// the directory steering/. Patterns that can match below steering/ are
// reported separately in Narrow.
func ClassifyVaultIgnore(data []byte, present bool) VaultIgnoreReport {
	if !present {
		out := VaultIgnoreReport{Kind: VaultIgnoreAbsent}
		for _, p := range vaultLockPaths {
			out.Blocking = append(out.Blocking, VaultIgnoreFinding{Kind: IgnoreLockNotExcluded, Path: p})
		}
		return out
	}
	out := VaultIgnoreReport{Kind: VaultIgnoreCustom, SHA256: vault.Revision(data)}
	if bytes.Equal(data, vaultIgnoreTemplate()) {
		out.Kind = VaultIgnoreTemplate
	} else if name, ok := generatedIgnoreVariants[out.SHA256]; ok {
		out.Kind, out.Variant = VaultIgnoreGenerated, name
	}
	file := ParseIgnoreFile(data)
	if out.Unsupported = file.Unsupported(); len(out.Unsupported) > 0 {
		return out
	}
	// With no unsupported line and fixed valid paths, Ignored cannot fail.
	for _, p := range vaultLockPaths {
		if v, _ := file.Ignored(p, false); !v.Ignored {
			// v.Line is the negation that re-includes the lock, or the zero
			// line when no pattern excludes it at all.
			out.Blocking = append(out.Blocking, VaultIgnoreFinding{Kind: IgnoreLockNotExcluded, Path: p, Line: v.Line})
		}
	}
	for _, p := range vaultRequiredFiles {
		if v, _ := file.Ignored(p, false); v.Ignored {
			out.Blocking = append(out.Blocking, VaultIgnoreFinding{Kind: IgnoreExcludesRequired, Path: p, Line: v.Line})
		}
	}
	if v, _ := file.Ignored(vaultSteeringDir, true); v.Ignored {
		out.Blocking = append(out.Blocking, VaultIgnoreFinding{Kind: IgnoreExcludesRequired, Path: vaultSteeringDir + "/", Line: v.Line})
	}
	for i := range file.rules {
		if r := &file.rules[i]; r.reachesBelow(vaultSteeringDir) {
			out.Narrow = append(out.Narrow, VaultIgnoreFinding{Kind: IgnoreNarrowOrReinclude, Path: vaultSteeringDir + "/", Line: r.line})
		}
	}
	return out
}

// reachesBelow reports whether the pattern of an excluding rule can match a
// path below the top-level directory dir. It is a judgement on the form of
// the pattern, on the cautious side:
//
//   - a pattern without a slash is matched against the base name at any
//     depth, so it can;
//   - a pattern with a slash is bound to the directory of the ignore file. A
//     pattern of one component names a top-level entry only and cannot. With
//     more components it can when its first component is "**", may match dir,
//     or cannot be judged by form (a bracket expression or a backslash).
func (r *ignoreRule) reachesBelow(dir string) bool {
	if r.negative {
		return false
	}
	if r.noSlash {
		return true
	}
	p := r.pattern
	if p[0] == '/' {
		p = p[1:]
	}
	first, _, more := bytes.Cut(p, []byte("/"))
	if !more {
		return false
	}
	if bytes.ContainsAny(first, `[\`) || bytes.Contains(first, []byte("**")) {
		return true
	}
	return wildmatch(first, []byte(dir), true)
}

// Text renders a finding as one phrase for a message.
func (f VaultIgnoreFinding) Text() string {
	switch f.Kind {
	case IgnoreLockNotExcluded:
		if f.Line.Number != 0 {
			return fmt.Sprintf("%s is not excluded: line %d %q re-includes it", f.Path, f.Line.Number, f.Line.Text)
		}
		return fmt.Sprintf("%s is not excluded", f.Path)
	case IgnoreExcludesRequired:
		return fmt.Sprintf("line %d %q excludes %s", f.Line.Number, f.Line.Text, f.Path)
	default:
		return fmt.Sprintf("line %d %q can match below %s", f.Line.Number, f.Line.Text, f.Path)
	}
}

// CloneResumeWarning reads the ignore file of the vault through the store and
// returns the one warning of `forgia steering init`: the lines that block
// resuming the vault from a clone, and the repair. It returns "" when the file
// is the current template, or holds no such line. Nothing is written: the
// ignore file of a project is never edited by Forgia.
func CloneResumeWarning(ctx context.Context, s *vault.Store) string {
	doc, err := s.ReadFile(ctx, VaultIgnorePath, MaxVaultIgnoreBytes)
	var report VaultIgnoreReport
	switch {
	case err == nil:
		report = ClassifyVaultIgnore(doc.Data, true)
	case selectionFileAbsent(err):
		report = ClassifyVaultIgnore(nil, false)
	default:
		return fmt.Sprintf("%s could not be read (%s), so it was not checked for lines that block resuming this vault from a Git clone. %s",
			VaultIgnorePath, vault.CodeOf(err), cloneResumeRepair())
	}
	if report.Kind == VaultIgnoreTemplate {
		return ""
	}
	var parts []string
	for _, line := range report.Unsupported {
		parts = append(parts, fmt.Sprintf("line %d %q cannot be evaluated", line.Number, line.Text))
	}
	if len(report.Blocking) == 0 && len(parts) == 0 {
		return ""
	}
	for _, f := range report.Blocking {
		parts = append(parts, f.Text())
	}
	for _, f := range report.Narrow {
		parts = append(parts, f.Text())
	}
	subject := VaultIgnorePath + " blocks"
	if report.Kind == VaultIgnoreAbsent {
		subject = VaultIgnorePath + " is missing, which blocks"
	}
	return fmt.Sprintf("%s resuming this vault from a Git clone: %s. Forgia did not edit the file. %s",
		subject, strings.Join(parts, "; "), cloneResumeRepair())
}

func cloneResumeRepair() string {
	return fmt.Sprintf("Repair: use the lines of the current template (%s), or run `forgia migration plan`.",
		strings.Join(VaultIgnoreTemplateLines(), ", "))
}
