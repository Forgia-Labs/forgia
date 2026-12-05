//go:build !unix

package vault

import "os"

const noBlockFlag = 0

func tryLockFile(_ *os.File) (bool, error) { return false, errUnsupportedPlatform }

func unlockFile(_ *os.File) error { return errUnsupportedPlatform }
