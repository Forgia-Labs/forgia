package archive

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func rulesOf(is []contract.Issue) []string {
	var out []string
	for _, i := range is {
		out = append(out, i.Rule)
	}
	return out
}

func wantBlockers(t *testing.T, c *Candidate, rules ...string) {
	t.Helper()
	for _, r := range rules {
		if !hasRule(c.Blockers, r) {
			t.Errorf("missing blocker %s, have %v", r, rulesOf(c.Blockers))
		}
	}
	if len(rules) > 0 && len(c.Blockers) > 0 && c.Files != nil {
		t.Errorf("a blocked candidate carries files")
	}
}

func wantPackable(t *testing.T, c *Candidate) {
	t.Helper()
	if len(c.Blockers) != 0 {
		t.Fatalf("unexpected blockers: %+v", c.Blockers)
	}
	if len(c.Files) == 0 || c.Terminal == "" {
		t.Fatalf("empty candidate %+v", c)
	}
	for _, f := range c.Files {
		if !validRev(f.SHA256) || f.Rel != ".forgia/"+f.LogicalPath {
			t.Errorf("bad file %+v", f)
		}
	}
}

// sddRoot is the project-relative SDD folder.
func sddRoot(id string) string { return ".forgia/fd/" + testFD + "/sdd/" + id }

type sddCase struct {
	name   string
	id     string // SDD collected (default SDD-001)
	setup  func(w *world)
	rules  []string // blockers; empty means packable
	terms  string
	kitFn  func(k *Kit)
	assert func(t *testing.T, w *world, c *Candidate)
}

func finalizedWorld(w *world) {
	w.setup()
	w.finalized(sdd1)
}

func TestCollectPairedSDD(t *testing.T) {
	cases := []sddCase{
		{name: "finalized", setup: finalizedWorld, terms: "finalized"},
		{name: "finalized with an active FD (O-6)", setup: finalizedWorld, terms: "finalized", assert: func(t *testing.T, w *world, c *Candidate) {
			if c.ContractRevision != w.contractRev(sdd1) {
				t.Error("contract revision")
			}
		}},
		{name: "cancelled", id: sdd2, setup: func(w *world) { w.setup(); w.cancelSDD(sdd2) }, terms: "cancelled"},
		{name: "planned", setup: func(w *world) { w.createFD(); w.approveFD(); w.createSDD(sdd1) }, rules: []string{"not_terminal"}},
		{name: "ready", setup: func(w *world) { w.setup() }, rules: []string{"not_terminal"}},
		{name: "accepted", setup: func(w *world) { w.setup(); w.acceptFlow(sdd1, "a-1", "") }, rules: []string{"not_terminal"}},
		{name: "in progress with an undecided attempt", setup: func(w *world) {
			w.setup()
			_, err := w.open(sdd1, "a-1", "")
			w.must(err)
		}, rules: []string{"not_terminal", "attempt_undecided"}},
		{name: "incomplete attempt directory", setup: func(w *world) {
			finalizedWorld(w)
			w.must(os.MkdirAll(w.abs(sddRoot(sdd1)+"/attempts/a-9/contract"), 0o755))
		}, rules: []string{"attempt_incomplete"}},
		{name: "temp leftover", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/attempts/.tmp-0123456789abcdef", []byte("x"))
		}, rules: []string{"temp_leftover"}},
		{name: "temp leftover inside an attempt", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/attempts/a-1/.tmp-0123456789abcdef", []byte("x"))
		}, rules: []string{"temp_leftover"}},
		{name: "contract denied for read", setup: func(w *world) {
			finalizedWorld(w)
			setReadDeny(w.t, w.root, "**/SDD-001.json")
		}, rules: []string{"read_denied"}},
		{name: "lifecycle denied for read", setup: func(w *world) {
			finalizedWorld(w)
			setReadDeny(w.t, w.root, "**/SDD-001/lifecycle.json")
		}, rules: []string{"read_denied"}},
		{name: "attempt records denied for read", setup: func(w *world) {
			finalizedWorld(w)
			setReadDeny(w.t, w.root, "**/attempts/a-1/executor-report.json")
		}, rules: []string{"read_denied"}},
		{name: "pending file", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/.SDD-001.md.pending", []byte("x"))
		}, rules: []string{"pair_pending"}},
		{name: "stale WORKLOG", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/WORKLOG.md", []byte("stale\n"))
		}, rules: []string{"view_stale"}},
		{name: "tampered record", setup: func(w *world) {
			finalizedWorld(w)
			w.flipByte(sddRoot(sdd1)+"/attempts/a-1/decision.json", -5)
		}, rules: []string{"records_unverified"}},
		{name: "contract JSON corrupt", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/SDD-001.json", []byte("{"))
		}, rules: []string{"pair_invalid"}},
		{name: "unknown file is included with a warning", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/notes.txt", []byte("keep me"))
		}, terms: "finalized", assert: func(t *testing.T, w *world, c *Candidate) {
			if !hasRule(c.Warnings, "unexpected_file") {
				t.Errorf("warnings %v", rulesOf(c.Warnings))
			}
			found := false
			for _, f := range c.Files {
				found = found || f.LogicalPath == "fd/"+testFD+"/sdd/SDD-001/notes.txt"
			}
			if !found {
				t.Error("the unknown file is not a member")
			}
		}},
		{name: "symlink", setup: func(w *world) {
			finalizedWorld(w)
			w.must(os.Symlink("SDD-001.json", w.abs(sddRoot(sdd1)+"/link.json")))
		}, rules: []string{"unexpected_entry"}},
		{name: "read denied", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/secret.txt", []byte("TOP-SECRET-CONTENT"))
			setReadDeny(w.t, w.root, "**/secret.txt")
		}, rules: []string{"read_denied"}, assert: func(t *testing.T, w *world, c *Candidate) {
			for _, b := range c.Blockers {
				if strings.Contains(b.Message+b.Repair, "TOP-SECRET") {
					t.Error("content in a message")
				}
			}
			found := false
			for _, b := range c.Blockers {
				found = found || (b.Rule == "read_denied" && strings.HasSuffix(b.Path, "secret.txt"))
			}
			if !found {
				t.Errorf("the blocker does not name the path: %+v", c.Blockers)
			}
		}},
		{name: "read denied directory", setup: func(w *world) {
			finalizedWorld(w)
			setReadDeny(w.t, w.root, ".forgia/fd/"+testFD+"/sdd/SDD-001/attempts")
		}, rules: []string{"read_denied"}},
		{name: "241 byte path", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/attempts/"+strings.Repeat("a", 241-len("fd/"+testFD+"/sdd/SDD-001/attempts/")), []byte("x"))
		}, rules: []string{"path_invalid"}},
		{name: "depth 9", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/attempts/a-1/x/y/z/w.txt", []byte("x"))
		}, rules: []string{"path_invalid"}},
		{name: "depth 8 is fine", setup: func(w *world) {
			finalizedWorld(w)
			writeFile(w.t, w.root, sddRoot(sdd1)+"/attempts/a-1/x/y.txt", []byte("x"))
		}, terms: "finalized"},
		{name: "member over the limit (lowered)", setup: finalizedWorld, kitFn: func(k *Kit) { k.Limits.MaxMemberBytes = 100 }, rules: []string{"member_too_large"}},
		{name: "files over the limit (lowered)", setup: finalizedWorld, kitFn: func(k *Kit) { k.Limits.MaxItemFiles = 13 }, rules: []string{"item_too_large"}},
		{name: "files exactly at the limit (lowered)", setup: finalizedWorld, kitFn: func(k *Kit) { k.Limits.MaxItemFiles = 14 }, terms: "finalized"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			c.setup(w)
			if c.kitFn != nil {
				c.kitFn(&w.k)
			}
			before := w.tree()
			target := c.id
			if target == "" {
				target = sdd1
			}
			cand := w.collect(w.idSDD(target), Selection{})
			if w.tree() != before {
				t.Error("Collect wrote")
			}
			if len(c.rules) == 0 {
				wantPackable(t, cand)
				if cand.Terminal != c.terms {
					t.Errorf("terminal %q, want %q", cand.Terminal, c.terms)
				}
			} else {
				wantBlockers(t, cand, c.rules...)
			}
			if c.assert != nil {
				c.assert(t, w, cand)
			}
		})
	}
}

func TestCollectSDDItemSizeAtRealConstants(t *testing.T) {
	if testing.Short() {
		t.Skip("hashes sparse files of 1 GiB")
	}
	w := newWorld(t)
	finalizedWorld(w)
	base := w.collect(w.idSDD(sdd1), Selection{})
	wantPackable(t, base)
	var have int64
	for _, f := range base.Files {
		have += f.Size
	}
	// exactly MaxTotalBytes: 31 sparse files of 32 MiB and one that completes the total
	for i := 0; i < 31; i++ {
		sparse(t, w.abs(fmt.Sprintf("%s/big-%02d.bin", sddRoot(sdd1), i)), MaxMemberBytes)
	}
	last := MaxTotalBytes - have - 31*MaxMemberBytes
	if last <= 0 || last > MaxMemberBytes {
		t.Fatalf("last file size %d", last)
	}
	sparse(t, w.abs(sddRoot(sdd1)+"/big-31.bin"), last)
	c := w.collect(w.idSDD(sdd1), Selection{})
	wantPackable(t, c)
	var total int64
	for _, f := range c.Files {
		total += f.Size
	}
	if total != MaxTotalBytes {
		t.Fatalf("total %d", total)
	}
	// one byte more
	sparse(t, w.abs(sddRoot(sdd1)+"/big-31.bin"), last+1)
	c = w.collect(w.idSDD(sdd1), Selection{})
	wantBlockers(t, c, "item_too_large")
	// the member limit at the real constant: 32 MiB + 1
	sparse(t, w.abs(sddRoot(sdd1)+"/big-31.bin"), MaxMemberBytes+1)
	c = w.collect(w.idSDD(sdd1), Selection{})
	wantBlockers(t, c, "member_too_large")
}

func sparse(t testing.TB, p string, size int64) {
	t.Helper()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCollectSDDItemTotalLowered(t *testing.T) {
	w := newWorld(t)
	finalizedWorld(w)
	base := w.collect(w.idSDD(sdd1), Selection{})
	var total int64
	for _, f := range base.Files {
		total += f.Size
	}
	w.k.Limits.MaxTotalBytes = total
	wantPackable(t, w.collect(w.idSDD(sdd1), Selection{}))
	w.k.Limits.MaxTotalBytes = total - 1
	wantBlockers(t, w.collect(w.idSDD(sdd1), Selection{}), "item_too_large")
}

func TestCollectSDD2001Files(t *testing.T) {
	w := newWorld(t)
	finalizedWorld(w)
	for i := 0; i < 2000; i++ {
		writeFile(t, w.root, fmt.Sprintf("%s/extra/f%04d.txt", sddRoot(sdd1), i), []byte("x"))
	}
	c := w.collect(w.idSDD(sdd1), Selection{})
	wantBlockers(t, c, "item_too_large")
	if !strings.Contains(c.Blockers[0].Message, "files") {
		t.Errorf("message %q", c.Blockers[0].Message)
	}
}

func TestCollectCaseCollisionRule(t *testing.T) {
	// the collective rule on a synthetic collector (a case-insensitive file system cannot hold both files)
	w := newWorld(t)
	finalizedWorld(w)
	c, err := newCollector(ctx(), w.s, w.s, w.k, w.idSDD(sdd1))
	if err != nil {
		t.Fatal(err)
	}
	c.files = []SourceFile{{Rel: ".forgia/a/B", LogicalPath: "a/B"}, {Rel: ".forgia/a/b", LogicalPath: "a/b"}}
	w.must(c.finish())
	if !hasRule(c.cand.Blockers, "path_case_collision") {
		t.Errorf("no blocker: %v", rulesOf(c.cand.Blockers))
	}
	// the real file system when it is case sensitive
	w2 := newWorld(t)
	finalizedWorld(w2)
	writeFile(t, w2.root, sddRoot(sdd1)+"/Case.txt", []byte("1"))
	p := w2.abs(sddRoot(sdd1) + "/case.txt")
	if err := os.WriteFile(p, []byte("2"), 0o644); err == nil {
		entries, _ := os.ReadDir(filepath.Dir(p))
		n := 0
		for _, e := range entries {
			if strings.EqualFold(e.Name(), "case.txt") {
				n++
			}
		}
		if n == 2 {
			wantBlockers(t, w2.collect(w2.idSDD(sdd1), Selection{}), "path_case_collision")
		}
	}
}

func TestCollectAbsentSDD(t *testing.T) {
	w := newWorld(t)
	w.setup()
	wantBlockers(t, w.collect(w.idSDD("SDD-009"), Selection{}), "pair_invalid")
}

func TestCollectRefusesBadKit(t *testing.T) {
	w := newWorld(t)
	w.setup()
	k := w.k
	k.Records.Env.Validator = nil
	if _, err := Collect(ctx(), w.s, w.s, k, w.idSDD(sdd1), Selection{}); err == nil {
		t.Error("a kit without validator accepted")
	}
	k = w.k
	k.Limits.MaxMembers = 99999
	if _, err := Collect(ctx(), w.s, w.s, k, w.idSDD(sdd1), Selection{}); err == nil {
		t.Error("a raised limit accepted")
	}
	if _, err := Collect(ctx(), w.s, w.s, w.k, Identity{Kind: "x"}, Selection{}); err == nil {
		t.Error("unknown kind accepted")
	}
}

// ---- paired FD ----

func TestCollectPairedFD(t *testing.T) {
	type fdCase struct {
		name  string
		setup func(t *testing.T, w *world) Selection
		rules []string
		terms string
	}
	both := func(w *world) Selection { return NewSelection(w.idSDD(sdd1), w.idSDD(sdd2)) }
	cases := []fdCase{
		{name: "closed with SDDs archived and pruned", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			buildArchive(t, w, archiveSpec{Items: []Identity{w.idSDD(sdd1), w.idSDD(sdd2)}, Prune: true})
			return Selection{}
		}, terms: "closed"},
		{name: "closed, SDDs active and not selected", setup: func(t *testing.T, w *world) Selection { w.closedFD(); return Selection{} }, rules: []string{"sdd_not_archived"}},
		{name: "closed, both SDDs selected", setup: func(t *testing.T, w *world) Selection { w.closedFD(); return both(w) }, terms: "closed"},
		{name: "closed, one SDD selected the other in the catalog", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			buildArchive(t, w, archiveSpec{Items: []Identity{w.idSDD(sdd2)}})
			return NewSelection(w.idSDD(sdd1))
		}, terms: "closed"},
		{name: "closed, one SDD in the catalog and the other not selected", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			buildArchive(t, w, archiveSpec{Items: []Identity{w.idSDD(sdd2)}})
			return Selection{}
		}, rules: []string{"sdd_not_archived"}},
		{name: "selection without one SDD (Without)", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			return both(w).Without(w.idSDD(sdd2).Base())
		}, rules: []string{"sdd_not_archived"}},
		{name: "a selected id of another FD does not count", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			return NewSelection(Identity{Kind: KindSDD, FD: "FD-9999", ID: sdd1}, Identity{Kind: KindSDD, FD: "FD-9999", ID: sdd2})
		}, rules: []string{"sdd_not_archived"}},
		{name: "SDD missing", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			buildArchive(t, w, archiveSpec{Items: []Identity{w.idSDD(sdd1)}, Prune: true})
			w.must(os.RemoveAll(w.abs(sddRoot(sdd2)))) // the cancelled SDD vanished without a catalog item
			return Selection{}
		}, rules: []string{"sdd_missing"}},
		{name: "temp leftover in the FD folder (N5)", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			writeFile(w.t, w.root, ".forgia/fd/"+testFD+"/.tmp-0123456789abcdef", []byte("x"))
			return both(w)
		}, rules: []string{"temp_leftover"}},
		{name: "pending file in the FD folder", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			writeFile(w.t, w.root, ".forgia/fd/"+testFD+"/."+testFD+".md.pending", []byte("x"))
			return both(w)
		}, rules: []string{"pair_pending"}},
		{name: "approved FD", setup: func(t *testing.T, w *world) Selection { w.setup(); return NewSelection(w.idSDD(sdd1)) }, rules: []string{"not_terminal"}},
		{name: "planned FD", setup: func(t *testing.T, w *world) Selection { w.createFD(); return Selection{} }, rules: []string{"not_terminal"}},
		{name: "unknown directory in the FD folder", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			w.must(os.MkdirAll(w.abs(".forgia/fd/"+testFD+"/other"), 0o755))
			return both(w)
		}, rules: []string{"unexpected_entry"}},
		{name: "legacy file with the same ID (duplicate_id)", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			writeFile(w.t, w.root, ".forgia/fd/"+testFD+"-slug.md", legacyMD(testFD, "x", "closed"))
			return both(w)
		}, rules: []string{"duplicate_id"}},
		{name: "unknown file is a member with a warning", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			writeFile(w.t, w.root, ".forgia/fd/"+testFD+"/extra.md", []byte("x"))
			return both(w)
		}, terms: "closed"},
		{name: "read denied", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			setReadDeny(w.t, w.root, "**/lifecycle.json")
			return both(w)
		}, rules: []string{"read_denied"}},
		{name: "contract denied for read", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			setReadDeny(w.t, w.root, "**/FD-3fa2.json")
			return both(w)
		}, rules: []string{"read_denied"}},
		{name: "SDD folder denied for read", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			setReadDeny(w.t, w.root, ".forgia/fd/FD-3fa2/sdd")
			return both(w)
		}, rules: []string{"read_denied"}},
		{name: "catalog item of a slot corrupt", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			rawItem(t, w, ItemRel(idSDD, hex64('7')), func(d map[string]any) { delete(d, "files") })
			return both(w)
		}, rules: []string{"catalog_corrupt"}},
		{name: "FD contract corrupt", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			writeFile(w.t, w.root, ".forgia/fd/"+testFD+"/"+testFD+".json", []byte("{"))
			return both(w)
		}, rules: []string{"pair_invalid"}},
		{name: "FD lifecycle corrupt", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			writeFile(w.t, w.root, ".forgia/fd/"+testFD+"/lifecycle.json", []byte("{"))
			return both(w)
		}, rules: []string{"pair_invalid"}},
		{name: "FD folder absent", setup: func(t *testing.T, w *world) Selection { w.closedFD(); return Selection{} }, rules: []string{"sdd_not_archived"}},
		{name: "symlink in the FD folder", setup: func(t *testing.T, w *world) Selection {
			w.closedFD()
			w.must(os.Symlink(testFD+".json", w.abs(".forgia/fd/"+testFD+"/link.json")))
			return both(w)
		}, rules: []string{"unexpected_entry"}},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			sel := c.setup(t, w)
			before := w.tree()
			cand, err := Collect(ctx(), w.s, w.s, w.k, w.idFD(), sel)
			if err != nil {
				t.Fatal(err)
			}
			if w.tree() != before {
				t.Error("Collect wrote")
			}
			if len(c.rules) == 0 {
				wantPackable(t, cand)
				if cand.Terminal != c.terms {
					t.Errorf("terminal %q", cand.Terminal)
				}
				return
			}
			wantBlockers(t, cand, c.rules...)
		})
	}
}

func TestCollectFDRejectedAndAbandoned(t *testing.T) {
	for _, term := range []string{contract.StatusRejected, contract.StatusAbandoned} {
		term := term
		t.Run(term+" with cancelled SDDs", func(t *testing.T) {
			w := newWorld(t)
			w.createFD()
			w.approveFD()
			w.createSDD(sdd1)
			w.cancelSDD(sdd1)
			w.cancelSDD(sdd2)
			w.must(w.transition("", term, "not pursued", nil, lead))
			c := w.collect(w.idFD(), NewSelection(w.idSDD(sdd1), w.idSDD(sdd2)))
			wantPackable(t, c)
			if c.Terminal != term {
				t.Errorf("terminal %q", c.Terminal)
			}
		})
		t.Run(term+" with never-created planned SDDs", func(t *testing.T) {
			w := newWorld(t)
			w.createFD()
			w.approveFD()
			w.must(w.transition("", term, "not pursued", nil, lead))
			wantPackable(t, w.collect(w.idFD(), Selection{}))
		})
		t.Run(term+" with a planned SDD on disk", func(t *testing.T) {
			w := newWorld(t)
			w.createFD()
			w.approveFD()
			w.createSDD(sdd1)
			w.must(w.transition("", term, "not pursued", nil, lead))
			wantBlockers(t, w.collect(w.idFD(), NewSelection(w.idSDD(sdd1))), "sdd_not_cancelled")
		})
	}
}

// N-H: the 002C row "SDD planned/ready -> cancelled" has no parent-FD status
// guard; this pins it through the real contract.Transition (both orders).
func TestCancelSDDUnderRejectedFDThroughRealTransition(t *testing.T) {
	for _, first := range []string{"cancel", "reject"} {
		w := newWorld(t)
		w.createFD()
		w.approveFD()
		w.createSDD(sdd1)
		if first == "cancel" {
			w.cancelSDD(sdd1)
			w.must(w.transition("", contract.StatusRejected, "no", nil, lead))
		} else {
			w.must(w.transition("", contract.StatusRejected, "no", nil, lead))
			if err := w.transition(sdd1, contract.StatusCancelled, "no", nil, planner); err != nil {
				t.Fatalf("002C refuses cancelling an SDD under a rejected FD (escalate to the designer): %v", err)
			}
		}
		c := w.collect(w.idSDD(sdd1), Selection{})
		wantPackable(t, c)
		if c.Terminal != "cancelled" {
			t.Errorf("terminal %q", c.Terminal)
		}
		wantPackable(t, w.collect(w.idFD(), NewSelection(w.idSDD(sdd1))))
	}
}

// ---- legacy ----

func TestCollectLegacy(t *testing.T) {
	type lc struct {
		name  string
		setup func(w *world)
		rules []string
		terms string
		check func(t *testing.T, c *Candidate)
	}
	logicals := func(c *Candidate) []string {
		var out []string
		for _, f := range c.Files {
			out = append(out, f.LogicalPath)
		}
		return out
	}
	cases := []lc{
		{name: "closed", setup: func(w *world) { w.legacyFD("FD-0007", "closed", "done", "cancelled", "failed") }, terms: "closed", check: func(t *testing.T, c *Candidate) {
			if len(c.Files) != 4 {
				t.Errorf("files %v", logicals(c))
			}
		}},
		{name: "rejected with cancelled and failed SDDs", setup: func(w *world) { w.legacyFD("FD-0007", "rejected", "cancelled", "failed") }, terms: "rejected"},
		{name: "abandoned without SDDs", setup: func(w *world) { w.legacyFD("FD-0007", "abandoned") }, terms: "abandoned"},
		{name: "planned SDD blocks", setup: func(w *world) { w.legacyFD("FD-0007", "closed", "done", "planned") }, rules: []string{"legacy_sdd_not_terminal"}},
		{name: "validated SDD blocks", setup: func(w *world) { w.legacyFD("FD-0007", "closed", "validated") }, rules: []string{"legacy_sdd_not_terminal"}},
		{name: "in-progress SDD blocks", setup: func(w *world) { w.legacyFD("FD-0007", "closed", "in-progress") }, rules: []string{"legacy_sdd_not_terminal"}},
		{name: "in-progress FD", setup: func(w *world) { w.legacyFD("FD-0007", "in-progress") }, rules: []string{"not_terminal"}},
		{name: "planned FD", setup: func(w *world) { w.legacyFD("FD-0007", "planned") }, rules: []string{"not_terminal"}},
		{name: "slugged FD file and threat model are members", setup: func(w *world) {
			writeFile(w.t, w.root, ".forgia/fd/FD-0007-my-feature.md", legacyMD("FD-0007", "Slugged", "closed"))
			writeFile(w.t, w.root, ".forgia/fd/FD-0007-threat-model.md", []byte("threat model, no frontmatter needed\n"))
			writeFile(w.t, w.root, ".forgia/sdd/FD-0007/SDD-001.md", legacyMD("SDD-001", "Task", "done"))
		}, terms: "closed", check: func(t *testing.T, c *Candidate) {
			if len(c.Files) != 3 {
				t.Errorf("files %v", logicals(c))
			}
		}},
		{name: "underscore and dot files are excluded and left", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed", "done")
			writeFile(w.t, w.root, ".forgia/sdd/FD-0007/_notes.md", []byte("n"))
			writeFile(w.t, w.root, ".forgia/sdd/FD-0007/.hidden", []byte("n"))
		}, terms: "closed", check: func(t *testing.T, c *Candidate) {
			if len(c.Files) != 2 || len(c.Warnings) != 2 || !hasRule(c.Warnings, "excluded_file_left") {
				t.Errorf("files %v warnings %v", logicals(c), rulesOf(c.Warnings))
			}
		}},
		{name: "YAML SDD", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			writeFile(w.t, w.root, ".forgia/sdd/FD-0007/SDD-001.yaml", []byte("meta:\n  id: SDD-001\n  status: done\n"))
		}, terms: "closed"},
		{name: "subdirectory in the SDD folder", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed", "done")
			w.must(os.MkdirAll(w.abs(".forgia/sdd/FD-0007/sub"), 0o755))
		}, rules: []string{"unexpected_entry"}},
		{name: "no sdd directory", setup: func(w *world) { w.legacyFD("FD-0007", "closed") }, terms: "closed"},
		{name: "two files declare one ID", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			writeFile(w.t, w.root, ".forgia/fd/FD-0007-copy.md", legacyMD("FD-0007", "copy", "closed"))
		}, rules: []string{"duplicate_id"}},
		{name: "ID is also a paired folder", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			w.must(os.MkdirAll(w.abs(".forgia/fd/FD-0007"), 0o755))
		}, rules: []string{"duplicate_id"}},
		{name: "stem names this FD but the id is another", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			writeFile(w.t, w.root, ".forgia/fd/FD-0007-other.md", legacyMD("FD-0099", "other", "closed"))
		}, rules: []string{"legacy_declaration"}},
		{name: "unparsable candidate", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			writeFile(w.t, w.root, ".forgia/fd/FD-0008.md", []byte("no frontmatter at all\n"))
		}, rules: []string{"legacy_unreadable"}},
		{name: "read denied", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			writeFile(w.t, w.root, ".forgia/fd/FD-0007-threat-model.md", []byte("TOP-SECRET-CONTENT"))
			setReadDeny(w.t, w.root, "**/FD-0007-threat-model.md")
		}, rules: []string{"read_denied"}},
		{name: "FD file denied for read", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed", "done")
			setReadDeny(w.t, w.root, "**/FD-0007.md")
		}, rules: []string{"read_denied"}},
		{name: "SDD file denied for read", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed", "done")
			setReadDeny(w.t, w.root, "**/SDD-001.md")
		}, rules: []string{"read_denied"}},
		{name: "SDD file unparsable", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			writeFile(w.t, w.root, ".forgia/sdd/FD-0007/SDD-001.md", []byte("no frontmatter\n"))
		}, rules: []string{"legacy_unreadable"}},
		{name: "symlink in the SDD folder", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed", "done")
			w.must(os.Symlink("SDD-001.md", w.abs(".forgia/sdd/FD-0007/link.txt")))
		}, rules: []string{"unexpected_entry"}},
		{name: "FD file with a status that is not a string", setup: func(w *world) {
			writeFile(w.t, w.root, ".forgia/fd/FD-0007.md", []byte("---\nid: FD-0007\nstatus: 5\n---\nbody\n"))
		}, rules: []string{"not_terminal"}},
		{name: "several files declare the ID with slugs", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed")
			writeFile(w.t, w.root, ".forgia/fd/FD-0007-a.md", legacyMD("FD-0007", "a", "closed"))
			writeFile(w.t, w.root, ".forgia/fd/FD-0007-b.md", legacyMD("FD-0007", "b", "closed"))
		}, rules: []string{"duplicate_id"}},
		{name: "241 byte path", setup: func(w *world) {
			w.legacyFD("FD-0007", "closed", "done")
			writeFile(w.t, w.root, ".forgia/sdd/FD-0007/"+strings.Repeat("a", 241-len("sdd/FD-0007/")), []byte("x"))
		}, rules: []string{"path_invalid"}},
		{name: "member over the limit (lowered)", setup: func(w *world) { w.legacyFD("FD-0007", "closed", "done"); w.k.Limits.MaxMemberBytes = 10 }, rules: []string{"member_too_large"}},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			c.setup(w)
			before := w.tree()
			id := Identity{Kind: KindLegacyFD, ID: "FD-0007"}
			cand, err := Collect(ctx(), w.s, w.s, w.k, id, Selection{})
			if err != nil {
				t.Fatal(err)
			}
			if w.tree() != before {
				t.Error("Collect wrote")
			}
			if len(c.rules) == 0 {
				wantPackable(t, cand)
				if cand.Terminal != c.terms {
					t.Errorf("terminal %q", cand.Terminal)
				}
				if cand.ContractRevision != "" {
					t.Error("a legacy item has no contract revision")
				}
			} else {
				wantBlockers(t, cand, c.rules...)
				for _, b := range cand.Blockers {
					if strings.Contains(b.Message, "TOP-SECRET") {
						t.Error("content in a message")
					}
				}
			}
			if c.check != nil {
				c.check(t, cand)
			}
		})
	}
	t.Run("absent FD", func(t *testing.T) {
		w := newWorld(t)
		if _, err := Collect(ctx(), w.s, w.s, w.k, Identity{Kind: KindLegacyFD, ID: "FD-0007"}, Selection{}); err == nil {
			t.Error("an absent legacy FD is not an error")
		}
	})
}

func TestDiscoverSelectionAndHelpers(t *testing.T) {
	w := newWorld(t)
	w.closedFD()
	w.legacyFD("FD-0007", "closed", "done")
	writeFile(t, w.root, ".forgia/fd/FD-0007-threat-model.md", legacyMD("FD-0007-tm", "TM", "closed"))
	got, err := Discover(ctx(), w.s, w.k)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, id := range got {
		names = append(names, id.Base())
	}
	want := []string{"fd:FD-3fa2", "legacy-fd:FD-0007", "sdd:FD-3fa2/SDD-001", "sdd:FD-3fa2/SDD-002"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("discover %v", names)
	}
	s := NewSelection(w.idSDD(sdd1), w.idFD())
	if !s.Has("sdd:"+testFD+"/SDD-001") || s.Has("sdd:"+testFD+"/SDD-002") || (Selection{}).Has("x") {
		t.Error("Has")
	}
	s2 := s.Without("sdd:" + testFD + "/SDD-001")
	if s2.Has("sdd:"+testFD+"/SDD-001") || !s.Has("sdd:"+testFD+"/SDD-001") || !s2.Has("fd:"+testFD) {
		t.Error("Without must copy")
	}
	if (Selection{}).Without("x").Has("x") {
		t.Error("zero Without")
	}
	b := []contract.Issue{{Rule: "b", Path: "z"}, {Rule: "a", Path: "z"}, {Rule: "a", Path: "y"}, {Rule: "a", Path: "y", Message: "m"}}
	SortBlockers(b)
	if rulesOf(b)[0] != "a" || b[0].Path != "y" || b[0].Message != "" || b[3].Rule != "b" {
		t.Errorf("order %+v", b)
	}
	c := w.collect(w.idSDD(sdd1), Selection{})
	m := ManifestOf(c)
	rev, err := m.Revision()
	if err != nil || !validRev(rev) || m.Kind != KindSDD || m.FD != testFD || len(m.Files) != len(c.Files) {
		t.Errorf("manifest %+v %v", m, err)
	}
	for i := 1; i < len(m.Files); i++ {
		if m.Files[i-1].LogicalPath >= m.Files[i].LogicalPath {
			t.Error("files not sorted")
		}
	}
	// Discover on a vault without fd directories
	w2 := newWorld(t)
	if got, err := Discover(ctx(), w2.s, w2.k); err != nil || len(got) != 0 {
		t.Errorf("empty discover: %v %v", got, err)
	}
}

// O-6: an SDD archived (and pruned) while its FD is still active is packable,
// and afterwards counts as finalized, so the FD can become complete and closed.
func TestSDDArchivedWhileItsFDIsActiveCountsFinalizedAfterwards(t *testing.T) {
	w := newWorld(t)
	w.setup()
	w.finalized(sdd1)
	res := buildArchive(t, w, archiveSpec{Items: []Identity{w.idSDD(sdd1)}, Prune: true})
	if exists(w.root, sddRoot(sdd1)) {
		t.Fatal("the SDD folder was not pruned")
	}
	env := contract.Env{Validator: w.cv, Derived: w.d}
	fdPair, err := contract.Load(ctx(), w.s, w.cv, w.ref(""))
	w.must(err)
	states, err := contract.CollectSDDStates(ctx(), w.s, env, fdPair)
	w.must(err)
	var s1 *contract.SDDState
	for i := range states {
		if states[i].ID == sdd1 {
			s1 = &states[i]
		}
	}
	if s1 == nil || s1.Status.Value != contract.StatusFinalized || s1.ItemRevision != res.Items[0].ItemRevision || s1.ArchivedTerminal != "finalized" {
		t.Fatalf("archived SDD state: %+v", s1)
	}
	// the other planned SDD is cancelled: the FD is complete and closes with the SDD archived and pruned
	w.cancelSDD(sdd2)
	states, err = contract.CollectSDDStates(ctx(), w.s, env, fdPair)
	w.must(err)
	lc, _, _, err := contract.LoadLifecycle(ctx(), w.s, w.cv, w.ref(""))
	w.must(err)
	st, err := contract.EffectiveFD(lc, fdPair.ContractRevision, testFD, states, env.Derived)
	w.must(err)
	if st.Value != contract.StatusComplete {
		t.Fatalf("effective FD status %q", st.Value)
	}
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.Transition(ctx(), tx, env, contract.TransitionRequest{Ref: w.ref(""), To: contract.StatusClosed,
			Actor: lead, Reason: "done", ExpectedRevision: w.lcRev(""), Now: w.now()})
		return err
	}))
}
