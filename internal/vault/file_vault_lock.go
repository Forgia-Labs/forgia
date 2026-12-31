package vault

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// The legacy document writers and the vault lock (FD-017 SDD-003).
//
// CreateFD, UpdateFD, CreateSDD and UpdateSDD write below .forgia/ with plain
// file operations. Each of them is one operation of the vault: it is refused
// with the migration_pending conflict while a migration is not completed, it
// takes the vault lock once, before its first read, and holds it until its
// last write, and the lock it holds is the lock file of the current .forgia.
// Outside a migration the results and the bytes written are what they were;
// the operation now creates the lock file (mode 0600) when it is missing and
// is subject to its validation.
//
// The lock is not reentrant. A compound operation (UpdateFDFunc,
// UpdateSDDFunc, RejectCompetitors, the arch_init skill through
// WithVaultLock) takes it once and calls the unexported writers inside.

// SetLockObserver sets the observer of the store that the writers of v open
// for their lock, and of the events legacy.read and legacy.write of v (before
// a document is read and before it is written). It is nil outside tests.
func (v *FileVault) SetLockObserver(observer LockObserver) { v.watch = observer }

func (v *FileVault) observed(event string) {
	if v.watch != nil {
		v.watch(event)
	}
}

// lockStore opens the store of the project that holds v. It returns nil when
// v has no vault directory to lock: no lock exists before the vault does.
func (v *FileVault) lockStore() (*Store, func(), error) {
	if filepath.Base(v.dir) != VaultDir {
		return nil, func() {}, nil
	}
	if _, err := os.Lstat(v.dir); err != nil && errors.Is(err, fs.ErrNotExist) {
		return nil, func() {}, nil
	}
	s, err := OpenStore(filepath.Dir(v.dir))
	if err != nil {
		return nil, nil, err
	}
	closeStore := func() { _ = s.Close() }
	if v.watch != nil {
		return s.WithLockObserver(v.watch), closeStore, nil
	}
	return s, closeStore, nil
}

// WithVaultLock runs fn while holding the vault lock of the project that
// holds v. A vault whose migration is not completed is refused with the
// migration_pending conflict before the lock file is opened or created; the
// held lock is the lock file of the current .forgia. fn must not call a
// locking writer of v (the lock is not reentrant).
func (v *FileVault) WithVaultLock(ctx context.Context, fn func() error) (err error) {
	s, closeStore, err := v.lockStore()
	if err != nil {
		return err
	}
	if s == nil {
		return fn()
	}
	defer closeStore()
	lock, err := s.LockVault(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if rerr := lock.Release(); rerr != nil && err == nil {
			err = rerr
		}
	}()
	return fn()
}

// CreateFD writes a new FD file under the vault lock.
func (v *FileVault) CreateFD(ctx context.Context, fd *FD) error {
	return v.WithVaultLock(ctx, func() error { return v.createFD(ctx, fd) })
}

// UpdateFD overwrites an existing FD file, preserving the markdown body, under
// the vault lock. A caller that read the document before should use
// UpdateFDFunc, which reads and writes inside one acquisition.
func (v *FileVault) UpdateFD(ctx context.Context, fd *FD) error {
	return v.WithVaultLock(ctx, func() error { return v.updateFD(ctx, fd) })
}

// CreateSDD writes a new SDD file under the vault lock.
func (v *FileVault) CreateSDD(ctx context.Context, sdd *SDD) error {
	return v.WithVaultLock(ctx, func() error { return v.createSDD(ctx, sdd) })
}

// UpdateSDD overwrites an existing SDD file, preserving the markdown body,
// under the vault lock. A caller that read the document before should use
// UpdateSDDFunc.
func (v *FileVault) UpdateSDD(ctx context.Context, sdd *SDD) error {
	return v.WithVaultLock(ctx, func() error { return v.updateSDD(ctx, sdd) })
}

// DocumentUpdater is the read-modify-write operation of the legacy documents
// of a vault. *FileVault implements it.
type DocumentUpdater interface {
	UpdateFDFunc(ctx context.Context, id string, change func(fd *FD) error) error
	UpdateSDDFunc(ctx context.Context, id string, change func(sdd *SDD) error) error
}

var _ DocumentUpdater = (*FileVault)(nil)

// DocumentReadError is the failure of the read phase of a read-modify-write:
// the document was not found or could not be listed. Nothing was written.
type DocumentReadError struct{ Err error }

func (e *DocumentReadError) Error() string { return e.Err.Error() }

// Unwrap returns the failure of the reader.
func (e *DocumentReadError) Unwrap() error { return e.Err }

// UpdateFDFunc reads the FD id, applies change to it and writes it, all
// inside one acquisition of the vault lock: the change is applied to the
// document as it is now, and no other writer of Forgia can change it between
// the read and the write. change must not call the board or the network. An
// error of change is returned as it is and nothing is written; a failure to
// read the document is a *DocumentReadError.
func (v *FileVault) UpdateFDFunc(ctx context.Context, id string, change func(fd *FD) error) error {
	return v.WithVaultLock(ctx, func() error {
		fd, err := v.GetFD(ctx, id)
		if err != nil {
			return &DocumentReadError{Err: err}
		}
		if err := change(fd); err != nil {
			return err
		}
		return v.updateFD(ctx, fd)
	})
}

// UpdateSDDFunc is UpdateFDFunc for the SDD id. The SDD is looked up under
// every FD of the vault, in listing order, and the first one found is
// updated.
func (v *FileVault) UpdateSDDFunc(ctx context.Context, id string, change func(sdd *SDD) error) error {
	return v.WithVaultLock(ctx, func() error {
		fds, err := v.ListFDs(ctx)
		if err != nil {
			return &DocumentReadError{Err: fmt.Errorf("list FDs for SDD lookup: %w", err)}
		}
		for _, fd := range fds {
			sdd, err := v.GetSDD(ctx, fd.ID, id)
			if err != nil {
				continue
			}
			if err := change(sdd); err != nil {
				return err
			}
			return v.updateSDD(ctx, sdd)
		}
		return &DocumentReadError{Err: fmt.Errorf("SDD %q not found in any FD", id)}
	})
}
