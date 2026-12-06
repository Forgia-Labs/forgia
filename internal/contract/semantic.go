package contract

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Candidate is the contract under validation handed to Checks. For an SDD,
// Parent is the loaded FD pair. During Prepare stages 5 and 6 the documents
// hold placeholder digests, so implementations must not read them.
type Candidate struct {
	Ref    Ref
	FD     *FD
	SDD    *SDD
	Parent *Pair
}

// Checks is implemented by SDD-002B and supplied by SDD-002C. Inputs returns
// the pins in the stored order (FD: constitution; SDD: forbidden, covering,
// constitution) and may read the vault through s. Check reports pattern syntax,
// narrowing, deny warnings and cycles; it must not read pins.
type Checks interface {
	Inputs(ctx context.Context, s *vault.Store, c Candidate) ([]Pin, []Issue, error)
	Check(ctx context.Context, s *vault.Store, c Candidate) ([]Issue, error)
}

// fixedInputs returns the refs of the stored inputs tuple for a kind.
func fixedInputs(kind vault.DocKind) []string {
	if kind == vault.DocSDD {
		return []string{"fd:/permissions/forbidden", "fd:/permissions/write#covering", "file:.forgia/constitution.md"}
	}
	return []string{"file:.forgia/constitution.md"}
}

// semantic holds the document-level Go rules (the table of the SDD): the
// rules a schema cannot express. path is the JSON file path put on issues.
// checkRead adds the policy read check of guideline_path (validation phase);
// the write pipeline reports a denied guideline as guideline_unreadable.
type semantic struct {
	ref       Ref
	path      string
	checkRead func(rel string) error
}

func (sm semantic) issue(rule, ptr, msg, repair string) Issue {
	return Issue{Rule: rule, Severity: SeverityError, Path: sm.path, Pointer: ptr, Message: msg, Repair: repair}
}

// check applies pair_identity (document part), duplicate_id (lists),
// dependency_invalid, guideline_path and marker_injection. Results are in a
// fixed order. tree is the parsed document.
func (sm semantic) check(tree *Value, fd *FD, sdd *SDD) []Issue {
	var out []Issue
	id := ""
	var md MarkdownRef
	var guidelines []Guideline
	if fd != nil {
		id, md, guidelines = fd.ID, fd.Markdown, fd.Guidelines
	} else {
		id, md, guidelines = sdd.ID, sdd.Markdown, sdd.Guidelines
	}
	if id != sm.ref.ID() {
		out = append(out, sm.issue("pair_identity", "/id", "the document id differs from its folder and file name", repairIdentity))
	}
	if sdd != nil && sdd.FD != sm.ref.FD {
		out = append(out, sm.issue("pair_identity", "/fd", "the SDD fd differs from its parent folder", repairIdentity))
	}
	if md.Path != sm.ref.ID()+".md" {
		out = append(out, sm.issue("pair_identity", "/markdown/path", "markdown.path must be <ID>.md of the document", repairIdentity))
	}
	dup := func(base string, ids []string) {
		seen := map[string]bool{}
		for i, x := range ids {
			if seen[x] {
				out = append(out, sm.issue("duplicate_id", fmt.Sprintf("%s/%d", base, i), "duplicate identifier in the list", "make the identifiers unique"))
			}
			seen[x] = true
		}
	}
	if fd != nil {
		ids := make([]string, len(fd.PlannedSDDs))
		for i, p := range fd.PlannedSDDs {
			ids[i] = p.ID
		}
		dup("/planned_sdds", ids)
		acc := make([]string, len(fd.Acceptance))
		for i, a := range fd.Acceptance {
			acc[i] = a.ID
		}
		dup("/acceptance", acc)
	} else {
		acc := make([]string, len(sdd.Acceptance))
		for i, a := range sdd.Acceptance {
			acc[i] = a.ID
		}
		dup("/acceptance", acc)
		cmds := make([]string, len(sdd.Verification.Commands))
		for i, c := range sdd.Verification.Commands {
			cmds[i] = c.ID
		}
		dup("/verification/commands", cmds)
		tests := make([]string, len(sdd.Verification.RequiredTests))
		for i, t := range sdd.Verification.RequiredTests {
			tests[i] = t.ID
		}
		dup("/verification/required_tests", tests)
		deps := make([]string, len(sdd.Dependencies))
		for i, d := range sdd.Dependencies {
			deps[i] = d.SDD
		}
		dup("/dependencies", deps)
		for i, d := range sdd.Dependencies {
			ptr := fmt.Sprintf("/dependencies/%d/sdd", i)
			switch {
			case vault.ValidateID(vault.DocSDD, d.SDD) != nil:
				out = append(out, sm.issue("dependency_invalid", ptr, "the dependency target is not an SDD id", "use an SDD-xxx identifier"))
			case d.SDD == sm.ref.SDD:
				out = append(out, sm.issue("dependency_invalid", ptr, "dependency_self: an SDD cannot depend on itself", "remove the dependency"))
			}
		}
	}
	seen := map[string]bool{}
	for i, g := range guidelines {
		ptr := fmt.Sprintf("/guidelines/%d/path", i)
		if seen[g.Path] {
			out = append(out, sm.issue("duplicate_id", ptr, "duplicate guideline path", "list each guideline once"))
		}
		seen[g.Path] = true
		if msg := guidelinePathProblem(g.Path); msg != "" {
			out = append(out, sm.issue("guideline_path", ptr, msg, "use a clean project-relative path under .forgia/"))
		} else if sm.checkRead != nil {
			if err := sm.checkRead(g.Path); err != nil {
				out = append(out, sm.issue("guideline_path", ptr, "the guideline path is not readable under the vault policy", "choose a readable guideline path"))
			}
		}
	}
	out = append(out, markerIssues(tree, sm.path)...)
	return out
}

// guidelinePathProblem returns a message when p is not an acceptable guideline
// or pin file path: under .forgia/, path.Clean equal, no "..", backslash or NUL,
// at most 512 bytes.
func guidelinePathProblem(p string) string {
	switch {
	case len(p) > 512:
		return "the path exceeds 512 bytes"
	case strings.ContainsAny(p, "\\\x00"):
		return "the path contains a backslash or NUL"
	case !strings.HasPrefix(p, vault.VaultDir+"/") || len(p) == len(vault.VaultDir)+1:
		return "the path must be under .forgia/"
	case path.Clean(p) != p:
		return "the path is not in clean form"
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "the path contains .."
		}
	}
	return ""
}

// markerIssues finds string values with a line (after left-trim) that starts
// with "<!-- forgia:" (rule marker_injection).
func markerIssues(tree *Value, jsonPath string) []Issue {
	var out []Issue
	var walk func(n *Value, ptr string)
	walk = func(n *Value, ptr string) {
		switch n.Kind {
		case KindObject:
			for _, m := range n.Members {
				walk(m.Val, ptr+"/"+pointerEscape(m.Key))
			}
		case KindArray:
			for i, it := range n.Items {
				walk(it, fmt.Sprintf("%s/%d", ptr, i))
			}
		case KindString:
			if hasMarkerLine(n.Str) {
				out = append(out, Issue{Rule: "marker_injection", Severity: SeverityError, Path: jsonPath, Pointer: ptr,
					Message: "a line starts with a Forgia marker comment", Repair: "remove the marker text from the value"})
			}
		}
	}
	walk(tree, "")
	return out
}
