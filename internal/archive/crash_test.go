package archive

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Crash runs (C3). A recording pass lists the ordered calls of Kit.Step and of
// the SDD-001 FaultHook (one sequence); then one run per call index crashes at
// that call, Recover runs, and the invariants I1 to I7 are checked.

// callRec numbers the Step and the FaultHook calls as one sequence, runs a
// one-shot action at a Step point and fails the call with errCrash at crashAt.
type callRec struct {
	mu      sync.Mutex
	calls   []string
	crashAt int
	fired   bool
	actions map[string]func()
	acted   map[string]bool
}

func newCallRec(crashAt int, actions map[string]func()) *callRec {
	return &callRec{crashAt: crashAt, actions: actions, acted: map[string]bool{}}
}

func (c *callRec) hit(kind, p string) error {
	c.mu.Lock()
	c.calls = append(c.calls, kind+":"+p)
	n := len(c.calls)
	var act func()
	if kind == "step" {
		if a, ok := c.actions[p]; ok && !c.acted[p] {
			act = a
			c.acted[p] = true
		}
	}
	c.mu.Unlock()
	if act != nil {
		act()
	}
	if c.crashAt > 0 && n == c.crashAt {
		c.mu.Lock()
		c.fired = true
		c.mu.Unlock()
		return errCrash
	}
	return nil
}

func (c *callRec) stepHook() StepHook {
	return StepFunc(func(p string) error { return c.hit("step", p) })
}
func (c *callRec) faultHook() vault.FaultHook {
	return func(p string) error { return c.hit("fault", p) }
}

// attach returns the hooked store and kit of w.
func (c *callRec) attach(w *world) (*vault.Store, Kit) {
	k := w.k
	k.Step = c.stepHook()
	return w.s.WithFaultHook(c.faultHook()), k
}

func (c *callRec) stepPoints() []string {
	var out []string
	for _, x := range c.calls {
		if p, ok := strings.CutPrefix(x, "step:"); ok {
			out = append(out, p)
		}
	}
	return out
}

func (c *callRec) count(point string) int {
	n := 0
	for _, p := range c.stepPoints() {
		if p == point {
			n++
		}
	}
	return n
}

func (c *callRec) didAct() bool {
	for _, v := range c.acted {
		if v {
			return true
		}
	}
	return false
}

// crashBase returns a copy of the world that build produced (built once per
// process, copied for every run).
func crashBase(t *testing.T, key string, build func(m *world)) *world {
	t.Helper()
	cacheMu.Lock()
	cw, ok := cacheMap[key]
	if !ok {
		root, err := os.MkdirTemp("", "archive-crash-")
		if err != nil {
			cacheMu.Unlock()
			t.Fatal(err)
		}
		m := newWorldAt(t, root)
		build(m)
		_ = m.s.Close()
		cw = &cachedWorld{dir: root, clock: m.clock, packSeq: m.packSeq, txnSeq: m.txnSeq}
		cacheMap[key] = cw
	}
	cacheMu.Unlock()
	dst := t.TempDir()
	copyTree(t, cw.dir, dst)
	s, err := vault.OpenStore(dst)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	w := openWorld(t, s, s.RootPath())
	w.clock, w.packSeq, w.txnSeq = cw.clock, cw.packSeq, cw.txnSeq
	return w
}

// catalogSet is the normalized catalog of the archive: every catalog item
// without txn and archived_at, plus the member lines of every pack index
// (pack names and index metadata are normalized away).
func (w *world) catalogSet() string {
	w.t.Helper()
	var lines []string
	for _, rel := range w.listRel(catalogDir) {
		var m map[string]any
		if err := json.Unmarshal(readFile(w.t, w.root, catalogDir+"/"+rel), &m); err != nil {
			w.t.Fatalf("%s: %v", rel, err)
		}
		delete(m, "txn")
		delete(m, "archived_at")
		b, _ := json.Marshal(m)
		lines = append(lines, "item "+rel+" "+string(b))
	}
	for _, rel := range w.listRel(packsDir) {
		name, ok := strings.CutSuffix(rel, ".index.json")
		if !ok {
			continue
		}
		ix, err := ParseIndex(w.k.Schemas, name, readFile(w.t, w.root, packsDir+"/"+rel))
		if err != nil {
			w.t.Fatalf("index %s: %v", rel, err)
		}
		for _, m := range ix.Members {
			lines = append(lines, fmt.Sprintf("member %s %s %d", m.Member, m.SHA256, m.Size))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// sourceBaseline lists the active files of the identities before an operation.
func (w *world) sourceBaseline(ids []Identity) []SourceFile {
	w.t.Helper()
	sel := NewSelection(ids...)
	var out []SourceFile
	for _, id := range ids {
		out = append(out, w.collect(id, sel).Files...)
	}
	return out
}

// readableThroughCatalog reports whether a file with this logical path and
// digest is catalogued, located and read back with the same digest.
func (w *world) readableThroughCatalog(rs *Resolver, ids []Identity, logical, digest string) bool {
	for _, id := range ids {
		items, err := ReadCatalog(ctx(), w.s, w.k, id)
		if err != nil {
			continue
		}
		for _, it := range items {
			has := false
			for _, f := range it.Files {
				if f.LogicalPath == logical && f.SHA256 == digest {
					has = true
				}
			}
			if !has {
				continue
			}
			item := &Item{CatalogItem: it, Rel: ItemRel(Identity{Kind: it.Kind, FD: it.FD, ID: it.ID}, it.ItemRevision)}
			l, err := rs.Locate(ctx(), item)
			if err != nil {
				continue
			}
			b, err := rs.ReadFile(ctx(), l, logical)
			if err == nil && sha(b) == digest {
				return true
			}
		}
	}
	return false
}

// noLeftoverTemps asserts I7 over the whole vault: no .tmp-* anywhere and no
// tmp/<txn>/ directory.
func (w *world) noLeftoverTemps() {
	w.t.Helper()
	_ = filepath.WalkDir(filepath.Join(w.root, ".forgia"), func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), ".tmp-") {
			rel, _ := filepath.Rel(w.root, p)
			w.t.Errorf("I7: leftover temporary %s", rel)
		}
		return nil
	})
	if ents, err := os.ReadDir(w.abs(tmpDir)); err == nil && len(ents) > 0 {
		w.t.Errorf("I7: tmp/ is not empty: %v", ents)
	}
}

// crashScn is one scenario of the crash table.
type crashScn struct {
	name string
	base func(t *testing.T) *world
	ids  []Identity
	// op runs the operation under the recorder and returns its error.
	op func(w *world, c *callRec) error
	// recordOK accepts the error of the uninterrupted recording pass.
	recordOK func(err error) bool
	// crashOK accepts the error of a run that crashed (besides errCrash).
	crashOK func(err error) bool
	// actions returns the one-shot step actions (nil for none).
	actions func(w *world) map[string]func()
	// rerun repeats the request after Recover.
	rerun func(w *world) error
	// prepare applies the effect of the actions up front (the reference of a
	// scenario whose actions changed the world); nil when there is none.
	prepare func(w *world)
	// extraAllowed lists digests an active source may legitimately have.
	extraAllowed func(w *world) map[string][]string
	// selfRecover marks the scenario whose operation under test is Recover.
	selfRecover bool
	// unresolved lists the baseline identities whose item_unresolved error of
	// Verify is tolerated between Recover and the repeated request: the base
	// state holds a lost pack (S2: FD-0001) or a foreign catalog file whose pack
	// was quarantined by the conflict abort (S5b: the planted item; decision 8:
	// the repeated pack restores it). Any other identity is an I4 failure, and
	// Verify is strict after the repeated request.
	unresolved []Identity
}

type crashStats struct {
	mu        sync.Mutex
	runs      map[string]int
	calls     map[string]int
	seenSteps map[string]bool
	abortActs map[string]int
	acted     map[string]int
}

var crashTotals = &crashStats{runs: map[string]int{}, calls: map[string]int{}, seenSteps: map[string]bool{}, abortActs: map[string]int{}, acted: map[string]int{}}

func (cs *crashStats) note(name string, c *callRec) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.calls[name] = len(c.calls)
	for _, p := range c.stepPoints() {
		cs.seenSteps[p] = true
		if strings.HasSuffix(p, ".abort.after_action") {
			cs.abortActs[name]++
		}
	}
}

// reference returns the catalog set of an uninterrupted run of the scenario
// (with the actions applied up front when modified is true).
func (sc *crashScn) reference(t *testing.T, modified bool) string {
	t.Helper()
	w := sc.base(t)
	if modified {
		sc.prepare(w)
	}
	c := newCallRec(0, nil)
	if err := sc.op(w, c); err != nil && !sc.refOK(err) {
		t.Fatalf("%s reference: %v", sc.name, err)
	}
	w.mustRecover()
	if sc.rerun != nil {
		if err := sc.rerun(w); err != nil {
			t.Fatalf("%s reference rerun: %v", sc.name, err)
		}
	}
	return w.catalogSet()
}

func (sc *crashScn) refOK(err error) bool { return sc.recordOK != nil && sc.recordOK(err) }

// unresolvedIsBaseline reports whether is is the item_unresolved error of one
// of the baseline identities (the catalog item file is under that identity).
func unresolvedIsBaseline(is contract.Issue, baseline []Identity) bool {
	if is.Rule != "item_unresolved" {
		return false
	}
	for _, id := range baseline {
		if strings.HasPrefix(is.Path, catalogDirOf(id)+"/") {
			return true
		}
	}
	return false
}

func TestI4RelaxationOnlyForBaselineIdentities(t *testing.T) {
	t.Parallel()
	base := []Identity{legacyID("FD-0001")}
	mk := func(rule string, id Identity) contract.Issue {
		return contract.Issue{Rule: rule, Severity: "error", Path: ItemRel(id, "r1")}
	}
	if !unresolvedIsBaseline(mk("item_unresolved", legacyID("FD-0001")), base) {
		t.Error("the baseline identity is not tolerated")
	}
	if unresolvedIsBaseline(mk("item_unresolved", legacyID("FD-0002")), base) {
		t.Error("another identity is tolerated")
	}
	if unresolvedIsBaseline(mk("item_unresolved", legacyID("FD-00011")), base) {
		t.Error("an identity sharing a name prefix is tolerated")
	}
	if unresolvedIsBaseline(mk("pack_missing", legacyID("FD-0001")), base) {
		t.Error("another rule is tolerated")
	}
	if unresolvedIsBaseline(mk("item_unresolved", legacyID("FD-0001")), nil) {
		t.Error("nothing is tolerated without a baseline")
	}
}

func strideFor(n int) int {
	if testing.Short() && n > 24 {
		return (n + 11) / 12
	}
	return 1
}

func (sc *crashScn) run(t *testing.T) (calls []string) {
	// the recording pass
	rw := sc.base(t)
	var actions map[string]func()
	if sc.actions != nil {
		actions = sc.actions(rw)
	}
	rec := newCallRec(0, actions)
	err := sc.op(rw, rec)
	if sc.recordOK == nil {
		if err != nil {
			t.Fatalf("%s recording pass: %v", sc.name, err)
		}
	} else if err != nil && !sc.recordOK(err) {
		t.Fatalf("%s recording pass: %v", sc.name, err)
	}
	crashTotals.note(sc.name, rec)
	n := len(rec.calls)
	if n == 0 {
		t.Fatalf("%s: the recording pass reported no call", sc.name)
	}
	refs := map[bool]string{}
	reference := func(modified bool) string {
		if r, ok := refs[modified]; ok {
			return r
		}
		r := sc.reference(t, modified)
		refs[modified] = r
		return r
	}
	stride := strideFor(n)
	for k := 1; k <= n; k += stride {
		k := k
		name := fmt.Sprintf("%s/k%03d_%s", sc.name, k, strings.ReplaceAll(rec.calls[k-1], ":", "_"))
		t.Run(name, func(t *testing.T) {
			w := sc.base(t)
			baseline := w.sourceBaseline(sc.ids)
			if len(baseline) == 0 {
				t.Fatal("the scenario has no source file to protect")
			}
			var acts map[string]func()
			if sc.actions != nil {
				acts = sc.actions(w)
			}
			c := newCallRec(k, acts)
			if err := sc.op(w, c); err == nil {
				t.Fatalf("call %d (%s): the run did not crash", k, rec.calls[k-1])
			} else if !errors.Is(err, errCrash) && (sc.crashOK == nil || !sc.crashOK(err)) {
				t.Fatalf("call %d (%s): unexpected error %v", k, rec.calls[k-1], err)
			}
			if !c.fired {
				t.Fatalf("call %d (%s) was never reached (calls: %v)", k, rec.calls[k-1], c.calls)
			}
			crashTotals.mu.Lock()
			crashTotals.runs[sc.name]++
			if c.didAct() {
				crashTotals.acted[sc.name]++
			}
			crashTotals.mu.Unlock()
			w.checkAfterCrash(t, sc, baseline, c, reference)
		})
	}
	return rec.calls
}

func (w *world) checkAfterCrash(t *testing.T, sc *crashScn, baseline []SourceFile, c *callRec, reference func(bool) string) {
	t.Helper()
	w.mustRecover() // for S4 the crash was inside Recover: it runs again
	extra := map[string][]string{}
	if sc.extraAllowed != nil && c.didAct() {
		extra = sc.extraAllowed(w)
	}
	// I1: no content loss
	rs := NewResolver(w.s, w.k)
	for _, f := range baseline {
		if b, err := os.ReadFile(w.abs(f.Rel)); err == nil {
			d := sha(b)
			ok := d == f.SHA256
			for _, e := range extra[f.Rel] {
				ok = ok || d == e
			}
			if ok || w.readableThroughCatalog(rs, sc.ids, f.LogicalPath, f.SHA256) {
				continue
			}
			t.Errorf("I1: %s is active with an unknown digest and not catalogued", f.Rel)
			continue
		}
		if !w.readableThroughCatalog(rs, sc.ids, f.LogicalPath, f.SHA256) {
			t.Errorf("I1: %s is neither active nor readable through the catalog", f.Rel)
		}
	}
	// I2, I3: terminal journals, packs and indexes pair up
	w.assertClean()
	// I7
	w.noLeftoverTemps()
	// I4
	rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true})
	if err != nil {
		t.Fatalf("I4: %v", err)
	}
	for _, is := range rep.Issues {
		if is.Severity == "error" && !unresolvedIsBaseline(is, sc.unresolved) {
			t.Errorf("I4: verify reports %+v", is)
		}
	}
	// I5: a second Recover is a no-op byte for byte
	before := w.tree()
	r2 := w.mustRecover()
	if len(r2.Journals) != 0 || len(r2.Orphans) != 0 || w.tree() != before {
		t.Errorf("I5: the second recover did something: %+v", r2)
	}
	// I6: the same request ends with the catalog set of an uninterrupted run
	if sc.rerun != nil {
		if err := sc.rerun(w); err != nil {
			t.Fatalf("I6: rerun: %v", err)
		}
		w.mustRecover()
		got, want := w.catalogSet(), reference(c.didAct() && sc.prepare != nil)
		if got != want {
			t.Errorf("I6: catalog set differs from the uninterrupted run\n got: %s\nwant: %s", got, want)
		}
		w.assertClean()
		rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true})
		if err != nil || !rep.Verified {
			t.Errorf("I4 after the repeated request: %v %+v", err, rep)
		}
	}
}

// ---- scenario builders ----

func buildS1(m *world) {
	m.closedFD()
	m.legacyFD("FD-0007", "closed", "done", "cancelled")
	writeFile(m.t, m.root, ".forgia/fd/FD-0007-threat-model.md", legacyMD("FD-0007-tm", "Threat model", "closed"))
}

func s1Refs(w *world) []string {
	return []string{sddRef(sdd1), sddRef(sdd2), fdRef(), lgRef("FD-0007")}
}

func (w *world) s1IDs() []Identity {
	return []Identity{w.idSDD(sdd1), w.idSDD(sdd2), w.idFD(), legacyID("FD-0007")}
}

var s1Members struct {
	once sync.Once
	n    int
}

// s1Limits lowers MaxMembers so that the four items need at least two packs.
func s1Limits(w *world) Limits {
	s1Members.once.Do(func() {
		sel := NewSelection(w.s1IDs()...)
		total, largest := 0, 0
		for _, id := range w.s1IDs() {
			n := len(w.collect(id, sel).Files)
			total += n
			if n > largest {
				largest = n
			}
		}
		m := total / 2
		if m < largest {
			m = largest
		}
		s1Members.n = m
	})
	return Limits{MaxMembers: s1Members.n}
}

func packOp(prune bool, refs func(w *world) []string, lim func(w *world) Limits) func(w *world, c *callRec) error {
	return func(w *world, c *callRec) error {
		s, k := c.attach(w)
		if lim != nil {
			k.Limits = lim(w)
		}
		_, err := Pack(ctx(), s, k, PackRequest{Identities: refs(w), Prune: prune, Now: w.now()})
		return err
	}
}

func packRerun(prune bool, refs func(w *world) []string, lim func(w *world) Limits) func(w *world) error {
	return func(w *world) error {
		k := w.k
		if lim != nil {
			k.Limits = lim(w)
		}
		_, err := Pack(ctx(), w.s, k, PackRequest{Identities: refs(w), Prune: prune, Now: w.now()})
		// a request whose items were fully archived and pruned has nothing active
		// left: the archive state is what is compared
		if err != nil {
			if r, _ := RuleOf(err); r == "item_not_found" || strings.Contains(err.Error(), "no legacy FD file declares") || strings.Contains(err.Error(), "not found") {
				return nil
			}
		}
		return err
	}
}

func isRule(rules ...string) func(error) bool {
	return func(err error) bool {
		r, _ := RuleOf(err)
		for _, x := range rules {
			if r == x {
				return true
			}
		}
		return false
	}
}

func scnS1(t *testing.T) *crashScn {
	base := func(t *testing.T) *world { return crashBase(t, "crash/s1", buildS1) }
	return &crashScn{
		name: "S1", base: base,
		ids:   base(t).s1IDs(),
		op:    packOp(true, s1Refs, s1Limits),
		rerun: packRerun(true, s1Refs, s1Limits),
	}
}

func buildS2(m *world) {
	for _, id := range []string{"FD-0001", "FD-0002", "FD-0003"} {
		m.legacyFD(id, "closed", "done")
	}
	// FD-0001 packed, then its pack and index lost: restore
	r := m.mustPack(false, lgRef("FD-0001"))
	m.must(osRemove(m.abs(PackRel(r.Packs[0].Name))))
	m.must(osRemove(m.abs(IndexRel(r.Packs[0].Name))))
	// FD-0002 packed and kept active: catalogued
	m.mustPack(false, lgRef("FD-0002"))
	// FD-0003 stays new
}

func s2Refs(*world) []string { return []string{lgRef("FD-0001"), lgRef("FD-0002"), lgRef("FD-0003")} }

func scnS2(t *testing.T) *crashScn {
	base := func(t *testing.T) *world { return crashBase(t, "crash/s2", buildS2) }
	return &crashScn{
		name: "S2", base: base,
		ids:        []Identity{legacyID("FD-0001"), legacyID("FD-0002"), legacyID("FD-0003")},
		op:         packOp(true, s2Refs, nil),
		rerun:      packRerun(true, s2Refs, nil),
		unresolved: []Identity{legacyID("FD-0001")},
	}
}

// repack worlds: three legacy FDs, each packed alone (three packs).
func buildS3(m *world) {
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("FD-%04d", i)
		m.legacyFD(id, "closed", "done")
		m.mustPack(false, lgRef(id))
	}
}

func s3IDs() []Identity {
	return []Identity{legacyID("FD-0001"), legacyID("FD-0002"), legacyID("FD-0003")}
}

func repackOp(w *world, c *callRec) error {
	s, k := c.attach(w)
	k.Limits = Limits{MaxMembers: 4} // two items per target pack: three packs into two
	_, err := Repack(ctx(), s, k, RepackRequest{All: true, Now: w.now()})
	return err
}

func repackRerun(w *world) error {
	k := w.k
	k.Limits = Limits{MaxMembers: 4}
	_, err := Repack(ctx(), w.s, k, RepackRequest{All: true, Now: w.now()})
	return err
}

func scnS3(t *testing.T) *crashScn {
	base := func(t *testing.T) *world { return crashBase(t, "crash/s3", buildS3) }
	return &crashScn{name: "S3", base: base, ids: s3IDs(), op: repackOp, rerun: repackRerun}
}

// S4: Recover itself. A pack that crashed after commit (prune pending) plus a
// stray temporary file and an orphan pack that the sweep handles.
func buildS4(m *world) {
	buildS1(m)
	m.crashedAt("pack.committed.after_journal", 1, true, s1Refs(m)...)
	m.plantFile(packsDir+"/.tmp-0123456789abcdef", []byte("t"))
	m.plantFile(PackRel("pack-20261205-ffffffff"), []byte("not a pack"))
}

func scnS4(t *testing.T) *crashScn {
	base := func(t *testing.T) *world { return crashBase(t, "crash/s4", buildS4) }
	return &crashScn{
		name: "S4", base: base, ids: base(t).s1IDs(), selfRecover: true,
		op: func(w *world, c *callRec) error {
			s, k := c.attach(w)
			_, err := Recover(ctx(), s, k, RecoverRequest{Now: w.now()})
			return err
		},
		rerun: packRerun(true, s1Refs, nil),
	}
}

// S5a: a hook at pack.build.after_pack edits one active source.
func buildS5(m *world) {
	m.legacyFD("FD-0007", "closed", "done", "cancelled")
	m.legacyFD("FD-0008", "closed", "done")
}

const s5aFile = ".forgia/sdd/FD-0007/SDD-001.md"

var s5aEdited = append(legacyMD("SDD-001", "Legacy task", "done"), []byte("edited\n")...)

func s5Refs(*world) []string { return []string{lgRef("FD-0007"), lgRef("FD-0008")} }

func s5Limits(*world) Limits { return Limits{MaxMembers: 4} }

func scnS5a(t *testing.T) *crashScn {
	base := func(t *testing.T) *world { return crashBase(t, "crash/s5", buildS5) }
	return &crashScn{
		name: "S5a", base: base, ids: []Identity{legacyID("FD-0007"), legacyID("FD-0008")},
		op:       packOp(true, s5Refs, s5Limits),
		rerun:    packRerun(true, s5Refs, s5Limits),
		recordOK: isRule("source_changed"),
		crashOK:  isRule("source_changed"),
		actions: func(w *world) map[string]func() {
			return map[string]func(){"pack.build.after_pack": func() { w.plantFile(s5aFile, s5aEdited) }}
		},
		prepare:      func(w *world) { w.plantFile(s5aFile, s5aEdited) },
		extraAllowed: func(w *world) map[string][]string { return map[string][]string{s5aFile: {sha(s5aEdited)}} },
	}
}

// S5b: a hook at pack.published.after_journal plants a foreign catalog file
// with different bytes (same content, other archived_at and txn).
// s5bPlanted is the item whose catalog file S5b plants (the first journal item).
const s5bPlanted = "FD-0007"

func scnS5b(t *testing.T) *crashScn {
	base := func(t *testing.T) *world { return crashBase(t, "crash/s5", buildS5) }
	return &crashScn{
		name: "S5b", base: base, ids: []Identity{legacyID("FD-0007"), legacyID("FD-0008")},
		op:         packOp(true, s5Refs, s5Limits),
		rerun:      packRerun(true, s5Refs, s5Limits),
		recordOK:   isRule("catalog_conflict"),
		crashOK:    isRule("catalog_conflict"),
		unresolved: []Identity{legacyID(s5bPlanted)},
		actions: func(w *world) map[string]func() {
			return map[string]func(){"pack.published.after_journal": func() {
				j := w.onlyJournalLast()
				ji := j.Items[0]
				if ji.Identity != lgRef(s5bPlanted) {
					w.t.Fatalf("S5b plants the catalog file of %s, the baseline names %s", ji.Identity, s5bPlanted)
				}
				id, _ := ParseIdentity(ji.Identity)
				it, err := NewCatalogItem(id, ji.ItemRevision, ji.Sequence, ji.Terminal, "", "2020-01-01T00:00:00Z", j.Txn, filesOfRev(w, j, ji))
				w.must(err)
				b, err := MarshalItem(it)
				w.must(err)
				w.plantFile(ItemRel(id, ji.ItemRevision), b)
			}}
		},
	}
}

// S5c: a hook at repack.published.after_journal rewrites one new index
// without a member, so the safety check ends in retire_unsafe.
func scnS5c(t *testing.T) *crashScn {
	base := func(t *testing.T) *world { return crashBase(t, "crash/s3", buildS3) }
	return &crashScn{
		name: "S5c", base: base, ids: s3IDs(), op: repackOp, rerun: repackRerun,
		recordOK: isRule("retire_unsafe"),
		crashOK:  isRule("retire_unsafe"),
		actions: func(w *world) map[string]func() {
			return map[string]func(){"repack.published.after_journal": func() {
				j := w.onlyJournalLast()
				name := j.Packs[0].Name
				ix, err := ParseIndex(w.k.Schemas, name, readFile(w.t, w.root, IndexRel(name)))
				w.must(err)
				ms := append([]MemberRef(nil), ix.Members[:len(ix.Members)-1]...)
				ix2, err := NewPackIndex(name, ix.PackSHA256, ix.PackSize, ix.Txn, ix.CreatedAt, ms)
				w.must(err)
				b, err := MarshalIndex(ix2)
				w.must(err)
				w.plantFileOver(IndexRel(name), b)
			}}
		},
	}
}

// ---- the tests ----

func TestCrashRunsPerCallIndex(t *testing.T) {
	t.Parallel()
	crashTotals.mu.Lock()
	crashTotals.runs, crashTotals.calls, crashTotals.seenSteps = map[string]int{}, map[string]int{}, map[string]bool{}
	crashTotals.abortActs, crashTotals.acted = map[string]int{}, map[string]int{}
	crashTotals.mu.Unlock()
	scns := []func(*testing.T) *crashScn{scnS1, scnS2, scnS3, scnS4, scnS5a, scnS5b, scnS5c}
	// the scenarios run in parallel; the group returns when all are done
	t.Run("scenarios", func(t *testing.T) {
		for _, mk := range scns {
			sc := mk(t)
			t.Run(sc.name, func(t *testing.T) {
				t.Parallel()
				sc.run(t)
			})
		}
	})
	crashTotals.mu.Lock()
	defer crashTotals.mu.Unlock()
	total := 0
	for _, n := range crashTotals.runs {
		total += n
	}
	t.Logf("crash runs %v (total %d); recorded calls %v; abort actions %v; runs after the hook action %v", crashTotals.runs, total, crashTotals.calls, crashTotals.abortActs, crashTotals.acted)
	if testing.Short() {
		return
	}
	if total < 60 {
		t.Errorf("only %d distinct crash runs, want at least 60", total)
	}
	if crashTotals.calls["S1"] < 24 || crashTotals.calls["S3"] < 14 {
		t.Errorf("recorded calls S1=%d S3=%d, want at least 24 and 14", crashTotals.calls["S1"], crashTotals.calls["S3"])
	}
	abort := crashTotals.abortActs["S5a"] + crashTotals.abortActs["S5b"] + crashTotals.abortActs["S5c"]
	if abort < 6 {
		t.Errorf("only %d abort actions across S5a-S5c, want at least 6", abort)
	}
	for _, s := range []string{"S5a", "S5b", "S5c"} {
		if crashTotals.acted[s] == 0 {
			t.Errorf("no crash run of %s followed the hook action", s)
		}
	}
	for _, s := range []string{"S1", "S2", "S3", "S4", "S5a", "S5b", "S5c"} {
		if crashTotals.runs[s] == 0 {
			t.Errorf("scenario %s ran no crash run", s)
		}
	}
	// point completeness (each recording pass reports its points; no point is waived)
	table := map[string]bool{"recover.after_action": true}
	for p := range packPoints {
		table[p] = true
	}
	for p := range repackPoints {
		table[p] = true
	}
	for p := range table {
		if !crashTotals.seenSteps[p] {
			t.Errorf("point %s is in the table of section 3 but no recording pass reported it", p)
		}
	}
	for p := range crashTotals.seenSteps {
		if !table[p] {
			t.Errorf("point %s was reported but is not in the table of section 3", p)
		}
	}
}

// A crash inside the abort of a conflicted transaction (index already moved to
// quarantine/<txn>/) must not leave a journal that recovery cannot finish: the
// recovery used to create the index again, hit the conflict again and fail on
// the move (the target exists in quarantine).
func TestRecoverResumesAnInterruptedConflictAbort(t *testing.T) {
	for n := 1; n <= 2; n++ {
		t.Run(fmt.Sprintf("crash at abort action %d", n), func(t *testing.T) {
			sc := scnS5b(t)
			w := sc.base(t)
			c := newCallRec(0, sc.actions(w))
			nth := n
			w.k.Step = StepFunc(func(p string) error {
				_ = c.hit("step", p)
				if p == "pack.abort.after_action" {
					nth--
					if nth == 0 {
						return errCrash
					}
				}
				return nil
			})
			_, err := Pack(ctx(), w.s, w.k, PackRequest{Identities: s5Refs(w), Prune: true, Now: w.now()})
			w.noHooks()
			if err == nil {
				t.Fatal("the run did not fail")
			}
			rep, err := w.recoverNow()
			if err != nil {
				t.Fatalf("recover after a crash inside the abort: %v", err)
			}
			if len(rep.Journals) != 1 || rep.Journals[0].To != "aborted" {
				t.Fatalf("%+v", rep.Journals)
			}
			w.assertClean()
			if rep := w.mustRecover(); len(rep.Journals) != 0 {
				t.Fatalf("second recover: %+v", rep)
			}
			// the active sources are intact and a repeated pack succeeds
			if !exists(w.root, ".forgia/fd/FD-0007.md") {
				t.Fatal("sources touched")
			}
			res := w.mustPack(true, s5Refs(w)...)
			for _, it := range res.Items {
				w.mustResolve(w.refOf(it))
			}
		})
	}
}

// A crash inside the abort of an INDEX conflict (decision 8): the foreign
// index stays where it is while the journal recovery resumes the abort, the
// own packs are in quarantine/<txn>/ and the journal ends aborted. The crash is
// injected at every abort action of the run. The orphan sweep that follows in
// the same Recover may move the pack-less foreign index (row J-O2) into
// quarantine/recover-* and report it, never into quarantine/<txn>/.
func TestRecoverResumesAnInterruptedIndexConflictAbort(t *testing.T) {
	crashes := 0
	for n := 1; n <= 12; n++ {
		stop := false
		t.Run(fmt.Sprintf("crash at abort action %d", n), func(t *testing.T) {
			w := crashBase(t, "crash/s5", buildS5)
			var txn, foreignRel string
			var foreign []byte
			plant := func() {
				j := w.onlyJournalLast()
				txn = j.Txn
				jp := j.Packs[0]
				info, err := VerifyPack(ctx(), w.s, w.k, PackRel(jp.Name), PackExpect{}, Limits{})
				w.must(err)
				ix, err := NewPackIndex(jp.Name, jp.PackSHA256, jp.Size, "tx-20200101T000000Z-deadbeef", "2020-01-01T00:00:00Z", info.Members)
				w.must(err)
				foreign, err = MarshalIndex(ix)
				w.must(err)
				foreignRel = IndexRel(jp.Name)
				w.plantFile(foreignRel, foreign)
			}
			crashed := false
			nth := n
			w.k.Step = StepFunc(func(p string) error {
				if p == "pack.published.after_journal" {
					plant()
				}
				if p == "pack.abort.after_action" {
					nth--
					if nth == 0 {
						crashed = true
						return errCrash
					}
				}
				return nil
			})
			_, err := Pack(ctx(), w.s, w.k, PackRequest{Identities: s5Refs(w), Prune: true, Now: w.now()})
			w.noHooks()
			if !crashed {
				if rule, _ := RuleOf(err); rule != "index_conflict" {
					t.Fatalf("no crash and not an index conflict: %v", err)
				}
				stop = true
				return
			}
			crashes++
			rep, err := w.recoverNow()
			w.noHooks()
			if err != nil {
				t.Fatalf("recover: %v", err)
			}
			if len(rep.Journals) != 1 || rep.Journals[0].To != "aborted" {
				t.Fatalf("%+v", rep.Journals)
			}
			if fileExists(w.abs(quarantine + "/" + txn + "/" + path.Base(foreignRel))) {
				t.Errorf("the foreign index is in quarantine/%s/", txn)
			}
			// the foreign bytes survive: in packs/, or, moved by the sweep (J-O2)
			// and reported, in quarantine/recover-*
			if b, err := os.ReadFile(w.abs(foreignRel)); err == nil {
				if !bytes.Equal(b, foreign) {
					t.Error("the foreign index was changed")
				}
			} else {
				found := false
				for _, o := range rep.Orphans {
					if o.Path == foreignRel && strings.HasPrefix(o.To, quarantine+"/recover-") {
						found = bytes.Equal(readFile(t, w.root, o.To), foreign)
					}
				}
				if !found {
					t.Errorf("the foreign index is gone and not reported by the sweep: %+v", rep.Orphans)
				}
			}
			// own packs are in quarantine/<txn>/ and nowhere else
			j := w.journals()[0].Journal
			for _, jp := range j.Packs {
				if !fileExists(w.abs(quarantine + "/" + txn + "/" + jp.Name + ".zip")) {
					t.Errorf("own pack %s is not in quarantine/%s/", jp.Name, txn)
				}
				if fileExists(w.abs(PackRel(jp.Name))) {
					t.Errorf("own pack %s is still in packs/", jp.Name)
				}
			}
			// I1: the active sources are intact
			for _, f := range []string{".forgia/fd/FD-0007.md", ".forgia/fd/FD-0008.md"} {
				if !exists(w.root, f) {
					t.Errorf("I1: %s is gone", f)
				}
			}
			// I2, I3, I7, I5
			w.assertClean()
			w.noLeftoverTemps()
			before := w.tree()
			if r2 := w.mustRecover(); len(r2.Journals) != 0 || len(r2.Orphans) != 0 || w.tree() != before {
				t.Errorf("I5: the second recover did something: %+v", r2)
			}
			// I6, I4: a repeated pack succeeds and verification is clean
			res := w.mustPack(true, s5Refs(w)...)
			for _, it := range res.Items {
				w.mustResolve(w.refOf(it))
			}
			w.mustRecover()
			w.assertClean()
			rv, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true})
			if err != nil || !rv.Verified {
				t.Errorf("I4: %v %+v", err, rv)
			}
		})
		if stop {
			break
		}
	}
	if crashes < 1 {
		t.Fatal("no crash run happened")
	}
}
