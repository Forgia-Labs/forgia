package records

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// TestRecordsHelperProcess is the child of the cross-process race tests: it
// waits for the go file, runs one operation and prints one result line.
func TestRecordsHelperProcess(t *testing.T) {
	mode := os.Getenv("FORGIA_REC_MODE")
	if mode == "" {
		return
	}
	root := os.Getenv("FORGIA_REC_ROOT")
	for i := 0; i < 20000; i++ {
		if _, err := os.Stat(os.Getenv("FORGIA_REC_GO")); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	fail := func(err error) {
		fmt.Printf("ERR code=%s rules=%s\n", vault.CodeOf(err), strings.Join(ruleIDs(err), ","))
		os.Exit(0)
	}
	s, err := vault.OpenStore(root)
	if err != nil {
		fail(err)
	}
	sc, err := NewSchemas(forgia.SchemasFS())
	if err != nil {
		fail(err)
	}
	cv, err := contract.NewValidator(forgia.SchemasFS())
	if err != nil {
		fail(err)
	}
	k := Kit{Env: contract.Env{Validator: cv, Derived: NewDerived(s, sc, nil)}, Schemas: sc}
	now := time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC)
	var res *Result
	err = s.WithLock(context.Background(), func(tx *vault.Tx) error {
		var e error
		switch mode {
		case "open":
			a := contract.Actor{Kind: "agent", Name: os.Getenv("FORGIA_REC_ACTOR")}
			res, e = Open(context.Background(), tx, k, OpenRequest{FD: testFD, SDD: sdd1, Attempt: os.Getenv("FORGIA_REC_ATTEMPT"),
				ContractRevision: os.Getenv("FORGIA_REC_REV"), Supersedes: os.Getenv("FORGIA_REC_SUPERSEDES"), Actor: a, Now: now})
		default:
			raw, rerr := os.ReadFile(os.Getenv("FORGIA_REC_PAYLOAD"))
			if rerr != nil {
				return rerr
			}
			req := PayloadRequest{FD: testFD, SDD: sdd1, Payload: raw, Now: now}
			switch mode {
			case "report":
				res, e = Report(context.Background(), tx, k, req)
			case "review":
				res, e = Review(context.Background(), tx, k, req)
			case "decide":
				res, e = Decide(context.Background(), tx, k, req)
			}
		}
		return e
	})
	if err != nil {
		fail(err)
	}
	fmt.Printf("OK written=%v\n", res.Written)
	os.Exit(0)
}

type child struct {
	cmd *exec.Cmd
	out *strings.Builder
}

func startChild(t *testing.T, root, goFile string, env ...string) *child {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRecordsHelperProcess$")
	cmd.Env = append(os.Environ(), append([]string{"FORGIA_REC_ROOT=" + root, "FORGIA_REC_GO=" + goFile}, env...)...)
	out := &strings.Builder{}
	cmd.Stdout = out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return &child{cmd, out}
}

func (c *child) result(t *testing.T) string {
	t.Helper()
	_ = c.cmd.Wait()
	lines := strings.Split(strings.TrimSpace(c.out.String()), "\n")
	return lines[len(lines)-1]
}

// race runs two children against the same world and returns both result lines.
func (w *world) race(t *testing.T, a, b []string) (string, string) {
	t.Helper()
	goFile := filepath.Join(t.TempDir(), "go")
	ca := startChild(t, w.root, goFile, a...)
	cb := startChild(t, w.root, goFile, b...)
	must(t, os.WriteFile(goFile, nil, 0o644))
	return ca.result(t), cb.result(t)
}

func writePayload(t *testing.T, p obj) string {
	f := filepath.Join(t.TempDir(), "payload.json")
	must(t, os.WriteFile(f, mustMarshal(t, p), 0o644))
	return f
}

func (w *world) raceWorld(t *testing.T) *world {
	w.setup()
	w.updateSDD(sdd1, func(d obj) { d["limits"] = obj{"max_attempts": 20} })
	w.readySDD(sdd1)
	return w
}

func (w *world) assertValid(t *testing.T) {
	t.Helper()
	is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	if err != nil || contract.HasErrors(is) {
		t.Fatalf("invalid state: %v %+v", err, is)
	}
	st, err := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
	must(t, err)
	und := 0
	for _, a := range st.Attempts {
		if a.Decision == nil {
			und++
		}
	}
	if und > 1 {
		t.Fatalf("%d undecided attempts", und)
	}
}

const raceIterations = 25

func TestRaceTwoOpensDifferentIDs(t *testing.T) {
	var w *world
	prev := ""
	for n := 0; n < raceIterations; n++ {
		if n%15 == 0 { // max_attempts is at most 20: continue in a fresh world
			w, prev = newWorld(t).raceWorld(t), ""
		}
		rev := w.contractRev(sdd1)
		ida, idb := fmt.Sprintf("x%02da", n), fmt.Sprintf("x%02db", n)
		env := func(id string) []string {
			return []string{"FORGIA_REC_MODE=open", "FORGIA_REC_ATTEMPT=" + id, "FORGIA_REC_REV=" + rev, "FORGIA_REC_SUPERSEDES=" + prev, "FORGIA_REC_ACTOR=builder"}
		}
		ra, rb := w.race(t, env(ida), env(idb))
		wins := 0
		for _, r := range []string{ra, rb} {
			switch {
			case strings.HasPrefix(r, "OK written=true"):
				wins++
			case strings.HasPrefix(r, "ERR code=precondition_failed") && strings.Contains(r, RuleAttemptUndecided):
			default:
				t.Fatalf("iteration %d: unexpected result %q", n, r)
			}
		}
		if wins != 1 {
			t.Fatalf("iteration %d: %d winners (%q, %q)", n, wins, ra, rb)
		}
		w.assertValid(t)
		winner := ida
		if !strings.HasPrefix(ra, "OK") {
			winner = idb
		}
		_, err := w.decide(decisionFor(winner, "rejected", "next round", 0, lead))
		must(t, err)
		prev = winner
	}
}

func TestRaceSameIDIdenticalPayload(t *testing.T) {
	var w *world
	prev := ""
	for n := 0; n < raceIterations; n++ {
		if n%15 == 0 { // max_attempts is at most 20: continue in a fresh world
			w, prev = newWorld(t).raceWorld(t), ""
		}
		rev := w.contractRev(sdd1)
		id := fmt.Sprintf("y%02d", n)
		env := []string{"FORGIA_REC_MODE=open", "FORGIA_REC_ATTEMPT=" + id, "FORGIA_REC_REV=" + rev, "FORGIA_REC_SUPERSEDES=" + prev, "FORGIA_REC_ACTOR=builder"}
		ra, rb := w.race(t, env, env)
		got := []string{ra, rb}
		sort.Strings(got)
		if got[0] != "OK written=false" || got[1] != "OK written=true" {
			t.Fatalf("iteration %d: %q", n, got)
		}
		w.assertValid(t)
		_, err := w.decide(decisionFor(id, "rejected", "next round", 0, lead))
		must(t, err)
		prev = id
	}
}

func TestRaceSameIDDifferentPayload(t *testing.T) {
	var w *world
	prev := ""
	for n := 0; n < raceIterations; n++ {
		if n%15 == 0 { // max_attempts is at most 20: continue in a fresh world
			w, prev = newWorld(t).raceWorld(t), ""
		}
		rev := w.contractRev(sdd1)
		id := fmt.Sprintf("z%02d", n)
		env := func(actor string) []string {
			return []string{"FORGIA_REC_MODE=open", "FORGIA_REC_ATTEMPT=" + id, "FORGIA_REC_REV=" + rev, "FORGIA_REC_SUPERSEDES=" + prev, "FORGIA_REC_ACTOR=" + actor}
		}
		ra, rb := w.race(t, env("builder-a"), env("builder-b"))
		wins, conflicts := 0, 0
		for _, r := range []string{ra, rb} {
			switch {
			case r == "OK written=true":
				wins++
			case strings.HasPrefix(r, "ERR code=conflict"):
				conflicts++
			}
		}
		if wins != 1 || conflicts != 1 {
			t.Fatalf("iteration %d: %q %q", n, ra, rb)
		}
		w.assertValid(t)
		_, err := w.decide(decisionFor(id, "rejected", "next round", 0, lead))
		must(t, err)
		prev = id
	}
}

func TestRaceTwoReviewersOneRound(t *testing.T) {
	var w *world
	prev := ""
	for n := 0; n < raceIterations; n++ {
		if n%15 == 0 { // max_attempts is at most 20: continue in a fresh world
			w, prev = newWorld(t).raceWorld(t), ""
		}
		id := fmt.Sprintf("r%02d", n)
		_, err := w.open(id, prev)
		must(t, err)
		rp := w.reportPayload(id, "delivered")
		rr, err := w.report(rp)
		must(t, err)
		pa := w.reviewPayload(id, 1, "accept", rr.RecordSHA256, rp)
		pb := w.reviewPayload(id, 1, "accept", rr.RecordSHA256, rp)
		pa["actor"] = actorMap(contract.Actor{Kind: "agent", Name: "reviewer-a"})
		pb["actor"] = actorMap(contract.Actor{Kind: "agent", Name: "reviewer-b"})
		fa, fb := writePayload(t, pa), writePayload(t, pb)
		ra, rb := w.race(t, []string{"FORGIA_REC_MODE=review", "FORGIA_REC_PAYLOAD=" + fa}, []string{"FORGIA_REC_MODE=review", "FORGIA_REC_PAYLOAD=" + fb})
		wins, conflicts := 0, 0
		for _, r := range []string{ra, rb} {
			switch {
			case r == "OK written=true":
				wins++
			case strings.HasPrefix(r, "ERR code=conflict"):
				conflicts++
			}
		}
		if wins != 1 || conflicts != 1 {
			t.Fatalf("iteration %d: %q %q", n, ra, rb)
		}
		w.assertValid(t)
		st, _ := loadSDD(context.Background(), w.s, w.sc, testFD, sdd1)
		if got := len(st.find(id).Reviews); got != 1 {
			t.Fatalf("%d reviews", got)
		}
		_, err = w.decide(decisionFor(id, "rejected", "next round", 1, lead))
		must(t, err)
		prev = id
	}
}

func TestRaceReportVersusReject(t *testing.T) {
	var w *world
	prev := ""
	outcomes := map[string]int{}
	for n := 0; n < raceIterations; n++ {
		if n%15 == 0 { // max_attempts is at most 20: continue in a fresh world
			w, prev = newWorld(t).raceWorld(t), ""
		}
		id := fmt.Sprintf("q%02d", n)
		_, err := w.open(id, prev)
		must(t, err)
		rep := writePayload(t, w.reportPayload(id, "delivered"))
		rej := writePayload(t, decisionFor(id, "rejected", "crashed executor", 0, lead))
		ra, rb := w.race(t, []string{"FORGIA_REC_MODE=report", "FORGIA_REC_PAYLOAD=" + rep}, []string{"FORGIA_REC_MODE=decide", "FORGIA_REC_PAYLOAD=" + rej})
		if rb != "OK written=true" {
			t.Fatalf("iteration %d: the rejection must always succeed: %q", n, rb)
		}
		switch {
		case ra == "OK written=true":
			outcomes["report first"]++
		case strings.HasPrefix(ra, "ERR code=precondition_failed") && strings.Contains(ra, RuleAttemptDecided):
			outcomes["reject first"]++
		default:
			t.Fatalf("iteration %d: %q", n, ra)
		}
		w.assertValid(t)
		prev = id
	}
	t.Logf("outcomes: %v", outcomes)
}
