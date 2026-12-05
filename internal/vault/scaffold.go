package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/forgia-labs/forgia/internal/guardrails"
	"github.com/pelletier/go-toml/v2"
)

const stagePrefix = ".forgia-init-"

var languagePattern = regexp.MustCompile(`^[a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$`)

// requiredScaffold lists the embedded files a publishable scaffold must contain.
var requiredScaffold = []string{
	"constitution.md",
	"config.toml",
	"guardrails/deny.toml",
	"fd/_templates/fd-template.md",
	"sdd/_templates/sdd-template.md",
	"contexts/_template.yaml",
	"architecture/system-context.yaml",
	"architecture/containers.yaml",
	"architecture/technology-decisions.yaml",
	"architecture/quality-attributes.yaml",
	"architecture/constraints.yaml",
	"architecture/glossary.yaml",
}

// InitResult is the outcome of native initialization.
type InitResult struct {
	Created  bool
	Warnings []string
}

// ValidateInitInput checks the two labels recorded in a new constitution.
func ValidateInitInput(projectName, language string) error {
	if err := ValidateLine("project_name", projectName, 120); err != nil {
		return err
	}
	if len(language) > 35 || !languagePattern.MatchString(language) {
		return newError(CodeInvalidInput, nil, "document_language must match %s and be at most 35 characters", languagePattern)
	}
	return nil
}

// InitVault publishes a new vault from the embedded scaffold, or validates an
// existing one without changing a byte.
//
// Only an Lstat-confirmed absent .forgia permits creation. The scaffold is
// staged in an exclusive 0700 .forgia-init-<random> directory inside the bound
// root and published with an atomic no-replace rename, so concurrent
// initializers can never overwrite each other's (or an existing, even empty)
// vault. No lock exists before the vault does. A losing initializer removes
// only its own stage and validates the winner.
func (s *Store) InitVault(ctx context.Context, tmpl fs.FS, projectName, language string) (InitResult, error) {
	if err := ValidateInitInput(projectName, language); err != nil {
		return InitResult{}, err
	}
	state, err := s.State(ctx)
	if err != nil {
		return InitResult{}, err
	}
	if state == VaultPresent {
		return s.existingInit(ctx, projectName, language, nil)
	}

	stage, err := randomName(stagePrefix)
	if err != nil {
		return InitResult{}, newError(CodeIO, err, "generate stage name")
	}
	if err := s.root.Mkdir(stage, 0o700); err != nil {
		return InitResult{}, newError(CodeIO, err, "create staging directory")
	}
	published := false
	defer func() {
		if !published {
			_ = s.root.RemoveAll(stage)
		}
	}()

	if err := s.populateStage(tmpl, stage, projectName, language); err != nil {
		return InitResult{}, err
	}
	if err := s.root.Chmod(stage, 0o700); err != nil {
		return InitResult{}, newError(CodeIO, err, "set staging mode")
	}

	perr := renameNoReplace(s.dir.Fd(), stage, VaultDir)
	switch {
	case perr == nil:
		published = true
	case errors.Is(perr, fs.ErrExist):
		// Lost the race (or something appeared): clean our stage, validate the winner.
		if rerr := s.root.RemoveAll(stage); rerr != nil {
			return InitResult{}, newError(CodeIO, rerr, "remove losing stage")
		}
		published = true
		return s.existingInit(ctx, projectName, language, nil)
	default:
		return InitResult{}, newError(CodeIO, perr, "atomic no-replace publication unavailable or failed")
	}

	fi, err := s.root.Lstat(VaultDir)
	if err != nil {
		return InitResult{}, newError(CodeIO, err, "verify published vault")
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		return InitResult{}, newError(CodeIO, nil, "published vault is not a 0700 directory (mode %o)", fi.Mode().Perm())
	}
	return InitResult{Created: true, Warnings: s.staleStageWarnings(stage)}, nil
}

func (s *Store) populateStage(tmpl fs.FS, stage, projectName, language string) error {
	err := fs.WalkDir(tmpl, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		dst := path.Join(stage, p)
		if d.IsDir() {
			return s.root.MkdirAll(dst, 0o700)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("scaffold entry %s is not a regular file", p)
		}
		data, err := fs.ReadFile(tmpl, p)
		if err != nil {
			return err
		}
		if p == "constitution.md" {
			if data, err = labelConstitution(data, projectName, language); err != nil {
				return err
			}
		}
		f, err := s.root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, werr := f.Write(data)
		return errors.Join(werr, f.Close())
	})
	if err != nil {
		return newError(CodeIO, err, "stage scaffold")
	}
	return s.validateStage(stage, projectName, language)
}

func labelConstitution(body []byte, projectName, language string) ([]byte, error) {
	if bytes.HasPrefix(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")), []byte("---")) {
		return nil, errors.New("embedded constitution unexpectedly has frontmatter")
	}
	out, err := BuildDocument([]KV{{"project_name", projectName}, {"document_language", language}}, "")
	if err != nil {
		return nil, err
	}
	return append(out, body...), nil
}

// validateStage verifies the staged scaffold before it can be published.
func (s *Store) validateStage(stage, projectName, language string) error {
	for _, rel := range requiredScaffold {
		if _, err := s.readRaw(path.Join(stage, rel), 4<<20); err != nil {
			return newError(CodeIO, err, "embedded scaffold is missing %s", rel)
		}
	}
	policy, _ := s.readRaw(path.Join(stage, "guardrails/deny.toml"), maxPolicyBytes)
	g, err := guardrails.Parse(policy)
	if err != nil {
		return newError(CodeInvalidPolicy, err, "embedded deny policy does not parse")
	}
	if len(g.Read.Patterns) == 0 || len(g.Write.Patterns) == 0 {
		return newError(CodeInvalidPolicy, nil, "embedded deny policy is empty")
	}
	cfg, _ := s.readRaw(path.Join(stage, "config.toml"), 4<<20)
	if err := toml.Unmarshal(cfg, &map[string]any{}); err != nil {
		return newError(CodeIO, err, "embedded config does not parse")
	}
	con, _ := s.readRaw(path.Join(stage, "constitution.md"), 4<<20)
	n, l, err := ConstitutionMetadata(con)
	if err != nil || n == nil || l == nil || *n != projectName || *l != language {
		return newError(CodeIO, err, "staged constitution labels are wrong")
	}
	return nil
}

// existingInit validates an existing vault and returns an unchanged success.
func (s *Store) existingInit(ctx context.Context, projectName, language string, _ *Tx) (InitResult, error) {
	g, err := s.Policy()
	if err != nil {
		return InitResult{}, err
	}
	if err := denyRead(g, VaultDir+"/constitution.md"); err != nil {
		return InitResult{}, err
	}
	con, err := s.readRaw(VaultDir+"/constitution.md", 4<<20)
	if err != nil {
		return InitResult{}, newError(CodeConflict, err, "existing vault is incomplete: constitution is not readable")
	}
	if err := denyRead(g, VaultDir+"/config.toml"); err != nil {
		return InitResult{}, err
	}
	if cfg, err := s.readRaw(VaultDir+"/config.toml", 4<<20); err == nil {
		if err := toml.Unmarshal(cfg, &map[string]any{}); err != nil {
			return InitResult{}, newError(CodeUnsupportedFormat, err, "existing vault configuration is malformed")
		}
	} else if !IsNotFound(err) {
		return InitResult{}, newError(CodeConflict, err, "existing vault configuration is not readable")
	}
	name, lang, err := ConstitutionMetadata(con)
	if err != nil {
		return InitResult{}, newError(CodeUnsupportedFormat, err, "existing constitution metadata is invalid")
	}
	var warnings []string
	switch {
	case name != nil && *name != projectName:
		return InitResult{}, newError(CodeConflict, nil, "vault already initialized with a different project_name")
	case name == nil:
		warnings = append(warnings, "existing vault has no project_name metadata; the requested project_name was not applied")
	}
	switch {
	case lang != nil && *lang != language:
		return InitResult{}, newError(CodeConflict, nil, "vault already initialized with a different document_language")
	case lang == nil:
		warnings = append(warnings, "existing vault has no document_language metadata; the requested document_language was not applied")
	}
	return InitResult{Created: false, Warnings: append(warnings, s.staleStageWarnings("")...)}, nil
}

// staleStageWarnings names leftover staging directories from interrupted runs.
// They are never opened, resumed or removed.
func (s *Store) staleStageWarnings(own string) []string {
	f, err := s.root.Open(".")
	if err != nil {
		return nil
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagePrefix) && e.Name() != own && utf8.ValidString(e.Name()) {
			out = append(out, fmt.Sprintf("stale initialization staging directory %s was left by an interrupted run; it was not read, resumed or removed", e.Name()))
		}
	}
	return out
}
