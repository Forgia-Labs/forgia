package records

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	forgia "github.com/forgia-labs/forgia"
)

type obj = map[string]any

func hex64(c byte) string { return strings.Repeat(string(c), 64) }

func list(items ...any) []any {
	if items == nil {
		return []any{}
	}
	return items
}

func testSchemas(t testing.TB) *Schemas {
	t.Helper()
	sc, err := NewSchemas(forgia.SchemasFS())
	if err != nil {
		t.Fatalf("NewSchemas: %v", err)
	}
	return sc
}

func mustMarshal(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func clone(v obj) obj {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out obj
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		panic(err)
	}
	return out
}

func actorObj(name string) obj { return obj{"kind": "agent", "name": name} }

func codeRev() obj {
	return obj{"vcs": "git", "commit": "0123abc", "dirty": false}
}

func reportPayload() obj {
	return obj{
		"attempt": "a-1", "contract_revision": hex64('a'), "actor": actorObj("builder"),
		"outcome": "delivered", "code_revision": codeRev(),
		"changes":          list(obj{"path": "internal/x/x.go", "change": "added", "sha256": hex64('b')}),
		"environment":      obj{"os": "darwin", "arch": "arm64", "toolchains": list(obj{"name": "go", "version": "1.25.14"})},
		"tests":            list(obj{"id": "T-1", "command": "go test ./...", "result": "pass", "evidence": "all green"}),
		"criteria":         list(obj{"id": "AC-1", "claim": "met", "evidence": "see tests"}),
		"decisions":        list(obj{"what": "used a map", "why": "simple"}),
		"missing_evidence": list(), "deviations": list(), "problems": list(),
		"escalations": list(obj{"when": "scope unclear", "route": "designer", "status": "resolved"}),
		"artifacts":   list(obj{"uri": "https://example.org/log.txt", "sha256": hex64('c'), "description": "log"}),
	}
}

func reviewPayload() obj {
	return obj{
		"attempt": "a-1", "round": 1, "actor": actorObj("reviewer"),
		"reviewed":     obj{"contract_revision": hex64('a'), "code_revision": codeRev(), "report_sha256": hex64('d')},
		"verdict":      "accept",
		"criteria":     list(obj{"id": "AC-1", "verdict": "met", "evidence": "checked"}),
		"tests_rerun":  list(obj{"id": "T-1", "command": "go test ./...", "result": "pass", "evidence": "re-ran"}),
		"findings":     list(obj{"severity": "note", "text": "fine", "path": "internal/x/x.go"}),
		"independence": obj{"statement": "I did not write or run the change."},
	}
}

func decisionPayload() obj {
	return obj{"attempt": "a-1", "decision": "accepted", "actor": actorObj("lead"), "human_approval": false,
		"reason": "", "reviewed_rounds": 1}
}

func finalizationPayload() obj {
	return obj{"attempt": "a-1", "decision_sha256": hex64('e'), "contract_revision": hex64('a'), "actor": actorObj("lead"),
		"retrospective": obj{"worked": "tests first", "didnt_work": "", "suggestions": ""}}
}

func attemptPayload() obj {
	return obj{"attempt": "a-1", "contract_revision": hex64('a'), "actor": actorObj("builder"),
		"bundle_sha256": hex64('f'), "supersedes": "a-0"}
}

func recheckPayload() obj {
	return obj{
		"attempt": "a-1", "actor": actorObj("reviewer"),
		"reviewed": obj{"contract_revision": hex64('a'), "code_revision": codeRev(), "report_sha256": hex64('d')},
		"guides": list(obj{"package": "pcb-example", "document": "cad-review-checklist",
			"path":   ".forgia/steering/pcb-example/1.1.0/guides/cad/review-checklist.md",
			"sha256": hex64('7'),
			"checks": list(obj{"id": "CHK-1", "result": "pass", "evidence": "checked the board"})}),
	}
}

func validPayload(k Kind) obj {
	switch k {
	case KindSteeringRecheck:
		return recheckPayload()
	case KindAttempt:
		return attemptPayload()
	case KindReport:
		return reportPayload()
	case KindReview:
		return reviewPayload()
	case KindDecision:
		return decisionPayload()
	}
	return finalizationPayload()
}

func validRecord(k Kind) obj {
	d := obj{"schema": k.Schema(), "fd": "FD-3fa2", "sdd": "SDD-001", "payload": validPayload(k),
		"recorded_at": "2026-12-05T10:00:00Z", "attestation": "recorded-claim"}
	switch k {
	case KindAttempt:
		d["sequence"] = 1
		d["consumed"] = obj{"contract_revision": hex64('a'), "fd_contract_revision": hex64('9'), "bundle_sha256": hex64('f'),
			"files": list(obj{"path": "bundle.json", "sha256": hex64('f')}, obj{"path": "contract/SDD-001.json", "sha256": hex64('a')})}
	case KindDecision:
		d["bindings"] = obj{"contract_revision": hex64('a'), "report_sha256": hex64('d'), "review_sha256": list(hex64('1')), "code_revision": codeRev()}
	case KindSteeringRecheck:
		d["sequence"] = 1
		d["bindings"] = obj{"artifacts": list(obj{"path": "build/board.zip", "sha256": hex64('5')})}
	}
	return clone(d)
}

func asIssueError(err error, target **IssueError) bool {
	for err != nil {
		if ie, ok := err.(*IssueError); ok {
			*target = ie
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func parseT(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}
