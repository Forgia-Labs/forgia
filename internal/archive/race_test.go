package archive

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Cross-process race rows (C3): helper children (helper_child_test.go),
// 25 iterations each (2 under -short), file-barrier synchronization, the
// loser of a lock race gets a 1 s deadline (HELPER_LOSER_MS).

func raceIterations() int {
	if testing.Short() {
		return 2
	}
	return 25
}

type raceChild struct {
	cmd *exec.Cmd
	out *bytes.Buffer
}

func startChild(t *testing.T, env map[string]string) *raceChild {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperChildC3$", "-test.v")
	cmd.Env = append(os.Environ(), c3HelperEnv+"="+env["mode"])
	for k, v := range env {
		if k != "mode" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &raceChild{cmd: cmd, out: &out}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return c
}

// result waits for the child and returns its RESULT line.
func (c *raceChild) result(t *testing.T) string {
	t.Helper()
	if err := c.cmd.Wait(); err != nil {
		t.Fatalf("child: %v\n%s", err, c.out)
	}
	for _, l := range strings.Split(c.out.String(), "\n") {
		if rest, ok := strings.CutPrefix(l, "RESULT "); ok {
			return rest
		}
	}
	t.Fatalf("child printed no result:\n%s", c.out)
	return ""
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", path)
}

func buildRace(m *world) {
	m.legacyFD("FD-0001", "closed", "done")
}

func raceWorld(t *testing.T) *world { return crashBase(t, "race/legacy", buildRace) }

func childEnv(w *world, mode string, extra map[string]string) map[string]string {
	env := map[string]string{"mode": mode, "HELPER_ROOT": w.root}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

func TestRaceTwoPackProcessesForOneItem(t *testing.T) {
	t.Parallel()
	for i := 0; i < raceIterations(); i++ {
		w := raceWorld(t)
		dir := t.TempDir()
		barrier := filepath.Join(dir, "go")
		env := map[string]string{"HELPER_IDS": lgRef("FD-0001"), "HELPER_PRUNE": "0", "HELPER_BARRIER": barrier, "HELPER_LOSER_MS": "1000"}
		// each child touches its own started file before it waits for the barrier;
		// the parent writes the barrier only when both are waiting
		startedA, startedB := filepath.Join(dir, "started-a"), filepath.Join(dir, "started-b")
		envA, envB := map[string]string{"HELPER_STARTED": startedA}, map[string]string{"HELPER_STARTED": startedB}
		for k, v := range env {
			envA[k], envB[k] = v, v
		}
		a := startChild(t, childEnv(w, "pack", envA))
		b := startChild(t, childEnv(w, "pack", envB))
		waitForFile(t, startedA)
		waitForFile(t, startedB)
		if err := os.WriteFile(barrier, []byte("go"), 0o644); err != nil {
			t.Fatal(err)
		}
		results := []string{a.result(t), b.result(t)}
		winners, others := 0, 0
		for _, r := range results {
			switch {
			case r == "OK written=true state=done":
				winners++
			case r == "OK written=false state=" || strings.HasPrefix(r, "ERR conflict"):
				others++
			default:
				t.Fatalf("iteration %d: result %q (%v)", i, r, results)
			}
		}
		if winners != 1 || others != 1 {
			t.Fatalf("iteration %d: %d winners, %d others: %v", i, winners, others, results)
		}
		if len(w.packNames()) != 1 || len(w.indexNames()) != 1 {
			t.Fatalf("iteration %d: packs %v indexes %v", i, w.packNames(), w.indexNames())
		}
		if items := w.catalogItems(legacyID("FD-0001")); len(items) != 1 {
			t.Fatalf("iteration %d: %d catalog items", i, len(items))
		}
		js := w.journals()
		if len(js) != 1 || js[0].Journal == nil || js[0].Journal.State != "done" {
			t.Fatalf("iteration %d: journals %v", i, w.journalStates())
		}
		w.verifyClean(true)
		w.mustResolve("legacy-fd:FD-0001@" + js[0].Journal.Items[0].ItemRevision)
	}
}

func TestRacePackPausedWhileRecoverAndAVaultWriteRun(t *testing.T) {
	t.Parallel()
	for i := 0; i < raceIterations(); i++ {
		w := raceWorld(t)
		dir := t.TempDir()
		paused, resume, started := filepath.Join(dir, "paused"), filepath.Join(dir, "resume"), filepath.Join(dir, "recover-started")
		pk := startChild(t, childEnv(w, "pack", map[string]string{"HELPER_IDS": lgRef("FD-0001"), "HELPER_PRUNE": "1",
			"HELPER_PAUSE_AT": "pack.build.after_pack", "HELPER_PAUSED": paused, "HELPER_RESUME": resume}))
		waitForFile(t, paused)
		// the pack is built and paused: a recover waits for the archive lock; a
		// third process writes to the vault, whose lock is free during build
		even := i%2 == 0
		renv := map[string]string{"HELPER_STARTED": started}
		if even {
			renv["HELPER_LOSER_MS"] = "1000"
		}
		rc := startChild(t, childEnv(w, "recover", renv))
		vw := startChild(t, childEnv(w, "vaultwrite", map[string]string{"HELPER_FILE": fmt.Sprintf("notes-%02d.md", i)}))
		if r := vw.result(t); r != "OK written" {
			t.Fatalf("iteration %d: the vault write during build: %q", i, r)
		}
		var rres string
		if even {
			rres = rc.result(t) // the loser deadline: conflict after 1 s, the pack is still paused
		} else {
			waitForFile(t, started)
		}
		if err := os.WriteFile(resume, []byte("go"), 0o644); err != nil {
			t.Fatal(err)
		}
		if r := pk.result(t); r != "OK written=true state=done" {
			t.Fatalf("iteration %d: pack %q", i, r)
		}
		if !even {
			rres = rc.result(t)
		}
		switch {
		case strings.HasPrefix(rres, "ERR conflict"), rres == "OK journals=0 orphans=0":
		default:
			t.Fatalf("iteration %d: recover %q", i, rres)
		}
		if even && !strings.HasPrefix(rres, "ERR conflict") {
			t.Fatalf("iteration %d: recover with a 1 s deadline during a paused pack: %q", i, rres)
		}
		if !fileExists(w.abs(fmt.Sprintf("notes-%02d.md", i))) {
			t.Fatalf("iteration %d: the vault write is missing", i)
		}
		js := w.journals()
		if len(js) != 1 || js[0].Journal.State != "done" {
			t.Fatalf("iteration %d: journals %v", i, w.journalStates())
		}
		w.assertClean()
		w.verifyClean(true)
		w.mustResolve("legacy-fd:FD-0001@" + js[0].Journal.Items[0].ItemRevision)
		if fileExists(w.abs(".forgia/fd/FD-0001.md")) {
			t.Fatalf("iteration %d: the prune did not run", i)
		}
	}
}

func TestRaceTwoRecoverProcessesAfterACrashedPack(t *testing.T) {
	t.Parallel()
	for i := 0; i < raceIterations(); i++ {
		w := raceWorld(t)
		w.crashedAt("pack.published.after_journal", 1, true, lgRef("FD-0001"))
		dir := t.TempDir()
		barrier := filepath.Join(dir, "go")
		startedA, startedB := filepath.Join(dir, "started-a"), filepath.Join(dir, "started-b")
		a := startChild(t, childEnv(w, "recover", map[string]string{"HELPER_BARRIER": barrier, "HELPER_STARTED": startedA}))
		b := startChild(t, childEnv(w, "recover", map[string]string{"HELPER_BARRIER": barrier, "HELPER_STARTED": startedB}))
		waitForFile(t, startedA)
		waitForFile(t, startedB)
		if err := os.WriteFile(barrier, []byte("go"), 0o644); err != nil {
			t.Fatal(err)
		}
		results := []string{a.result(t), b.result(t)}
		worked, idle := 0, 0
		for _, r := range results {
			switch {
			case strings.HasPrefix(r, "OK journals=1 "):
				worked++
			case r == "OK journals=0 orphans=0":
				idle++
			default:
				t.Fatalf("iteration %d: %q (%v)", i, r, results)
			}
		}
		if worked != 1 || idle != 1 {
			t.Fatalf("iteration %d: %v", i, results)
		}
		js := w.journals()
		if len(js) != 1 || js[0].Journal.State != "done" {
			t.Fatalf("iteration %d: journals %v", i, w.journalStates())
		}
		w.assertClean()
		w.verifyClean(true)
		w.mustResolve("legacy-fd:FD-0001@" + js[0].Journal.Items[0].ItemRevision)
	}
}

func TestRaceRecoverVersusVerifySerializeOnTheArchiveLock(t *testing.T) {
	t.Parallel()
	for i := 0; i < raceIterations(); i++ {
		w := raceWorld(t)
		w.crashedAt("pack.published.after_journal", 1, true, lgRef("FD-0001"))
		dir := t.TempDir()
		paused, resume, started := filepath.Join(dir, "paused"), filepath.Join(dir, "resume"), filepath.Join(dir, "verify-started")
		rc := startChild(t, childEnv(w, "recover", map[string]string{"HELPER_PAUSE_AT": "recover.after_action", "HELPER_PAUSED": paused, "HELPER_RESUME": resume}))
		waitForFile(t, paused)
		even := i%2 == 0
		venv := map[string]string{"HELPER_STARTED": started}
		if even {
			venv["HELPER_LOSER_MS"] = "1000"
		}
		vf := startChild(t, childEnv(w, "verify", venv))
		var vres string
		if even {
			vres = vf.result(t)
			if !strings.HasPrefix(vres, "ERR conflict") {
				t.Fatalf("iteration %d: verify during a recovery with a 1 s deadline: %q", i, vres)
			}
		} else {
			waitForFile(t, started)
		}
		if err := os.WriteFile(resume, []byte("go"), 0o644); err != nil {
			t.Fatal(err)
		}
		if r := rc.result(t); !strings.HasPrefix(r, "OK journals=1 ") {
			t.Fatalf("iteration %d: recover %q", i, r)
		}
		if !even {
			// the verify waited for the lock: it never saw the transient state
			if vres = vf.result(t); !strings.HasPrefix(vres, "OK verified=true ") {
				t.Fatalf("iteration %d: verify after the recovery: %q", i, vres)
			}
		}
		w.assertClean()
		w.verifyClean(true)
	}
}
