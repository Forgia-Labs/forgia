package vault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// AbsentRevision is the expected_revision of a document that does not exist.
const AbsentRevision = "absent"

// maxArtifactResponseBytes bounds one architecture/context read response.
const maxArtifactResponseBytes = 8 << 20

const (
	contextTemplateRel = "contexts/_template.yaml"
	legacySystemRel    = "architecture/system.yaml"
	legacyContextsRel  = "architecture/contexts"
)

// ArtifactState classifies one architecture/context slot.
type ArtifactState string

// Artifact states.
const (
	StateMissing  ArtifactState = "missing"
	StateTemplate ArtifactState = "template"
	StateAuthored ArtifactState = "authored"
)

// WriteMode selects the overwrite rule of a write.
type WriteMode string

// Write modes.
const (
	ModeInitialize WriteMode = "initialize"
	ModeUpdate     WriteMode = "update"
)

// ArchitecturePaths are the only writable architecture slots, relative to the
// vault directory, in fixed lexical order.
var ArchitecturePaths = []string{
	"architecture/constraints.yaml",
	"architecture/containers.yaml",
	"architecture/glossary.yaml",
	"architecture/quality-attributes.yaml",
	"architecture/system-context.yaml",
	"architecture/technology-decisions.yaml",
}

var architectureShapes = map[string]shape{
	"architecture/system-context.yaml":       systemContextShape,
	"architecture/containers.yaml":           containersShape,
	"architecture/technology-decisions.yaml": technologyDecisionsShape,
	"architecture/quality-attributes.yaml":   qualityAttributesShape,
	"architecture/constraints.yaml":          constraintsShape,
	"architecture/glossary.yaml":             glossaryShape,
}

// Artifact is one architecture or context slot; paths are relative to the
// vault directory. A missing slot has empty content and revision "absent".
type Artifact struct {
	Path     string        `json:"path"`
	Content  string        `json:"content"`
	Revision string        `json:"revision"`
	State    ArtifactState `json:"state"`
}

// LegacyFile is a pre-existing legacy architecture document (raw revision only).
type LegacyFile struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
}

// ArtifactSet is the result of an architecture or context read.
type ArtifactSet struct {
	Artifacts []Artifact   `json:"artifacts"`
	Legacy    []LegacyFile `json:"legacy"`
	Conflict  bool         `json:"conflict"`
}

// WriteResult is the outcome of a guarded write after readback.
type WriteResult struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Created  bool   `json:"created"`
}

// Artifacts reads and writes the canonical architecture/context YAML through
// the safe Store: actual-path policy, symlink rejection, the fixed lock and
// exact-byte revisions. It never rewrites content.
type Artifacts struct {
	store *Store
	tmpl  fs.FS
}

// NewArtifacts binds the helpers to a store and the embedded vault template.
func NewArtifacts(store *Store, tmpl fs.FS) *Artifacts {
	return &Artifacts{store: store, tmpl: tmpl}
}

type slot struct {
	rel         string // relative to the vault directory
	templateRel string
	validate    func(content []byte) error
}

func architectureSlot(rel string) (slot, error) {
	s, ok := architectureShapes[rel]
	if !ok {
		return slot{}, newError(CodeInvalidInput, nil, "path must be one of the six architecture files: %s", strings.Join(ArchitecturePaths, ", "))
	}
	return slot{rel: rel, templateRel: rel, validate: func(c []byte) error {
		_, err := validateArtifactYAML(c, s)
		return err
	}}, nil
}

func contextSlot(name string) (slot, error) {
	if err := ValidateContextName(name); err != nil {
		return slot{}, err
	}
	return slot{rel: "contexts/" + name + ".yaml", templateRel: contextTemplateRel, validate: func(c []byte) error {
		root, err := validateArtifactYAML(c, contextShape)
		if err != nil {
			return err
		}
		return contextNameMatches(root, name)
	}}, nil
}

// ValidateArchitectureContent applies to data the validation that
// WriteArchitecture applies to the content of the architecture slot rel (a
// path relative to the vault directory, one of ArchitecturePaths). It is the
// slot validator of the write path and nothing else: it opens no vault, takes
// no lock, creates no file and reads nothing. A nil result means the write
// validation accepts the bytes; it says nothing about revisions, modes or
// legacy data, which only a write checks.
func ValidateArchitectureContent(rel string, data []byte) error {
	s, err := architectureSlot(rel)
	if err != nil {
		return err
	}
	return s.validate(data)
}

// ValidateContextContent applies to data the validation that WriteContext
// applies to the content of contexts/<name>.yaml, including the name rule and
// the rule that the name field equals name. Like
// ValidateArchitectureContent it touches no vault.
func ValidateContextContent(name string, data []byte) error {
	s, err := contextSlot(name)
	if err != nil {
		return err
	}
	return s.validate(data)
}

func vaultPath(rel string) string { return VaultDir + "/" + rel }

func (a *Artifacts) templateBytes(rel string) ([]byte, error) {
	b, err := fs.ReadFile(a.tmpl, rel)
	if err != nil {
		return nil, newError(CodeIO, err, "embedded template %s is unavailable", rel)
	}
	return b, nil
}

// read inspects one slot. A missing file is the missing slot, never an error;
// denied, unreadable, oversize, non-UTF-8 or non-regular data fails explicitly.
func (a *Artifacts) read(ctx context.Context, st *Store, s slot) (Artifact, error) {
	doc, err := st.ReadFile(ctx, vaultPath(s.rel), MaxArtifactBytes)
	if err != nil {
		if IsNotFound(err) {
			return Artifact{Path: s.rel, Revision: AbsentRevision, State: StateMissing}, nil
		}
		return Artifact{}, err
	}
	if !utf8.Valid(doc.Data) {
		return Artifact{}, newError(CodeUnsupportedFormat, nil, "%s is not valid UTF-8", s.rel)
	}
	tmpl, err := a.templateBytes(s.templateRel)
	if err != nil {
		return Artifact{}, err
	}
	state := StateAuthored
	if bytes.Equal(doc.Data, tmpl) {
		state = StateTemplate
	}
	return Artifact{Path: s.rel, Content: string(doc.Data), Revision: doc.Revision, State: state}, nil
}

// Architecture returns the six architecture slots in lexical path order.
func (a *Artifacts) Architecture(ctx context.Context) (ArtifactSet, error) {
	legacy, conflict, err := a.scanLegacy(ctx, a.store)
	if err != nil {
		return ArtifactSet{}, err
	}
	set := ArtifactSet{Artifacts: []Artifact{}, Legacy: legacy, Conflict: conflict}
	for _, rel := range ArchitecturePaths {
		s, err := architectureSlot(rel)
		if err != nil {
			return ArtifactSet{}, err
		}
		art, err := a.read(ctx, a.store, s)
		if err != nil {
			return ArtifactSet{}, err
		}
		set.Artifacts = append(set.Artifacts, art)
	}
	return set, a.checkSize(set)
}

// ContextNames lists the canonical authored context names in lexical order.
// The template file and non-canonical names are not authored contexts.
func (a *Artifacts) ContextNames(ctx context.Context, st *Store) ([]string, error) {
	entries, err := st.ReadDir(ctx, vaultPath("contexts"))
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name, ".yaml")
		if !ok || ValidateContextName(name) != nil {
			continue
		}
		if e.Kind != KindFile {
			return nil, newError(CodeConflict, nil, "contexts/%s is not a regular file", e.Name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// Contexts returns every authored context, or the one slot named (which may be
// missing).
func (a *Artifacts) Contexts(ctx context.Context, name string) (ArtifactSet, error) {
	legacy, conflict, err := a.scanLegacy(ctx, a.store)
	if err != nil {
		return ArtifactSet{}, err
	}
	set := ArtifactSet{Artifacts: []Artifact{}, Legacy: legacy, Conflict: conflict}
	names := []string{name}
	if name == "" {
		if names, err = a.ContextNames(ctx, a.store); err != nil {
			return ArtifactSet{}, err
		}
	}
	for _, n := range names {
		s, err := contextSlot(n)
		if err != nil {
			return ArtifactSet{}, err
		}
		art, err := a.read(ctx, a.store, s)
		if err != nil {
			return ArtifactSet{}, err
		}
		set.Artifacts = append(set.Artifacts, art)
	}
	return set, a.checkSize(set)
}

func (a *Artifacts) checkSize(set ArtifactSet) error {
	total := 0
	for _, art := range set.Artifacts {
		total += len(art.Content)
	}
	if total > maxArtifactResponseBytes {
		return newError(CodeInvalidInput, nil, "response exceeds 8 MiB; nothing was truncated")
	}
	return nil
}

// scanLegacy reports legacy architecture/system.yaml and architecture/contexts/
// files by path and revision. Absent legacy data is normal; denied, unreadable
// or unsupported entries fail explicitly. Conflict is true when any legacy file
// carries content (non-whitespace bytes): it is never treated as a template.
func (a *Artifacts) scanLegacy(ctx context.Context, st *Store) ([]LegacyFile, bool, error) {
	out := []LegacyFile{}
	conflict := false
	add := func(rel string) error {
		doc, err := st.ReadFile(ctx, vaultPath(rel), MaxStoredDocumentBytes)
		if err != nil {
			return err
		}
		out = append(out, LegacyFile{Path: rel, Revision: doc.Revision})
		if len(bytes.TrimSpace(doc.Data)) > 0 {
			if err := checkLegacyYAML(rel, doc.Data); err != nil {
				return err
			}
			conflict = true
		}
		return nil
	}
	if err := add(legacySystemRel); err != nil && !IsNotFound(err) {
		return nil, false, err
	}
	entries, err := st.ReadDir(ctx, vaultPath(legacyContextsRel))
	if err != nil {
		if IsNotFound(err) {
			return out, conflict, nil
		}
		return nil, false, err
	}
	for _, e := range entries {
		if e.Kind != KindFile {
			return nil, false, newError(CodeUnsupportedFormat, nil, "legacy entry %s/%s is not a regular file", legacyContextsRel, e.Name)
		}
		if err := add(path.Join(legacyContextsRel, e.Name)); err != nil {
			return nil, false, err
		}
	}
	return out, conflict, nil
}

// checkLegacyYAML distinguishes valid authored legacy data (a conflict) from
// corrupt data (an explicit error). The bytes are never modified.
func checkLegacyYAML(rel string, data []byte) error {
	if !utf8.Valid(data) {
		return newError(CodeUnsupportedFormat, nil, "legacy file %s is not valid UTF-8; fix or move it outside this tool", rel)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return newError(CodeUnsupportedFormat, err, "legacy file %s is not valid YAML; fix or move it outside this tool", rel)
		}
	}
}

// ParseWriteMode validates the required mode argument.
func ParseWriteMode(mode string) (WriteMode, error) {
	switch WriteMode(mode) {
	case ModeInitialize, ModeUpdate:
		return WriteMode(mode), nil
	}
	return "", newError(CodeInvalidInput, nil, "mode must be %q or %q", ModeInitialize, ModeUpdate)
}

// ValidateExpectedRevision accepts "absent" or a lowercase SHA-256 revision.
func ValidateExpectedRevision(rev string) error {
	if rev == AbsentRevision {
		return nil
	}
	return ValidateRevision(rev)
}

// WriteArchitecture publishes one of the six architecture documents.
func (a *Artifacts) WriteArchitecture(ctx context.Context, rel, content, expectedRevision, mode string) (WriteResult, error) {
	s, err := architectureSlot(rel)
	if err != nil {
		return WriteResult{}, err
	}
	return a.write(ctx, s, content, expectedRevision, mode)
}

// WriteContext publishes contexts/<name>.yaml.
func (a *Artifacts) WriteContext(ctx context.Context, name, content, expectedRevision, mode string) (WriteResult, error) {
	s, err := contextSlot(name)
	if err != nil {
		return WriteResult{}, err
	}
	return a.write(ctx, s, content, expectedRevision, mode)
}

// write validates the request, then under the store lock rechecks legacy data
// and the current bytes before one create or revision-guarded replace. Any
// refusal leaves the vault unchanged; the result is the post-readback hash.
func (a *Artifacts) write(ctx context.Context, s slot, content, expectedRevision, mode string) (WriteResult, error) {
	m, err := ParseWriteMode(mode)
	if err != nil {
		return WriteResult{}, err
	}
	if err := ValidateExpectedRevision(expectedRevision); err != nil {
		return WriteResult{}, err
	}
	data := []byte(content)
	if err := s.validate(data); err != nil {
		return WriteResult{}, err
	}
	var res WriteResult
	err = a.store.WithLock(ctx, func(tx *Tx) error {
		if _, conflict, err := a.scanLegacy(ctx, tx.Store); err != nil {
			return err
		} else if conflict {
			return newError(CodeConflict, nil, "legacy architecture data exists (architecture/system.yaml or architecture/contexts/); resolve it outside this tool, no write performed")
		}
		cur, err := a.read(ctx, tx.Store, s)
		if err != nil {
			return err
		}
		if cur.Revision != expectedRevision {
			return newError(CodeConflict, nil, "revision mismatch: current revision is %s", cur.Revision)
		}
		var doc Document
		switch {
		case cur.State == StateMissing:
			doc, err = tx.Create(ctx, vaultPath(s.rel), data)
		case m == ModeInitialize && cur.State == StateAuthored:
			return newError(CodeConflict, nil, "initialize cannot overwrite authored content; use mode %q with the current revision", ModeUpdate)
		default:
			doc, err = tx.Replace(ctx, vaultPath(s.rel), expectedRevision, data)
		}
		if err != nil {
			return err
		}
		res = WriteResult{Path: s.rel, Revision: doc.Revision, Created: cur.State == StateMissing}
		return nil
	})
	if err != nil {
		return WriteResult{}, err
	}
	return res, nil
}
