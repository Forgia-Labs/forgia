package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"github.com/forgia-labs/forgia/internal/guardrails"
)

// The seams of the vault migration (FD-017 SDD-003): the pending-state gate
// of every writer, the lock of a writer that is not a store transaction, the
// closed backup, the staging wrapper with the atomic exchange, and the view
// on the backup. `forgia migration apply` (internal/migration) is their only
// user besides the lock path of this package.
//
// internal/migration imports this package, so the gate reads the two state
// files here on its own. Its rules are those of migration.ReadState; a test
// of internal/migration runs both over one table of states and requires the
// same verdicts.

const (
	migrationRecordRel     = VaultDir + "/migration.json"
	migrationCompletionRel = VaultDir + "/migration-complete.json"

	migrationRecordSchema     = "forgia.migration/v1"
	migrationCompletionSchema = "forgia.migration-completion/v1"

	// MigrationBackupName is the project-root name of the original vault after
	// a migration.
	MigrationBackupName = "forgia"
	// MigrationStagingPrefix starts the name of a staging wrapper.
	MigrationStagingPrefix = ".forgia-migration-"

	maxMigrationRecordBytes     = 64 << 20
	maxMigrationCompletionBytes = 1 << 20

	exchangeProbePrefix = ".forgia-exchange-probe-"

	migrationPendingMessage = "migration_pending: the vault holds a migration record (" + migrationRecordRel +
		") and no completion file bound to it, so the migration is not completed and nothing is written; " +
		"run forgia migration apply in the project that holds the original vault"

	lockRepair = "remove it from version control (git rm --cached) and delete it; the next writer creates it again with mode 0600"
)

var (
	migrationStagingRE = regexp.MustCompile(`^` + regexp.QuoteMeta(MigrationStagingPrefix) + `[0-9a-f]{8,64}$`)
	migrationDigestRE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// MigrationGate is what the lock path knows about a migration of the vault.
type MigrationGate struct {
	// Record: an entry exists at .forgia/migration.json.
	Record bool
	// Completed: the record is valid and a valid completion file equals it on
	// all four binding values (the SHA-256 of the exact record bytes, the plan
	// digest, the source head and the backup name).
	Completed bool
}

// Pending reports a vault that holds the record and is not completed. Every
// writer other than `forgia migration apply` is refused in it.
func (g MigrationGate) Pending() bool { return g.Record && !g.Completed }

// The members of the record and of the completion file, with the types that
// internal/migration gives them. A member of another type makes the document
// invalid there, so it does here.
type (
	gateFileRef struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	}
	gateRecovered struct {
		Kind              string        `json:"kind"`
		ID                string        `json:"id,omitempty"`
		Layout            string        `json:"layout,omitempty"`
		Files             []gateFileRef `json:"files"`
		Notes             []string      `json:"notes,omitempty"`
		ThreatModelBackup string        `json:"threat_model_backup,omitempty"`
	}
	gateManual struct {
		Path       string `json:"path,omitempty"`
		ID         string `json:"id,omitempty"`
		Kind       string `json:"kind"`
		Form       string `json:"form"`
		Reason     string `json:"reason"`
		BackupPath string `json:"backup_path"`
		Detail     string `json:"detail,omitempty"`
	}
)

// MigrationGate reads the migration state that the lock path needs. It
// inspects the record and the completion file with Lstat and reads them
// through the store and its policy; a file that cannot be read as a regular
// file, or that the policy denies, counts as present and not valid. It writes
// nothing and takes no lock.
func (s *Store) MigrationGate(ctx context.Context) (MigrationGate, error) {
	var g MigrationGate
	// A vault entry that is a symbolic link is an error, as for every writer;
	// the two state files themselves are only inspected, never followed.
	if err := s.noSymlinks(VaultDir); err != nil {
		return g, err
	}
	found, err := s.lstatExists(migrationRecordRel)
	if err != nil || !found {
		return g, err
	}
	g.Record = true
	record, err := s.gateDocument(ctx, migrationRecordRel, maxMigrationRecordBytes)
	if err != nil {
		return g, err
	}
	planDigest, sourceHead, ok := gateRecord(record)
	if !ok {
		return g, nil
	}
	found, err = s.lstatExists(migrationCompletionRel)
	if err != nil || !found {
		return g, err
	}
	completion, err := s.gateDocument(ctx, migrationCompletionRel, maxMigrationCompletionBytes)
	if err != nil {
		return g, err
	}
	g.Completed = completion != nil && gateCompletion(completion, Revision(record), planDigest, sourceHead)
	return g, nil
}

func (s *Store) lstatExists(rel string) (bool, error) {
	_, err := s.root.Lstat(rel)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	}
	return false, newError(CodeIO, err, "%s cannot be inspected", rel)
}

// gateDocument reads a state file through the store. Nil bytes stand for an
// entry that is present and cannot be a valid document.
func (s *Store) gateDocument(ctx context.Context, rel string, max int64) ([]byte, error) {
	doc, err := s.ReadFile(ctx, rel, max)
	if err == nil {
		return doc.Data, nil
	}
	if CodeOf(err) == CodeIO {
		return nil, err
	}
	return nil, nil
}

func gateObject(data []byte) (map[string]json.RawMessage, bool) {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(data, &members) != nil {
		return nil, false
	}
	return members, true
}

func gateMember(raw json.RawMessage, first byte, v any) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == first && json.Unmarshal(raw, v) == nil
}

// gateRecord applies the rules of a valid record: a JSON object with schema
// forgia.migration/v1, a non-empty tool, two digests, a staging name, and the
// three lists as JSON arrays of their member types.
func gateRecord(data []byte) (planDigest, sourceHead string, ok bool) {
	if data == nil {
		return "", "", false
	}
	members, isObject := gateObject(data)
	if !isObject {
		return "", "", false
	}
	var schema, tool, staging string
	for name, into := range map[string]*string{
		"schema": &schema, "tool": &tool, "plan_digest": &planDigest, "source_head": &sourceHead, "staging": &staging,
	} {
		if !gateMember(members[name], '"', into) {
			return "", "", false
		}
	}
	var (
		recovered []gateRecovered
		manual    []gateManual
		inventory []gateFileRef
	)
	if !gateMember(members["recovered"], '[', &recovered) || !gateMember(members["manual"], '[', &manual) ||
		!gateMember(members["inventory"], '[', &inventory) {
		return "", "", false
	}
	if schema != migrationRecordSchema || tool == "" || !migrationDigestRE.MatchString(planDigest) ||
		!migrationDigestRE.MatchString(sourceHead) || !migrationStagingRE.MatchString(staging) {
		return "", "", false
	}
	return planDigest, sourceHead, true
}

func gateCompletion(data []byte, recordSHA256, planDigest, sourceHead string) bool {
	members, ok := gateObject(data)
	if !ok {
		return false
	}
	var schema, record, plan, head, backup string
	for name, into := range map[string]*string{
		"schema": &schema, "record_sha256": &record, "plan_digest": &plan, "source_head": &head, "backup": &backup,
	} {
		if !gateMember(members[name], '"', into) {
			return false
		}
	}
	return schema == migrationCompletionSchema && record == recordSHA256 && plan == planDigest &&
		head == sourceHead && backup == MigrationBackupName
}

// refusePending refuses a writer in a vault whose migration is not completed.
func (s *Store) refusePending(ctx context.Context) error {
	gate, err := s.MigrationGate(ctx)
	if err != nil {
		return err
	}
	if gate.Pending() {
		return newError(CodeConflict, nil, "%s", migrationPendingMessage)
	}
	return nil
}

// RefusePendingMigration returns the migration_pending conflict when the
// vault holds a migration record and no completion file bound to it, and nil
// otherwise. It only reads.
func (s *Store) RefusePendingMigration(ctx context.Context) error { return s.refusePending(ctx) }

// backupClosed refuses a path at or below the backup name in a vault that
// holds the migration record, in every state: Forgia cannot tell the backup
// from another directory of that name without reading it, so it fails closed.
// The first component is compared without regard to case, because the same
// directory answers to every spelling on a case-insensitive file system. No
// policy file is involved.
func (s *Store) backupClosed(rel string) error {
	first, _, _ := strings.Cut(rel, "/")
	if !strings.EqualFold(first, MigrationBackupName) {
		return nil
	}
	held, err := s.lstatExists(migrationRecordRel)
	if err != nil {
		return err
	}
	if held {
		return newError(CodePolicyDenied, nil, "%s/ is the backup of the migrated vault; Forgia neither reads nor writes below it", MigrationBackupName)
	}
	return nil
}

// allowRead and allowWrite are the policy checks of every path operation of
// the store: the closed backup first, then the deny policy.
func (s *Store) allowRead(g *guardrails.Guardrails, rel string) error {
	if err := s.backupClosed(rel); err != nil {
		return err
	}
	return denyRead(g, rel)
}

func (s *Store) allowWrite(g *guardrails.Guardrails, rel string) error {
	if err := s.backupClosed(rel); err != nil {
		return err
	}
	return denyWrite(g, rel)
}

// VaultLock is a held vault lock of a writer that is not a WithLock
// transaction: `forgia init` in an existing vault, the legacy document
// writers, arch_init and `forgia migration apply`.
type VaultLock struct {
	s *Store
	f *os.File
}

// LockVault acquires the vault lock like WithLock, for a writer that does not
// go through a transaction. The pending state is checked before the lock file
// is opened or created and again after the lock is acquired, and the held
// file must be the lock file of the current .forgia (the acquisition is
// repeated otherwise). Unlike WithLock it does not require a loadable policy:
// the writers that use it never did. The vault directory must exist.
func (s *Store) LockVault(ctx context.Context) (*VaultLock, error) {
	return s.lockVault(ctx, false)
}

// LockVaultForMigration is LockVault for `forgia migration apply`, the one
// writer that works in a vault whose migration is not completed. Only the
// pending-state refusal is left out; the lock file validation and the lock
// identity check are the same.
func (s *Store) LockVaultForMigration(ctx context.Context) (*VaultLock, error) {
	return s.lockVault(ctx, true)
}

func (s *Store) lockVault(ctx context.Context, migration bool) (*VaultLock, error) {
	if err := s.verifyRoot(); err != nil {
		return nil, err
	}
	fi, err := s.root.Lstat(VaultDir)
	switch {
	case err != nil && errors.Is(err, fs.ErrNotExist):
		return nil, newError(CodeNotInitialized, nil, "vault is not initialized")
	case err != nil:
		return nil, newError(CodeIO, err, "inspect vault entry")
	case fi.Mode()&fs.ModeSymlink != 0:
		return nil, newError(CodeConflict, nil, "vault entry is a symlink")
	case !fi.IsDir():
		return nil, newError(CodeConflict, nil, "vault entry is not a directory")
	}
	f, err := s.acquire(ctx, lockRel, "vault is locked by another writer", "vault", migration)
	if err != nil {
		return nil, err
	}
	return &VaultLock{s: s, f: f}, nil
}

// Release releases the lock. It is safe to call more than once.
func (l *VaultLock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	uerr := unlockFile(f)
	cerr := f.Close()
	if err := errors.Join(uerr, cerr); err != nil {
		return newError(CodeIO, err, "release vault lock")
	}
	l.s.observed("lock.released")
	return nil
}

// Tx returns the mutation scope of the held lock.
func (l *VaultLock) Tx() *Tx { return &Tx{Store: l.s} }

// Current reports whether the held file is still the lock file of the
// .forgia of the store.
func (l *VaultLock) Current() (bool, error) {
	if l == nil || l.f == nil {
		return false, nil
	}
	return l.s.lockIsCurrent(l.f, lockRel)
}

// lockIsCurrent reports whether the held lock file f is the entry at rel
// now. A vault that vanished has no lock file to compare with: the holder's
// own checks report it.
func (s *Store) lockIsCurrent(f *os.File, rel string) (bool, error) {
	held, err := f.Stat()
	if err != nil {
		return false, newError(CodeIO, err, "inspect held lock")
	}
	current, err := s.root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			if _, verr := s.root.Lstat(VaultDir); verr != nil && errors.Is(verr, fs.ErrNotExist) {
				return true, nil
			}
			return false, nil
		}
		return false, newError(CodeIO, err, "inspect lock")
	}
	return os.SameFile(held, current), nil
}

// RootNames returns the names of the entries of the project root that start
// with prefix, sorted. Only names are read; no entry is opened.
func (s *Store) RootNames(prefix string) ([]string, error) {
	f, err := s.root.Open(".")
	if err != nil {
		return nil, newError(CodeIO, err, "open project root")
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, newError(CodeIO, err, "read project root")
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// LstatRoot inspects one entry directly below the project root through the
// root handle, without following it. A missing entry gives nil.
func (s *Store) LstatRoot(name string) (fs.FileInfo, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return nil, newError(CodeInvalidInput, nil, "invalid entry name")
	}
	fi, err := s.root.Lstat(name)
	switch {
	case err == nil:
		return fi, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	}
	return nil, newError(CodeIO, err, "%s cannot be inspected", name)
}

// ProbeExchange shows that the platform and the file system of the project
// root can exchange two directories atomically. It creates two scratch
// directories at the project root, exchanges them, checks that each name
// holds what the other held, and removes both. On a failure the scratch
// entries are removed as well and the project is unchanged.
//
// Fault point exchange.probe: an error of the hook stands for the failure of
// the exchange system call.
func (s *Store) ProbeExchange() (err error) {
	if err := s.verifyRoot(); err != nil {
		return err
	}
	base, rerr := randomName(exchangeProbePrefix)
	if rerr != nil {
		return newError(CodeIO, rerr, "generate probe name")
	}
	a, b := base+".a", base+".b"
	unsupported := func(cause error) error {
		return newError(CodeIO, cause, "migration_exchange_unavailable: this platform or file system cannot exchange two directories atomically; nothing was staged and the project is unchanged")
	}
	if merr := s.root.Mkdir(a, 0o700); merr != nil {
		return newError(CodeIO, merr, "create probe entry")
	}
	defer func() {
		if rmErr := s.root.Remove(a); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) && err == nil {
			err = newError(CodeIO, rmErr, "remove probe entry")
		}
	}()
	if merr := s.root.Mkdir(b, 0o700); merr != nil {
		return newError(CodeIO, merr, "create probe entry")
	}
	defer func() {
		if rmErr := s.root.Remove(b); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) && err == nil {
			err = newError(CodeIO, rmErr, "remove probe entry")
		}
	}()
	beforeA, errA := s.root.Lstat(a)
	beforeB, errB := s.root.Lstat(b)
	if errA != nil || errB != nil {
		return newError(CodeIO, errors.Join(errA, errB), "inspect probe entries")
	}
	if ferr := s.fault("exchange.probe"); ferr != nil {
		return unsupported(ferr)
	}
	if xerr := renameExchange(s.dir.Fd(), a, s.dir.Fd(), b); xerr != nil {
		return unsupported(xerr)
	}
	afterA, errA := s.root.Lstat(a)
	afterB, errB := s.root.Lstat(b)
	if errA != nil || errB != nil || !os.SameFile(beforeA, afterB) || !os.SameFile(beforeB, afterA) {
		return unsupported(errors.Join(errA, errB))
	}
	return nil
}

// Staging is the staging wrapper of a migration: a directory directly below
// the project root, named MigrationStagingPrefix+<hex>, that holds one vault
// directory. Before the exchange that is the staged vault; after it, the
// parked original. Every operation works through the two directory handles
// that were opened once (the project root of the parent store and the
// wrapper), never through a path that is resolved again.
type Staging struct {
	parent *Store
	name   string
	sub    *Store

	// dirs and files hold, for every staged entry that has a counterpart in
	// the project's vault (the vault directory, every directory above a
	// copied file, every copied file), the mode bits, owner and group of
	// that counterpart (see copyParents, CopyFrom and Seal).
	dirs  map[string]origin
	files map[string]origin
}

// origin is what a staged entry must keep of its counterpart in the original
// vault: the POSIX mode bits and the owner and group.
type origin struct {
	bits     fs.FileMode
	uid, gid uint32
	owned    bool // the platform reports an owner and a group
}

// posixMask selects the permission bits and the set-user-ID, set-group-ID
// and sticky bits of a mode.
const posixMask = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

// octal prints mode bits as the usual four octal digits.
func octal(m fs.FileMode) string {
	n := uint32(m.Perm())
	if m&fs.ModeSetuid != 0 {
		n |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		n |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		n |= 0o1000
	}
	return fmt.Sprintf("%04o", n)
}

// originOf reads the mode bits, owner and group of fi.
func (s *Store) originOf(fi fs.FileInfo) origin {
	read := s.owners
	if read == nil {
		read = ownerOf
	}
	uid, gid, ok := read(fi)
	return origin{bits: fi.Mode() & posixMask, uid: uid, gid: gid, owned: ok}
}

// StagedOriginError reports the staged entries that do not have the mode
// bits, the owner or the group of their counterpart in the original vault.
// Forgia never changes the owner or the group of a file, so the staged vault
// is not exchanged.
type StagedOriginError struct{ Findings []string }

func (e *StagedOriginError) Error() string {
	return "the staged vault does not keep the permission bits, owner or group of the original: " + strings.Join(e.Findings, "; ")
}

// ValidMigrationStagingName reports a staging wrapper name.
func ValidMigrationStagingName(name string) bool { return migrationStagingRE.MatchString(name) }

// CreateStaging creates the staging wrapper name (mode 0700, exclusive) with
// an empty vault directory in it. The vault directory is 0700 while the
// vault is staged; Seal gives it the mode bits of the .forgia of the
// project.
func (s *Store) CreateStaging(name string) (*Staging, error) {
	if !ValidMigrationStagingName(name) {
		return nil, newError(CodeInvalidInput, nil, "invalid staging name")
	}
	if err := s.verifyRoot(); err != nil {
		return nil, err
	}
	original, err := s.root.Lstat(VaultDir)
	if err != nil || !original.IsDir() {
		return nil, newError(CodeNotInitialized, err, "vault is not initialized")
	}
	if err := s.root.Mkdir(name, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, newError(CodeConflict, err, "staging directory %s already exists", name)
		}
		return nil, newError(CodeIO, err, "create staging directory")
	}
	g, err := s.OpenStaging(name)
	if err != nil {
		return nil, err
	}
	merr := g.sub.root.Mkdir(VaultDir, 0o700)
	if merr == nil {
		merr = g.sub.root.Chmod(VaultDir, 0o700)
	}
	g.dirs[VaultDir] = s.originOf(original)
	if merr != nil {
		_ = g.Close()
		// Nothing was staged: the empty wrapper is removed, never more.
		_ = s.root.Remove(name + "/" + VaultDir)
		_ = s.root.Remove(name)
		return nil, newError(CodeIO, merr, "create staged vault directory")
	}
	return g, nil
}

// CreateStagingWrapper creates the staging wrapper name (mode 0700,
// exclusive) and nothing in it: the place to which the backup is moved back
// when a migration that was interrupted after the rename is undone.
func (s *Store) CreateStagingWrapper(name string) error {
	if !ValidMigrationStagingName(name) {
		return newError(CodeInvalidInput, nil, "invalid staging name")
	}
	if err := s.verifyRoot(); err != nil {
		return err
	}
	if err := s.root.Mkdir(name, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return newError(CodeConflict, err, "staging directory %s already exists", name)
		}
		return newError(CodeIO, err, "create staging directory")
	}
	return nil
}

// OpenStaging binds an existing staging wrapper. The entry must be a
// directory (a symbolic link is refused); it is opened through the root
// handle of s and must be the directory that was inspected.
func (s *Store) OpenStaging(name string) (*Staging, error) {
	if !ValidMigrationStagingName(name) {
		return nil, newError(CodeInvalidInput, nil, "invalid staging name")
	}
	if err := s.verifyRoot(); err != nil {
		return nil, err
	}
	seen, err := s.root.Lstat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, newError(CodeInvalidInput, err, "staging directory %s not found", name)
		}
		return nil, newError(CodeIO, err, "inspect staging directory")
	}
	if !seen.IsDir() {
		return nil, newError(CodeConflict, nil, "%s is not a directory", name)
	}
	root, err := s.root.OpenRoot(name)
	if err != nil {
		return nil, newError(CodeIO, err, "open staging directory")
	}
	dir, err := s.root.Open(name)
	if err != nil {
		_ = root.Close()
		return nil, newError(CodeIO, err, "open staging directory handle")
	}
	ri, rerr := root.Stat(".")
	di, derr := dir.Stat()
	if rerr != nil || derr != nil || !os.SameFile(seen, ri) || !os.SameFile(seen, di) {
		_ = root.Close()
		_ = dir.Close()
		return nil, newError(CodeConflict, errors.Join(rerr, derr), "staging directory changed while opening")
	}
	sub := &Store{rootPath: filepath.Join(s.rootPath, name), rootInfo: ri, root: root, dir: dir, hook: s.hook, observe: s.observe, owners: s.owners}
	return &Staging{parent: s, name: name, sub: sub, dirs: map[string]origin{}, files: map[string]origin{}}, nil
}

// Name returns the name of the wrapper at the project root.
func (g *Staging) Name() string { return g.name }

// Store returns the store bound to the wrapper: its .forgia is the vault
// that the wrapper holds. It is closed by Close of the staging.
func (g *Staging) Store() *Store { return g.sub }

// Close releases the handles of the wrapper.
func (g *Staging) Close() error { return errors.Join(g.sub.root.Close(), g.sub.dir.Close()) }

// stagedRel validates a path of the staged vault.
func stagedRel(rel string) (string, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(rel, VaultDir+"/") {
		return "", newError(CodeInvalidInput, nil, "a staged path lies below %s/", VaultDir)
	}
	return rel, nil
}

// mkdirParents creates the missing parent directories of rel in the staged
// vault (mode 0755, as `forgia init` creates them).
func (g *Staging) mkdirParents(rel string) error {
	dir := path.Dir(rel)
	parts := strings.Split(dir, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		fi, err := g.sub.root.Lstat(prefix)
		switch {
		case err == nil:
			if !fi.IsDir() {
				return newError(CodeConflict, nil, "staged path component is not a directory")
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := g.sub.root.Mkdir(prefix, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
				return newError(CodeIO, err, "create staged directory")
			}
		default:
			return newError(CodeIO, err, "inspect staged directory")
		}
	}
	return nil
}

// copyParents prepares the parent directories of rel in the staged vault for
// a file that is copied from the project's vault. Every directory from the
// vault directory down to the file follows the directory of the same path in
// the original: its mode bits (permission, set-group-ID, sticky), owner and
// group are noted here and applied and verified by Seal. A directory that is
// missing is created 0700; one that the scaffold created keeps its
// provisional mode until Seal. Nothing is narrowed or widened by the mode
// that the scaffold happened to use: the staged directory ends with exactly
// the bits of the original directory, so a file below a private directory
// of the original is not reachable through a wider ancestor in the new
// vault, and a directory that a group may write stays writable for it.
func (g *Staging) copyParents(rel string) error {
	parts := strings.Split(path.Dir(rel), "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		src, err := g.parent.root.Lstat(prefix)
		if err != nil {
			return newError(CodeIO, err, "inspect source directory")
		}
		if !src.IsDir() {
			return newError(CodeConflict, nil, "source path component is not a directory")
		}
		fi, err := g.sub.root.Lstat(prefix)
		switch {
		case err == nil:
			if !fi.IsDir() {
				return newError(CodeConflict, nil, "staged path component is not a directory")
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := g.sub.root.Mkdir(prefix, 0o700); err != nil {
				return newError(CodeIO, err, "create staged directory")
			}
		default:
			return newError(CodeIO, err, "inspect staged directory")
		}
		g.dirs[prefix] = g.parent.originOf(src)
	}
	return nil
}

// Seal is the last step before the staged vault is exchanged. Until it runs
// the staged vault directory is 0700 inside the 0700 wrapper.
//
// It gives the vault directory and every directory above a copied file the
// mode bits of its counterpart in the original, deepest first, and then
// verifies every such directory and every copied file: the mode bits are
// those of the original, and the owner and the group are those of the
// original. Forgia never changes an owner or a group. An entry that the
// file system, the effective user or the effective group does not let keep
// them is reported in a StagedOriginError, and the caller does not exchange.
//
// Access control lists and extended attributes are not read and not copied.
// A directory that holds only new scaffold files has no counterpart and
// keeps the mode that `forgia init` gives it.
func (g *Staging) Seal() error {
	if err := g.verify(); err != nil {
		return err
	}
	dirs := make([]string, 0, len(g.dirs))
	for dir := range g.dirs {
		dirs = append(dirs, dir)
	}
	sort.Slice(dirs, func(i, j int) bool {
		if a, b := strings.Count(dirs[i], "/"), strings.Count(dirs[j], "/"); a != b {
			return a > b
		}
		return dirs[i] < dirs[j]
	})
	for _, dir := range dirs {
		fi, err := g.sub.root.Lstat(dir)
		if err != nil || !fi.IsDir() {
			return newError(CodeConflict, err, "a staged directory changed before it was sealed")
		}
		if want := g.dirs[dir].bits; fi.Mode()&posixMask != want {
			if err := g.sub.root.Chmod(dir, want); err != nil {
				return newError(CodeIO, err, "set the mode bits of a staged directory")
			}
		}
	}
	var findings []string
	check := func(rel string, want origin, dir bool) error {
		fi, err := g.sub.root.Lstat(rel)
		if err != nil || fi.IsDir() != dir || !dir && !fi.Mode().IsRegular() {
			return newError(CodeConflict, err, "a staged entry changed before it was sealed")
		}
		got := g.sub.originOf(fi)
		if got.bits != want.bits {
			findings = append(findings, fmt.Sprintf("%s has mode bits %s in the staged vault and %s in the original", rel, octal(got.bits), octal(want.bits)))
		}
		switch {
		case !got.owned || !want.owned:
			findings = append(findings, rel+": the owner and the group cannot be read on this platform")
		case got.uid != want.uid || got.gid != want.gid:
			findings = append(findings, fmt.Sprintf("%s has owner %d and group %d in the staged vault, and owner %d and group %d in the original",
				rel, got.uid, got.gid, want.uid, want.gid))
		}
		return nil
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		if err := check(dir, g.dirs[dir], true); err != nil {
			return err
		}
	}
	files := make([]string, 0, len(g.files))
	for rel := range g.files {
		files = append(files, rel)
	}
	sort.Strings(files)
	for _, rel := range files {
		if err := check(rel, g.files[rel], false); err != nil {
			return err
		}
	}
	if len(findings) > 0 {
		return &StagedOriginError{Findings: findings}
	}
	return nil
}

// Write creates the regular file rel of the staged vault with data (mode
// 0644 as `forgia init` writes a scaffold file, exclusive: an existing entry
// is a conflict). The deny policy is not consulted: the staged vault is not
// the project's vault yet, and the plan has judged every path that it will
// hold against the write and read patterns of the policy.
func (g *Staging) Write(rel string, data []byte) error {
	rel, err := stagedRel(rel)
	if err != nil {
		return err
	}
	if err := g.mkdirParents(rel); err != nil {
		return err
	}
	f, err := g.sub.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return newError(CodeConflict, err, "staged file %s already exists", rel)
		}
		return newError(CodeIO, err, "create staged file")
	}
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return newError(CodeIO, err, "write staged file")
	}
	return nil
}

// CopyFrom copies the regular file rel of the project's vault to the same
// path of the staged vault, byte for byte, and returns its size and SHA-256.
// The source is read through the read policy of the project (a denied path
// is policy_denied and is never opened); the copy keeps the permission bits
// of the source, and its parent directories follow the source directories
// (copyParents). The owner and the group of the source are noted for Seal.
// An existing entry at the target is a conflict.
func (g *Staging) CopyFrom(ctx context.Context, rel string, max int64) (StreamResult, error) {
	rel, err := stagedRel(rel)
	if err != nil {
		return StreamResult{}, err
	}
	src, fi, _, err := g.parent.openReadChecked(rel, max)
	if err != nil {
		return StreamResult{}, err
	}
	defer src.Close()
	if err := g.copyParents(rel); err != nil {
		return StreamResult{}, err
	}
	perm := fi.Mode().Perm()
	dst, err := g.sub.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return StreamResult{}, newError(CodeConflict, err, "staged file %s already exists", rel)
		}
		return StreamResult{}, newError(CodeIO, err, "create staged file")
	}
	h := sha256.New()
	n, cerr := io.CopyBuffer(io.MultiWriter(dst, h), ctxReader{ctx, src}, make([]byte, streamBufSize))
	merr := dst.Chmod(perm)
	serr := dst.Sync()
	clerr := dst.Close()
	if err := errors.Join(cerr, merr, serr, clerr); err != nil {
		return StreamResult{}, newError(CodeIO, err, "copy into the staged vault")
	}
	want := g.parent.originOf(fi)
	want.bits = perm
	g.files[rel] = want
	return StreamResult{Path: rel, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// isDir reports whether name is a directory directly below the root of s.
func (g *Staging) isDir(s *Store, name string) (bool, error) {
	fi, err := s.root.Lstat(name)
	switch {
	case err == nil:
		return fi.IsDir(), nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, newError(CodeIO, err, "%s cannot be inspected", name)
}

func (g *Staging) verify() error {
	if err := g.parent.verifyRoot(); err != nil {
		return err
	}
	return g.sub.verifyRoot()
}

// Exchange atomically exchanges the vault directory of the wrapper with the
// .forgia of the project: the staged vault becomes .forgia and the original
// is parked in the wrapper, or the other way round. Both must be directories.
// There is no moment at which the project has no .forgia.
func (g *Staging) Exchange() error {
	if err := g.verify(); err != nil {
		return err
	}
	for _, s := range []*Store{g.parent, g.sub} {
		ok, err := g.isDir(s, VaultDir)
		if err != nil {
			return err
		}
		if !ok {
			return newError(CodeConflict, nil, "the exchange needs a vault directory in the project and in %s", g.name)
		}
	}
	if err := renameExchange(g.sub.dir.Fd(), VaultDir, g.parent.dir.Fd(), VaultDir); err != nil {
		return newError(CodeIO, err, "atomic exchange of the vault failed; nothing was exchanged")
	}
	return nil
}

// ToBackup renames the vault directory of the wrapper to the backup name at
// the project root, without replacing: an existing entry of any kind is a
// conflict and nothing changes.
func (g *Staging) ToBackup() error {
	if err := g.verify(); err != nil {
		return err
	}
	if err := renameNoReplaceAt(g.sub.dir.Fd(), VaultDir, g.parent.dir.Fd(), MigrationBackupName); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return newError(CodeConflict, err, "%s already exists", MigrationBackupName)
		}
		return newError(CodeIO, err, "rename the original vault to %s", MigrationBackupName)
	}
	return nil
}

// FromBackup moves the backup directory of the project root back into the
// wrapper as its vault directory, without replacing.
func (g *Staging) FromBackup() error {
	if err := g.verify(); err != nil {
		return err
	}
	ok, err := g.isDir(g.parent, MigrationBackupName)
	if err != nil {
		return err
	}
	if !ok {
		return newError(CodeConflict, nil, "%s is not a directory", MigrationBackupName)
	}
	if err := renameNoReplaceAt(g.parent.dir.Fd(), MigrationBackupName, g.sub.dir.Fd(), VaultDir); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return newError(CodeConflict, err, "%s already holds a vault directory", g.name)
		}
		return newError(CodeIO, err, "move %s back under %s", MigrationBackupName, g.name)
	}
	return nil
}

// Remove removes the wrapper when it is empty, with a non-recursive remove.
// It reports whether the wrapper is gone; a wrapper that is not empty is left
// as it is. The entry at the name must still be the directory that this
// staging opened: when another directory took the name, also an empty one,
// it is not this run's wrapper and it is left as it is (false).
func (g *Staging) Remove() (bool, error) {
	if err := g.parent.verifyRoot(); err != nil {
		return false, err
	}
	fi, err := g.parent.root.Lstat(g.name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, newError(CodeIO, err, "inspect staging directory")
	}
	if !fi.IsDir() || !os.SameFile(fi, g.sub.rootInfo) {
		return false, nil
	}
	if err := g.parent.root.Remove(g.name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		if isNotEmpty(err) {
			return false, nil
		}
		return false, newError(CodeIO, err, "remove staging directory")
	}
	return true, nil
}

// BackupView reads the vault that a migration renamed to forgia/ under the
// project paths it had as .forgia/…, with its own deny policy
// (forgia/guardrails/deny.toml) applied to those paths. That is how the
// source head of the original was computed, so the head of the backup can be
// compared with it. The view is read-only and is used only by `forgia
// migration apply`; every other access below forgia/ is refused by the store.
type BackupView struct{ s *Store }

// MigrationBackupView returns the view on the backup of the project.
func (s *Store) MigrationBackupView() *BackupView { return &BackupView{s: s} }

func (v *BackupView) physical(rel string) (string, string, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return "", "", err
	}
	switch {
	case rel == VaultDir:
		return rel, MigrationBackupName, nil
	case strings.HasPrefix(rel, VaultDir+"/"):
		return rel, MigrationBackupName + strings.TrimPrefix(rel, VaultDir), nil
	}
	return "", "", newError(CodeInvalidInput, nil, "the backup view reads paths below %s/", VaultDir)
}

// Policy loads the deny policy of the backup.
func (v *BackupView) Policy() (*guardrails.Guardrails, error) {
	if err := v.s.verifyRoot(); err != nil {
		return nil, err
	}
	_, at, _ := v.physical(policyRel)
	data, err := v.s.readRaw(at, maxPolicyBytes)
	if err != nil {
		return nil, newError(CodeInvalidPolicy, err, "deny policy of the backup cannot be read")
	}
	g, err := guardrails.Parse(data)
	if err != nil {
		return nil, newError(CodeInvalidPolicy, err, "deny policy of the backup is malformed")
	}
	return g, nil
}

// ReadDir lists a directory of the backup like Store.ReadDir.
func (v *BackupView) ReadDir(_ context.Context, rel string) ([]DirEntry, error) {
	rel, at, err := v.physical(rel)
	if err != nil {
		return nil, err
	}
	g, err := v.Policy()
	if err != nil {
		return nil, err
	}
	if err := denyRead(g, rel); err != nil {
		return nil, err
	}
	return v.s.readDirRaw(at)
}

// HashFile hashes a regular file of the backup like Store.HashFile.
func (v *BackupView) HashFile(ctx context.Context, rel string, max int64) (StreamResult, error) {
	rel, at, err := v.physical(rel)
	if err != nil {
		return StreamResult{}, err
	}
	g, err := v.Policy()
	if err != nil {
		return StreamResult{}, err
	}
	if err := denyRead(g, rel); err != nil {
		return StreamResult{}, err
	}
	f, _, err := v.s.openRegular(at, max)
	if err != nil {
		return StreamResult{}, err
	}
	defer f.Close()
	res, err := hashStream(ctx, f, max)
	res.Path = rel
	return res, err
}
