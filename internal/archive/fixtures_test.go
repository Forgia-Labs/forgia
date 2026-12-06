package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

type obj = map[string]any

func list(items ...any) []any {
	if items == nil {
		return []any{}
	}
	return items
}

func hex64(c byte) string { return strings.Repeat(string(c), 64) }

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func mj(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testSchemas(t testing.TB) *Schemas {
	t.Helper()
	sc, err := NewSchemas(forgia.SchemasFS())
	if err != nil {
		t.Fatalf("NewSchemas: %v", err)
	}
	return sc
}

// testStore returns an initialized vault store under a fresh temp directory.
func testStore(t testing.TB) (*vault.Store, string) {
	t.Helper()
	root := t.TempDir()
	s, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	res, err := s.InitVault(context.Background(), forgia.VaultTemplateFS(), "Demo", "en")
	if err != nil || !res.Created {
		t.Fatalf("init vault: %+v %v", res, err)
	}
	return s, s.RootPath()
}

func writeFile(t testing.TB, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t testing.TB, root, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func exists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func setReadDeny(t testing.TB, root string, patterns ...string) {
	t.Helper()
	var q []string
	for _, p := range patterns {
		q = append(q, `"`+p+`"`)
	}
	writeFile(t, root, ".forgia/guardrails/deny.toml", []byte("[read]\npatterns = ["+strings.Join(q, ", ")+"]\n"))
}

// treeDigest hashes path, mode and content of every entry below root.
func treeDigest(t testing.TB, root string) string {
	t.Helper()
	return treeDigestSkip(t, root)
}

// treeDigestSkip is treeDigest ignoring the given project-relative paths.
func treeDigestSkip(t testing.TB, root string, skip ...string) string {
	t.Helper()
	h := sha256.New()
	var paths []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		for _, sk := range skip {
			if filepath.ToSlash(rel) == sk {
				return nil
			}
		}
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	for _, rel := range paths {
		fi, err := os.Lstat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		h.Write([]byte(rel + "|" + fi.Mode().String() + "|"))
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(filepath.Join(root, rel))
			h.Write([]byte(sha(b)))
		}
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hasRule(is []contract.Issue, rule string) bool {
	for _, i := range is {
		if i.Rule == rule {
			return true
		}
	}
	return false
}

func ruleIs(t testing.TB, err error, rule string) {
	t.Helper()
	got, ok := RuleOf(err)
	if !ok || got != rule {
		t.Fatalf("want rule %q, got %q (ok=%v) err=%v", rule, got, ok, err)
	}
}

func testKit(t testing.TB) Kit { return Kit{Schemas: testSchemas(t)} }

func ctx() context.Context { return context.Background() }

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}

func newCRC() interface {
	Write([]byte) (int, error)
	Sum32() uint32
} {
	return crc32.NewIEEE()
}

// ---- the world: a vault with real contract pairs and records ----

const (
	testFD       = "FD-3fa2"
	sdd1         = "SDD-001"
	sdd2         = "SDD-002"
	guidelineRel = ".forgia/architecture/constraints.yaml"
)

var (
	executor = contract.Actor{Kind: "agent", Name: "builder", Model: "m1", Harness: "h1", Session: "s1"}
	reviewer = contract.Actor{Kind: "agent", Name: "reviewer"}
	lead     = contract.Actor{Kind: "human", Name: "lead"}
	planner  = contract.Actor{Kind: "agent", Name: "planner"}
	gate1    = contract.Actor{Kind: "agent", Name: "gate1"}
)

// world is a vault with a Kit wired like the surfaces: the contract Env with
// the records Derived (the catalog Derived is its inner answer).
type world struct {
	t       *testing.T
	s       *vault.Store
	root    string
	k       Kit
	cv      *contract.Validator
	rsc     *records.Schemas
	d       *records.Derived
	clock   time.Time
	packSeq int
	txnSeq  int
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s, root := testStore(t)
	w := openWorld(t, s, root)
	writeFile(t, root, guidelineRel, []byte("rule: one\n"))
	writeFile(t, root, ".forgia/constitution.md", []byte("Constitution used by the archive tests.\n"))
	writeFile(t, root, ".forgia/guardrails/deny.toml", []byte("[write]\npatterns = [\"*.pem\", \"secrets/**\"]\n"))
	return w
}

// openWorld wires a Kit over an existing initialized vault.
func openWorld(t *testing.T, s *vault.Store, root string) *world {
	t.Helper()
	w := &world{t: t, s: s, root: root, clock: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)}
	var err error
	if w.rsc, err = records.NewSchemas(forgia.SchemasFS()); err != nil {
		t.Fatal(err)
	}
	if w.cv, err = contract.NewValidator(forgia.SchemasFS()); err != nil {
		t.Fatal(err)
	}
	w.d = records.NewDerived(s, w.rsc, NewCatalogDerived(s, testSchemas(t)))
	w.k = Kit{Records: records.Kit{Env: contract.Env{Validator: w.cv, Derived: w.d}, Schemas: w.rsc}, Schemas: testSchemas(t)}
	return w
}

func (w *world) now() time.Time {
	w.clock = w.clock.Add(time.Minute)
	return w.clock
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) lock(fn func(tx *vault.Tx) error) error { return w.s.WithLock(ctx(), fn) }

func strs(v ...string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

func (w *world) fdDoc(planned ...string) obj {
	if len(planned) == 0 {
		planned = []string{sdd1, sdd2}
	}
	var ps []any
	for _, id := range planned {
		ps = append(ps, obj{"id": id, "title": "Part " + id})
	}
	return obj{
		"schema": contract.SchemaFD, "id": testFD, "title": "Task list", "goal": "One sentence outcome.",
		"scope":        obj{"includes": list("tasks storage"), "excludes": list("remote sync")},
		"permissions":  obj{"write": strs("internal/tasks/**"), "forbidden": strs("internal/tasks/testdata/golden/**")},
		"guidelines":   list(obj{"path": guidelineRel, "applies": "all"}),
		"interfaces":   list(obj{"name": "tasks.Store", "kind": "provides", "description": "Stores tasks."}),
		"planned_sdds": ps,
		"acceptance":   list(obj{"id": "AC-1", "text": "Tasks persist.", "verification": "test"}),
	}
}

func (w *world) sddDoc(id string) obj {
	return obj{
		"schema": contract.SchemaSDD, "id": id, "fd": testFD, "title": "Storage", "goal": "Persist tasks.",
		"scope":        obj{"includes": list("store"), "excludes": list("cli")},
		"permissions":  obj{"write": strs("internal/tasks/**"), "forbidden": strs("internal/tasks/testdata/golden/**")},
		"guidelines":   list(obj{"path": guidelineRel, "applies": "all"}),
		"interfaces":   list(obj{"name": "x.Y", "kind": "provides", "description": "Y."}),
		"dependencies": list(),
		"acceptance": list(obj{"id": "AC-1", "text": "Tasks persist.", "verification": "test"},
			obj{"id": "AC-2", "text": "Tasks load.", "verification": "test"}),
		"verification": obj{
			"environment":    obj{"os": strs("linux", "darwin"), "toolchains": list(obj{"name": "go", "version": "1.25.14"}), "notes": ""},
			"commands":       list(obj{"id": "unit", "run": "go test ./...", "expect": "exit 0"}),
			"required_tests": list(obj{"id": "T-1", "level": "unit", "what": "Round trip."}),
		},
		"escalation": list(obj{"when": "a file outside permissions.write must change", "route": "designer", "action": "stop and report"}),
		"limits":     obj{"max_attempts": 5},
	}
}

func (w *world) ref(id string) contract.Ref {
	if id == "" {
		return contract.Ref{Kind: vault.DocFD, FD: testFD}
	}
	return contract.Ref{Kind: vault.DocSDD, FD: testFD, SDD: id}
}

func (w *world) createFD(planned ...string) {
	w.t.Helper()
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.CreateFD(ctx(), tx, w.k.Records.Env, w.ref(""), mj(w.t, w.fdDoc(planned...)), "Why.", planner, w.now())
		return err
	}))
}

func (w *world) lcRev(id string) string {
	return vault.Revision(readFile(w.t, w.root, w.ref(id).Paths().Lifecycle))
}

func (w *world) transition(id, to, reason string, rv *contract.Reviewer, actor contract.Actor) error {
	return w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.Transition(ctx(), tx, w.k.Records.Env, contract.TransitionRequest{
			Ref: w.ref(id), To: to, Actor: actor, Reason: reason, Reviewer: rv, ExpectedRevision: w.lcRev(id), Now: w.now()})
		return err
	})
}

func (w *world) approveFD() {
	w.t.Helper()
	w.must(w.transition("", contract.StatusApproved, "", &contract.Reviewer{Actor: gate1}, lead))
}

func (w *world) createSDD(id string) {
	w.t.Helper()
	w.must(w.lock(func(tx *vault.Tx) error {
		_, _, err := contract.CreateSDD(ctx(), tx, w.k.Records.Env, w.ref(id), mj(w.t, w.sddDoc(id)), "Why.", planner, w.now())
		return err
	}))
}

func (w *world) readySDD(id string) {
	w.t.Helper()
	w.must(w.transition(id, contract.StatusReady, "", nil, planner))
}

func (w *world) contractRev(id string) string {
	w.t.Helper()
	p, err := contract.Load(ctx(), w.s, w.cv, w.ref(id))
	w.must(err)
	return p.ContractRevision
}

func (w *world) setup() { // approved FD with two planned SDDs, SDD-001 ready
	w.t.Helper()
	w.createFD()
	w.approveFD()
	w.createSDD(sdd1)
	w.readySDD(sdd1)
}

func actorMap(a contract.Actor) obj {
	m := obj{"kind": a.Kind, "name": a.Name}
	if a.Model != "" {
		m["model"] = a.Model
	}
	if a.Harness != "" {
		m["harness"] = a.Harness
	}
	if a.Session != "" {
		m["session"] = a.Session
	}
	return m
}

func (w *world) payloadOp(sdd string, fn func(context.Context, *vault.Tx, records.Kit, records.PayloadRequest) (*records.Result, error), p obj) (*records.Result, error) {
	var res *records.Result
	err := w.lock(func(tx *vault.Tx) error {
		var err error
		res, err = fn(ctx(), tx, w.k.Records, records.PayloadRequest{FD: testFD, SDD: sdd, Payload: mj(w.t, p), Now: w.now()})
		return err
	})
	return res, err
}

func (w *world) open(sdd, attempt, supersedes string) (*records.Result, error) {
	var res *records.Result
	err := w.lock(func(tx *vault.Tx) error {
		var err error
		res, err = records.Open(ctx(), tx, w.k.Records, records.OpenRequest{FD: testFD, SDD: sdd, Attempt: attempt,
			ContractRevision: w.contractRev(sdd), Supersedes: supersedes, Actor: executor, Now: w.now()})
		return err
	})
	return res, err
}

// acceptFlow drives one attempt to an accepted decision.
func (w *world) acceptFlow(sdd, attempt, supersedes string) {
	w.t.Helper()
	_, err := w.open(sdd, attempt, supersedes)
	w.must(err)
	rev := w.contractRev(sdd)
	rp := obj{"attempt": attempt, "contract_revision": rev, "actor": actorMap(executor), "outcome": "delivered",
		"code_revision":    obj{"vcs": "git", "commit": "0123abc", "dirty": false},
		"changes":          list(obj{"path": "internal/tasks/store.go", "change": "added", "sha256": hex64('b')}),
		"environment":      obj{"os": "darwin", "arch": "arm64", "toolchains": list(obj{"name": "go", "version": "1.25.14"})},
		"tests":            list(obj{"id": "T-1", "command": "go test ./...", "result": "pass", "evidence": "all green"}),
		"criteria":         list(obj{"id": "AC-1", "claim": "met", "evidence": "see tests"}, obj{"id": "AC-2", "claim": "met", "evidence": "see tests"}),
		"decisions":        list(obj{"what": "used a map", "why": "simple"}),
		"missing_evidence": list(), "deviations": list(), "problems": list(), "escalations": list(), "artifacts": list()}
	rep, err := w.payloadOp(sdd, records.Report, rp)
	w.must(err)
	rv := obj{"attempt": attempt, "round": 1, "actor": actorMap(reviewer), "verdict": "accept",
		"reviewed":     obj{"contract_revision": rev, "code_revision": rp["code_revision"], "report_sha256": rep.RecordSHA256},
		"criteria":     list(obj{"id": "AC-1", "verdict": "met", "evidence": "checked"}),
		"tests_rerun":  list(obj{"id": "T-1", "command": "go test ./...", "result": "pass", "evidence": "re-ran"}),
		"findings":     list(obj{"severity": "note", "text": "fine", "path": "internal/tasks/store.go"}),
		"independence": obj{"statement": "I did not write or run the change."}}
	_, err = w.payloadOp(sdd, records.Review, rv)
	w.must(err)
	_, err = w.payloadOp(sdd, records.Decide, obj{"attempt": attempt, "decision": "accepted", "actor": actorMap(lead), "human_approval": false, "reason": "", "reviewed_rounds": 1})
	w.must(err)
}

func (w *world) rejectFlow(sdd, attempt, supersedes string) {
	w.t.Helper()
	_, err := w.open(sdd, attempt, supersedes)
	w.must(err)
	_, err = w.payloadOp(sdd, records.Decide, obj{"attempt": attempt, "decision": "rejected", "actor": actorMap(lead), "human_approval": false, "reason": "abandoned executor", "reviewed_rounds": 0})
	w.must(err)
}

func (w *world) finalize(sdd, attempt string) {
	w.t.Helper()
	dec := readFile(w.t, w.root, ".forgia/fd/"+testFD+"/sdd/"+sdd+"/attempts/"+attempt+"/decision.json")
	res, err := w.payloadOp(sdd, records.Finalize, obj{"attempt": attempt, "decision_sha256": sha(dec), "contract_revision": w.contractRev(sdd),
		"actor": actorMap(lead), "retrospective": obj{"worked": "tests first", "didnt_work": "", "suggestions": "none"}})
	w.must(err)
	_ = res
}

// finalized creates (if needed) and finalizes an SDD through the real records.
func (w *world) finalized(sdd string) {
	w.t.Helper()
	if !exists(w.root, ".forgia/fd/"+testFD+"/sdd/"+sdd) {
		w.createSDD(sdd)
		w.readySDD(sdd)
	}
	w.acceptFlow(sdd, "a-1", "")
	w.finalize(sdd, "a-1")
}

func (w *world) cancelSDD(sdd string) {
	w.t.Helper()
	if !exists(w.root, ".forgia/fd/"+testFD+"/sdd/"+sdd) {
		w.createSDD(sdd)
	}
	w.must(w.transition(sdd, contract.StatusCancelled, "not needed", nil, planner))
}

func (w *world) closeFD() {
	w.t.Helper()
	w.must(w.transition("", contract.StatusClosed, "done", nil, lead))
}

// closedFD builds a closed paired FD with SDD-001 finalized and SDD-002 cancelled.
func (w *world) closedFD() {
	w.t.Helper()
	w.setup()
	w.finalized(sdd1)
	w.cancelSDD(sdd2)
	w.closeFD()
}

func (w *world) abs(rel string) string { return filepath.Join(w.root, filepath.FromSlash(rel)) }

func (w *world) idSDD(id string) Identity { return Identity{Kind: KindSDD, FD: testFD, ID: id} }
func (w *world) idFD() Identity           { return Identity{Kind: KindFD, ID: testFD} }

func (w *world) collect(id Identity, sel Selection) *Candidate {
	w.t.Helper()
	c, err := Collect(ctx(), w.s, w.s, w.k, id, sel)
	w.must(err)
	return c
}

// ---- legacy fixtures ----

func legacyMD(id, title, status string) []byte {
	return []byte("---\nid: " + id + "\ntitle: " + title + "\nstatus: " + status + "\n---\n\nBody of " + id + ".\n")
}

func (w *world) legacyFD(id, status string, sddStatuses ...string) {
	w.t.Helper()
	writeFile(w.t, w.root, ".forgia/fd/"+id+".md", legacyMD(id, "Legacy "+id, status))
	for i, st := range sddStatuses {
		sid := "SDD-00" + string(rune('1'+i))
		writeFile(w.t, w.root, ".forgia/sdd/"+id+"/"+sid+".md", legacyMD(sid, "Legacy task", st))
	}
}

// ---- tree and tamper helpers ----

func (w *world) tree() string { return treeDigest(w.t, w.root) }

// flipByte flips one byte of a file in the vault.
func (w *world) flipByte(rel string, at int) {
	w.t.Helper()
	b := readFile(w.t, w.root, rel)
	if at < 0 {
		at = len(b) + at
	}
	b[at] ^= 0xff
	if err := os.WriteFile(w.abs(rel), b, 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// ---- zip helpers for the tamper rows ----

func zipReaderOf(w *world, pack string) (*zip.Reader, error) {
	b := readFile(w.t, w.root, PackRel(pack))
	return zip.NewReader(bytes.NewReader(b), int64(len(b)))
}

func newZipWriter(buf *bytes.Buffer) *zip.Writer { return zip.NewWriter(buf) }

func newHeader(name string) *zip.FileHeader {
	fh := &zip.FileHeader{Name: name, Method: zip.Store, Modified: modTime}
	fh.SetMode(0o644)
	return fh
}

// dataOffset returns the file offset of the first data byte of the first
// member of a pack with at least n compressed bytes.
func dataOffset(w *world, pack string, n uint64) int64 {
	w.t.Helper()
	zr, err := zipReaderOf(w, pack)
	w.must(err)
	for _, f := range zr.File {
		if f.CompressedSize64 >= n {
			off, err := f.DataOffset()
			w.must(err)
			return off
		}
	}
	w.t.Fatal("no member big enough")
	return 0
}

// ---- cached archived worlds: built once per process, copied per test ----

type cachedWorld struct {
	dir     string
	res     archiveResult
	clock   time.Time
	packSeq int
	txnSeq  int
}

var (
	cacheMu  sync.Mutex
	cacheMap = map[string]*cachedWorld{}
)

func TestMain(m *testing.M) {
	code := m.Run()
	cacheMu.Lock()
	for _, cw := range cacheMap {
		_ = os.RemoveAll(cw.dir)
	}
	cacheMu.Unlock()
	os.Exit(code)
}

func copyTree(t testing.TB, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(dst, fi.Mode().Perm())
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(dst, b, fi.Mode().Perm())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
