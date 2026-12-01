//go:build unix

package vault

import (
	"errors"
	"os"
	"syscall"
)

// noBlockFlag keeps an open from blocking on a path swapped to a FIFO.
const noBlockFlag = syscall.O_NONBLOCK

// tryLockFile attempts a non-blocking exclusive advisory lock. flock locks
// belong to the open file description, so they also exclude other goroutines
// that opened the same file independently.
func tryLockFile(f *os.File) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return false, nil
		default:
			return false, err
		}
	}
}

func unlockFile(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
