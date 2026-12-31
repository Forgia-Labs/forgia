package archive

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-015 SDD-001, G11: steering recheck records are listed in the inventory
// and packed with their attempt; bad recheck evidence keeps an SDD out of a
// pack.

const (
	recheckChecklistV0 = ".forgia/steering/pcb-example/1.0.0/guides/cad/review-checklist.md"
	recheckChecklistV1 = ".forgia/steering/pcb-example/1.1.0/guides/cad/review-checklist.md"
	recheckArtifact    = "build/board.bin"
)

func recheckSelection(version, path string, content []byte) contract.StaticSteering {
	doc := func(v, p string, c []byte) contract.SteeringDocument {
		return contract.SteeringDocument{Document: "cad-review-checklist", Package: "pcb-example", PackageDigest: sha([]byte("pkg " + v)),
			Path: p, Phases: []string{"verify"}, Ref: "steering:pcb-example@" + v + "#cad-review-checklist", Scopes: []string{"cad"},
			SHA256: sha(c), Size: int64(len(c)), Title: "CAD review checklist", Version: v}
	}
	v0 := []byte("Review checklist, revision 0.\n")
	return contract.StaticSteering{
		Docs: map[string]contract.SteeringDocument{recheckChecklistV0: doc("1.0.0", recheckChecklistV0, v0), path: doc(version, path, content)},
		List: contract.SteeringResolved{Schema: contract.SchemaSteeringResolved, PinsRevision: sha([]byte("pins " + version)),
			Packages:  []contract.SteeringPackage{{ID: "pcb-example", PackageDigest: sha([]byte("pkg " + version)), Scopes: []string{"cad"}, Version: version}},
			Documents: []contract.SteeringDocument{doc(version, path, content)}},
	}
}

// recheckedWorld returns a world whose SDD-001 binds a verify-only guide, has
// an accepted attempt with a reported work artifact and two rechecks (a pass,
// then a later pass) against the upgraded guide, and is finalized. It returns
// the paths of the two recheck records.
func recheckedWorld(t *testing.T) (*world, []string) {
	t.Helper()
	w := newWorld(t)
	v0, v1 := []byte("Review checklist, revision 0.\n"), []byte("Review checklist, revision 1.\n")
	writeFile(t, w.root, recheckChecklistV0, v0)
	writeFile(t, w.root, recheckChecklistV1, v1)
	writeFile(t, w.root, recheckArtifact, []byte("board build 1\n"))
	w.createFD()
	w.approveFD()
	in := w.sddDoc(sdd1)
	in["guidelines"] = list(obj{"path": guidelineRel, "applies": "all"}, obj{"path": recheckChecklistV0, "applies": "verify"})
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.CreateSDD(ctx(), tx, w.k.Records.Env, w.ref(sdd1), mj(t, in), "Why.", planner, w.now())
		return err
	}))
	w.readySDD(sdd1)
	_, err := w.open(sdd1, "a-1", "")
	w.must(err)
	rev := w.contractRev(sdd1)
	code := obj{"vcs": "git", "commit": "0123abc", "dirty": false}
	rp := obj{"attempt": "a-1", "contract_revision": rev, "actor": actorMap(executor), "outcome": "delivered", "code_revision": code,
		"changes":     list(obj{"path": "internal/tasks/store.go", "change": "added", "sha256": hex64('b')}),
		"environment": obj{"os": "darwin", "arch": "arm64", "toolchains": list(obj{"name": "go", "version": "1.25.14"})},
		"tests":       list(obj{"id": "T-1", "command": "go test ./...", "result": "pass", "evidence": "all green"}),
		"criteria":    list(obj{"id": "AC-1", "claim": "met", "evidence": "see tests"}, obj{"id": "AC-2", "claim": "met", "evidence": "see tests"}),
		"decisions":   list(), "missing_evidence": list(), "deviations": list(), "problems": list(), "escalations": list(),
		"artifacts": list(obj{"path": recheckArtifact, "sha256": sha([]byte("board build 1\n")), "description": "board build"})}
	rep, err := w.payloadOp(sdd1, records.Report, rp)
	w.must(err)
	reviewed := obj{"contract_revision": rev, "code_revision": code, "report_sha256": rep.RecordSHA256}
	_, err = w.payloadOp(sdd1, records.Review, obj{"attempt": "a-1", "round": 1, "actor": actorMap(reviewer), "verdict": "accept", "reviewed": reviewed,
		"criteria": list(obj{"id": "AC-1", "verdict": "met", "evidence": "checked"}), "tests_rerun": list(), "findings": list(),
		"independence": obj{"statement": "I did not write or run the change."}})
	w.must(err)
	_, err = w.payloadOp(sdd1, records.Decide, obj{"attempt": "a-1", "decision": "accepted", "actor": actorMap(lead), "human_approval": false, "reason": "", "reviewed_rounds": 1})
	w.must(err)

	w.k.Records.Env.Steering = recheckSelection("1.1.0", recheckChecklistV1, v1)
	var paths []string
	for _, evidence := range []string{"checked the board against revision 1", "checked it once more"} {
		res, err := w.payloadOp(sdd1, records.SteeringRecheck, obj{"attempt": "a-1", "actor": actorMap(reviewer), "reviewed": reviewed,
			"guides": list(obj{"package": "pcb-example", "document": "cad-review-checklist", "path": recheckChecklistV1, "sha256": sha(v1),
				"checks": list(obj{"id": "CHK-1", "result": "pass", "evidence": evidence})})})
		w.must(err)
		paths = append(paths, res.Path)
	}
	w.finalize(sdd1, "a-1")
	return w, paths
}

func TestRecheckRecordsAreInventoriedAndPacked(t *testing.T) {
	w, paths := recheckedWorld(t)
	inv, err := records.InventoryOf(ctx(), w.s, w.k.Records, testFD, sdd1)
	w.must(err)
	if !inv.Finalized || !inv.Verified || inv.ViewStale {
		t.Fatalf("inventory: %+v", inv)
	}
	listed := map[string]string{}
	for _, f := range inv.Attempts[0].Files {
		listed[f.Path] = f.SHA256
	}
	for _, p := range paths {
		if listed[p] != sha(readFile(t, w.root, p)) {
			t.Fatalf("the inventory does not list %s with its digest: %v", p, listed)
		}
	}

	c := w.collect(w.idSDD(sdd1), NewSelection(w.idSDD(sdd1)))
	wantPackable(t, c)
	collected := map[string]string{}
	for _, f := range c.Files {
		collected[f.Rel] = f.SHA256
	}
	for _, p := range paths {
		if collected[p] != sha(readFile(t, w.root, p)) {
			t.Fatalf("the candidate does not carry %s", p)
		}
	}
	for _, i := range c.Warnings {
		if strings.Contains(i.Path, "steering-recheck") {
			t.Fatalf("a recheck record is an unexpected file: %+v", i)
		}
	}

	source := map[string][]byte{}
	for _, p := range paths {
		source[filepath.Base(p)] = readFile(t, w.root, p)
	}
	res := w.mustPack(false, sddRef(sdd1))
	if !res.Written || res.State != "done" || len(res.Packs) != 1 {
		t.Fatalf("pack: %+v", res)
	}
	names := w.packNames()
	if len(names) != 1 {
		t.Fatalf("packs %v", names)
	}
	zr, err := zipReaderOf(w, names[0])
	w.must(err)
	found := map[string]bool{}
	for _, f := range zr.File {
		base := filepath.Base(f.Name)
		want, ok := source[base]
		if !ok {
			continue
		}
		rc, err := f.Open()
		w.must(err)
		got, err := io.ReadAll(rc)
		w.must(err)
		w.must(rc.Close())
		if sha(got) != sha(want) {
			t.Fatalf("%s in the pack differs from the record", f.Name)
		}
		found[base] = true
	}
	if len(found) != len(source) {
		t.Fatalf("the pack holds %v of %d recheck records", found, len(source))
	}
	w.verifyClean(true)
	for _, it := range res.Items {
		w.mustResolve(w.refOf(it))
	}
}

func TestBadRecheckEvidenceBlocksPacking(t *testing.T) {
	cases := map[string]func(t *testing.T, w *world, rel string){
		"damaged record": func(t *testing.T, w *world, rel string) {
			b := readFile(t, w.root, rel)
			writeFile(t, w.root, rel, []byte(strings.Replace(string(b), `"result":"pass"`, `"result":"passed"`, 1)))
		},
		"rebound to another report": func(t *testing.T, w *world, rel string) {
			b := string(readFile(t, w.root, rel))
			i := strings.Index(b, `"report_sha256":"`) + len(`"report_sha256":"`)
			writeFile(t, w.root, rel, []byte(b[:i]+hex64('e')+b[i+64:]))
		},
		"denied by the read policy": func(t *testing.T, w *world, rel string) { setReadDeny(t, w.root, rel) },
		"a directory at the path": func(t *testing.T, w *world, rel string) {
			w.must(os.Rename(w.abs(rel), filepath.Join(w.root, "preserved-recheck.json")))
			w.must(os.Mkdir(w.abs(rel), 0o700))
		},
		"a gap in the sequence": func(t *testing.T, w *world, rel string) {
			first := strings.Replace(rel, "000002", "000001", 1)
			w.must(os.Rename(w.abs(first), filepath.Join(w.root, "preserved-recheck.json")))
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			w, paths := recheckedWorld(t)
			breakIt(t, w, paths[1])
			// the finalized attempt is as valid as before
			if fin, err := w.d.Finalized(testFD, sdd1); err != nil || !fin {
				t.Fatalf("Finalized: %v %v", fin, err)
			}
			is, err := records.Verify(ctx(), w.s, w.k.Records, testFD, sdd1)
			if err != nil {
				t.Fatalf("Verify failed instead of reporting: %v", err)
			}
			if !hasRule(is, records.RuleRecheckInvalid) {
				t.Fatalf("Verify does not report the bad evidence: %v", rulesOf(is))
			}
			for _, i := range is {
				if i.Severity == contract.SeverityError && i.Rule != records.RuleRecheckInvalid {
					t.Fatalf("another error: %+v", i)
				}
			}
			c := w.collect(w.idSDD(sdd1), NewSelection(w.idSDD(sdd1)))
			wantBlockers(t, c, "records_unverified")
			if _, err := w.pack(false, sddRef(sdd1)); err == nil {
				t.Fatal("an SDD with bad recheck evidence was packed")
			}
			if len(w.packNames()) != 0 {
				t.Fatalf("a pack was written: %v", w.packNames())
			}
		})
	}
}

func TestCatalogDerivedHasNoSteeringEvidence(t *testing.T) {
	w := newWorld(t)
	ev, err := NewCatalogDerived(w.s, testSchemas(t)).SteeringEvidence(testFD, sdd1, hex64('a'))
	if err != nil || !reflect.DeepEqual(ev, contract.SteeringEvidence{}) {
		t.Fatalf("catalog Derived: %+v %v", ev, err)
	}
}
