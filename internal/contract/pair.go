package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Repair texts of the pair rules.
const (
	repairRestoreFile      = "restore the missing file from version control"
	repairRepairCmd        = "forgia contract repair"
	repairUnbound          = "restore the Markdown from version control, or call contract_update with expected_markdown_revision and a rationale to acknowledge the edit"
	repairBlock            = "restore the generated block from version control, or regenerate the Markdown with contract_update"
	repairIdentity         = "restore the identity from version control: folder, file names, markdown.path and frontmatter must agree with the JSON"
	repairLifecycleMissing = "restore lifecycle.json from version control; Repair never recreates it because it would have to invent an author"
	repairNotCanonical     = "rewrite the JSON with contract_update (canonical form is Canonical(doc) plus one newline)"
)

var (
	genLineRE = regexp.MustCompile(`^<!-- forgia:generated ([a-z_]+) -->$`)
	endLineRE = regexp.MustCompile(`^<!-- forgia:end ([a-z_]+) -->$`)
)

// expectedBlocks returns the blocks the loaded contract renders, or nil when
// the JSON did not load.
func (p *Pair) expectedBlocks() []block {
	switch {
	case p.FD != nil:
		return fdBlocks(p.FD)
	case p.SDD != nil:
		return sddBlocks(p.SDD)
	}
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// parsedBlock is a block found in a Markdown file.
type parsedBlock struct {
	block
	line int
}

// parseBlocks reads the generated-block region of the body (from the first
// generated marker line) and reports structural problems as pair_block_unknown
// messages.
func parseBlocks(body string) (blocks []parsedBlock, problems []string) {
	start := -1
	if strings.HasPrefix(body, genPrefix) {
		start = 0
	} else if i := strings.Index(body, "\n"+genPrefix); i >= 0 {
		start = i + 1
	}
	if start < 0 {
		return nil, nil
	}
	lines := strings.Split(body[start:], "\n")
	i := 0
	for i < len(lines) {
		m := genLineRE.FindStringSubmatch(lines[i])
		if m == nil {
			if lines[i] == "" && i == len(lines)-1 {
				return // the final newline
			}
			problems = append(problems, "text between or after generated blocks")
			return
		}
		name := m[1]
		j := i + 1
		closed := false
		for ; j < len(lines); j++ {
			if genLineRE.MatchString(lines[j]) {
				problems = append(problems, fmt.Sprintf("block %q is not terminated", name))
				return
			}
			if em := endLineRE.FindStringSubmatch(lines[j]); em != nil {
				if em[1] != name {
					problems = append(problems, fmt.Sprintf("block %q ends with a marker for %q", name, em[1]))
					return
				}
				closed = true
				break
			}
		}
		if !closed {
			problems = append(problems, fmt.Sprintf("block %q is not terminated", name))
			return
		}
		blocks = append(blocks, parsedBlock{block{name, strings.Join(lines[i:j+1], "\n") + "\n"}, i})
		i = j + 1
		// after an end marker: the final empty element, or a blank line and the next generated line
		if i == len(lines)-1 && lines[i] == "" {
			return
		}
		if i < len(lines) && lines[i] == "" {
			i++
			if i >= len(lines) || !genLineRE.MatchString(lines[i]) {
				problems = append(problems, "text between or after generated blocks")
				return
			}
			continue
		}
		problems = append(problems, "text between or after generated blocks")
		return
	}
	return
}

// CheckPair checks the pair against the loaded contract in p: md and js are
// the exact bytes read (nil when the file is absent). Rules, each with its
// repair text: pair_missing, pair_pending, pair_identity (frontmatter),
// pair_unbound (SHA-256 of the Markdown differs from markdown.sha256),
// pair_block_missing, pair_block_drift, pair_block_unknown, and the warning
// json_not_canonical. Blocks and the binding are compared only when the JSON
// loaded (p.FD or p.SDD set). Prose outside generated blocks is not compared.
// Issues are returned in a fixed order and carry the file path; no file
// content is quoted.
func CheckPair(md, js []byte, p *Pair) []Issue {
	var out []Issue
	add := func(rule, severity, path, ptr, msg, repair string) {
		out = append(out, Issue{Rule: rule, Severity: severity, Path: path, Pointer: ptr, Message: msg, Repair: repair})
	}
	if js == nil && !p.jsonTooLarge {
		add("pair_missing", SeverityError, p.Paths.JSON, "", "the contract JSON file is missing", repairRestoreFile)
	}
	if md == nil && !p.markdownTooLarge {
		add("pair_missing", SeverityError, p.Paths.Markdown, "", "the contract Markdown file is missing", repairRestoreFile)
	}
	if p.Pending {
		add("pair_pending", SeverityError, p.Paths.Pending, "", "an interrupted write left a pending Markdown file", repairRepairCmd)
	}
	if js != nil {
		if c, err := Canonical(js); err == nil && string(c)+"\n" != string(js) {
			add("json_not_canonical", SeverityWarning, p.Paths.JSON, "", "the JSON is valid but not in canonical form", repairNotCanonical)
		}
	}
	jsonLoaded := p.FD != nil || p.SDD != nil
	if md == nil || !jsonLoaded {
		return out
	}
	mdPath := p.Paths.Markdown
	var want map[string]string
	var mdRef MarkdownRef
	if p.FD != nil {
		want = map[string]string{"id": p.FD.ID, "title": p.FD.Title, "schema": SchemaFD}
		mdRef = p.FD.Markdown
	} else {
		want = map[string]string{"id": p.SDD.ID, "fd": p.SDD.FD, "title": p.SDD.Title, "schema": SchemaSDD}
		mdRef = p.SDD.Markdown
	}
	fm, ferr := vault.FrontmatterOf(md)
	if ferr != nil {
		add("pair_identity", SeverityError, mdPath, "", "the Markdown frontmatter is missing or invalid", repairIdentity)
	} else {
		for k := range fm {
			if _, ok := want[k]; !ok {
				add("pair_identity", SeverityError, mdPath, "", fmt.Sprintf("the Markdown frontmatter has the extra key %q", k), repairIdentity)
			}
		}
		for _, k := range []string{"id", "fd", "title", "schema"} {
			w, expected := want[k]
			if !expected {
				continue
			}
			if g, _ := fm[k].(string); g != w {
				add("pair_identity", SeverityError, mdPath, "", fmt.Sprintf("the Markdown frontmatter %q differs from the JSON", k), repairIdentity)
			}
		}
	}
	if sha256Hex(md) != mdRef.SHA256 {
		add("pair_unbound", SeverityError, mdPath, "", "the Markdown differs from the digest bound in the JSON (hand edit or partial restore)", repairUnbound)
	}
	body, ok := splitFrontmatter(md)
	if !ok {
		body = nil
	}
	found, problems := parseBlocks(string(body))
	for _, pr := range problems {
		add("pair_block_unknown", SeverityError, mdPath, "", pr, repairBlock)
	}
	exp := p.expectedBlocks()
	order := map[string]int{}
	for i, b := range exp {
		order[b.Name] = i
	}
	seen := map[string]bool{}
	last := -1
	for _, f := range found {
		idx, known := order[f.Name]
		switch {
		case !known:
			add("pair_block_unknown", SeverityError, mdPath, "", fmt.Sprintf("unknown generated block %q", f.Name), repairBlock)
			continue
		case seen[f.Name]:
			add("pair_block_unknown", SeverityError, mdPath, "", fmt.Sprintf("generated block %q appears more than once", f.Name), repairBlock)
			continue
		case idx < last:
			add("pair_block_unknown", SeverityError, mdPath, "", fmt.Sprintf("generated block %q is out of order", f.Name), repairBlock)
		}
		if idx > last {
			last = idx
		}
		seen[f.Name] = true
		if f.Text != exp[idx].Text {
			add("pair_block_drift", SeverityError, mdPath, "", fmt.Sprintf("generated block %q differs from its rendering", f.Name), repairBlock)
		}
	}
	for _, b := range exp {
		if !seen[b.Name] {
			add("pair_block_missing", SeverityError, mdPath, "", fmt.Sprintf("generated block %q is missing", b.Name), repairBlock)
		}
	}
	return out
}
