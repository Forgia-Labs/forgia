package archive

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

func riOf(its ...CatalogItem) []ReleaseItem {
	var out []ReleaseItem
	for _, it := range its {
		out = append(out, ReleaseItem{Identity: it.Identity, ItemRevision: it.ItemRevision})
	}
	return out
}

func mkRelease(t *testing.T, w *world, name, summary string, items ...ReleaseItem) (*ReleaseResult, error) {
	t.Helper()
	return CreateRelease(ctx(), w.s, w.k, ReleaseRequest{Name: name, Summary: summary, Items: items, Now: w.now()})
}

func TestCreateReleaseBasics(t *testing.T) {
	w, res := archivedWorld(t, Limits{MaxMembers: 20}, true)
	sddIt, fdIt := res.Items[0], res.Items[2]
	// two items, given unsorted
	r, err := mkRelease(t, w, "r-1", "First release.\nSecond line.", riOf(fdIt, sddIt)...)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Written || !r.ViewWritten || len(r.Items) != 2 || r.Items[0].Identity > r.Items[1].Identity {
		t.Fatalf("%+v", r)
	}
	for _, it := range r.Items {
		if it.Terminal == "" {
			t.Errorf("%+v", it)
		}
	}
	doc, err := GetRelease(ctx(), w.s, w.k, "r-1")
	if err != nil || doc.Release != "r-1" || len(doc.Items) != 2 || doc.Summary != "First release.\nSecond line." {
		t.Fatalf("%+v %v", doc, err)
	}
	// a second release cites the same item revision; one pack serves both
	if _, err := mkRelease(t, w, "r-2", "Second.", riOf(sddIt)...); err != nil {
		t.Fatal(err)
	}
	// resolution through each release
	rs := NewResolver(w.s, w.k)
	for _, name := range []string{"r-1", "r-2"} {
		rr, err := rs.Release(ctx(), name)
		if err != nil || rr.Release != name || len(rr.Items) == 0 {
			t.Fatalf("%s: %v", name, err)
		}
		for _, it := range rr.Items {
			l := locate(t, rs, it.Identity+"@"+it.ItemRevision)
			readAll(t, rs, l)
		}
	}
	// identical repeat: nothing written
	before := w.tree()
	again, err := CreateRelease(ctx(), w.s, w.k, ReleaseRequest{Name: "r-1", Summary: "First release.\nSecond line.", Items: riOf(sddIt, fdIt), Now: w.now().Add(time.Hour)})
	if err != nil || again.Written || again.ViewWritten {
		t.Fatalf("%+v %v", again, err)
	}
	if again.Release.CreatedAt != doc.CreatedAt {
		t.Error("the stored created_at must stand")
	}
	if w.tree() != before {
		t.Error("an identical repeat wrote")
	}
	// a different repeat is a conflict
	for _, req := range []ReleaseRequest{
		{Name: "r-1", Summary: "Other.", Items: riOf(sddIt, fdIt)},
		{Name: "r-1", Summary: "First release.\nSecond line.", Items: riOf(sddIt)},
	} {
		req.Now = w.now()
		_, err := CreateRelease(ctx(), w.s, w.k, req)
		ruleIs(t, err, "release_conflict")
		if vault.CodeOf(err) != vault.CodeConflict {
			t.Errorf("code %s", vault.CodeOf(err))
		}
	}
	if w.tree() != before {
		t.Error("a conflict wrote")
	}
	// ReleaseView keys
	v := ReleaseView(r)
	if v["release"] != "r-1" || v["written"] != true || v["view_written"] != true || len(v["items"].([]map[string]any)) != 2 {
		t.Errorf("view %v", v)
	}
}

func TestCreateReleaseRefusals(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	good := riOf(res.Items[0])
	secret := "AK" + "IA" + strings.Repeat("A", 16)
	cases := []struct {
		name  string
		req   ReleaseRequest
		rule  string
		code  vault.ErrorCode
		check func(err error)
	}{
		{"missing item", ReleaseRequest{Name: "x1", Summary: "s", Items: []ReleaseItem{{Identity: "sdd:FD-3fa2/SDD-077", ItemRevision: hex64('a')}}}, "item_not_found", vault.CodeInvalidInput, nil},
		{"wrong revision", ReleaseRequest{Name: "x2", Summary: "s", Items: []ReleaseItem{{Identity: good[0].Identity, ItemRevision: hex64('e')}}}, "item_not_found", vault.CodeInvalidInput, nil},
		{"empty items", ReleaseRequest{Name: "x3", Summary: "s"}, "release_items", vault.CodeInvalidInput, nil},
		{"duplicate identity", ReleaseRequest{Name: "x4", Summary: "s", Items: []ReleaseItem{good[0], {Identity: good[0].Identity, ItemRevision: hex64('b')}}}, "release_duplicate", vault.CodeInvalidInput, nil},
		{"bad name", ReleaseRequest{Name: "Bad Name", Summary: "s", Items: good}, "release_name", vault.CodeInvalidInput, nil},
		{"name with a slash", ReleaseRequest{Name: "a/b", Summary: "s", Items: good}, "release_name", vault.CodeInvalidInput, nil},
		{"long name", ReleaseRequest{Name: "a" + strings.Repeat("b", 64), Summary: "s", Items: good}, "release_name", vault.CodeInvalidInput, nil},
		{"empty summary", ReleaseRequest{Name: "x5", Summary: "", Items: good}, "release_summary", vault.CodeInvalidInput, nil},
		{"blank summary", ReleaseRequest{Name: "x6", Summary: " \n\t", Items: good}, "release_summary", vault.CodeInvalidInput, nil},
		{"summary over 2048 bytes", ReleaseRequest{Name: "x7", Summary: strings.Repeat("é", 1025), Items: good}, "release_summary", vault.CodeInvalidInput, nil},
		{"summary with a secret", ReleaseRequest{Name: "x8", Summary: "key " + secret + " end", Items: good}, "secret_detected", vault.CodePolicyDenied, func(err error) {
			if strings.Contains(err.Error(), secret) {
				t.Error("the error echoes the secret")
			}
		}},
		{"item with a revision in the identity", ReleaseRequest{Name: "x9", Summary: "s", Items: []ReleaseItem{{Identity: good[0].Identity + "@" + hex64('a'), ItemRevision: good[0].ItemRevision}}}, "release_items", vault.CodeInvalidInput, nil},
		{"bad item revision", ReleaseRequest{Name: "x10", Summary: "s", Items: []ReleaseItem{{Identity: good[0].Identity, ItemRevision: "abc"}}}, "release_items", vault.CodeInvalidInput, nil},
		{"no time", ReleaseRequest{Name: "x11", Summary: "s", Items: good}, "", vault.CodeInvalidInput, nil},
	}
	before := w.tree()
	for _, c := range cases {
		if c.name != "no time" {
			c.req.Now = w.now()
		}
		_, err := CreateRelease(ctx(), w.s, w.k, c.req)
		if err == nil {
			t.Errorf("%s accepted", c.name)
			continue
		}
		if c.rule != "" {
			ruleIs(t, err, c.rule)
		}
		if vault.CodeOf(err) != c.code {
			t.Errorf("%s: code %s, want %s", c.name, vault.CodeOf(err), c.code)
		}
		if c.check != nil {
			c.check(err)
		}
	}
	// the archive lock file may have been created by the first locked call
	if got := w.tree(); got != before && !exists(w.root, archiveLock) {
		t.Error("a refusal changed the tree")
	}
	for _, n := range []string{"x1", "x2", "x8"} {
		if exists(w.root, releaseRel(n)) {
			t.Errorf("release %s was created", n)
		}
	}
	// an item that does not resolve is refused
	w.must(os.Remove(w.abs(PackRel(res.Packs[0]))))
	_, err := mkRelease(t, w, "x12", "s", good...)
	ruleIs(t, err, "item_unresolved")
	if exists(w.root, releaseRel("x12")) {
		t.Error("an unresolved release was created")
	}
	// a kit without schemas
	if _, err := CreateRelease(ctx(), w.s, Kit{}, ReleaseRequest{Name: "x13", Summary: "s", Items: good, Now: w.now()}); err == nil {
		t.Error("a kit without schemas accepted")
	}
	k := w.k
	k.Limits.MaxRatio = 5000
	if _, err := CreateRelease(ctx(), w.s, k, ReleaseRequest{Name: "x14", Summary: "s", Items: good, Now: w.now()}); err == nil {
		t.Error("a raised limit accepted")
	}
}

func TestReleaseViewIsDeterministicAndCannotForgeHeadings(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	summary := "intro\n### Fake heading\n---\n# Another\n| a | b |"
	r, err := mkRelease(t, w, "r-view", summary, riOf(res.Items[0], res.Items[2])...)
	if err != nil || !r.ViewWritten {
		t.Fatal(err)
	}
	view := readFile(t, w.root, releaseViewRel("r-view"))
	again := releaseView(r.Release, map[string]string{res.Items[0].Identity: res.Items[0].Terminal, res.Items[2].Identity: res.Items[2].Terminal})
	if !bytes.Equal(view, again) {
		t.Error("the view is not a pure function of the release")
	}
	heads, rules := 0, 0
	for _, line := range strings.Split(string(view), "\n") {
		if strings.HasPrefix(line, "#") {
			heads++
		}
		if strings.HasPrefix(line, "---") {
			rules++
		}
	}
	if heads != 1 || rules != 0 {
		t.Errorf("a summary forged structure: %d headings, %d rules\n%s", heads, rules, view)
	}
	if !strings.Contains(string(view), "> ### Fake heading") {
		t.Errorf("the summary is not quoted:\n%s", view)
	}
	// a stale view is replaced by the identical repeat
	w.must(os.WriteFile(w.abs(releaseViewRel("r-view")), []byte("stale\n"), 0o644))
	rep, err := mkRelease(t, w, "r-view", summary, riOf(res.Items[0], res.Items[2])...)
	if err != nil || rep.Written || !rep.ViewWritten {
		t.Fatalf("%+v %v", rep, err)
	}
	if !bytes.Equal(readFile(t, w.root, releaseViewRel("r-view")), view) {
		t.Error("the view was not regenerated")
	}
}

func TestCrashBetweenJSONAndViewIsCompletedByTheRepeat(t *testing.T) {
	for _, point := range []string{"release.after_json", "release.after_view"} {
		w, res := archivedWorld(t, Limits{}, true)
		boom := errors.New("crash at " + point)
		w.k.Step = StepFunc(func(p string) error {
			if p == point {
				return boom
			}
			return nil
		})
		_, err := mkRelease(t, w, "r-c", "s", riOf(res.Items[0])...)
		if !errors.Is(err, boom) {
			t.Fatalf("%s: %v", point, err)
		}
		if !exists(w.root, releaseRel("r-c")) {
			t.Fatalf("%s: no JSON after the crash", point)
		}
		hasView := exists(w.root, releaseViewRel("r-c"))
		if hasView != (point == "release.after_view") {
			t.Errorf("%s: view present=%v", point, hasView)
		}
		rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{})
		w.must(err)
		if point == "release.after_json" && !hasRule(rep.Issues, "release_view_stale") {
			t.Errorf("verify does not report the missing view: %+v", rep.Issues)
		}
		w.k.Step = nil
		r2, err := mkRelease(t, w, "r-c", "s", riOf(res.Items[0])...)
		if err != nil || r2.Written || (point == "release.after_json") != r2.ViewWritten {
			t.Fatalf("%s: %+v %v", point, r2, err)
		}
		if !exists(w.root, releaseViewRel("r-c")) {
			t.Error("the view is still missing")
		}
		rep, err = Verify(ctx(), w.s, w.k, VerifyRequest{})
		w.must(err)
		if hasRule(rep.Issues, "release_view_stale") {
			t.Error("still stale after the repeat")
		}
	}
}

func TestNoPackIsHashedUnderTheVaultLockDuringCreateRelease(t *testing.T) {
	r := &rec{}
	w, res := archivedWorld(t, Limits{MaxMembers: 20}, true)
	w.k.Trace = r.trace
	if _, err := mkRelease(t, w, "r-t", "s", riOf(res.Items...)...); err != nil {
		t.Fatal(err)
	}
	assertLockDiscipline(t, r.events)
	sawHash := false
	for _, e := range r.events {
		sawHash = sawHash || e.Op == "hash"
	}
	if !sawHash {
		t.Error("no pack was hashed: the trace is vacuous")
	}
}

func TestGetReleaseTamperedIsReleaseCorrupt(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	if _, err := mkRelease(t, w, "r-g", "s", riOf(res.Items[0])...); err != nil {
		t.Fatal(err)
	}
	good := readFile(t, w.root, releaseRel("r-g"))
	tamper := map[string][]byte{
		"invalid JSON":   []byte("{"),
		"missing field":  bytes.Replace(good, []byte(`"summary"`), []byte(`"sumary"`), 1),
		"other name":     bytes.Replace(good, []byte(`"release":"r-g"`), []byte(`"release":"r-z"`), 1),
		"extra key":      bytes.Replace(good, []byte(`{"created_at"`), []byte(`{"zzz":1,"created_at"`), 1),
		"empty items":    bytes.Replace(good, []byte(`"items":[{`), []byte(`"items":[],"x":[{`), 1),
		"too large":      bytes.Repeat([]byte("a"), maxStoredDoc+1),
		"wrong revision": bytes.Replace(good, []byte(res.Items[0].ItemRevision), []byte("abc"), 1),
	}
	for name, b := range tamper {
		w.must(os.WriteFile(w.abs(releaseRel("r-g")), b, 0o644))
		_, err := GetRelease(ctx(), w.s, w.k, "r-g")
		if err == nil {
			t.Errorf("%s accepted", name)
			continue
		}
		ruleIs(t, err, "release_corrupt")
	}
	if _, err := GetRelease(ctx(), w.s, w.k, "missing"); err == nil {
		t.Error("a missing release")
	} else {
		ruleIs(t, err, "release_not_found")
	}
	if _, err := GetRelease(ctx(), w.s, w.k, "Bad"); err == nil {
		t.Error("a bad name")
	}
	// the resolver surfaces a release whose item vanished
	w.must(os.WriteFile(w.abs(releaseRel("r-g")), good, 0o644))
	w.must(os.Remove(w.abs(ItemRel(Identity{Kind: KindSDD, FD: testFD, ID: sdd1}, res.Items[0].ItemRevision))))
	_, err := NewResolver(w.s, w.k).Release(ctx(), "r-g")
	ruleIs(t, err, "item_not_found")
}

func TestReleaseUnixOnlyPlatformStub(t *testing.T) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		t.Skip("the stub path is exercised on the other platforms (build-checked here by vet)")
	}
	w, res := archivedWorld(t, Limits{}, true)
	_, err := mkRelease(t, w, "r-p", "s", riOf(res.Items[0])...)
	if err == nil {
		t.Fatal("CreateRelease must return the unsupported-platform error")
	}
	rs := NewResolver(w.s, w.k)
	readAll(t, rs, locate(t, rs, "fd:"+testFD))
}

// ---- cross-process: two processes race on one release name ----

const helperEnv = "FORGIA_ARCHIVE_TEST_HELPER"

func TestHelperProcessRelease(t *testing.T) {
	if os.Getenv(helperEnv) != "release" {
		t.Skip("helper child")
	}
	root, name, summary, barrier := os.Getenv("HELPER_ROOT"), os.Getenv("HELPER_NAME"), os.Getenv("HELPER_SUMMARY"), os.Getenv("HELPER_BARRIER")
	s, err := vault.OpenStore(root)
	if err != nil {
		fmt.Println("ERR open", err)
		os.Exit(3)
	}
	k := Kit{Schemas: testSchemas(t)}
	var items []ReleaseItem
	for _, p := range strings.Split(os.Getenv("HELPER_ITEMS"), ",") {
		id, rev, _ := strings.Cut(p, "@")
		items = append(items, ReleaseItem{Identity: id, ItemRevision: rev})
	}
	for {
		if _, err := os.Stat(barrier); err == nil {
			break
		}
		runtime.Gosched()
	}
	r, err := CreateRelease(ctx(), s, k, ReleaseRequest{Name: name, Summary: summary, Items: items, Now: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		rule, _ := RuleOf(err)
		fmt.Printf("ERR %s %s\n", vault.CodeOf(err), rule)
		return
	}
	fmt.Printf("OK written=%v view=%v\n", r.Written, r.ViewWritten)
}

func runHelpers(t *testing.T, root, barrier string, jobs []map[string]string) []string {
	t.Helper()
	var cmds []*exec.Cmd
	var outs []*bytes.Buffer
	for _, j := range jobs {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcessRelease$", "-test.v")
		cmd.Env = append(os.Environ(), helperEnv+"=release", "HELPER_ROOT="+root, "HELPER_BARRIER="+barrier)
		for k, v := range j {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
		outs = append(outs, &out)
	}
	if err := os.WriteFile(barrier, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	var res []string
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("child %d: %v\n%s", i, err, outs[i])
		}
		line := ""
		for _, l := range strings.Split(outs[i].String(), "\n") {
			if strings.HasPrefix(l, "OK ") || strings.HasPrefix(l, "ERR ") {
				line = l
			}
		}
		res = append(res, line)
	}
	return res
}

func TestReleaseCreateAcrossProcesses(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns processes")
	}
	w, res := archivedWorld(t, Limits{}, true)
	items := res.Items[0].Identity + "@" + res.Items[0].ItemRevision
	other := res.Items[2].Identity + "@" + res.Items[2].ItemRevision
	dir := t.TempDir()
	for i := 0; i < 25; i++ {
		same, diff := fmt.Sprintf("same-%02d", i), fmt.Sprintf("diff-%02d", i)
		out := runHelpers(t, w.root, filepath.Join(dir, fmt.Sprintf("go-%02d", i)), []map[string]string{
			{"HELPER_NAME": same, "HELPER_SUMMARY": "identical", "HELPER_ITEMS": items},
			{"HELPER_NAME": same, "HELPER_SUMMARY": "identical", "HELPER_ITEMS": items},
			{"HELPER_NAME": diff, "HELPER_SUMMARY": "variant A", "HELPER_ITEMS": items},
			{"HELPER_NAME": diff, "HELPER_SUMMARY": "variant B", "HELPER_ITEMS": other},
		})
		written := 0
		for _, l := range out[:2] {
			switch {
			case strings.HasPrefix(l, "OK written=true"):
				written++
			case strings.HasPrefix(l, "OK written=false"):
			default:
				t.Fatalf("iteration %d identical: %q", i, l)
			}
		}
		if written != 1 {
			t.Fatalf("iteration %d: %d writers for identical releases: %v", i, written, out)
		}
		ok, conflict := 0, 0
		for _, l := range out[2:] {
			switch {
			case strings.HasPrefix(l, "OK written=true"):
				ok++
			case l == "ERR conflict release_conflict":
				conflict++
			default:
				t.Fatalf("iteration %d different: %q", i, l)
			}
		}
		if ok != 1 || conflict != 1 {
			t.Fatalf("iteration %d: %d ok, %d conflict: %v", i, ok, conflict, out)
		}
	}
}
