package vault

import (
	"context"
	"os"
	"path"
	"sync/atomic"
)

// archiveLockRel is the registered archive maintenance lock.
const archiveLockRel = VaultDir + "/archive/.archive.lock"

// namedLocks lists the lock names WithNamedLock accepts.
var namedLocks = map[string]bool{archiveLockRel: true}

type heldLockKey struct{}

// heldLock is the marker value; held is cleared before the lock is released so
// a retained context stops being valid once WithNamedLock returns.
type heldLock struct {
	root *os.Root
	rel  string
	held *atomic.Bool
}

// holdsNamedLock reports whether ctx was handed out by WithNamedLock for rel
// on a store bound to the same root as s.
func (s *Store) holdsNamedLock(ctx context.Context, rel string) bool {
	h, ok := ctx.Value(heldLockKey{}).(heldLock)
	return ok && h.root == s.root && h.rel == rel && h.held != nil && h.held.Load()
}

// WithNamedLock runs fn while holding an advisory flock on rel, which must be
// a name registered in this file (initially only ".forgia/archive/.archive.lock").
// It calls State (vault present, valid policy) and verifyRoot like WithLock,
// requires the parent directory to exist (invalid_input otherwise; callers
// create it with Mkdir under WithLock first), and shares the lock-file
// open/validate code of WithLock (exclusive creation 0600, regular,
// non-symlink, owner-only), the 10 ms polling and the lockWait timeout.
// Contention is a conflict "<rel> is locked by another process". fn receives a
// context carrying the held-lock marker that CreateStreamUnlocked requires.
// Lock order: named lock, then vault lock, never the reverse. The lock file is
// never unlinked. A crash releases the lock (the kernel drops the flock).
func (s *Store) WithNamedLock(ctx context.Context, rel string, fn func(ctx context.Context) error) (err error) {
	if !namedLocks[rel] {
		return newError(CodeInvalidInput, nil, "unknown lock name")
	}
	if err := platformCheck(); err != nil {
		return err
	}
	state, err := s.State(ctx)
	if err != nil {
		return err
	}
	if state != VaultPresent {
		return newError(CodeNotInitialized, nil, "vault is not initialized")
	}
	parent := path.Dir(rel)
	if err := s.noSymlinks(parent); err != nil {
		return err
	}
	fi, serr := s.root.Lstat(parent)
	if serr != nil {
		if IsNotFound(serr) {
			return newError(CodeInvalidInput, serr, "lock directory does not exist")
		}
		return newError(CodeIO, serr, "inspect lock directory")
	}
	if !fi.IsDir() {
		return newError(CodeConflict, nil, "lock directory is not a directory")
	}
	f, err := s.acquireLock(ctx, rel, rel+" is locked by another process", "named")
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
			err = newError(CodeIO, uerr, "release named lock")
		}
	}()
	held := &atomic.Bool{}
	if err := s.verifyRoot(); err != nil {
		return err
	}
	if state, err := s.State(ctx); err != nil || state != VaultPresent {
		if err == nil {
			err = newError(CodeNotInitialized, nil, "vault disappeared while waiting for the lock")
		}
		return err
	}
	if err := s.fault("named_lock.after_acquire"); err != nil {
		return err
	}
	held.Store(true)
	// Deferred after the unlock/close defers above, so it runs first.
	defer held.Store(false)
	return fn(context.WithValue(ctx, heldLockKey{}, heldLock{root: s.root, rel: rel, held: held}))
}
