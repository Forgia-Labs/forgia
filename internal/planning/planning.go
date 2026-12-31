// Package planning composes the policy-checked context that planning methods
// (arch-init, fd-new, ...) receive. Composition is pure: it reads through a
// vault.Store, launches nothing and writes nothing.
package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Size limits. Inputs are never truncated: an input that does not fit is an
// error when required and is omitted (with a warning) when optional.
const (
	MaxFileBytes  = 64 << 10
	MaxTotalBytes = 256 << 10
)

// totalLimit is MaxTotalBytes; a variable only so tests can exercise the
// required-input total limit, which the per-file limit makes unreachable with
// the real constants (two required files of at most 64 KiB each).
var totalLimit = MaxTotalBytes

const (
	constitutionPath = ".forgia/constitution.md"
	denyPath         = ".forgia/guardrails/deny.toml"
)

// MethodContext names the planning method and its extra context inputs.
type MethodContext struct {
	Name         string
	Overview     bool // arch-init: include project overview files
	Architecture bool // arch-update, fd-*: include architecture/contexts

	// Guides names resolved steering guides by ref, in the order they are
	// included (managed vault only, FD-017). A guide that is not named is
	// listed in the index and its text is never read.
	Guides []string
	// GuideAccess is the access to the installed guides of a managed vault;
	// the zero value is the FD-016 resolver and the project store.
	GuideAccess steering.ContextGuides
}

// Composed is the deterministic composed context.
type Composed struct {
	Text     string
	Inputs   []string // project-relative paths included, in order
	Warnings []string // permitted optional inputs omitted for size, by path
	Notices  []string // other warnings, as complete sentences
	managed  bool
}

// UsageError is a composition failure caused by what the caller asked for (a
// guide named in an unmanaged vault, an unknown, repeated or malformed guide
// ref). The command reports it as a usage error (exit 2).
type UsageError struct{ Err error }

func (e *UsageError) Error() string { return e.Err.Error() }

// Unwrap exposes the cause.
func (e *UsageError) Unwrap() error { return e.Err }

const (
	devGuideDir = ".forgia/dev-guide"
	// indexHeading opens the section that lists the resolved guides of a
	// managed vault. The section holds no guide text.
	indexHeading = "## Steering guides (index)"
)

// input is one candidate file in priority order.
type input struct {
	path     string
	role     string // human role, used in required-input errors
	required bool
	heading  string // section heading; empty means "## <path>"
	suffix   string // appended after the content

	generated *string              // a rendered section instead of a file (managed vault)
	guide     *steering.GuideEntry // a named steering guide (managed vault)
}

// overviewFiles are the project overview inputs of arch-init.
var overviewFiles = []string{
	"README.md", "ARCHITECTURE.md", "docs/ARCHITECTURE.md", "go.mod", "package.json",
	"Cargo.toml", "pyproject.toml", "requirements.txt", "pom.xml", "build.gradle",
}

// ComposeContext builds the context for m from store. The deny policy is
// loaded first; an unreadable or malformed policy fails the composition.
func ComposeContext(ctx context.Context, store *vault.Store, m MethodContext) (Composed, error) {
	if store == nil {
		return Composed{}, errors.New("compose context: no project store")
	}
	if _, err := store.Policy(); err != nil {
		return Composed{}, fmt.Errorf("compose context: load deny policy: %w", err)
	}

	managed, err := steering.ManagedVault(store)
	if err != nil {
		return Composed{}, fmt.Errorf("compose context: inspect %s: %w", steering.ProjectManifestPath, err)
	}
	if managed {
		composed, err := composeManaged(ctx, store, m)
		composed.managed = err == nil
		return composed, err
	}
	if len(m.Guides) > 0 {
		return Composed{}, &UsageError{fmt.Errorf("compose context: a guide can be named only in a managed vault (one with %s)", steering.ProjectManifestPath)}
	}

	candidates := []input{
		{path: constitutionPath, role: "constitution", required: true, heading: "## Constitution"},
		{path: denyPath, role: "deny policy", required: true, heading: "## Security Guardrails — MANDATORY",
			suffix: "\nNEVER read secrets, NEVER execute key export commands, NEVER write to .env or forgia meta files."},
	}
	dirs := []struct{ dir, suffix string }{
		{devGuideDir + "/principles", ".md"},
		{devGuideDir + "/lang", ".md"},
	}
	if m.Architecture {
		dirs = append(dirs, struct{ dir, suffix string }{".forgia/architecture", ".yaml"},
			struct{ dir, suffix string }{".forgia/contexts", ".yaml"})
	}
	for _, d := range dirs {
		found, err := enumerate(ctx, store, d.dir, d.suffix)
		if err != nil {
			return Composed{}, err
		}
		candidates = append(candidates, found...)
	}
	if m.Overview {
		for _, p := range overviewFiles {
			candidates = append(candidates, input{path: p})
		}
	}

	return assemble(ctx, store, candidates, nil)
}

// composeManaged builds the context of a managed vault (FD-017). The Dev
// Guide is neither listed nor read. After the constitution and the deny policy
// come the index of the resolved guides (no guide text) and the guides the
// caller named, then the architecture and overview inputs as in an unmanaged
// vault. The resolver's integrity read covers every indexed guide; a content
// read happens once, and only for a named guide.
func composeManaged(ctx context.Context, store *vault.Store, m MethodContext) (Composed, error) {
	index, err := m.GuideAccess.Index(ctx, store)
	if err != nil {
		return Composed{}, fmt.Errorf("compose context: resolve steering: %w", err)
	}
	named, err := index.Select(m.Guides)
	if err != nil {
		return Composed{}, &UsageError{fmt.Errorf("compose context: %w", err)}
	}
	section, err := indexSection(index)
	if err != nil {
		return Composed{}, fmt.Errorf("compose context: render steering index: %w", err)
	}
	candidates := []input{
		{path: constitutionPath, role: "constitution", required: true, heading: "## Constitution"},
		{path: denyPath, role: "deny policy", required: true, heading: "## Security Guardrails — MANDATORY",
			suffix: "\nNEVER read secrets, NEVER execute key export commands, NEVER write to .env or forgia meta files."},
		{role: "steering index", required: true, generated: &section},
	}
	for i := range named {
		candidates = append(candidates, input{path: named[i].Path, role: "guide " + named[i].Ref, required: true, guide: &named[i]})
	}
	if m.Architecture {
		for _, d := range []struct{ dir, suffix string }{{".forgia/architecture", ".yaml"}, {".forgia/contexts", ".yaml"}} {
			found, err := enumerate(ctx, store, d.dir, d.suffix)
			if err != nil {
				return Composed{}, err
			}
			candidates = append(candidates, found...)
		}
	}
	if m.Overview {
		for _, p := range overviewFiles {
			candidates = append(candidates, input{path: p})
		}
	}
	out, err := assemble(ctx, store, candidates, &m.GuideAccess)
	if err != nil {
		return Composed{}, err
	}
	// A Dev Guide left in a managed vault is not read; only the existence of
	// the directory entry is tested.
	if left, err := store.Exists(devGuideDir); left || vault.CodeOf(err) == vault.CodeConflict {
		out.Notices = append(out.Notices, "the managed vault still holds "+devGuideDir+"/, which is not read or listed; run `forgia migration plan`")
	} else if err != nil {
		return Composed{}, fmt.Errorf("compose context: inspect %s: %w", devGuideDir, err)
	}
	return out, nil
}

// indexSection renders the index of the resolved guides: the pins revision
// and one JSON object per guide with the fields of the index. It holds no
// guide text.
func indexSection(index steering.GuideIndex) (string, error) {
	var b strings.Builder
	b.WriteString(indexHeading + "\n")
	b.WriteString("Pins revision: " + index.PinsRevision + "\n")
	if len(index.Guides) == 0 {
		b.WriteString("No guide is selected.")
		return b.String(), nil
	}
	b.WriteString("These guides are installed and verified. Their text is not part of this context unless the guide was named: " +
		"`forgia skill --guide REF`, or the `guides` argument of `forgia_vault_authoring_context`.")
	for _, g := range index.Guides {
		var line bytes.Buffer
		enc := json.NewEncoder(&line)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(g); err != nil {
			return "", err
		}
		b.WriteString("\n- " + strings.TrimRight(line.String(), "\n"))
	}
	return b.String(), nil
}

// assemble reads the candidates in order and joins them under the size
// limits. guides is the access for candidates that are named guides.
func assemble(ctx context.Context, store *vault.Store, candidates []input, guides *steering.ContextGuides) (Composed, error) {
	var (
		out   Composed
		parts []string
		total int
	)
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return Composed{}, fmt.Errorf("compose context: %w", err)
		}
		if c.generated != nil {
			// a section Forgia renders itself: counted, never a project input
			if total+len(*c.generated) > totalLimit {
				return Composed{}, fmt.Errorf("compose context: required %s exceeds the %d byte total limit", c.role, totalLimit)
			}
			total += len(*c.generated)
			parts = append(parts, *c.generated)
			continue
		}
		if c.guide != nil {
			// a named guide: its size is known from the verified index, so a
			// guide that does not fit is refused before its one content read
			if c.guide.Size > MaxFileBytes {
				return Composed{}, fmt.Errorf("compose context: required %s exceeds the %d byte limit", c.role, MaxFileBytes)
			}
			if total+int(c.guide.Size) > totalLimit {
				return Composed{}, fmt.Errorf("compose context: required %s exceeds the %d byte total limit", c.role, totalLimit)
			}
			doc, err := guides.Content(ctx, store, *c.guide, MaxFileBytes+1)
			if err != nil {
				return Composed{}, fmt.Errorf("compose context: read %s: %w", c.path, err)
			}
			total += len(doc.Data)
			out.Inputs = append(out.Inputs, c.path)
			parts = append(parts, "## "+c.path+"\n"+string(doc.Data))
			continue
		}
		data, status, err := load(ctx, store, c.path)
		if err != nil {
			return Composed{}, fmt.Errorf("compose context: read %s: %w", c.path, err)
		}
		switch status {
		case statusOK:
		case statusTooLarge:
			if c.required {
				return Composed{}, fmt.Errorf("compose context: required %s exceeds the %d byte limit", c.role, MaxFileBytes)
			}
			out.Warnings = append(out.Warnings, c.path)
			continue
		default: // missing, denied, symlink, non-regular
			if c.required {
				return Composed{}, fmt.Errorf("compose context: required %s is %s", c.role, status)
			}
			continue
		}
		if total+len(data) > totalLimit {
			if c.required {
				return Composed{}, fmt.Errorf("compose context: required %s exceeds the %d byte total limit", c.role, totalLimit)
			}
			out.Warnings = append(out.Warnings, c.path)
			continue
		}
		total += len(data)
		out.Inputs = append(out.Inputs, c.path)
		heading := c.heading
		if heading == "" {
			heading = "## " + c.path
		}
		parts = append(parts, heading+"\n"+string(data)+c.suffix)
	}
	out.Text = strings.Join(parts, "\n\n")
	return out, nil
}

type status string

const (
	statusOK       status = "ok"
	statusTooLarge status = "too large"
	statusMissing  status = "missing"
	statusDenied   status = "denied by policy"
	statusInvalid  status = "not a regular file"
)

// load reads one project file through the store: policy first, then the entry
// type (symlinks and non-regular files are skipped, never followed), then a
// read bounded to MaxFileBytes+1 so that an oversize file is recognised by its
// length and never truncated. A non-policy, non-missing failure is returned as
// an error: it must not be mistaken for an absent input.
func load(ctx context.Context, store *vault.Store, rel string) ([]byte, status, error) {
	if err := store.CheckRead(rel); err != nil {
		var ve *vault.Error
		if errors.As(err, &ve) && ve.Code == vault.CodePolicyDenied {
			return nil, statusDenied, nil
		}
		return nil, "", err
	}
	exists, err := store.Exists(rel)
	if err != nil {
		var ve *vault.Error
		if errors.As(err, &ve) && ve.Code == vault.CodeConflict {
			return nil, statusInvalid, nil // symlink or non-directory component
		}
		return nil, "", err
	}
	if !exists {
		return nil, statusMissing, nil
	}
	doc, err := store.ReadFile(ctx, rel, MaxFileBytes+1)
	if err != nil {
		var ve *vault.Error
		if errors.As(err, &ve) {
			switch ve.Code {
			case vault.CodePolicyDenied:
				return nil, statusDenied, nil
			case vault.CodeConflict:
				return nil, statusInvalid, nil
			case vault.CodeInvalidInput:
				// Existence and policy were verified above, so the only remaining
				// invalid-input cause is a file larger than even MaxFileBytes+1.
				return nil, statusTooLarge, nil
			}
		}
		return nil, "", err
	}
	if len(doc.Data) > MaxFileBytes {
		return nil, statusTooLarge, nil
	}
	return doc.Data, statusOK, nil
}

// enumerate lists the regular files of dir with the given suffix, sorted. A
// missing, denied or symlinked directory yields nothing; denied or non-regular
// entries are skipped. Any other failure (I/O) is an error.
func enumerate(ctx context.Context, store *vault.Store, dir, suffix string) ([]input, error) {
	entries, err := store.ReadDir(ctx, dir)
	if err != nil {
		var ve *vault.Error
		if errors.As(err, &ve) {
			switch ve.Code {
			case vault.CodeInvalidInput, vault.CodeConflict, vault.CodePolicyDenied:
				return nil, nil
			}
		}
		return nil, fmt.Errorf("compose context: list %s: %w", dir, err)
	}
	var out []input
	for _, e := range entries { // ReadDir returns entries sorted by name
		if e.Kind != vault.KindFile || !strings.HasSuffix(e.Name, suffix) {
			continue
		}
		p := dir + "/" + e.Name
		if store.CheckRead(p) != nil {
			continue
		}
		out = append(out, input{path: p})
	}
	return out, nil
}
