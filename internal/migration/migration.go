// Package migration plans the move of an unmanaged vault to the managed
// layout (FD-017). This file set is the read-only half: BuildPlan inspects the
// original vault through the store and its deny policy and says what a
// migration would carry, recover and leave for a person, and whether it may
// run. Nothing here creates, changes or locks anything in the project: no
// write method of the store is called and no lock is taken.
//
// The plan (forgia.migration-plan/v1) is deterministic: the same vault, the
// same binary and the same steering options give the same bytes and the same
// plan digest. The two lock files, .forgia/logs/ and .forgia/run/ are outside
// the source head and outside the lists and counts of what is carried,
// recovered, manual and not imported, so creating the lock file or writing a
// log does not change the digest of a vault with the stock policy. One count
// looks at the whole original tree: the number of existing entries that a
// policy pattern anchored at .forgia/ matches includes the entries below
// logs/ and run/ (by name only; such a file is never opened) and leaves out
// only the two lock files. The plan goes below logs/ and run/ only when such
// a pattern can reach them; with the stock policy it does not.
package migration

import (
	"context"
	"io/fs"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/guardrails"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Schema identifiers.
const (
	SchemaPlan       = "forgia.migration-plan/v1"
	SchemaRecord     = "forgia.migration/v1"
	SchemaCompletion = "forgia.migration-completion/v1"
)

// Fixed project-relative paths of the migration.
const (
	// RecordPath is the record that the staged vault carries from the moment
	// it is built. A vault that holds it and no completion file bound to it is
	// not completed.
	RecordPath = vault.VaultDir + "/migration.json"
	// CompletionPath is the only sign of a completed migration.
	CompletionPath = vault.VaultDir + "/migration-complete.json"
	// ManifestPath is the steering manifest: a vault that holds it is managed.
	ManifestPath = vault.VaultDir + "/steering.toml"
	// SteeringDir holds the installed steering packages of a managed vault.
	SteeringDir = vault.VaultDir + "/steering"
	// OwnedSteeringIgnore is the Forgia-owned ignore file that a staged vault
	// gets when a custom ignore file is carried.
	OwnedSteeringIgnore = SteeringDir + "/.gitignore"
	// BackupName is the project-root name of the original vault after a
	// migration.
	BackupName = "forgia"
	// StagingPrefix starts the name of the staging wrapper: a directory at the
	// project root named StagingPrefix+<random> that holds a .forgia directory
	// (the staged vault before the exchange, the parked original after it).
	StagingPrefix = ".forgia-migration-"

	policyPath     = vault.VaultDir + "/guardrails/deny.toml"
	guardrailsDir  = vault.VaultDir + "/guardrails"
	vaultPrefix    = vault.VaultDir + "/"
	devGuideDir    = "dev-guide"
	gitEntry       = ".git"
	ignoreFileName = ".gitignore"
)

// Blocking rules (blocked_by[].rule and the rule of a refusal).
const (
	RuleNotApplicable       = "migration_not_applicable"
	RulePolicyUnusable      = "policy_unusable"
	RulePolicyDeniedBase    = "policy_denied_base"
	RulePolicyDeniesWrite   = "policy_denies_migration_write"
	RulePolicyAnchoredRead  = "policy_anchored_read"
	RuleIgnoreBlocksResume  = "gitignore_blocks_resume"
	RuleIgnoreUnsupported   = "gitignore_unsupported"
	RuleOriginalMissing     = "migration_original_missing"
	ruleNotApplicableRepair = "run forgia migration plan in an unmanaged vault that was not migrated; a pending migration is completed by forgia migration apply"
)

// Manual reasons (manual[].reason).
const (
	ReasonArchitectureInvalid  = "architecture_invalid"
	ReasonLegacyArchitecture   = "legacy_architecture"
	ReasonContextInvalid       = "context_invalid"
	ReasonContextUnreferenced  = "context_unreferenced"
	ReasonUnsupportedFormat    = "unsupported_format"
	ReasonParentMismatch       = "parent_mismatch"
	ReasonParentUnreadable     = "parent_unreadable"
	ReasonAmbiguousID          = "ambiguous_id"
	ReasonLayoutWithoutReader  = "layout_without_reader"
	ReasonThreatModel          = "threat_model_not_imported"
	ReasonNameSkippedByReader  = "fd_name_skipped_by_reader"
	ReasonContractInvalid      = "contract_invalid"
	ReasonRecordsUnverified    = "records_unverified"
	ReasonPinsToRebuild        = "pins_to_rebuild"
	ReasonActiveGuideReference = "active_legacy_guide_reference"
	ReasonIgnoreWouldExpose    = "ignore_would_expose"
	ReasonNestedIgnoreFile     = "nested_ignore_file"
	ReasonPolicyDenied         = "policy_denied"
	ReasonNotImported          = "not_imported"
)

// Categories of not_imported.
const (
	CategoryDevGuide           = "dev-guide"
	CategoryLogs               = "logs"
	CategoryRun                = "run"
	CategoryOps                = "ops"
	CategoryLearnings          = "learnings"
	CategoryArchive            = "archive"
	CategoryTemplates          = "templates"
	CategoryLegacyArchitecture = "legacy_architecture"
	CategoryUnrecognised       = "unrecognised"
)

// Options are the inputs of a plan besides the vault.
type Options struct {
	// Tool is the version of the running binary; it is recorded in the plan.
	Tool string
	// Steering are the project steering options of `forgia init --steering`.
	// They are recorded in the plan, so other options give another digest.
	Steering steering.ProjectInitOptions
	// Template is the embedded vault template (forgia.VaultTemplateFS()).
	Template fs.FS
	// Kit holds the contract validator and the record schemas with which
	// paired families are validated, read-only. It is needed only when the
	// vault holds a paired folder; without it such a family is manual.
	Kit records.Kit

	// trace, when set by a test of this package, receives every read that the
	// plan makes through the store: the operation and the project path.
	trace func(op, rel string)
}

// BuildPlan computes the migration plan of the project bound to s. It only
// reads. It fails with vault_not_initialized when the project has no vault
// and with a *NotApplicableError (precondition_failed, rule
// migration_not_applicable) when the vault is managed or already migrated; a
// vault whose policy or ignore file blocks the migration still gets its plan,
// with enable false and the blocking rules.
func BuildPlan(ctx context.Context, s *vault.Store, opts Options) (*Plan, error) {
	if opts.Template == nil {
		return nil, vault.Errorf(vault.CodeInvalidInput, "the vault template is required")
	}
	present, err := s.Exists(vault.VaultDir)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, vault.Errorf(vault.CodeNotInitialized, "vault is not initialized; run forgia init")
	}
	state, err := readState(ctx, s, opts.trace)
	if err != nil {
		return nil, err
	}
	if state.Value != StateUnmanaged {
		return nil, &NotApplicableError{State: state}
	}

	b := &builder{ctx: ctx, s: s, opts: opts, disp: map[string]string{}, present: map[string]string{}, owner: map[string]string{},
		plan: &Plan{Schema: SchemaPlan, Tool: opts.Tool, Steering: steeringView(opts.Steering),
			BlockedBy: []Block{}, Carry: []FileRef{}, Scaffold: []ScaffoldFile{}, Recover: []Recovered{}, Manual: []ManualItem{},
			NotImported: []Category{},
			Policy:      PolicyReport{AnchoredPatterns: []AnchoredPattern{}},
			Gitignore:   IgnoreReport{Narrowed: []Narrowed{}, OwnedFiles: []string{}}}}
	if err := b.backup(); err != nil {
		return nil, err
	}
	if err := b.notice(); err != nil {
		return nil, err
	}

	// The policy must load before anything else is read: every read of the
	// store consults it, and the stock policy is never substituted.
	g, err := s.Policy()
	if err != nil {
		if vault.CodeOf(err) != vault.CodeInvalidPolicy {
			return nil, err
		}
		b.block(Block{Rule: RulePolicyUnusable, Path: policyPath, Detail: "the deny policy of the vault cannot be used (missing, malformed, not a regular file or not readable); nothing was read and the stock policy is never substituted"})
		return b.finish()
	}
	b.g = g

	steps := []func() error{
		b.loadTemplate, b.inventory, b.policyReport, b.ignoreRule, b.baseFiles, b.scaffoldFiles,
		b.architecture, b.contexts, b.families, b.recoverContexts, b.remaining, b.writeGate,
	}
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := step(); err != nil {
			return nil, err
		}
	}
	return b.finish()
}

// builder holds the state of one plan computation.
type builder struct {
	ctx  context.Context
	s    *vault.Store
	opts Options
	g    *guardrails.Guardrails
	plan *Plan

	// reader lists and hashes the tree whose head is computed. Nil means the
	// store; `forgia migration apply` sets the view on the backup (tree()).
	reader headReader

	inv *inventory
	// gate holds the policy patterns anchored at .forgia/.
	gate []gatePattern
	// runtime holds the project path of the entries below .forgia/logs and
	// .forgia/run that an anchored pattern can reach, by name only. They are
	// outside the head and in no list of the plan; only the anchored-pattern
	// gate counts them.
	runtime []string
	// unlistable holds the directories of the original tree whose entries are
	// not known: a directory of the head that the policy or the file system
	// does not let the store list, and a directory below logs/ or run/ that
	// could not be listed by name. A pattern that can reach one of them has an
	// incomplete count.
	unlistable []string
	// listFailed holds the directories of the head that the file system
	// refused to list.
	listFailed []listFailure
	tmpl       map[string][]byte // project path of a scaffold file -> template bytes

	// disp is the one disposition of every leaf entry of the head.
	disp map[string]string
	// present maps a path that the new vault holds with the bytes of the
	// original to the SHA-256 of those bytes: carried base files, recovered
	// architecture files and available contexts.
	present map[string]string
	// owner maps a path of a recognised form to what owns it (a family
	// identifier, or the name of the form).
	owner map[string]string

	ignore ignoreState
	arch   archState
	fams   familyState
}

func (b *builder) trace(op, rel string) {
	if b.opts.trace != nil {
		b.opts.trace(op, rel)
	}
}

func (b *builder) block(bl Block) { b.plan.BlockedBy = append(b.plan.BlockedBy, bl) }

// backup reports whether the backup name is free. Any entry named forgia at
// the project root blocks it: a regular file, a directory, a symbolic link
// (dangling or not) or any other kind. Only its presence is tested, with
// Lstat; it is never followed or opened. The state of the backup name is
// reported and does not decide enable.
func (b *builder) backup() error {
	b.trace("lstat", BackupName)
	taken, err := entryExists(b.s, BackupName)
	if err != nil {
		return err
	}
	b.plan.Backup = Backup{Path: BackupName, State: "free"}
	if taken {
		b.plan.Backup.State = "blocked"
	}
	return nil
}

// notice adds the fixed notice on the backup and version control when the
// project root holds an entry named .git of any kind: a directory, a regular
// file (a worktree) or a symbolic link, dangling or not. Only the existence
// of the entry is tested, with Lstat; nothing below it is opened, no Git file
// is read and Git is never run.
func (b *builder) notice() error {
	b.trace("lstat", gitEntry)
	found, err := entryExists(b.s, gitEntry)
	if err != nil {
		return err
	}
	if found {
		b.plan.Notice = &Notice{
			BackupPath:       BackupName + "/",
			GitConfiguration: "Forgia stages and commits nothing and changes no Git configuration. The backup " + BackupName + "/ is local material.",
			Ways: []string{
				"Stage only .forgia and the steering package directory (git add -- .forgia <package directory>), not everything (git add -A).",
				"Or add /" + BackupName + "/ to .git/info/exclude or to the root ignore file yourself.",
			},
			Limit: "An ignore or deny rule of the repository that names a path under .forgia/ does not name the same file under " + BackupName + "/: a rule /.forgia/private-note.txt in the root ignore file stops excluding that note once it is " + BackupName + "/private-note.txt. Forgia reads no ignore rule outside .forgia/.",
		}
	}
	return nil
}

// loadTemplate reads the scaffold set from the embedded template: every file
// except the Dev Guide. Base files and the ignore file follow their own rules
// and are taken out by their steps.
func (b *builder) loadTemplate() error {
	b.tmpl = map[string][]byte{}
	return fs.WalkDir(b.opts.Template, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == devGuideDir || strings.HasPrefix(p, devGuideDir+"/") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(b.opts.Template, p)
		if err != nil {
			return vault.Errorf(vault.CodeIO, "embedded template %s is unavailable", p)
		}
		b.tmpl[vaultPrefix+p] = data
		return nil
	})
}

// finish sorts the lists, decides enable and computes the plan digest.
func (b *builder) finish() (*Plan, error) {
	p := b.plan
	sort.Slice(p.BlockedBy, func(i, j int) bool {
		x, y := p.BlockedBy[i], p.BlockedBy[j]
		if x.Rule != y.Rule {
			return x.Rule < y.Rule
		}
		if x.Path != y.Path {
			return x.Path < y.Path
		}
		return x.Pattern < y.Pattern
	})
	sort.Slice(p.Carry, func(i, j int) bool { return p.Carry[i].Path < p.Carry[j].Path })
	sort.Slice(p.Scaffold, func(i, j int) bool { return p.Scaffold[i].Path < p.Scaffold[j].Path })
	sort.SliceStable(p.Recover, func(i, j int) bool {
		x, y := p.Recover[i], p.Recover[j]
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		if x.ID != y.ID {
			return x.ID < y.ID
		}
		return firstPath(x.Files) < firstPath(y.Files)
	})
	sort.SliceStable(p.Manual, func(i, j int) bool {
		x, y := p.Manual[i], p.Manual[j]
		if x.sortKey() != y.sortKey() {
			return x.sortKey() < y.sortKey()
		}
		return x.Reason < y.Reason
	})
	sort.Slice(p.NotImported, func(i, j int) bool { return p.NotImported[i].Category < p.NotImported[j].Category })
	p.Enable = len(p.BlockedBy) == 0
	digest, err := p.digest()
	if err != nil {
		return nil, err
	}
	p.PlanDigest = digest
	return p, nil
}

func firstPath(files []FileRef) string {
	if len(files) == 0 {
		return ""
	}
	return files[0].Path
}

// underVault reports whether a project path lies in the vault.
func underVault(p string) bool { return p == vault.VaultDir || strings.HasPrefix(p, vaultPrefix) }

// backupPath is the location of an original path in the backup.
func backupPath(p string) string {
	return BackupName + strings.TrimPrefix(p, vault.VaultDir)
}

// ignoreRel is a vault path relative to the directory of .forgia/.gitignore.
func ignoreRel(p string) string { return strings.TrimPrefix(p, vaultPrefix) }

func steeringView(o steering.ProjectInitOptions) SteeringOptions {
	return SteeringOptions{Release: o.Release, SourceName: o.SourceName, CatalogSHA256: o.CatalogSHA256,
		Source: SteeringSource{Kind: o.Source.Kind, Repository: o.Source.Repository, Path: o.Source.Path, URL: o.Source.URL}}
}
