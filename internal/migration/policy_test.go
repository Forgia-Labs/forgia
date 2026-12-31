package migration

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
	"github.com/forgia-labs/forgia/internal/testfixture"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-002: the policy gate (cases G-01 to G-07).

// denyPolicy renders a deny policy with the given read and write patterns.
func denyPolicy(read, write []string) string {
	list := func(patterns []string) string {
		quoted := make([]string, len(patterns))
		for i, p := range patterns {
			quoted[i] = fmt.Sprintf("%q", p)
		}
		return "[" + strings.Join(quoted, ", ") + "]"
	}
	return "[read]\npatterns = " + list(read) + "\n\n[write]\npatterns = " + list(write) + "\n"
}

const policyRel = ".forgia/guardrails/deny.toml"

func TestUntouchedPolicyOf091IsEnabled(t *testing.T) { // G-01
	root := newScaffold(t)
	stock, err := fs.ReadFile(forgia.VaultTemplateFS(), "guardrails/deny.toml")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(policyRel))); err != nil || string(got) != string(stock) {
		t.Fatalf("the fixture does not hold the untouched policy: %v", err)
	}
	p := mustPlan(t, root)
	wantEnabled(t, p)
	want := []AnchoredPattern{
		{Kind: "write", Pattern: ".forgia/constitution.md", Matches: 1},
		{Kind: "write", Pattern: ".forgia/config.toml", Matches: 1},
		{Kind: "write", Pattern: ".forgia/guardrails/deny.toml", Matches: 1},
	}
	if len(p.Policy.AnchoredPatterns) != len(want) {
		t.Fatalf("anchored patterns: %+v", p.Policy.AnchoredPatterns)
	}
	for i, w := range want {
		if p.Policy.AnchoredPatterns[i] != w {
			t.Fatalf("anchored pattern %d: %+v, want %+v", i, p.Policy.AnchoredPatterns[i], w)
		}
	}
	if p.Policy.SHA256 != digestOf(t, root, policyRel) {
		t.Fatalf("policy digest %s", p.Policy.SHA256)
	}
	// The three write-protected files and the ignore list are an identity
	// carry: the write patterns are not applied to them.
	for _, rel := range []string{".forgia/constitution.md", ".forgia/config.toml", policyRel, ".forgia/guardrails/ignore"} {
		if !carried(p, rel) {
			t.Fatalf("%s is not carried: %+v", rel, p.Carry)
		}
		if scaffoldAt(p, rel) != nil {
			t.Fatalf("%s is carried and scaffolded", rel)
		}
	}
	if len(p.Carry) != 4 {
		t.Fatalf("carry: %+v", p.Carry)
	}
	// The scaffold list is what the write gate checked: the three new files
	// and the ignore file that the template replaces.
	var paths []string
	for _, s := range p.Scaffold {
		paths = append(paths, s.Path+" "+s.Reason)
	}
	if got := strings.Join(paths, ", "); got != ".forgia/.gitignore replaces_different, .forgia/migration-complete.json new, .forgia/migration.json new, .forgia/steering.toml new" {
		t.Fatalf("scaffold: %s", got)
	}
}

func TestUnusablePolicyBlocksAndThePlanIsStillPrinted(t *testing.T) { // G-02
	cases := map[string]func(t *testing.T, root string){
		"missing":   func(t *testing.T, root string) { remove(t, root, policyRel) },
		"malformed": func(t *testing.T, root string) { write(t, root, policyRel, "[read\npatterns = [") },
		"a directory": func(t *testing.T, root string) {
			remove(t, root, policyRel)
			write(t, root, policyRel+"/inner.toml", "[read]\npatterns = []\n")
		},
		"a symbolic link": func(t *testing.T, root string) {
			write(t, root, "elsewhere.toml", denyPolicy(nil, nil))
			remove(t, root, policyRel)
			if err := os.Symlink(filepath.Join(root, "elsewhere.toml"), filepath.Join(root, filepath.FromSlash(policyRel))); err != nil {
				t.Fatal(err)
			}
		},
		"not readable": func(t *testing.T, root string) {
			if os.Geteuid() == 0 {
				t.Skip("a file mode does not stop the superuser")
			}
			full := filepath.Join(root, filepath.FromSlash(policyRel))
			if err := os.Chmod(full, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(full, 0o644) })
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			legacyFamily(t, root, "FD-001")
			build(t, root)
			before := projectTree(t, root)
			var seen reads
			p, err := buildWith(t, root, Options{trace: seen.record})
			if err != nil {
				t.Fatalf("the plan must still be printed: %v", err)
			}
			b := wantBlocked(t, p, RulePolicyUnusable)
			if b.Path != policyRel || len(p.BlockedBy) != 1 {
				t.Fatalf("blocked by %+v", p.BlockedBy)
			}
			// Nothing was read without a policy, and the stock policy was not
			// substituted: no head, no item, no pattern.
			if p.SourceHead != "" || len(p.Carry)+len(p.Recover)+len(p.Manual)+len(p.Scaffold) != 0 || len(p.Policy.AnchoredPatterns) != 0 || p.Policy.SHA256 != "" {
				t.Fatalf("a plan without a usable policy holds content: %+v", p)
			}
			for _, e := range seen.events {
				if !strings.HasPrefix(e, "lstat ") {
					t.Fatalf("read without a policy: %s", e)
				}
			}
			if !hex64.MatchString(p.PlanDigest) {
				t.Fatalf("digest %q", p.PlanDigest)
			}
			again, err := buildWith(t, root, Options{})
			if err != nil || again.PlanDigest != p.PlanDigest {
				t.Fatalf("the blocked plan is not stable: %v", err)
			}
			if after := projectTree(t, root); after != before {
				t.Fatal("the plan changed the project")
			}
		})
	}
}

func TestPolicyThatDeniesAMigrationFileBlocks(t *testing.T) { // G-03
	for _, pattern := range []string{".forgia/steering.toml", ".forgia/migration.json", ".forgia/migration-complete.json", ".forgia/migration*.json", ".forgia/*.toml", "**/steering.toml"} {
		t.Run(pattern, func(t *testing.T) {
			root := newScaffold(t)
			write(t, root, policyRel, denyPolicy([]string{"**/.env"}, []string{pattern}))
			p := mustPlan(t, root)
			wantBlocked(t, p, RulePolicyDeniesWrite)
			for _, b := range blocks(p, RulePolicyDeniesWrite) {
				if b.Pattern != pattern {
					t.Fatalf("the blocking pattern is not named: %+v", b)
				}
				if b.Path != ".forgia/steering.toml" && b.Path != ".forgia/migration.json" && b.Path != ".forgia/migration-complete.json" {
					t.Fatalf("unexpected blocked path %s", b.Path)
				}
			}
			// Each of the three literal patterns blocks exactly its file.
			if !strings.ContainsAny(pattern, "*") {
				if got := blocks(p, RulePolicyDeniesWrite); len(got) != 1 || got[0].Path != pattern {
					t.Fatalf("blocked by %+v", got)
				}
			}
		})
	}
	// A read pattern on a new file blocks as well: every write is read back.
	t.Run("read pattern on a new file", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy([]string{"**/migration.json"}, nil))
		p := mustPlan(t, root)
		b := wantBlocked(t, p, RulePolicyDeniesWrite)
		if b.Path != ".forgia/migration.json" || b.Pattern != "**/migration.json" {
			t.Fatalf("%+v", b)
		}
	})
}

func TestAnchoredReadPatternBlocksOnlyWithAMatch(t *testing.T) { // G-04
	root := newScaffold(t)
	write(t, root, policyRel, denyPolicy([]string{".forgia/private/**", "!.forgia/private/public.md"}, []string{".forgia/constitution.md", ".forgia/ops/**"}))
	// No matching entry: listed with count 0, enabled.
	p := mustPlan(t, root)
	wantEnabled(t, p)
	want := []AnchoredPattern{
		{Kind: "read", Pattern: ".forgia/private/**", Matches: 0},
		{Kind: "read", Pattern: ".forgia/private/public.md", Matches: 0, Exception: true},
		{Kind: "write", Pattern: ".forgia/constitution.md", Matches: 1},
		{Kind: "write", Pattern: ".forgia/ops/**", Matches: 2}, // the directory _templates and its file
	}
	if fmt.Sprint(p.Policy.AnchoredPatterns) != fmt.Sprint(want) {
		t.Fatalf("anchored patterns %+v, want %+v", p.Policy.AnchoredPatterns, want)
	}

	// One matching file: blocked, count 1. The anchored write pattern with
	// matches is listed only.
	write(t, root, ".forgia/private/note.md", "PRIVATE-MARKER\n")
	p = mustPlan(t, root)
	b := wantBlocked(t, p, RulePolicyAnchoredRead)
	if b.Pattern != ".forgia/private/**" || len(p.BlockedBy) != 1 {
		t.Fatalf("blocked by %+v", p.BlockedBy)
	}
	if p.Policy.AnchoredPatterns[0] != (AnchoredPattern{Kind: "read", Pattern: ".forgia/private/**", Matches: 1}) {
		t.Fatalf("anchored patterns %+v", p.Policy.AnchoredPatterns)
	}
	canon, _ := p.Canonical()
	if strings.Contains(string(canon), "PRIVATE-MARKER") {
		t.Fatal("the plan holds the content of a denied file")
	}
	wantManual(t, p, ".forgia/private/note.md", ReasonPolicyDenied)

}

// anchoredPattern returns the listed anchored pattern, which must be there
// exactly once.
func anchoredPattern(t *testing.T, p *Plan, kind, pattern string) AnchoredPattern {
	t.Helper()
	var found []AnchoredPattern
	for _, a := range p.Policy.AnchoredPatterns {
		if a.Kind == kind && a.Pattern == pattern {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s pattern %s is listed %d time(s): %+v", kind, pattern, len(found), p.Policy.AnchoredPatterns)
	}
	return found[0]
}

// The anchored-pattern gate counts over the whole original tree: the entries
// below logs/ and run/ are outside the source head and still exist, so a read
// pattern anchored at one of them blocks. Only the two lock files are left
// out. The count takes names only.
func TestAnchoredPatternGateCountsTheWholeOriginalTree(t *testing.T) { // G-04
	t.Run("exact path below logs", func(t *testing.T) {
		const pattern, rel = ".forgia/logs/review.log", ".forgia/logs/review.log"
		root := newScaffold(t)
		legacyFamily(t, root, "FD-001")
		stock := mustPlan(t, root)
		original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(policyRel)))
		if err != nil {
			t.Fatal(err)
		}
		// The stock 0.9.1 policy with one more read pattern, as in the review.
		edited := strings.Replace(string(original), "patterns = [\n", "patterns = [\n  \""+pattern+"\",\n", 1)
		if edited == string(original) || strings.Index(edited, pattern) > strings.Index(edited, "[write]") {
			t.Fatal("the fixture policy was not edited in its read section")
		}
		write(t, root, policyRel, edited)

		// The file is absent: listed with count 0, enabled.
		absent := mustPlan(t, root)
		wantEnabled(t, absent)
		if a := anchoredPattern(t, absent, "read", pattern); a.Matches != 0 || a.Exception {
			t.Fatalf("%+v", a)
		}
		if absent.SourceHead == stock.SourceHead {
			t.Fatal("the edited policy is not in the head")
		}

		// The file is present: one match, blocked. It is outside the head, so
		// the head is the one without the file; the digest differs because the
		// policy block and the blocking rule differ.
		write(t, root, rel, "REVIEW-LOG-MARKER\n")
		opens := steeringtest.WatchOpens(t, filepath.Join(root, filepath.FromSlash(rel)))
		var seen reads
		present, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, present)
		b := wantBlocked(t, present, RulePolicyAnchoredRead)
		if b.Pattern != pattern || len(present.BlockedBy) != 1 || !strings.Contains(b.Detail, "matches 1 existing entry") {
			t.Fatalf("blocked by %+v", present.BlockedBy)
		}
		if a := anchoredPattern(t, present, "read", pattern); a.Matches != 1 {
			t.Fatalf("%+v", a)
		}
		if present.SourceHead != absent.SourceHead {
			t.Fatalf("a file below logs/ changed the head: %s, without it %s", present.SourceHead, absent.SourceHead)
		}
		if present.PlanDigest == absent.PlanDigest {
			t.Fatal("the count of the gate is not part of the digest")
		}
		// The denied file was counted by its name: never read, hashed or
		// opened, and neither its content nor an entry for it is in the plan.
		for _, e := range seen.events {
			if op, at, _ := strings.Cut(e, " "); at == rel || strings.HasPrefix(at, ".forgia/logs/") {
				t.Fatalf("the plan did %q on a path below logs/", op+" "+at)
			}
		}
		if got := seen.touched(".forgia/logs"); len(got) != 1 || got[0] != "names .forgia/logs" {
			t.Fatalf("logs/ was not listed by name only: %v", got)
		}
		if opens != nil {
			if counts := opens.Counts(); len(counts) != 0 {
				t.Fatalf("the denied file below logs/ was opened: %v", counts)
			}
		}
		canon, _ := present.Canonical()
		if strings.Contains(string(canon), "REVIEW-LOG-MARKER") {
			t.Fatal("the plan holds the content of a denied file")
		}
		if manualAt(present, rel) != nil || recoveredFile(present, rel) != nil {
			t.Fatal("a file below logs/ is in a list of the plan")
		}
		if c := category(present, CategoryLogs); c == nil || !c.OutsideHead || c.Count != nil || len(c.Paths) != 0 {
			t.Fatalf("category logs: %+v", c)
		}

		// Another file below logs/ that the pattern does not name changes
		// neither the head nor the digest.
		write(t, root, ".forgia/logs/session.log", "log\n")
		write(t, root, ".forgia/run/forgia.pid", "1\n")
		again := mustPlan(t, root)
		if again.SourceHead != present.SourceHead || again.PlanDigest != present.PlanDigest {
			t.Fatal("an unmatched runtime file changed the head or the digest")
		}
		// Without the file the plan is the first one again.
		remove(t, root, rel)
		if back := mustPlan(t, root); back.PlanDigest != absent.PlanDigest || !back.Enable {
			t.Fatalf("the plan without the file: digest %s enable %v, want %s", back.PlanDigest, back.Enable, absent.PlanDigest)
		}
		// A change to an FD changes both the head and the digest.
		write(t, root, ".forgia/fd/FD-001-feature.md", testfixture.LegacyFD("FD-001", "approved"))
		if changed := mustPlan(t, root); changed.SourceHead == absent.SourceHead || changed.PlanDigest == absent.PlanDigest {
			t.Fatal("a changed FD left the head or the digest unchanged")
		}
	})
	t.Run("patterns below run and logs", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy([]string{".forgia/run/**", ".forgia/logs/**"}, []string{".forgia/run/**"}))
		// Neither directory exists: count 0, enabled.
		remove(t, root, ".forgia/logs")
		remove(t, root, ".forgia/run")
		empty := mustPlan(t, root)
		wantEnabled(t, empty)
		for _, a := range empty.Policy.AnchoredPatterns {
			if a.Matches != 0 {
				t.Fatalf("a pattern matches in an empty tree: %+v", a)
			}
		}
		// One file below run/: the read pattern blocks, the write pattern is
		// listed with the same count, and logs/ still has no match.
		write(t, root, ".forgia/run/forgia.pid", "4242\n")
		p := mustPlan(t, root)
		b := wantBlocked(t, p, RulePolicyAnchoredRead)
		if b.Pattern != ".forgia/run/**" || len(p.BlockedBy) != 1 {
			t.Fatalf("blocked by %+v", p.BlockedBy)
		}
		if a := anchoredPattern(t, p, "read", ".forgia/run/**"); a.Matches != 1 {
			t.Fatalf("%+v", a)
		}
		if a := anchoredPattern(t, p, "write", ".forgia/run/**"); a.Matches != 1 {
			t.Fatalf("%+v", a)
		}
		if a := anchoredPattern(t, p, "read", ".forgia/logs/**"); a.Matches != 0 {
			t.Fatalf("%+v", a)
		}
		if p.SourceHead != empty.SourceHead {
			t.Fatal("a file below run/ changed the head")
		}
		// Every entry below the two directories counts, at any depth: the
		// directory x, its file, and the first file; then two below logs/.
		write(t, root, ".forgia/run/x/state.json", "{}\n")
		write(t, root, ".forgia/logs/deep/older.log", "log\n")
		opens := steeringtest.WatchOpens(t, filepath.Join(root, ".forgia", "run", "forgia.pid"),
			filepath.Join(root, ".forgia", "run", "x", "state.json"), filepath.Join(root, ".forgia", "logs", "deep", "older.log"))
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, p)
		if a := anchoredPattern(t, p, "read", ".forgia/run/**"); a.Matches != 3 {
			t.Fatalf("%+v", a)
		}
		if a := anchoredPattern(t, p, "read", ".forgia/logs/**"); a.Matches != 2 {
			t.Fatalf("%+v", a)
		}
		if len(blocks(p, RulePolicyAnchoredRead)) != 2 || p.Enable {
			t.Fatalf("blocked by %+v", p.BlockedBy)
		}
		if p.SourceHead != empty.SourceHead {
			t.Fatal("files below logs/ and run/ changed the head")
		}
		for _, e := range seen.events {
			op, at, _ := strings.Cut(e, " ")
			if (strings.HasPrefix(at, ".forgia/run") || strings.HasPrefix(at, ".forgia/logs")) && op != "names" {
				t.Fatalf("the plan did more than list names: %s", e)
			}
		}
		if opens != nil {
			if counts := opens.Counts(); len(counts) != 0 {
				t.Fatalf("files below logs/ and run/ were opened: %v", counts)
			}
		}
	})
	t.Run("a symbolic link below logs is counted by name and not followed", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy([]string{".forgia/logs/**"}, nil))
		write(t, root, "elsewhere/a.log", "a\n")
		write(t, root, "elsewhere/b.log", "b\n")
		if err := os.MkdirAll(filepath.Join(root, ".forgia", "logs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, ".forgia", "logs", "link")); err != nil {
			t.Fatal(err)
		}
		opens := steeringtest.WatchOpens(t, filepath.Join(root, "elsewhere"))
		p := mustPlan(t, root)
		if a := anchoredPattern(t, p, "read", ".forgia/logs/**"); a.Matches != 1 {
			t.Fatalf("%+v", a)
		}
		if opens != nil {
			if counts := opens.Counts(); len(counts) != 0 {
				t.Fatalf("the link below logs/ was followed: %v", counts)
			}
		}
	})
	t.Run("the two lock files are not counted", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy([]string{".forgia/.authoring.lock", ".forgia/archive/.archive.lock"}, nil))
		wantEnabled(t, mustPlan(t, root))
		write(t, root, ".forgia/.authoring.lock", "")
		if err := os.MkdirAll(filepath.Join(root, ".forgia", "archive"), 0o755); err != nil {
			t.Fatal(err)
		}
		withDir := mustPlan(t, root) // the directory archive/ is in the head
		write(t, root, ".forgia/archive/.archive.lock", "")
		p := mustPlan(t, root)
		wantEnabled(t, p)
		for _, pattern := range []string{".forgia/.authoring.lock", ".forgia/archive/.archive.lock"} {
			if a := anchoredPattern(t, p, "read", pattern); a.Matches != 0 {
				t.Fatalf("a lock file was counted: %+v", a)
			}
		}
		if p.SourceHead != withDir.SourceHead || p.PlanDigest != withDir.PlanDigest {
			t.Fatal("a lock file changed the head or the digest")
		}
		// The control: the same pattern form on another file of the same
		// directory counts and blocks.
		write(t, root, policyRel, denyPolicy([]string{".forgia/archive/other.lock"}, nil))
		write(t, root, ".forgia/archive/other.lock", "")
		p = mustPlan(t, root)
		if b := wantBlocked(t, p, RulePolicyAnchoredRead); b.Pattern != ".forgia/archive/other.lock" {
			t.Fatalf("%+v", b)
		}
	})
	t.Run("the stock policy is not affected by runtime files", func(t *testing.T) {
		root := newScaffold(t)
		legacyFamily(t, root, "FD-001")
		remove(t, root, ".forgia/logs")
		remove(t, root, ".forgia/run")
		base := mustPlan(t, root)
		wantEnabled(t, base)
		for _, rel := range []string{".forgia/logs/review.log", ".forgia/logs/deep/older.log", ".forgia/run/forgia.pid", ".forgia/run/x/state.json"} {
			write(t, root, rel, "transient\n")
			p := mustPlan(t, root)
			if p.SourceHead != base.SourceHead || p.PlanDigest != base.PlanDigest || !p.Enable {
				t.Fatalf("%s: head %s digest %s enable %v; base head %s digest %s", rel, p.SourceHead, p.PlanDigest, p.Enable, base.SourceHead, base.PlanDigest)
			}
		}
		write(t, root, ".forgia/fd/FD-001-feature.md", testfixture.LegacyFD("FD-001", "approved"))
		if p := mustPlan(t, root); p.SourceHead == base.SourceHead || p.PlanDigest == base.PlanDigest {
			t.Fatal("a changed FD left the head or the digest unchanged")
		}
	})
}

// unlistable creates the directory root/rel and takes every permission from
// it for the time of the test, so that it cannot be listed. The mode is
// restored before the temporary directory of the test is removed. The test is
// skipped for the superuser, whom a mode does not stop.
func unlistable(t *testing.T, root, rel string) (restore func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("a directory mode does not stop the superuser")
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(full, 0); err != nil {
		t.Fatal(err)
	}
	restore = func() { _ = os.Chmod(full, 0o755) }
	t.Cleanup(restore)
	return restore
}

// namesOps returns the names-only listings that a plan made.
func namesOps(seen *reads) []string {
	var out []string
	for _, e := range seen.events {
		if strings.HasPrefix(e, "names ") {
			out = append(out, e)
		}
	}
	return out
}

// incompleteMember reports the member "incomplete" of one anchored pattern in
// the JSON form of the plan, and whether the member is present.
func incompleteMember(t *testing.T, p *Plan, kind, pattern string) (value, present bool) {
	t.Helper()
	m, err := p.Map()
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range m["policy"].(map[string]any)["anchored_patterns"].([]any) {
		a := raw.(map[string]any)
		if a["kind"] == kind && a["pattern"] == pattern {
			v, ok := a["incomplete"]
			if !ok {
				return false, false
			}
			return v.(bool), true
		}
	}
	t.Fatalf("%s pattern %s is not listed", kind, pattern)
	return false, false
}

// Designer decision D-2: the plan goes below logs/ and run/ only when an
// anchored pattern can reach the branch, and it never passes an incomplete
// count. The reproduction of the independent review
// (unlistable-runtime.json): with the stock 0.9.1 policy, a directory
// .forgia/logs/runtime-private that cannot be listed made the plan fail with
// io_error, although no pattern of that policy can reach logs/.
func TestAnchoredPatternGateDescendsOnlyWhereAPatternReaches(t *testing.T) { // G-04
	const private = ".forgia/logs/runtime-private"

	// (a) The stock policy: no descent, so the directory cannot fail the plan
	// and changes neither the head nor the digest.
	t.Run("stock policy and an unlistable runtime directory", func(t *testing.T) {
		for _, dir := range []string{private, ".forgia/run/private"} {
			root := newScaffold(t)
			legacyFamily(t, root, "FD-001")
			if err := os.MkdirAll(filepath.Join(root, ".forgia", "run"), 0o755); err != nil {
				t.Fatal(err)
			}
			base := mustPlan(t, root)
			wantEnabled(t, base)
			unlistable(t, root, dir)
			var seen reads
			p, err := buildWith(t, root, Options{trace: seen.record})
			if err != nil {
				t.Fatalf("%s: the plan failed: %v", dir, err)
			}
			checkPlan(t, root, p)
			wantEnabled(t, p)
			if p.SourceHead != base.SourceHead || p.PlanDigest != base.PlanDigest {
				t.Fatalf("%s changed the plan: head %s digest %s, without it head %s digest %s", dir, p.SourceHead, p.PlanDigest, base.SourceHead, base.PlanDigest)
			}
			if got := namesOps(&seen); len(got) != 0 {
				t.Fatalf("the plan listed names with the stock policy: %v", got)
			}
			for _, branch := range []string{".forgia/logs", ".forgia/run"} {
				// The store lists .forgia and records the two entries; nothing is
				// done on or below them.
				if got := seen.touched(branch); len(got) != 0 {
					t.Fatalf("the plan touched %s: %v", branch, got)
				}
			}
			for _, a := range p.Policy.AnchoredPatterns {
				if a.Incomplete {
					t.Fatalf("a stock pattern is incomplete: %+v", a)
				}
			}
		}
	})

	// (b) A read pattern that reaches the branch: the count is incomplete, so
	// the plan is blocked. It is not an error.
	t.Run("read pattern below logs and an unlistable directory there", func(t *testing.T) {
		for pattern, matches := range map[string]int{
			".forgia/logs/**":                            1, // the directory itself, by its name
			".forgia/logs/runtime-private/secret.log":    0,
			".forgia/logs/*/secret.log":                  0,
			".forgia/logs/runtime-private/deeper/**":     0,
			".forgia/logs/runtime-private/[a-z]*.secret": 0,
		} {
			root := newScaffold(t)
			write(t, root, policyRel, denyPolicy([]string{pattern}, nil))
			absent := mustPlan(t, root)
			wantEnabled(t, absent)
			restore := unlistable(t, root, private)
			var seen reads
			p, err := buildWith(t, root, Options{trace: seen.record})
			if err != nil {
				t.Fatalf("%s: an incomplete count is not an error: %v", pattern, err)
			}
			checkPlan(t, root, p)
			b := wantBlocked(t, p, RulePolicyAnchoredRead)
			if b.Pattern != pattern || b.Path != private || len(p.BlockedBy) != 1 {
				t.Fatalf("%s: blocked by %+v", pattern, p.BlockedBy)
			}
			if !strings.Contains(b.Detail, "incomplete") || !strings.Contains(b.Detail, private+" cannot be listed") {
				t.Fatalf("%s: the block does not say that the count is incomplete: %s", pattern, b.Detail)
			}
			if a := anchoredPattern(t, p, "read", pattern); !a.Incomplete || a.Matches != matches {
				t.Fatalf("%s: %+v, want incomplete with %d match(es)", pattern, a, matches)
			}
			if v, present := incompleteMember(t, p, "read", pattern); !present || !v {
				t.Fatalf("%s: the JSON plan does not hold incomplete: true", pattern)
			}
			if _, present := incompleteMember(t, absent, "read", pattern); present {
				t.Fatalf("%s: a complete count holds the member incomplete", pattern)
			}
			if p.SourceHead != absent.SourceHead {
				t.Fatalf("%s: a directory below logs/ changed the head", pattern)
			}
			if got := strings.Join(namesOps(&seen), ", "); got != "names .forgia/logs, names "+private {
				t.Fatalf("%s: names listings: %s", pattern, got)
			}
			var text strings.Builder
			p.WriteText(&text)
			if !strings.Contains(text.String(), "the count is incomplete") {
				t.Fatalf("%s: the text plan shows the count as complete:\n%s", pattern, text.String())
			}
			// The same directory, listable: the count is complete again.
			restore()
			p = mustPlan(t, root)
			if a := anchoredPattern(t, p, "read", pattern); a.Incomplete || a.Matches != matches {
				t.Fatalf("%s, listable: %+v", pattern, a)
			}
			if p.Enable != (matches == 0) {
				t.Fatalf("%s, listable: enable %v with %d match(es)", pattern, p.Enable, matches)
			}
		}
	})

	// (c) A pattern that cannot reach logs/: no descent, and the unlistable
	// directory is not a finding.
	t.Run("read pattern elsewhere and an unlistable directory below logs", func(t *testing.T) {
		for _, pattern := range []string{".forgia/fd/**", ".forgia/private/**", ".forgia/logs-old/**", ".forgia/run/**"} {
			root := newScaffold(t)
			write(t, root, policyRel, denyPolicy([]string{pattern}, nil))
			without := mustPlan(t, root)
			unlistable(t, root, private)
			var seen reads
			p, err := buildWith(t, root, Options{trace: seen.record})
			if err != nil {
				t.Fatalf("%s: %v", pattern, err)
			}
			checkPlan(t, root, p)
			for _, op := range namesOps(&seen) {
				if strings.HasPrefix(op, "names .forgia/logs") {
					t.Fatalf("%s: the plan went below logs/: %v", pattern, namesOps(&seen))
				}
			}
			for _, b := range p.BlockedBy {
				if b.Path == private || strings.Contains(b.Detail, private) {
					t.Fatalf("%s: blocked by the directory below logs/: %+v", pattern, b)
				}
			}
			if p.SourceHead != without.SourceHead || p.PlanDigest != without.PlanDigest || p.Enable != without.Enable {
				t.Fatalf("%s: the directory below logs/ changed the plan", pattern)
			}
			// .forgia/fd/** blocks for a reason of its own: it matches the
			// directory fd/_templates of the scaffold, which the store then does
			// not list. The other patterns match nothing and have a complete
			// count.
			a := anchoredPattern(t, p, "read", pattern)
			if pattern == ".forgia/fd/**" {
				b := wantBlocked(t, p, RulePolicyAnchoredRead)
				if b.Path != ".forgia/fd/_templates" || !a.Incomplete || a.Matches != 1 {
					t.Fatalf("%s: %+v, blocked by %+v", pattern, a, p.BlockedBy)
				}
				continue
			}
			wantEnabled(t, p)
			if a.Incomplete || a.Matches != 0 {
				t.Fatalf("%s: %+v", pattern, a)
			}
		}
	})

	// (d) A write pattern is listed only: with an incomplete count it is
	// listed as incomplete and does not block.
	t.Run("write pattern below run and an unlistable directory there", func(t *testing.T) {
		const pattern, dir = ".forgia/run/**", ".forgia/run/private"
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy(nil, []string{pattern}))
		write(t, root, ".forgia/run/forgia.pid", "4242\n")
		without := mustPlan(t, root)
		wantEnabled(t, without)
		if a := anchoredPattern(t, without, "write", pattern); a.Incomplete || a.Matches != 1 {
			t.Fatalf("%+v", a)
		}
		unlistable(t, root, dir)
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, p)
		wantEnabled(t, p)
		if a := anchoredPattern(t, p, "write", pattern); !a.Incomplete || a.Matches != 2 { // the file and the directory, by name
			t.Fatalf("%+v", a)
		}
		if v, present := incompleteMember(t, p, "write", pattern); !present || !v {
			t.Fatal("the JSON plan does not hold incomplete: true")
		}
		if p.SourceHead != without.SourceHead {
			t.Fatal("a directory below run/ changed the head")
		}
		if got := strings.Join(namesOps(&seen), ", "); got != "names .forgia/run, names "+dir {
			t.Fatalf("names listings: %s", got)
		}
		// An exception never blocks either.
		write(t, root, policyRel, denyPolicy([]string{"!.forgia/run/**"}, nil))
		p = mustPlan(t, root)
		wantEnabled(t, p)
		if a := anchoredPattern(t, p, "read", pattern); !a.Incomplete || !a.Exception {
			t.Fatalf("%+v", a)
		}
	})

	// (e) The exact-path case, with the file present, is
	// TestAnchoredPatternGateCountsTheWholeOriginalTree/exact_path_below_logs:
	// one match, blocked, the head of the tree without the file. Here: the
	// descent is limited to the directories that the pattern can reach.
	t.Run("only the reachable sub-directories are listed", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy([]string{".forgia/logs/a/review.log"}, nil))
		write(t, root, ".forgia/logs/a/review.log", "log\n")
		write(t, root, ".forgia/logs/a/deep/other.log", "log\n")
		write(t, root, ".forgia/logs/b/review.log", "log\n")
		unlistable(t, root, ".forgia/logs/c")
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, p)
		b := wantBlocked(t, p, RulePolicyAnchoredRead)
		if b.Path != "" || !strings.Contains(b.Detail, "matches 1 existing entry") {
			t.Fatalf("%+v", b)
		}
		if a := anchoredPattern(t, p, "read", ".forgia/logs/a/review.log"); a.Incomplete || a.Matches != 1 {
			t.Fatalf("%+v", a)
		}
		if got := strings.Join(namesOps(&seen), ", "); got != "names .forgia/logs, names .forgia/logs/a" {
			t.Fatalf("names listings: %s", got)
		}
	})

	// (f) The same principle inside the head: a directory that the store does
	// not list, below which an anchored pattern can match. The reproduction of
	// the previous pass (repro/denied-dir): the read patterns
	// .forgia/x/secrets/a/key.txt and **/secrets/**.
	t.Run("denied directory inside the head", func(t *testing.T) {
		const exact, dir, key = ".forgia/x/secrets/a/key.txt", ".forgia/x/secrets/a", ".forgia/x/secrets/a/key.txt"
		root := newScaffold(t)
		write(t, root, key, "KEY-SECRET-MARKER\n")
		// Only the pattern that is not anchored: the directory is manual, as
		// before, and nothing blocks.
		write(t, root, policyRel, denyPolicy([]string{"**/secrets/**"}, nil))
		p := mustPlan(t, root)
		wantEnabled(t, p)
		if m := wantManual(t, p, dir, ReasonPolicyDenied); m.Kind != "dir" {
			t.Fatalf("%+v", m)
		}
		if len(p.Policy.AnchoredPatterns) != 0 {
			t.Fatalf("anchored patterns: %+v", p.Policy.AnchoredPatterns)
		}
		// With an anchored pattern that cannot reach below the directory: the
		// same.
		write(t, root, policyRel, denyPolicy([]string{".forgia/x/other/**", "**/secrets/**"}, []string{".forgia/x/secrets/b/**"}))
		p = mustPlan(t, root)
		wantEnabled(t, p)
		wantManual(t, p, dir, ReasonPolicyDenied)
		for _, a := range p.Policy.AnchoredPatterns {
			if a.Incomplete || a.Matches != 0 {
				t.Fatalf("%+v", a)
			}
		}
		// With the anchored pattern on a file below it: the count of that
		// pattern is incomplete, and the plan is blocked.
		write(t, root, policyRel, denyPolicy([]string{exact, "**/secrets/**"}, []string{".forgia/x/secrets/**"}))
		opens := steeringtest.WatchOpens(t, filepath.Join(root, filepath.FromSlash(key)))
		var seen reads
		p, err := buildWith(t, root, Options{trace: seen.record})
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, root, p)
		b := wantBlocked(t, p, RulePolicyAnchoredRead)
		if b.Pattern != exact || b.Path != dir || len(p.BlockedBy) != 1 || !strings.Contains(b.Detail, "incomplete") {
			t.Fatalf("blocked by %+v", p.BlockedBy)
		}
		if a := anchoredPattern(t, p, "read", exact); !a.Incomplete || a.Matches != 0 {
			t.Fatalf("%+v", a)
		}
		// The write pattern reaches it too: listed as incomplete, not blocking.
		// It matches the directory x/secrets/a by its name.
		if a := anchoredPattern(t, p, "write", ".forgia/x/secrets/**"); !a.Incomplete || a.Matches != 1 {
			t.Fatalf("%+v", a)
		}
		wantManual(t, p, dir, ReasonPolicyDenied)
		// The denied directory was not listed by any means, and the file below
		// it was never opened.
		if got := seen.touched(dir); len(got) != 1 || got[0] != "readdir "+dir {
			t.Fatalf("operations on the denied directory: %v", got)
		}
		if got := namesOps(&seen); len(got) != 0 {
			t.Fatalf("names listings: %v", got)
		}
		if opens != nil {
			if counts := opens.Counts(); len(counts) != 0 {
				t.Fatalf("the file below the denied directory was opened: %v", counts)
			}
		}
		canon, _ := p.Canonical()
		if strings.Contains(string(canon), "KEY-SECRET-MARKER") {
			t.Fatal("the plan discloses the content of the file below the denied directory")
		}
		if manualAt(p, key) != nil || recoveredFile(p, key) != nil {
			t.Fatal("the file below the denied directory is in a list of the plan")
		}
	})
	t.Run("directory inside the head that the file system does not list", func(t *testing.T) {
		const dir = ".forgia/x/private"
		ioError := func(t *testing.T, root string) {
			t.Helper()
			p, err := buildWith(t, root, Options{})
			if err == nil || vault.CodeOf(err) != vault.CodeIO {
				t.Fatalf("want the I/O failure of the store, as before; got plan %+v, error %v", p, err)
			}
		}
		// No anchored read pattern can reach below it: the plan fails with the
		// I/O failure of the store, as before. A write pattern does not change
		// that, because it would not block.
		t.Run("stock policy", func(t *testing.T) {
			root := newScaffold(t)
			unlistable(t, root, dir)
			ioError(t, root)
		})
		t.Run("write pattern and exception only", func(t *testing.T) {
			root := newScaffold(t)
			write(t, root, policyRel, denyPolicy([]string{"!" + dir + "/**", ".forgia/x/other/**"}, []string{dir + "/**"}))
			unlistable(t, root, dir)
			ioError(t, root)
		})
		// A read pattern can match below it: the count is incomplete, and that
		// is the finding. The plan is printed with enable false.
		t.Run("read pattern below it", func(t *testing.T) {
			const pattern = dir + "/**"
			root := newScaffold(t)
			write(t, root, policyRel, denyPolicy([]string{pattern}, nil))
			unlistable(t, root, dir)
			p, err := buildWith(t, root, Options{})
			if err != nil {
				t.Fatalf("an incomplete count is not an error: %v", err)
			}
			b := wantBlocked(t, p, RulePolicyAnchoredRead)
			if b.Pattern != pattern || b.Path != dir || len(p.BlockedBy) != 1 || !strings.Contains(b.Detail, dir+" cannot be listed") {
				t.Fatalf("blocked by %+v", p.BlockedBy)
			}
			if a := anchoredPattern(t, p, "read", pattern); !a.Incomplete || a.Matches != 0 {
				t.Fatalf("%+v", a)
			}
			// The head of such a tree is still not computed on its own.
			store, err := vault.OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if head, err := SourceHead(context.Background(), store); err == nil || vault.CodeOf(err) != vault.CodeIO {
				t.Fatalf("SourceHead: %q, %v", head, err)
			}
		})
	})
}

// The rule that decides where the plan lists names: a pattern is cleared for
// a directory only when its plain start proves that it cannot match below it.
func TestAnchoredPatternReach(t *testing.T) { // G-04
	b := &builder{ctx: context.Background()}
	gate := func(pattern string) *gatePattern {
		t.Helper()
		if !anchored(pattern) {
			t.Fatalf("%s is not anchored", pattern)
		}
		match, err := b.patternMatcher(pattern)
		if err != nil {
			t.Fatal(err)
		}
		return &gatePattern{kind: "read", pattern: pattern, match: match, literal: literalPrefix(pattern)}
	}
	const logs, run = ".forgia/logs", ".forgia/run"
	for _, tc := range []struct {
		pattern, dir string
		want         bool
	}{
		{".forgia/logs/**", logs, true},
		{".forgia/logs/review.log", logs, true},
		{".forgia/logs/a/b/c.log", logs, true},
		{".forgia/logs/a/b/c.log", logs + "/a", true},
		{".forgia/logs/a/b/c.log", logs + "/a/b", true},
		{".forgia/logs/a/b/c.log", logs + "/a/x", false},
		{".forgia/logs/a/b/c.log", logs + "/b", false},
		{".forgia/logs/**", run, false},
		{".forgia/run/**", logs, false},
		{".forgia/fd/**", logs, false},
		{".forgia/logs-old/**", logs, false},
		{".forgia/constitution.md", logs, false},
		{".forgia/config.toml", run, false},
		{".forgia/guardrails/deny.toml", logs, false},
		// Wildcards before the branch name: it cannot be shown that the
		// pattern stays out, so it is treated as reaching the branch.
		{".forgia/**", logs, true},
		{".forgia/**/*.log", run, true},
		{".forgia/*.toml", logs, true},
		{".forgia/*/review.log", logs, true},
		{".forgia/log?/x", logs, true},
		{".forgia/lo[g]s/x", logs, true},
		{".forgia/l\\ogs/x", logs, true},
		{".forgia/logs*", logs, true},
		// A plain pattern that is the start of the branch name: the rule does
		// not look at where a pattern ends, so it is not cleared.
		{".forgia/log", logs, true},
		{".forgia", logs, true},
		{".forgia/x/secrets/a/key.txt", ".forgia/x/secrets/a", true},
		{".forgia/x/secrets/a/key.txt", ".forgia/x/secrets/b", false},
		{".forgia/x/other/**", ".forgia/x/secrets/a", false},
	} {
		if got := gate(tc.pattern).reaches(tc.dir); got != tc.want {
			t.Errorf("%s reaches %s: %v, want %v", tc.pattern, tc.dir, got, tc.want)
		}
	}
	// Never less: whenever the matcher of internal/guardrails matches a path
	// below a directory, the pattern reaches that directory and every
	// directory above it.
	patterns := []string{
		".forgia", ".forgia/**", ".forgia/*", ".forgia/*/*", ".forgia/*/*/*", ".forgia/**/*.log", ".forgia/**/a/**", ".forgia/logs/**",
		".forgia/logs/*", ".forgia/logs/*/*", ".forgia/logs/a/**", ".forgia/logs/a/b.log", ".forgia/logs/?/b.log", ".forgia/log[rs]/a/b.log",
		".forgia/run/**", ".forgia/r*/**", ".forgia/run/a", ".forgia/run/.forgia", ".forgia/fd/**", ".forgia/logs-old/**", ".forgia/*.log",
		".forgia/logs/**/b.log", ".forgia/logs**", ".forgia/**/logs/**", ".forgia/logs/a b/**", ".forgia/logs/a+b/*",
	}
	names := []string{"a", "b.log", "x", ".forgia", "logs", "a b", "a+b", "run"}
	var paths []string
	for _, top := range []string{logs, run, ".forgia/fd", ".forgia/logs-old"} {
		for _, n1 := range names {
			paths = append(paths, top+"/"+n1)
			for _, n2 := range names {
				paths = append(paths, top+"/"+n1+"/"+n2)
				for _, n3 := range names {
					paths = append(paths, top+"/"+n1+"/"+n2+"/"+n3)
				}
			}
		}
	}
	for _, pattern := range patterns {
		g := gate(pattern)
		for _, p := range paths {
			if !g.match(p) {
				continue
			}
			for dir := parentDir(p); dir != ".forgia"; dir = parentDir(dir) {
				if !g.reaches(dir) {
					t.Fatalf("%s matches %s and is said not to reach %s", pattern, p, dir)
				}
			}
		}
	}
}

func TestDeniedBaseFileBlocksWithoutDisclosingIt(t *testing.T) { // G-05
	for name, tc := range map[string]struct{ pattern, path string }{
		"constitution": {"**/constitution.md", ".forgia/constitution.md"},
		"config":       {"**/config.toml", ".forgia/config.toml"},
		"ignore list":  {"**/guardrails/ignore", ".forgia/guardrails/ignore"},
	} {
		t.Run(name, func(t *testing.T) {
			root := newScaffold(t)
			write(t, root, policyRel, denyPolicy([]string{tc.pattern}, nil))
			write(t, root, tc.path, "BASE-SECRET-MARKER = \"value\"\n")
			opens := steeringtest.WatchOpens(t, filepath.Join(root, filepath.FromSlash(tc.path)))
			var seen reads
			p, err := buildWith(t, root, Options{trace: seen.record})
			if err != nil {
				t.Fatal(err)
			}
			checkPlan(t, root, p)
			b := wantBlocked(t, p, RulePolicyDeniedBase)
			if b.Path != tc.path || len(p.BlockedBy) != 1 {
				t.Fatalf("blocked by %+v", p.BlockedBy)
			}
			if carried(p, tc.path) {
				t.Fatal("a denied base file is carried")
			}
			wantManual(t, p, tc.path, ReasonPolicyDenied)
			canon, _ := p.Canonical()
			if strings.Contains(string(canon), "BASE-SECRET-MARKER") {
				t.Fatal("the plan discloses the content of a denied base file")
			}
			if got := seen.content(tc.path); len(got) != 0 {
				t.Fatalf("the denied base file was read: %v", got)
			}
			if opens != nil {
				if counts := opens.Counts(); len(counts) != 0 {
					t.Fatalf("the denied base file was opened: %v", counts)
				}
			}
		})
	}
}

func TestUnanchoredReadPatternListsTheFileWithoutReadingIt(t *testing.T) { // G-06
	root := newScaffold(t) // the untouched policy denies **/*.pem
	legacyFamily(t, root, "FD-001")
	base := mustPlan(t, root)
	write(t, root, ".forgia/keys/server.pem", "PEM-SECRET-MARKER\n")
	write(t, root, ".forgia/dev-guide/extra.key", "KEY-SECRET-MARKER\n")
	opens := steeringtest.WatchOpens(t, filepath.Join(root, ".forgia", "keys", "server.pem"), filepath.Join(root, ".forgia", "dev-guide", "extra.key"))
	var seen reads
	p, err := buildWith(t, root, Options{trace: seen.record})
	if err != nil {
		t.Fatal(err)
	}
	checkPlan(t, root, p)
	wantEnabled(t, p) // enable is unaffected
	for _, rel := range []string{".forgia/keys/server.pem", ".forgia/dev-guide/extra.key"} {
		m := wantManual(t, p, rel, ReasonPolicyDenied)
		if m.Kind != "file" {
			t.Fatalf("%s: kind %s", rel, m.Kind)
		}
		if got := seen.content(rel); len(got) != 0 {
			t.Fatalf("%s was read: %v", rel, got)
		}
	}
	if opens != nil {
		if counts := opens.Counts(); len(counts) != 0 {
			t.Fatalf("denied files were opened: %v", counts)
		}
	}
	canon, _ := p.Canonical()
	if strings.Contains(string(canon), "SECRET-MARKER") {
		t.Fatal("the plan discloses the content of a denied file")
	}
	if p.SourceHead == base.SourceHead {
		t.Fatal("a denied file is not in the head listing")
	}
	// The denied file is in the head by path and kind only: other bytes at the
	// same path give the same head.
	write(t, root, ".forgia/keys/server.pem", "other bytes of another length\n")
	again := mustPlan(t, root)
	if again.SourceHead != p.SourceHead || again.PlanDigest != p.PlanDigest {
		t.Fatal("the bytes of a denied file changed the head: it was hashed")
	}
	// The family beside it is still recovered.
	wantRecovered(t, p, "fd-family", ".forgia/fd/FD-001-feature.md")
}

func TestWriteGateCoversEveryScaffoldFileThatDiffers(t *testing.T) { // G-07
	templates := denyPolicy([]string{"**/.env"}, []string{".forgia/sdd/_templates/**"})

	t.Run("customised SDD template", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, templates)
		write(t, root, ".forgia/sdd/_templates/sdd-template.md", "# Our own SDD template\n")
		p := mustPlan(t, root)
		b := wantBlocked(t, p, RulePolicyDeniesWrite)
		if b.Path != ".forgia/sdd/_templates/sdd-template.md" || b.Pattern != ".forgia/sdd/_templates/**" || len(p.BlockedBy) != 1 {
			t.Fatalf("blocked by %+v", p.BlockedBy)
		}
		if s := scaffoldAt(p, b.Path); s == nil || s.Reason != "replaces_different" {
			t.Fatalf("scaffold %+v", s)
		}
		if c := category(p, CategoryTemplates); c == nil || !contains(c.Paths, b.Path) {
			t.Fatalf("the customised template is not counted: %+v", c)
		}
	})
	t.Run("stock templates are an identity", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, templates)
		p := mustPlan(t, root)
		wantEnabled(t, p)
		if scaffoldAt(p, ".forgia/sdd/_templates/sdd-template.md") != nil || scaffoldAt(p, ".forgia/sdd/_templates/sdd-template.yaml") != nil {
			t.Fatalf("an identical template is scaffolded: %+v", p.Scaffold)
		}
	})
	t.Run("a template that the original lacks is new", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, templates)
		remove(t, root, ".forgia/sdd/_templates/sdd-template.yaml")
		p := mustPlan(t, root)
		b := wantBlocked(t, p, RulePolicyDeniesWrite)
		if b.Path != ".forgia/sdd/_templates/sdd-template.yaml" {
			t.Fatalf("%+v", b)
		}
		if s := scaffoldAt(p, b.Path); s == nil || s.Reason != "new" {
			t.Fatalf("scaffold %+v", s)
		}
	})
	t.Run("edited dashboard", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy(nil, []string{".forgia/_dashboard.md"}))
		wantEnabled(t, mustPlan(t, root)) // the stock dashboard is an identity
		write(t, root, ".forgia/_dashboard.md", "# Our dashboard\n")
		p := mustPlan(t, root)
		if b := wantBlocked(t, p, RulePolicyDeniesWrite); b.Path != ".forgia/_dashboard.md" {
			t.Fatalf("%+v", b)
		}
	})
	t.Run("architecture slot judged invalid", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy(nil, []string{".forgia/architecture/glossary.yaml"}))
		wantEnabled(t, mustPlan(t, root)) // the placeholder is an identity
		write(t, root, ".forgia/architecture/glossary.yaml", "terms:\n  - term: reservation\n    meaning: A booked slot.\n")
		p := mustPlan(t, root)
		wantEnabled(t, p) // a valid file is recovered: an identity carry
		wantRecovered(t, p, "architecture", ".forgia/architecture/glossary.yaml")
		write(t, root, ".forgia/architecture/glossary.yaml", "terms: not-a-sequence\n")
		p = mustPlan(t, root)
		if b := wantBlocked(t, p, RulePolicyDeniesWrite); b.Path != ".forgia/architecture/glossary.yaml" {
			t.Fatalf("%+v", b)
		}
		wantManual(t, p, ".forgia/architecture/glossary.yaml", ReasonArchitectureInvalid)
		if s := scaffoldAt(p, ".forgia/architecture/glossary.yaml"); s == nil || s.Reason != "replaces_different" {
			t.Fatalf("the placeholder of the invalid slot is not in the scaffold list: %+v", p.Scaffold)
		}
	})
	t.Run("a new ignore file is a write", func(t *testing.T) {
		root := newScaffold(t)
		write(t, root, policyRel, denyPolicy(nil, []string{".forgia/.gitignore"}))
		p := mustPlan(t, root)
		if b := wantBlocked(t, p, RulePolicyDeniesWrite); b.Path != ".forgia/.gitignore" {
			t.Fatalf("%+v", b)
		}
		// A carried custom file is an identity; the Forgia-owned file is new.
		write(t, root, ".forgia/.gitignore", "/.authoring.lock\n/archive/.archive.lock\n/notes/\n")
		p = mustPlan(t, root)
		wantEnabled(t, p)
		write(t, root, policyRel, denyPolicy(nil, []string{".forgia/steering/.gitignore"}))
		p = mustPlan(t, root)
		if b := wantBlocked(t, p, RulePolicyDeniesWrite); b.Path != OwnedSteeringIgnore {
			t.Fatalf("%+v", b)
		}
	})
}
