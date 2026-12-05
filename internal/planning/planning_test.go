package planning

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

const testDeny = `[read]
patterns = ["**/denied-*.md", "**/secret.yaml", "docs/**"]
`

type project struct {
	t    *testing.T
	root string
}

func newProject(t *testing.T) *project {
	t.Helper()
	p := &project{t: t, root: t.TempDir()}
	p.write(".forgia/constitution.md", "CONSTITUTION-BODY")
	p.write(".forgia/guardrails/deny.toml", testDeny)
	return p
}

func (p *project) write(rel, content string) {
	p.t.Helper()
	full := filepath.Join(p.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) compose(m MethodContext) (Composed, error) {
	p.t.Helper()
	s, err := vault.OpenStore(p.root)
	if err != nil {
		p.t.Fatal(err)
	}
	defer s.Close()
	return ComposeContext(context.Background(), s, m)
}

func TestBaseSetOrderAndContent(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/dev-guide/principles/b.md", "PRINCIPLE-B")
	p.write(".forgia/dev-guide/principles/a.md", "PRINCIPLE-A")
	p.write(".forgia/dev-guide/lang/go.md", "LANG-GO")
	p.write(".forgia/architecture/x.yaml", "ARCH-X") // not requested

	got, err := p.compose(MethodContext{Name: "fd-new"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		".forgia/constitution.md", ".forgia/guardrails/deny.toml",
		".forgia/dev-guide/principles/a.md", ".forgia/dev-guide/principles/b.md",
		".forgia/dev-guide/lang/go.md",
	}
	if !reflect.DeepEqual(got.Inputs, want) {
		t.Errorf("Inputs = %v, want %v", got.Inputs, want)
	}
	if strings.Contains(got.Text, "ARCH-X") {
		t.Error("architecture must not be included without Architecture")
	}
	if !strings.Contains(got.Text, "CONSTITUTION-BODY") || !strings.Contains(got.Text, "LANG-GO") {
		t.Errorf("text missing content: %q", got.Text)
	}
	again, _ := p.compose(MethodContext{Name: "fd-new"})
	if again.Text != got.Text {
		t.Error("composition is not deterministic")
	}
}

func TestArchitectureAndOverview(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/architecture/z.yaml", "ARCH-Z")
	p.write(".forgia/architecture/a.yaml", "ARCH-A")
	p.write(".forgia/architecture/notes.txt", "IGNORED")
	p.write(".forgia/contexts/c.yaml", "CTX-C")
	p.write("README.md", "README-BODY")
	p.write("go.mod", "module x")
	p.write("docs/ARCHITECTURE.md", "DOCS-ARCH-DENIED")

	arch, err := p.compose(MethodContext{Name: "fd-new", Architecture: true})
	if err != nil {
		t.Fatal(err)
	}
	wantTail := []string{".forgia/architecture/a.yaml", ".forgia/architecture/z.yaml", ".forgia/contexts/c.yaml"}
	if !reflect.DeepEqual(arch.Inputs[2:], wantTail) {
		t.Errorf("architecture inputs = %v", arch.Inputs)
	}
	if strings.Contains(arch.Text, "README-BODY") || strings.Contains(arch.Text, "IGNORED") {
		t.Error("unexpected inputs in architecture-only context")
	}

	ov, err := p.compose(MethodContext{Name: "arch-init", Overview: true})
	if err != nil {
		t.Fatal(err)
	}
	wantOv := []string{".forgia/constitution.md", ".forgia/guardrails/deny.toml", "README.md", "go.mod"}
	if !reflect.DeepEqual(ov.Inputs, wantOv) {
		t.Errorf("overview inputs = %v, want %v", ov.Inputs, wantOv)
	}
	if strings.Contains(ov.Text, "DOCS-ARCH-DENIED") {
		t.Error("denied overview file leaked")
	}
}

func TestRequiredMissing(t *testing.T) {
	p := newProject(t)
	if err := os.Remove(filepath.Join(p.root, ".forgia/constitution.md")); err != nil {
		t.Fatal(err)
	}
	_, err := p.compose(MethodContext{})
	if err == nil || !strings.Contains(err.Error(), "constitution") {
		t.Errorf("err = %v, want constitution error", err)
	}
}

func TestRequiredDenied(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/guardrails/deny.toml", "[read]\npatterns = [\"**/constitution.md\"]\n")
	_, err := p.compose(MethodContext{})
	if err == nil || !strings.Contains(err.Error(), "constitution") || !strings.Contains(err.Error(), "denied") {
		t.Errorf("err = %v, want denied constitution error", err)
	}
	if err != nil && strings.Contains(err.Error(), "CONSTITUTION-BODY") {
		t.Error("error leaks content")
	}
}

func TestRequiredSymlink(t *testing.T) {
	p := newProject(t)
	target := filepath.Join(p.root, "real.md")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := filepath.Join(p.root, ".forgia/constitution.md")
	if err := os.Remove(c); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, c); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if _, err := p.compose(MethodContext{}); err == nil {
		t.Error("symlinked required input must be an error")
	}
}

func TestOptionalDeniedIsSilent(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/dev-guide/principles/ok.md", "OK-PRINCIPLE")
	p.write(".forgia/dev-guide/principles/denied-x.md", "CANARY-DENIED")
	p.write(".forgia/architecture/secret.yaml", "CANARY-SECRET")
	got, err := p.compose(MethodContext{Architecture: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Text, "CANARY") {
		t.Error("denied canary content in Text")
	}
	for _, in := range append(got.Inputs, got.Warnings...) {
		if strings.Contains(in, "denied-x") || strings.Contains(in, "secret.yaml") {
			t.Errorf("denied path %q listed", in)
		}
	}
	if len(got.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", got.Warnings)
	}
}

func TestOptionalSymlinkAndNonRegularSkipped(t *testing.T) {
	p := newProject(t)
	p.write("real.txt", "SYMLINK-TARGET")
	if err := os.Symlink(filepath.Join(p.root, "real.txt"), filepath.Join(p.root, "README.md")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := os.Mkdir(filepath.Join(p.root, "go.mod"), 0o755); err != nil { // non-regular
		t.Fatal(err)
	}
	p.write(".forgia/dev-guide/lang/linked.md", "x")
	l := filepath.Join(p.root, ".forgia/dev-guide/lang/link.md")
	if err := os.Symlink(filepath.Join(p.root, "real.txt"), l); err != nil {
		t.Fatal(err)
	}
	got, err := p.compose(MethodContext{Overview: true})
	if err != nil {
		t.Fatalf("optional symlink/non-regular must not abort: %v", err)
	}
	if strings.Contains(got.Text, "SYMLINK-TARGET") {
		t.Error("symlink was followed")
	}
	for _, in := range got.Inputs {
		if in == "README.md" || in == "go.mod" || strings.HasSuffix(in, "link.md") {
			t.Errorf("skipped input %q included", in)
		}
	}
}

func TestPolicyMissingOrMalformed(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/guardrails/deny.toml", "[[[ not toml")
	if _, err := p.compose(MethodContext{}); err == nil {
		t.Error("malformed policy must fail")
	}
	if err := os.Remove(filepath.Join(p.root, ".forgia/guardrails/deny.toml")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.compose(MethodContext{}); err == nil {
		t.Error("missing policy must fail")
	}
}

func TestPerFileLimit(t *testing.T) {
	big := strings.Repeat("a", MaxFileBytes+1)
	exact := strings.Repeat("b", MaxFileBytes)

	t.Run("required over limit errors", func(t *testing.T) {
		p := newProject(t)
		p.write(".forgia/constitution.md", big)
		if _, err := p.compose(MethodContext{}); err == nil || !strings.Contains(err.Error(), "constitution") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("optional over limit omitted with warning", func(t *testing.T) {
		p := newProject(t)
		p.write(".forgia/dev-guide/lang/big.md", big)
		p.write(".forgia/dev-guide/lang/ok.md", "SMALL")
		p.write("go.mod", big)
		got, err := p.compose(MethodContext{Overview: true})
		if err != nil {
			t.Fatal(err)
		}
		wantW := []string{".forgia/dev-guide/lang/big.md", "go.mod"}
		if !reflect.DeepEqual(got.Warnings, wantW) {
			t.Errorf("Warnings = %v, want %v", got.Warnings, wantW)
		}
		if strings.Contains(got.Text, "aaaa") || !strings.Contains(got.Text, "SMALL") {
			t.Error("oversize file must be omitted whole and others kept")
		}
	})
	t.Run("exactly at limit is included", func(t *testing.T) {
		p := newProject(t)
		p.write(".forgia/dev-guide/lang/exact.md", exact)
		got, err := p.compose(MethodContext{})
		if err != nil || len(got.Warnings) != 0 || !strings.Contains(got.Text, exact) {
			t.Errorf("err=%v warnings=%v", err, got.Warnings)
		}
	})
}

func TestTotalLimit(t *testing.T) {
	full := func(c string) string { return strings.Repeat(c, MaxFileBytes) }
	p := newProject(t)
	// Three full files fit (192 KiB + small required); the fourth would pass
	// 256 KiB and is omitted whole; the later tiny file still fits.
	p.write(".forgia/dev-guide/principles/a.md", full("a"))
	p.write(".forgia/dev-guide/principles/b.md", full("b"))
	p.write(".forgia/dev-guide/principles/c.md", full("c"))
	p.write(".forgia/dev-guide/lang/d.md", full("d"))
	p.write(".forgia/dev-guide/lang/z-tiny.md", "TINY")
	got, err := p.compose(MethodContext{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".forgia/dev-guide/lang/d.md"}; !reflect.DeepEqual(got.Warnings, want) {
		t.Errorf("Warnings = %v, want %v", got.Warnings, want)
	}
	if strings.Contains(got.Text, "dddd") {
		t.Error("omitted input must not be truncated into the text")
	}
	if !strings.Contains(got.Text, "TINY") || !strings.Contains(got.Text, "cccc") {
		t.Error("smaller later input and earlier inputs must be present")
	}
	last := got.Inputs[len(got.Inputs)-1]
	if last != ".forgia/dev-guide/lang/z-tiny.md" {
		t.Errorf("last input = %q", last)
	}
}

func TestCanceledContext(t *testing.T) {
	p := newProject(t)
	s, err := vault.OpenStore(p.root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ComposeContext(ctx, s, MethodContext{}); err == nil {
		t.Error("canceled context must fail")
	}
}

func TestRequiredInputOverTotalLimit(t *testing.T) {
	old := totalLimit
	totalLimit = 10 // constitution fits, the (longer) deny policy does not
	t.Cleanup(func() { totalLimit = old })
	p := newProject(t)
	p.write(".forgia/constitution.md", "short")
	_, err := p.compose(MethodContext{})
	if err == nil || !strings.Contains(err.Error(), "total limit") {
		t.Fatalf("err = %v, want a total-limit error", err)
	}
}

func TestRequiredPathIsDirectory(t *testing.T) {
	p := newProject(t)
	if err := os.Remove(filepath.Join(p.root, ".forgia/constitution.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(p.root, ".forgia/constitution.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := p.compose(MethodContext{})
	if err == nil || !strings.Contains(err.Error(), "constitution") {
		t.Fatalf("err = %v, want a required-constitution error", err)
	}
}

func TestOptionalInputIOErrorIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks do not apply to root")
	}
	p := newProject(t)
	p.write(".forgia/dev-guide/lang/unreadable.md", "X")
	full := filepath.Join(p.root, ".forgia/dev-guide/lang/unreadable.md")
	if err := os.Chmod(full, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(full, 0o644) })
	_, err := p.compose(MethodContext{})
	if err == nil || !strings.Contains(err.Error(), "unreadable.md") {
		t.Fatalf("err = %v, want an I/O error naming the file", err)
	}
}

func TestFileJustOverLimitAndFarOverLimit(t *testing.T) {
	p := newProject(t)
	p.write(".forgia/dev-guide/lang/just.md", strings.Repeat("a", MaxFileBytes+1))
	p.write(".forgia/dev-guide/lang/far.md", strings.Repeat("b", MaxFileBytes*3))
	got, err := p.compose(MethodContext{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".forgia/dev-guide/lang/far.md", ".forgia/dev-guide/lang/just.md"}
	if !reflect.DeepEqual(got.Warnings, want) {
		t.Errorf("Warnings = %v, want %v", got.Warnings, want)
	}
}
