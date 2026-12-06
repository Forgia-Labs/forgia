package forgia

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
)

func TestVaultTemplateFS_ContainsExpectedFiles(t *testing.T) {
	vfs := VaultTemplateFS()

	expected := []string{
		"config.toml",
		"constitution.md",
		"_dashboard.md",
		"fd/_templates/fd-template.md",
		"sdd/_templates/sdd-template.md",
		"guardrails/deny.toml",
		"dev-guide/coding-conventions.md",
	}

	for _, path := range expected {
		if _, err := fs.Stat(vfs, path); err != nil {
			t.Errorf("expected file %q in VaultTemplateFS, got error: %v", path, err)
		}
	}
}

func TestVaultTemplateFS_HasArchitectureTemplates(t *testing.T) {
	vfs := VaultTemplateFS()

	// Architecture templates added by ferruvich (#61)
	archFiles := []string{
		"architecture/system-context.yaml",
		"architecture/containers.yaml",
		"architecture/glossary.yaml",
	}

	for _, path := range archFiles {
		if _, err := fs.Stat(vfs, path); err != nil {
			t.Errorf("expected architecture template %q, got error: %v", path, err)
		}
	}
}

func TestSlashCommandFS_ContainsAllCommands(t *testing.T) {
	cmdFS := SlashCommandFS()

	expected := []string{
		"fd-new.md",
		"fd-review.md",
		"fd-sdd.md",
		"fd-close.md",
		"fd-explore.md",
		"fd-verify.md",
		"fd-status.md",
		"fd-deep.md",
		"sdd-status.md",
		"sdd-assign.md",
		"project-init.md",
	}

	for _, path := range expected {
		if _, err := fs.Stat(cmdFS, path); err != nil {
			t.Errorf("expected command %q in SlashCommandFS, got error: %v", path, err)
		}
	}
}

func TestListSlashCommands_ReturnsNames(t *testing.T) {
	names := ListSlashCommands()

	if len(names) < 11 {
		t.Fatalf("expected at least 11 slash commands, got %d: %v", len(names), names)
	}

	nameSet := make(map[string]bool)
	for _, n := range names {
		nameSet[n] = true
	}

	for _, want := range []string{"fd-new", "fd-review", "fd-sdd", "sdd-status", "project-init"} {
		if !nameSet[want] {
			t.Errorf("expected %q in ListSlashCommands, not found", want)
		}
	}
}

func TestReadSlashCommand_ValidName(t *testing.T) {
	content, err := ReadSlashCommand("fd-review")
	if err != nil {
		t.Fatalf("ReadSlashCommand(fd-review) failed: %v", err)
	}
	if len(content) == 0 {
		t.Fatal("fd-review content is empty")
	}
	// Should contain review-related text
	if !contains(content, "review") && !contains(content, "Review") {
		t.Error("fd-review content doesn't contain 'review'")
	}
}

func TestReadSlashCommand_InvalidName(t *testing.T) {
	_, err := ReadSlashCommand("nonexistent-command")
	if err == nil {
		t.Fatal("expected error for nonexistent command")
	}
}

func contains(data []byte, substr string) bool {
	return len(data) > 0 && len(substr) > 0 && // avoid index issues
		bytesContains(data, []byte(substr))
}

func bytesContains(haystack, needle []byte) bool {
	for i := 0; i <= len(haystack)-len(needle); i++ {
		if string(haystack[i:i+len(needle)]) == string(needle) {
			return true
		}
	}
	return false
}

func TestSchemasFSMatchesDisk(t *testing.T) {
	embedded := SchemasFS()
	var embeddedNames []string
	err := fs.WalkDir(embedded, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			embeddedNames = append(embeddedNames, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(filepath.Join("schemas", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	var diskNames []string
	for _, e := range ents {
		diskNames = append(diskNames, e.Name())
	}
	sort.Strings(embeddedNames)
	sort.Strings(diskNames)
	if len(embeddedNames) != len(diskNames) {
		t.Fatalf("embedded %v, disk %v", embeddedNames, diskNames)
	}
	for _, n := range []string{"bundle.schema.json", "common.schema.json", "fd.schema.json", "lifecycle.schema.json", "sdd.schema.json"} {
		got, err := fs.ReadFile(embedded, n)
		if err != nil {
			t.Fatalf("contract schema %s is not embedded: %v", n, err)
		}
		want, err := os.ReadFile(filepath.Join("schemas", "v1", n))
		if err != nil || string(got) != string(want) {
			t.Errorf("%s: embedded bytes differ from disk", n)
		}
	}
	for i, n := range diskNames {
		if embeddedNames[i] != n {
			t.Fatalf("file list differs: %v vs %v", embeddedNames, diskNames)
		}
		want, err := os.ReadFile(filepath.Join("schemas", "v1", n))
		if err != nil {
			t.Fatal(err)
		}
		got, err := fs.ReadFile(embedded, n)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: embedded bytes differ from disk", n)
		}
	}
}

func TestEmbeddedSchemasCompile(t *testing.T) {
	if _, err := contract.NewValidator(SchemasFS()); err != nil {
		t.Fatalf("NewValidator(SchemasFS): %v", err)
	}
}
