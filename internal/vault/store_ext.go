package vault

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
)

const (
	streamBufSize = 64 << 10

	archiveTmpPrefix = VaultDir + "/archive/tmp/"
)

var (
	tempNameRE = regexp.MustCompile(`^\.tmp-[0-9a-f]{16}$`)
	sha256RE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// platformCheck refuses the extension mutations where the atomic no-replace
// rename is unavailable (everything except darwin and linux).
func platformCheck() error {
	switch runtime.GOOS {
	case "darwin", "linux":
		return nil
	}
	return newError(CodeIO, errUnsupportedPlatform, "unsupported platform")
}

// protectedRel reports whether rel names a file the extensions never remove,
// rename or replace: the vault lock, the archive lock and the deny policy.
func protectedRel(rel string) bool {
	return strings.EqualFold(rel, lockRel) || strings.EqualFold(rel, archiveLockRel) || strings.EqualFold(rel, policyRel)
}

func checkDigestArg(want string, allowEmpty bool) error {
	if want == "" && allowEmpty {
		return nil
	}
	if !sha256RE.MatchString(want) {
		return newError(CodeInvalidInput, nil, "digest must be 64 lowercase hex characters")
	}
	return nil
}

// ctxReader aborts reads once ctx is done.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// hashStream hashes up to max bytes of r in 64 KiB chunks. More than max
// bytes is invalid_input.
func hashStream(ctx context.Context, r io.Reader, max int64) (StreamResult, error) {
	if max <= 0 {
		return StreamResult{}, newError(CodeInvalidInput, nil, "invalid size limit")
	}
	limit := max
	if max < math.MaxInt64 {
		limit = max + 1 // one extra byte detects an oversize stream
	}
	h := sha256.New()
	buf := make([]byte, streamBufSize)
	n, err := io.CopyBuffer(h, io.LimitReader(ctxReader{ctx, r}, limit), buf)
	if err != nil {
		return StreamResult{}, newError(CodeIO, err, "read document")
	}
	if n > max {
		return StreamResult{}, newError(CodeInvalidInput, nil, "document exceeds the %d byte limit", max)
	}
	return StreamResult{Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// openRegular opens rel for reading without consulting the policy: no symlink
// components, regular files only (checked before and after the open, so a FIFO
// or device never blocks), size <= max.
func (s *Store) openRegular(rel string, max int64) (*os.File, fs.FileInfo, error) {
	if max <= 0 {
		return nil, nil, newError(CodeInvalidInput, nil, "invalid size limit")
	}
	if err := s.noSymlinks(rel); err != nil {
		return nil, nil, err
	}
	pre, err := s.root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, newError(CodeInvalidInput, err, "document not found")
		}
		return nil, nil, newError(CodeIO, err, "inspect document")
	}
	if !pre.Mode().IsRegular() {
		return nil, nil, newError(CodeConflict, nil, "path is not a regular file")
	}
	f, err := s.root.OpenFile(rel, os.O_RDONLY|noBlockFlag, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, newError(CodeInvalidInput, err, "document not found")
		}
		return nil, nil, newError(CodeIO, err, "open document")
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, newError(CodeIO, err, "stat document")
	}
	if !fi.Mode().IsRegular() || !os.SameFile(pre, fi) {
		_ = f.Close()
		return nil, nil, newError(CodeConflict, nil, "path is not a regular file")
	}
	if fi.Size() > max {
		_ = f.Close()
		return nil, nil, newError(CodeInvalidInput, nil, "document exceeds the %d byte limit", max)
	}
	return f, fi, nil
}

// openReadChecked cleans rel, checks the read policy (reloaded now) and opens.
func (s *Store) openReadChecked(rel string, max int64) (*os.File, fs.FileInfo, string, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return nil, nil, "", err
	}
	g, err := s.Policy()
	if err != nil {
		return nil, nil, "", err
	}
	if err := s.allowRead(g, rel); err != nil {
		return nil, nil, "", err
	}
	f, fi, err := s.openRegular(rel, max)
	return f, fi, rel, err
}

// hashRaw hashes a regular file without the policy check (the caller did it).
func (s *Store) hashRaw(ctx context.Context, rel string, max int64) (StreamResult, error) {
	f, _, err := s.openRegular(rel, max)
	if err != nil {
		return StreamResult{}, err
	}
	defer f.Close()
	res, err := hashStream(ctx, f, max)
	res.Path = rel
	return res, err
}

// StreamResult describes a streamed or hashed regular file.
type StreamResult struct {
	Path   string // project-relative
	Size   int64
	SHA256 string
}

// ReadHandle is a random-access read handle on a regular file.
type ReadHandle struct {
	f    *os.File
	size int64
}

// ReadAt implements io.ReaderAt (io.EOF at end); safe for concurrent use.
func (h *ReadHandle) ReadAt(p []byte, off int64) (int, error) { return h.f.ReadAt(p, off) }

// Size returns the size fixed at open; later mutation is not detected.
func (h *ReadHandle) Size() int64 { return h.size }

// Close releases the handle.
func (h *ReadHandle) Close() error { return h.f.Close() }

// OpenRead opens a regular file for random access: read policy checked at
// open, no symlink components, the same FIFO/device protections as readRaw,
// and size <= max (larger -> invalid_input). ReadAt follows io.ReaderAt
// (io.EOF at end) and is safe for concurrent use; Size is fixed at open and
// later mutation is not detected. Usable outside WithLock and on every
// platform. Caller closes.
func (s *Store) OpenRead(_ context.Context, rel string, max int64) (*ReadHandle, error) {
	f, fi, _, err := s.openReadChecked(rel, max)
	if err != nil {
		return nil, err
	}
	return &ReadHandle{f: f, size: fi.Size()}, nil
}

// HashFile returns size and SHA-256 of a regular file through the same checks
// as OpenRead (streaming, size <= max, 64 KiB buffer). Works on every platform.
func (s *Store) HashFile(ctx context.Context, rel string, max int64) (StreamResult, error) {
	f, _, rel, err := s.openReadChecked(rel, max)
	if err != nil {
		return StreamResult{}, err
	}
	defer f.Close()
	res, err := hashStream(ctx, f, max)
	res.Path = rel
	return res, err
}

// Mkdir creates rel and any missing parents with mode 0o700, refusing symlink
// components and non-directory components. An existing directory is success
// and keeps its mode. Policy: write and read checks on rel. Idempotent. A
// crash leaves the components created so far.
//
// Mode 0o700 matches ensureParents and scaffold.go (vault directories are
// created and verified 0700).
func (tx *Tx) Mkdir(_ context.Context, rel string) error {
	rel, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if err := platformCheck(); err != nil {
		return err
	}
	if err := tx.checkMutation(rel); err != nil {
		return err
	}
	if err := tx.noSymlinks(rel); err != nil {
		return err
	}
	parts := strings.Split(rel, "/")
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
			if err := tx.fault("mkdir.after_component"); err != nil {
				return err
			}
		default:
			return newError(CodeIO, err, "inspect directory")
		}
	}
	return nil
}

// RemoveEmptyDir removes rel when it is an empty directory (not a symlink). A
// missing directory is success (idempotent); a non-empty one is conflict. It
// refuses .forgia itself (invalid_input; the project root is not a valid rel).
// A directory holding only ".tmp-*" files is not empty (run RemoveTemps
// first). Policy: write check on rel.
func (tx *Tx) RemoveEmptyDir(_ context.Context, rel string) error {
	rel, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if rel == VaultDir {
		return newError(CodeInvalidInput, nil, "the vault directory cannot be removed")
	}
	if err := platformCheck(); err != nil {
		return err
	}
	g, err := tx.Policy()
	if err != nil {
		return err
	}
	if err := tx.allowWrite(g, rel); err != nil {
		return err
	}
	if err := tx.noSymlinks(rel); err != nil {
		return err
	}
	fi, err := tx.root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return newError(CodeIO, err, "inspect directory")
	}
	if !fi.IsDir() {
		return newError(CodeConflict, nil, "path is not a directory")
	}
	if err := tx.root.Remove(rel); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if isNotEmpty(err) {
			return newError(CodeConflict, err, "directory is not empty")
		}
		return newError(CodeIO, err, "remove directory")
	}
	return nil
}

// countWriter streams into a file while counting and hashing.
type countWriter struct {
	ctx      context.Context
	f        *os.File
	h        hash.Hash
	n, max   int64
	exceeded bool
}

func (w *countWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.exceeded || int64(len(p)) > w.max-w.n {
		w.exceeded = true
		return 0, newError(CodeInvalidInput, nil, "stream exceeds the %d byte limit", w.max)
	}
	n, err := w.f.Write(p)
	w.h.Write(p[:n])
	w.n += int64(n)
	return n, err
}

// CreateStream publishes a new regular file (mode 0o644, like Create) without
// replacing any existing entry. It calls write with an io.Writer that streams
// into an exclusive ".tmp-<16 hex>" file next to rel, counting bytes (more
// than max bytes -> invalid_input, nothing published) and hashing; then
// fsyncs, compares the SHA-256 with wantSHA256 when it is non-empty (conflict
// on mismatch, nothing published), publishes with RenameNoReplace semantics
// (conflict "document already exists" when rel exists) and verifies by
// re-hashing the published file in a streaming read. On any failure before
// publication the temp file is removed (except at fault points). Parents are
// created as Create does. Policy: read and write checks before writing and
// again immediately before publication. Not idempotent: a retry after success
// reports conflict. A crash leaves at most a ".tmp-*" file (see RemoveTemps).
func (tx *Tx) CreateStream(ctx context.Context, rel string, max int64, wantSHA256 string, write func(io.Writer) error) (StreamResult, error) {
	return tx.Store.createStream(ctx, rel, max, wantSHA256, write)
}

// CreateStreamUnlocked is CreateStream without the vault lock, allowed only
// for rel strictly below ".forgia/archive/tmp/" (after cleanRel; at least one
// component after "tmp/"), and only while the caller holds the archive named
// lock: it must be called with the context passed to fn by
// WithNamedLock(".forgia/archive/.archive.lock") on this Store or on a Store
// derived from it with WithFaultHook (same root binding); otherwise
// invalid_input. It performs itself every check WithLock and Tx do: State
// (vault present, valid policy), verifyRoot, the platform check, read and
// write policy checks before writing and again immediately before
// publication, noSymlinks, ensureParents.
func (s *Store) CreateStreamUnlocked(ctx context.Context, rel string, max int64, wantSHA256 string, write func(io.Writer) error) (StreamResult, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return StreamResult{}, err
	}
	if !strings.HasPrefix(rel, archiveTmpPrefix) || len(rel) == len(archiveTmpPrefix) {
		return StreamResult{}, newError(CodeInvalidInput, nil, "unlocked streaming is limited to %s<name>", archiveTmpPrefix)
	}
	if !s.holdsNamedLock(ctx, archiveLockRel) {
		return StreamResult{}, newError(CodeInvalidInput, nil, "the archive lock is not held")
	}
	if err := platformCheck(); err != nil {
		return StreamResult{}, err
	}
	state, err := s.State(ctx)
	if err != nil {
		return StreamResult{}, err
	}
	if state != VaultPresent {
		return StreamResult{}, newError(CodeNotInitialized, nil, "vault is not initialized")
	}
	return s.createStream(ctx, rel, max, wantSHA256, write)
}

func (s *Store) createStream(ctx context.Context, rel string, max int64, wantSHA256 string, write func(io.Writer) error) (res StreamResult, err error) {
	tx := &Tx{Store: s}
	rel, err = cleanRel(rel)
	if err != nil {
		return StreamResult{}, err
	}
	if write == nil || max < 0 {
		return StreamResult{}, newError(CodeInvalidInput, nil, "invalid stream arguments")
	}
	if err := checkDigestArg(wantSHA256, true); err != nil {
		return StreamResult{}, err
	}
	if err := platformCheck(); err != nil {
		return StreamResult{}, err
	}
	if err := tx.checkMutation(rel); err != nil {
		return StreamResult{}, err
	}
	if err := tx.noSymlinks(rel); err != nil {
		return StreamResult{}, err
	}
	if err := tx.ensureParents(rel); err != nil {
		return StreamResult{}, err
	}
	name, err := randomName(".tmp-")
	if err != nil {
		return StreamResult{}, newError(CodeIO, err, "generate temp name")
	}
	tmp := path.Join(path.Dir(rel), name)
	f, err := tx.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return StreamResult{}, newError(CodeIO, err, "create temp file")
	}
	published := false
	faulted := false
	defer func() {
		if !published && !faulted {
			_ = tx.root.Remove(tmp)
		}
	}()
	w := &countWriter{ctx: ctx, f: f, h: sha256.New(), max: max}
	werr := write(w)
	if w.exceeded {
		_ = f.Close()
		return StreamResult{}, newError(CodeInvalidInput, nil, "stream exceeds the %d byte limit", max)
	}
	if werr != nil {
		_ = f.Close()
		var e *Error
		if errors.As(werr, &e) {
			return StreamResult{}, werr
		}
		return StreamResult{}, newError(CodeIO, werr, "stream source failed")
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return StreamResult{}, newError(CodeIO, err, "write temp file")
	}
	digest := hex.EncodeToString(w.h.Sum(nil))
	if wantSHA256 != "" && digest != wantSHA256 {
		return StreamResult{}, newError(CodeConflict, nil, "digest mismatch: streamed content hashes to %s", digest)
	}
	if err := s.fault("create_stream.after_temp_write"); err != nil {
		faulted = true
		return StreamResult{}, err
	}
	// Recheck immediately before publication.
	if err := tx.checkMutation(rel); err != nil {
		return StreamResult{}, err
	}
	if err := tx.noSymlinks(rel); err != nil {
		return StreamResult{}, err
	}
	if err := renameNoReplace(s.dir.Fd(), tmp, rel); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return StreamResult{}, newError(CodeConflict, err, "document already exists")
		}
		return StreamResult{}, newError(CodeIO, err, "publish document")
	}
	published = true
	if err := s.fault("create_stream.after_publish"); err != nil {
		return StreamResult{}, err
	}
	got, err := tx.verifyHash(ctx, rel, w.n)
	if err != nil {
		return StreamResult{}, err
	}
	if got.SHA256 != digest || got.Size != w.n {
		return StreamResult{}, newError(CodeIO, nil, "readback differs from streamed bytes")
	}
	return StreamResult{Path: rel, Size: w.n, SHA256: digest}, nil
}

// verifyHash re-hashes a published file in a streaming read after the read
// policy allowed it.
func (s *Store) verifyHash(ctx context.Context, rel string, size int64) (StreamResult, error) {
	if size < 1 {
		size = 1 // an empty file still needs a positive read limit
	}
	res, err := s.HashFile(ctx, rel, size)
	if err != nil {
		return StreamResult{}, newError(CodeIO, err, "readback after publication failed")
	}
	return res, nil
}

// Remove hashes the regular file rel (streaming, size <= max) and removes it
// by name only when the digest equals wantSHA256 (conflict otherwise, file
// intact). A swap between hash and unlink by a process bypassing the lock is
// an accepted limitation, as for Replace. A missing file is success only when
// allowMissing is true (otherwise invalid_input "document not found"); a
// symlink or non-directory parent is conflict even with allowMissing. Refuses
// directories and the protected names (the vault lock file, the archive lock
// file and .forgia/guardrails/deny.toml) with invalid_input. Recovery of a
// partial pack in archive/tmp uses HashFile then Remove with the returned
// digest. Policy: write and read checks. A crash before the unlink leaves the
// file intact.
func (tx *Tx) Remove(ctx context.Context, rel, wantSHA256 string, max int64, allowMissing bool) error {
	rel, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if protectedRel(rel) {
		return newError(CodeInvalidInput, nil, "protected path cannot be removed")
	}
	if err := checkDigestArg(wantSHA256, false); err != nil {
		return err
	}
	if err := platformCheck(); err != nil {
		return err
	}
	if err := tx.checkMutation(rel); err != nil {
		return err
	}
	if err := tx.noSymlinks(rel); err != nil {
		return err
	}
	fi, err := tx.root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if allowMissing {
				return nil
			}
			return newError(CodeInvalidInput, err, "document not found")
		}
		return newError(CodeIO, err, "inspect document")
	}
	if fi.IsDir() {
		return newError(CodeInvalidInput, nil, "path is a directory")
	}
	res, err := tx.hashRaw(ctx, rel, max)
	if err != nil {
		return err
	}
	if res.SHA256 != wantSHA256 {
		return newError(CodeConflict, nil, "digest mismatch: current digest is %s", res.SHA256)
	}
	if err := tx.checkMutation(rel); err != nil {
		return err
	}
	if err := tx.fault("remove.before_unlink"); err != nil {
		return err
	}
	if err := tx.root.Remove(rel); err != nil {
		return newError(CodeIO, err, "remove document")
	}
	return nil
}

// RemoveTempsResult lists the temp files removed and those skipped by policy.
type RemoveTempsResult struct{ Removed, Skipped []string }

// RemoveTemps removes only regular files named ".tmp-<16 lowercase hex>"
// directly inside dirRel (Forgia's own temporary files left by a crash) and
// returns their names. Anything else is untouched. A missing directory yields
// an empty result. Policy: write and read checks per file; a denied file is
// skipped and its name returned in Skipped. Idempotent.
func (tx *Tx) RemoveTemps(_ context.Context, dirRel string) (RemoveTempsResult, error) {
	var out RemoveTempsResult
	dirRel, err := cleanRel(dirRel)
	if err != nil {
		return out, err
	}
	if err := platformCheck(); err != nil {
		return out, err
	}
	if _, err := tx.Policy(); err != nil {
		return out, err
	}
	if err := tx.backupClosed(dirRel); err != nil {
		return out, err
	}
	if err := tx.noSymlinks(dirRel); err != nil {
		return out, err
	}
	fi, err := tx.root.Lstat(dirRel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return out, newError(CodeIO, err, "inspect directory")
	}
	if !fi.IsDir() {
		return out, newError(CodeConflict, nil, "path is not a directory")
	}
	d, err := tx.root.Open(dirRel)
	if err != nil {
		return out, newError(CodeIO, err, "open directory")
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return out, newError(CodeIO, err, "read directory")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if !tempNameRE.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		rel := path.Join(dirRel, e.Name())
		if err := tx.checkMutation(rel); err != nil {
			if CodeOf(err) == CodePolicyDenied {
				out.Skipped = append(out.Skipped, e.Name())
				continue
			}
			return out, err
		}
		if err := tx.root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return out, newError(CodeIO, err, "remove temp file")
		}
		out.Removed = append(out.Removed, e.Name())
	}
	return out, nil
}

// renamePair validates the two paths of a rename and returns them cleaned.
func (tx *Tx) renamePair(from, to string) (string, string, error) {
	from, err := cleanRel(from)
	if err != nil {
		return "", "", err
	}
	to, err = cleanRel(to)
	if err != nil {
		return "", "", err
	}
	if from == to {
		return "", "", newError(CodeInvalidInput, nil, "source and target are the same path")
	}
	if protectedRel(from) || protectedRel(to) {
		return "", "", newError(CodeInvalidInput, nil, "protected path cannot be renamed")
	}
	if err := platformCheck(); err != nil {
		return "", "", err
	}
	for _, r := range []string{from, to} {
		if err := tx.checkMutation(r); err != nil {
			return "", "", err
		}
		if err := tx.noSymlinks(r); err != nil {
			return "", "", err
		}
	}
	fi, err := tx.root.Lstat(from)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", newError(CodeInvalidInput, err, "document not found")
		}
		return "", "", newError(CodeIO, err, "inspect document")
	}
	if !fi.Mode().IsRegular() {
		return "", "", newError(CodeInvalidInput, nil, "source is not a regular file")
	}
	return from, to, nil
}

func (tx *Tx) recheckPair(from, to string) error {
	for _, r := range []string{from, to} {
		if err := tx.checkMutation(r); err != nil {
			return err
		}
	}
	return nil
}

// RenameNoReplace atomically renames the regular file from to the absent path
// to, using the renameNoReplace helper (renameat2 RENAME_NOREPLACE on linux,
// renamex_np RENAME_EXCL on darwin) relative to the store's root directory
// handle, after cleanRel and noSymlinks on both paths and ensureParents for
// to. An existing target is conflict, both names unchanged. Afterwards to must
// be a regular file. from == to, or from not a regular file, or a protected
// name (vault lock, archive lock, deny.toml) as either path -> invalid_input.
// Other platforms: io_error (unsupported), no fallback. Policy: write and read
// checks on both paths, repeated immediately before the rename. A crash leaves
// either both names unchanged or the move complete.
func (tx *Tx) RenameNoReplace(_ context.Context, from, to string) error {
	from, to, err := tx.renamePair(from, to)
	if err != nil {
		return err
	}
	if err := tx.ensureParents(to); err != nil {
		return err
	}
	if err := tx.recheckPair(from, to); err != nil {
		return err
	}
	if err := tx.fault("rename_no_replace.before_rename"); err != nil {
		return err
	}
	if err := renameNoReplace(tx.dir.Fd(), from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return newError(CodeConflict, err, "target already exists")
		}
		return newError(CodeIO, err, "rename document")
	}
	if err := tx.fault("rename_no_replace.after_rename"); err != nil {
		return err
	}
	fi, err := tx.root.Lstat(to)
	if err != nil || !fi.Mode().IsRegular() {
		return newError(CodeIO, err, "renamed document is not a regular file")
	}
	return nil
}

// RenameReplace atomically replaces the existing regular file to with the
// regular file from (rename(2)) only when the current SHA-256 of to (size <=
// max) equals wantToSHA256; on mismatch nothing changes (conflict naming the
// current digest, like Replace). Before the rename, from is chmod-ed to to's
// mode so the result keeps to's mode. Afterwards to must hash to the former
// digest of from. from == to, either not a regular file, or a protected name
// as source or target -> invalid_input. Accepted limitation: a process
// bypassing the lock can change to between the check and the rename (as for
// Replace). Policy: write and read checks on both. A crash leaves both
// unchanged (the mode of from may already be changed) or the swap complete.
func (tx *Tx) RenameReplace(ctx context.Context, from, to, wantToSHA256 string, max int64) error {
	if err := checkDigestArg(wantToSHA256, false); err != nil {
		return err
	}
	from, to, err := tx.renamePair(from, to)
	if err != nil {
		return err
	}
	toInfo, err := tx.root.Lstat(to)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return newError(CodeInvalidInput, err, "document not found")
		}
		return newError(CodeIO, err, "inspect document")
	}
	if !toInfo.Mode().IsRegular() {
		return newError(CodeInvalidInput, nil, "target is not a regular file")
	}
	cur, err := tx.hashRaw(ctx, to, max)
	if err != nil {
		return err
	}
	if cur.SHA256 != wantToSHA256 {
		return newError(CodeConflict, nil, "digest mismatch: current digest is %s", cur.SHA256)
	}
	src, err := tx.hashRaw(ctx, from, max)
	if err != nil {
		return err
	}
	if err := tx.recheckPair(from, to); err != nil {
		return err
	}
	fromPre, err := tx.root.Lstat(from)
	if err != nil {
		return newError(CodeIO, err, "inspect source")
	}
	if !fromPre.Mode().IsRegular() {
		return newError(CodeConflict, nil, "source is not a regular file")
	}
	f, err := tx.root.OpenFile(from, os.O_RDONLY|noBlockFlag, 0)
	if err != nil {
		return newError(CodeIO, err, "open source")
	}
	if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() || !os.SameFile(fromPre, fi) {
		_ = f.Close()
		return newError(CodeConflict, nil, "source changed while opening")
	}
	cerr := f.Chmod(toInfo.Mode().Perm())
	_ = f.Close()
	if cerr != nil {
		return newError(CodeIO, cerr, "set source mode")
	}
	if err := tx.fault("rename_replace.before_rename"); err != nil {
		return err
	}
	if err := tx.root.Rename(from, to); err != nil {
		return newError(CodeIO, err, "replace document")
	}
	if err := tx.fault("rename_replace.after_rename"); err != nil {
		return err
	}
	got, err := tx.hashRaw(ctx, to, max)
	if err != nil {
		return newError(CodeIO, err, "readback after replacement failed")
	}
	if got.SHA256 != src.SHA256 {
		return newError(CodeIO, nil, "readback differs from the replacing file")
	}
	return nil
}

func isNotEmpty(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST)
}
