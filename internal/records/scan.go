package records

import (
	"sort"
	"strconv"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/guardrails"
	"github.com/forgia-labs/forgia/internal/vault"
)

// freeText lists, per record kind, the JSON Pointer patterns of the free-text
// string values scanned for secrets. "*" matches one array index. Structural
// strings (ids, sdd/fd, paths, digests, enum values, times, commit, actor
// name) are never scanned: their own rules validate them. Artifact URIs are
// scanned (SDD-004 checkpoint C decision 1: a URI can carry a token).
var actorText = []string{"/actor/model", "/actor/harness", "/actor/session"}

var freeText = map[Kind][]string{
	KindAttempt: actorText,
	KindReport: append([]string{
		"/tests/*/command", "/tests/*/evidence", "/criteria/*/evidence",
		"/decisions/*/what", "/decisions/*/why",
		"/missing_evidence/*", "/deviations/*", "/problems/*",
		"/escalations/*/when", "/artifacts/*/description", "/artifacts/*/uri",
		"/environment/os", "/environment/arch",
		"/environment/toolchains/*/name", "/environment/toolchains/*/version",
	}, actorText...),
	KindReview: append([]string{
		"/criteria/*/evidence", "/tests_rerun/*/command", "/tests_rerun/*/evidence",
		"/findings/*/text", "/independence/statement",
	}, actorText...),
	KindDecision: append([]string{"/reason"}, actorText...),
	KindFinalization: append([]string{
		"/retrospective/worked", "/retrospective/didnt_work", "/retrospective/suggestions",
	}, actorText...),
	KindSteeringRecheck: append([]string{"/guides/*/checks/*/evidence"}, actorText...),
}

func matchPointer(pattern, ptr string) bool {
	p, q := strings.Split(pattern, "/"), strings.Split(ptr, "/")
	if len(p) != len(q) {
		return false
	}
	for i := range p {
		if p[i] == "*" {
			if _, err := strconv.Atoi(q[i]); err != nil {
				return false
			}
			continue
		}
		if p[i] != q[i] {
			return false
		}
	}
	return true
}

func escapePtr(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}

// ScanPayload runs guardrails.ScanText on the free-text string values of a
// payload tree (the JSON Pointer is the field name) and returns the pointers
// of the fields that hit, sorted. The text is never returned.
func ScanPayload(kind Kind, payload *contract.Value) []string {
	patterns := freeText[kind]
	var hits []string
	var walk func(n *contract.Value, ptr string)
	walk = func(n *contract.Value, ptr string) {
		switch n.Kind {
		case contract.KindObject:
			for _, m := range n.Members {
				walk(m.Val, ptr+"/"+escapePtr(m.Key))
			}
		case contract.KindArray:
			for i, it := range n.Items {
				walk(it, ptr+"/"+strconv.Itoa(i))
			}
		case contract.KindString:
			for _, p := range patterns {
				if matchPointer(p, ptr) {
					if len(guardrails.ScanText(ptr, n.Str)) > 0 {
						hits = append(hits, ptr)
					}
					return
				}
			}
		}
	}
	walk(payload, "")
	sort.Strings(hits)
	return hits
}

// scanError converts hits into the policy_denied error naming the fields. The
// message never contains the matched text.
func scanError(hits []string) error {
	if len(hits) == 0 {
		return nil
	}
	var is []contract.Issue
	for _, h := range hits {
		is = append(is, issue(RuleSecretDetected, "", h,
			"the free-text field "+h+" matches a secret pattern",
			"reference the evidence as an artifact (path or https uri with its sha256)"))
	}
	return &IssueError{Code: vault.CodePolicyDenied, Details: is}
}
