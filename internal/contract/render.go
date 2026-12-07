package contract

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/forgia-labs/forgia/internal/vault"
)

const (
	markerPrefix = "<!-- forgia:"
	genPrefix    = "<!-- forgia:generated "
	endPrefix    = "<!-- forgia:end "
	markerSuffix = " -->"
)

var (
	fdBlockNames  = []string{"goal", "scope", "permissions", "guidelines", "inputs", "interfaces", "planned_sdds", "acceptance"}
	sddBlockNames = []string{"goal", "scope", "permissions", "interfaces", "dependencies", "guidelines", "inputs", "acceptance", "verification", "escalation", "limits"}
	blockHeading  = map[string]string{
		"goal": "Goal", "scope": "Scope", "permissions": "Permissions", "guidelines": "Guidelines",
		"inputs": "Pinned inputs", "interfaces": "Interfaces", "planned_sdds": "Planned SDDs",
		"acceptance": "Acceptance", "dependencies": "Dependencies", "verification": "Verification",
		"escalation": "Escalation", "limits": "Limits",
	}
)

// block is one generated block: its name and its exact text, which includes
// both marker lines and the final newline.
type block struct{ Name, Text string }

// Rationale normalizes a rationale for storage: leading and trailing CR and LF
// are removed, everything else is kept byte for byte.
func Rationale(r string) string { return strings.Trim(r, "\r\n") }

// hasMarkerLine reports whether any line of s, after left-trimming whitespace,
// starts with "<!-- forgia:". Lines end at LF or CR.
func hasMarkerLine(s string) bool {
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), markerPrefix) {
			return true
		}
	}
	return false
}

// codeSpan renders s as a Markdown code span, lengthening the fence beyond
// any backtick run inside s.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	pad := ""
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || (strings.HasPrefix(s, " ") && strings.HasSuffix(s, " ") && strings.TrimSpace(s) != "") {
		pad = " "
	}
	return fence + pad + s + pad + fence
}

// item renders one list entry; continuation lines are indented two spaces.
func item(s string) string { return "- " + strings.ReplaceAll(s, "\n", "\n  ") }

// itemList renders entries as "- " items, or "None." when there are none.
func itemList(entries []string) string {
	if len(entries) == 0 {
		return "None."
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = item(e)
	}
	return strings.Join(out, "\n")
}

func spans(xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = codeSpan(x)
	}
	return out
}

func labeled(label string, entries []string) string { return label + ":\n" + itemList(entries) }

func renderScope(sc Scope) string {
	return labeled("Includes", sc.Includes) + "\n\n" + labeled("Excludes", sc.Excludes)
}

func renderPermissions(p Permissions) string {
	return labeled("Write", spans(p.Write)) + "\n\n" + labeled("Forbidden", spans(p.Forbidden))
}

func renderGuidelines(gs []Guideline) string {
	var e []string
	for _, g := range gs {
		e = append(e, fmt.Sprintf("%s: applies %s, sha256 %s", codeSpan(g.Path), codeSpan(g.Applies), codeSpan(g.SHA256)))
	}
	return itemList(e)
}

func renderInputs(ps []Pin) string {
	var e []string
	for _, p := range ps {
		e = append(e, fmt.Sprintf("%s: sha256 %s", codeSpan(p.Ref), codeSpan(p.SHA256)))
	}
	return itemList(e)
}

func renderInterfaces(is []Interface) string {
	var e []string
	for _, i := range is {
		kind := i.Kind
		if i.Ref != "" {
			kind += ", ref " + codeSpan(i.Ref)
		}
		e = append(e, fmt.Sprintf("%s (%s): %s", codeSpan(i.Name), kind, i.Description))
	}
	return itemList(e)
}

func renderPlanned(ps []PlannedSDD) string {
	var e []string
	for _, p := range ps {
		e = append(e, fmt.Sprintf("%s: %s", codeSpan(p.ID), p.Title))
	}
	return itemList(e)
}

func renderAcceptance(as []Acceptance) string {
	var e []string
	for _, a := range as {
		e = append(e, fmt.Sprintf("%s (%s): %s", codeSpan(a.ID), a.Verification, a.Text))
	}
	return itemList(e)
}

func renderDependencies(ds []Dependency) string {
	var e []string
	for _, d := range ds {
		e = append(e, fmt.Sprintf("%s: requires %s", codeSpan(d.SDD), d.Requires))
	}
	return itemList(e)
}

func renderVerification(v Verification) string {
	tc := make([]string, len(v.Environment.Toolchains))
	for i, t := range v.Environment.Toolchains {
		tc[i] = t.Name + " " + t.Version
	}
	join := func(xs []string) string {
		if len(xs) == 0 {
			return "None."
		}
		return strings.Join(spans(xs), ", ")
	}
	notes := v.Environment.Notes
	if notes == "" {
		notes = "None."
	}
	env := itemList([]string{"os: " + join(v.Environment.OS), "toolchains: " + join(tc), "notes: " + notes})
	var cmds []string
	for _, c := range v.Commands {
		cmds = append(cmds, fmt.Sprintf("%s: run %s, expect %s", codeSpan(c.ID), codeSpan(c.Run), codeSpan(c.Expect)))
	}
	var tests []string
	for _, t := range v.RequiredTests {
		tests = append(tests, fmt.Sprintf("%s (%s): %s", codeSpan(t.ID), t.Level, t.What))
	}
	return "Environment:\n" + env + "\n\n" + labeled("Commands", cmds) + "\n\n" + labeled("Required tests", tests)
}

func renderEscalation(es []Escalation) string {
	var e []string
	for _, x := range es {
		e = append(e, fmt.Sprintf("When: %s\nRoute: %s\nAction: %s", x.When, codeSpan(x.Route), x.Action))
	}
	return itemList(e)
}

func renderLimits(l Limits) string {
	return itemList([]string{"max_attempts: " + codeSpan(strconv.Itoa(l.MaxAttempts))})
}

func makeBlock(name, content string) block {
	return block{Name: name, Text: genPrefix + name + markerSuffix + "\n## " + blockHeading[name] + "\n\n" + content + "\n" + endPrefix + name + markerSuffix + "\n"}
}

func fdBlocks(d *FD) []block {
	content := map[string]string{
		"goal": d.Goal, "scope": renderScope(d.Scope), "permissions": renderPermissions(d.Permissions),
		"guidelines": renderGuidelines(d.Guidelines), "inputs": renderInputs(d.Inputs),
		"interfaces": renderInterfaces(d.Interfaces), "planned_sdds": renderPlanned(d.PlannedSDDs),
		"acceptance": renderAcceptance(d.Acceptance),
	}
	out := make([]block, len(fdBlockNames))
	for i, n := range fdBlockNames {
		out[i] = makeBlock(n, content[n])
	}
	return out
}

func sddBlocks(d *SDD) []block {
	content := map[string]string{
		"goal": d.Goal, "scope": renderScope(d.Scope), "permissions": renderPermissions(d.Permissions),
		"interfaces": renderInterfaces(d.Interfaces), "dependencies": renderDependencies(d.Dependencies),
		"guidelines": renderGuidelines(d.Guidelines), "inputs": renderInputs(d.Inputs),
		"acceptance": renderAcceptance(d.Acceptance), "verification": renderVerification(d.Verification),
		"escalation": renderEscalation(d.Escalation), "limits": renderLimits(d.Limits),
	}
	out := make([]block, len(sddBlockNames))
	for i, n := range sddBlockNames {
		out[i] = makeBlock(n, content[n])
	}
	return out
}

func assemble(kvs []vault.KV, id, title, rationale string, blocks []block) ([]byte, error) {
	var sb strings.Builder
	sb.WriteString("# " + id + ": " + title + "\n\n")
	sb.WriteString(Rationale(rationale))
	sb.WriteString("\n\n")
	for i, b := range blocks {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(b.Text)
	}
	return vault.BuildDocument(kvs, sb.String())
}

// RenderFD renders the Markdown of an FD pair: frontmatter (id, title,
// schema), the heading, the rationale and the generated blocks. It is pure; the
// caller has already refused marker injection.
func RenderFD(d *FD, rationale string) ([]byte, error) {
	return assemble([]vault.KV{{Key: "id", Value: d.ID}, {Key: "title", Value: d.Title}, {Key: "schema", Value: SchemaFD}},
		d.ID, d.Title, rationale, fdBlocks(d))
}

// RenderSDD renders the Markdown of an SDD pair (frontmatter id, fd, title, schema).
func RenderSDD(d *SDD, rationale string) ([]byte, error) {
	return assemble([]vault.KV{{Key: "id", Value: d.ID}, {Key: "fd", Value: d.FD}, {Key: "title", Value: d.Title}, {Key: "schema", Value: SchemaSDD}},
		d.ID, d.Title, rationale, sddBlocks(d))
}

// splitFrontmatter returns the body after the frontmatter block, using the
// delimiter rules of the vault (first line "---", next line "---").
func splitFrontmatter(md []byte) ([]byte, bool) {
	rest := bytes.TrimPrefix(md, []byte("\xef\xbb\xbf"))
	nl := bytes.IndexByte(rest, '\n')
	if nl < 0 || string(bytes.TrimRight(rest[:nl], " \t\r\n")) != "---" {
		return nil, false
	}
	pos := nl + 1
	for pos < len(rest) {
		end := len(rest)
		if i := bytes.IndexByte(rest[pos:], '\n'); i >= 0 {
			end = pos + i + 1
		}
		if string(bytes.TrimRight(rest[pos:end], " \t\r\n")) == "---" {
			return rest[end:], true
		}
		pos = end
	}
	return nil, false
}

// ExtractRationale returns the rationale of a rendered Markdown: the text
// between the heading line plus its blank line and the blank line before the
// first generated block. ExtractRationale(Render(R)) == Rationale(R) and
// rendering the extracted rationale reproduces the file. It fails for a file
// that does not have the rendered structure.
func ExtractRationale(md []byte) (string, error) {
	body, ok := splitFrontmatter(md)
	if !ok {
		return "", fmt.Errorf("markdown has no frontmatter")
	}
	s := string(body)
	if !strings.HasPrefix(s, "# ") {
		return "", fmt.Errorf("markdown has no heading line")
	}
	nl := strings.Index(s, "\n")
	if nl < 0 || !strings.HasPrefix(s[nl:], "\n\n") {
		return "", fmt.Errorf("markdown heading is not followed by a blank line")
	}
	start := nl + 2
	idx := strings.Index(s[start-1:], "\n"+genPrefix)
	if idx < 0 {
		return "", fmt.Errorf("markdown has no generated block")
	}
	end := start - 1 + idx // index of the "\n" before the marker line
	if end < start+1 || s[end-1] != '\n' {
		return "", fmt.Errorf("markdown rationale is not followed by a blank line")
	}
	return s[start : end-1], nil
}
