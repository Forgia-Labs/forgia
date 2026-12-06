package guardrails

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// awsKey is assembled at run time so no secret-shaped literal sits in the source.
const awsKey = "AKI" + "AABCDEFGHIJKLMNOP"

// standalone secrets, one per existing pattern
var standalone = []struct{ name, text string }{
	{"aws", "AKI" + "AABCDEFGHIJKLMNOP"},
	{"anthropic", "sk-ant-" + "abcdefghijklmnopqrstuvwx"},
	{"openai", "sk-" + "abcdefghijklmnopqrstuvwx"},
	{"github pat", "ghp_" + strings.Repeat("a", 36)},
	{"github oauth", "gho_" + strings.Repeat("b", 36)},
	{"github fine", "github_pat_" + strings.Repeat("c", 22)},
	{"gitlab", "glpat-" + strings.Repeat("d", 20)},
	{"slack bot", "xox" + "b-1234567890-1234567890-abcdef"},
	{"slack user", "xox" + "p-1234567890-1234567890-abcdef"},
	{"private key", "-----BEGIN " + "PRIVATE KEY-----"},
	{"rsa key", "-----BEGIN RSA " + "PRIVATE KEY-----"},
	{"password", `password = "hunter2hunter2"`},
	{"api key", `api_key: "abcdefghijklmnopqrstuv"`},
}

func TestScanTextEveryPatternHitsStandalone(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range standalone {
		for _, wrap := range []string{"%s", "key %s here", "(%s)", "\n%s\n", "a,%s;b"} {
			text := strings.Replace(wrap, "%s", c.text, 1)
			v := ScanText("/f", text)
			if len(v) != 1 {
				t.Errorf("%s in %q: %d violations", c.name, wrap, len(v))
				continue
			}
			if v[0].Type != "secret" || v[0].Target != "/f" {
				t.Errorf("%s: %+v", c.name, v[0])
			}
			seen[v[0].Pattern] = true
			if strings.Contains(v[0].Pattern+v[0].Target+v[0].Type, c.text) {
				t.Errorf("%s: the text leaked into the violation", c.name)
			}
		}
	}
	if len(seen) != len(secretPatterns) {
		t.Errorf("hit %d of %d patterns", len(seen), len(secretPatterns))
	}
}

func TestScanTextNearMissesDoNotHit(t *testing.T) {
	for _, text := range []string{
		"", "plain text", "sk-short", "sk-" + strings.Repeat("a", 19), "AKIA123", "ghp_" + strings.Repeat("a", 35),
		"-----BEGIN PUBLIC KEY-----", `password = "short"`, `password is "hunter2hunter2"`, `api_key = abcdefghijklmnopqrstuvwxyz`,
		"xoxb-123-456-abc", "glpat-short", "github_pat_short",
		// inside a longer identifier
		"task-" + strings.Repeat("a", 24), "my" + awsKey, awsKey + "9", awsKey + "_x",
		"x" + "sk-" + "abcdefghijklmnopqrstuvwx", "sk-" + "abcdefghijklmnopqrstuvwx_tail", "_sk-" + "abcdefghijklmnopqrstuvwx",
		"token_sk-" + "abcdefghijklmnopqrstuvwx",
	} {
		if v := ScanText("f", text); len(v) != 0 {
			t.Errorf("%q hit %+v", text, v)
		}
	}
}

// The documented, accepted miss: a secret glued to a word character is not
// detected in free text (FD-012 review state, SDD-004 note A).
func TestScanTextDocumentedMissGluedSecret(t *testing.T) {
	for _, text := range []string{"token_sk-" + "abcdefghijklmnopqrstuvwx", "x" + awsKey, "ghp_" + strings.Repeat("a", 36) + "z"} {
		if v := ScanText("f", text); len(v) != 0 {
			t.Errorf("%q: the boundary rule says no hit, got %+v", text, v)
		}
	}
}

func TestScanTextLaterMatchQualifies(t *testing.T) {
	// the first occurrence is glued, a later one is standalone
	text := "xsk-" + "abcdefghijklmnopqrstuvwx and sk-" + "abcdefghijklmnopqrstuvwx"
	if v := ScanText("f", text); len(v) != 1 {
		t.Errorf("%+v", v)
	}
	// a long identifier-ending alphanumeric run: only the whole run counts
	if v := ScanText("f", "sk-"+strings.Repeat("a", 5000)); len(v) != 1 {
		t.Errorf("long standalone run: %+v", v)
	}
}

func TestScanTextAtMostOneViolation(t *testing.T) {
	text := awsKey + " sk-" + "abcdefghijklmnopqrstuvwx ghp_" + strings.Repeat("a", 36)
	if v := ScanText("f", text); len(v) != 1 {
		t.Errorf("%d violations", len(v))
	}
}

// Parity with ScanForSecrets on standalone-token strings.
func TestScanTextParityWithScanForSecrets(t *testing.T) {
	g := &Guardrails{}
	dir := t.TempDir()
	for i, c := range standalone {
		for _, text := range []string{c.text, "x " + c.text + " y", "clean " + c.name} {
			f := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "_")+string(rune('a'+i%20))+".txt")
			if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			a := g.ScanForSecrets(ctx, []string{f})
			b := ScanText("f", text)
			if len(a) != len(b) {
				t.Errorf("%q: ScanForSecrets %d, ScanText %d", text, len(a), len(b))
				continue
			}
			if len(a) == 1 && a[0].Pattern != b[0].Pattern {
				t.Errorf("%q: pattern %q vs %q", text, a[0].Pattern, b[0].Pattern)
			}
		}
	}
}

func TestScanTextDoesNotChangeScanForSecrets(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x.txt")
	if err := os.WriteFile(f, []byte("token_sk-"+"abcdefghijklmnopqrstuvwx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v := (&Guardrails{}).ScanForSecrets(ctx, []string{f}); len(v) != 1 {
		t.Errorf("ScanForSecrets must keep matching anywhere: %+v", v)
	}
}
