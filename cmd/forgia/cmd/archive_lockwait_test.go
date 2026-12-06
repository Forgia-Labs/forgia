package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/archive"
)

// A transaction that outlives --lock-wait after the lock was taken must
// succeed: the wait is bounded, the transaction is not. Removing the timer stop
// in the archive.begin hook makes this test fail.
func TestArchiveLockWaitBoundsOnlyTheWait(t *testing.T) {
	p := newArchProject(t)
	store := p.openStore()
	k, kctx, cancel, expired, err := archiveKitWait(context.Background(), store, 100*time.Millisecond, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	err = archive.WithArchive(kctx, store, k, func(ctx context.Context) error {
		select {
		case <-time.After(500 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		t.Fatalf("a transaction longer than the lock wait failed: %v", err)
	}
	if expired() {
		t.Fatal("the wait was reported as expired although the lock was taken")
	}
}

// The timer firing and the lock being taken are decided once: a fire after the
// lock was taken does nothing; a fire before it is the expiry, and a later
// begin cannot undo it.
func TestLockWaitGuardDecidesOnce(t *testing.T) {
	t.Run("fire after acquire", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		g := &lockWaitGuard{cancel: cancel}
		g.acquire()
		g.fire()
		if ctx.Err() != nil || g.waitExpired() {
			t.Fatalf("a fire after the lock was taken cancelled the command (ctx %v, expired %v)", ctx.Err(), g.waitExpired())
		}
	})
	t.Run("fire before acquire", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		g := &lockWaitGuard{cancel: cancel}
		g.fire()
		g.acquire()
		if ctx.Err() == nil || !g.waitExpired() {
			t.Fatalf("an expired wait was lost (ctx %v, expired %v)", ctx.Err(), g.waitExpired())
		}
	})
}

// An interrupt of the parent context during the wait is not a lock-wait expiry.
func TestArchiveInterruptDuringWaitIsNotArchiveLocked(t *testing.T) {
	p := newArchProject(t)
	store := p.openStore()
	run := func(parent context.Context, wait time.Duration) (error, bool) {
		k, kctx, cancel, expired, err := archiveKitWait(parent, store, wait, true)
		if err != nil {
			t.Fatal(err)
		}
		defer cancel()
		err = archive.WithArchive(kctx, store, k, func(context.Context) error { return nil })
		return err, expired()
	}
	p.holdArchiveLock(func() {
		parent, stop := context.WithCancel(context.Background())
		time.AfterFunc(150*time.Millisecond, stop)
		err, expired := run(parent, 15*time.Second)
		if err == nil || expired {
			t.Fatalf("interrupt: err %v, expired %v", err, expired)
		}
		code, _, details, exit := classify(archiveFail(err, expired))
		for _, d := range details {
			if d["rule"] == "archive_locked" {
				t.Fatalf("an interrupt was reported as archive_locked: %v", details)
			}
		}
		if string(code) != "conflict" || exit != 3 {
			t.Fatalf("interrupt classified %s exit %d, want the vault conflict class, exit 3", code, exit)
		}

		err, expired = run(context.Background(), 100*time.Millisecond)
		if err == nil || !expired {
			t.Fatalf("expiry: err %v, expired %v", err, expired)
		}
		_, _, details, exit = classify(archiveFail(err, expired))
		if exit != 3 || len(details) == 0 || details[0]["rule"] != "archive_locked" {
			t.Fatalf("expiry classified exit %d details %v", exit, details)
		}
	})
}

// Where verify runs unlocked (no archive lock on the platform) no timer is
// armed: it never reports archive.begin, so a timer would cut a healthy run.
func TestArchiveVerifyUnlockedArmsNoTimer(t *testing.T) {
	old := archiveLockSupported
	defer func() { archiveLockSupported = old }()
	for _, c := range []struct {
		supported bool
		cmd       string
		want      bool
	}{
		{true, "verify", true}, {false, "verify", false}, {false, "pack", true}, {false, "recover", true},
	} {
		archiveLockSupported = func() bool { return c.supported }
		if got := lockWaitArmed(c.cmd); got != c.want {
			t.Errorf("supported=%v %s: armed %v, want %v", c.supported, c.cmd, got, c.want)
		}
	}

	p := newArchProject(t)
	store := p.openStore()
	k, kctx, cancel, expired, err := archiveKitWait(context.Background(), store, 100*time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	time.Sleep(300 * time.Millisecond)
	if kctx.Err() != nil || k.Trace != nil || expired() {
		t.Fatalf("an unarmed kit was cut: ctx %v", kctx.Err())
	}
}

// The command path itself: runArchive with the parent context cancelled while
// another holder has the archive lock reports a rule-less conflict, exit 3,
// never archive_locked, and says it was interrupted. A lock-wait expiry on the
// same path is archive_locked.
func TestArchiveCLIInterruptWhileLockedIsNotArchiveLocked(t *testing.T) {
	p := newArchProject(t)
	exec := func(parent context.Context, args ...string) (map[string]any, int) {
		t.Helper()
		root := archRoot()
		var out, errb bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errb)
		root.SetArgs(args)
		err := root.ExecuteContext(parent)
		var ee *ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("want an exit error, got %v (stdout %s)", err, out.String())
		}
		var res map[string]any
		if jerr := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &res); jerr != nil {
			t.Fatalf("stdout %q: %v", out.String(), jerr)
		}
		return res["error"].(map[string]any), ee.Code
	}
	for _, args := range [][]string{
		{"archive", "pack", "--all", "--lock-wait", "15s", "--json"},
		{"archive", "recover", "--lock-wait", "15s", "--json"},
	} {
		p.holdArchiveLock(func() {
			parent, stop := context.WithCancel(context.Background())
			time.AfterFunc(150*time.Millisecond, stop)
			e, exit := exec(parent, args...)
			if ds, _ := e["details"].([]any); len(ds) != 0 {
				t.Fatalf("%v: an interrupt carries a rule: %v", args, e)
			}
			if e["code"] != "conflict" || exit != 3 {
				t.Fatalf("%v: code %v exit %d, want conflict, 3", args, e["code"], exit)
			}
			if msg, _ := e["message"].(string); strings.Contains(msg, "locked by another process") || !strings.Contains(msg, "interrupted") {
				t.Fatalf("%v: message %q", args, msg)
			}
			e, exit = exec(context.Background(), append(args[:len(args):len(args)], "--lock-wait", "100ms")...)
			ds, _ := e["details"].([]any)
			if exit != 3 || len(ds) != 1 || ds[0].(map[string]any)["rule"] != "archive_locked" {
				t.Fatalf("%v: expiry %v exit %d", args, e, exit)
			}
		})
	}
}
