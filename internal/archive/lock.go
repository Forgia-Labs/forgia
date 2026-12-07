package archive

import (
	"context"
	"runtime"

	"github.com/forgia-labs/forgia/internal/vault"
)

type readOp int

const (
	opHash readOp = iota
	opOpen
)

// EnsureArchive creates .forgia/archive under the vault lock when it is
// absent. It takes no lock (and emits nothing) when the directory exists.
func EnsureArchive(ctx context.Context, s *vault.Store, k Kit) error {
	exists, err := s.Exists(archiveDir)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	return withVault(ctx, s, k, "archive.ensure", func(tx *vault.Tx) error {
		return tx.Mkdir(ctx, archiveDir)
	})
}

// WithArchive ensures the archive directory, then runs fn under the archive
// lock (waits up to LockWait or the context deadline, then conflict).
func WithArchive(ctx context.Context, s *vault.Store, k Kit, fn func(ctx context.Context) error) error {
	if err := EnsureArchive(ctx, s, k); err != nil {
		return err
	}
	return s.WithNamedLock(ctx, archiveLock, func(ctx context.Context) error {
		k.emit("archive.begin", "", "")
		defer k.emit("archive.end", "", "")
		return fn(ctx)
	})
}

// withVault is the only caller of Store.WithLock.
func withVault(ctx context.Context, s *vault.Store, k Kit, name string, fn func(tx *vault.Tx) error) error {
	return s.WithLock(ctx, func(tx *vault.Tx) error {
		k.emit("vault.begin", "", name)
		defer k.emit("vault.end", "", name)
		return fn(tx)
	})
}

// readArchive is the only caller of Store.HashFile and Store.OpenRead.
func readArchive(ctx context.Context, s *vault.Store, k Kit, op readOp, name, rel string, max int64) (*vault.ReadHandle, vault.StreamResult, error) {
	if op == opHash {
		k.emit("hash", rel, name)
		res, err := s.HashFile(ctx, rel, max)
		return nil, res, err
	}
	k.emit("open", rel, name)
	h, err := s.OpenRead(ctx, rel, max)
	return h, vault.StreamResult{}, err
}

func hashFile(ctx context.Context, s *vault.Store, k Kit, name, rel string, max int64) (vault.StreamResult, error) {
	_, res, err := readArchive(ctx, s, k, opHash, name, rel, max)
	return res, err
}

func openFile(ctx context.Context, s *vault.Store, k Kit, name, rel string, max int64) (*vault.ReadHandle, error) {
	h, _, err := readArchive(ctx, s, k, opOpen, name, rel, max)
	return h, err
}

// txRemove is the only caller of Tx.Remove (which hashes inside the call).
func txRemove(ctx context.Context, tx *vault.Tx, k Kit, name, rel, wantSHA256 string, max int64, allowMissing bool) error {
	k.emit("remove.hash", rel, name)
	return tx.Remove(ctx, rel, wantSHA256, max, allowMissing)
}

// namedLockSupported reports whether this platform has the archive named lock
// (the platforms of the SDD-001 mutations).
func namedLockSupported() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }
