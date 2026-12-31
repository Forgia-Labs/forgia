package vault

import "io/fs"

// FaultHook is called at named points; a non-nil error aborts the operation
// at that point and is returned to the caller. Effects already on disk remain
// (temp files, renamed or linked files, created directories), no further
// cleanup or verification runs. Deferred lock releases and file closes still
// run, which equals a crash for flock (the kernel releases it on process exit)
// and leaves the lock file in place.
//
// Points: create.after_link, replace.after_rename, create_stream.after_temp_write,
// create_stream.after_publish, remove.before_unlink,
// rename_no_replace.before_rename, rename_no_replace.after_rename,
// rename_replace.before_rename, rename_replace.after_rename,
// mkdir.after_component, named_lock.after_acquire.
//
// exchange.probe (ProbeExchange): an error stands for the failure of the
// exchange system call of the probe. The points of `forgia migration apply`
// are named migration.* and are listed in internal/migration (apply.go); they
// reach the hook through Fault.
type FaultHook func(point string) error

// WithFaultHook returns a derived Store sharing the same root binding and
// handles. Close on a derived Store is a no-op; only the original closes the
// handles. The default Store has no hook. No global state, no environment.
func (s *Store) WithFaultHook(hook FaultHook) *Store {
	d := *s
	d.hook = hook
	d.derived = true
	return &d
}

// fault runs the hook (if any) at a named point.
func (s *Store) fault(point string) error {
	if s.hook == nil {
		return nil
	}
	return s.hook(point)
}

// Fault runs the hook of the store at a named point of an operation that is
// built on the store outside this package (`forgia migration apply`). Without
// a hook it returns nil.
func (s *Store) Fault(point string) error { return s.fault(point) }

// LockObserver receives the events of the lock path of a store and of the
// legacy document writers of a FileVault. It observes and may block (a test
// holds a writer at an event); it cannot fail the operation, and it is not a
// FaultHook: the fault points of an operation, and their number, are what
// they were. It is nil outside tests.
//
// Events of the lock path: lock.before_open (the pending state was checked
// and the lock file is not opened yet), lock.wait (once per opened lock file,
// at the first attempt that finds it held), lock.acquired (the lock is held,
// it is the lock file of the current .forgia and, for every writer but the
// migration, the vault is not pending), lock.retry (the held file belonged to
// a vault that was moved away; it was released and the acquisition is
// repeated), lock.released (a VaultLock was released). Events of a FileVault:
// legacy.read and legacy.write, before a legacy document is read and before
// it is written.
type LockObserver func(event string)

// WithLockObserver returns a derived Store, like WithFaultHook, whose lock
// path reports its events to observer.
func (s *Store) WithLockObserver(observer LockObserver) *Store {
	d := *s
	d.observe = observer
	d.derived = true
	return &d
}

// observed reports an event of the lock path.
func (s *Store) observed(event string) {
	if s != nil && s.observe != nil {
		s.observe(event)
	}
}

// OwnerReader reads the owner and the group of a file. It is the seam of the
// ownership check that `forgia migration apply` makes before the exchange
// (Staging.Seal); without it the store reads them from the file system.
type OwnerReader func(fi fs.FileInfo) (uid, gid uint32, ok bool)

// WithOwnerReader returns a derived Store, like WithFaultHook, whose staged
// ownership check reads owners and groups through read. It exists for tests:
// a difference of owner or group cannot be produced without privileges.
func (s *Store) WithOwnerReader(read OwnerReader) *Store {
	d := *s
	d.owners = read
	d.derived = true
	return &d
}
