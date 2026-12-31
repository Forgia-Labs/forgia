//go:build unix

package vault

import (
	"io/fs"
	"syscall"
)

// ownerOf returns the owner and the group of the file that fi describes.
func ownerOf(fi fs.FileInfo) (uid, gid uint32, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, 0, false
	}
	return st.Uid, st.Gid, true
}
