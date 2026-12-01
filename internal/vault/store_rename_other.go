//go:build !darwin && !linux

package vault

// renameNoReplace is unavailable on this platform: native initialization fails
// without publishing anything rather than falling back to a replacing rename.
func renameNoReplace(_ uintptr, _, _ string) error { return errUnsupportedPlatform }
