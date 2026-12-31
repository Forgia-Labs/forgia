//go:build unix

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/steering/steeringtest"
	"github.com/forgia-labs/forgia/internal/vault"
)

// FD-017 SDD-001 at the command level: `forgia skill --guide` (K-02 to K-04,
// K-06), the warning of `forgia steering init` (I-04, I-05) and the template
// copy of `forgia init` (I-01, I-03).

// runSkillRoot is runRoot for commands that use --guide. runRoot resets a flag
// by setting its default text, which appends "[]" to a list flag; here list
// flags are emptied instead.
func runSkillRoot(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	skillCmd.Flags().VisitAll(func(f *pflag.Flag) {
		if list, ok := f.Value.(pflag.SliceValue); ok {
			_ = list.Replace([]string{})
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	})
	var out, errOut bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(args)
	err := rootCmd.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

func fd017Packages(t *testing.T) (alpha, beta steeringtest.Package) {
	t.Helper()
	return steeringtest.Build(t, steeringtest.MarkedSpec("alpha-guides", "1.0.0", "one", "two")),
		steeringtest.Build(t, steeringtest.MarkedSpec("beta-guides", "2.1.0", "one", "two"))
}

func fd017Markers(text string, pkgs ...steeringtest.Package) []string {
	out := []string{}
	for _, p := range pkgs {
		for _, g := range p.Spec.Guides {
			if m := steeringtest.Marker(p.Spec.ID, g.ID); strings.Contains(text, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// K-02 and K-03 through the command: without --guide the harness receives
// the index and no guide text; with --guide twice it receives those two
// guides, in the order given, and nothing of the others.
func TestFD017SkillGuideFlag(t *testing.T) {
	e := newSkillEnv(t, "true")
	e.commandProfile()
	alpha, beta := fd017Packages(t)
	steeringtest.ManagedVault(t, e.root, alpha, beta)
	writeProjectFile(t, e.root, ".forgia/dev-guide/lang/go.md", "DEV-GUIDE-MARKER")

	out, errOut, err := runSkillRoot(t, "skill", "fd-new", "topic")
	if err != nil {
		t.Fatalf("skill: %v\n%s%s", err, out, errOut)
	}
	prompt, rerr := os.ReadFile(e.stdin)
	if rerr != nil {
		t.Fatal(rerr)
	}
	context, _, _ := strings.Cut(string(prompt), "\n\n---\n\n")
	if !strings.Contains(context, "## Steering guides (index)\n") || !strings.Contains(context, `"ref":"`+alpha.Ref("one")+`"`) ||
		!strings.Contains(context, `"path":"`+beta.Path("two")+`"`) {
		t.Fatalf("the composed context lacks the index:\n%s", context)
	}
	if got := fd017Markers(string(prompt), alpha, beta); len(got) != 0 || strings.Contains(string(prompt), "DEV-GUIDE-MARKER") {
		t.Fatalf("guide text reached the harness without --guide: %v", got)
	}
	if !strings.Contains(out, "warning: the managed vault still holds .forgia/dev-guide/") || !strings.Contains(out, "forgia migration plan") {
		t.Errorf("the report lacks the Dev Guide warning:\n%s", out)
	}

	if out, errOut, err = runSkillRoot(t, "skill", "fd-new", "--guide", beta.Ref("two"), "--guide", alpha.Ref("one"), "topic"); err != nil {
		t.Fatalf("skill --guide: %v\n%s%s", err, out, errOut)
	}
	prompt, _ = os.ReadFile(e.stdin)
	context, method, _ := strings.Cut(string(prompt), "\n\n---\n\n")
	first := strings.Index(context, "## "+beta.Path("two")+"\n# two\n\n"+steeringtest.Marker("beta-guides", "two"))
	second := strings.Index(context, "## "+alpha.Path("one")+"\n# one\n\n"+steeringtest.Marker("alpha-guides", "one"))
	if first < 0 || second < first {
		t.Fatalf("the named guides are not in the composed context in order (%d, %d):\n%s", first, second, context)
	}
	if got := fd017Markers(string(prompt), alpha, beta); len(got) != 2 || len(fd017Markers(method, alpha, beta)) != 0 {
		t.Fatalf("markers in the prompt: %v", got)
	}
}

// K-04: --guide in an unmanaged vault, an unknown ref and a ref given twice
// are usage errors (exit 2); the harness is not started. With --json stdout
// still carries exactly one report object.
func TestFD017SkillGuideUsageErrors(t *testing.T) {
	alpha, beta := fd017Packages(t)
	t.Run("unmanaged vault", func(t *testing.T) {
		e := newSkillEnv(t, "true")
		// no profile is configured: the flag is refused before one is needed
		_, _, err := runSkillRoot(t, "skill", "fd-new", "--guide", alpha.Ref("one"))
		if exitCode(err) != 2 || !strings.Contains(err.Error(), "managed vault") || e.ran() {
			t.Fatalf("code=%d ran=%v err=%v", exitCode(err), e.ran(), err)
		}
		e.commandProfile()
		out, _, err := runSkillRoot(t, "skill", "fd-new", "--json", "--guide", alpha.Ref("one"))
		var report map[string]any
		if jerr := json.Unmarshal([]byte(out), &report); jerr != nil || strings.Count(strings.TrimSpace(out), "\n") != 0 {
			t.Fatalf("stdout is not one JSON object: %q", out)
		}
		if exitCode(err) != 2 || report["outcome"] != "failed" || e.ran() {
			t.Fatalf("code=%d report=%v ran=%v", exitCode(err), report, e.ran())
		}
		// without the flag the same vault still runs
		if _, _, err := runSkillRoot(t, "skill", "fd-new"); err != nil || !e.ran() {
			t.Fatalf("the unmanaged vault no longer runs: %v", err)
		}
	})
	t.Run("managed vault", func(t *testing.T) {
		e := newSkillEnv(t, "true")
		e.commandProfile()
		steeringtest.ManagedVault(t, e.root, alpha, beta)
		for name, args := range map[string][]string{
			"unknown ref": {"--guide", "steering:alpha-guides@1.0.0#three"},
			"twice":       {"--guide", alpha.Ref("one"), "--guide", alpha.Ref("one")},
			"empty":       {"--guide", ""},
			"a path":      {"--guide", alpha.Path("one")},
		} {
			_ = os.Remove(e.marker)
			_, _, err := runSkillRoot(t, append([]string{"skill", "fd-new"}, args...)...)
			if exitCode(err) != 2 || e.ran() {
				t.Errorf("%s: code=%d ran=%v err=%v", name, exitCode(err), e.ran(), err)
			}
			if err != nil && len(fd017Markers(err.Error(), alpha, beta)) != 0 {
				t.Errorf("%s: the error holds guide text", name)
			}
		}
	})
}

// K-06 through the command: a guide that was not named is modified on disk
// while --guide names another: the command fails with the rule of the
// resolver (exit 1, not a usage error) and the harness is not started.
func TestFD017SkillFailsWhenAnUnnamedGuideChanged(t *testing.T) {
	e := newSkillEnv(t, "true")
	e.commandProfile()
	alpha, beta := fd017Packages(t)
	steeringtest.ManagedVault(t, e.root, alpha, beta)
	writeProjectFile(t, e.root, beta.Path("two"), "# two\n\nchanged\n")
	out, _, err := runSkillRoot(t, "skill", "fd-new", "--json", "--guide", alpha.Ref("one"))
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "steering_modified") || e.ran() {
		t.Fatalf("code=%d ran=%v err=%v", exitCode(err), e.ran(), err)
	}
	if got := fd017Markers(out+err.Error(), alpha, beta); len(got) != 0 {
		t.Fatalf("the failure holds guide text: %v", got)
	}
	// the same without --guide: the integrity read covers every indexed guide
	if _, _, err := runSkillRoot(t, "skill", "fd-new"); exitCode(err) != 1 || !strings.Contains(err.Error(), "steering_modified") || e.ran() {
		t.Fatalf("without --guide: code=%d err=%v", exitCode(err), err)
	}
}

const fd017FiveLineIgnore = "# Local-only files\nlogs/\nrun/\n*.pid\n.beads/\n"

// I-04 and I-05: `forgia steering init` writes the same selection whatever
// the ignore file is and never edits it. With the template there is no
// warning; with the generated five-line file of 0.9.1 there is exactly one,
// which lists the lines that block a clone resume and the repair.
func TestFD017SteeringInitIgnoreWarning(t *testing.T) {
	initArgs := []string{"steering", "init", "--release", "0.9.2", "--local-directory", "vendor/steering"}
	type outcome struct {
		res      cliResult
		result   map[string]any
		manifest string
		ignore   string
	}
	run := func(t *testing.T, ignore *string, extra ...string) outcome {
		t.Helper()
		p := newCLIProject(t) // scaffolded from the embedded template: the ignore file is the template
		path := filepath.Join(p.dir, ".forgia", ".gitignore")
		switch {
		case ignore == nil:
		case *ignore == "(absent)":
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		default:
			p.write(".forgia/.gitignore", *ignore)
		}
		res := runWith(steeringRoot(), "", append(append([]string{}, initArgs...), extra...)...)
		if res.exit != 0 {
			t.Fatalf("steering init: exit %d: %s%s", res.exit, res.stdout, res.stderr)
		}
		o := outcome{res: res}
		if len(extra) > 0 {
			o.result = p.result(res)
		}
		b, err := os.ReadFile(filepath.Join(p.dir, steering.ProjectManifestPath))
		if err != nil {
			t.Fatal(err)
		}
		o.manifest = string(b)
		if b, err := os.ReadFile(path); err == nil {
			o.ignore = string(b)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		} else {
			o.ignore = "(absent)"
		}
		return o
	}
	template, err := os.ReadFile(filepath.Join("..", "..", "..", "modules", "vault-template", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}

	// I-05: the template gives no warning, with --json and as text
	clean := run(t, nil, "--json")
	if _, has := clean.result["warnings"]; has || clean.result["written"] != true || clean.ignore != string(template) {
		t.Fatalf("template ignore file: %v", clean.result)
	}
	cleanText := run(t, nil)
	if cleanText.res.stderr != "" || !strings.Contains(cleanText.res.stdout, steering.ProjectManifestPath) {
		t.Fatalf("template ignore file, text mode: stdout %q stderr %q", cleanText.res.stdout, cleanText.res.stderr)
	}

	// I-04: the generated five-line file
	five := fd017FiveLineIgnore
	warned := run(t, &five, "--json")
	warnings, _ := warned.result["warnings"].([]any)
	if len(warnings) != 1 {
		t.Fatalf("want exactly one warning, got %v", warned.result["warnings"])
	}
	text := warnings[0].(string)
	for _, want := range []string{
		".forgia/.gitignore blocks resuming this vault from a Git clone",
		".authoring.lock is not excluded", "archive/.archive.lock is not excluded",
		`line 2 "logs/"`, `line 3 "run/"`, `line 4 "*.pid"`, `line 5 ".beads/"`, "below steering/",
		"Forgia did not edit the file",
		"/logs/, /run/, /*.pid, /.authoring.lock, /archive/.archive.lock, /.beads/", "`forgia migration plan`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the warning lacks %q:\n%s", want, text)
		}
	}
	if warned.ignore != five {
		t.Fatalf("the ignore file was edited:\n%s", warned.ignore)
	}
	if warned.manifest != clean.manifest || warned.result["written"] != true {
		t.Fatalf("the selection differs from the one written without a warning:\n%s\n%s", warned.manifest, clean.manifest)
	}
	// every member but warnings is what a run without a warning returns
	delete(warned.result, "warnings")
	if a, b := toJSONText(t, warned.result), toJSONText(t, clean.result); a != b {
		t.Fatalf("result besides warnings:\n%s\n%s", a, b)
	}
	// text mode: the result on stdout as before, the warning on stderr
	warnedText := run(t, &five)
	if warnedText.res.stdout != cleanText.res.stdout || warnedText.res.stderr != "warning: "+text+"\n" {
		t.Fatalf("text mode: stdout %q stderr %q", warnedText.res.stdout, warnedText.res.stderr)
	}

	// other files: a missing file, a custom file that excludes the manifest,
	// one that cannot be evaluated, and a custom file that meets both conditions
	absent := "(absent)"
	if w, _ := run(t, &absent, "--json").result["warnings"].([]any); len(w) != 1 || !strings.Contains(w[0].(string), "is missing") ||
		!strings.Contains(w[0].(string), ".authoring.lock is not excluded") {
		t.Fatalf("no ignore file: %v", w)
	}
	custom := "/.authoring.lock\n/archive/.archive.lock\n/steering.toml\n"
	o := run(t, &custom, "--json")
	if w, _ := o.result["warnings"].([]any); len(w) != 1 || !strings.Contains(w[0].(string), `line 3 "/steering.toml" excludes steering.toml`) || o.ignore != custom {
		t.Fatalf("custom file that excludes the manifest: %v", w)
	}
	odd := "/.authoring.lock\n/archive/.archive.lock\n[[:alpha:]]x\n"
	if w, _ := run(t, &odd, "--json").result["warnings"].([]any); len(w) != 1 || !strings.Contains(w[0].(string), `line 3 "[[:alpha:]]x" cannot be evaluated`) {
		t.Fatalf("a line that cannot be evaluated: %v", w)
	}
	fine := "# mine\n/.authoring.lock\n/archive/.archive.lock\n/private/\n"
	if _, has := run(t, &fine, "--json").result["warnings"]; has {
		t.Fatal("a custom file that meets both conditions got a warning")
	}
}

func toJSONText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// I-01 and I-03 at the copy step: the template copy of a managed vault leaves
// out every dev-guide entry and nothing else, and a vault with a steering
// manifest is recognised as managed.
func TestFD017TemplateCopyWithoutDevGuide(t *testing.T) {
	ctx := t.Context()
	full, bare := t.TempDir(), t.TempDir()
	if _, _, err := copyEmbeddedFS(ctx, forgia.VaultTemplateFS(), full); err != nil {
		t.Fatal(err)
	}
	created, skipped, err := copyTemplateFS(ctx, forgia.VaultTemplateFS(), bare, true)
	if err != nil || created == 0 || skipped != 0 {
		t.Fatalf("copy without the Dev Guide: %d created, %d skipped, %v", created, skipped, err)
	}
	list := func(root string) map[string]string {
		out := map[string]string{}
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || p == root {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			if d.IsDir() {
				out[filepath.ToSlash(rel)+"/"] = ""
				return nil
			}
			b, _ := os.ReadFile(p)
			out[filepath.ToSlash(rel)] = vault.Revision(b)
			return nil
		})
		return out
	}
	want, got := list(full), list(bare)
	devGuide := 0
	for rel := range want {
		if rel == "dev-guide/" || strings.HasPrefix(rel, "dev-guide/") {
			delete(want, rel)
			devGuide++
		}
	}
	if devGuide < 10 {
		t.Fatalf("the template holds %d Dev Guide entries", devGuide)
	}
	if len(got) != len(want) {
		t.Fatalf("%d entries without the Dev Guide, want %d", len(got), len(want))
	}
	for rel, sum := range want {
		if g, ok := got[rel]; !ok || g != sum {
			t.Errorf("%s: %q, want %q", rel, g, sum)
		}
	}
	// a second copy creates nothing, with or without the Dev Guide skipped
	if created, _, err := copyTemplateFS(ctx, forgia.VaultTemplateFS(), bare, true); err != nil || created != 0 {
		t.Fatalf("second copy: %d created, %v", created, err)
	}
	if managedVault(bare) {
		t.Fatal("a vault without steering.toml is reported as managed")
	}
	if err := os.WriteFile(filepath.Join(bare, "steering.toml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !managedVault(bare) {
		t.Fatal("a vault with steering.toml is not reported as managed")
	}
}
