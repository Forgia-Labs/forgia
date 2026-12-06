package contract

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Repair outcomes (RepairReport.Outcome).
const (
	OutcomeAbsent        = "absent"         // no folder: nothing to do
	OutcomeComplete      = "complete"       // committed pair, nothing (or only a defensive removal) done
	OutcomeRolledBack    = "rolled_back"    // an interrupted write was undone
	OutcomeRolledForward = "rolled_forward" // an interrupted write was completed
	OutcomeBlocked       = "blocked"        // not repairable by Forgia; see Blockers
)

const repairInvalidJSON = "restore the JSON from version control or correct it by hand; Repair does not rewrite it"

// RepairAction is one filesystem action taken by Repair.
type RepairAction struct{ Action, Path string }

// RepairReport describes what Repair found and did. Before lists the files
// present as letters joined by "+" (L lifecycle, P pending Markdown, J JSON,
// M Markdown), "D" for an empty folder and "absent" for no folder. Row is the
// state table row applied (0 when none). Blockers explain a blocked outcome.
// ReplacedMarkdownSHA256 is the digest of the Markdown displaced by a roll
// forward of an update (row 10).
type RepairReport struct {
	Ref                    Ref
	Before, Outcome        string
	Row                    int
	Actions                []RepairAction
	Blockers               []Issue
	ReplacedMarkdownSHA256 string
}

// Repair resolves an interrupted create or update of ref under the vault lock
// held by the caller, following the state table of the SDD (rows 1-13): stray
// temporary files are removed first, an incomplete create is rolled back (or
// forward when its pending file and JSON allow), an update is rolled back or
// forward by comparing the digest bound in the JSON with the pending file.
// Every removal passes the file's own digest. Repair never creates
// lifecycle.json and never invents an author: a committed pair without it is
// blocked with lifecycle_missing. It is idempotent. A blocked state is
// reported, not returned as an error; errors are policy, I/O and platform
// failures. Crash behavior: each step is one store primitive, so a crash
// leaves a state that a second Repair resolves.
func Repair(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref) (RepairReport, error) {
	return recoverPending(ctx, tx, v, ref)
}

// LoadForWrite is the first step of every mutating operation: recoverPending,
// then Load, under the caller's lock. A blocked recovery refuses the write with
// a *PreconditionError carrying the blockers (and a nil pair); the report is
// always returned.
func LoadForWrite(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref) (*Pair, RepairReport, error) {
	rep, err := recoverPending(ctx, tx, v, ref)
	if err != nil {
		return nil, rep, err
	}
	if rep.Outcome == OutcomeBlocked {
		return nil, rep, &PreconditionError{Details: append([]Issue(nil), rep.Blockers...)}
	}
	p, err := Load(ctx, tx.Store, v, ref)
	if err != nil {
		return nil, rep, err
	}
	return p, rep, nil
}

type repairFile struct {
	present bool
	large   bool
	data    []byte // L and J only
	sha     string
}

func readRepairFile(ctx context.Context, tx *vault.Tx, rel string, max int64, keep bool) (repairFile, error) {
	if keep {
		doc, st, err := readOpt(ctx, tx.Store, rel, max)
		if err != nil {
			return repairFile{}, err
		}
		switch st {
		case filePresent:
			return repairFile{present: true, data: doc.Data, sha: doc.Revision}, nil
		case fileTooLarge:
			return repairFile{present: true, large: true}, nil
		}
		return repairFile{}, nil
	}
	if err := tx.CheckRead(rel); err != nil {
		return repairFile{}, err
	}
	ok, err := tx.Exists(rel)
	if err != nil || !ok {
		return repairFile{}, err
	}
	res, err := tx.HashFile(ctx, rel, max)
	if err != nil {
		if vault.CodeOf(err) == vault.CodeInvalidInput {
			return repairFile{present: true, large: true}, nil
		}
		return repairFile{}, err
	}
	return repairFile{present: true, sha: res.SHA256}, nil
}

func (r *RepairReport) block(row int, rule, path, msg, repair string) {
	r.Row = row
	r.Outcome = OutcomeBlocked
	r.Blockers = append(r.Blockers, Issue{Rule: rule, Severity: SeverityError, Path: path, Message: msg, Repair: repair})
}

func (r *RepairReport) act(action, path string) {
	r.Actions = append(r.Actions, RepairAction{Action: action, Path: path})
}

// ownLifecycle reports whether data is the lifecycle Forgia's own create
// writes: schema-valid, naming ref, status planned, exactly one history entry
// null -> planned.
func ownLifecycle(v *Validator, ref Ref, data []byte) bool {
	if HasErrors(v.Validate(SchemaLifecycle, data)) {
		return false
	}
	var l Lifecycle
	if json.Unmarshal(data, &l) != nil {
		return false
	}
	return l.Kind == string(ref.Kind) && l.FD == ref.FD && l.SDD == ref.SDD && l.Status == StatusPlanned &&
		len(l.History) == 1 && l.History[0].From == nil && l.History[0].To == StatusPlanned
}

// boundDigest returns markdown.sha256 of a schema-valid contract JSON.
func boundDigest(v *Validator, ref Ref, data []byte) (string, []Issue) {
	if is := v.Validate(ref.Schema(), data); HasErrors(is) {
		return "", is
	}
	var m struct {
		Markdown MarkdownRef `json:"markdown"`
	}
	if json.Unmarshal(data, &m) != nil {
		return "", []Issue{{Rule: "json_invalid", Severity: SeverityError, Message: "the JSON does not decode"}}
	}
	return m.Markdown.SHA256, nil
}

// recoverPending is Repair; LoadForWrite and Commit call it by this name.
func recoverPending(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref) (rep RepairReport, err error) {
	rep.Ref = ref
	if err := ref.Validate(); err != nil {
		return rep, err
	}
	paths := ref.Paths()
	exists, err := tx.Exists(paths.Dir)
	if err != nil {
		return rep, err
	}
	if !exists {
		rep.Before, rep.Outcome = "absent", OutcomeAbsent
		return rep, nil
	}
	tr, err := tx.RemoveTemps(ctx, paths.Dir)
	if err != nil {
		return rep, err
	}
	for _, n := range tr.Removed {
		rep.act("remove_temp", paths.Dir+"/"+n)
	}
	L, err := readRepairFile(ctx, tx, paths.Lifecycle, MaxContractBytes, true)
	if err != nil {
		return rep, err
	}
	J, err := readRepairFile(ctx, tx, paths.JSON, MaxContractBytes, true)
	if err != nil {
		return rep, err
	}
	P, err := readRepairFile(ctx, tx, paths.Pending, MaxMarkdownBytes, false)
	if err != nil {
		return rep, err
	}
	M, err := readRepairFile(ctx, tx, paths.Markdown, MaxMarkdownBytes, false)
	if err != nil {
		return rep, err
	}
	var present []string
	for _, f := range []struct {
		name string
		f    repairFile
	}{{"L", L}, {"P", P}, {"J", J}, {"M", M}} {
		if f.f.present {
			present = append(present, f.name)
		}
	}
	rep.Before = "D"
	if len(present) > 0 {
		rep.Before = strings.Join(present, "+")
	}
	if L.large || J.large || P.large || M.large {
		rep.block(0, "document_too_large", paths.Dir, "a pair file exceeds its size limit; Repair does not touch it", repairRestoreFile)
		return rep, nil
	}
	unexpected := func(msg string) {
		rep.block(13, "lifecycle_unexpected", paths.Dir, msg, "inspect the folder and restore or remove the unexpected files by hand")
	}
	removeP := func() error {
		if err := tx.Remove(ctx, paths.Pending, P.sha, MaxMarkdownBytes, false); err != nil {
			return err
		}
		rep.act("remove_pending", paths.Pending)
		return nil
	}
	// rollBackCreate undoes an interrupted create. It classifies the folder
	// first: anything that is not Forgia's own uncommitted file (a foreign
	// file or directory, sdd/ content) blocks the state and nothing is removed.
	rollBackCreate := func(withP bool) error {
		entries, err := tx.ReadDir(ctx, paths.Dir)
		if err != nil {
			return err
		}
		for _, en := range entries {
			full := path.Join(paths.Dir, en.Name)
			if en.Kind != vault.KindFile || (full != paths.Lifecycle && full != paths.Pending) {
				unexpected("the folder holds files that are not part of the pair")
				return nil
			}
		}
		if withP {
			if err := removeP(); err != nil {
				return err
			}
		}
		if L.present {
			if err := tx.Remove(ctx, paths.Lifecycle, L.sha, MaxContractBytes, false); err != nil {
				return err
			}
			rep.act("remove_lifecycle", paths.Lifecycle)
		}
		if err := tx.RemoveEmptyDir(ctx, paths.Dir); err != nil {
			if vault.CodeOf(err) == vault.CodeConflict {
				unexpected("the folder holds files that are not part of the pair")
				return nil
			}
			return err
		}
		rep.act("remove_dir", paths.Dir)
		return nil
	}

	switch {
	case !J.present && !M.present:
		switch {
		case !L.present && !P.present: // row 1
			rep.Row = 1
			if err := rollBackCreate(false); err != nil {
				return rep, err
			}
			if rep.Outcome != OutcomeBlocked {
				rep.Outcome = OutcomeRolledBack
			}
		case L.present && !P.present: // row 2
			if !ownLifecycle(v, ref, L.data) {
				unexpected("lifecycle.json is not the one written by a Forgia create")
				return rep, nil
			}
			rep.Row = 2
			if err := rollBackCreate(false); err != nil {
				return rep, err
			}
			if rep.Outcome != OutcomeBlocked {
				rep.Outcome = OutcomeRolledBack
			}
		case L.present && P.present: // row 3
			if !ownLifecycle(v, ref, L.data) {
				unexpected("lifecycle.json is not the one written by a Forgia create")
				return rep, nil
			}
			rep.Row = 3
			if err := rollBackCreate(true); err != nil {
				return rep, err
			}
			if rep.Outcome != OutcomeBlocked {
				rep.Outcome = OutcomeRolledBack
			}
		default: // pending file without lifecycle or JSON
			unexpected("a pending Markdown exists without lifecycle.json and JSON")
		}
		return rep, nil
	case J.present && !M.present:
		if !P.present { // row 6
			rep.block(6, "pair_missing", paths.Markdown, "the JSON exists but the Markdown and the pending file are missing", repairRestoreFile)
			return rep, nil
		}
		bind, jis := boundDigest(v, ref, J.data)
		if jis != nil { // row 12
			rep.Row = 12
			rep.Outcome = OutcomeBlocked
			for _, i := range jis {
				i.Path, i.Repair = paths.JSON, repairInvalidJSON
				rep.Blockers = append(rep.Blockers, i)
			}
			return rep, nil
		}
		if bind != P.sha { // row 5
			rep.block(5, "pair_pending_unbound", paths.Pending, "the pending Markdown does not match the digest bound in the JSON", "restore the pair files from version control")
			return rep, nil
		}
		if err := tx.RenameNoReplace(ctx, paths.Pending, paths.Markdown); err != nil { // row 4
			return rep, err
		}
		rep.act("rename_pending", paths.Markdown)
		rep.Row, rep.Outcome = 4, OutcomeRolledForward
	case !J.present && M.present: // row 6
		rep.block(6, "pair_missing", paths.JSON, "the Markdown exists but the JSON is missing", repairRestoreFile)
		return rep, nil
	default: // J and M present
		rep.Row, rep.Outcome = 7, OutcomeComplete
		if P.present {
			if P.sha == M.sha { // row 8
				if err := removeP(); err != nil {
					return rep, err
				}
				rep.Row = 8
			} else {
				bind, jis := boundDigest(v, ref, J.data)
				if jis != nil { // row 12
					rep.Row = 12
					rep.Outcome = OutcomeBlocked
					for _, i := range jis {
						i.Path, i.Repair = paths.JSON, repairInvalidJSON
						rep.Blockers = append(rep.Blockers, i)
					}
					return rep, nil
				}
				if bind != P.sha { // row 9
					if err := removeP(); err != nil {
						return rep, err
					}
					rep.Row, rep.Outcome = 9, OutcomeRolledBack
				} else { // row 10
					if err := tx.RenameReplace(ctx, paths.Pending, paths.Markdown, M.sha, MaxMarkdownBytes); err != nil {
						return rep, err
					}
					rep.act("replace_markdown", paths.Markdown)
					rep.Row, rep.Outcome, rep.ReplacedMarkdownSHA256 = 10, OutcomeRolledForward, M.sha
				}
			}
		}
	}
	// row 11: a committed pair without lifecycle.json
	if !L.present {
		rep.block(11, "lifecycle_missing", paths.Lifecycle, "the pair is committed but lifecycle.json is missing", repairLifecycleMissing)
	}
	return rep, nil
}
