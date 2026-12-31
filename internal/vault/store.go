package vault

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/guardrails"
)

const (
	// VaultDir is the project-relative name of the vault directory.
	VaultDir = ".forgia"

	policyRel = VaultDir + "/guardrails/deny.toml"
	lockRel   = VaultDir + "/.authoring.lock"

	// MaxPolicyBytes bounds the deny policy read at startup and per operation.
	maxPolicyBytes = 1 << 20
)

// lockWait bounds how long a lock acquisition polls; a var so tests can lower it.
var lockWait = 15 * time.Second

// Store is a project-root-bound document store. Every operation addresses a
// project-relative slash path, is resolved with root-relative primitives (no
// symlink component is ever followed), is checked against the vault's actual
// deny policy (reloaded on every call) and, when it mutates, runs under the
// single in-vault advisory lock.
//
// The lock and the checks protect cooperating writers; they are not a sandbox
// against another process sharing the OS identity.
type Store struct {
	rootPath string
	rootInfo fs.FileInfo // identity of the bound directory
	root     *os.Root
	dir      *os.File

	hook    FaultHook    // nil outside fault-injection tests
	observe LockObserver // nil outside tests of the lock path
	owners  OwnerReader  // nil outside tests of the staged ownership check
	derived bool         // derived stores share handles and never close them
}

// Document is the exact stored bytes of one file and their revision.
type Document struct {
	Path     string
	Data     []byte
	Revision string
}

// EntryKind classifies a directory entry without following symlinks.
type EntryKind string

// Directory entry kinds.
const (
	KindFile    EntryKind = "file"
	KindDir     EntryKind = "dir"
	KindSymlink EntryKind = "symlink"
	KindOther   EntryKind = "other"
)

// DirEntry is a directory listing entry.
type DirEntry struct {
	Name string
	Kind EntryKind
}

// VaultState reports whether the bound project has a vault.
type VaultState int

// Vault states.
const (
	VaultAbsent VaultState = iota
	VaultPresent
)

// Revision returns the lowercase SHA-256 of the exact bytes.
func Revision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// OpenStore binds a store to one existing project directory. The path is
// resolved once to a canonical absolute root; the filesystem root, missing
// targets and non-directories are rejected. No parent or Git discovery happens.
func OpenStore(projectRoot string) (*Store, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, newError(CodeInvalidInput, nil, "project root must not be empty")
	}
	abs, err := filepath.Abs(projectRoot)
	if err != nil {
		return nil, newError(CodeInvalidInput, err, "resolve project root")
	}
	canon, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, newError(CodeInvalidInput, err, "project root does not exist or cannot be resolved")
	}
	if filepath.Dir(canon) == canon {
		return nil, newError(CodeInvalidInput, nil, "project root must not be the filesystem root")
	}
	info, err := os.Stat(canon)
	if err != nil {
		return nil, newError(CodeInvalidInput, err, "stat project root")
	}
	if !info.IsDir() {
		return nil, newError(CodeInvalidInput, nil, "project root is not a directory")
	}
	root, err := os.OpenRoot(canon)
	if err != nil {
		return nil, newError(CodeIO, err, "open project root")
	}
	dir, err := os.Open(canon)
	if err != nil {
		_ = root.Close()
		return nil, newError(CodeIO, err, "open project root handle")
	}
	ri, rerr := root.Stat(".")
	di, derr := dir.Stat()
	if rerr != nil || derr != nil || !os.SameFile(ri, di) {
		_ = root.Close()
		_ = dir.Close()
		return nil, newError(CodeIO, errors.Join(rerr, derr), "project root changed while opening")
	}
	return &Store{rootPath: canon, rootInfo: ri, root: root, dir: dir}, nil
}

// Close releases the root handles.
func (s *Store) Close() error {
	if s.derived {
		return nil
	}
	return errors.Join(s.root.Close(), s.dir.Close())
}

// RootPath returns the canonical project root.
func (s *Store) RootPath() string { return s.rootPath }

// cleanRel validates a request path: project-relative, slash-separated,
// no traversal, no absolute form.
func cleanRel(rel string) (string, error) {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.Contains(rel, `\`) {
		return "", newError(CodeInvalidInput, nil, "invalid path")
	}
	if !fs.ValidPath(rel) || rel == "." {
		return "", newError(CodeInvalidInput, nil, "path must be project-relative without traversal")
	}
	return rel, nil
}

// noSymlinks rejects any symlink or non-directory intermediate component. A
// missing component ends the walk successfully (the remainder cannot exist).
func (s *Store) noSymlinks(rel string) error {
	parts := strings.Split(rel, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		fi, err := s.root.Lstat(prefix)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return newError(CodeIO, err, "inspect path component")
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return newError(CodeConflict, nil, "symlink path components are not permitted")
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return newError(CodeConflict, nil, "path component is not a directory")
		}
	}
	return nil
}

// verifyRoot rejects a replaced root pathname: the canonical path must still
// resolve to itself (no symlink substituted in it or in an ancestor) and to the
// same directory the handles were opened on.
func (s *Store) verifyRoot() error {
	got, err := filepath.EvalSymlinks(s.rootPath)
	if err != nil || got != s.rootPath {
		return newError(CodeConflict, err, "project root pathname no longer resolves to the bound directory")
	}
	fi, err := os.Lstat(s.rootPath)
	if err != nil || !fi.IsDir() || !os.SameFile(fi, s.rootInfo) {
		return newError(CodeConflict, err, "project root was replaced after binding")
	}
	return nil
}

// State inspects the exact vault entry with Lstat. A present vault must have a
// loadable deny policy; an absent one is not an error.
func (s *Store) State(_ context.Context) (VaultState, error) {
	if err := s.verifyRoot(); err != nil {
		return VaultAbsent, err
	}
	fi, err := s.root.Lstat(VaultDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return VaultAbsent, nil
		}
		return VaultAbsent, newError(CodeIO, err, "inspect vault entry")
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return VaultAbsent, newError(CodeConflict, nil, "vault entry is a symlink")
	}
	if !fi.IsDir() {
		return VaultAbsent, newError(CodeConflict, nil, "vault entry is not a directory")
	}
	if _, err := s.Policy(); err != nil {
		return VaultAbsent, err
	}
	return VaultPresent, nil
}

// Policy loads and parses the vault's actual deny policy. Missing, unreadable
// or malformed policy is an error; a present empty or comment-only policy is
// valid and keeps the guardrails parser semantics.
func (s *Store) Policy() (*guardrails.Guardrails, error) {
	if err := s.verifyRoot(); err != nil {
		return nil, err
	}
	data, err := s.readRaw(policyRel, maxPolicyBytes)
	if err != nil {
		var e *Error
		msg := "deny policy cannot be read"
		if errors.As(err, &e) {
			msg += ": " + e.Message
		}
		return nil, newError(CodeInvalidPolicy, err, "%s", msg)
	}
	g, err := guardrails.Parse(data)
	if err != nil {
		return nil, newError(CodeInvalidPolicy, err, "deny policy is malformed")
	}
	return g, nil
}

func denyRead(g *guardrails.Guardrails, rel string) error {
	if v := g.CheckReadPaths(context.Background(), []string{rel}); len(v) > 0 {
		return newError(CodePolicyDenied, nil, "read denied by guardrails policy")
	}
	return nil
}

func denyWrite(g *guardrails.Guardrails, rel string) error {
	if v := g.CheckWritePaths(context.Background(), []string{rel}); len(v) > 0 {
		return newError(CodePolicyDenied, nil, "write denied by guardrails policy")
	}
	return nil
}

// readRaw reads a regular file without consulting the policy (used for the
// policy itself and for staged scaffolds).
func (s *Store) readRaw(rel string, max int64) ([]byte, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return nil, err
	}
	if err := s.noSymlinks(rel); err != nil {
		return nil, err
	}
	// Reject non-regular types before any open that could block (FIFO, device).
	pre, err := s.root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, newError(CodeInvalidInput, err, "document not found")
		}
		return nil, newError(CodeIO, err, "inspect document")
	}
	if !pre.Mode().IsRegular() {
		return nil, newError(CodeConflict, nil, "path is not a regular file")
	}
	f, err := s.root.OpenFile(rel, os.O_RDONLY|noBlockFlag, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, newError(CodeInvalidInput, err, "document not found")
		}
		return nil, newError(CodeIO, err, "open document")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, newError(CodeIO, err, "stat document")
	}
	if !fi.Mode().IsRegular() || !os.SameFile(pre, fi) {
		return nil, newError(CodeConflict, nil, "path is not a regular file")
	}
	if fi.Size() > max {
		return nil, newError(CodeInvalidInput, nil, "document exceeds the %d byte limit", max)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, newError(CodeIO, err, "read document")
	}
	if int64(len(data)) > max {
		return nil, newError(CodeInvalidInput, nil, "document exceeds the %d byte limit", max)
	}
	return data, nil
}

// ReadFile reads one regular file after the read policy (reloaded now) has
// allowed its actual path. It returns the exact bytes and their revision.
func (s *Store) ReadFile(_ context.Context, rel string, max int64) (Document, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return Document{}, err
	}
	g, err := s.Policy()
	if err != nil {
		return Document{}, err
	}
	if err := s.allowRead(g, rel); err != nil {
		return Document{}, err
	}
	data, err := s.readRaw(rel, max)
	if err != nil {
		return Document{}, err
	}
	return Document{Path: rel, Data: data, Revision: Revision(data)}, nil
}

// ReadDir lists a directory after the read policy allowed its path. Entries
// are sorted and never followed; callers read each candidate individually
// (and therefore policy-check it) before parsing.
func (s *Store) ReadDir(_ context.Context, rel string) ([]DirEntry, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return nil, err
	}
	g, err := s.Policy()
	if err != nil {
		return nil, err
	}
	if err := s.allowRead(g, rel); err != nil {
		return nil, err
	}
	return s.readDirRaw(rel)
}

// readDirRaw lists a directory without consulting the policy (the caller did).
func (s *Store) readDirRaw(rel string) ([]DirEntry, error) {
	if err := s.noSymlinks(rel); err != nil {
		return nil, err
	}
	pre, err := s.root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, newError(CodeInvalidInput, err, "directory not found")
		}
		return nil, newError(CodeIO, err, "inspect directory")
	}
	if !pre.IsDir() {
		return nil, newError(CodeConflict, nil, "path is not a directory")
	}
	f, err := s.root.Open(rel)
	if err != nil {
		return nil, newError(CodeIO, err, "open directory")
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, newError(CodeIO, err, "read directory")
	}
	out := make([]DirEntry, 0, len(entries))
	for _, e := range entries {
		k := KindOther
		switch t := e.Type(); {
		case t&fs.ModeSymlink != 0:
			k = KindSymlink
		case t.IsDir():
			k = KindDir
		case t.IsRegular():
			k = KindFile
		}
		out = append(out, DirEntry{Name: e.Name(), Kind: k})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Exists reports whether a project path exists, without following symlinks and
// without consulting the policy (the caller must have checked read access).
func (s *Store) Exists(rel string) (bool, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return false, err
	}
	if err := s.backupClosed(rel); err != nil {
		return false, err
	}
	if err := s.noSymlinks(rel); err != nil {
		return false, err
	}
	if _, err := s.root.Lstat(rel); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, newError(CodeIO, err, "inspect path")
	}
	return true, nil
}

// CheckRead reports whether the current policy allows reading a project path.
func (s *Store) CheckRead(rel string) error {
	rel, err := cleanRel(rel)
	if err != nil {
		return err
	}
	g, err := s.Policy()
	if err != nil {
		return err
	}
	return s.allowRead(g, rel)
}

// Tx is a locked mutation scope. It reads, creates and replaces documents
// while the in-vault lock is held.
type Tx struct{ *Store }

// WithLock runs fn while holding the fixed .forgia/.authoring.lock advisory
// lock. The vault must exist with a valid policy. The lock file is created
// owner-only with exclusive creation, validated as a regular non-symlink file,
// and never unlinked so every holder sees the same inode.
func (s *Store) WithLock(ctx context.Context, fn func(tx *Tx) error) (err error) {
	state, err := s.State(ctx)
	if err != nil {
		return err
	}
	if state != VaultPresent {
		return newError(CodeNotInitialized, nil, "vault is not initialized")
	}
	f, err := s.acquireLock(ctx, lockRel, "vault is locked by another writer", "vault")
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = newError(CodeIO, cerr, "close lock")
		}
	}()
	defer func() {
		if uerr := unlockFile(f); uerr != nil && err == nil {
			err = newError(CodeIO, uerr, "release vault lock")
		}
	}()
	// The root may have been replaced while waiting for the lock.
	if err := s.verifyRoot(); err != nil {
		return err
	}
	if state, err := s.State(ctx); err != nil || state != VaultPresent {
		if err == nil {
			err = newError(CodeNotInitialized, nil, "vault disappeared while waiting for the lock")
		}
		return err
	}
	return fn(&Tx{Store: s})
}

// acquireLock opens the lock file rel and polls for an exclusive flock until
// lockWait elapses. On success the caller owns the open, locked file; on error
// the file is closed. busy is the conflict message, what names the lock in
// I/O error messages.
//
// A vault whose migration is not completed refuses the writer with the
// migration_pending conflict: the state is checked before the lock file is
// opened or created, so a refused writer leaves nothing behind, and again
// after the lock is acquired. The file that is held must be the lock file of
// the current .forgia; when the vault was exchanged while the writer waited,
// the acquisition is repeated on the lock file that is there now.
func (s *Store) acquireLock(ctx context.Context, rel, busy, what string) (*os.File, error) {
	return s.acquire(ctx, rel, busy, what, false)
}

// acquire is acquireLock. migration is true only for `forgia migration
// apply`, which is the writer of a vault that is not completed: the
// pending-state refusal is left out for it and nothing else.
func (s *Store) acquire(ctx context.Context, rel, busy, what string, migration bool) (*os.File, error) {
	waitCtx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	release := func(f *os.File) {
		_ = unlockFile(f)
		_ = f.Close()
	}
	for {
		if !migration {
			if err := s.refusePending(ctx); err != nil {
				return nil, err
			}
		}
		s.observed("lock.before_open")
		f, err := s.openLock(rel)
		if err != nil {
			return nil, err
		}
		if err := s.waitLock(waitCtx, f, busy, what); err != nil {
			return nil, err
		}
		current, err := s.lockIsCurrent(f, rel)
		if err == nil && current && !migration {
			err = s.refusePending(ctx)
		}
		if err != nil {
			release(f)
			return nil, err
		}
		if current {
			s.observed("lock.acquired")
			return f, nil
		}
		// The held file is the lock of a vault that was moved away.
		release(f)
		s.observed("lock.retry")
		if waitCtx.Err() != nil {
			return nil, newError(CodeConflict, waitCtx.Err(), "%s", busy)
		}
	}
}

// waitLock polls for the exclusive flock on f until ctx is done. On an error
// f is closed.
func (s *Store) waitLock(ctx context.Context, f *os.File, busy, what string) error {
	waiting := false
	for {
		ok, lerr := tryLockFile(f)
		if lerr != nil {
			_ = f.Close()
			return newError(CodeIO, lerr, "acquire %s lock", what)
		}
		if ok {
			return nil
		}
		if !waiting {
			waiting = true
			s.observed("lock.wait")
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return newError(CodeConflict, ctx.Err(), "%s", busy)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (s *Store) openLock(lockRel string) (*os.File, error) {
	if err := s.noSymlinks(lockRel); err != nil {
		return nil, err
	}
	for range 3 {
		before, lerr := s.root.Lstat(lockRel)
		switch {
		case lerr == nil:
			if !before.Mode().IsRegular() {
				return nil, newError(CodeConflict, nil, "lock path is not a regular file")
			}
			if before.Mode().Perm()&0o077 != 0 {
				return nil, newError(CodeConflict, nil, "existing lock file is not owner-only (mode %o); it was not modified; %s", before.Mode().Perm(), lockRepair)
			}
			f, err := s.root.OpenFile(lockRel, os.O_RDWR|noBlockFlag, 0)
			if err != nil {
				return nil, newError(CodeIO, err, "open lock")
			}
			after, serr := f.Stat()
			if serr != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
				_ = f.Close()
				return nil, newError(CodeConflict, serr, "lock file changed while opening")
			}
			return f, nil
		case errors.Is(lerr, fs.ErrNotExist):
			f, err := s.root.OpenFile(lockRel, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
			if err == nil {
				return f, nil
			}
			if !errors.Is(err, fs.ErrExist) {
				return nil, newError(CodeIO, err, "create lock")
			}
		default:
			return nil, newError(CodeIO, lerr, "inspect lock")
		}
	}
	return nil, newError(CodeIO, nil, "lock file unstable")
}

// checkMutation reloads the policy and requires both read and write access:
// every mutation is read back, so a path that cannot be read cannot be written.
func (tx *Tx) checkMutation(rel string) error {
	g, err := tx.Policy()
	if err != nil {
		return err
	}
	if err := tx.allowWrite(g, rel); err != nil {
		return err
	}
	return tx.allowRead(g, rel)
}

func (tx *Tx) ensureParents(rel string) error {
	dir := path.Dir(rel)
	if dir == "." {
		return nil
	}
	parts := strings.Split(dir, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		fi, err := tx.root.Lstat(prefix)
		switch {
		case err == nil:
			if fi.Mode()&fs.ModeSymlink != 0 {
				return newError(CodeConflict, nil, "symlink path components are not permitted")
			}
			if !fi.IsDir() {
				return newError(CodeConflict, nil, "path component is not a directory")
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := tx.root.Mkdir(prefix, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return newError(CodeIO, err, "create directory")
			}
		default:
			return newError(CodeIO, err, "inspect directory")
		}
	}
	return nil
}

func randomName(prefix string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

// writeTemp writes data to a fresh exclusive temp file next to rel.
func (tx *Tx) writeTemp(rel string, data []byte, perm fs.FileMode) (string, error) {
	name, err := randomName(".tmp-")
	if err != nil {
		return "", newError(CodeIO, err, "generate temp name")
	}
	tmp := path.Join(path.Dir(rel), name)
	f, err := tx.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return "", newError(CodeIO, err, "create temp file")
	}
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = tx.root.Remove(tmp)
		return "", newError(CodeIO, err, "write temp file")
	}
	return tmp, nil
}

func (tx *Tx) verifyReadback(rel string, data []byte) (Document, error) {
	got, err := tx.ReadFile(context.Background(), rel, int64(len(data))+1)
	if err != nil {
		return Document{}, newError(CodeIO, err, "readback after publication failed")
	}
	if got.Revision != Revision(data) {
		return Document{}, newError(CodeIO, nil, "readback revision differs from published bytes")
	}
	return got, nil
}

// Create publishes a new document without ever replacing an existing entry:
// the bytes are written to a temp file and hard-linked into place, which fails
// atomically when the target exists.
func (tx *Tx) Create(_ context.Context, rel string, data []byte) (Document, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return Document{}, err
	}
	if err := tx.checkMutation(rel); err != nil {
		return Document{}, err
	}
	if err := tx.noSymlinks(rel); err != nil {
		return Document{}, err
	}
	if err := tx.ensureParents(rel); err != nil {
		return Document{}, err
	}
	tmp, err := tx.writeTemp(rel, data, 0o644)
	if err != nil {
		return Document{}, err
	}
	// Recheck immediately before publication.
	if err := tx.checkMutation(rel); err != nil {
		_ = tx.root.Remove(tmp)
		return Document{}, err
	}
	linkErr := tx.root.Link(tmp, rel)
	if linkErr == nil {
		if ferr := tx.fault("create.after_link"); ferr != nil {
			return Document{}, ferr
		}
	}
	rmErr := tx.root.Remove(tmp)
	if linkErr != nil {
		if errors.Is(linkErr, fs.ErrExist) {
			return Document{}, newError(CodeConflict, linkErr, "document already exists")
		}
		return Document{}, newError(CodeIO, errors.Join(linkErr, rmErr), "publish document")
	}
	if rmErr != nil {
		return Document{}, newError(CodeIO, rmErr, "remove temp file after publication")
	}
	return tx.verifyReadback(rel, data)
}

// Replace atomically substitutes an existing regular file, but only when its
// current bytes still hash to expectedRevision. A stale revision changes nothing.
func (tx *Tx) Replace(_ context.Context, rel, expectedRevision string, data []byte) (Document, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return Document{}, err
	}
	if err := tx.checkMutation(rel); err != nil {
		return Document{}, err
	}
	cur, err := tx.readRaw(rel, int64(MaxStoredDocumentBytes))
	if err != nil {
		return Document{}, err
	}
	if cur := Revision(cur); cur != expectedRevision {
		return Document{}, newError(CodeConflict, nil, "revision mismatch: current revision is %s", cur)
	}
	perm := fs.FileMode(0o644)
	if fi, err := tx.root.Lstat(rel); err == nil {
		perm = fi.Mode().Perm()
	}
	tmp, err := tx.writeTemp(rel, data, perm)
	if err != nil {
		return Document{}, err
	}
	if err := tx.checkMutation(rel); err != nil {
		_ = tx.root.Remove(tmp)
		return Document{}, err
	}
	if err := tx.root.Rename(tmp, rel); err != nil {
		_ = tx.root.Remove(tmp)
		return Document{}, newError(CodeIO, err, "replace document")
	}
	if ferr := tx.fault("replace.after_rename"); ferr != nil {
		return Document{}, ferr
	}
	return tx.verifyReadback(rel, data)
}

// MaxStoredDocumentBytes bounds any single stored document read for mutation:
// a body of at most 1 MiB plus bounded frontmatter.
const MaxStoredDocumentBytes = 2 << 20

var errUnsupportedPlatform = fmt.Errorf("unsupported platform")
