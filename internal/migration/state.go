package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Record is .forgia/migration.json (forgia.migration/v1). `forgia migration
// apply` writes it last into the staged vault, so a vault that holds it was
// built by a migration. The plan only reads it to report the state.
//
// Every member is required. Tool is a non-empty string, PlanDigest and
// SourceHead are 64 lowercase hexadecimal digits, Staging is a name that
// ValidStagingName accepts, and Recovered, Manual and Inventory are JSON
// arrays (possibly empty, never null). A file that does not hold all of this
// is not a record: see StateRecordInvalid.
type Record struct {
	Schema string `json:"schema"`
	// Tool is the version of the binary that built the staged vault.
	Tool       string `json:"tool"`
	PlanDigest string `json:"plan_digest"`
	// SourceHead is the head of the original vault that the plan was made on.
	SourceHead string `json:"source_head"`
	// Staging is the name of the staging wrapper at the project root
	// (StagingPrefix+<random>); the parked original is <Staging>/.forgia.
	Staging   string       `json:"staging"`
	Recovered []Recovered  `json:"recovered"`
	Manual    []ManualItem `json:"manual"`
	// Inventory is every file of the staged vault with its SHA-256, scaffold
	// and base files included.
	Inventory []FileRef `json:"inventory"`
}

// Completion is .forgia/migration-complete.json
// (forgia.migration-completion/v1): the only sign of a completed migration.
// It is bound to the record by four values, and it counts only when all four
// agree: RecordSHA256 is the SHA-256 of the exact bytes of the record,
// PlanDigest and SourceHead equal those of the record, and Backup is
// BackupName.
type Completion struct {
	Schema       string `json:"schema"`
	RecordSHA256 string `json:"record_sha256"`
	PlanDigest   string `json:"plan_digest"`
	SourceHead   string `json:"source_head"`
	// Backup is the name of the backup at the project root.
	Backup string `json:"backup"`
}

// StateValue names the migration state of a project.
type StateValue string

// Migration states. The last five are the states of a vault that holds the
// record; only StateCompleted is a completed migration.
const (
	// StateNoVault: the project has no .forgia.
	StateNoVault StateValue = "no_vault"
	// StateUnmanaged: no steering manifest, no steering directory, no record
	// and no completion file. Only this state can be planned.
	StateUnmanaged StateValue = "unmanaged"
	// StateManaged: a steering manifest or a steering directory, no record.
	StateManaged StateValue = "managed"
	// StateCompletionWithoutRecord: a completion file and no record.
	StateCompletionWithoutRecord StateValue = "completion_without_record"
	// StateRecordInvalid: an entry exists at the record path and it is not a
	// valid record (not a regular file that can be read, not a JSON object,
	// another schema, or a member missing or malformed). The vault is not
	// completed, whatever the completion file says, and no staging name is
	// taken from such a file.
	StateRecordInvalid StateValue = "record_invalid"
	// StatePending: record, no completion file bound to it, and the parked
	// original under the staging name.
	StatePending StateValue = "pending"
	// StateInterruptedAfterRename: record, no bound completion file, an entry
	// named forgia and no parked original.
	StateInterruptedAfterRename StateValue = "interrupted_after_rename"
	// StateOriginalMissing: record, no bound completion file, and neither the
	// parked original nor forgia (a copy or clone taken before completion).
	StateOriginalMissing StateValue = "migration_original_missing"
	// StateCompleted: a valid record and a valid completion file that equals
	// it on all four binding values.
	StateCompleted StateValue = "completed"
)

// Presence values of State.Backup and State.Completion.
const (
	Present = "present"
	Absent  = "absent"
	// Invalid: the entry exists but is not a valid, bound document.
	Invalid = "invalid"
)

// Values of the detail member "record" of a vault that holds an entry at the
// record path.
const (
	RecordValid   = "valid"
	RecordInvalid = "invalid"
)

// State is the migration state of a project, computed from entries of the
// project root and two files of the vault. No Git file is read.
type State struct {
	Value StateValue
	// Backup says whether an entry named forgia exists at the project root
	// (Present or Absent). The entry is never opened.
	Backup string
	// Manifest and SteeringDir report the two signs of a managed vault.
	Manifest, SteeringDir bool
	// RecordFound says that an entry exists at .forgia/migration.json; Record
	// is its content when it is a valid record (nil otherwise), and
	// RecordSHA256 the digest of its bytes when they could be read.
	RecordFound  bool
	Record       *Record
	RecordSHA256 string
	// Completion is Absent, Present (a valid document that equals the valid
	// record on all four binding values) or Invalid (anything else at the
	// completion path: not a regular file, not JSON, another schema, a value
	// that differs from the record, or a record that is not valid).
	Completion string
	// Staging is the staging name of a valid record, and empty otherwise;
	// Parked says that <Staging> and <Staging>/.forgia are both directories
	// (inspected with Lstat, never followed).
	Staging string
	Parked  bool
}

// Describe renders the state as one phrase.
func (st State) Describe() string {
	switch st.Value {
	case StateNoVault:
		return "the project has no vault"
	case StateUnmanaged:
		return "the vault is unmanaged and not migrated"
	case StateManaged:
		return "the vault is managed: it holds a steering manifest or a steering directory"
	case StateCompletionWithoutRecord:
		return "the vault holds a migration completion file without its record"
	case StateRecordInvalid:
		return "the vault holds a migration record that is not valid (" + RecordPath + "), so the migration is not completed"
	case StateCompleted:
		return fmt.Sprintf("the migration is completed; backup: %s", st.Backup)
	case StatePending:
		return fmt.Sprintf("the migration is pending: the original vault is parked in %s; run forgia migration apply", st.Staging)
	case StateInterruptedAfterRename:
		return "the migration was interrupted after the rename of the original vault to " + BackupName + "/; run forgia migration apply"
	case StateOriginalMissing:
		return "the migration is not completed and this project holds neither the parked original nor " + BackupName + "/; complete the migration in the project that holds the original"
	}
	return string(st.Value)
}

// Details returns the state as the members of an error detail: "state", and
// for a vault with an entry at the record path also "record" (valid or
// invalid), "backup", "completion" and, for a valid record, "staging".
func (st State) Details() map[string]any {
	d := map[string]any{"state": string(st.Value)}
	if st.RecordFound {
		d["record"] = RecordInvalid
		if st.Record != nil {
			d["record"] = RecordValid
		}
		d["backup"] = st.Backup
		d["completion"] = st.Completion
		if st.Staging != "" {
			d["staging"] = st.Staging
		}
	}
	return d
}

// NotApplicableError refuses a plan for a vault that is managed or already
// migrated. It is a precondition failure with rule migration_not_applicable;
// State holds what was found.
type NotApplicableError struct{ State State }

func (e *NotApplicableError) Error() string {
	return "precondition_failed: " + RuleNotApplicable + ": " + e.State.Describe()
}

// Unwrap returns the *contract.PreconditionError that carries the rule, so
// the common error mapping reports precondition_failed with its detail.
func (e *NotApplicableError) Unwrap() error {
	return &contract.PreconditionError{Details: []contract.Issue{{
		Rule: RuleNotApplicable, Severity: contract.SeverityError, Path: vault.VaultDir,
		Message: "forgia migration plan needs an unmanaged vault that was not migrated: " + e.State.Describe(),
		Repair:  ruleNotApplicableRepair,
	}}}
}

var stagingNamePattern = regexp.MustCompile(`^` + regexp.QuoteMeta(StagingPrefix) + `[0-9a-f]{8,64}$`)

// ValidStagingName reports whether name is a staging wrapper name:
// StagingPrefix followed by 8 to 64 lowercase hexadecimal digits.
func ValidStagingName(name string) bool { return stagingNamePattern.MatchString(name) }

const (
	maxRecordBytes     = 64 << 20
	maxCompletionBytes = 1 << 20
)

// StateOf computes the migration state of the project at projectRoot.
func StateOf(ctx context.Context, projectRoot string) (State, error) {
	s, err := vault.OpenStore(projectRoot)
	if err != nil {
		return State{}, err
	}
	defer s.Close()
	return ReadState(ctx, s)
}

// ReadState computes the migration state of the project bound to s. It
// inspects .forgia, the steering manifest, the steering directory, the
// record, the completion file, the entry named forgia and the parked original
// with Lstat, and reads only the record and the completion file, through the
// store. It writes nothing and takes no lock.
func ReadState(ctx context.Context, s *vault.Store) (State, error) {
	return readState(ctx, s, nil)
}

func readState(ctx context.Context, s *vault.Store, trace func(op, rel string)) (State, error) {
	note := func(op, rel string) {
		if trace != nil {
			trace(op, rel)
		}
	}
	exists := func(rel string) (bool, error) {
		note("lstat", rel)
		return entryExists(s, rel)
	}
	st := State{Backup: Absent, Completion: Absent}
	note("lstat", vault.VaultDir)
	// A vault entry that is a symbolic link is an error, as for every command.
	found, err := s.Exists(vault.VaultDir)
	if err != nil {
		return st, err
	}
	if !found {
		st.Value = StateNoVault
		return st, nil
	}
	if st.Manifest, err = exists(ManifestPath); err != nil {
		return st, err
	}
	if st.SteeringDir, err = exists(SteeringDir); err != nil {
		return st, err
	}
	if st.RecordFound, err = exists(RecordPath); err != nil {
		return st, err
	}
	completionFound, err := exists(CompletionPath)
	if err != nil {
		return st, err
	}
	if !st.RecordFound {
		switch {
		case completionFound:
			st.Value, st.Completion = StateCompletionWithoutRecord, Invalid
		case st.Manifest || st.SteeringDir:
			st.Value = StateManaged
		default:
			st.Value = StateUnmanaged
		}
		return st, nil
	}

	backup, err := exists(BackupName)
	if err != nil {
		return st, err
	}
	if backup {
		st.Backup = Present
	}
	note("read", RecordPath)
	recordBytes, err := readDocument(ctx, s, RecordPath, maxRecordBytes)
	if err != nil {
		return st, err
	}
	if recordBytes != nil {
		st.RecordSHA256 = vault.Revision(recordBytes)
		st.Record = parseRecord(recordBytes)
	}
	if st.Record == nil {
		// Not a record: nothing in the file is trusted, so no staging name is
		// looked up, and a completion file cannot be bound to it.
		st.Value = StateRecordInvalid
		if completionFound {
			st.Completion = Invalid
		}
		return st, nil
	}
	st.Staging = st.Record.Staging

	// The parked original is the directory <staging>/.forgia. A staging name
	// that is a symbolic link or not a directory parks nothing, and neither
	// does a regular file or a symbolic link named .forgia inside it: nothing
	// is followed or opened.
	note("lstat", st.Staging)
	wrapper, err := lstatEntry(s, st.Staging)
	if err != nil {
		return st, err
	}
	if wrapper != nil && wrapper.IsDir() {
		parkedRel := st.Staging + "/" + vault.VaultDir
		note("lstat", parkedRel)
		parked, err := lstatEntry(s, parkedRel)
		if err != nil {
			return st, err
		}
		st.Parked = parked != nil && parked.IsDir()
	}
	if completionFound {
		st.Completion = Invalid
		note("read", CompletionPath)
		data, err := readDocument(ctx, s, CompletionPath, maxCompletionBytes)
		if err != nil {
			return st, err
		}
		if data != nil && completionBound(data, st.Record, st.RecordSHA256) {
			st.Completion = Present
		}
	}
	switch {
	case st.Completion == Present:
		st.Value = StateCompleted
	case st.Parked:
		st.Value = StatePending
	case backup:
		st.Value = StateInterruptedAfterRename
	default:
		st.Value = StateOriginalMissing
	}
	return st, nil
}

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// parseRecord returns the record held by data, or nil when data is not a
// valid record: a JSON object with schema forgia.migration/v1 and every
// member of Record present and well-formed. The members are taken by their
// exact names.
func parseRecord(data []byte) *Record {
	members, ok := jsonObject(data)
	if !ok {
		return nil
	}
	var rec Record
	for name, into := range map[string]*string{
		"schema": &rec.Schema, "tool": &rec.Tool, "plan_digest": &rec.PlanDigest,
		"source_head": &rec.SourceHead, "staging": &rec.Staging,
	} {
		if !jsonMember(members[name], '"', into) {
			return nil
		}
	}
	if !jsonMember(members["recovered"], '[', &rec.Recovered) || !jsonMember(members["manual"], '[', &rec.Manual) ||
		!jsonMember(members["inventory"], '[', &rec.Inventory) {
		return nil
	}
	if rec.Schema != SchemaRecord || rec.Tool == "" || !digestPattern.MatchString(rec.PlanDigest) ||
		!digestPattern.MatchString(rec.SourceHead) || !ValidStagingName(rec.Staging) {
		return nil
	}
	return &rec
}

// completionBound reports whether data is a valid completion document that
// equals the record on all four binding values: the SHA-256 of the exact
// record bytes, the plan digest, the source head and the backup name.
func completionBound(data []byte, rec *Record, recordSHA256 string) bool {
	members, ok := jsonObject(data)
	if !ok {
		return false
	}
	var c Completion
	for name, into := range map[string]*string{
		"schema": &c.Schema, "record_sha256": &c.RecordSHA256, "plan_digest": &c.PlanDigest,
		"source_head": &c.SourceHead, "backup": &c.Backup,
	} {
		if !jsonMember(members[name], '"', into) {
			return false
		}
	}
	return c.Schema == SchemaCompletion && recordSHA256 != "" && c.RecordSHA256 == recordSHA256 &&
		c.PlanDigest == rec.PlanDigest && c.SourceHead == rec.SourceHead && c.Backup == BackupName
}

// jsonObject returns the members of data when it is one JSON object.
func jsonObject(data []byte) (map[string]json.RawMessage, bool) {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(data, &members) != nil {
		return nil, false
	}
	return members, true
}

// jsonMember decodes a member into v. The member must be present and of the
// JSON kind that starts with the given byte: '"' for a string, '[' for an
// array. A null is neither.
func jsonMember(raw json.RawMessage, first byte, v any) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == first && json.Unmarshal(raw, v) == nil
}

// readDocument reads a state file through the store. A file that cannot be
// read as a regular file within the limit, or that the policy denies, gives
// nil bytes: it then counts as present and not valid. I/O failures are errors.
func readDocument(ctx context.Context, s *vault.Store, rel string, max int64) ([]byte, error) {
	doc, err := s.ReadFile(ctx, rel, max)
	if err == nil {
		return doc.Data, nil
	}
	if vault.CodeOf(err) == vault.CodeIO {
		return nil, err
	}
	return nil, nil
}

// lstatEntry inspects the entry at the project-relative path rel with Lstat
// only: an entry of any kind is reported as it is, a symbolic link included,
// and is neither followed nor opened. A missing entry gives nil. The caller
// passes a path whose parent directories it has already inspected, so no
// symbolic link is followed on the way either.
func lstatEntry(s *vault.Store, rel string) (fs.FileInfo, error) {
	fi, err := os.Lstat(filepath.Join(s.RootPath(), filepath.FromSlash(rel)))
	switch {
	case err == nil:
		return fi, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return nil, nil
	}
	return nil, vault.Errorf(vault.CodeIO, "%s cannot be inspected", rel)
}

// entryExists reports whether an entry of any kind exists at rel: a regular
// file, a directory, a symbolic link (dangling or not) or anything else. Only
// its presence is tested, with Lstat.
func entryExists(s *vault.Store, rel string) (bool, error) {
	fi, err := lstatEntry(s, rel)
	return fi != nil, err
}
