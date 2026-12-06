package archive

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// The helper child of the cross-process race rows (C3). The parent starts the
// test binary with -test.run=^TestHelperChildC3$ and one environment variable
// per setting; the child waits for the barrier file, runs one operation and
// prints one RESULT line. Synchronization uses files only (no sleep is needed
// for correctness: the child polls with a yield).

const c3HelperEnv = "FORGIA_ARCHIVE_C3_HELPER"

// waitFile polls for a file (the barrier) for at most 60 s.
func waitFile(path string) bool {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return false
}

func touch(path string) {
	if err := os.WriteFile(path, []byte("1"), 0o644); err != nil {
		fmt.Println("RESULT ERR touch", err)
		os.Exit(3)
	}
}

func resultErr(err error) string {
	rule, _ := RuleOf(err)
	return fmt.Sprintf("ERR %s %s", vault.CodeOf(err), rule)
}

func TestHelperChildC3(t *testing.T) {
	mode := os.Getenv(c3HelperEnv)
	if mode == "" {
		t.Skip("helper child")
	}
	root := os.Getenv("HELPER_ROOT")
	s, err := vault.OpenStore(root)
	if err != nil {
		fmt.Println("RESULT ERR open", err)
		os.Exit(3)
	}
	defer s.Close()
	w := openWorld(t, s, root)
	k := w.k
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	if v := os.Getenv("HELPER_NOW"); v != "" {
		sec, _ := strconv.ParseInt(v, 10, 64)
		now = time.Unix(sec, 0).UTC()
	}

	// the loser deadline (started below, after the barrier): when the archive
	// lock was not taken within the given milliseconds, the call is cancelled
	// (the lock wait ends in conflict)
	cctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	acquired := make(chan struct{})
	var once sync.Once
	k.Trace = func(e Event) {
		if e.Op == "archive.begin" {
			once.Do(func() { close(acquired) })
		}
	}
	// a pause at one step point: announce it, then wait for the resume file
	if at := os.Getenv("HELPER_PAUSE_AT"); at != "" {
		paused, resume := os.Getenv("HELPER_PAUSED"), os.Getenv("HELPER_RESUME")
		var pausedOnce sync.Once
		k.Step = StepFunc(func(p string) error {
			if p == at {
				pausedOnce.Do(func() {
					touch(paused)
					if !waitFile(resume) {
						fmt.Println("RESULT ERR resume-timeout")
						os.Exit(4)
					}
				})
			}
			return nil
		})
	}
	if started := os.Getenv("HELPER_STARTED"); started != "" {
		touch(started)
	}
	if b := os.Getenv("HELPER_BARRIER"); b != "" && !waitFile(b) {
		fmt.Println("RESULT ERR barrier-timeout")
		os.Exit(4)
	}
	// the loser deadline starts after the barrier, so a slow child start
	// cannot cancel a would-be winner
	if ms, _ := strconv.Atoi(os.Getenv("HELPER_LOSER_MS")); ms > 0 {
		go func() {
			select {
			case <-acquired:
			case <-time.After(time.Duration(ms) * time.Millisecond):
				cancel()
			}
		}()
	}

	switch mode {
	case "pack":
		res, err := Pack(cctx, s, k, PackRequest{Identities: strings.Split(os.Getenv("HELPER_IDS"), ","), Prune: os.Getenv("HELPER_PRUNE") == "1", Now: now})
		if err != nil {
			fmt.Println("RESULT", resultErr(err))
			return
		}
		fmt.Printf("RESULT OK written=%v state=%s\n", res.Written, res.State)
	case "recover":
		rep, err := Recover(cctx, s, k, RecoverRequest{Now: now})
		if err != nil {
			fmt.Println("RESULT", resultErr(err))
			return
		}
		fmt.Printf("RESULT OK journals=%d orphans=%d\n", len(rep.Journals), len(rep.Orphans))
	case "verify":
		rep, err := Verify(cctx, s, k, VerifyRequest{Deep: true})
		if err != nil {
			fmt.Println("RESULT", resultErr(err))
			return
		}
		fmt.Printf("RESULT OK verified=%v issues=%d\n", rep.Verified, len(rep.Issues))
	case "vaultwrite":
		rel := os.Getenv("HELPER_FILE")
		err := s.WithLock(cctx, func(tx *vault.Tx) error {
			_, err := tx.Create(cctx, rel, []byte("written while a pack is building\n"))
			return err
		})
		if err != nil {
			fmt.Println("RESULT", resultErr(err))
			return
		}
		fmt.Println("RESULT OK written")
	default:
		fmt.Println("RESULT ERR unknown-mode")
		os.Exit(3)
	}
}
