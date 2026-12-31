//go:build !unix

package vault

import "io/fs"

// ownerOf reports that this platform has no owner and group to compare. The
// atomic exchange of a migration is not available here either.
func ownerOf(fs.FileInfo) (uid, gid uint32, ok bool) { return 0, 0, false }
