//go:build linux

package vault

import "golang.org/x/sys/unix"

// renameNoReplace atomically renames oldName to newName (both relative to the
// directory handle fd) and fails with EEXIST when newName exists, even when it
// is an empty directory.
func renameNoReplace(fd uintptr, oldName, newName string) error {
	return renameNoReplaceAt(fd, oldName, fd, newName)
}

// renameNoReplaceAt is renameNoReplace with one directory handle for each
// name.
func renameNoReplaceAt(oldFd uintptr, oldName string, newFd uintptr, newName string) error {
	return retryEINTR(func() error {
		return unix.Renameat2(int(oldFd), oldName, int(newFd), newName, unix.RENAME_NOREPLACE)
	})
}

// renameExchange atomically exchanges the entries a (relative to the
// directory handle aFd) and b (relative to bFd). Both must exist; afterwards
// each name holds what the other held, and no moment exists at which either
// name is missing.
func renameExchange(aFd uintptr, a string, bFd uintptr, b string) error {
	return retryEINTR(func() error {
		return unix.Renameat2(int(aFd), a, int(bFd), b, unix.RENAME_EXCHANGE)
	})
}
