package cmd

import (
	"context"

	"github.com/forgia-labs/forgia/internal/vault"
)

// withExistingVaultLock runs fn, a write of `forgia init` into a vault that
// existed before the run, while holding the vault lock of the project at dir.
// A vault whose migration is not completed is refused with the
// migration_pending conflict before a lock file is opened or created; while
// another writer or a migration holds the lock the call waits and then fails
// with a conflict (FD-017).
func withExistingVaultLock(ctx context.Context, dir string, fn func() error) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	store, err := vault.OpenStore(dir)
	if err != nil {
		return err
	}
	defer store.Close()
	lock, err := store.LockVault(ctx)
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
