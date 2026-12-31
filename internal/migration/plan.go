package migration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Plan is forgia.migration-plan/v1. Every list is present, possibly empty.
type Plan struct {
	Schema string `json:"schema"`
	// Tool is the version of the binary that computed the plan.
	Tool string `json:"tool"`
	// Steering are the recorded project steering options.
	Steering SteeringOptions `json:"steering"`
	// SourceHead is the digest of the sorted listing of the original vault; it
	// is empty when the policy is unusable, because nothing was read then.
	SourceHead string `json:"source_head"`
	Backup     Backup `json:"backup"`
	// Enable is false when at least one rule blocks the migration.
	Enable      bool           `json:"enable"`
	BlockedBy   []Block        `json:"blocked_by"`
	Policy      PolicyReport   `json:"policy"`
	Gitignore   IgnoreReport   `json:"gitignore"`
	Carry       []FileRef      `json:"carry"`
	Scaffold    []ScaffoldFile `json:"scaffold"`
	Recover     []Recovered    `json:"recover"`
	Manual      []ManualItem   `json:"manual"`
	NotImported []Category     `json:"not_imported"`
	Notice      *Notice        `json:"notice,omitempty"`
	// PlanDigest is the SHA-256 of the canonical bytes of the plan without
	// this member.
	PlanDigest string `json:"plan_digest"`
}

// SteeringOptions are the recorded options of the managed selection.
type SteeringOptions struct {
	Release       string         `json:"release"`
	SourceName    string         `json:"source_name"`
	CatalogSHA256 string         `json:"catalog_sha256"`
	Source        SteeringSource `json:"source"`
}

// SteeringSource is the recorded catalogue source.
type SteeringSource struct {
	Kind       string `json:"kind"`
	Repository string `json:"repository,omitempty"`
	Path       string `json:"path,omitempty"`
	URL        string `json:"url,omitempty"`
}

// Backup says whether the backup name is free at the project root.
type Backup struct {
	Path  string `json:"path"`
	State string `json:"state"` // free | blocked
}

// Line is one line of a file: its 1-based number (0 for a missing line) and
// its exact text.
type Line struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
}

// Block is one rule that blocks the migration.
type Block struct {
	Rule    string `json:"rule"`
	Path    string `json:"path,omitempty"`
	Pattern string `json:"pattern,omitempty"`
	Lines   []Line `json:"lines,omitempty"`
	Detail  string `json:"detail"`
}

// PolicyReport describes the deny policy of the original vault.
type PolicyReport struct {
	SHA256           string            `json:"sha256"`
	AnchoredPatterns []AnchoredPattern `json:"anchored_patterns"`
}

// AnchoredPattern is one pattern of the policy anchored at .forgia/, with the
// number of existing entries of the original tree that it matches: every
// entry under .forgia/, those below logs/ and run/ included, except the two
// lock files.
type AnchoredPattern struct {
	Kind      string `json:"kind"` // read | write
	Pattern   string `json:"pattern"`
	Matches   int    `json:"matches"`
	Exception bool   `json:"exception,omitempty"` // a "!" pattern: it re-allows, it never blocks
	// Incomplete: a directory that the pattern can reach could not be listed,
	// so Matches counts only the entries that were seen. An incomplete count of
	// a read pattern blocks the migration.
	Incomplete bool `json:"incomplete,omitempty"`
}

// Narrowed is one exclusion of a generated ignore file that the template
// keeps only at the vault root.
type Narrowed struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// IgnoreReport says what the ignore file of the new vault is.
type IgnoreReport struct {
	Kind    string `json:"kind"`    // absent | template | generated | custom
	Variant string `json:"variant"` // the known generated variant, else ""
	Action  string `json:"action"`  // template | carry | blocked
	SHA256  string `json:"sha256,omitempty"`
	// Narrowed lists the exclusions of a generated variant that become
	// narrower with the template.
	Narrowed []Narrowed `json:"narrowed"`
	// Lines are the exact lines that block, when Action is blocked.
	Lines []Line `json:"lines,omitempty"`
	// OwnedFiles are the Forgia-owned ignore files of the staged vault.
	OwnedFiles []string `json:"owned_files"`
	Statement  string   `json:"statement,omitempty"`
}

// FileRef is one file with the digest of its bytes.
type FileRef struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// ScaffoldFile is one file of the staged vault whose bytes are new or differ
// from the original at the same path.
type ScaffoldFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"` // new | replaces_different | replaces_unreadable
	// SHA256 is the digest of the new bytes when the template fixes them.
	SHA256 string `json:"sha256,omitempty"`
}

// Recovered is one item copied byte-identical at the same path.
type Recovered struct {
	Kind   string    `json:"kind"` // architecture | context | fd-family | family-support
	ID     string    `json:"id,omitempty"`
	Layout string    `json:"layout,omitempty"` // legacy | paired
	Files  []FileRef `json:"files"`
	Notes  []string  `json:"notes,omitempty"`
	// ThreatModelBackup is the path in the backup of the threat model of a
	// recovered FD; the file is not imported.
	ThreatModelBackup string `json:"threat_model_backup,omitempty"`
}

// ManualItem is one item left for a person. It stays in the backup.
type ManualItem struct {
	Path       string `json:"path,omitempty"`
	ID         string `json:"id,omitempty"`
	Kind       string `json:"kind"`
	Form       string `json:"form"`
	Reason     string `json:"reason"`
	BackupPath string `json:"backup_path"`
	Detail     string `json:"detail,omitempty"`
}

func (m ManualItem) sortKey() string {
	if m.Path != "" {
		return m.Path
	}
	return m.ID
}

// Category is one category of entries that are never imported.
type Category struct {
	Category string `json:"category"`
	// Count and Paths are absent for logs and run: both are outside the source
	// head and are not listed here, so that a new log does not change the plan.
	// Their entries are counted only by a policy pattern anchored at .forgia/
	// that matches them (PolicyReport).
	Count       *int     `json:"count,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	OutsideHead bool     `json:"outside_head,omitempty"`
	Warning     string   `json:"warning,omitempty"`
}

// Notice is the fixed notice on the backup and version control.
type Notice struct {
	BackupPath       string   `json:"backup_path"`
	GitConfiguration string   `json:"git_configuration"`
	Ways             []string `json:"ways"`
	Limit            string   `json:"limit"`
}

// digest returns the SHA-256 of the canonical plan bytes without plan_digest.
func (p *Plan) digest() (string, error) {
	m, err := p.Map()
	if err != nil {
		return "", err
	}
	delete(m, "plan_digest")
	canon, err := contract.CanonicalOf(m)
	if err != nil {
		return "", vault.Errorf(vault.CodeIO, "the plan cannot be encoded")
	}
	return vault.Revision(canon), nil
}

// Map returns the plan as the member map of the result of
// `forgia migration plan --json`.
func (p *Plan) Map() (map[string]any, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the plan cannot be encoded")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the plan cannot be encoded")
	}
	return m, nil
}

// Canonical returns the canonical bytes of the whole plan.
func (p *Plan) Canonical() ([]byte, error) {
	m, err := p.Map()
	if err != nil {
		return nil, err
	}
	return contract.CanonicalOf(m)
}

// WriteText renders the plan for a person: the decision, the counts, the
// manual reasons and the digest.
func (p *Plan) WriteText(w io.Writer) {
	fmt.Fprintf(w, "Migration plan (%s), Forgia %s\n", p.Schema, p.Tool)
	if p.Enable {
		fmt.Fprintln(w, "  enable:       true")
	} else {
		fmt.Fprintln(w, "  enable:       false")
	}
	for _, b := range p.BlockedBy {
		where := b.Path
		if where == "" {
			where = b.Pattern
		}
		fmt.Fprintf(w, "  blocked by:   [%s] %s: %s\n", b.Rule, where, b.Detail)
		for _, l := range b.Lines {
			fmt.Fprintf(w, "                line %d: %q\n", l.Number, l.Text)
		}
	}
	fmt.Fprintf(w, "  backup:       %s (%s)\n", p.Backup.Path+"/", p.Backup.State)
	ignore := p.Gitignore.Action + " (" + p.Gitignore.Kind
	if p.Gitignore.Variant != "" {
		ignore += " " + p.Gitignore.Variant
	}
	fmt.Fprintf(w, "  gitignore:    %s)\n", ignore)
	for _, n := range p.Gitignore.Narrowed {
		fmt.Fprintf(w, "                %s becomes %s\n", n.From, n.To)
	}
	recovered := map[string]int{}
	files := 0
	for _, r := range p.Recover {
		recovered[r.Kind]++
		files += len(r.Files)
	}
	fmt.Fprintf(w, "  carry:        %d base file(s)\n", len(p.Carry))
	fmt.Fprintf(w, "  scaffold:     %d new or replaced file(s)\n", len(p.Scaffold))
	fmt.Fprintf(w, "  recover:      %d item(s), %d file(s)%s\n", len(p.Recover), files, countList(recovered))
	reasons := map[string]int{}
	for _, m := range p.Manual {
		reasons[m.Reason]++
	}
	fmt.Fprintf(w, "  manual:       %d item(s)\n", len(p.Manual))
	for _, r := range sortedKeys(reasons) {
		fmt.Fprintf(w, "    %-30s %d\n", r, reasons[r])
	}
	for _, m := range p.Manual {
		fmt.Fprintf(w, "    - [%s] %s -> %s\n", m.Reason, m.sortKey(), m.BackupPath)
	}
	fmt.Fprintln(w, "  not imported:")
	for _, c := range p.NotImported {
		if c.Count == nil {
			fmt.Fprintf(w, "    %-30s outside the source head, not counted\n", c.Category)
			continue
		}
		fmt.Fprintf(w, "    %-30s %d\n", c.Category, *c.Count)
	}
	fmt.Fprintf(w, "  policy:       %d pattern(s) anchored at .forgia/\n", len(p.Policy.AnchoredPatterns))
	for _, a := range p.Policy.AnchoredPatterns {
		if a.Incomplete {
			fmt.Fprintf(w, "    %-5s %s (at least %d match(es); the count is incomplete)\n", a.Kind, a.Pattern, a.Matches)
			continue
		}
		fmt.Fprintf(w, "    %-5s %s (%d match(es))\n", a.Kind, a.Pattern, a.Matches)
	}
	if p.Notice != nil {
		fmt.Fprintf(w, "  notice:       the backup is %s. %s\n", p.Notice.BackupPath, p.Notice.GitConfiguration)
		for _, way := range p.Notice.Ways {
			fmt.Fprintf(w, "                %s\n", way)
		}
		fmt.Fprintf(w, "                %s\n", p.Notice.Limit)
	}
	fmt.Fprintf(w, "  source head:  %s\n", p.SourceHead)
	fmt.Fprintf(w, "  plan digest:  %s\n", p.PlanDigest)
}

func countList(m map[string]int) string {
	if len(m) == 0 {
		return ""
	}
	var parts []string
	for _, k := range sortedKeys(m) {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
