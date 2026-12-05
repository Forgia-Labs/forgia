//go:build darwin

package vault

import "golang.org/x/sys/unix"

// renameNoReplace atomically renames oldName to newName (both relative to the
// directory handle fd) and fails with EEXIST when newName exists, even when it
// is an empty directory.
func renameNoReplace(fd uintptr, oldName, newName string) error {
	return retryEINTR(func() error {
		return unix.RenameatxNp(int(fd), oldName, int(fd), newName, unix.RENAME_EXCL)
	})
}
