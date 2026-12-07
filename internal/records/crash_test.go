package records

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

var errCrash = errors.New("injected crash")

// faultPlan records every fault point and fails at the failAt-th (1-based; 0
// only records).
type faultPlan struct {
	failAt int
	count  int
	points []string
}

func (f *faultPlan) hook(point string) error {
	f.count++
	f.points = append(f.points, point)
	if f.count == f.failAt {
		return errCrash
	}
	return nil
}

func (w *world) hookedLock(f *faultPlan, fn func(tx *vault.Tx) error) error {
	return w.s.WithFaultHook(f.hook).WithLock(context.Background(), fn)
}

func (w *world) openHooked(f *faultPlan, attempt, supersedes, rev string) (*Result, error) {
	var res *Result
	err := w.hookedLock(f, func(tx *vault.Tx) error {
		var err error
		res, err = Open(context.Background(), tx, w.k, OpenRequest{FD: testFD, SDD: sdd1, Attempt: attempt, ContractRevision: rev,
			Supersedes: supersedes, Actor: executor, Now: w.now()})
		return err
	})
	return res, err
}

func (w *world) payloadHooked(f *faultPlan, fn func(context.Context, *vault.Tx, Kit, PayloadRequest) (*Result, error), p obj) (*Result, error) {
	var res *Result
	err := w.hookedLock(f, func(tx *vault.Tx) error {
		var err error
		res, err = fn(context.Background(), tx, w.k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: mustMarshal(w.t, p), Now: w.now()})
		return err
	})
	return res, err
}

func (w *world) repair() map[string]any {
	w.t.Helper()
	var out map[string]any
	w.must(w.lock(func(tx *vault.Tx) error {
		var err error
		out, err = RepairAttempts(context.Background(), tx, w.k, testFD, sdd1)
		return err
	}))
	return out
}

// files lists every regular file below the SDD directory with its digest, with
// times normalized; .tmp-* files are skipped unless withTemps.
func (w *world) files(withTemps bool) map[string]string {
	w.t.Helper()
	out := map[string]string{}
	root := filepath.Join(w.root, ".forgia", "fd", testFD)
	must(w.t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(w.root, p)
		rel = filepath.ToSlash(rel)
		if !withTemps && strings.Contains(filepath.Base(rel), ".tmp-") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		norm := timeRe.ReplaceAllString(string(b), "T")
		out[rel] = vault.Revision([]byte(norm))
		return nil
	}))
	return out
}

func sameFiles(t *testing.T, got, want map[string]string, what string) {
	t.Helper()
	var keys []string
	seen := map[string]bool{}
	for k := range got {
		seen[k] = true
	}
	for k := range want {
		seen[k] = true
	}
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if got[k] != want[k] {
			t.Errorf("%s: %s differs (got %q want %q)", what, k, got[k], want[k])
		}
	}
}

func (w *world) hasTemps() bool {
	for rel := range w.files(true) {
		if strings.Contains(filepath.Base(rel), ".tmp-") {
			return true
		}
	}
	return false
}

// openScenario builds a world and returns it plus the preparation of attempt
// `attempt` (supersedes the previous when second).
type openScenario struct {
	name    string
	prepare func(w *world) (attempt, supersedes string)
}

var openScenarios = []openScenario{
	{"first attempt", func(w *world) (string, string) { return "a-1", "" }},
	{"second attempt", func(w *world) (string, string) { w.rejectFlow("a-0", ""); return "a-1", "a-0" }},
}

func TestOpenCrashAtEveryFaultPoint(t *testing.T) {
	runs := 0
	for _, sc := range openScenarios {
		// recording pass
		rec := newWorld(t)
		rec.setup()
		attempt, sup := sc.prepare(rec)
		plan := &faultPlan{}
		if _, err := rec.openHooked(plan, attempt, sup, rec.contractRev(sdd1)); err != nil {
			t.Fatal(err)
		}
		points := plan.points
		t.Logf("%s: %d fault points: %v", sc.name, len(points), points)
		// the uninterrupted reference
		ref := newWorld(t)
		ref.setup()
		ra, rs := sc.prepare(ref)
		if _, err := ref.open(ra, rs); err != nil {
			t.Fatal(err)
		}
		refAll := ref.files(false)
		// creates in order: 4 copies, bundle, attempt.json, then WORKLOG.md (create or replace)
		var creates []int
		for i, p := range points {
			if p == "create.after_link" || p == "replace.after_rename" {
				creates = append(creates, i+1)
			}
		}
		commitIdx := creates[len(creates)-2] // attempt.json
		viewIdx := creates[len(creates)-1]   // WORKLOG.md

		for i := 1; i <= len(points); i++ {
			i := i
			t.Run(fmt.Sprintf("%s/point %d %s retry", sc.name, i, points[i-1]), func(t *testing.T) {
				runs++
				refFiles := map[string]string{}
				for k, v := range refAll {
					refFiles[k] = v
				}
				w := newWorld(t)
				w.setup()
				a, s := sc.prepare(w)
				rev := w.contractRev(sdd1)
				f := &faultPlan{failAt: i}
				res, err := w.openHooked(f, a, s, rev)
				committed := i >= commitIdx
				if i == viewIdx {
					// the view is not part of the commit: the open succeeds with view_stale
					if err != nil || res == nil || !res.ViewStale || len(res.Warnings) == 0 {
						t.Fatalf("a crash at the view must not fail the open: %v %+v", err, res)
					}
				} else if !errors.Is(err, errCrash) {
					t.Fatalf("want the injected crash, got %v", err)
				}
				// reads: no attempt before O7, the attempt after
				l, lerr := List(context.Background(), w.s, w.k, testFD, sdd1)
				must(t, lerr)
				base := 0
				if s != "" {
					base = 1 // a-0 is committed and decided
				}
				present := len(l["attempts"].([]any)) - base
				if (present == 1) != committed {
					t.Errorf("committed=%v but %d attempts listed", committed, present)
				}
				if has, _ := w.d.AttemptsPresent(testFD, sdd1); has != (committed || base > 0) {
					t.Errorf("AttemptsPresent %v", has)
				}
				if und, _ := w.d.UndecidedAttempt(testFD, sdd1); und != committed {
					t.Errorf("UndecidedAttempt %v with committed=%v", und, committed)
				}
				incomplete := len(l["incomplete"].([]any))
				dirExists := fileExists(w.root, attemptDir(testFD, sdd1, a))
				if !committed && dirExists && incomplete != 1 {
					t.Errorf("a partial directory must be listed as incomplete, got %d", incomplete)
				}
				if committed && incomplete != 0 {
					t.Errorf("incomplete %d", incomplete)
				}
				if !committed {
					if _, err := Show(context.Background(), w.s, w.k, testFD, sdd1, a); dirExists && !hasRule(err, RuleAttemptIncomplete) {
						t.Errorf("show of an incomplete attempt: %v", err)
					}
				}
				// identical retry: ends byte-identical to an uninterrupted run except recorded_at
				res, err = w.openHooked(&faultPlan{}, a, s, rev)
				if err != nil {
					t.Fatalf("retry: %v", err)
				}
				if res.Written == committed {
					t.Errorf("written=%v with committed=%v", res.Written, committed)
				}
				// the identical retry does not repair the view: only a crash before the
				// view write leaves WORKLOG.md behind; a following render repairs it
				if committed && i < viewIdx {
					delete(refFiles, worklogPath(testFD, sdd1))
					got := w.files(false)
					delete(got, worklogPath(testFD, sdd1))
					sameFiles(t, got, refFiles, "after retry")
					must(t, w.lock(func(tx *vault.Tx) error {
						_, err := RenderWrite(context.Background(), tx, w.k, testFD, sdd1)
						return err
					}))
					refFiles = ref.files(false)
				} else {
					sameFiles(t, w.files(false), refFiles, "after retry")
				}
				w.repair()
				if w.hasTemps() {
					t.Error("a leftover survived the repair")
				}
				sameFiles(t, w.files(true), refFiles, "after repair")
				is, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
				if err != nil || contract.HasErrors(is) || len(is) != 0 {
					t.Errorf("verify: %v %+v", err, is)
				}
			})
			t.Run(fmt.Sprintf("%s/point %d %s change", sc.name, i, points[i-1]), func(t *testing.T) {
				runs++
				w := newWorld(t)
				w.setup()
				a, s := sc.prepare(w)
				rev := w.contractRev(sdd1)
				_, _ = w.openHooked(&faultPlan{failAt: i}, a, s, rev)
				committed := i >= commitIdx
				w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
				w.readySDD(sdd1)
				if committed {
					// a committed attempt: the identical retry returns the stored record
					res, err := w.openHooked(&faultPlan{}, a, s, rev)
					if err != nil || res.Written {
						t.Errorf("retry of a committed open after a contract change: %v %+v", err, res)
					}
					return
				}
				_, err := w.openHooked(&faultPlan{}, a, s, rev)
				if !hasRule(err, RuleContractRevisionStale) {
					t.Fatalf("retry after a contract change: %v", err)
				}
				// the directory is removed by the repair, the id is freed
				w.repair()
				if fileExists(w.root, attemptDir(testFD, sdd1, a)) {
					t.Error("the incomplete directory survived the repair")
				}
				// equal to a tree where the open never started (Forgia-created parents aside)
				never := newWorld(t)
				never.setup()
				na, ns := sc.prepare(never)
				_, _ = na, ns
				never.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." })
				never.readySDD(sdd1)
				sameFiles(t, w.files(true), never.files(true), "after repair")
				// the freed id can be used again with the new revision
				if _, err := w.open(a, s); err != nil {
					t.Errorf("the id is not free: %v", err)
				}
			})
		}
	}
	if runs < 24 {
		t.Fatalf("only %d crash runs", runs)
	}
}

func TestOpenCrashRepairWithUnexpectedFileKeepsUnknown(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.rejectFlow("a-0", "")
	_, err := w.openHooked(&faultPlan{failAt: 6}, "a-1", "a-0", w.contractRev(sdd1))
	if !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	// a record file without attempt.json and a stray file in contract/
	writeFile(t, w.root, w.attemptFile("a-1", "executor-report.json"), "{}")
	writeFile(t, w.root, w.attemptFile("a-1", "contract/notes.txt"), "keep me")
	committed := w.recordFilesDigest()
	out := w.repair()
	blockers := out["blockers"].([]any)
	if len(blockers) != 2 {
		t.Fatalf("blockers: %v", blockers)
	}
	if !fileExists(w.root, w.attemptFile("a-1", "executor-report.json")) || !fileExists(w.root, w.attemptFile("a-1", "contract/notes.txt")) {
		t.Error("an unknown file was removed")
	}
	if w.recordFilesDigest() != committed {
		t.Error("a committed record changed")
	}
	// known files and temps were removed, so a second run is a no-op
	after := treeDigest(t, w.root)
	out2 := w.repair()
	if len(out2["removed"].([]any)) != 0 || len(out2["blockers"].([]any)) != 2 || treeDigest(t, w.root) != after {
		t.Errorf("second run: %v", out2)
	}
	if ids := out["incomplete_before"].([]any); len(ids) != 1 || ids[0] != "a-1" {
		t.Errorf("%v", ids)
	}
}

func TestRepairCrashAtEveryRemovalPointConverges(t *testing.T) {
	build := func(t *testing.T) *world {
		w := newWorld(t)
		w.setup()
		w.rejectFlow("a-0", "")
		// an incomplete a-1 (all copies and the bundle, no attempt.json) and temp leftovers everywhere
		_, err := w.openHooked(&faultPlan{failAt: 7}, "a-1", "a-0", w.contractRev(sdd1))
		if !errors.Is(err, errCrash) {
			t.Fatalf("setup: %v", err)
		}
		writeFile(t, w.root, w.attemptFile("a-0", ".tmp-0000000000000001"), "x")
		writeFile(t, w.root, w.attemptFile("a-0", "contract/.tmp-0000000000000002"), "x")
		writeFile(t, w.root, sddDir(testFD, sdd1)+"/.tmp-0000000000000003", "x")
		writeFile(t, w.root, w.attemptFile("a-1", ".tmp-0000000000000004"), "x")
		writeFile(t, w.root, w.attemptFile("a-1", "contract/.tmp-0000000000000005"), "x")
		return w
	}
	rec := build(t)
	plan := &faultPlan{}
	must(t, rec.hookedLock(plan, func(tx *vault.Tx) error {
		_, err := RepairAttempts(context.Background(), tx, rec.k, testFD, sdd1)
		return err
	}))
	t.Logf("repair fault points: %v", plan.points)
	if len(plan.points) < 5 {
		t.Fatalf("expected at least 5 removal points, got %v", plan.points)
	}
	clean := rec.files(true)
	recordsDigest := rec.recordFilesDigest()
	for i := 1; i <= len(plan.points); i++ {
		t.Run(fmt.Sprintf("point %d %s", i, plan.points[i-1]), func(t *testing.T) {
			w := build(t)
			before := w.recordFilesDigest()
			err := w.hookedLock(&faultPlan{failAt: i}, func(tx *vault.Tx) error {
				_, err := RepairAttempts(context.Background(), tx, w.k, testFD, sdd1)
				return err
			})
			if !errors.Is(err, errCrash) {
				t.Fatalf("want crash, got %v", err)
			}
			if w.recordFilesDigest() != before {
				t.Error("a committed record changed during a crashed repair")
			}
			w.repair() // converges
			sameFiles(t, w.files(true), clean, "converged tree")
			if got := w.repair(); len(got["removed"].([]any)) != 0 || len(got["blockers"].([]any)) != 0 {
				t.Errorf("not a no-op: %v", got)
			}
			if w.recordFilesDigest() != recordsDigest || before != recordsDigest {
				t.Error("committed records differ")
			}
		})
	}
	// the repair removed the temp leftovers of the committed attempt without touching its records
	if rec.hasTemps() {
		t.Error("temps remain")
	}
}

// Report, review, decide and finalize crashed at create.after_link (the record
// is committed, a .tmp-* file stays) and at the view replace.
func TestRecordWritesCrashAfterLinkAndAtView(t *testing.T) {
	type step struct {
		name string
		run  func(w *world, f *faultPlan) (*Result, error)
		dir  func(w *world) string // directory holding the temp leftover
	}
	setup := func(w *world, upTo string) (rp obj, rr *Result, rv obj, dec *Result) {
		_, err := w.open("a-1", "")
		must(t, err)
		rp = w.reportPayload("a-1", "delivered")
		if upTo == "report" {
			return
		}
		rr, err = w.report(rp)
		must(t, err)
		rv = w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
		if upTo == "review" {
			return
		}
		_, err = w.review(rv)
		must(t, err)
		if upTo == "decide" {
			return
		}
		dec, err = w.decide(decisionFor("a-1", "accepted", "", 1, lead))
		must(t, err)
		return
	}
	kinds := []string{"report", "review", "decide", "finalize"}
	for _, kind := range kinds {
		for _, at := range []string{"create.after_link", "replace.after_rename"} {
			t.Run(kind+"/"+at, func(t *testing.T) {
				w := newWorld(t)
				w.setup()
				rp, rr, rv, dec := setup(w, kind)
				var op func(*faultPlan) (*Result, error)
				tmpDir := attemptDir(testFD, sdd1, "a-1")
				switch kind {
				case "report":
					op = func(f *faultPlan) (*Result, error) { return w.payloadHooked(f, Report, rp) }
				case "review":
					op = func(f *faultPlan) (*Result, error) { return w.payloadHooked(f, Review, rv) }
				case "decide":
					d := decisionFor("a-1", "accepted", "", 1, lead)
					op = func(f *faultPlan) (*Result, error) { return w.payloadHooked(f, Decide, d) }
				case "finalize":
					p := finalizationFor("a-1", dec.RecordSHA256, w.contractRev(sdd1))
					op = func(f *faultPlan) (*Result, error) { return w.payloadHooked(f, Finalize, p) }
					tmpDir = sddDir(testFD, sdd1)
				}
				_ = rr
				// recording pass in a twin world to find the index
				twin := newWorld(t)
				twin.setup()
				trp, trr, trv, tdec := setup(twin, kind)
				var topFn func(*faultPlan) (*Result, error)
				switch kind {
				case "report":
					topFn = func(f *faultPlan) (*Result, error) { return twin.payloadHooked(f, Report, trp) }
				case "review":
					topFn = func(f *faultPlan) (*Result, error) { return twin.payloadHooked(f, Review, trv) }
				case "decide":
					d := decisionFor("a-1", "accepted", "", 1, lead)
					topFn = func(f *faultPlan) (*Result, error) { return twin.payloadHooked(f, Decide, d) }
				case "finalize":
					p := finalizationFor("a-1", tdec.RecordSHA256, twin.contractRev(sdd1))
					topFn = func(f *faultPlan) (*Result, error) { return twin.payloadHooked(f, Finalize, p) }
				}
				_ = trr
				plan := &faultPlan{}
				if _, err := topFn(plan); err != nil {
					t.Fatal(err)
				}
				idx := 0
				for i, p := range plan.points {
					if p == at {
						idx = i + 1
					}
				}
				if idx == 0 {
					t.Fatalf("point %s not reported: %v", at, plan.points)
				}
				// the record (first create) is committed in both runs
				before := w.recordFilesDigest()
				res, err := op(&faultPlan{failAt: idx})
				if at == "create.after_link" && idx == 1 {
					if !errors.Is(err, errCrash) {
						t.Fatalf("want crash at the record, got %v", err)
					}
				} else if err != nil || !res.ViewStale || len(res.Warnings) == 0 {
					t.Fatalf("a view crash must not fail the write: %v %+v", err, res)
				}
				if w.recordFilesDigest() == before {
					t.Fatal("the record must be committed")
				}
				committedDigest := w.recordFilesDigest()
				// retry returns the stored record
				again, err := op(&faultPlan{})
				if err != nil || again.Written {
					t.Fatalf("retry: %v %+v", err, again)
				}
				if at == "create.after_link" && idx == 1 {
					// leftover reported and removed
					is, _ := Verify(context.Background(), w.s, w.k, testFD, sdd1)
					found := false
					for _, i := range is {
						if i.Rule == RuleTempLeftover && strings.HasPrefix(i.Path, tmpDir+"/") && i.Severity == contract.SeverityWarning {
							found = true
						}
					}
					if !found {
						t.Errorf("temp_leftover missing: %+v", is)
					}
					out := w.repair()
					if len(out["removed"].([]any)) != 1 {
						t.Errorf("removed %v", out["removed"])
					}
					if got := w.repair(); len(got["removed"].([]any)) != 0 {
						t.Errorf("second repair: %v", got)
					}
					if w.recordFilesDigest() != committedDigest {
						t.Error("repair touched a committed record")
					}
				}
				// the view is stale and repaired by the next render, or already consistent
				must(t, w.lock(func(tx *vault.Tx) error {
					_, err := RenderWrite(context.Background(), tx, w.k, testFD, sdd1)
					return err
				}))
				l, _ := List(context.Background(), w.s, w.k, testFD, sdd1)
				if l["view_stale"] != false || l["verified"] != true {
					t.Errorf("after render: %v %v", l["view_stale"], l["verified"])
				}
				if w.hasTemps() && at == "create.after_link" && idx == 1 {
					t.Error("leftover")
				}
			})
		}
	}
}

func TestRenderWriteCrashPoints(t *testing.T) {
	for _, at := range []string{"create.after_link", "replace.after_rename"} {
		t.Run(at, func(t *testing.T) {
			w := newWorld(t)
			w.setup()
			_, err := w.open("a-1", "")
			must(t, err)
			wl := filepath.Join(w.root, filepath.FromSlash(worklogPath(testFD, sdd1)))
			if at == "create.after_link" {
				must(t, os.Remove(wl))
			} else {
				must(t, os.WriteFile(wl, []byte("old\n"), 0o644))
			}
			f := &faultPlan{}
			f.failAt = 0
			// find the index of the point
			rec := &faultPlan{}
			twin := func() int {
				return 1 // RenderWrite reports exactly one point
			}()
			_ = rec
			f.failAt = twin
			err = w.hookedLock(f, func(tx *vault.Tx) error {
				_, err := RenderWrite(context.Background(), tx, w.k, testFD, sdd1)
				return err
			})
			if !errors.Is(err, errCrash) || len(f.points) != 1 || f.points[0] != at {
				t.Fatalf("%v %v", err, f.points)
			}
			// new view bytes are present (the read-back is skipped); consistent
			want, err := Render(context.Background(), w.s, w.k, testFD, sdd1)
			must(t, err)
			got, _ := os.ReadFile(wl)
			if string(got) != string(want) {
				t.Error("the new view bytes must be in place")
			}
			l, _ := List(context.Background(), w.s, w.k, testFD, sdd1)
			if l["view_stale"] != false {
				t.Error("view_stale after the crash")
			}
			if at == "create.after_link" {
				if !w.hasTemps() {
					t.Error("expected the .tmp- leftover")
				}
				is, _ := Verify(context.Background(), w.s, w.k, testFD, sdd1)
				if len(is) != 1 || is[0].Rule != RuleTempLeftover {
					t.Errorf("%+v", is)
				}
				w.repair()
				if w.hasTemps() {
					t.Error("repair left the temp")
				}
			}
			must(t, w.lock(func(tx *vault.Tx) error {
				o, err := RenderWrite(context.Background(), tx, w.k, testFD, sdd1)
				if o["written"] != false {
					t.Errorf("a following render must find the view current: %v", o)
				}
				return err
			}))
		})
	}
}

// The only deletions of this package are in repair.go.
func TestOnlyRepairDeletes(t *testing.T) {
	ents, err := os.ReadDir(".")
	must(t, err)
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") || n == "repair.go" {
			continue
		}
		b, _ := os.ReadFile(n)
		for _, bad := range []string{".Remove(", ".RemoveTemps(", ".RemoveEmptyDir(", "os.Remove", "RemoveAll", "os.Rename", ".RenameReplace(", ".RenameNoReplace("} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s calls %s", n, bad)
			}
		}
	}
	// Replace is only used for WORKLOG.md (render.go)
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") || n == "render.go" {
			continue
		}
		b, _ := os.ReadFile(n)
		if strings.Contains(string(b), ".Replace(") {
			t.Errorf("%s replaces a file", n)
		}
	}
}
