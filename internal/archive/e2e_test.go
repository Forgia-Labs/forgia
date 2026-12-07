package archive

import (
	"fmt"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// E2E-1 (C3): the release instruction on the real contract, records and wired
// derived libraries and the real Pack, Repack and Recover: locate and read an
// archived FD or SDD by identity and revision and through release indexes,
// with references still valid after rotation (repack and retire), and recovery
// after an interrupted pack and an interrupted repack.

// failedAttempt opens an attempt, reports a failure and rejects it.
func (w *world) failedAttempt(sdd, attempt string) {
	w.t.Helper()
	_, err := w.open(sdd, attempt, "")
	w.must(err)
	rev := w.contractRev(sdd)
	rp := obj{"attempt": attempt, "contract_revision": rev, "actor": actorMap(executor), "outcome": "failed",
		"code_revision": obj{"vcs": "git", "commit": "0123abc", "dirty": false},
		"changes":       list(),
		"environment":   obj{"os": "darwin", "arch": "arm64", "toolchains": list(obj{"name": "go", "version": "1.25.14"})},
		"tests":         list(obj{"id": "T-1", "command": "go test ./...", "result": "fail", "evidence": "red"}),
		"criteria":      list(obj{"id": "AC-1", "claim": "not-met", "evidence": "no storage yet"}, obj{"id": "AC-2", "claim": "not-met", "evidence": "no storage yet"}),
		"decisions":     list(), "missing_evidence": list(), "deviations": list(),
		"problems":    list("the store design did not hold"),
		"escalations": list(), "artifacts": list()}
	_, err = w.payloadOp(sdd, records.Report, rp)
	w.must(err)
	_, err = w.payloadOp(sdd, records.Decide, obj{"attempt": attempt, "decision": "rejected", "actor": actorMap(lead), "human_approval": false, "reason": "the design did not hold", "reviewed_rounds": 0})
	w.must(err)
}

// e2e holds the scenario state.
type e2e struct {
	*world
	want     map[string]string // logical path -> digest of the watched files
	releases map[string][]byte // release name -> bytes at creation
	items    map[string]ItemResult
	known    []string // identity@revision of every item that must resolve to the end
}

// resolveAll resolves and reads every known item by identity@revision and
// through the releases r-1 and r-2 (unchanged bytes), with a given resolver.
func (e *e2e) checkAll(rs *Resolver, label string) {
	e.t.Helper()
	for _, ref := range e.known {
		it, err := rs.Item(ctx(), ref)
		if err != nil {
			e.t.Fatalf("%s: %s: %v", label, ref, err)
		}
		l, err := rs.Locate(ctx(), it)
		if err != nil {
			e.t.Fatalf("%s: %s: %v", label, ref, err)
		}
		readAll(e.t, rs, l)
	}
	for name, b := range e.releases {
		got, err := rs.Release(ctx(), name)
		if err != nil {
			e.t.Fatalf("%s: release %s: %v", label, name, err)
		}
		for _, it := range got.Items {
			readAll(e.t, rs, &Located{Files: it.Files})
		}
		if string(readFile(e.t, e.root, releaseRel(name))) != string(b) {
			e.t.Fatalf("%s: the release index %s changed", label, name)
		}
	}
}

func (e *e2e) remember(res *PackResult) {
	for _, it := range res.Items {
		e.items[it.Identity+"@"+it.ItemRevision] = it
		ref := it.Identity + "@" + it.ItemRevision
		for _, k := range e.known {
			if k == ref {
				ref = ""
			}
		}
		if ref != "" {
			e.known = append(e.known, ref)
		}
	}
}

func TestE2E1ReleaseInstructionOnTheRealTransactions(t *testing.T) {
	w := newWorld(t)
	e := &e2e{world: w, want: map[string]string{}, releases: map[string][]byte{}, items: map[string]ItemResult{}}

	// ---- (1) setup ----
	w.setup() // approved FD, SDD-001 ready, SDD-002 planned
	w.failedAttempt(sdd1, "a-0")
	cur, err := contract.Load(ctx(), w.s, w.cv, w.ref(sdd1))
	w.must(err)
	in := w.sddDoc(sdd1)
	in["title"] = "Storage, revised"
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.Update(ctx(), tx, w.k.Records.Env, w.ref(sdd1), mj(t, in), nil, cur.ContractRevision, cur.MarkdownRevision, planner, w.now())
		return err
	}))
	w.readySDD(sdd1)
	w.acceptFlow(sdd1, "a-1", "a-0")
	w.finalize(sdd1, "a-1")
	w.cancelSDD(sdd2)
	w.closeFD()
	const l1, l2 = "FD-0007", "FD-0008"
	w.legacyFD(l1, "closed", "done", "cancelled")
	writeFile(t, w.root, ".forgia/fd/"+l1+"-threat-model.md", legacyMD(l1+"-tm", "Threat model", "closed"))
	w.legacyFD(l2, "closed", "done", "done") // an FD file and two sdd/<ID>/ files

	snapshot := "fd/" + testFD + "/sdd/" + sdd1 + "/attempts/a-0/contract/" + sdd1 + ".json"
	watch := []string{"fd/" + testFD + "/sdd/" + sdd1 + "/finalization.json", "fd/" + testFD + "/" + testFD + ".md",
		"fd/" + l1 + ".md", "fd/" + l1 + "-threat-model.md", snapshot}
	for _, p := range watch {
		e.want[p] = sha(readFile(t, w.root, ".forgia/"+p))
	}
	if !exists(w.root, ".forgia/fd/"+testFD+"/sdd/"+sdd1+"/attempts/a-1/decision.json") {
		t.Fatal("the scenario has no accepted attempt")
	}

	// ---- (2) first transactions ----
	p1res := w.mustPack(true, sddRef(sdd1), sddRef(sdd2), fdRef(), lgRef(l1))
	if !p1res.Written || p1res.State != "done" || len(p1res.Packs) != 1 || len(p1res.Items) != 4 {
		t.Fatalf("P1: %+v", p1res)
	}
	p1 := p1res.Packs[0].Name
	e.remember(p1res)
	for _, it := range p1res.Items {
		if !it.Pruned || it.Action != "new" || it.Sequence != 1 {
			t.Errorf("P1 item %+v", it)
		}
	}
	for _, gone := range []string{".forgia/fd/" + testFD, ".forgia/fd/" + testFD + "/sdd", ".forgia/sdd/" + l1, ".forgia/fd/" + l1 + ".md", ".forgia/fd/" + l1 + "-threat-model.md"} {
		if exists(w.root, gone) {
			t.Errorf("%s remains after the one-run prune", gone)
		}
	}
	terminals := map[string]string{"sdd:" + testFD + "/" + sdd1: "finalized", "sdd:" + testFD + "/" + sdd2: "cancelled", "fd:" + testFD: "closed", "legacy-fd:" + l1: "closed"}
	revOf := map[string]string{}
	for _, it := range p1res.Items {
		revOf[it.Identity] = it.ItemRevision
	}
	for id, term := range terminals {
		ai := strings.Replace(id, "legacy-fd:", "fd:", 1)
		rev, got, ok, err := w.d.Archived(ai)
		if err != nil || !ok || got != term || rev != revOf[id] {
			t.Errorf("Archived(%s) = %q %q %v %v", ai, rev, got, ok, err)
		}
	}
	list, err := ListItems(ctx(), w.s, w.k, ListFilter{})
	w.must(err)
	counts, err := Counts(ctx(), w.s, w.k)
	w.must(err)
	if len(list) != 4 || counts != (CatalogCounts{FDs: 1, SDDs: 2, LegacyFDs: 1, Revisions: 4}) {
		t.Fatalf("listing %d, counts %+v", len(list), counts)
	}
	for _, s := range list {
		if want := terminals[s.Identity]; s.Terminal != want {
			t.Errorf("listing %s: terminal %q, want %q", s.Identity, s.Terminal, want)
		}
	}
	// the active listings no longer show the archived legacy FD and still show L2
	active, err := vault.ListFDs(ctx(), w.s)
	w.must(err)
	for _, r := range active {
		if r.ID == l1 {
			t.Errorf("the active listing still shows %s", l1)
		}
	}

	// L2 stays active on purpose: its revision 1 is archived, its files stay editable
	p2res := w.mustPack(false, lgRef(l2))
	if !p2res.Written || len(p2res.Packs) != 1 || p2res.Items[0].Pruned {
		t.Fatalf("P2: %+v", p2res)
	}
	p2 := p2res.Packs[0].Name
	e.remember(p2res)
	l2r1 := p2res.Items[0]
	if !exists(w.root, ".forgia/fd/"+l2+".md") || !exists(w.root, ".forgia/sdd/"+l2+"/SDD-001.md") || !exists(w.root, ".forgia/sdd/"+l2+"/SDD-002.md") {
		t.Fatal("L2 is no longer active")
	}

	// ---- (3) locate and read by identity and revision ----
	rs := NewResolver(w.s, w.k)
	sddIt := e.items[sddRef(sdd1)+"@"+revOf[sddRef(sdd1)]]
	readWatched := func(ref string, paths ...string) {
		t.Helper()
		l := locate(t, rs, ref)
		for _, p := range paths {
			b, err := rs.ReadFile(ctx(), l, p)
			if err != nil || sha(b) != e.want[p] {
				t.Errorf("%s via %s: %v", p, ref, err)
			}
		}
		readAll(t, rs, l)
	}
	readWatched(sddIt.Identity+"@"+sddIt.ItemRevision, watch[0], watch[4])
	readWatched(sddIt.Identity, watch[0], watch[4]) // no revision: the finalized one
	readWatched("fd:"+testFD+"@"+revOf["fd:"+testFD], watch[1])
	readWatched("legacy-fd:"+l1+"@"+revOf["legacy-fd:"+l1], watch[2], watch[3])
	readWatched("legacy-fd:" + l2 + "@" + l2r1.ItemRevision)

	// ---- (4) two releases citing the same item revisions ----
	riOf := func(it ItemResult) ReleaseItem {
		id, _ := ParseIdentity(it.Identity)
		return ReleaseItem{Identity: id.Base(), ItemRevision: it.ItemRevision}
	}
	var fdIt, l1It ItemResult
	for _, it := range p1res.Items {
		switch it.Identity {
		case "fd:" + testFD:
			fdIt = it
		case "legacy-fd:" + l1:
			l1It = it
		}
	}
	for _, name := range []string{"r-1", "r-2"} {
		rr, err := mkRelease(t, w, name, "Release "+name, riOf(sddIt), riOf(fdIt), riOf(l1It), riOf(l2r1))
		if err != nil || !rr.Written || len(rr.Items) != 4 {
			t.Fatalf("%s: %+v %v", name, rr, err)
		}
		e.releases[name] = readFile(t, w.root, releaseRel(name))
	}
	e.checkAll(NewResolver(w.s, w.k), "after the releases")

	// ---- (5) rotation with real revisions ----
	// (5a) edit one body line of the active L2: revision 2, pack P3, sequence 2
	editL2 := func(line string) {
		b := readFile(t, w.root, ".forgia/fd/"+l2+".md")
		w.plantFileOver(".forgia/fd/"+l2+".md", append(b, []byte(line+"\n")...))
	}
	editL2("A second revision line.")
	p3res := w.mustPack(false, lgRef(l2))
	if !p3res.Written || len(p3res.Packs) != 1 || p3res.Items[0].Sequence != 2 || p3res.Items[0].ItemRevision == l2r1.ItemRevision || p3res.Items[0].Action != "new" {
		t.Fatalf("P3: %+v", p3res)
	}
	p3 := p3res.Packs[0].Name
	e.remember(p3res)
	l2r2 := p3res.Items[0]
	e.checkAll(NewResolver(w.s, w.k), "after P3")

	// (5b) repack P1, P2, P3 into one pack P4
	rp1 := w.mustRepack()
	if !rp1.Written || len(rp1.Sources) != 3 || len(rp1.Packs) != 1 {
		t.Fatalf("repack 1: %+v", rp1)
	}
	p4 := rp1.Packs[0].Name
	for _, src := range []string{p1, p2, p3} {
		for _, rel := range []string{retiredDir + "/" + rp1.Txn + "/" + src + ".zip", retiredDir + "/" + rp1.Txn + "/" + src + ".index.json"} {
			if !exists(w.root, rel) {
				t.Errorf("%s is not retired", rel)
			}
		}
		if exists(w.root, PackRel(src)) || exists(w.root, IndexRel(src)) {
			t.Errorf("source %s is still in packs/", src)
		}
	}
	if got := w.packNames(); len(got) != 1 || got[0] != p4 {
		t.Fatalf("packs after the repack: %v", got)
	}
	e.checkAll(NewResolver(w.s, w.k), "after the first repack")
	rs = NewResolver(w.s, w.k)
	for _, ref := range []string{"legacy-fd:" + l2 + "@" + l2r1.ItemRevision, "legacy-fd:" + l2 + "@" + l2r2.ItemRevision} {
		l := locate(t, rs, ref)
		for _, f := range l.Files {
			if f.Pack != p4 {
				t.Errorf("%s: %s is in %s, want %s", ref, f.LogicalPath, f.Pack, p4)
			}
		}
		readAll(t, rs, l)
	}

	// (5c) a third edit: revision 3 after revisions 1 and 2 exist; pack with prune
	editL2("A third revision line.")
	p5res := w.mustPack(true, lgRef(l2))
	if !p5res.Written || len(p5res.Packs) != 1 || p5res.Items[0].Sequence != 3 || !p5res.Items[0].Pruned {
		t.Fatalf("P5: %+v", p5res)
	}
	p5 := p5res.Packs[0].Name
	e.remember(p5res)
	l2r3 := p5res.Items[0]
	if exists(w.root, ".forgia/fd/"+l2+".md") || exists(w.root, ".forgia/sdd/"+l2) {
		t.Fatal("the L2 files were not pruned")
	}
	rs = NewResolver(w.s, w.k)
	latest, err := rs.Item(ctx(), "legacy-fd:"+l2)
	if err != nil || latest.ItemRevision != l2r3.ItemRevision || latest.Sequence != 3 {
		t.Fatalf("L2 without a revision: %+v %v", latest, err)
	}
	for _, it := range []ItemResult{l2r1, l2r2, l2r3} {
		readAll(t, rs, locate(t, rs, "legacy-fd:"+l2+"@"+it.ItemRevision))
	}
	rp2 := w.mustRepack(p4, p5)
	if !rp2.Written || len(rp2.Sources) != 2 || len(rp2.Packs) != 1 {
		t.Fatalf("repack 2: %+v", rp2)
	}
	p6 := rp2.Packs[0].Name
	for _, src := range []string{p4, p5} {
		if !exists(w.root, retiredDir+"/"+rp2.Txn+"/"+src+".zip") || !exists(w.root, retiredDir+"/"+rp2.Txn+"/"+src+".index.json") {
			t.Errorf("%s is not under retired/%s", src, rp2.Txn)
		}
	}
	if got := w.packNames(); len(got) != 1 || got[0] != p6 {
		t.Fatalf("packs after the second repack: %v", got)
	}
	e.checkAll(NewResolver(w.s, w.k), "after the second repack")

	// ---- (6) interrupted transactions ----
	type xcase struct {
		name, point string
		prune       bool
		aborted     bool
		row         string
	}
	cases := []xcase{
		{"X1", "pack.plan.after_journal", false, true, "J-P1"},
		{"X2", "pack.build.after_pack", false, true, "J-P1"},
		{"X3", "pack.built.after_journal", false, false, "J-P2"},
		{"X4", "pack.publish.after_rename", false, false, "J-P3"},
		{"X5", "pack.published.after_journal", false, false, "J-P8"},
		{"X6", "pack.commit.after_index", false, false, "J-P9"},
		{"X7", "pack.commit.after_item", false, false, "J-P9"},
		{"X8", "pack.committed.after_journal", true, false, "J-P11"},
		{"X9", "pack.prune.after_file", true, false, "J-P11"},
	}
	preReleases := func() {
		for name, b := range e.releases {
			if string(readFile(t, w.root, releaseRel(name))) != string(b) {
				t.Fatalf("the pre-existing release %s changed", name)
			}
		}
	}
	for i, c := range cases {
		id := fmt.Sprintf("FD-01%02d", i+1)
		w.legacyFD(id, "closed", "done")
		before := w.sourceBaseline([]Identity{legacyID(id)})
		w.crashedAt(c.point, 1, c.prune, lgRef(id))
		rep := w.mustRecover()
		j := w.onlyJournalLast()
		var row bool
		for _, jr := range rep.Journals {
			for _, a := range jr.Actions {
				row = row || a == c.row
			}
		}
		if !row {
			t.Errorf("%s: recovery actions %+v, want row %s", c.name, rep.Journals, c.row)
		}
		ref := "legacy-fd:" + id + "@" + j.Items[0].ItemRevision
		if c.aborted {
			if j.State != "aborted" {
				t.Fatalf("%s: journal %s", c.name, j.State)
			}
			for _, f := range before {
				if !exists(w.root, f.Rel) {
					t.Errorf("%s: source %s lost", c.name, f.Rel)
				}
			}
			if err := w.resolves("legacy-fd:" + id); err == nil {
				t.Errorf("%s: an aborted pack must not resolve", c.name)
			}
			res := w.mustPack(false, lgRef(id)) // a repeated pack resolves it
			ref = w.refOf(res.Items[0])
			w.mustResolve(ref)
			e.known = append(e.known, ref)
			continue
		}
		if j.State != "done" {
			t.Fatalf("%s: journal %s", c.name, j.State)
		}
		w.mustResolve(ref)
		e.known = append(e.known, ref)
		for _, f := range before {
			if c.prune == exists(w.root, f.Rel) {
				t.Errorf("%s: source %s present=%v after recovery with prune=%v", c.name, f.Rel, exists(w.root, f.Rel), c.prune)
			}
		}
		// a release created afterwards resolves it
		base, _ := ParseIdentity(j.Items[0].Identity)
		rn := "x-" + strings.ToLower(c.name)
		if _, err := mkRelease(t, w, rn, "after "+c.name, ReleaseItem{Identity: base.Base(), ItemRevision: j.Items[0].ItemRevision}); err != nil {
			t.Fatalf("%s: release: %v", c.name, err)
		}
		if got, err := NewResolver(w.s, w.k).Release(ctx(), rn); err != nil || len(got.Items) != 1 {
			t.Fatalf("%s: resolve the release: %v", c.name, err)
		}
		w.assertClean()
		preReleases()
	}
	e.checkAll(NewResolver(w.s, w.k), "after the interrupted packs")

	// interrupted repack: Y1..Y4, one per pack
	var ypacks []string
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("FD-02%02d", i)
		w.legacyFD(id, "closed", "done")
		res := w.mustPack(false, lgRef(id))
		ypacks = append(ypacks, res.Packs[0].Name)
		e.remember(res)
	}
	for i, c := range []struct {
		point, row string
		packs      []string
	}{
		{"repack.retire.after_index_move", "J-R7", ypacks[:2]},
		{"repack.retiring.after_journal", "J-R6", ypacks[2:]},
	} {
		w.crashedRepack(c.point, 1, c.packs...)
		rep := w.mustRecover()
		j := w.onlyJournalLast()
		var row bool
		for _, jr := range rep.Journals {
			for _, a := range jr.Actions {
				row = row || a == c.row
			}
		}
		if !row || j.State != "done" || j.Kind != "repack" {
			t.Errorf("repack case %d: %+v journal %s %s", i, rep.Journals, j.Kind, j.State)
		}
		for _, p := range c.packs {
			for _, rel := range []string{retiredDir + "/" + j.Txn + "/" + p + ".zip", retiredDir + "/" + j.Txn + "/" + p + ".index.json"} {
				if !exists(w.root, rel) {
					t.Errorf("repack case %d: %s is missing (the pack follows its index)", i, rel)
				}
			}
			if exists(w.root, PackRel(p)) || exists(w.root, IndexRel(p)) {
				t.Errorf("repack case %d: %s is still in packs/", i, p)
			}
		}
		e.checkAll(NewResolver(w.s, w.k), fmt.Sprintf("after the interrupted repack %d", i))
		preReleases()
		w.assertClean()
	}

	// ---- (7) a new process: new Store and Resolver, every item and both releases ----
	s2, err := vault.OpenStore(w.root)
	w.must(err)
	t.Cleanup(func() { _ = s2.Close() })
	w2 := openWorld(t, s2, s2.RootPath())
	rs2 := NewResolver(s2, w2.k)
	cat, err := scanCatalogItems(w2)
	w.must(err)
	if n, err := Counts(ctx(), s2, w2.k); err != nil || n.Revisions != len(cat) {
		t.Fatalf("counts %+v (%v), catalog items %d", n, err, len(cat))
	}
	for _, it := range cat {
		readAll(t, rs2, locate(t, rs2, it.Identity+"@"+it.ItemRevision))
	}
	(&e2e{world: w2, releases: e.releases, known: e.known}).checkAll(rs2, "the new process")
	rep, err := Verify(ctx(), s2, w2.k, VerifyRequest{Deep: true})
	if err != nil || !rep.Verified {
		t.Fatalf("deep verify: %+v %v", rep, err)
	}
	if rep.Counts.JournalsUnfinished != 0 {
		t.Fatalf("unfinished journals: %+v", rep.Counts)
	}
	for _, is := range rep.Issues {
		if is.Severity == "error" {
			t.Errorf("verify error %+v", is)
		}
	}
}

// scanCatalogItems returns every catalog item (all identities) of the world.
func scanCatalogItems(w *world) ([]CatalogItem, error) {
	sums, err := ListItems(ctx(), w.s, w.k, ListFilter{})
	if err != nil {
		return nil, err
	}
	var out []CatalogItem
	seen := map[string]bool{}
	for _, s := range sums {
		id, err := ParseIdentity(s.Identity)
		if err != nil || seen[id.Base()] {
			continue
		}
		seen[id.Base()] = true
		items, err := ReadCatalog(ctx(), w.s, w.k, id)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	return out, nil
}
