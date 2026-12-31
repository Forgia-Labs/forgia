package records

import (
	"encoding/json"
	"io/fs"
	"os"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
)

// path edit helpers over decoded documents (json.Number numbers)
func edit(t *testing.T, doc obj, ptr string, op string, val any) obj {
	t.Helper()
	d := clone(doc)
	toks := strings.Split(strings.TrimPrefix(ptr, "/"), "/")
	var cur any = d
	for i, tok := range toks {
		last := i == len(toks)-1
		switch c := cur.(type) {
		case obj:
			if last {
				switch op {
				case "del":
					delete(c, tok)
				default:
					c[tok] = val
				}
				return d
			}
			cur = c[tok]
		case []any:
			idx := 0
			for _, ch := range tok {
				idx = idx*10 + int(ch-'0')
			}
			if last {
				switch op {
				case "del":
					t.Fatalf("cannot delete array item %s", ptr)
				default:
					c[idx] = val
				}
				return d
			}
			cur = c[idx]
		default:
			t.Fatalf("bad pointer %s", ptr)
		}
	}
	return d
}

func TestSchemasCompileFromEmbeddedAndDisk(t *testing.T) {
	if _, err := NewSchemas(forgia.SchemasFS()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSchemas(os.DirFS("../../schemas/v1")); err != nil {
		t.Fatal(err)
	}
}

type schemaCase struct {
	name string
	doc  obj
	raw  string // when set, the raw document instead of doc
}

func validCases(t *testing.T, k Kind) []schemaCase {
	base := validRecord(k)
	cs := []schemaCase{{name: "base", doc: base}}
	add := func(name, ptr, op string, v any) {
		cs = append(cs, schemaCase{name: name, doc: edit(t, base, ptr, op, v)})
	}
	add("actor human", "/payload/actor/kind", "set", "human")
	add("actor service", "/payload/actor/kind", "set", "service")
	add("actor full", "/payload/actor", "set", obj{"kind": "agent", "name": "x", "model": "m", "harness": "h", "session": "s"})
	add("attempt id dotted", "/payload/attempt", "set", "a.1_b-2")
	add("attempt id 64", "/payload/attempt", "set", "a"+strings.Repeat("b", 63))
	add("other fd", "/fd", "set", "FD-0123456789")
	add("other sdd", "/sdd", "set", "SDD-Ab1")
	add("recorded_at other", "/recorded_at", "set", "2030-01-01T23:59:59Z")
	switch k {
	case KindAttempt:
		add("no optional", "/payload/supersedes", "del", nil)
		add("no bundle", "/payload/bundle_sha256", "del", nil)
		add("sequence large", "/sequence", "set", 1000000)
		add("empty files", "/consumed/files", "set", list())
	case KindReport:
		add("failed", "/payload/outcome", "set", "failed")
		add("blocked", "/payload/outcome", "set", "blocked")
		add("vcs none", "/payload/code_revision", "set", obj{"vcs": "none", "commit": "", "dirty": true})
		add("long commit", "/payload/code_revision/commit", "set", strings.Repeat("a", 64))
		add("artifact path", "/payload/artifacts/0", "set", obj{"path": ".forgia/x.log", "sha256": hex64('c'), "description": "d"})
		add("deleted change", "/payload/changes/0", "set", obj{"path": "a.go", "change": "deleted"})
		add("empty arrays", "/payload/tests", "set", list())
		add("not-run", "/payload/tests/0/result", "set", "not-run")
		add("human route", "/payload/escalations/0/route", "set", "human")
	case KindReview:
		add("changes-required", "/payload/verdict", "set", "changes-required")
		add("reject", "/payload/verdict", "set", "reject")
		add("round 99", "/payload/round", "set", 99)
		add("finding no path", "/payload/findings/0", "set", obj{"severity": "blocker", "text": "t"})
		add("empty lists", "/payload/findings", "set", list())
		add("statement 2048", "/payload/independence/statement", "set", strings.Repeat("s", 2048))
	case KindDecision:
		add("rejected", "/payload/decision", "set", "rejected")
		add("approval true", "/payload/human_approval", "set", true)
		add("reason", "/payload/reason", "set", "because")
		add("rounds 99", "/payload/reviewed_rounds", "set", 99)
		add("no report binding", "/bindings/report_sha256", "del", nil)
		add("no code binding", "/bindings/code_revision", "del", nil)
	case KindFinalization:
		add("all parts", "/payload/retrospective", "set", obj{"worked": "a", "didnt_work": "b", "suggestions": "c"})
		add("text 8192", "/payload/retrospective/worked", "set", strings.Repeat("w", 8192))
		add("empty parts", "/payload/retrospective", "set", obj{"worked": "", "didnt_work": "", "suggestions": ""})
	case KindSteeringRecheck:
		add("sequence 99", "/sequence", "set", 99)
		add("fail", "/payload/guides/0/checks/0/result", "set", "fail")
		add("not-run", "/payload/guides/0/checks/0/result", "set", "not-run")
		add("vcs none", "/payload/reviewed/code_revision", "set", obj{"vcs": "none", "commit": "", "dirty": true})
		add("two checks", "/payload/guides/0/checks", "set", list(
			obj{"id": "CHK-1", "result": "pass", "evidence": "a"}, obj{"id": "CHK-2", "result": "fail", "evidence": "b"}))
		add("two artifacts", "/bindings/artifacts", "set", list(
			obj{"path": "a.bin", "sha256": hex64('1')}, obj{"path": "b.bin", "sha256": hex64('2')}))
		add("evidence 8192", "/payload/guides/0/checks/0/evidence", "set", strings.Repeat("e", 8192))
	}
	return cs
}

func invalidCases(t *testing.T, k Kind) []schemaCase {
	base := validRecord(k)
	var cs []schemaCase
	add := func(name, ptr, op string, v any) {
		cs = append(cs, schemaCase{name: name, doc: edit(t, base, ptr, op, v)})
	}
	for _, key := range []string{"schema", "fd", "sdd", "payload", "recorded_at", "attestation"} {
		add("missing "+key, "/"+key, "del", nil)
	}
	add("wrong schema", "/schema", "set", "forgia.other/v1")
	add("wrong schema version", "/schema", "set", strings.TrimSuffix(k.Schema(), "v1")+"v2")
	add("fd shape", "/fd", "set", "fd-1")
	add("fd too long", "/fd", "set", "FD-12345678901")
	add("sdd shape", "/sdd", "set", "SDD-")
	add("time offset", "/recorded_at", "set", "2026-12-05T10:00:00+00:00")
	add("time space", "/recorded_at", "set", "2026-12-05 10:00:00Z")
	add("time fraction", "/recorded_at", "set", "2026-12-05T10:00:00.5Z")
	add("time lower z", "/recorded_at", "set", "2026-12-05T10:00:00z")
	add("attestation", "/attestation", "set", "verified")
	add("root extra", "/extra", "set", "x")
	add("payload extra", "/payload/extra", "set", "x")
	add("payload not object", "/payload", "set", "x")
	add("payload array", "/payload", "set", list())
	add("actor kind", "/payload/actor/kind", "set", "robot")
	add("actor no name", "/payload/actor/name", "del", nil)
	add("actor leading space", "/payload/actor/name", "set", " x")
	add("actor trailing space", "/payload/actor/name", "set", "x ")
	add("actor control", "/payload/actor/name", "set", "a\u0001b")
	add("actor extra", "/payload/actor/extra", "set", "x")
	add("actor model empty", "/payload/actor/model", "set", "")
	add("attempt id upper", "/payload/attempt", "set", "A-1")
	add("attempt id leading dot", "/payload/attempt", "set", ".a")
	add("attempt id 65", "/payload/attempt", "set", "a"+strings.Repeat("b", 64))
	add("attempt id empty", "/payload/attempt", "set", "")
	add("attempt id slash", "/payload/attempt", "set", "a/b")
	add("attempt not string", "/payload/attempt", "set", 1)
	// every required payload field, deleted
	payload := validPayload(k)
	var keys []string
	for key := range payload {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	optional := map[string]bool{"bundle_sha256": true, "supersedes": true}
	for _, key := range keys {
		if k == KindAttempt && optional[key] {
			continue
		}
		add("payload missing "+key, "/payload/"+key, "del", nil)
	}
	switch k {
	case KindAttempt:
		add("rev short", "/payload/contract_revision", "set", "abc")
		add("rev upper", "/payload/contract_revision", "set", strings.ToUpper(hex64('a')))
		add("bundle short", "/payload/bundle_sha256", "set", "abc")
		add("supersedes bad", "/payload/supersedes", "set", "A")
		add("sequence 0", "/sequence", "set", 0)
		add("sequence over", "/sequence", "set", 1000001)
		add("sequence float", "/sequence", "set", 1.5)
		add("sequence missing", "/sequence", "del", nil)
		add("consumed missing", "/consumed", "del", nil)
		add("consumed extra", "/consumed/extra", "set", 1)
		add("consumed file bad", "/consumed/files/0/sha256", "set", "x")
		add("consumed files 501", "/consumed/files", "set", func() []any {
			a := make([]any, 501)
			for i := range a {
				a[i] = obj{"path": "p", "sha256": hex64('a')}
			}
			return a
		}())
	case KindReport:
		add("outcome", "/payload/outcome", "set", "done")
		add("vcs", "/payload/code_revision/vcs", "set", "hg")
		add("commit short", "/payload/code_revision/commit", "set", "abc12")
		add("commit upper", "/payload/code_revision/commit", "set", "ABCDEF1")
		add("commit empty with git", "/payload/code_revision/commit", "set", "")
		add("none with commit", "/payload/code_revision", "set", obj{"vcs": "none", "commit": "abcdef1", "dirty": false})
		add("dirty string", "/payload/code_revision/dirty", "set", "no")
		add("change kind", "/payload/changes/0/change", "set", "renamed")
		add("change path empty", "/payload/changes/0/path", "set", "")
		add("change path 1025", "/payload/changes/0/path", "set", strings.Repeat("p", 1025))
		add("test result", "/payload/tests/0/result", "set", "skipped")
		add("test evidence empty", "/payload/tests/0/evidence", "set", "")
		add("test id bad", "/payload/tests/0/id", "set", "-x")
		add("claim", "/payload/criteria/0/claim", "set", "maybe")
		add("route", "/payload/escalations/0/route", "set", "boss")
		add("esc status", "/payload/escalations/0/status", "set", "open")
		add("artifact both", "/payload/artifacts/0/path", "set", "a.log")
		add("artifact neither", "/payload/artifacts/0", "set", obj{"sha256": hex64('c'), "description": "d"})
		add("artifact no sha", "/payload/artifacts/0/sha256", "del", nil)
		add("artifact uri 2049", "/payload/artifacts/0/uri", "set", "https://e.org/"+strings.Repeat("a", 2040))
		add("text 8193", "/payload/problems", "set", list(strings.Repeat("p", 8193)))
		add("items 501", "/payload/problems", "set", func() []any {
			a := make([]any, 501)
			for i := range a {
				a[i] = "p"
			}
			return a
		}())
		add("env os empty", "/payload/environment/os", "set", "")
		add("toolchain extra", "/payload/environment/toolchains/0/x", "set", 1)
	case KindReview:
		add("round 0", "/payload/round", "set", 0)
		add("round 100", "/payload/round", "set", 100)
		add("round float", "/payload/round", "set", 1.5)
		add("round string", "/payload/round", "set", "1")
		add("verdict", "/payload/verdict", "set", "maybe")
		add("reviewed missing", "/payload/reviewed/report_sha256", "del", nil)
		add("reviewed code", "/payload/reviewed/code_revision/vcs", "set", "x")
		add("criterion verdict", "/payload/criteria/0/verdict", "set", "ok")
		add("criterion id", "/payload/criteria/0/id", "set", "")
		add("rerun result", "/payload/tests_rerun/0/result", "set", "x")
		add("severity", "/payload/findings/0/severity", "set", "fatal")
		add("finding no text", "/payload/findings/0/text", "del", nil)
		add("finding path empty", "/payload/findings/0/path", "set", "")
		add("statement empty", "/payload/independence/statement", "set", "")
		add("statement blank", "/payload/independence/statement", "set", "   ")
		add("statement 2049", "/payload/independence/statement", "set", strings.Repeat("s", 2049))
		add("independence extra", "/payload/independence/x", "set", "x")
	case KindDecision:
		add("decision value", "/payload/decision", "set", "maybe")
		add("approval string", "/payload/human_approval", "set", "yes")
		add("rounds negative", "/payload/reviewed_rounds", "set", -1)
		add("rounds 100", "/payload/reviewed_rounds", "set", 100)
		add("rounds float", "/payload/reviewed_rounds", "set", 0.5)
		add("reason 8193", "/payload/reason", "set", strings.Repeat("r", 8193))
		add("bindings missing", "/bindings", "del", nil)
		add("bindings no contract", "/bindings/contract_revision", "del", nil)
		add("bindings no reviews", "/bindings/review_sha256", "del", nil)
		add("bindings bad review", "/bindings/review_sha256/0", "set", "x")
		add("bindings extra", "/bindings/extra", "set", 1)
		add("bindings 100 reviews", "/bindings/review_sha256", "set", func() []any {
			a := make([]any, 100)
			for i := range a {
				a[i] = hex64('1')
			}
			return a
		}())
	case KindFinalization:
		add("decision sha", "/payload/decision_sha256", "set", "abc")
		add("retro missing part", "/payload/retrospective/worked", "del", nil)
		add("retro extra", "/payload/retrospective/x", "set", "x")
		add("retro 8193", "/payload/retrospective/suggestions", "set", strings.Repeat("s", 8193))
		add("retro number", "/payload/retrospective/worked", "set", 1)
	case KindSteeringRecheck:
		add("sequence 0", "/sequence", "set", 0)
		add("sequence 100", "/sequence", "set", 100)
		add("sequence float", "/sequence", "set", 1.5)
		add("sequence missing", "/sequence", "del", nil)
		add("bindings missing", "/bindings", "del", nil)
		add("bindings extra", "/bindings/extra", "set", 1)
		add("bindings empty", "/bindings/artifacts", "set", list())
		add("bindings bad sha", "/bindings/artifacts/0/sha256", "set", "x")
		add("bindings artifact extra", "/bindings/artifacts/0/description", "set", "d")
		add("payload sequence", "/payload/sequence", "set", 1)
		add("payload bindings", "/payload/bindings", "set", obj{"artifacts": list()})
		add("guide ref", "/payload/guides/0/ref", "set", "steering:pcb-example@1.1.0#cad-review-checklist")
		add("guides empty", "/payload/guides", "set", list())
		add("guide no package", "/payload/guides/0/package", "del", nil)
		add("guide no document", "/payload/guides/0/document", "del", nil)
		add("guide package upper", "/payload/guides/0/package", "set", "PCB")
		add("guide document slash", "/payload/guides/0/document", "set", "a/b")
		add("guide path empty", "/payload/guides/0/path", "set", "")
		add("guide path 1025", "/payload/guides/0/path", "set", strings.Repeat("p", 1025))
		add("guide sha short", "/payload/guides/0/sha256", "set", "abc")
		add("checks empty", "/payload/guides/0/checks", "set", list())
		add("check result", "/payload/guides/0/checks/0/result", "set", "skipped")
		add("check evidence empty", "/payload/guides/0/checks/0/evidence", "set", "")
		add("check evidence 8193", "/payload/guides/0/checks/0/evidence", "set", strings.Repeat("e", 8193))
		add("check id bad", "/payload/guides/0/checks/0/id", "set", "-x")
		add("check extra", "/payload/guides/0/checks/0/command", "set", "go test")
		add("reviewed missing", "/payload/reviewed/report_sha256", "del", nil)
		add("reviewed code", "/payload/reviewed/code_revision/vcs", "set", "x")
		add("reviewed extra", "/payload/reviewed/round", "set", 1)
		add("guides 501", "/payload/guides", "set", func() []any {
			a := make([]any, 501)
			for i := range a {
				a[i] = recheckPayload()["guides"].([]any)[0]
			}
			return a
		}())
	}
	return cs
}

func caseBytes(t *testing.T, c schemaCase) []byte {
	if c.raw != "" {
		return []byte(c.raw)
	}
	return mustMarshal(t, c.doc)
}

func TestRecordSchemasValidAndInvalid(t *testing.T) {
	sc := testSchemas(t)
	total := 0
	for _, k := range Kinds {
		valid, invalid := validCases(t, k), invalidCases(t, k)
		if len(valid) < 8 || len(invalid) < 20 {
			t.Fatalf("%s: only %d valid and %d invalid cases", k, len(valid), len(invalid))
		}
		for _, c := range valid {
			total++
			if is := sc.ValidateRecord(k, caseBytes(t, c)); len(is) != 0 {
				t.Errorf("%s valid %q rejected: %+v", k, c.name, is)
			}
		}
		for _, c := range invalid {
			total++
			if is := sc.ValidateRecord(k, caseBytes(t, c)); len(is) == 0 {
				t.Errorf("%s invalid %q accepted", k, c.name)
			}
		}
	}
	if total < 100 {
		t.Fatalf("only %d cases", total)
	}
}

func TestPayloadSchemaPointersAreRelative(t *testing.T) {
	sc := testSchemas(t)
	for _, k := range Kinds {
		p := validPayload(k)
		tree, err := contract.ParseStrict(mustMarshal(t, p))
		if err != nil {
			t.Fatal(err)
		}
		if is := sc.ValidatePayload(k, tree); len(is) != 0 {
			t.Fatalf("%s: %+v", k, is)
		}
		p["extra"] = 1
		tree, _ = contract.ParseStrict(mustMarshal(t, p))
		is := sc.ValidatePayload(k, tree)
		if len(is) == 0 || strings.HasPrefix(is[0].Pointer, "/payload") {
			t.Errorf("%s: payload pointers must be relative: %+v", k, is)
		}
	}
}

func TestRecordRoundTripCanonical(t *testing.T) {
	sc := testSchemas(t)
	for _, k := range Kinds {
		raw := mustMarshal(t, validRecord(k))
		c, err := contract.Canonical(raw)
		if err != nil {
			t.Fatal(err)
		}
		if is := sc.ValidateRecord(k, c); len(is) != 0 {
			t.Errorf("%s canonical form rejected: %+v", k, is)
		}
	}
}

func TestStringTooLongAndBadJSON(t *testing.T) {
	sc := testSchemas(t)
	// 2731 runes of 3 bytes: within the rune limit, above the byte limit
	long := strings.Repeat("€", 2731)
	d := edit(t, validRecord(KindDecision), "/payload/reason", "set", long)
	is := sc.ValidateRecord(KindDecision, mustMarshal(t, d))
	found := false
	for _, i := range is {
		if i.Rule == RuleStringTooLong && i.Pointer == "/payload/reason" {
			found = true
		}
	}
	if !found {
		t.Errorf("want string_too_long, got %+v", is)
	}
	for name, raw := range map[string]string{
		"empty": "", "array": "[]", "trailing": `{"a":1} x`, "dup": `{"a":1,"a":2}`, "float": `{"a":1.0}`,
		"bom": "\xef\xbb\xbf{}", "huge": strings.Repeat(" ", MaxRecordBytes+1) + "{}",
	} {
		is := sc.ValidateRecord(KindAttempt, []byte(raw))
		if len(is) != 1 || (is[0].Rule != "json_invalid" && is[0].Rule != RuleDocumentTooLarge) {
			t.Errorf("%s: %+v", name, is)
		}
	}
	// a float inside a payload is rejected by the strict parser
	raw := strings.Replace(string(mustMarshal(t, validRecord(KindReview))), `"round":1`, `"round":1.0`, 1)
	if is := sc.ValidateRecord(KindReview, []byte(raw)); len(is) != 1 || is[0].Rule != "json_invalid" {
		t.Errorf("float: %+v", is)
	}
	// unsupported schema value
	d = edit(t, validRecord(KindReview), "/schema", "set", "forgia.decision/v1")
	if is := sc.ValidateRecord(KindReview, mustMarshal(t, d)); len(is) != 1 || is[0].Rule != "unsupported_format" {
		t.Errorf("schema mismatch: %+v", is)
	}
	if is := sc.ValidateRecord(Kind("nope"), []byte(`{}`)); len(is) != 1 || is[0].Rule != "unsupported_format" {
		t.Errorf("unknown kind: %+v", is)
	}
}

func TestPayloadErrorShape(t *testing.T) {
	sc := testSchemas(t)
	p := reportPayload()
	p["outcome"], p["attempt"], p["contract_revision"], p["problems"] = "x", "X", "y", "z"
	_, _, err := sc.parsePayload(KindReport, mustMarshal(t, p))
	var ie *IssueError
	if !asIssueError(err, &ie) || ie.Code != "invalid_input" {
		t.Fatalf("want invalid_input, got %v", err)
	}
	if !strings.Contains(err.Error(), "invalid_input") || !strings.Contains(ie.Details[0].Message, "(+") {
		t.Errorf("message must name three pointers and the rest: %v", ie.Details[0].Message)
	}
	if _, _, err := sc.parsePayload(KindReport, []byte(`{"a":`)); err == nil {
		t.Error("broken JSON accepted")
	}
	if _, _, err := sc.parsePayload(KindReport, mustMarshal(t, reportPayload())); err != nil {
		t.Errorf("valid payload: %v", err)
	}
}

var _ = json.Number("")

func TestNewSchemasFailClosed(t *testing.T) {
	disk := os.DirFS("../../schemas/v1")
	copyAll := func(skip string, repl map[string]string) fstest.MapFS {
		m := fstest.MapFS{}
		ents, _ := os.ReadDir("../../schemas/v1")
		for _, e := range ents {
			if e.Name() == skip {
				continue
			}
			b, _ := fs.ReadFile(disk, e.Name())
			if r, ok := repl[e.Name()]; ok {
				b = []byte(r)
			}
			m[e.Name()] = &fstest.MapFile{Data: b}
		}
		return m
	}
	if _, err := NewSchemas(copyAll("review.schema.json", nil)); err == nil {
		t.Error("missing review schema accepted")
	}
	if _, err := NewSchemas(copyAll("", map[string]string{"review.schema.json": `{"$id":"https://example.org/x.json"}`})); err == nil {
		t.Error("foreign $id accepted")
	}
	if _, err := NewSchemas(copyAll("", map[string]string{"review.schema.json": `{"title":"x"}`})); err == nil {
		t.Error("missing $id accepted")
	}
	if _, err := NewSchemas(copyAll("", map[string]string{"review.schema.json": `{"a":1,"a":2}`})); err == nil {
		t.Error("duplicate keys accepted")
	}
	if _, err := NewSchemas(copyAll("", map[string]string{"review.schema.json": `{"$id":"` + contract.SchemaIDPrefix + `review.schema.json","$ref":"https://example.org/remote.json"}`})); err == nil {
		t.Error("a remote reference must fail offline")
	}
	if _, err := NewSchemas(copyAll("common.schema.json", nil)); err == nil {
		t.Error("missing common schema (actor $ref) accepted")
	}
	bad := copyAll("", map[string]string{"review.schema.json": `{"$id":"` + contract.SchemaIDPrefix + `review.schema.json","type":"object"}`})
	if _, err := NewSchemas(bad); err == nil {
		t.Error("a review schema without the payload definition accepted")
	}
}

func TestMappingTruncatesAndBoundsMessages(t *testing.T) {
	sc := testSchemas(t)
	// more than MaxIssues leaves
	p := reportPayload()
	var bad []any
	for i := 0; i < 80; i++ {
		bad = append(bad, obj{"id": "-", "claim": "x", "evidence": ""})
	}
	p["criteria"] = bad
	tr := tree(t, p)
	is := sc.ValidatePayload(KindReport, tr)
	if len(is) != contract.MaxIssues || is[len(is)-1].Rule != "schema_truncated" {
		t.Fatalf("%d issues, last %+v", len(is), is[len(is)-1])
	}
	// a client-controlled member name never makes a message unbounded
	long := strings.Repeat("k", 5000)
	d := validPayload(KindDecision)
	d[long] = 1
	is = sc.ValidatePayload(KindDecision, tree(t, d))
	for _, x := range is {
		if len(x.Message) > maxMessageBytes+3 {
			t.Errorf("message of %d bytes", len(x.Message))
		}
	}
	if is := sc.ValidatePayload(Kind("nope"), tr); len(is) != 1 || is[0].Rule != "unsupported_format" {
		t.Errorf("%+v", is)
	}
	if payloadError(nil) != nil {
		t.Error("no issues, no error")
	}
	_, _, err := sc.parsePayload(KindReport, []byte(strings.Repeat(" ", MaxRecordBytes+1)+"{}"))
	if err == nil || !strings.Contains(err.Error(), RuleDocumentTooLarge) {
		t.Errorf("%v", err)
	}
}
