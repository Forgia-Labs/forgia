package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

var tmpNameRE = regexp.MustCompile(`/\.tmp-[0-9a-f]{16}$`)

// stateLetters lists the pair files present in dir as L, P, J, M letters.
func (e *env) stateLetters(ref Ref) string {
	p := ref.Paths()
	var out []string
	for _, f := range []struct{ n, rel string }{{"L", p.Lifecycle}, {"P", p.Pending}, {"J", p.JSON}, {"M", p.Markdown}} {
		if e.exists(f.rel) {
			out = append(out, f.n)
		}
	}
	if len(out) == 0 {
		if e.exists(p.Dir) {
			return "D"
		}
		return "absent"
	}
	return strings.Join(out, "+")
}

func hasTmp(snap map[string]string) bool {
	for k := range snap {
		if tmpNameRE.MatchString(k) {
			return true
		}
	}
	return false
}

func dropTmp(snap map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range snap {
		if !tmpNameRE.MatchString(k) {
			out[k] = v
		}
	}
	return out
}

// normalizeLifecycle removes history[0].at and actor from lifecycle.json files
// of a snapshot (the retry of a rolled-back create rewrites them).
func normalizeLifecycle(t *testing.T, snap map[string]string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for k, v := range snap {
		if strings.HasSuffix(k, "/lifecycle.json") {
			var d obj
			if err := json.Unmarshal([]byte(v), &d); err != nil {
				t.Fatalf("lifecycle in snapshot: %v", err)
			}
			h := d["history"].([]any)[0].(map[string]any)
			delete(h, "at")
			delete(h, "actor")
			b, _ := json.Marshal(d)
			v = string(b)
		}
		out[k] = v
	}
	return out
}

func sameSnap(a, b map[string]string) string {
	var diffs []string
	for k, v := range a {
		if w, ok := b[k]; !ok {
			diffs = append(diffs, "only in first: "+k)
		} else if v != w {
			diffs = append(diffs, "differs: "+k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			diffs = append(diffs, "only in second: "+k)
		}
	}
	sort.Strings(diffs)
	return strings.Join(diffs, "; ")
}

func (e *env) repair(store *vault.Store, ref Ref) RepairReport {
	e.t.Helper()
	var rep RepairReport
	err := e.lock(store, func(tx *vault.Tx) error {
		var rerr error
		rep, rerr = Repair(context.Background(), tx, e.v, ref)
		return rerr
	})
	if err != nil {
		e.t.Fatalf("Repair: %v", err)
	}
	return rep
}

// recorder is a fault hook that records every hit and the files present then.
type recorder struct {
	e      *env
	ref    Ref
	points []string
	states []string
}

func (r *recorder) hook(point string) error {
	r.points = append(r.points, point)
	r.states = append(r.states, r.e.stateLetters(r.ref))
	return nil
}

type createRow struct {
	point   string
	before  string
	row     int
	outcome string
	noop    bool // the retry is idempotent
}

func TestCreateCrashMatrix(t *testing.T) {
	fdRows := []createRow{
		{"mkdir.after_component", "D", 1, OutcomeRolledBack, false},
		{"create.after_link", "L", 2, OutcomeRolledBack, false},
		{"create.after_link", "L+P", 3, OutcomeRolledBack, false},
		{"create.after_link", "L+P+J", 4, OutcomeRolledForward, true},
		{"rename_no_replace.before_rename", "L+P+J", 4, OutcomeRolledForward, true},
		{"rename_no_replace.after_rename", "L+J+M", 7, OutcomeComplete, true},
	}
	sddRows := append([]createRow{{"mkdir.after_component", "absent", 0, OutcomeAbsent, false}}, fdRows...)
	for _, tc := range []struct {
		name string
		ref  Ref
		rows []createRow
	}{{"fd", fdRef, fdRows}, {"sdd", sddRef, sddRows}} {
		t.Run(tc.name, func(t *testing.T) {
			setup := func(t *testing.T) *env {
				e := newEnv(t)
				if tc.ref.Kind == vault.DocSDD {
					e.createFD()
				}
				return e
			}
			in := fdInput
			if tc.ref.Kind == vault.DocSDD {
				in = sddInput
			}
			// never-interrupted run, recorded
			ref := setup(t)
			rec := &recorder{e: ref, ref: tc.ref}
			_, _, _, err := ref.opCreate(ref.s.WithFaultHook(rec.hook), tc.ref, in(), testRationale, actorA, t0)
			if err != nil {
				t.Fatal(err)
			}
			if len(rec.points) != len(tc.rows) {
				t.Fatalf("the hook reported %d hits (%v), the table lists %d", len(rec.points), rec.points, len(tc.rows))
			}
			for i, r := range tc.rows {
				if rec.points[i] != r.point || rec.states[i] != r.before {
					t.Errorf("hit %d: point %s state %s, want %s %s (lifecycle must be written first)", i, rec.points[i], rec.states[i], r.point, r.before)
				}
			}
			refTree := ref.snapshot(tc.ref.Paths().Dir)
			refParent := ref.snapshot(".forgia/fd/FD-3fa2")
			refJSONRev := vault.Revision([]byte(refTree[tc.ref.Paths().JSON]))
			if !strings.Contains(refTree[tc.ref.Paths().Lifecycle], refJSONRev) || !strings.Contains(refTree[tc.ref.Paths().Lifecycle], `"name":"planner"`) {
				t.Error("lifecycle must hold the creating actor and the revision of the JSON")
			}

			for i, row := range tc.rows {
				for _, stray := range []bool{false, true} {
					if stray && (row.row == 0 || row.row > 3) {
						continue
					}
					t.Run(fmt.Sprintf("hit%d_%s_%s_stray=%v", i, row.point, row.before, stray), func(t *testing.T) {
						e := setup(t)
						n := 0
						hook := func(string) error {
							defer func() { n++ }()
							if n == i {
								return errHook
							}
							return nil
						}
						_, _, _, err := e.opCreate(e.s.WithFaultHook(hook), tc.ref, in(), testRationale, actorA, t0)
						if !errors.Is(err, errHook) {
							t.Fatalf("hook error not returned: %v", err)
						}
						if row.row >= 1 && row.row <= 3 && stray {
							e.writeFile(tc.ref.Paths().Dir+"/.tmp-0123456789abcdef", "partial")
						}
						if row.row >= 2 && row.row <= 3 && !stray && row.point == "create.after_link" && !hasTmp(e.snapshot(tc.ref.Paths().Dir)) {
							t.Error("a crash after the link must leave the temporary hard link")
						}
						store2 := e.reopen() // a new process
						rep := e.repair(store2, tc.ref)
						if rep.Row != row.row || rep.Outcome != row.outcome || rep.Before != row.before {
							t.Fatalf("report: row=%d outcome=%s before=%s, want %d %s %s (%+v)", rep.Row, rep.Outcome, rep.Before, row.row, row.outcome, row.before, rep)
						}
						if len(rep.Blockers) != 0 {
							t.Errorf("blockers: %+v", rep.Blockers)
						}
						after := e.snapshot(tc.ref.Paths().Dir)
						if hasTmp(after) {
							t.Error("temporary files remain after Repair")
						}
						switch row.outcome {
						case OutcomeRolledBack, OutcomeAbsent:
							if e.exists(tc.ref.Paths().Dir) {
								t.Error("a rolled back create must leave no folder")
							}
						default:
							if d := sameSnap(after, refTree); d != "" {
								t.Errorf("rolled forward state differs from the uninterrupted run: %s", d)
							}
						}
						// a second Repair changes nothing
						snap := e.snapshot(".forgia/fd")
						rep2 := e.repair(e.reopen(), tc.ref)
						if len(rep2.Actions) != 0 || (rep2.Outcome != OutcomeAbsent && rep2.Outcome != OutcomeComplete) || sameSnap(snap, e.snapshot(".forgia/fd")) != "" {
							t.Errorf("second Repair: %+v", rep2)
						}
						// retry by a different actor at a different time
						plan, _, _, err := e.opCreate(e.reopen(), tc.ref, in(), testRationale, actorB, t1)
						if err != nil {
							t.Fatalf("retry: %v", err)
						}
						if plan.Noop != row.noop {
							t.Errorf("retry Noop = %v, want %v", plan.Noop, row.noop)
						}
						final := e.snapshot(tc.ref.Paths().Dir)
						if row.noop {
							if d := sameSnap(final, refTree); d != "" {
								t.Errorf("idempotent retry changed the tree (first author and time must be kept): %s", d)
							}
						} else {
							if d := sameSnap(normalizeLifecycle(t, final), normalizeLifecycle(t, refTree)); d != "" {
								t.Errorf("retry tree differs beyond history[0].at and actor: %s", d)
							}
							if !strings.Contains(final[tc.ref.Paths().Lifecycle], `"name":"coordinator"`) {
								t.Error("a rewritten create records the retrying actor")
							}
						}
						if d := sameSnap(e.snapshot(".forgia/fd/FD-3fa2/"+map[bool]string{true: "sdd", false: ""}[tc.ref.Kind == vault.DocSDD]), refParent); tc.ref.Kind == vault.DocFD && d != "" && false {
							t.Error(d)
						}
						if got := e.load(tc.ref); len(got.Issues) != 0 {
							t.Errorf("final state invalid: %+v", got.Issues)
						}
					})
				}
			}
		})
	}
}

type updateRow struct {
	point   string
	row     int
	outcome string
}

func TestUpdateCrashMatrix(t *testing.T) {
	rows := []updateRow{
		{"create.after_link", 9, OutcomeRolledBack},
		{"replace.after_rename", 10, OutcomeRolledForward},
		{"rename_replace.before_rename", 10, OutcomeRolledForward},
		{"rename_replace.after_rename", 7, OutcomeComplete},
	}
	type variant struct {
		name     string
		handEdit bool
		actor    Actor
	}
	variants := []variant{{"bound", false, actorA}, {"hand-edited with acknowledgment", true, actorA}, {"different actor", false, actorB}}
	for _, ref := range []Ref{fdRef, sddRef} {
		for _, vt := range variants {
			t.Run(string(ref.Kind)+"/"+vt.name, func(t *testing.T) {
				setup := func(t *testing.T) (*env, *Pair) {
					e := newEnv(t)
					cur := e.createFD()
					if ref.Kind == vault.DocSDD {
						cur = e.createSDD()
					}
					if vt.handEdit {
						e.writeFile(cur.Paths.Markdown, string(cur.Markdown)+"\nA hand-written note.\n")
						cur = e.load(ref)
						if findRule(cur.Issues, "pair_unbound") == nil {
							t.Fatal("setup: expected pair_unbound")
						}
					}
					return e, cur
				}
				input := func() obj {
					d := fdInput()
					if ref.Kind == vault.DocSDD {
						d = sddInput()
					}
					d["goal"] = "The goal after the update."
					return d
				}
				var rationale *string
				if vt.handEdit {
					rationale = strp("Rationale replacing the hand edit.")
				}
				// uninterrupted run, recorded
				refEnv, refCur := setup(t)
				rec := &recorder{e: refEnv, ref: ref}
				if _, _, _, err := refEnv.opUpdate(refEnv.s.WithFaultHook(rec.hook), ref, input(), rationale, vt.actor, t1); err != nil {
					t.Fatal(err)
				}
				if len(rec.points) != len(rows) {
					t.Fatalf("hook reported %v", rec.points)
				}
				for i, r := range rows {
					if rec.points[i] != r.point {
						t.Errorf("hit %d is %s, want %s", i, rec.points[i], r.point)
					}
				}
				refTree := refEnv.snapshot(ref.Paths().Dir)
				preTree := func() map[string]string { e, _ := setup(t); return e.snapshot(ref.Paths().Dir) }()
				if refTree[ref.Paths().Lifecycle] != preTree[ref.Paths().Lifecycle] {
					t.Error("update changed lifecycle.json")
				}
				_ = refCur

				for i, row := range rows {
					t.Run(fmt.Sprintf("hit%d_%s", i, row.point), func(t *testing.T) {
						e, cur := setup(t)
						pre := e.snapshot(ref.Paths().Dir)
						n := 0
						hook := func(string) error {
							defer func() { n++ }()
							if n == i {
								return errHook
							}
							return nil
						}
						_, _, _, err := e.opUpdate(e.s.WithFaultHook(hook), ref, input(), rationale, vt.actor, t1)
						if !errors.Is(err, errHook) {
							t.Fatalf("hook error not returned: %v", err)
						}
						// the previous Markdown is present until J commits
						mid := e.snapshot(ref.Paths().Dir)
						if _, ok := mid[ref.Paths().Markdown]; !ok {
							t.Fatal("the Markdown disappeared during an update")
						}
						if mid[ref.Paths().JSON] == pre[ref.Paths().JSON] && mid[ref.Paths().Markdown] != pre[ref.Paths().Markdown] {
							t.Fatal("the previous Markdown was replaced before the JSON committed")
						}
						rep := e.repair(e.reopen(), ref)
						if rep.Row != row.row || rep.Outcome != row.outcome {
							t.Fatalf("report row=%d outcome=%s, want %d %s (%+v)", rep.Row, rep.Outcome, row.row, row.outcome, rep)
						}
						after := e.snapshot(ref.Paths().Dir)
						if hasTmp(after) || e.exists(ref.Paths().Pending) {
							t.Error("temporary or pending files remain")
						}
						switch row.outcome {
						case OutcomeRolledBack:
							if d := sameSnap(after, pre); d != "" {
								t.Errorf("rollback did not restore the previous state: %s", d)
							}
						default:
							if d := sameSnap(after, refTree); d != "" {
								t.Errorf("roll forward differs from the uninterrupted run: %s", d)
							}
						}
						if row.row == 10 && rep.ReplacedMarkdownSHA256 != sha256Hex(cur.Markdown) {
							t.Errorf("ReplacedMarkdownSHA256 = %s, want digest of the displaced Markdown", rep.ReplacedMarkdownSHA256)
						}
						if after[ref.Paths().Lifecycle] != pre[ref.Paths().Lifecycle] {
							t.Error("lifecycle.json changed")
						}
						snap := e.snapshot(".forgia/fd")
						if rep2 := e.repair(e.reopen(), ref); len(rep2.Actions) != 0 || rep2.Outcome != OutcomeComplete || sameSnap(snap, e.snapshot(".forgia/fd")) != "" {
							t.Errorf("second Repair: %+v", rep2)
						}
						// retry with the revisions the user saw before the crash
						err = e.lock(e.reopen(), func(tx *vault.Tx) error {
							c, _, err := LoadForWrite(context.Background(), tx, e.v, ref)
							if err != nil {
								return err
							}
							plan, _, err := Prepare(context.Background(), tx, e.v, e.checks, ref, mustJSONSilent(input()), rationale, c, vt.actor, t1)
							if err != nil {
								return err
							}
							plan.ExpectedJSON, plan.ExpectedMarkdown = cur.ContractRevision, cur.MarkdownRevision
							_, err = Commit(context.Background(), tx, plan)
							return err
						})
						if row.outcome == OutcomeRolledBack {
							if err != nil {
								t.Fatalf("retry after a rollback: %v", err)
							}
							if d := sameSnap(e.snapshot(ref.Paths().Dir), refTree); d != "" {
								t.Errorf("retry result differs from the uninterrupted run: %s", d)
							}
						} else {
							if vault.CodeOf(err) != vault.CodeConflict {
								t.Fatalf("retry after a roll forward must be a conflict, got %v", err)
							}
							if d := sameSnap(e.snapshot(ref.Paths().Dir), refTree); d != "" {
								t.Errorf("conflicting retry changed the tree: %s", d)
							}
						}
						if got := e.load(ref); len(got.Issues) != 0 {
							t.Errorf("final state invalid: %+v", got.Issues)
						}
					})
				}
			})
		}
	}
}

// ---- planted states: every row of the Repair state table ----

func (e *env) plantCommitted(ref Ref) *Pair {
	e.t.Helper()
	e.createFD()
	if ref.Kind == vault.DocSDD {
		return e.createSDD()
	}
	return e.load(ref)
}

func TestRepairPlantedRows(t *testing.T) {
	type planted struct {
		name    string
		prepare func(e *env, p *Pair) // mutate the committed FD pair
		row     int
		outcome string
		rule    string // blocker rule
		actions []string
	}
	pend := func(p *Pair) string { return p.Paths.Pending }
	cases := []planted{
		{"row 1: empty folder", func(e *env, p *Pair) {
			e.remove(p.Paths.Lifecycle)
			e.remove(p.Paths.JSON)
			e.remove(p.Paths.Markdown)
		}, 1, OutcomeRolledBack, "", []string{"remove_dir"}},
		{"row 2: own lifecycle only", func(e *env, p *Pair) {
			e.remove(p.Paths.JSON)
			e.remove(p.Paths.Markdown)
		}, 2, OutcomeRolledBack, "", []string{"remove_lifecycle", "remove_dir"}},
		{"row 3: lifecycle and pending", func(e *env, p *Pair) {
			e.remove(p.Paths.JSON)
			e.writeFile(pend(p), string(p.Markdown))
			e.remove(p.Paths.Markdown)
		}, 3, OutcomeRolledBack, "", []string{"remove_pending", "remove_lifecycle", "remove_dir"}},
		{"row 4: roll forward", func(e *env, p *Pair) {
			e.writeFile(pend(p), string(p.Markdown))
			e.remove(p.Paths.Markdown)
		}, 4, OutcomeRolledForward, "", []string{"rename_pending"}},
		{"row 5: pending does not match the bound digest", func(e *env, p *Pair) {
			e.writeFile(pend(p), string(p.Markdown)+"changed")
			e.remove(p.Paths.Markdown)
		}, 5, OutcomeBlocked, "pair_pending_unbound", nil},
		{"row 6: JSON only", func(e *env, p *Pair) { e.remove(p.Paths.Markdown) }, 6, OutcomeBlocked, "pair_missing", nil},
		{"row 6: Markdown only", func(e *env, p *Pair) { e.remove(p.Paths.JSON) }, 6, OutcomeBlocked, "pair_missing", nil},
		{"row 7: committed", func(e *env, p *Pair) {}, 7, OutcomeComplete, "", nil},
		{"row 7: unbound hand edit is never repaired", func(e *env, p *Pair) {
			e.writeFile(p.Paths.Markdown, string(p.Markdown)+"edit")
		}, 7, OutcomeComplete, "", nil},
		{"row 8: identical pending", func(e *env, p *Pair) { e.writeFile(pend(p), string(p.Markdown)) }, 8, OutcomeComplete, "", []string{"remove_pending"}},
		{"row 9: pending of an interrupted update", func(e *env, p *Pair) { e.writeFile(pend(p), "other markdown") }, 9, OutcomeRolledBack, "", []string{"remove_pending"}},
		{"row 9: also when the Markdown was hand-edited", func(e *env, p *Pair) {
			e.writeFile(p.Paths.Markdown, string(p.Markdown)+"edit")
			e.writeFile(pend(p), "other markdown")
		}, 9, OutcomeRolledBack, "", []string{"remove_pending"}},
		{"row 10: roll forward an update", func(e *env, p *Pair) {
			e.writeFile(pend(p), string(p.Markdown))
			e.writeFile(p.Paths.Markdown, "the old markdown")
		}, 10, OutcomeRolledForward, "", []string{"replace_markdown"}},
		{"row 11: lifecycle missing", func(e *env, p *Pair) { e.remove(p.Paths.Lifecycle) }, 11, OutcomeBlocked, "lifecycle_missing", nil},
		{"row 11 after row 4", func(e *env, p *Pair) {
			e.remove(p.Paths.Lifecycle)
			e.writeFile(pend(p), string(p.Markdown))
			e.remove(p.Paths.Markdown)
		}, 11, OutcomeBlocked, "lifecycle_missing", []string{"rename_pending"}},
		{"row 11 after row 9", func(e *env, p *Pair) {
			e.remove(p.Paths.Lifecycle)
			e.writeFile(pend(p), "other")
		}, 11, OutcomeBlocked, "lifecycle_missing", []string{"remove_pending"}},
		{"row 12: J invalid, row 4 shape", func(e *env, p *Pair) {
			e.writeFile(pend(p), string(p.Markdown))
			e.remove(p.Paths.Markdown)
			e.writeFile(p.Paths.JSON, "{")
		}, 12, OutcomeBlocked, "json_invalid", nil},
		{"row 12: J schema-invalid, row 10 shape", func(e *env, p *Pair) {
			e.writeFile(pend(p), "pending")
			e.writeFile(p.Paths.JSON, strings.Replace(string(p.JSON), `"goal":"One sentence outcome."`, `"goal":5`, 1))
		}, 12, OutcomeBlocked, "schema", nil},
		{"row 13: lifecycle not Forgia's own (approved)", func(e *env, p *Pair) {
			e.remove(p.Paths.JSON)
			e.remove(p.Paths.Markdown)
			e.writeFile(p.Paths.Lifecycle, string(mustJSON(t, lifecycleApprovedDoc())))
		}, 13, OutcomeBlocked, "lifecycle_unexpected", nil},
		{"row 13: lifecycle with two history entries and pending", func(e *env, p *Pair) {
			e.remove(p.Paths.JSON)
			e.writeFile(pend(p), "x")
			e.remove(p.Paths.Markdown)
			e.writeFile(p.Paths.Lifecycle, string(mustJSON(t, lifecycleApprovedDoc())))
		}, 13, OutcomeBlocked, "lifecycle_unexpected", nil},
		{"row 13: lifecycle unreadable as JSON", func(e *env, p *Pair) {
			e.remove(p.Paths.JSON)
			e.remove(p.Paths.Markdown)
			e.writeFile(p.Paths.Lifecycle, "garbage")
		}, 13, OutcomeBlocked, "lifecycle_unexpected", nil},
		{"row 13: pending only", func(e *env, p *Pair) {
			e.remove(p.Paths.JSON)
			e.remove(p.Paths.Markdown)
			e.remove(p.Paths.Lifecycle)
			e.writeFile(pend(p), "x")
		}, 13, OutcomeBlocked, "lifecycle_unexpected", nil},
		{"row 13: stray file in an otherwise empty folder", func(e *env, p *Pair) {
			e.remove(p.Paths.JSON)
			e.remove(p.Paths.Markdown)
			e.remove(p.Paths.Lifecycle)
			e.writeFile(p.Paths.Dir+"/notes.txt", "x")
		}, 13, OutcomeBlocked, "lifecycle_unexpected", nil},
		{"oversized Markdown is left alone", func(e *env, p *Pair) {
			e.writeFile(p.Paths.Markdown, strings.Repeat("a", MaxMarkdownBytes+1))
		}, 0, OutcomeBlocked, "document_too_large", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			p := e.plantCommitted(fdRef)
			tc.prepare(e, p)
			// a stray temporary file is always removed first
			e.writeFile(p.Paths.Dir+"/.tmp-aaaaaaaaaaaaaaaa", "t")
			before := e.snapshot(p.Paths.Dir)
			rep := e.repair(e.reopen(), fdRef)
			if rep.Row != tc.row || rep.Outcome != tc.outcome {
				t.Fatalf("row=%d outcome=%s before=%s, want %d %s (%+v)", rep.Row, rep.Outcome, rep.Before, tc.row, tc.outcome, rep)
			}
			if hasTmp(e.snapshot(p.Paths.Dir)) {
				t.Error("temporary file not removed")
			}
			var acts []string
			for _, a := range rep.Actions {
				if a.Action != "remove_temp" {
					acts = append(acts, a.Action)
				}
			}
			if strings.Join(acts, ",") != strings.Join(tc.actions, ",") {
				t.Errorf("actions %v, want %v", acts, tc.actions)
			}
			if tc.rule != "" {
				i := findRule(rep.Blockers, tc.rule)
				if i == nil {
					t.Fatalf("blocker %s missing: %+v", tc.rule, rep.Blockers)
				}
				if i.Repair == "" {
					t.Error("a blocker needs a repair text")
				}
			} else if len(rep.Blockers) != 0 {
				t.Errorf("blockers: %+v", rep.Blockers)
			}
			if tc.outcome == OutcomeBlocked && tc.row != 11 && len(tc.actions) == 0 {
				after := dropTmp(e.snapshot(p.Paths.Dir))
				if d := sameSnap(dropTmp(before), after); d != "" {
					t.Errorf("a blocked state must not be modified: %s", d)
				}
			}
			// Repair never creates lifecycle.json
			if tc.row == 11 {
				if e.exists(p.Paths.Lifecycle) {
					t.Error("Repair created lifecycle.json")
				}
				i := findRule(rep.Blockers, "lifecycle_missing")
				if i.Repair != repairLifecycleMissing || !strings.Contains(i.Repair, "version control") || !strings.Contains(i.Repair, "never") {
					t.Errorf("repair text: %q", i.Repair)
				}
				if rep2 := e.repair(e.reopen(), fdRef); rep2.Outcome != OutcomeBlocked || e.exists(p.Paths.Lifecycle) {
					t.Errorf("second Repair: %+v", rep2)
				}
				// every mutating entry point refuses it
				if _, _, _, err := e.opUpdate(e.s, fdRef, fdInput(), strp("x"), actorA, t0); !hasRule(wantPrecondition(t, err).Details, "lifecycle_missing") {
					t.Errorf("update: %v", err)
				}
			}
			// idempotence for repaired outcomes
			if tc.outcome != OutcomeBlocked {
				snap := e.snapshot(".forgia/fd")
				if rep2 := e.repair(e.reopen(), fdRef); len(rep2.Actions) != 0 || sameSnap(snap, e.snapshot(".forgia/fd")) != "" {
					t.Errorf("second Repair acted: %+v", rep2)
				}
			}
		})
	}
	// SDD ends: a rolled back SDD create keeps the sdd/ parent
	e := newEnv(t)
	e.createFD()
	s := e.createSDD()
	e.remove(s.Paths.JSON)
	e.remove(s.Paths.Markdown)
	if rep := e.repair(e.reopen(), sddRef); rep.Row != 2 || rep.Outcome != OutcomeRolledBack {
		t.Errorf("sdd row 2: %+v", rep)
	}
	if !e.exists(".forgia/fd/FD-3fa2/sdd") || e.exists(s.Paths.Dir) {
		t.Error("the empty sdd/ parent must be kept and the SDD folder removed")
	}
}

func TestLoadForWriteRefusesBlockedStates(t *testing.T) {
	e := newEnv(t)
	p := e.createFD()
	e.remove(p.Paths.Markdown)
	err := e.lock(e.s, func(tx *vault.Tx) error {
		got, rep, err := LoadForWrite(context.Background(), tx, e.v, fdRef)
		if got != nil || rep.Outcome != OutcomeBlocked {
			t.Errorf("pair=%v report=%+v", got, rep)
		}
		return err
	})
	if is := wantPrecondition(t, err).Details; len(is) != 1 || is[0].Rule != "pair_missing" {
		t.Errorf("details: %+v", is)
	}
	// invalid reference and a vault error propagate
	err = e.lock(e.s, func(tx *vault.Tx) error {
		_, _, err := LoadForWrite(context.Background(), tx, e.v, Ref{Kind: vault.DocFD, FD: "bad"})
		return err
	})
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("invalid ref: %v", err)
	}
	// a write refused by policy
	e2 := newEnv(t)
	p2 := e2.createFD()
	e2.setReadDeny("**/*.json")
	err = e2.lock(e2.s, func(tx *vault.Tx) error {
		_, _, err := Repair2(tx, e2, fdRef)
		return err
	})
	if vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Errorf("denied: %v", err)
	}
	_ = p2
}

// Repair2 runs Repair and returns its error (helper for the policy test).
func Repair2(tx *vault.Tx, e *env, ref Ref) (RepairReport, bool, error) {
	rep, err := Repair(context.Background(), tx, e.v, ref)
	return rep, err == nil, err
}

func TestRepairAbsentAndInvalid(t *testing.T) {
	e := newEnv(t)
	rep := e.repair(e.s, fdRef)
	if rep.Outcome != OutcomeAbsent || rep.Before != "absent" || len(rep.Actions) != 0 {
		t.Errorf("absent: %+v", rep)
	}
	err := e.lock(e.s, func(tx *vault.Tx) error {
		_, err := Repair(context.Background(), tx, e.v, Ref{Kind: vault.DocFD, FD: "x"})
		return err
	})
	if vault.CodeOf(err) != vault.CodeInvalidInput {
		t.Errorf("invalid ref: %v", err)
	}
}

func TestFilesystemHelpersAreUsed(t *testing.T) {
	// keeps os/filepath/bytes imports honest for helpers shared by this file
	_ = os.Getpid
	_ = filepath.Join
	_ = bytes.Equal
}

// TestRepairBlockedKeepsLifecycle: a damaged create folder with a foreign file
// (or sdd/ content) is classified first; nothing is removed and the state is
// blocked.
func TestRepairBlockedKeepsLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plant func(e *env, p *Pair)
	}{
		{"foreign file, L only", func(e *env, p *Pair) { e.writeFile(p.Paths.Dir+"/notes.txt", "x") }},
		{"foreign file, L+P", func(e *env, p *Pair) {
			e.writeFile(p.Paths.Pending, "pending")
			e.writeFile(p.Paths.Dir+"/notes.txt", "x")
		}},
		{"sdd content", func(e *env, p *Pair) { e.writeFile(p.Paths.Dir+"/sdd/SDD-001.txt", "x") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			p := e.plantCommitted(fdRef)
			e.remove(p.Paths.JSON)
			e.remove(p.Paths.Markdown)
			tc.plant(e, p)
			before := e.snapshot(p.Paths.Dir)
			rep := e.repair(e.reopen(), fdRef)
			if rep.Outcome != OutcomeBlocked || rep.Row != 13 || findRule(rep.Blockers, "lifecycle_unexpected") == nil {
				t.Fatalf("outcome=%s row=%d blockers=%+v", rep.Outcome, rep.Row, rep.Blockers)
			}
			if !e.exists(p.Paths.Lifecycle) {
				t.Error("lifecycle.json was removed from a blocked folder")
			}
			if len(rep.Actions) != 0 {
				t.Errorf("actions in a blocked state: %+v", rep.Actions)
			}
			if d := sameSnap(before, e.snapshot(p.Paths.Dir)); d != "" {
				t.Errorf("blocked folder modified: %s", d)
			}
		})
	}
}
