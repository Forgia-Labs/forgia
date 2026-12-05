package planning

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// graceDuration is the time between the graceful signal and SIGKILL. A
// variable only so tests can shorten it.
var graceDuration = 5 * time.Second

// notifySignals subscribes to SIGINT and SIGTERM. A variable so tests can
// inject signals without signalling the test process.
var notifySignals = func() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	return ch, func() { signal.Stop(ch) }
}

// endKind says why the supervised process ended.
type endKind int

const (
	endExited endKind = iota
	endTimeout
	endSignal   // SIGINT/SIGTERM delivered to Forgia
	endCanceled // context canceled without a signal
)

type procEnd struct {
	kind    endKind
	sig     os.Signal // for endSignal
	waitErr error     // result of cmd.Wait
}

// exitCode returns the exit status of a normally exited process (-1 when it
// was killed by a signal or could not be determined).
func (e procEnd) exitCode(cmd *exec.Cmd) int {
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	return -1
}

// supervise starts cmd in its own process group and waits for it. On timeout,
// SIGINT/SIGTERM or context cancellation it signals the group, waits the grace
// period, then kills the group. The process is always reaped before return.
func supervise(ctx context.Context, cmd *exec.Cmd, timeout time.Duration, sigs <-chan os.Signal) (procEnd, error) {
	setProcessGroup(cmd)
	cmd.WaitDelay = graceDuration
	if err := cmd.Start(); err != nil {
		return procEnd{}, fmt.Errorf("start %s: %w", cmd.Path, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var end procEnd
	select {
	case err := <-done:
		return procEnd{kind: endExited, waitErr: err}, nil
	case <-timer.C:
		end.kind = endTimeout
	case s := <-sigs:
		end.kind, end.sig = endSignal, s
	case <-ctx.Done():
		end.kind = endCanceled
	}

	terminateGroup(cmd)
	grace := time.NewTimer(graceDuration)
	defer grace.Stop()
	select {
	case end.waitErr = <-done:
	case <-grace.C:
		killGroup(cmd)
		end.waitErr = <-done // always reap
	}
	killGroup(cmd) // stragglers of the group; the leader is already reaped
	return end, nil
}

// waitErrIsExit reports whether err is an ordinary non-zero exit.
func waitErrIsExit(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee)
}
