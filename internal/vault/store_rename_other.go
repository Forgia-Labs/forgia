//go:build !darwin && !linux

package vault

// renameNoReplace is unavailable on this platform: native initialization fails
// without publishing anything rather than falling back to a replacing rename.
func renameNoReplace(_ uintptr, _, _ string) error { return errUnsupportedPlatform }

// renameNoReplaceAt is unavailable on this platform.
func renameNoReplaceAt(_ uintptr, _ string, _ uintptr, _ string) error {
	return errUnsupportedPlatform
}

// renameExchange is unavailable on this platform: a migration fails at its
// probe, before anything is staged, rather than falling back to two renames.
func renameExchange(_ uintptr, _ string, _ uintptr, _ string) error { return errUnsupportedPlatform }
