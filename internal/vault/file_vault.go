package vault

import (
	"bytes"
	"context"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// FileVault implements Vault by reading/writing .forgia/ files on disk.
type FileVault struct {
	dir    string // absolute path to .forgia/
	logger *slog.Logger
	src    PairedSource // optional paired features source (OpenWithPaired)
	watch  LockObserver // nil outside tests (SetLockObserver)
}

// Dir returns the absolute path to the .forgia/ directory.
func (v *FileVault) Dir() string {
	return v.dir
}

// Open opens an existing .forgia/ vault at the given directory.
// Returns an error if the vault doesn't exist — use InitVault to create one.
func Open(dir string) (Vault, error) {
	forgiaDir := filepath.Join(dir, ".forgia")
	info, err := os.Stat(forgiaDir)
	if err != nil {
		return nil, fmt.Errorf("vault not found at %s: %w (run 'forgia init' first)", forgiaDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", forgiaDir)
	}

	return &FileVault{
		dir:    forgiaDir,
		logger: slog.With("component", "vault"),
	}, nil
}

// OpenWithPaired opens an existing vault like Open and appends the paired
// features of src after the legacy items in listings and lookups.
func OpenWithPaired(dir string, src PairedSource) (Vault, error) {
	v, err := Open(dir)
	if err != nil {
		return nil, err
	}
	v.(*FileVault).src = src
	return v, nil
}

// InitVault creates and initializes a new .forgia/ vault at the given directory.
// Use this when the vault doesn't exist yet. Use Open() for existing vaults.
func InitVault(ctx context.Context, dir string, opts InitOptions) (Vault, error) {
	forgiaDir := filepath.Join(dir, ".forgia")
	if err := os.MkdirAll(forgiaDir, 0o755); err != nil {
		return nil, fmt.Errorf("create vault dir: %w", err)
	}

	fv := &FileVault{
		dir:    forgiaDir,
		logger: slog.With("component", "vault"),
	}
	if err := fv.Init(ctx, opts); err != nil {
		return nil, err
	}
	return fv, nil
}

// Init scaffolds .forgia/ in the given directory. A vault directory that
// exists is written under its vault lock, from the first check to the last
// write (FD-017): a vault whose migration is not completed is refused with
// the migration_pending conflict before the first directory or a lock file
// is created, and whether the vault is managed is read inside the lock, so
// an Init that waited for a migration follows the vault that is there when
// it writes. A vault directory that does not exist yet has no lock.
func (v *FileVault) Init(ctx context.Context, opts InitOptions) error {
	return v.WithVaultLock(ctx, func() error { return v.initLocked(ctx, opts) })
}

// initLocked is Init under the held vault lock (or for a new vault).
func (v *FileVault) initLocked(ctx context.Context, opts InitOptions) error {
	dirs := []string{
		"fd", "fd/_templates",
		"sdd", "sdd/_templates",
		"ops", "ops/_templates",
		"architecture", "architecture/contexts",
		"dev-guide", "dev-guide/principles", "dev-guide/lang",
		"guardrails",
		"logs",
	}
	// A managed vault (one that holds steering.toml) takes its guides from
	// steering packages: no dev-guide directory is created in it (FD-017).
	// The file is tested directly; this package does not import the steering
	// package.
	_, statErr := os.Lstat(filepath.Join(v.dir, "steering.toml"))
	managed := statErr == nil

	for _, d := range dirs {
		if managed && (d == "dev-guide" || strings.HasPrefix(d, "dev-guide/")) {
			continue
		}
		path := filepath.Join(v.dir, d)
		if err := os.MkdirAll(path, 0o755); err != nil {
			return fmt.Errorf("create dir %s: %w", d, err)
		}
	}

	// Create minimal constitution.
	constitutionPath := filepath.Join(v.dir, "constitution.md")
	if _, err := os.Stat(constitutionPath); os.IsNotExist(err) {
		content := fmt.Sprintf("# %s — Constitution\n\nProject standards and rules.\n", opts.ProjectName)
		if err := os.WriteFile(constitutionPath, []byte(content), 0o644); err != nil {
			return fmt.Errorf("write constitution: %w", err)
		}
	}

	// Create minimal guardrails.
	denyPath := filepath.Join(v.dir, "guardrails", "deny.toml")
	if _, err := os.Stat(denyPath); os.IsNotExist(err) {
		if err := os.WriteFile(denyPath, []byte("# Guardrails — deny rules\n"), 0o644); err != nil {
			return fmt.Errorf("write deny.toml: %w", err)
		}
	}

	v.logger.InfoContext(ctx, "vault initialized", "dir", v.dir, "project", opts.ProjectName)
	return nil
}

// FDs returns an iterator over all FD files, then the paired features of the
// source (a source error is logged and the paired items skipped).
func (v *FileVault) FDs() iter.Seq[*FD] {
	return func(yield func(*FD) bool) {
		for fd := range v.legacyFDs() {
			if !yield(fd) {
				return
			}
		}
		if !v.pairedPresent() {
			return
		}
		paired, err := v.src.PairedFDs(context.Background())
		if err != nil {
			v.logger.Warn("failed to list paired FDs", "error", err)
			return
		}
		for _, fd := range paired {
			if !yield(fd) {
				return
			}
		}
	}
}

func (v *FileVault) legacyFDs() iter.Seq[*FD] {
	return func(yield func(*FD) bool) {
		fdDir := filepath.Join(v.dir, "fd")
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			v.logger.Warn("failed to read fd directory", "dir", fdDir, "error", err)
			return
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "FD-") || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			fd, err := v.parseFDFile(filepath.Join(fdDir, e.Name()))
			if err != nil {
				v.logger.Warn("failed to parse FD file", "file", e.Name(), "error", err)
				continue
			}
			if !yield(fd) {
				return
			}
		}
	}
}

// ListFDs returns all FDs as a slice. With a paired source the paired items
// follow the legacy ones; an identity present in both layouts is a conflict
// and a source error fails the listing.
func (v *FileVault) ListFDs(ctx context.Context) ([]*FD, error) {
	var fds []*FD
	for fd := range v.legacyFDs() {
		fds = append(fds, fd)
	}
	if !v.pairedPresent() {
		return fds, nil
	}
	paired, err := v.src.PairedFDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range paired {
		if legacyFDOccupies(fds, p.ID) {
			return nil, Errorf(CodeConflict, "FD %s exists in the legacy and the paired layout; resolve the duplicate identity first", p.ID)
		}
	}
	return append(fds, paired...), nil
}

// pairedPresent reports that a source is configured and the fd directory holds
// a folder named like an FD identifier; a legacy-only vault never consults the
// source, so it behaves exactly as without one.
func (v *FileVault) pairedPresent() bool {
	if v.src == nil {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(v.dir, "fd"))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if ValidateID(DocFD, e.Name()) == nil {
			return true
		}
	}
	return false
}

// legacyFDOccupies reports whether a legacy FD declares id or has it as file
// stem (including slugged names).
func legacyFDOccupies(fds []*FD, id string) bool {
	for _, fd := range fds {
		if fd.ID == id {
			return true
		}
		stem := strings.TrimSuffix(filepath.Base(fd.FilePath), filepath.Ext(fd.FilePath))
		if stem == id || strings.HasPrefix(stem, id+"-") {
			return true
		}
	}
	return false
}

// GetFD returns a single FD by ID. An ID found in both layouts is a conflict.
func (v *FileVault) GetFD(ctx context.Context, id string) (*FD, error) {
	var legacy []*FD
	for fd := range v.legacyFDs() {
		legacy = append(legacy, fd)
	}
	var found *FD
	for _, fd := range legacy {
		if fd.ID == id {
			found = fd
			break
		}
	}
	if v.pairedPresent() {
		paired, err := v.src.PairedFDs(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range paired {
			if p.ID != id {
				continue
			}
			if found != nil || legacyFDOccupies(legacy, id) {
				return nil, Errorf(CodeConflict, "FD %s exists in the legacy and the paired layout; resolve the duplicate identity first", id)
			}
			return p, nil
		}
	}
	if found != nil {
		return found, nil
	}
	return nil, fmt.Errorf("FD %q not found", id)
}

// createFD writes a new FD file. The caller holds the vault lock (CreateFD).
func (v *FileVault) createFD(_ context.Context, fd *FD) error {
	if err := validateID(fd.ID); err != nil {
		return fmt.Errorf("invalid FD: %w", err)
	}
	if pairedFolderExists(v.dir, "fd", fd.ID) {
		return Errorf(CodeConflict, "FD %s is a paired feature folder; its identity is occupied", fd.ID)
	}
	path := filepath.Join(v.dir, "fd", fd.ID+".md")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("FD %q already exists at %s", fd.ID, path)
	}

	// Create the SDD subdirectory for this FD.
	sddDir := filepath.Join(v.dir, "sdd", fd.ID)
	if err := os.MkdirAll(sddDir, 0o755); err != nil {
		return fmt.Errorf("create SDD dir: %w", err)
	}

	return v.writeFrontmatterFile(path, fd, fmt.Sprintf("# %s: %s\n", fd.ID, fd.Title))
}

// updateFD overwrites an existing FD file, preserving the markdown body. The
// caller holds the vault lock (UpdateFD, UpdateFDFunc, RejectCompetitors).
func (v *FileVault) updateFD(_ context.Context, fd *FD) error {
	path := fd.FilePath
	if IsPairedPath(path) || pairedFolderExists(v.dir, "fd", fd.ID) {
		return Errorf(CodePreconditionFailed, "FD %s is a paired contract; use forgia contract update (content) or forgia lifecycle set (status)", fd.ID)
	}
	if path == "" {
		path = filepath.Join(v.dir, "fd", fd.ID+".md")
	}

	_, body, err := v.readFrontmatterFile(path)
	if err != nil {
		return fmt.Errorf("read existing FD %q: %w", fd.ID, err)
	}

	return v.writeFrontmatterFile(path, fd, body)
}

// SDDs returns an iterator over all SDDs for a given FD, then the paired SDDs
// of the source (a source error is logged and the paired items skipped).
func (v *FileVault) SDDs(fdID string) iter.Seq[*SDD] {
	return func(yield func(*SDD) bool) {
		for sdd := range v.legacySDDs(fdID) {
			if !yield(sdd) {
				return
			}
		}
		if v.src == nil || !pairedFolderExists(v.dir, "fd", fdID) {
			return
		}
		paired, err := v.src.PairedSDDs(context.Background(), fdID)
		if err != nil {
			v.logger.Warn("failed to list paired SDDs", "fd", fdID, "error", err)
			return
		}
		for _, sdd := range paired {
			if !yield(sdd) {
				return
			}
		}
	}
}

func (v *FileVault) legacySDDs(fdID string) iter.Seq[*SDD] {
	return func(yield func(*SDD) bool) {
		sddDir := filepath.Join(v.dir, "sdd", fdID)
		entries, err := os.ReadDir(sddDir)
		if err != nil {
			if !os.IsNotExist(err) {
				v.logger.Warn("failed to read sdd directory", "dir", sddDir, "error", err)
			}
			return
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), "_") {
				continue
			}
			path := filepath.Join(sddDir, e.Name())
			sdd, err := v.parseSDDFile(path)
			if err != nil {
				v.logger.Warn("failed to parse SDD file", "file", e.Name(), "error", err)
				continue
			}
			if !yield(sdd) {
				return
			}
		}
	}
}

// ListSDDs returns all SDDs for a given FD. Under a paired FD the paired SDDs
// follow the legacy ones; legacy SDD files under a paired FD are a conflict
// and a source error fails the listing.
func (v *FileVault) ListSDDs(ctx context.Context, fdID string) ([]*SDD, error) {
	var sdds []*SDD
	for sdd := range v.legacySDDs(fdID) {
		sdds = append(sdds, sdd)
	}
	if v.src == nil || !pairedFolderExists(v.dir, "fd", fdID) {
		return sdds, nil
	}
	if len(sdds) > 0 {
		return nil, Errorf(CodeConflict, "legacy SDDs exist under paired FD %s; resolve the duplicate identity first", fdID)
	}
	return v.src.PairedSDDs(ctx, fdID)
}

// GetSDD returns a single SDD by FD ID and SDD ID.
func (v *FileVault) GetSDD(ctx context.Context, fdID, sddID string) (*SDD, error) {
	sdds, err := v.ListSDDs(ctx, fdID)
	if err != nil {
		return nil, err
	}
	for _, sdd := range sdds {
		if sdd.ID == sddID {
			return sdd, nil
		}
	}
	return nil, fmt.Errorf("SDD %q not found in FD %q", sddID, fdID)
}

// createSDD writes a new SDD file. The caller holds the vault lock (CreateSDD).
func (v *FileVault) createSDD(_ context.Context, sdd *SDD) error {
	if err := validateID(sdd.ID); err != nil {
		return fmt.Errorf("invalid SDD: %w", err)
	}
	if err := validateID(sdd.FD); err != nil {
		return fmt.Errorf("invalid SDD parent FD: %w", err)
	}
	if pairedFolderExists(v.dir, "fd", sdd.FD) {
		return Errorf(CodePreconditionFailed, "FD %s is a paired contract; create its SDDs with forgia contract create", sdd.FD)
	}

	sddDir := filepath.Join(v.dir, "sdd", sdd.FD)
	if err := os.MkdirAll(sddDir, 0o755); err != nil {
		return fmt.Errorf("create SDD dir: %w", err)
	}

	path := filepath.Join(sddDir, sdd.ID+".md")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("SDD %q already exists at %s", sdd.ID, path)
	}

	return v.writeFrontmatterFile(path, sdd, fmt.Sprintf("# %s: %s\n\n> Parent FD: [[%s]]\n", sdd.ID, sdd.Title, sdd.FD))
}

// updateSDD overwrites an existing SDD file, preserving the markdown body. The
// caller holds the vault lock (UpdateSDD, UpdateSDDFunc).
func (v *FileVault) updateSDD(_ context.Context, sdd *SDD) error {
	path := sdd.FilePath
	if IsPairedPath(path) || pairedFolderExists(v.dir, "fd", sdd.FD) {
		return Errorf(CodePreconditionFailed, "SDD %s belongs to a paired contract; use forgia contract update (content) or forgia lifecycle set (status)", sdd.ID)
	}
	if path == "" {
		path = filepath.Join(v.dir, "sdd", sdd.FD, sdd.ID+".md")
	}

	_, body, err := v.readFrontmatterFile(path)
	if err != nil {
		return fmt.Errorf("read existing SDD %q: %w", sdd.ID, err)
	}

	return v.writeFrontmatterFile(path, sdd, body)
}

// GetArchitecture reads the architecture definition.
func (v *FileVault) GetArchitecture(_ context.Context) (*Architecture, error) {
	path := filepath.Join(v.dir, "architecture", "system.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read architecture: %w", err)
	}

	var arch Architecture
	if err := yaml.Unmarshal(data, &arch); err != nil {
		return nil, fmt.Errorf("parse architecture: %w", err)
	}
	return &arch, nil
}

// ListContexts returns all bounded contexts.
func (v *FileVault) ListContexts(_ context.Context) ([]*BoundedContext, error) {
	ctxDir := filepath.Join(v.dir, "architecture", "contexts")
	entries, err := os.ReadDir(ctxDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read contexts dir: %w", err)
	}

	var contexts []*BoundedContext
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(ctxDir, e.Name()))
		if err != nil {
			continue
		}
		var bc BoundedContext
		if err := yaml.Unmarshal(data, &bc); err != nil {
			continue
		}
		bc.FilePath = filepath.Join(ctxDir, e.Name())
		contexts = append(contexts, &bc)
	}
	return contexts, nil
}

// GetContext returns a single bounded context by name.
func (v *FileVault) GetContext(ctx context.Context, name string) (*BoundedContext, error) {
	contexts, err := v.ListContexts(ctx)
	if err != nil {
		return nil, err
	}
	for _, bc := range contexts {
		if bc.Name == name {
			return bc, nil
		}
	}
	return nil, fmt.Errorf("bounded context %q not found", name)
}

// Constitution returns the raw constitution content.
func (v *FileVault) Constitution(_ context.Context) (string, error) {
	data, err := os.ReadFile(filepath.Join(v.dir, "constitution.md"))
	if err != nil {
		return "", fmt.Errorf("read constitution: %w", err)
	}
	return string(data), nil
}

// GuardrailsRaw returns the raw deny.toml content.
func (v *FileVault) GuardrailsRaw(_ context.Context) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(v.dir, "guardrails", "deny.toml"))
	if err != nil {
		return nil, fmt.Errorf("read guardrails: %w", err)
	}
	return data, nil
}

// Render converts a YAML file to markdown for human review.
func (v *FileVault) Render(_ context.Context, yamlPath string) error {
	// TODO: implement full YAML → MD rendering
	return fmt.Errorf("Render: not yet implemented for %s", yamlPath)
}

// --- validation helpers ---

// validateID checks that an ID is safe for use as a filename.
// Rejects path traversal attempts, absolute paths, and invalid characters.
func validateID(id string) error {
	if id == "" {
		return fmt.Errorf("ID is required")
	}
	if strings.Contains(id, "..") {
		return fmt.Errorf("ID %q contains path traversal", id)
	}
	if strings.ContainsAny(id, "/\\") {
		return fmt.Errorf("ID %q contains path separator", id)
	}
	if filepath.IsAbs(id) {
		return fmt.Errorf("ID %q is an absolute path", id)
	}
	return nil
}

// --- frontmatter parsing helpers ---

// splitFrontmatter splits a "---\nyaml\n---\nbody" document.
func splitFrontmatter(data []byte) (frontmatter, body []byte, err error) {
	const sep = "---"
	content := string(data)

	// Must start with "---".
	if !strings.HasPrefix(strings.TrimSpace(content), sep) {
		return nil, data, fmt.Errorf("no frontmatter found")
	}

	// Find second "---".
	trimmed := strings.TrimSpace(content)
	rest := trimmed[len(sep):]
	idx := strings.Index(rest, "\n"+sep)
	if idx < 0 {
		return nil, data, fmt.Errorf("unclosed frontmatter")
	}

	fm := strings.TrimSpace(rest[:idx])
	// Body starts after the second "---" + newline.
	afterSep := rest[idx+1+len(sep):]
	if len(afterSep) > 0 && afterSep[0] == '\n' {
		afterSep = afterSep[1:]
	}

	return []byte(fm), []byte(afterSep), nil
}

// parseFDFile reads an FD markdown file with YAML frontmatter.
func (v *FileVault) parseFDFile(path string) (*FD, error) {
	fm, _, err := v.readFrontmatterFile(path)
	if err != nil {
		return nil, err
	}

	var fd FD
	if err := yaml.Unmarshal(fm, &fd); err != nil {
		return nil, fmt.Errorf("parse FD frontmatter at %s: %w", path, err)
	}
	fd.FilePath = path
	return &fd, nil
}

// parseSDDFile reads an SDD file (markdown with frontmatter or full YAML).
func (v *FileVault) parseSDDFile(path string) (*SDD, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var sdd SDD
	if strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml") {
		// Full YAML format — parse the "meta" wrapper.
		var wrapper struct {
			Meta SDD `yaml:"meta"`
		}
		if err := yaml.Unmarshal(data, &wrapper); err != nil {
			return nil, fmt.Errorf("parse SDD YAML at %s: %w", path, err)
		}
		sdd = wrapper.Meta
	} else {
		// Markdown with frontmatter.
		fm, _, fmErr := splitFrontmatter(data)
		if fmErr != nil {
			return nil, fmt.Errorf("parse SDD frontmatter at %s: %w", path, fmErr)
		}
		if err := yaml.Unmarshal(fm, &sdd); err != nil {
			return nil, fmt.Errorf("parse SDD frontmatter at %s: %w", path, err)
		}
	}

	sdd.FilePath = path
	return &sdd, nil
}

// readFrontmatterFile reads a file and splits frontmatter from body.
func (v *FileVault) readFrontmatterFile(path string) (frontmatter []byte, body string, err error) {
	v.observed("legacy.read")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	fm, bodyBytes, err := splitFrontmatter(data)
	if err != nil {
		return nil, "", err
	}
	return fm, string(bodyBytes), nil
}

// writeFrontmatterFile writes a YAML frontmatter + markdown body file.
func (v *FileVault) writeFrontmatterFile(path string, frontmatterObj any, body string) error {
	var buf bytes.Buffer

	buf.WriteString("---\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(frontmatterObj); err != nil {
		return fmt.Errorf("marshal frontmatter: %w", err)
	}
	enc.Close()
	buf.WriteString("---\n")

	if body != "" {
		if !strings.HasPrefix(body, "\n") {
			buf.WriteString("\n")
		}
		buf.WriteString(body)
	}

	v.observed("legacy.write")
	return os.WriteFile(path, buf.Bytes(), 0o644)
}
