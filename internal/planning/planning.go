// Package planning composes the policy-checked context that planning methods
// (arch-init, fd-new, ...) receive. Composition is pure: it reads through a
// vault.Store, launches nothing and writes nothing.
package planning

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
}

// Composed is the deterministic composed context.
type Composed struct {
	Text     string
	Inputs   []string // project-relative paths included, in order
	Warnings []string // permitted optional inputs omitted for size, by path
}

// input is one candidate file in priority order.
type input struct {
	path     string
	role     string // human role, used in required-input errors
	required bool
	heading  string // section heading; empty means "## <path>"
	suffix   string // appended after the content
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

	candidates := []input{
		{path: constitutionPath, role: "constitution", required: true, heading: "## Constitution"},
		{path: denyPath, role: "deny policy", required: true, heading: "## Security Guardrails — MANDATORY",
			suffix: "\nNEVER read secrets, NEVER execute key export commands, NEVER write to .env or forgia meta files."},
	}
	dirs := []struct{ dir, suffix string }{
		{".forgia/dev-guide/principles", ".md"},
		{".forgia/dev-guide/lang", ".md"},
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
		for _, p := range []string{
			"README.md", "ARCHITECTURE.md", "docs/ARCHITECTURE.md", "go.mod", "package.json",
			"Cargo.toml", "pyproject.toml", "requirements.txt", "pom.xml", "build.gradle",
		} {
			candidates = append(candidates, input{path: p})
		}
	}

	var (
		out   Composed
		parts []string
		total int
	)
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return Composed{}, fmt.Errorf("compose context: %w", err)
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
