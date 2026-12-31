package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// FD-017 SDD-001: what an unmanaged vault gets is a compatibility surface.
// The goldens under testdata/fd017-base were written by the tests of this
// file, run with FORGIA_FD017_CAPTURE set on an export of the base commit
// 00653d2 (the code before FD-017); testdata/fd017-base/capture.sh does that.
// This file therefore uses only what the base has.

const fd017BaseDir = "testdata/fd017-base"

func fd017Golden(t *testing.T, name, got string) {
	t.Helper()
	if dir := os.Getenv("FORGIA_FD017_CAPTURE"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(filepath.Join(fd017BaseDir, name))
	if err != nil {
		t.Fatalf("golden of the base: %v", err)
	}
	if want := string(b); got != want {
		t.Errorf("%s differs from the base\n--- got\n%s\n--- base\n%s", name, got, want)
	}
}

// fd017Tree lists every entry below root as "d <path>" or "f <path> <sha256>",
// sorted, without the lock file of the store. Modes are left out: they follow
// the umask of the run.
func fd017Tree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel == "." || rel == ".forgia/.authoring.lock" {
			return nil
		}
		if d.IsDir() {
			lines = append(lines, "d "+rel)
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		lines = append(lines, "f "+rel+" "+hex.EncodeToString(sum[:]))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

// fd017Env is an isolated environment whose PATH holds no tool at all, so that
// the optional integrations of init (Beads, the knowledge provider) are absent.
func fd017Env(t *testing.T) []string {
	t.Helper()
	env, _ := fd017EnvHome(t)
	return env
}

func fd017EnvHome(t *testing.T) (env []string, home string) {
	t.Helper()
	home = t.TempDir()
	return []string{"PATH=" + t.TempDir(), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "TMPDIR=" + t.TempDir()}, home
}

// fd017Harness is a planning harness that does nothing: it lets `forgia
// skill` run to its end without any tool of the machine. With record set it
// copies the composed prompt (its standard input) to that file first.
func fd017Harness(t *testing.T, home, record string) {
	t.Helper()
	script := "#!/bin/sh\nexit 0\n"
	if record != "" {
		script = "#!/bin/sh\nwhile IFS= read -r line || [ -n \"$line\" ]; do printf '%s\\n' \"$line\"; done > '" + record + "'\nexit 0\n"
	}
	harness := filepath.Join(t.TempDir(), "harness")
	if err := os.WriteFile(harness, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fd010CommandProfile(t, home, harness)
}

// fd017ScriptHarness is a planning harness that runs the given shell lines in
// the project root (the working directory of a harness) and fails with the
// first line that fails.
func fd017ScriptHarness(t *testing.T, home, body string) {
	t.Helper()
	harness := filepath.Join(t.TempDir(), "harness")
	if err := os.WriteFile(harness, []byte("#!/bin/sh\nset -e\nPATH=/usr/bin:/bin\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fd010CommandProfile(t, home, harness)
}

// fd017At is the modification time that the tests give a file whose later
// rewrite keeps size and time (fd017KeepTime in a harness).
var fd017At = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

const fd017KeepTime = "TZ=UTC touch -t 202612051000.00 "

func fd017WriteAt(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(full, fd017At, fd017At); err != nil {
		t.Fatal(err)
	}
}

func fd017IgnoreIsTemplate(t *testing.T, project string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(project, ".forgia", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(findProjectRoot(), "modules", "vault-template", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf(".forgia/.gitignore is not the template:\n%s", got)
	}
}

// I-02: `forgia init` without a flag in an empty project writes the file list
// and the bytes of the base, the ignore file is the template, and the closing
// text is the one of the base. A second run changes nothing.
func TestFD017BaseUnmanagedInit(t *testing.T) {
	env := fd017Env(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := fd010Run(t, env, dir, time.Minute, "init")
	if r.code != 0 {
		t.Fatalf("init: exit %d: %s", r.code, r.stderr)
	}
	fd017Golden(t, "init-unmanaged.stdout", strings.ReplaceAll(r.stdout, dir, "{{DIR}}"))
	tree := fd017Tree(t, dir)
	fd017Golden(t, "init-unmanaged.tree", tree)
	fd017IgnoreIsTemplate(t, dir)
	if r := fd010Run(t, env, dir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("second init: exit %d: %s", r.code, r.stderr)
	}
	if again := fd017Tree(t, dir); again != tree {
		t.Fatalf("a second init changed the vault:\n%s", again)
	}
}

// I-06: forgia_vault_init of the authoring server writes the documents of the
// base, and the ignore file is the template.
func TestFD017BaseMCPInit(t *testing.T) {
	env, marker := sentinelEnv(t)
	dir := t.TempDir()
	c := startAuthoring(t, env, t.TempDir(), "--project-root", dir, "--authoring")
	c.rpc("initialize", nil)
	c.mustTool("forgia_vault_init", map[string]any{"project_name": "Base", "document_language": "en"})
	c.close()
	assertNoSentinelCalls(t, marker)
	fd017Golden(t, "mcp-init.tree", fd017Tree(t, dir))
	fd017IgnoreIsTemplate(t, dir)
}

// I-07, unmanaged half: opening an unmanaged vault creates what the base
// creates. The vault loses its Dev Guide and its logs directory first, so that
// a command that re-creates a directory on open shows in the tree.
func TestFD017BaseUnmanagedOpen(t *testing.T) {
	env, home := fd017EnvHome(t)
	fd017Harness(t, home, "")
	dir := t.TempDir()
	if r := fd010Run(t, env, dir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("init: exit %d: %s", r.code, r.stderr)
	}
	for _, rel := range []string{".forgia/dev-guide", ".forgia/logs"} {
		if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"status"}, {"validate", "FD-001"}, {"doctor"}, {"skill", "fd-new", "x"}, {"mcp", "serve"},
		{"mcp", "serve", "--authoring", "--project-root", dir},
	} {
		r := fd010Run(t, env, dir, time.Minute, args...) // stdin is empty: a server stops at once
		if args[0] == "skill" && r.code != 0 {
			t.Fatalf("skill did not run to its end: exit %d: %s", r.code, r.stderr)
		}
	}
	fd017Golden(t, "open-unmanaged.tree", fd017Tree(t, dir))
}

// K-01 for the whole command: in an unmanaged vault `forgia skill` reports
// the changes a harness makes under .forgia/dev-guide/ and under a
// .forgia/steering/ directory exactly as the base does. Every file is hashed:
// an added or modified file carries its SHA-256, a file rewritten with the
// same size and modification time is reported, and a file whose time alone
// changed is not.
func TestFD017BaseUnmanagedSkillReport(t *testing.T) {
	env, home := fd017EnvHome(t)
	fd017ScriptHarness(t, home, strings.Join([]string{
		"printf 'appended by the harness\\n' >> .forgia/dev-guide/lang/go.md",
		"printf 'added by the harness\\n' > .forgia/dev-guide/lang/added.md",
		"rm .forgia/dev-guide/principles/solid.md",
		"TZ=UTC touch -t 200102030405.06 .forgia/dev-guide/coding-conventions.md",
		"printf 'same-B\\n' > .forgia/dev-guide/same.md",
		fd017KeepTime + ".forgia/dev-guide/same.md",
		"printf 'appended by the harness\\n' >> .forgia/steering/notes/guide.md",
		"printf 'added by the harness\\n' > .forgia/steering/notes/added.md",
		"rm .forgia/steering/notes/old.md",
		"TZ=UTC touch -t 200102030405.06 .forgia/steering/notes/kept.md",
		"printf 'same-B\\n' > .forgia/steering/notes/same.md",
		fd017KeepTime + ".forgia/steering/notes/same.md",
	}, "\n"))
	dir := t.TempDir()
	if r := fd010Run(t, env, dir, time.Minute, "init"); r.code != 0 {
		t.Fatalf("init: exit %d: %s", r.code, r.stderr)
	}
	for _, name := range []string{"guide.md", "old.md", "kept.md"} {
		fd017WriteAt(t, dir, ".forgia/steering/notes/"+name, "# "+name+"\n")
	}
	fd017WriteAt(t, dir, ".forgia/steering/notes/same.md", "same-A\n")
	fd017WriteAt(t, dir, ".forgia/dev-guide/same.md", "same-A\n")
	r := fd010Run(t, env, dir, time.Minute, "skill", "fd-review", "--json", "FD-001")
	if r.code != 0 {
		t.Fatalf("skill: exit %d: %s%s", r.code, r.stdout, r.stderr)
	}
	for _, rel := range []string{".forgia/dev-guide/same.md", ".forgia/steering/notes/same.md"} {
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil || !info.ModTime().Equal(fd017At) || info.Size() != int64(len("same-A\n")) {
			t.Fatalf("%s: the harness did not keep size and time: %v %v", rel, info, err)
		}
	}
	fd017Golden(t, "skill-unmanaged.report", r.stdout)
}
