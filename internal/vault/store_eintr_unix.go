//go:build darwin || linux

package vault

import (
	"errors"
	"syscall"
)

func retryEINTR(fn func() error) error {
	for {
		err := fn()
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
