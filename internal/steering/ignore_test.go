package steering

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Case N-08 (FD-017, owned by SDD-001): every row of the evaluator table is
// run through the real `git check-ignore` and must give the same answer and
// the same deciding line. Without Git the test fails; it never skips.

// ignoreRow is one question: is path ignored by an ignore file with this
// content. want is the answer the gitignore rules give; it is asserted against
// the evaluator and against Git.
type ignoreRow struct {
	content string
	path    string
	dir     bool
	want    bool
}

const (
	fiveLineBody = "# Local-only files\nlogs/\nrun/\n*.pid\n.beads/\n"
	pkgMember    = "steering/pkg/1.0.0/examples/run/logs/result.md"
)

func ignoreRows(t *testing.T) []ignoreRow {
	t.Helper()
	template := string(vaultIgnoreTemplate())
	return []ignoreRow{
		// comments, blank lines, escapes of "#" and "!"
		{"# c\n\nfoo\n", "foo", false, true},
		{"# c\n\nfoo\n", "c", false, false},
		{"#foo\n", "#foo", false, false},
		{"\\#foo\n", "#foo", false, true},
		{"\\!foo\n", "!foo", false, true},
		{"\\!foo\n", "foo", false, false},
		{"!\n", "x", false, false},
		{"/\nfoo\n", "foo", false, true},
		{"/\nfoo\n", "x", true, false},
		{"foo", "foo", false, true}, // no final newline
		{"\xef\xbb\xbffoo\n", "foo", false, true},
		{"\xef\xbb\xbf# c\nfoo\n", "c", false, false},
		// trailing spaces, tabs, carriage returns
		{"foo   \n", "foo", false, true},
		{"foo\\ \n", "foo ", false, true},
		{"foo\\ \n", "foo", false, false},
		{"foo\\  \n", "foo ", false, true},
		{" foo\n", " foo", false, true},
		{" foo\n", "foo", false, false},
		{"foo\t\n", "foo\t", false, true},
		{"foo\t\n", "foo", false, false},
		{"   \n", "x", false, false},
		{"foo\r\nbar\r\n", "foo", false, true},
		{"foo\r\nbar\r\n", "bar", false, true},
		{"\r\nfoo\r\n", "foo", false, true},
		// negation, last match wins
		{"foo\n!foo\n", "foo", false, false},
		{"!foo\nfoo\n", "foo", false, true},
		{"*.log\n!keep.log\n", "keep.log", false, false},
		{"*.log\n!keep.log\n", "x.log", false, true},
		{"*.log\n!keep.log\n", "d/keep.log", false, false},
		{"*.log\n!keep.log\n", "d/x.log", false, true},
		{"*.log\n!keep.log\nkeep.*\n", "keep.log", false, true},
		// unanchored names
		{"foo\n", "foo", false, true},
		{"foo\n", "foo", true, true},
		{"foo\n", "a/foo", false, true},
		{"foo\n", "a/b/foo", false, true},
		{"foo\n", "foo/x", false, true},
		{"foo\n", "foox", false, false},
		{"foo\n", "a/xfoo", false, false},
		{"Foo\n", "foo", false, false},
		// anchored patterns
		{"/foo\n", "foo", false, true},
		{"/foo\n", "a/foo", false, false},
		{"a/foo\n", "a/foo", false, true},
		{"a/foo\n", "b/a/foo", false, false},
		{"a/foo\n", "a/foo/x", false, true},
		{"/a/foo\n", "a/foo", true, true},
		// directory-only patterns
		{"foo/\n", "foo", true, true},
		{"foo/\n", "foo", false, false},
		{"foo/\n", "a/foo", true, true},
		{"foo/\n", "a/foo", false, false},
		{"foo/\n", "a/foo/x", false, true},
		{"/foo/\n", "foo", true, true},
		{"/foo/\n", "a/foo", true, false},
		{"a/b/\n", "a/b", true, true},
		{"a/b/\n", "a/b", false, false},
		{"a/b/\n", "x/a/b", true, false},
		{"foo//\n", "foo", true, false},
		// "*"
		{"*.pid\n", "x.pid", false, true},
		{"*.pid\n", "a/b/x.pid", false, true},
		{"*.pid\n", "x.pidx", false, false},
		{"*.pid\n", ".pid", false, true},
		{"/*.pid\n", "x.pid", false, true},
		{"/*.pid\n", "a/x.pid", false, false},
		{"a/*\n", "a/b", false, true},
		{"a/*\n", "a/b/c", false, true},
		{"a/*\n", "a", true, false},
		{"a/*/c\n", "a/b/c", false, true},
		{"a/*/c\n", "a/c", false, false},
		{"a/*/c\n", "a/b/d/c", false, false},
		{"a*c\n", "abc", false, true},
		{"a*c\n", "ac", false, true},
		{"a*c\n", "abd", false, false},
		{"*\n", "x", false, true},
		{"*\n", "a/b", false, true},
		{"x/a*b*c\n", "x/a1b2c", false, true},
		{"x/a*b*c\n", "x/a1b2", false, false},
		{"x/a*b*c\n", "x/a1/b2c", false, false},
		// "?"
		{"f?o\n", "foo", false, true},
		{"f?o\n", "fo", false, false},
		{"f?o\n", "f/o", false, false},
		{"a/?\n", "a/b", false, true},
		{"a/?\n", "a/bc", false, false},
		{"a/b?c\n", "a/b/c", false, false},
		{"caf?\n", "caf\xc3\xa9", false, false}, // one "?" is one byte
		{"caf??\n", "caf\xc3\xa9", false, true},
		// "[...]"
		{"[abc].txt\n", "a.txt", false, true},
		{"[abc].txt\n", "d.txt", false, false},
		{"[a-c]x\n", "bx", false, true},
		{"[a-c]x\n", "dx", false, false},
		{"[!a-c]x\n", "dx", false, true},
		{"[!a-c]x\n", "bx", false, false},
		{"[^a-c]x\n", "dx", false, true},
		{"[^a-c]x\n", "bx", false, false},
		{"[]]x\n", "]x", false, true},
		{"[]-]x\n", "-x", false, true},
		{"[]-]x\n", "]x", false, true},
		{"[]-]x\n", "ax", false, false},
		{"a[\\]]b\n", "a]b", false, true},
		{"x[a\\-z]\n", "x-", false, true},
		{"x[a\\-z]\n", "xb", false, false},
		{"x[a-]\n", "x-", false, true},
		{"d/a[/]b\n", "d/a/b", false, false},
		{"d/[a-c]/x\n", "d/b/x", false, true},
		// escapes
		{"\\*\n", "*", false, true},
		{"\\*\n", "a", false, false},
		{"a\\?b\n", "a?b", false, true},
		{"a\\?b\n", "axb", false, false},
		{"\\[a]\n", "[a]", false, true},
		{"\\[a]\n", "a", false, false},
		{"a\\\\b\n", "a\\b", false, true},
		{"\\foo\n", "foo", false, true},
		{"d/\\*\n", "d/*", false, true},
		{"d/\\*\n", "d/x", false, false},
		// "**"
		{"**/foo\n", "foo", false, true},
		{"**/foo\n", "a/foo", false, true},
		{"**/foo\n", "a/b/foo", false, true},
		{"**/foo\n", "a/foox", false, false},
		{"/**/foo\n", "foo", false, true},
		{"/**/foo\n", "a/b/foo", true, true},
		{"foo/**\n", "foo/a", false, true},
		{"foo/**\n", "foo/a/b", false, true},
		{"foo/**\n", "foo", true, false},
		{"foo/**\n", "x/foo/a", false, false},
		{"a/**/b\n", "a/b", false, true},
		{"a/**/b\n", "a/x/b", false, true},
		{"a/**/b\n", "a/x/y/b", false, true},
		{"a/**/b\n", "a/xb", false, false},
		{"a/**/b\n", "c/a/b", false, false},
		{"**/a/**/b\n", "x/a/y/b", false, true},
		{"**/a/**/b\n", "a/b", false, true},
		{"**\n", "x", false, true},
		{"**\n", "a/b", false, true},
		{"a**b\n", "axxb", false, true},
		{"a**b\n", "axxc", false, false},
		{"a/**b\n", "a/xb", false, true},
		{"a/**b\n", "a/x/b", false, false},
		// Runs of stars next to the class that Git versions read differently
		// (TestIgnoreEvaluatorRefusesStarsThatGitVersionsReadDifferently):
		// these are read alike by every Git and stay evaluated.
		{"**/b\n", "ax/y/b", false, true},
		{"/a/**/b\n", "a/x/y/b", false, true},
		{"/a/**/b\n", "ax/y/b", false, false},
		{"a/**\n", "a/x/y", false, true},
		{"a/***/b\n", "a/x/y/b", false, true},
		{"a/***/b\n", "ax/b", false, false},
		{"a*/b\n", "ax/b", false, true},
		{"a*/b\n", "ax/y/b", false, false},
		{"a**x/b\n", "ayx/b", false, true},
		{"a**x/b\n", "ay/x/b", false, false},
		{"a**x/b\n", "ay/zx/b", false, false},
		{"foo**bar\n", "fooxbar", false, true},
		{"foo**bar\n", "d/fooxbar", false, true},
		{"foo**bar\n", "foo/bar", false, false},
		{"a**/\n", "ax", true, true},
		{"a**/\n", "ax", false, false},
		{"a**/\n", "d/ax", true, true},
		{"a**/\n", "ax/y", false, true}, // below the excluded directory ax
		{"!a**/\n", "ax", true, false},
		{"foo/**/\n", "foo/a", true, true},
		{"foo/**/\n", "foo/a", false, false},
		{"foo/**/\n", "foo/a/b", false, true},
		// a file below an excluded directory cannot be re-included
		{"d/\n!d/keep\n", "d/keep", false, true},
		{"d\n!d/keep\n", "d/keep", false, true},
		{"*\n!keep\n", "keep", false, false},
		{"*\n!keep\n", "d/keep", false, true},
		{"d/*\n!d/keep\n", "d/keep", false, false},
		{"d/*\n!d/keep\n", "d/x", false, true},
		{"d/*\n!d/sub/\n", "d/sub/x", false, false},
		{"/*\n!/steering/\n", "steering", true, false},
		{"/*\n!/steering/\n", "steering/x", false, false},
		{"/*\n!/steering/\n", "other/x", false, true},
		{"logs/\n!steering/**\n", "steering/p/logs/x.md", false, false}, // the later negation wins for the directory
		{"!steering/**\nlogs/\n", "steering/p/logs/x.md", false, true},
		{"!steering/**\nlogs/\n", "steering/p/guide.md", false, false},
		// the generated vault files and the current template
		{fiveLineBody, pkgMember, false, true},
		{fiveLineBody, "steering/pkg/1.0.0/guides/a.md", false, false},
		{fiveLineBody, "steering.toml", false, false},
		{fiveLineBody, ".authoring.lock", false, false},
		{fiveLineBody, "archive/.archive.lock", false, false},
		{fiveLineBody, "fd/FD-001/sdd/SDD-001/run", true, true},
		{fiveLineBody, "steering/pkg/1.0.0/tool.pid", false, true},
		{template, pkgMember, false, false},
		{template, "steering/pkg/1.0.0/tool.pid", false, false},
		{template, ".authoring.lock", false, true},
		{template, "archive/.archive.lock", false, true},
		{template, "steering", true, false},
		{template, "steering.toml", false, false},
		{template, "logs", true, true},
		{template, "logs/exec-1.json", false, true},
		{template, "run", true, true},
		{template, "fd/FD-001/sdd/SDD-001/run", true, false},
		{template, "x.pid", false, true},
		{template, "a/x.pid", false, false},
		{template, ".beads", true, true},
	}
}

// findGit returns the Git executable of PATH. The caller fails without it.
func findGit() (string, error) {
	p, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("git is required to check the ignore evaluator against git check-ignore (case N-08): %w", err)
	}
	return p, nil
}

// gitRunner runs Git with no configuration but its built-in defaults.
type gitRunner struct {
	bin, home string
}

func (g gitRunner) run(dir string, args ...string) (string, int, error) {
	cmd := exec.Command(g.bin, append([]string{"-c", "core.ignorecase=false", "-c", "core.quotepath=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + g.home, "XDG_CONFIG_HOME=" + g.home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "LC_ALL=C"}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.String(), ee.ExitCode(), errors.New(strings.TrimSpace(errOut.String()))
	}
	return out.String(), 0, err
}

// gitAnswer asks `git check-ignore` about base/rel inside repo. It returns
// the verdict (exit status of the quiet form) and the number of the deciding
// line (the verbose form; 0 when no pattern matched).
func (g gitRunner) gitAnswer(t *testing.T, repo, base, rel string) (ignored bool, line int) {
	t.Helper()
	target := rel
	if base != "" {
		target = base + "/" + rel
	}
	_, code, err := g.run(repo, "check-ignore", "-q", "--", target)
	switch code {
	case 0:
		if err != nil {
			t.Fatalf("git check-ignore -q %q: %v", target, err)
		}
		ignored = true
	case 1:
	default:
		t.Fatalf("git check-ignore -q %q: exit %d: %v", target, code, err)
	}
	out, code, err := g.run(repo, "check-ignore", "-v", "-n", "--", target)
	if code > 1 || (code == 0 && err != nil) {
		t.Fatalf("git check-ignore -v %q: exit %d: %v", target, code, err)
	}
	// <source>:<line>:<pattern><TAB><path>; "::" when nothing matched
	fields := strings.SplitN(out, ":", 3)
	if len(fields) != 3 {
		t.Fatalf("git check-ignore -v %q: output %q", target, out)
	}
	if fields[1] != "" {
		n, err := strconv.Atoi(fields[1])
		if err != nil {
			t.Fatalf("git check-ignore -v %q: output %q", target, out)
		}
		line = n
	}
	return ignored, line
}

// place writes the ignore file and the entry of one row below dir.
func (r ignoreRow) place(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(r.content), 0o644); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, filepath.FromSlash(r.path))
	if r.dir {
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIgnoreEvaluatorEqualsGitCheckIgnore(t *testing.T) {
	bin, err := findGit()
	if err != nil {
		t.Fatal(err) // N-08: a run without Git is a failure, never a skip
	}
	g := gitRunner{bin: bin, home: t.TempDir()}
	rows := ignoreRows(t)
	// One repository holds every row as a nested ignore file (the position of
	// .forgia/.gitignore in a project); each row is also checked alone at the
	// root of a repository of its own.
	shared := t.TempDir()
	if _, code, err := g.run(shared, "init", "-q"); code != 0 || err != nil {
		t.Fatalf("git init: exit %d: %v", code, err)
	}
	for i, row := range rows {
		name := fmt.Sprintf("%03d %q %q dir=%v", i, row.content, row.path, row.dir)
		file := ParseIgnoreFile([]byte(row.content))
		if u := file.Unsupported(); len(u) > 0 {
			t.Errorf("%s: unsupported lines %v in a row that Git evaluates", name, u)
			continue
		}
		got, err := file.Ignored(row.path, row.dir)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.Ignored != row.want {
			t.Errorf("%s: evaluator says ignored=%v, the table says %v", name, got.Ignored, row.want)
		}
		if got.Line.Number != 0 {
			lines := strings.Split(row.content, "\n")
			want := strings.TrimSuffix(strings.TrimPrefix(lines[got.Line.Number-1], "\xef\xbb\xbf"), "\r")
			if got.Line.Text != want {
				t.Errorf("%s: deciding line text %q, the file has %q", name, got.Line.Text, want)
			}
		}

		nested := fmt.Sprintf("r%03d/vault", i)
		row.place(t, filepath.Join(shared, filepath.FromSlash(nested)))
		alone := t.TempDir()
		if _, code, err := g.run(alone, "init", "-q"); code != 0 || err != nil {
			t.Fatalf("git init: exit %d: %v", code, err)
		}
		row.place(t, alone)
		for _, where := range []struct{ repo, base string }{{shared, nested}, {alone, ""}} {
			ignored, line := g.gitAnswer(t, where.repo, where.base, row.path)
			if ignored != got.Ignored || line != got.Line.Number {
				t.Errorf("%s (base %q): git check-ignore says ignored=%v by line %d, the evaluator says ignored=%v by line %d",
					name, where.base, ignored, line, got.Ignored, got.Line.Number)
			}
		}
	}
	if len(rows) < 150 {
		t.Fatalf("the table has %d rows", len(rows))
	}
}

// N-08: the Git lookup reports a missing Git as an error, which the table
// test turns into a failure.
func TestIgnoreEvaluatorNeedsGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := findGit(); err == nil || !strings.Contains(err.Error(), "git is required") {
		t.Fatalf("a PATH without git: %v", err)
	}
}

// N-08 / N-09: a line that cannot be evaluated is reported and no path is
// answered; nothing is guessed.
func TestIgnoreEvaluatorReportsUnsupportedLines(t *testing.T) {
	for _, tc := range []struct {
		content string
		line    IgnoreLine
	}{
		{"ok\nfoo\\\n", IgnoreLine{2, "foo\\"}},
		{"[abc\n", IgnoreLine{1, "[abc"}},
		{"# c\n\n[[:alpha:]]x\n", IgnoreLine{3, "[[:alpha:]]x"}},
		{"a\x00b\n", IgnoreLine{1, "a\x00b"}},
		{"!x[a-\n", IgnoreLine{1, "!x[a-"}},
		{"foo\\/\n", IgnoreLine{1, "foo\\/"}}, // the slash is taken as the directory mark
	} {
		file := ParseIgnoreFile([]byte(tc.content))
		got := file.Unsupported()
		if len(got) != 1 || got[0] != tc.line {
			t.Errorf("%q: unsupported %v, want %v", tc.content, got, tc.line)
			continue
		}
		for _, p := range []string{"ok", "foo", "anything/else"} {
			v, err := file.Ignored(p, false)
			if vault.CodeOf(err) != vault.CodeUnsupportedFormat || v != (IgnoreVerdict{}) {
				t.Errorf("%q: Ignored(%q) = %+v, %v; want a refusal", tc.content, p, v, err)
			}
		}
	}
	// supported files report nothing
	if u := ParseIgnoreFile(vaultIgnoreTemplate()).Unsupported(); len(u) != 0 {
		t.Fatalf("the template has unsupported lines: %v", u)
	}
}

// A pattern of the class that Git versions read differently is never
// evaluated: the line is reported as unsupported, with and without "!", and
// no path gets an answer. The class: a pattern with a slash whose literal
// head (after one leading "/") is not empty, does not end in "/", and is
// directly followed by two or more stars and then the end of the pattern, a
// "/" or an escaped "/". With Git up to 2.50 "a**/b" excludes "ax/y/b"; with
// Git 2.56.1 it does not. The rows of the table test above hold the
// neighbouring patterns that every Git reads alike.
func TestIgnoreEvaluatorRefusesStarsThatGitVersionsReadDifferently(t *testing.T) {
	for _, pattern := range []string{
		"a**/b", "/a**/b", "dir/a**/b", "a***\\/b", "a**\\/b", "a***/b", "/dir/sub/a**/b/c",
		"a/x**", "/a/x**", "dir/a**/", "a/x***", "a.b**/c",
	} {
		for _, text := range []string{pattern, "!" + pattern} {
			content := "ok\n" + text + "\nlater\n"
			file := ParseIgnoreFile([]byte(content))
			got := file.Unsupported()
			if len(got) != 1 || got[0] != (IgnoreLine{2, text}) {
				t.Errorf("%q: unsupported %v, want line 2 %q", text, got, text)
				continue
			}
			for _, p := range []string{"ok", "later", "ax/b", "ax/y/b", "a/xy/z"} {
				v, err := file.Ignored(p, false)
				if vault.CodeOf(err) != vault.CodeUnsupportedFormat || v != (IgnoreVerdict{}) {
					t.Errorf("%q: Ignored(%q) = %+v, %v; want a refusal", text, p, v, err)
				}
			}
		}
	}
	// The neighbours stay evaluated, with and without "!".
	for _, pattern := range []string{
		"**/b", "/**/b", "/a/**/b", "a/**", "a/**/b", "a/***/b", "a*/b", "/a*/b", "a**x/b", "a**x", "foo**bar", "a**", "a**/",
		"a?**/b", "a[x]**/b", "**", "/**", "a/x*", "dir/a*",
	} {
		for _, text := range []string{pattern, "!" + pattern} {
			file := ParseIgnoreFile([]byte(text + "\n"))
			if u := file.Unsupported(); len(u) != 0 {
				t.Errorf("%q is reported as unsupported: %v", text, u)
			}
			if _, err := file.Ignored("ax/y/b", false); err != nil {
				t.Errorf("%q: %v", text, err)
			}
		}
	}
	// The vault report names the line, and nothing is judged against the file.
	report := ClassifyVaultIgnore([]byte("/.authoring.lock\n/archive/.archive.lock\nnotes/a**/b\n"), true)
	if len(report.Unsupported) != 1 || report.Unsupported[0] != (IgnoreLine{3, "notes/a**/b"}) || len(report.Blocking) != 0 {
		t.Fatalf("vault report: %+v", report)
	}
}

func TestIgnoreEvaluatorRefusesOtherPathForms(t *testing.T) {
	file := ParseIgnoreFile([]byte("foo\n"))
	for _, p := range []string{"", "/foo", "foo/", "a//b", "./foo", "a/../foo", "a\x00b"} {
		if _, err := file.Ignored(p, false); vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("Ignored(%q): %v", p, err)
		}
	}
}
