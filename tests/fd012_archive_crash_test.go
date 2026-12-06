//go:build unix

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Crash hook rows of FD-012 SDD-006: a binary built with -tags fd012crash dies
// by SIGKILL at a named step point and leaves the journal state of the 005B
// step table; the shipped binaries contain neither the hook nor its variable.

const crashVar = "FORGIA_TEST_CRASH_AT"

// goTool is the go command of the toolchain that runs the test: the one of
// runtime.GOROOT() when it exists (never the one first on PATH, which may be
// another version), else the go on PATH (under -trimpath GOROOT is empty). The
// test fails when neither exists.
func goTool(t *testing.T) string {
	t.Helper()
	if root := runtime.GOROOT(); root != "" {
		p := filepath.Join(root, "bin", "go")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	p, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("no go command: runtime.GOROOT() has no bin/go and go is not on PATH: %v", err)
	}
	return p
}

// buildForgia builds ./cmd/forgia with the given flags into a temporary
// directory of the calling test (removed by the testing package).
func buildForgia(t *testing.T, args ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "forgia")
	cmd := exec.Command(goTool(t), append(append([]string{"build"}, args...), "-o", out, "./cmd/forgia")...)
	cmd.Dir = findProjectRoot()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %v: %v\n%s", args, err, b)
	}
	return out
}

func crashBinary(t *testing.T) string { return buildForgia(t, "-tags", "fd012crash") }
func shippedBinary(t *testing.T) string {
	return buildForgia(t)
}
func releaseBinary(t *testing.T) string {
	return buildForgia(t, "-ldflags", "-X github.com/forgia-labs/forgia/cmd/forgia/cmd.Version=v0.0.0-test")
}

// run executes bin in dir with env and returns the exit code (-9 for SIGKILL).
func runWith(t *testing.T, bin string, env []string, dir string, args ...string) (stdout string, code int, signal syscall.Signal) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Env = dir, env
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %v: %v", args, err)
		}
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return so.String(), -1, ws.Signal()
		}
		return so.String(), ee.ExitCode(), 0
	}
	return so.String(), 0, 0
}

// crashProject is an initialized project with closed legacy FDs; FD-001 has a
// legacy SDD so that its prune has more than one file to remove.
func crashProject(t *testing.T, env []string, fds ...string) string {
	t.Helper()
	dir := t.TempDir()
	// init may look for optional tools (bd); give it an empty PATH so that the
	// sentinels of env only watch the archive commands.
	initEnv := []string{"PATH=" + t.TempDir(), "HOME=" + t.TempDir()}
	if r := runBin(t, initEnv, dir, "", "init"); r.code != 0 {
		t.Fatalf("init: %d %s %s", r.code, r.stdout, r.stderr)
	}
	for _, id := range fds {
		writeFile(t, filepath.Join(dir, ".forgia", "fd", id+".md"), "---\nid: "+id+"\ntitle: Legacy "+id+"\nstatus: closed\n---\n\nBody of "+id+".\n")
		if err := os.MkdirAll(filepath.Join(dir, ".forgia", "sdd", id), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, ".forgia", "sdd", id, "SDD-001.md"), "---\nid: SDD-001\ntitle: Task\nstatus: done\n---\n\nTask.\n")
	}
	return dir
}

// journalStates returns the state of every journal of dir.
func journalStates(t *testing.T, dir string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, ".forgia", "archive", "journal", "*.json"))
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var j struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(b, &j); err != nil {
			t.Fatal(err)
		}
		out = append(out, j.State)
	}
	return out
}

func activeFiles(dir, id string) int {
	n := 0
	for _, p := range []string{filepath.Join(dir, ".forgia", "fd", id+".md"), filepath.Join(dir, ".forgia", "sdd", id, "SDD-001.md")} {
		if _, err := os.Stat(p); err == nil {
			n++
		}
	}
	return n
}

func TestFD012CrashHookKillsAtTheNamedPoint(t *testing.T) {
	bin := crashBinary(t)
	for _, c := range []struct {
		point, state string
		active       int // active files left of FD-001 (-1: not checked)
	}{
		{"pack.plan.after_journal", "planned", 2},
		{"pack.built.after_journal", "built", 2},
		{"pack.published.after_journal", "published", 2},
		{"pack.committed.after_journal", "committed", 2},
		{"pack.prune.after_file:1", "committed", 1},
	} {
		t.Run(c.point, func(t *testing.T) {
			env, marker := sentinelEnv(t)
			dir := crashProject(t, env, "FD-001")
			_, code, sig := runWith(t, bin, append(env, crashVar+"="+c.point), dir, "archive", "pack", "legacy-fd:FD-001", "--prune", "--json")
			if sig != syscall.SIGKILL || code != -1 {
				t.Fatalf("exit %d signal %v, want SIGKILL", code, sig)
			}
			if got := journalStates(t, dir); len(got) != 1 || got[0] != c.state {
				t.Fatalf("journal states %v, want [%s]", got, c.state)
			}
			if got := activeFiles(dir, "FD-001"); got != c.active {
				t.Fatalf("%d active files, want %d", got, c.active)
			}
			// the shipped recovery finishes it, from a process without the hook
			if r := runBin(t, env, dir, "", "archive", "recover", "--json"); r.code != 0 {
				t.Fatalf("recover: %d %s", r.code, r.stdout)
			}
			if got := journalStates(t, dir); len(got) != 1 || (got[0] != "done" && got[0] != "aborted") {
				t.Fatalf("after recover: %v", got)
			}
			assertNoSentinelCalls(t, marker)
		})
	}
}

func TestFD012CrashHookKillsARepack(t *testing.T) {
	env, marker := sentinelEnv(t)
	dir := crashProject(t, env, "FD-001", "FD-002")
	for _, id := range []string{"FD-001", "FD-002"} {
		if r := runBin(t, env, dir, "", "archive", "pack", "legacy-fd:"+id, "--json"); r.code != 0 {
			t.Fatalf("pack %s: %d %s", id, r.code, r.stdout)
		}
	}
	_, code, sig := runWith(t, crashBinary(t), append(env, crashVar+"=repack.retire.after_index_move:1"), dir, "archive", "repack", "--all", "--json")
	if sig != syscall.SIGKILL || code != -1 {
		t.Fatalf("exit %d signal %v", code, sig)
	}
	states := journalStates(t, dir)
	if len(states) != 3 || !slices.Contains(states, "retiring") {
		t.Fatalf("journal states %v, want the repack in retiring", states)
	}
	if r := runBin(t, env, dir, "", "archive", "recover", "--json"); r.code != 0 {
		t.Fatalf("recover: %d %s", r.code, r.stdout)
	}
	if r := runBin(t, env, dir, "", "archive", "verify", "--deep", "--json"); r.code != 0 {
		t.Fatalf("verify: %d %s", r.code, r.stdout)
	}
	assertNoSentinelCalls(t, marker)
}

func TestFD012CrashHookNeverMatchesUnknownPointsOrCounts(t *testing.T) {
	bin := crashBinary(t)
	for _, point := range []string{"pack.nope.after_x", "pack.published.after_journal:2", "pack.plan.after_journal:0", "pack.plan.after_journal:x", "", "PACK.PLAN.AFTER_JOURNAL"} {
		t.Run("point="+point, func(t *testing.T) {
			env, _ := sentinelEnv(t)
			dir := crashProject(t, env, "FD-001")
			_, code, sig := runWith(t, bin, append(env, crashVar+"="+point), dir, "archive", "pack", "legacy-fd:FD-001", "--prune", "--json")
			if sig != 0 || code != 0 {
				t.Fatalf("exit %d signal %v: the hook must not match", code, sig)
			}
			if got := journalStates(t, dir); len(got) != 1 || got[0] != "done" {
				t.Fatalf("journal states %v", got)
			}
		})
	}
}

func stringsOf(t *testing.T, bin string) string {
	t.Helper()
	if p, err := exec.LookPath("strings"); err == nil {
		out, err := exec.Command(p, "-a", bin).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	b, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func symbolsOf(t *testing.T, bin string) string {
	t.Helper()
	out, err := exec.Command(goTool(t), "tool", "nm", bin).Output()
	if err != nil {
		t.Fatalf("go tool nm: %v", err)
	}
	return string(out)
}

func TestFD012ShippedBinariesHaveNoCrashHook(t *testing.T) {
	// positive control: the tagged binary has both
	crash := crashBinary(t)
	if !strings.Contains(stringsOf(t, crash), crashVar) || !strings.Contains(symbolsOf(t, crash), "archiveStepHook.func1") {
		t.Fatal("the tagged binary does not contain the hook; the check below proves nothing")
	}
	for name, bin := range map[string]string{"go build ./cmd/forgia": shippedBinary(t), "release ldflags build": releaseBinary(t)} {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(stringsOf(t, bin), crashVar) {
				t.Fatalf("strings finds %s", crashVar)
			}
			nm := symbolsOf(t, bin)
			if strings.Contains(nm, crashVar) || strings.Contains(nm, "archiveStepHook.func") || strings.Contains(nm, "archive_crashhook") {
				t.Fatal("go tool nm finds the crash hook")
			}
			// and the variable changes nothing
			env, marker := sentinelEnv(t)
			dir := crashProject(t, env, "FD-001")
			_, code, sig := runWith(t, bin, append(env, crashVar+"=pack.plan.after_journal"), dir, "archive", "pack", "legacy-fd:FD-001", "--prune", "--json")
			if sig != 0 || code != 0 {
				t.Fatalf("exit %d signal %v", code, sig)
			}
			if got := journalStates(t, dir); len(got) != 1 || got[0] != "done" {
				t.Fatalf("journal states %v", got)
			}
			assertNoSentinelCalls(t, marker)
		})
	}
}
