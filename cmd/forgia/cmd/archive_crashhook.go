//go:build fd012crash && unix

package cmd

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/forgia-labs/forgia/internal/archive"
)

// archiveStepHook is the test-only crash hook: FORGIA_TEST_CRASH_AT=<point>[:n]
// sends SIGKILL to this process at the nth call (default 1) of exactly that
// step point and never returns from it. Unknown points never match. It exists
// only in a binary built with -tags fd012crash.
func archiveStepHook() archive.StepHook {
	spec := os.Getenv("FORGIA_TEST_CRASH_AT")
	if spec == "" {
		return nil
	}
	point, nth := spec, 1
	if p, n, ok := strings.Cut(spec, ":"); ok {
		v, err := strconv.Atoi(n)
		if err != nil || v < 1 {
			return nil
		}
		point, nth = p, v
	}
	calls := 0
	return archive.StepFunc(func(at string) error {
		if at != point {
			return nil
		}
		calls++
		if calls == nth {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			// Kill(self) can return before the kernel has terminated the
			// process (another thread may take the signal), so never return:
			// no further step may run. Sleeping is not a runtime deadlock.
			for {
				time.Sleep(time.Hour)
			}
		}
		return nil
	})
}
