package migration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

// `forgia migration apply` (FD-017 SDD-003).
//
// Apply builds the new managed vault beside the original, exchanges the two
// atomically, decides, keeps the original as forgia/ and writes the
// completion file. Every state that an interruption can leave is a row of the
// state table of the FD, and a re-run of Apply continues from it:
//
//	unmanaged, possibly with a leftover staging directory   a new run
//	pending (record, parked original)                        decision, then rename and completion, or exchange back
//	pending and a foreign forgia                             conflict, nothing changed
//	interrupted after the rename (record, forgia/)           decision, then completion; see restore
//	record without parked original and without forgia/       conflict migration_original_missing
//	completed, with or without forgia/                       written: false
//
// Apply never runs Git and never uses the network. It works through the root
// handles of the store that it was given: the project root is not resolved by
// path again while it runs.
//
// Fault points (vault.FaultHook of the store, see Store.WithFaultHook). An
// error of the hook aborts the run at that point like a crash: what is on
// disk stays, the locks are released.
//
//	migration.after_lock            the lock of the live vault is held
//	migration.after_plan            the plan was recomputed and accepted
//	migration.after_probe           the exchange was probed
//	migration.stage.after_wrapper   the staging wrapper exists, with an empty vault directory
//	migration.stage.after_scaffold  ... the scaffold files are written
//	migration.stage.after_base      ... the base files
//	migration.stage.after_ignore    ... the ignore file(s)
//	migration.stage.after_selection ... the managed selection
//	migration.stage.after_recovered ... the recovered items
//	migration.stage.after_record    ... the record
//	migration.stage.after_lock      the lock of the staged vault is held
//	migration.after_stage_verify    the staged vault was verified
//	migration.after_head_check      the source head was recomputed, before the exchange
//	migration.after_exchange        the exchange happened, before the decision
//	migration.decision.fail         an error here is not a crash: it stands for a failed decision
//	migration.after_decision        the decision passed, before the rename
//	migration.after_rename          the original is forgia/, before the completion file
//	migration.after_completion      the completion file is written
//	migration.back.before_exchange  a failed decision, before the exchange back
//	migration.back.after_exchange   the exchange back happened
//	migration.restore.after_wrapper restore: the staging wrapper exists again
//	migration.restore.after_move    restore: forgia/ is back under the staging name (state pending)
//	migration.resume.after_lock     a re-run holds the lock(s) of its state

// Rules of a refusal of apply.
const (
	RulePlanStale         = "migration_plan_stale"
	RuleBackupExists      = "migration_backup_exists"
	RuleVerifyFailed      = "migration_verify_failed"
	RuleStagedInvalid     = "migration_staged_invalid"
	RuleRecordInvalid     = "migration_record_invalid"
	RuleCompletionInvalid = "migration_completion_invalid"
	RuleNotEnabled        = "migration_not_enabled"
)

const applyRepair = "run forgia migration plan and pass its plan digest to forgia migration apply --plan-digest"

// ownedSteeringIgnore is the content of .forgia/steering/.gitignore, the
// Forgia-owned ignore file of a vault that carries a custom ignore file.
const ownedSteeringIgnore = "# Written by forgia migration apply. Forgia owns this file.\n" +
	"# It re-includes every path below this directory, so that a pattern of the\n" +
	"# vault's own ignore file cannot exclude a file of a steering package.\n" +
	"!*\n"

// ApplyOptions are the inputs of Apply.
type ApplyOptions struct {
	// Options are the inputs of the plan. They must be those of the plan whose
	// digest is passed: the recomputed digest is equal only then.
	Options
	// PlanDigest is the digest of the plan that the caller accepted.
	PlanDigest string
	// View is the steering selection port with which the recovered paired
	// items are validated in the new vault: the one `forgia contract validate`
	// uses. Nil means no selection.
	View contract.SteeringView
}

// ApplyResult is the result of `forgia migration apply`.
type ApplyResult struct {
	// Written is false when the migration was already completed.
	Written bool `json:"written"`
	// Backup says whether an entry named forgia exists at the project root.
	Backup     string `json:"backup"`
	State      string `json:"state"`
	PlanDigest string `json:"plan_digest"`
	SourceHead string `json:"source_head"`
	BackupPath string `json:"backup_path"`
	// Leftover names the staging directories at the project root that this
	// run did not create or could not remove. They are never opened or
	// removed.
	Leftover []string `json:"leftover,omitempty"`
	Notice   *Notice  `json:"notice,omitempty"`
}

// Map returns the result as the member map of `forgia migration apply --json`.
func (r *ApplyResult) Map() map[string]any {
	m := map[string]any{
		"written": r.Written, "backup": r.Backup, "state": r.State, "plan_digest": r.PlanDigest,
		"source_head": r.SourceHead, "backup_path": r.BackupPath,
	}
	if len(r.Leftover) > 0 {
		list := make([]any, 0, len(r.Leftover))
		for _, name := range r.Leftover {
			list = append(list, name)
		}
		m["leftover"] = list
	}
	if n := r.Notice; n != nil {
		ways := make([]any, 0, len(n.Ways))
		for _, w := range n.Ways {
			ways = append(ways, w)
		}
		m["notice"] = map[string]any{"backup_path": n.BackupPath, "git_configuration": n.GitConfiguration, "ways": ways, "limit": n.Limit}
	}
	return m
}

// WriteText renders the result for a person.
func (r *ApplyResult) WriteText(w io.Writer) {
	if r.Written {
		fmt.Fprintln(w, "Migration applied: .forgia is the new managed vault.")
	} else {
		fmt.Fprintln(w, "Migration already completed: nothing was written.")
	}
	fmt.Fprintf(w, "  state:        %s\n", r.State)
	fmt.Fprintf(w, "  backup:       %s/ (%s)\n", r.BackupPath, r.Backup)
	for _, name := range r.Leftover {
		fmt.Fprintf(w, "  leftover:     the staging directory %s was left in place; it was not read or removed\n", name)
	}
	if n := r.Notice; n != nil {
		fmt.Fprintf(w, "  notice:       the backup is %s. %s\n", n.BackupPath, n.GitConfiguration)
		for _, way := range n.Ways {
			fmt.Fprintf(w, "                %s\n", way)
		}
		fmt.Fprintf(w, "                %s\n", n.Limit)
	}
	fmt.Fprintf(w, "  source head:  %s\n", r.SourceHead)
	fmt.Fprintf(w, "  plan digest:  %s\n", r.PlanDigest)
}

// refusal is a conflict with a rule.
func refusal(rule, path, repair, format string, args ...any) error {
	return &records.IssueError{Code: vault.CodeConflict, Details: []contract.Issue{{
		Rule: rule, Severity: contract.SeverityError, Path: path, Message: fmt.Sprintf(format, args...), Repair: repair,
	}}}
}

// applier holds the state of one run of Apply.
type applier struct {
	ctx  context.Context
	s    *vault.Store
	opts ApplyOptions
	// leftover are the staging directories found at the project root that
	// this run does not own.
	leftover []string
}

func (a *applier) fault(point string) error { return a.s.Fault("migration." + point) }

// Apply runs `forgia migration apply` on the project bound to s.
func Apply(ctx context.Context, s *vault.Store, opts ApplyOptions) (*ApplyResult, error) {
	if !digestPattern.MatchString(opts.PlanDigest) {
		return nil, vault.Errorf(vault.CodeInvalidInput, "the plan digest must be 64 lowercase hexadecimal digits")
	}
	if opts.Template == nil {
		return nil, vault.Errorf(vault.CodeInvalidInput, "the vault template is required")
	}
	if opts.Tool == "" {
		return nil, vault.Errorf(vault.CodeInvalidInput, "the tool version is required")
	}
	a := &applier{ctx: ctx, s: s, opts: opts}

	// A state that ends without a change is answered from what is read, with
	// no lock: a refused or repeated apply creates nothing, not even a lock
	// file.
	st, err := ReadState(ctx, s)
	if err != nil {
		return nil, err
	}
	res, err, done := a.settled(st)
	if done {
		return res, err
	}
	lock, err := s.LockVaultForMigration(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()
	// The state may have changed while this run waited for the lock.
	if st, err = ReadState(ctx, s); err != nil {
		return nil, err
	}
	if res, err, done = a.settled(st); done {
		return res, err
	}
	switch st.Value {
	case StateUnmanaged:
		return a.fresh(lock)
	case StatePending:
		return a.resumePending(lock, st)
	case StateInterruptedAfterRename:
		return a.resumeAfterRename(lock, st)
	}
	return nil, vault.Errorf(vault.CodeIO, "unexpected migration state %s", st.Value)
}

// settled answers the states in which apply changes nothing: it returns the
// result or the refusal, and done true. For the three states in which apply
// works (unmanaged, pending, interrupted after the rename) done is false.
func (a *applier) settled(st State) (*ApplyResult, error, bool) {
	switch st.Value {
	case StateNoVault:
		return nil, vault.Errorf(vault.CodeNotInitialized, "vault is not initialized; run forgia init"), true
	case StateManaged, StateCompletionWithoutRecord:
		return nil, &NotApplicableError{State: st}, true
	case StateUnmanaged:
		return nil, nil, false
	case StateRecordInvalid:
		return nil, refusal(RuleRecordInvalid, RecordPath, "restore the record that forgia migration apply wrote, or restore the original vault by hand",
			"%s; nothing was changed", st.Describe()), true
	}
	rec := st.Record
	if rec.PlanDigest != a.opts.PlanDigest {
		return nil, refusal(RulePlanStale, RecordPath, "pass the plan digest of the record",
			"the vault holds the record of a migration with plan digest %s, not %s; nothing was changed", rec.PlanDigest, a.opts.PlanDigest), true
	}
	if st.Value == StateCompleted {
		res, err := a.result(st.Record, false, st.Backup)
		return res, err, true
	}
	if st.Completion == Invalid {
		return nil, refusal(RuleCompletionInvalid, CompletionPath, "remove the entry at "+CompletionPath+" and run forgia migration apply again",
			"an entry exists at %s and it is not the completion file bound to the record (not a regular file, not valid, or bound to another record), so the migration is not completed; nothing was changed", CompletionPath), true
	}
	switch st.Value {
	case StateOriginalMissing:
		return nil, refusal(RuleOriginalMissing, RecordPath, "complete the migration in the project that holds the original vault",
			"%s; nothing was changed", st.Describe()), true
	case StatePending:
		if st.Backup == Present {
			return nil, refusal(RuleBackupExists, BackupName, "move the entry named "+BackupName+" away and run forgia migration apply again",
				"the migration is pending with the original vault parked in %s/%s, and an entry named %s exists at the project root; it is never opened, merged or replaced, and nothing was changed",
				st.Staging, vault.VaultDir, BackupName), true
		}
	}
	return nil, nil, false
}

// result builds the result of a completed migration.
func (a *applier) result(rec *Record, written bool, backup string) (*ApplyResult, error) {
	res := &ApplyResult{Written: written, Backup: backup, State: string(StateCompleted), PlanDigest: rec.PlanDigest,
		SourceHead: rec.SourceHead, BackupPath: BackupName, Leftover: a.leftover}
	b := &builder{ctx: a.ctx, s: a.s, opts: a.opts.Options, plan: &Plan{}}
	if err := b.notice(); err != nil {
		return nil, err
	}
	res.Notice = b.plan.Notice
	return res, nil
}

// stagingNames returns the staging directories at the project root.
func (a *applier) stagingNames() ([]string, error) {
	names, err := a.s.RootNames(StagingPrefix)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range names {
		if ValidStagingName(name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// left adds the name of the staging directory that stays on disk to an error.
func left(err error, name string) error {
	if err == nil || name == "" {
		return err
	}
	note := "; the staging directory " + name + " was left in place and is never removed by Forgia"
	var ie *records.IssueError
	if errors.As(err, &ie) && len(ie.Details) > 0 {
		details := append([]contract.Issue{}, ie.Details...)
		details[0].Message += note
		return &records.IssueError{Code: ie.Code, Details: details}
	}
	var pe *contract.PreconditionError
	if errors.As(err, &pe) {
		return err
	}
	var ve *vault.Error
	if errors.As(err, &ve) {
		return &vault.Error{Code: ve.Code, Message: ve.Message + note, Err: ve.Err}
	}
	return fmt.Errorf("%w%s", err, note)
}

// fresh is a new run on an unmanaged vault: steps 1 to 9 of the FD. lock is
// the held lock of the original vault.
func (a *applier) fresh(lock *vault.VaultLock) (*ApplyResult, error) {
	// Step 1: the plan is recomputed under the lock.
	if err := a.fault("after_lock"); err != nil {
		return nil, err
	}
	plan, err := BuildPlan(a.ctx, a.s, a.opts.Options)
	if err != nil {
		return nil, err
	}
	if plan.PlanDigest != a.opts.PlanDigest {
		return nil, refusal(RulePlanStale, vault.VaultDir, applyRepair,
			"the plan of the vault as it is now, with these steering flags, has digest %s, not %s: the vault, the binary or the flags changed since the plan was made; nothing was written", plan.PlanDigest, a.opts.PlanDigest)
	}
	if !plan.Enable {
		issues := make([]contract.Issue, 0, len(plan.BlockedBy))
		for _, b := range plan.BlockedBy {
			where := b.Path
			if where == "" {
				where = b.Pattern
			}
			issues = append(issues, contract.Issue{Rule: b.Rule, Severity: contract.SeverityError, Path: where, Message: b.Detail,
				Repair: "see forgia migration plan; the migration is not enabled and nothing was written"})
		}
		if len(issues) == 0 {
			issues = append(issues, contract.Issue{Rule: RuleNotEnabled, Severity: contract.SeverityError, Path: vault.VaultDir,
				Message: "the plan does not enable the migration; nothing was written", Repair: "see forgia migration plan"})
		}
		return nil, &contract.PreconditionError{Details: issues}
	}
	if err := a.fault("after_plan"); err != nil {
		return nil, err
	}

	// Step 2: any entry named forgia. Only its presence is tested.
	taken, err := a.s.LstatRoot(BackupName)
	if err != nil {
		return nil, err
	}
	if taken != nil {
		return nil, refusal(RuleBackupExists, BackupName, "move the entry named "+BackupName+" away; the original vault is kept under that name",
			"an entry named %s exists at the project root; it is never opened, merged or replaced, and nothing was written", BackupName)
	}

	// Step 3: the atomic exchange must be available before anything is staged.
	if err := a.s.ProbeExchange(); err != nil {
		return nil, err
	}
	if err := a.fault("after_probe"); err != nil {
		return nil, err
	}

	// Step 4: the staged vault, in a new wrapper. A leftover of an earlier run
	// is reported by name and never opened or removed.
	if a.leftover, err = a.stagingNames(); err != nil {
		return nil, err
	}
	name, err := newStagingName()
	if err != nil {
		return nil, err
	}
	g, err := a.s.CreateStaging(name)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	res, err := a.staged(lock, g, plan)
	return res, left(err, a.leftName(g))
}

// leftName returns the name of the wrapper when it still exists.
func (a *applier) leftName(g *vault.Staging) string {
	if fi, err := a.s.LstatRoot(g.Name()); err != nil || fi == nil {
		return ""
	}
	return g.Name()
}

func newStagingName() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", vault.Errorf(vault.CodeIO, "a staging name cannot be generated")
	}
	return StagingPrefix + hex.EncodeToString(b[:]), nil
}

// staged runs steps 4 to 9 with the wrapper g.
func (a *applier) staged(lock *vault.VaultLock, g *vault.Staging, plan *Plan) (*ApplyResult, error) {
	if err := a.fault("stage.after_wrapper"); err != nil {
		return nil, err
	}
	rec, recordBytes, err := a.build(g, plan)
	if err != nil {
		return nil, err
	}
	// The lock of the staged vault: its own file, created 0600 by the first
	// writer of the staged vault (the selection initializer), never a copy of
	// the original's. From here both locks are held until the outcome is
	// final.
	stagedLock, err := g.Store().LockVaultForMigration(a.ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stagedLock.Release() }()
	if err := a.fault("stage.after_lock"); err != nil {
		return nil, err
	}

	// Step 5.
	if err := a.verifyStaged(g.Store(), plan, rec, recordBytes); err != nil {
		return nil, err
	}
	if err := a.fault("after_stage_verify"); err != nil {
		return nil, err
	}
	// The content is verified. Until here the staged vault directory was
	// 0700; now the vault directory and every directory above a carried or
	// recovered file get the mode bits of the original (permission,
	// set-group-ID, sticky), and those directories and files must have the
	// owner and the group of the original. Forgia changes no owner and no
	// group: a difference is refused here, before the exchange.
	if err := g.Seal(); err != nil {
		var origin *vault.StagedOriginError
		if errors.As(err, &origin) {
			return nil, refusal(RuleStagedInvalid, vault.VaultDir,
				"run forgia migration apply as the owner of the original vault and with its group as the effective group, or align the owner and the group of the original; Forgia never changes an owner or a group, and it does not migrate access control lists or extended attributes",
				"the staged vault cannot keep the mode bits, the owner or the group of the original vault; nothing was exchanged and the original vault is unchanged. Findings: %s",
				summarize(origin.Findings))
		}
		return nil, err
	}

	// Step 6: the original must still be the vault of the plan.
	head, err := SourceHead(a.ctx, a.s)
	if err != nil {
		return nil, err
	}
	if head != plan.SourceHead {
		return nil, refusal(RulePlanStale, vault.VaultDir, applyRepair,
			"the original vault changed while the new vault was staged (source head %s, the plan has %s); nothing was exchanged", head, plan.SourceHead)
	}
	if err := a.fault("after_head_check"); err != nil {
		return nil, err
	}
	if err := g.Exchange(); err != nil {
		return nil, err
	}
	if err := a.fault("after_exchange"); err != nil {
		return nil, err
	}
	// Steps 7 to 9.
	return a.decideAndComplete(lock, g, rec, vault.Revision(recordBytes))
}

// decideAndComplete runs steps 7 to 9 in the state "pending": the new vault
// is .forgia and the original is parked in g. Both locks are held.
func (a *applier) decideAndComplete(lock *vault.VaultLock, g *vault.Staging, rec *Record, recordSHA256 string) (*ApplyResult, error) {
	// Step 7: the decision.
	head, err := SourceHead(a.ctx, g.Store())
	if err != nil && !softFailure(err) && vault.CodeOf(err) != vault.CodeInvalidPolicy {
		return nil, err
	}
	var findings []string
	switch {
	case err != nil:
		findings = append(findings, "the head of the parked original cannot be computed: "+errorMessage(err))
	case head != rec.SourceHead:
		findings = append(findings, fmt.Sprintf("the parked original changed: its head is %s, the record has %s", head, rec.SourceHead))
	}
	more, err := a.decide(rec)
	if err != nil {
		return nil, err
	}
	if findings = append(findings, more...); len(findings) > 0 {
		return nil, a.exchangeBack(g, findings)
	}
	if err := a.fault("after_decision"); err != nil {
		return nil, err
	}

	// Step 8: the original becomes the backup, without replacing.
	if err := g.ToBackup(); err != nil {
		if vault.CodeOf(err) == vault.CodeConflict {
			return nil, refusal(RuleBackupExists, BackupName, "move the entry named "+BackupName+" away and run forgia migration apply again",
				"an entry named %s appeared at the project root; it is never opened, merged or replaced. The migration is pending with the original vault parked in %s/%s", BackupName, g.Name(), vault.VaultDir)
		}
		return nil, err
	}
	if err := a.fault("after_rename"); err != nil {
		return nil, err
	}

	// Step 9: the completion file, then the wrapper when it is empty.
	return a.complete(lock, rec, recordSHA256, g)
}

// complete writes the completion file (atomically, never replacing) and
// removes the staging wrapper when it is empty. g may be nil.
func (a *applier) complete(lock *vault.VaultLock, rec *Record, recordSHA256 string, g *vault.Staging) (*ApplyResult, error) {
	data, err := contract.CanonicalOf(map[string]any{
		"schema": SchemaCompletion, "record_sha256": recordSHA256, "plan_digest": rec.PlanDigest,
		"source_head": rec.SourceHead, "backup": BackupName,
	})
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the completion file cannot be encoded")
	}
	if _, err := lock.Tx().Create(a.ctx, CompletionPath, append(data, '\n')); err != nil {
		return nil, err
	}
	if err := a.fault("after_completion"); err != nil {
		return nil, err
	}
	if g != nil {
		removed, err := g.Remove()
		if err != nil {
			return nil, err
		}
		if !removed {
			a.leftover = append(a.leftover, g.Name())
			sort.Strings(a.leftover)
		}
	}
	return a.result(rec, true, Present)
}

// exchangeBack undoes the exchange after a failed decision: the original is
// .forgia again, byte-identical, and the staged vault stays under its staging
// name. It returns the refusal migration_verify_failed.
func (a *applier) exchangeBack(g *vault.Staging, findings []string) error {
	if err := a.fault("back.before_exchange"); err != nil {
		return err
	}
	if err := g.Exchange(); err != nil {
		return err
	}
	if err := a.fault("back.after_exchange"); err != nil {
		return err
	}
	return refusal(RuleVerifyFailed, vault.VaultDir, "see the findings; "+applyRepair,
		"the decision failed, so the exchange was undone: the original vault is .forgia again, unchanged, and the new vault stays in %s. Findings: %s",
		g.Name(), summarize(findings))
}

func summarize(findings []string) string {
	const max = 10
	if len(findings) > max {
		return strings.Join(findings[:max], "; ") + fmt.Sprintf("; and %d more", len(findings)-max)
	}
	return strings.Join(findings, "; ")
}

// resumePending continues a migration whose original is parked: the row
// "pending" of the state table. lock is the held lock of the live vault.
func (a *applier) resumePending(lock *vault.VaultLock, st State) (*ApplyResult, error) {
	g, err := a.s.OpenStaging(st.Staging)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	parkedLock, err := g.Store().LockVaultForMigration(a.ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = parkedLock.Release() }()
	if err := a.fault("resume.after_lock"); err != nil {
		return nil, err
	}
	if err := a.others(st.Staging); err != nil {
		return nil, err
	}
	return a.decideAndComplete(lock, g, st.Record, st.RecordSHA256)
}

// others records the staging directories besides own as leftovers.
func (a *applier) others(own string) error {
	names, err := a.stagingNames()
	if err != nil {
		return err
	}
	a.leftover = nil
	for _, name := range names {
		if name != own {
			a.leftover = append(a.leftover, name)
		}
	}
	return nil
}

// resumeAfterRename continues a migration that was interrupted after the
// rename of the original to forgia/: the head of forgia/ is checked against
// the record and the decision is repeated. On success the completion file is
// written. On a failure see restore.
func (a *applier) resumeAfterRename(lock *vault.VaultLock, st State) (*ApplyResult, error) {
	if err := a.fault("resume.after_lock"); err != nil {
		return nil, err
	}
	if err := a.others(st.Staging); err != nil {
		return nil, err
	}
	rec := st.Record
	var findings []string
	head, err := backupHead(a.ctx, a.s)
	switch {
	case err != nil && !softFailure(err) && vault.CodeOf(err) != vault.CodeInvalidPolicy:
		return nil, err
	case err != nil:
		findings = append(findings, "the head of "+BackupName+"/ cannot be computed: "+errorMessage(err))
	case head != rec.SourceHead:
		findings = append(findings, fmt.Sprintf("%s/ changed: its head is %s, the record has %s", BackupName, head, rec.SourceHead))
	}
	more, err := a.decide(rec)
	if err != nil {
		return nil, err
	}
	if findings = append(findings, more...); len(findings) > 0 {
		return nil, a.restore(st, findings)
	}
	if err := a.fault("after_decision"); err != nil {
		return nil, err
	}
	// The wrapper of the interrupted run is removed when it is still there
	// and empty.
	var g *vault.Staging
	if fi, err := a.s.LstatRoot(st.Staging); err != nil {
		return nil, err
	} else if fi != nil && fi.IsDir() {
		if g, err = a.s.OpenStaging(st.Staging); err != nil {
			return nil, err
		}
		defer g.Close()
	}
	return a.complete(lock, rec, st.RecordSHA256, g)
}

// restore handles a failed repeated decision after the rename (gate
// conditions S1 and S2). The live vault is compared with the full inventory
// of the staged vault that the record froze: every expected path with its
// SHA-256 and no unexpected path, with only the two lock files, logs/ and
// run/ left out. Only on full equality is the original brought back, and
// then through states of the state table: forgia/ is first moved back under
// the staging name, which is the state "pending", and the exchange back
// follows as in step 7. Otherwise nothing is changed.
func (a *applier) restore(st State, findings []string) error {
	rec := st.Record
	diff, err := a.compareInventory(a.s, rec.Inventory)
	if err != nil {
		return err
	}
	if len(diff) > 0 {
		return refusal(RuleVerifyFailed, vault.VaultDir,
			"the new vault was changed after it was staged, so Forgia does not replace it; restore the original by hand (two renames) or repair the findings",
			"the repeated decision failed and the live vault differs from the inventory of the staged vault in the record; nothing was changed. Findings: %s. Differences: %s",
			summarize(findings), summarize(diff))
	}
	// S1, first operation: the wrapper, when the interrupted run removed it.
	fi, err := a.s.LstatRoot(st.Staging)
	if err != nil {
		return err
	}
	if fi == nil {
		if err := a.s.CreateStagingWrapper(st.Staging); err != nil {
			return err
		}
	}
	if err := a.fault("restore.after_wrapper"); err != nil {
		return err
	}
	g, err := a.s.OpenStaging(st.Staging)
	if err != nil {
		return err
	}
	defer g.Close()
	// Second operation: forgia/ back under the staging name. The state is
	// "pending" from here.
	if err := g.FromBackup(); err != nil {
		return err
	}
	if err := a.fault("restore.after_move"); err != nil {
		return err
	}
	parkedLock, err := g.Store().LockVaultForMigration(a.ctx)
	if err != nil {
		return err
	}
	defer func() { _ = parkedLock.Release() }()
	// Third operation: the exchange back of step 7.
	return a.exchangeBack(g, findings)
}

// build writes the staged vault into g, in the order of step 4, and returns
// the record with the exact bytes that were written.
func (a *applier) build(g *vault.Staging, plan *Plan) (*Record, []byte, error) {
	tb := &builder{ctx: a.ctx, s: a.s, opts: a.opts.Options}
	if err := tb.loadTemplate(); err != nil {
		return nil, nil, err
	}
	expected := map[string]string{}
	put := func(p string, data []byte) error {
		if _, twice := expected[p]; twice {
			return vault.Errorf(vault.CodeIO, "the staged vault would hold %s twice", p)
		}
		if err := g.Write(p, data); err != nil {
			return err
		}
		expected[p] = vault.Revision(data)
		return nil
	}
	carry := func(ref FileRef) error {
		if _, twice := expected[ref.Path]; twice {
			return vault.Errorf(vault.CodeIO, "the staged vault would hold %s twice", ref.Path)
		}
		res, err := g.CopyFrom(a.ctx, ref.Path, math.MaxInt64)
		if err != nil {
			return err
		}
		if res.SHA256 != ref.SHA256 {
			return refusal(RulePlanStale, ref.Path, applyRepair, "%s changed since the plan was made; nothing was exchanged", ref.Path)
		}
		expected[ref.Path] = ref.SHA256
		return nil
	}
	fromOriginal := map[string]bool{}
	for _, ref := range plan.Carry {
		fromOriginal[ref.Path] = true
	}
	for _, item := range plan.Recover {
		for _, ref := range item.Files {
			fromOriginal[ref.Path] = true
		}
	}

	// The managed scaffold without Dev Guide. Base paths are never
	// scaffolded and the ignore file follows its own rule.
	for _, p := range sortedKeys(tb.tmpl) {
		if isBasePath(p) || p == steeringIgnorePath || fromOriginal[p] {
			continue
		}
		if err := put(p, tb.tmpl[p]); err != nil {
			return nil, nil, err
		}
	}
	if err := a.fault("stage.after_scaffold"); err != nil {
		return nil, nil, err
	}

	// The base files, byte-identical.
	var ignoreRef *FileRef
	for i, ref := range plan.Carry {
		if ref.Path == steeringIgnorePath {
			ignoreRef = &plan.Carry[i]
			continue
		}
		if err := carry(ref); err != nil {
			return nil, nil, err
		}
	}
	if err := a.fault("stage.after_base"); err != nil {
		return nil, nil, err
	}

	// The ignore file by the rule of the plan.
	switch plan.Gitignore.Action {
	case ignoreActionTemplate:
		if err := put(steeringIgnorePath, tb.tmpl[steeringIgnorePath]); err != nil {
			return nil, nil, err
		}
	case ignoreActionCarry:
		if ignoreRef == nil {
			return nil, nil, vault.Errorf(vault.CodeIO, "the plan carries the ignore file and does not list it")
		}
		if err := carry(*ignoreRef); err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, vault.Errorf(vault.CodeIO, "the plan has no ignore file for the new vault")
	}
	for _, owned := range plan.Gitignore.OwnedFiles {
		if owned != OwnedSteeringIgnore {
			return nil, nil, vault.Errorf(vault.CodeIO, "the plan lists an owned ignore file that this binary does not know: %s", owned)
		}
		if err := put(owned, []byte(ownedSteeringIgnore)); err != nil {
			return nil, nil, err
		}
	}
	if err := a.fault("stage.after_ignore"); err != nil {
		return nil, nil, err
	}

	// The managed selection through the FD-016 initializer: the empty
	// selection with the options of the plan.
	selection, created, err := steering.InitProjectSelection(a.ctx, g.Store(), a.opts.Steering)
	if err != nil {
		return nil, nil, err
	}
	if !created || selection.Revision == "" {
		return nil, nil, vault.Errorf(vault.CodeIO, "the staged vault already held a steering manifest")
	}
	if _, twice := expected[ManifestPath]; twice {
		return nil, nil, vault.Errorf(vault.CodeIO, "the staged vault would hold %s twice", ManifestPath)
	}
	expected[ManifestPath] = selection.Revision
	if err := a.fault("stage.after_selection"); err != nil {
		return nil, nil, err
	}

	// The recovered items, byte-identical at the same paths.
	for _, item := range plan.Recover {
		for _, ref := range item.Files {
			if err := carry(ref); err != nil {
				return nil, nil, err
			}
		}
	}
	if err := a.fault("stage.after_recovered"); err != nil {
		return nil, nil, err
	}

	// Last, the record, with the full inventory of the staged vault.
	rec := &Record{Schema: SchemaRecord, Tool: a.opts.Tool, PlanDigest: plan.PlanDigest, SourceHead: plan.SourceHead,
		Staging: g.Name(), Recovered: plan.Recover, Manual: plan.Manual, Inventory: make([]FileRef, 0, len(expected))}
	if rec.Recovered == nil {
		rec.Recovered = []Recovered{}
	}
	if rec.Manual == nil {
		rec.Manual = []ManualItem{}
	}
	for _, p := range sortedKeys(expected) {
		rec.Inventory = append(rec.Inventory, FileRef{Path: p, SHA256: expected[p]})
	}
	data, err := rec.encode()
	if err != nil {
		return nil, nil, err
	}
	if parseRecord(data) == nil {
		return nil, nil, vault.Errorf(vault.CodeIO, "the record that was built is not a valid record")
	}
	if err := g.Write(RecordPath, data); err != nil {
		return nil, nil, err
	}
	if err := a.fault("stage.after_record"); err != nil {
		return nil, nil, err
	}
	return rec, data, nil
}

// encode returns the bytes of the record: canonical JSON and a line end.
func (r *Record) encode() ([]byte, error) {
	m, err := jsonMap(r)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the record cannot be encoded")
	}
	data, err := contract.CanonicalOf(m)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the record cannot be encoded")
	}
	return append(data, '\n'), nil
}

// verifyStaged is step 5: every file of the staged vault equals the
// inventory of the record, nothing unplanned is present, every scaffold file
// that the plan lists is there, the record is the one that was written, the
// policy loads with the original bytes and the FD-016 resolver returns the
// empty selection.
func (a *applier) verifyStaged(staged *vault.Store, plan *Plan, rec *Record, recordBytes []byte) error {
	fail := func(findings []string) error {
		return refusal(RuleStagedInvalid, vault.VaultDir, "run forgia migration apply again; the staged vault is never exchanged when it is not what the plan describes",
			"the staged vault is not what the plan describes; nothing was exchanged and the original vault is unchanged. Findings: %s", summarize(findings))
	}
	findings, err := a.compareInventory(staged, rec.Inventory)
	if err != nil {
		return err
	}
	inventory := map[string]string{}
	for _, ref := range rec.Inventory {
		inventory[ref.Path] = ref.SHA256
	}
	planned := append([]FileRef{}, plan.Carry...)
	for _, item := range plan.Recover {
		planned = append(planned, item.Files...)
	}
	for _, ref := range planned {
		if inventory[ref.Path] != ref.SHA256 {
			findings = append(findings, ref.Path+" does not have the planned digest")
		}
	}
	for _, sc := range plan.Scaffold {
		if sc.Path == RecordPath || sc.Path == CompletionPath {
			continue
		}
		got, held := inventory[sc.Path]
		if !held || sc.SHA256 != "" && got != sc.SHA256 {
			findings = append(findings, "the scaffold file "+sc.Path+" is missing or differs from the plan")
		}
	}
	doc, err := staged.ReadFile(a.ctx, RecordPath, maxRecordBytes)
	switch {
	case err != nil && !softFailure(err):
		return err
	case err != nil || doc.Revision != vault.Revision(recordBytes):
		findings = append(findings, "the record is not the one that was written")
	}
	if _, err := staged.Policy(); err != nil {
		if vault.CodeOf(err) != vault.CodeInvalidPolicy {
			return err
		}
		findings = append(findings, "the policy of the staged vault does not load")
	} else if got := inventory[policyPath]; got == "" || got != plan.Policy.SHA256 {
		findings = append(findings, "the policy of the staged vault does not have the original bytes")
	}
	resolved, err := steering.Resolve(a.ctx, staged, "")
	switch {
	case err != nil && !softFailure(err) && vault.CodeOf(err) != vault.CodePreconditionFailed:
		return err
	case err != nil:
		findings = append(findings, "the steering selection of the staged vault does not resolve: "+errorMessage(err))
	case len(resolved.Packages) != 0 || len(resolved.Documents) != 0:
		findings = append(findings, "the steering selection of the staged vault is not empty")
	}
	if len(findings) > 0 {
		return fail(findings)
	}
	return nil
}

// lockParents are the directories that hold nothing but a lock file in a
// vault that is otherwise equal to its inventory.
var lockParents = map[string]bool{vault.VaultDir + "/archive": true}

// compareInventory compares the vault of s with an inventory: every
// expected path with its SHA-256 and no unexpected path. The two lock files,
// logs/ and run/ are left out, and so is the record itself, whose digest the
// inventory cannot hold. It returns the differences; an empty list is full
// equality.
func (a *applier) compareInventory(s *vault.Store, inventory []FileRef) ([]string, error) {
	want := map[string]string{}
	dirs := map[string]bool{vault.VaultDir: true}
	for _, ref := range inventory {
		want[ref.Path] = ref.SHA256
		for d := parentDir(ref.Path); d != "" && !dirs[d]; d = parentDir(d) {
			dirs[d] = true
		}
	}
	lb := &builder{ctx: a.ctx, s: s}
	if _, err := s.Policy(); err != nil {
		if vault.CodeOf(err) != vault.CodeInvalidPolicy {
			return nil, err
		}
		return []string{"the policy of the vault does not load"}, nil
	}
	if err := lb.list(); err != nil {
		return nil, err
	}
	if len(lb.listFailed) > 0 {
		return nil, lb.listFailed[0].err
	}
	var diff []string
	seen := map[string]bool{}
	for _, e := range lb.inv.entries {
		if e.Outside || e.Path == RecordPath {
			continue
		}
		switch {
		case e.Kind == vault.KindDir:
			if !dirs[e.Path] && !lockParents[e.Path] {
				diff = append(diff, "unexpected directory "+e.Path)
			} else if e.Denied || e.Unreadable {
				diff = append(diff, e.Path+" cannot be listed")
			}
		case e.Kind != vault.KindFile:
			diff = append(diff, "unexpected entry "+e.Path)
		default:
			sum, expected := want[e.Path]
			switch {
			case !expected:
				diff = append(diff, "unexpected file "+e.Path)
			case e.Denied || e.Unreadable:
				seen[e.Path] = true
				diff = append(diff, e.Path+" cannot be read")
			case e.SHA256 != sum:
				seen[e.Path] = true
				diff = append(diff, e.Path+" differs")
			default:
				seen[e.Path] = true
			}
		}
	}
	for _, ref := range inventory {
		if !seen[ref.Path] {
			diff = append(diff, ref.Path+" is missing")
		}
	}
	sort.Strings(diff)
	return diff, nil
}

// decide validates every recovered item of the record in the live vault with
// the existing validators and compares its bytes with the record: the
// SHA-256 of every file for every kind, the write validation of an
// architecture file and of a context, and contract validation with records
// verification for a paired family. It returns the findings; an empty list
// is a passed decision. An error is a failure of the run, not a finding.
func (a *applier) decide(rec *Record) ([]string, error) {
	if err := a.fault("decision.fail"); err != nil {
		return []string{"injected: " + err.Error()}, nil
	}
	var findings []string
	note := func(format string, args ...any) { findings = append(findings, fmt.Sprintf(format, args...)) }
	// soft reports an error that is a finding about one item.
	soft := func(err error) bool { return softFailure(err) || vault.CodeOf(err) == vault.CodeInvalidPolicy }
	kit := a.opts.Kit
	kit.Env.Steering = a.opts.View

	for _, item := range rec.Recovered {
		intact := true
		for _, ref := range item.Files {
			res, err := a.s.HashFile(a.ctx, ref.Path, math.MaxInt64)
			switch {
			case err != nil && !soft(err):
				return nil, err
			case err != nil:
				intact = false
				note("%s cannot be read in the new vault (%s)", ref.Path, vault.CodeOf(err))
			case res.SHA256 != ref.SHA256:
				intact = false
				note("%s differs from the recovered bytes", ref.Path)
			}
		}
		if !intact {
			continue
		}
		switch {
		case item.Kind == "architecture" || item.Kind == "context":
			for _, ref := range item.Files {
				doc, err := a.s.ReadFile(a.ctx, ref.Path, vault.MaxStoredDocumentBytes)
				if err != nil {
					if !soft(err) {
						return nil, err
					}
					note("%s cannot be read in the new vault (%s)", ref.Path, vault.CodeOf(err))
					continue
				}
				var verr error
				if item.Kind == "architecture" {
					verr = vault.ValidateArchitectureContent(strings.TrimPrefix(ref.Path, vaultPrefix), doc.Data)
				} else {
					name, _ := strings.CutSuffix(baseName(ref.Path), ".yaml")
					verr = vault.ValidateContextContent(name, doc.Data)
				}
				if verr != nil {
					note("%s is not valid in the new vault: %s", ref.Path, errorMessage(verr))
				}
			}
		case item.Kind == "fd-family" && item.Layout == layoutPaired:
			more, err := a.decidePaired(kit, item)
			if err != nil {
				if !soft(err) {
					return nil, err
				}
				note("the paired family %s cannot be validated in the new vault: %s", item.ID, errorMessage(err))
			}
			findings = append(findings, more...)
		}
	}
	return findings, nil
}

// decidePaired validates one recovered paired family in the live vault:
// every contract valid and not stale, and the records of every SDD verified.
func (a *applier) decidePaired(kit records.Kit, item Recovered) ([]string, error) {
	if kit.Schemas == nil || kit.Env.Validator == nil {
		return []string{"no contract validator is available, so the paired family " + item.ID + " cannot be validated"}, nil
	}
	var findings []string
	verdict := func(what string, rep contract.Report) {
		switch {
		case !rep.Valid:
			findings = append(findings, what+" is not valid in the new vault")
		case rep.Stale:
			findings = append(findings, what+" is stale in the new vault")
		}
	}
	rep, err := contract.ValidateFD(a.ctx, a.s, kit.Env, item.ID)
	if err != nil {
		return nil, err
	}
	verdict(item.ID, rep)
	prefix := fdDir + "/" + item.ID + "/sdd/"
	sdds := map[string]bool{}
	for _, ref := range item.Files {
		if rest, ok := strings.CutPrefix(ref.Path, prefix); ok {
			if id, _, nested := strings.Cut(rest, "/"); nested && vault.ValidateID(vault.DocSDD, id) == nil {
				sdds[id] = true
			}
		}
	}
	for _, sdd := range sortedKeys(sdds) {
		rep, err := contract.ValidateSDD(a.ctx, a.s, kit.Env, item.ID, sdd)
		if err != nil {
			return nil, err
		}
		verdict(item.ID+"/"+sdd, rep)
		inv, err := records.InventoryOf(a.ctx, a.s, kit, item.ID, sdd)
		if err != nil {
			return nil, err
		}
		if !inv.Verified {
			findings = append(findings, "the records of "+item.ID+"/"+sdd+" do not verify in the new vault"+attemptIssues(inv))
		}
	}
	return findings, nil
}
