package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/boardsync"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/skill"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Test support of FD-017 SDD-003 (`forgia migration apply`). Every vault is
// generated in a fresh temporary directory of the test.

const (
	lockPath     = ".forgia/.authoring.lock"
	recoveredFD  = ".forgia/fd/FD-001-feature.md"
	recoveredSDD = ".forgia/sdd/FD-001/SDD-001-step.md"
	deniedFile   = ".forgia/private/cert.pem"
	deniedBytes  = "-----BEGIN CERTIFICATE-----\nnot a real one\n-----END CERTIFICATE-----\n"
	threatModel  = ".forgia/fd/FD-001-threat-model.md"
	threatBytes  = "# Threat model of FD-001\n\nSpoofing: none.\n"
)

// errCrash is the error of a fault hook that stands for a crash.
var errCrash = errors.New("injected crash")

// lightProject is a 0.9.1 scaffold with one recovered legacy family, its
// threat model (backup only), a log, a manual root-level SDD and a file that
// the stock policy denies to read.
func lightProject(t *testing.T) string {
	t.Helper()
	root := newScaffold(t)
	legacyFamily(t, root, "FD-001")
	write(t, root, threatModel, threatBytes)
	write(t, root, ".forgia/logs/run.log", "a log line\n")
	write(t, root, ".forgia/sdd/SDD-900-loose.md", testfixture.LegacySDD("FD-001", "SDD-900", "done", "Loose."))
	write(t, root, deniedFile, deniedBytes)
	return root
}

// richProject adds to lightProject the six authored architecture files
// (R-01), a context that containers.yaml names, a second legacy family with a
// YAML SDD (F-01) and a paired family with a finalized attempt (F-08).
func richProject(t *testing.T) string {
	t.Helper()
	root := lightProject(t)
	writeArchitecture(t, root)
	write(t, root, ".forgia/contexts/billing.yaml", contextDoc("billing"))
	write(t, root, ".forgia/fd/FD-002-other.md", testfixture.LegacyFD("FD-002", "closed"))
	write(t, root, ".forgia/sdd/FD-002/SDD-001-step.yaml", testfixture.LegacySDDYAML("FD-002", "SDD-001", "done", ""))
	write(t, root, "reviews/gate1.md", "# Gate 1\n\nApproved.\n")
	fx := testfixture.NewPaired(t, root)
	fx.Family("FD-008", nil, nil, &contract.ReviewerRef{Path: "reviews/gate1.md", SHA256: strings.Repeat("0", 64)})
	fx.Deliver("FD-008", "SDD-001", "a-1", nil)
	return root
}

// applyOpts are the options of an apply over store, equal to those of
// buildWith, so that the digest of mustPlan is the digest of the apply.
func applyOpts(t *testing.T, store *vault.Store, digest string) ApplyOptions {
	t.Helper()
	return ApplyOptions{
		Options: Options{Tool: "0.9.2-test", Steering: defaultSteering, Template: forgia.VaultTemplateFS(),
			Kit: testfixture.MigrationKit(t, store)},
		PlanDigest: digest,
		View:       steering.View{},
	}
}

// applyHook runs Apply on root with a fault hook (nil for none).
func applyHook(t *testing.T, root, digest string, hook vault.FaultHook) (*ApplyResult, error) {
	t.Helper()
	return applyCtx(t, context.Background(), root, digest, hook)
}

func applyCtx(t *testing.T, ctx context.Context, root, digest string, hook vault.FaultHook) (*ApplyResult, error) {
	t.Helper()
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := store
	if hook != nil {
		s = store.WithFaultHook(hook)
	}
	return Apply(ctx, s, applyOpts(t, store, digest))
}

// mustApply applies the plan of root and returns the plan and the result.
func mustApply(t *testing.T, root string) (*Plan, *ApplyResult) {
	t.Helper()
	p := mustPlan(t, root)
	wantEnabled(t, p)
	res, err := applyHook(t, root, p.PlanDigest, nil)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !res.Written || res.State != string(StateCompleted) || res.Backup != Present {
		t.Fatalf("result: %+v", res)
	}
	return p, res
}

// crashAt returns a hook that fails at the point with errCrash.
func crashAt(point string) vault.FaultHook {
	return func(p string) error {
		if p == point {
			return errCrash
		}
		return nil
	}
}

// ruleOf returns the code and the first rule of a refusal.
func ruleOf(err error) (vault.ErrorCode, string) {
	var pe *contract.PreconditionError
	if errors.As(err, &pe) && len(pe.Details) > 0 {
		return vault.CodePreconditionFailed, pe.Details[0].Rule
	}
	var ie *records.IssueError
	if errors.As(err, &ie) && len(ie.Details) > 0 {
		return ie.Code, ie.Details[0].Rule
	}
	var na *NotApplicableError
	if errors.As(err, &na) {
		return vault.CodePreconditionFailed, RuleNotApplicable
	}
	return vault.CodeOf(err), ""
}

func wantRefusal(t *testing.T, err error, code vault.ErrorCode, rule string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want %s %s, got no error", code, rule)
	}
	gotCode, gotRule := ruleOf(err)
	if gotCode != code || gotRule != rule {
		t.Fatalf("want %s %s, got %s %s: %v", code, rule, gotCode, gotRule, err)
	}
}

// wantPending requires the migration_pending conflict that names the repair.
func wantPending(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || vault.CodeOf(err) != vault.CodeConflict || !strings.Contains(err.Error(), "migration_pending") ||
		!strings.Contains(err.Error(), "forgia migration apply") {
		t.Fatalf("%s: want the migration_pending conflict, got %v", what, err)
	}
}

// treeDigest is the digest of the tree below dir: every entry with its path,
// type, permission bits and, for a regular file, the SHA-256 of its bytes. A
// missing dir gives "absent". skip names relative paths that are left out.
func treeDigest(t *testing.T, dir string, skip ...string) string {
	t.Helper()
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return "absent"
	}
	skipped := map[string]bool{}
	for _, s := range skip {
		skipped[s] = true
	}
	var lines []string
	err := filepath.WalkDir(dir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, full)
		rel = filepath.ToSlash(rel)
		if skipped[rel] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		fi, err := os.Lstat(full)
		if err != nil {
			return err
		}
		sum := "-"
		switch {
		case fi.Mode().IsRegular():
			data, err := os.ReadFile(full)
			if err != nil {
				return err
			}
			sum = vault.Revision(data)
		case fi.Mode()&fs.ModeSymlink != 0:
			sum, _ = os.Readlink(full)
		}
		lines = append(lines, fmt.Sprintf("%s %s %s", rel, fi.Mode(), sum))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(h[:])
}

// stagingDirs returns the staging wrappers at the project root.
func stagingDirs(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if ValidStagingName(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// trees are the tree digests that every fault and concurrency test compares:
// .forgia, the staging directories (all of them, with their names) and
// forgia/.
type trees struct{ vault, staging, backup string }

func snapshot(t *testing.T, root string) trees {
	t.Helper()
	var staging []string
	for _, name := range stagingDirs(t, root) {
		staging = append(staging, name+"="+treeDigest(t, filepath.Join(root, name)))
	}
	return trees{
		vault:   treeDigest(t, filepath.Join(root, ".forgia")),
		staging: strings.Join(staging, ","),
		backup:  treeDigest(t, filepath.Join(root, "forgia")),
	}
}

// vaultDigest is the digest of a vault directory without its lock files,
// logs/ and run/: the content that the source head covers.
func vaultDigest(t *testing.T, dir string) string {
	t.Helper()
	return treeDigest(t, dir, ".authoring.lock", "archive/.archive.lock", "logs", "run")
}

func stateOf(t *testing.T, root string) State {
	t.Helper()
	st, err := StateOf(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func wantState(t *testing.T, root string, want StateValue) State {
	t.Helper()
	st := stateOf(t, root)
	if st.Value != want {
		t.Fatalf("state %s, want %s (%+v)", st.Value, want, st)
	}
	return st
}

func exists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// pausedApply is an Apply that runs in a goroutine and waits at a fault point.
type pausedApply struct {
	t       *testing.T
	reached chan struct{}
	resume  chan struct{}
	done    chan struct{}
	once    sync.Once
	res     *ApplyResult
	err     error
}

// startApply runs Apply on root and returns when it waits at the point
// pauseAt. extra, when set, is called at every point before the pause is
// considered and may fail the run.
func startApply(t *testing.T, root, digest, pauseAt string, extra vault.FaultHook) *pausedApply {
	t.Helper()
	p := &pausedApply{t: t, reached: make(chan struct{}), resume: make(chan struct{}), done: make(chan struct{})}
	var hit sync.Once
	hook := func(point string) error {
		if extra != nil {
			if err := extra(point); err != nil {
				return err
			}
		}
		if point == pauseAt {
			hit.Do(func() {
				close(p.reached)
				<-p.resume
			})
		}
		return nil
	}
	go func() {
		defer close(p.done)
		p.res, p.err = applyHook(t, root, digest, hook)
	}()
	select {
	case <-p.reached:
	case <-p.done:
		t.Fatalf("apply ended before the point %s: %+v %v", pauseAt, p.res, p.err)
	case <-time.After(60 * time.Second):
		t.Fatalf("apply did not reach the point %s", pauseAt)
	}
	t.Cleanup(func() { p.finish() })
	return p
}

// finish lets the apply continue and returns its outcome.
func (p *pausedApply) finish() (*ApplyResult, error) {
	p.once.Do(func() { close(p.resume) })
	select {
	case <-p.done:
	case <-time.After(60 * time.Second):
		p.t.Fatal("the paused apply did not end")
	}
	return p.res, p.err
}

// codeProvider is the "code" provider that the arch_init skill wraps.
type codeProvider struct{}

func (codeProvider) Name() string { return "code" }
func (codeProvider) Tools() []mcp.ToolDefinition {
	return []mcp.ToolDefinition{{Name: "get_architecture", Namespace: "code"}}
}
func (codeProvider) Healthy() bool               { return true }
func (codeProvider) Start(context.Context) error { return nil }
func (codeProvider) Stop() error                 { return nil }
func (codeProvider) Call(context.Context, string, map[string]any) (any, error) {
	return map[string]any{"system_context": map[string]any{"name": "Injected", "description": "by arch_init"}}, nil
}

// archInit runs the arch_init skill over v.
func archInit(ctx context.Context, v skill.VaultReader) error {
	providers := mcp.NewProviderRegistry()
	providers.Register(codeProvider{})
	reg := skill.NewRegistry()
	if err := skill.RegisterCompositeSkills(reg, providers, v); err != nil {
		return err
	}
	s, _ := reg.Get("arch_init")
	_, err := s.(interface {
		Execute(context.Context, map[string]any) (any, error)
	}).Execute(ctx, map[string]any{})
	return err
}

// mcpWrite calls a write tool of the ordinary MCP surface and returns its
// error as a classified error, or nil.
func mcpWrite(t *testing.T, ctx context.Context, root string) error {
	t.Helper()
	store, err := vault.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	res, err := mcp.NewVaultProvider(store, mcp.ModeOrdinary, nil).Call(ctx, "fd_create", map[string]any{"id": "FD-950", "title": "From MCP", "author": "a"})
	if err != nil {
		return err
	}
	env := res.(map[string]any)
	if isErr, _ := env["isError"].(bool); !isErr {
		return nil
	}
	var out struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(env["content"].([]map[string]any)[0]["text"].(string)), &out); err != nil {
		t.Fatal(err)
	}
	return vault.Errorf(vault.ErrorCode(out.Error.Code), "%s", out.Error.Message)
}

// writer is one writer of Forgia that a migration must keep out.
type writer struct {
	name string
	run  func(ctx context.Context, root string) error
}

// writers returns one writer of every kind of the FD: a store transaction,
// an MCP write tool, the four legacy document writers, the sync path (a
// read-modify-write through the board adapter), the competitive selection
// and the arch_init write.
func writers(t *testing.T) []writer {
	t.Helper()
	open := func(root string) *vault.FileVault {
		v, err := vault.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		return v.(*vault.FileVault)
	}
	return []writer{
		{"store transaction", func(ctx context.Context, root string) error {
			store, err := vault.OpenStore(root)
			if err != nil {
				return err
			}
			defer store.Close()
			return store.WithLock(ctx, func(tx *vault.Tx) error {
				_, err := tx.Create(ctx, ".forgia/notes/from-store.md", []byte("written by a store writer\n"))
				return err
			})
		}},
		{"MCP write tool", func(ctx context.Context, root string) error { return mcpWrite(t, ctx, root) }},
		{"legacy CreateFD", func(ctx context.Context, root string) error {
			return open(root).CreateFD(ctx, &vault.FD{ID: "FD-960", Title: "New", Status: vault.FDPlanned})
		}},
		{"legacy UpdateFD", func(ctx context.Context, root string) error {
			return open(root).UpdateFD(ctx, &vault.FD{ID: "FD-001", Title: "Changed", Status: vault.FDClosed,
				FilePath: filepath.Join(root, filepath.FromSlash(recoveredFD))})
		}},
		{"legacy CreateSDD", func(ctx context.Context, root string) error {
			return open(root).CreateSDD(ctx, &vault.SDD{ID: "SDD-970", FD: "FD-001", Title: "New", Status: vault.SDDPlanned})
		}},
		{"legacy UpdateSDD", func(ctx context.Context, root string) error {
			return open(root).UpdateSDD(ctx, &vault.SDD{ID: "SDD-001", FD: "FD-001", Title: "Changed", Status: vault.SDDDone,
				FilePath: filepath.Join(root, filepath.FromSlash(recoveredSDD))})
		}},
		{"sync update of an FD", func(ctx context.Context, root string) error {
			return boardsync.NewVaultAdapter(open(root)).UpdateStatus(ctx, "FD-001", "approved")
		}},
		{"sync update of an SDD", func(ctx context.Context, root string) error {
			return boardsync.NewVaultAdapter(open(root)).UpdateStatus(ctx, "SDD-001", "in-progress")
		}},
		{"competitive selection", func(ctx context.Context, root string) error {
			_, err := open(root).RejectCompetitors(ctx, "FD-001", "chosen")
			return err
		}},
		{"arch_init", func(ctx context.Context, root string) error { return archInit(ctx, open(root)) }},
	}
}

// refusedWriters runs every writer against root and requires that each is
// refused with a conflict and that no byte of the project changed: the tree
// digests of .forgia, the staging directory and forgia/, and the listing of
// the whole project with sizes and modification times. pending says whether
// the refusal must be migration_pending.
func refusedWriters(t *testing.T, root string, pending bool) {
	t.Helper()
	before, listing := snapshot(t, root), projectTree(t, root)
	for _, w := range writers(t) {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err := w.run(ctx, root)
		cancel()
		if pending {
			wantPending(t, w.name, err)
		} else if err == nil || vault.CodeOf(err) != vault.CodeConflict {
			t.Fatalf("%s: want a conflict, got %v", w.name, err)
		}
		if after := snapshot(t, root); after != before {
			t.Fatalf("%s changed a tree: %+v, before %+v", w.name, after, before)
		}
		if after := projectTree(t, root); after != listing {
			t.Fatalf("%s changed the project:\n%s\n--- before\n%s", w.name, after, listing)
		}
	}
}
