package vault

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
