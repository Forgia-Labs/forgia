package records

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

const tokenSK = "sk-" + "abcdefghijklmnopqrstuvwx" // 3 + 24 alphanumerics

func tree(t testing.TB, v obj) *contract.Value {
	t.Helper()
	tr, err := contract.ParseStrict(mustMarshal(t, v))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestScanPayloadNestedArrayNamesPointer(t *testing.T) {
	p := reportPayload()
	p["tests"] = list(obj{"id": "T-1", "command": "go test", "result": "pass", "evidence": "ok"},
		obj{"id": "T-2", "command": "go test", "result": "fail", "evidence": "key " + tokenSK + " leaked"})
	hits := ScanPayload(KindReport, tree(t, p))
	if len(hits) != 1 || hits[0] != "/tests/1/evidence" {
		t.Fatalf("hits %v", hits)
	}
	err := scanError(hits)
	var ie *IssueError
	if !asIssueError(err, &ie) || ie.Code != vault.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %v", err)
	}
	if strings.Contains(err.Error(), tokenSK) || !strings.Contains(ie.Details[0].Message, "/tests/1/evidence") {
		t.Errorf("message must name the field and never echo the text: %v", ie.Details[0].Message)
	}
	if scanError(nil) != nil {
		t.Error("no hits is no error")
	}
}

func TestScanPayloadCleanEvidencePasses(t *testing.T) {
	for _, k := range Kinds {
		if hits := ScanPayload(k, tree(t, validPayload(k))); len(hits) != 0 {
			t.Errorf("%s: clean payload hit %v", k, hits)
		}
	}
}

// Every free-text field of every kind is scanned; structural strings are not.
func TestScanPayloadFieldCoverage(t *testing.T) {
	cases := []struct {
		kind Kind
		ptr  string
	}{
		{KindAttempt, "/payload/actor/model"}, {KindAttempt, "/payload/actor/harness"}, {KindAttempt, "/payload/actor/session"},
		{KindReport, "/payload/tests/0/command"}, {KindReport, "/payload/tests/0/evidence"}, {KindReport, "/payload/criteria/0/evidence"},
		{KindReport, "/payload/decisions/0/what"}, {KindReport, "/payload/decisions/0/why"},
		{KindReport, "/payload/escalations/0/when"}, {KindReport, "/payload/artifacts/0/description"}, {KindReport, "/payload/artifacts/0/uri"},
		{KindReport, "/payload/environment/os"}, {KindReport, "/payload/environment/arch"},
		{KindReport, "/payload/environment/toolchains/0/name"}, {KindReport, "/payload/environment/toolchains/0/version"},
		{KindReview, "/payload/criteria/0/evidence"}, {KindReview, "/payload/tests_rerun/0/command"},
		{KindReview, "/payload/tests_rerun/0/evidence"}, {KindReview, "/payload/findings/0/text"},
		{KindReview, "/payload/independence/statement"},
		{KindDecision, "/payload/reason"},
		{KindFinalization, "/payload/retrospective/worked"}, {KindFinalization, "/payload/retrospective/didnt_work"},
		{KindFinalization, "/payload/retrospective/suggestions"},
		{KindSteeringRecheck, "/payload/guides/0/checks/0/evidence"},
		{KindSteeringRecheck, "/payload/actor/model"}, {KindSteeringRecheck, "/payload/actor/harness"}, {KindSteeringRecheck, "/payload/actor/session"},
	}
	for _, c := range cases {
		doc := edit(t, obj{"payload": validPayload(c.kind)}, c.ptr, "set", "use "+tokenSK+" now")
		if c.kind == KindAttempt {
			doc = edit(t, obj{"payload": validPayload(c.kind)}, c.ptr, "set", tokenSK)
		}
		hits := ScanPayload(c.kind, tree(t, doc["payload"].(obj)))
		want := strings.TrimPrefix(c.ptr, "/payload")
		if len(hits) != 1 || hits[0] != want {
			t.Errorf("%s %s: hits %v", c.kind, c.ptr, hits)
		}
	}
	// array items of the free-text lists
	for _, f := range []string{"missing_evidence", "deviations", "problems"} {
		p := reportPayload()
		p[f] = list("note " + tokenSK)
		if hits := ScanPayload(KindReport, tree(t, p)); len(hits) != 1 || hits[0] != "/"+f+"/0" {
			t.Errorf("%s: %v", f, hits)
		}
	}
}

// A token inside a longer identifier in a structural field is accepted; the
// same token standalone in evidence is denied.
func TestScanFalsePositivesStructuralFields(t *testing.T) {
	glued := "x" + tokenSK
	p := reportPayload()
	p["attempt"] = "a-" + strings.ToLower(tokenSK) // sk- plus 24 alnum inside a longer id
	p["changes"] = list(obj{"path": "internal/" + tokenSK + "/x.go", "change": "added", "sha256": hex64('b')})
	p["artifacts"] = list(obj{"uri": "https://example.org/x" + tokenSK, "sha256": hex64('c'), "description": "log"})
	p["code_revision"] = obj{"vcs": "git", "commit": "abcdef1", "dirty": false}
	p["actor"] = actorObj("name-" + tokenSK)
	if hits := ScanPayload(KindReport, tree(t, p)); len(hits) != 0 {
		t.Errorf("structural fields scanned: %v", hits)
	}
	// glued in free text is the accepted miss (token boundary rule)
	p["problems"] = list("token_" + tokenSK + " and " + glued)
	if hits := ScanPayload(KindReport, tree(t, p)); len(hits) != 0 {
		t.Errorf("a secret glued to a word character is the documented miss: %v", hits)
	}
	p["problems"] = list("token " + tokenSK)
	if hits := ScanPayload(KindReport, tree(t, p)); len(hits) != 1 {
		t.Errorf("standalone token must hit: %v", hits)
	}
}

// Binding decision 1 of the checkpoint A/B acceptance: an artifact uri is
// scanned; a token as its own path segment or query value is secret_detected.
func TestScanArtifactURI(t *testing.T) {
	for _, u := range []string{"https://example.org/" + tokenSK, "https://example.org/a?key=" + tokenSK, "https://example.org/a#" + tokenSK} {
		p := reportPayload()
		p["artifacts"] = list(obj{"uri": u, "sha256": hex64('c'), "description": "log"})
		hits := ScanPayload(KindReport, tree(t, p))
		if len(hits) != 1 || hits[0] != "/artifacts/0/uri" {
			t.Errorf("%q: hits %v", u, hits)
		}
		err := scanError(hits)
		var ie *IssueError
		if !asIssueError(err, &ie) || ie.Details[0].Rule != RuleSecretDetected || ie.Code != vault.CodePolicyDenied {
			t.Errorf("%q: %v", u, err)
		}
		if strings.Contains(err.Error(), tokenSK) {
			t.Error("the uri must not be echoed")
		}
	}
	p := reportPayload()
	p["artifacts"] = list(obj{"uri": "https://example.org/log.txt?run=42", "sha256": hex64('c'), "description": "log"})
	if hits := ScanPayload(KindReport, tree(t, p)); len(hits) != 0 {
		t.Errorf("clean uri hit %v", hits)
	}
}

func TestMatchPointer(t *testing.T) {
	for _, c := range []struct {
		p, q string
		ok   bool
	}{
		{"/a/*/b", "/a/0/b", true}, {"/a/*/b", "/a/x/b", false}, {"/a/*", "/a/12", true}, {"/a/*", "/a/1/2", false}, {"/a", "/b", false},
	} {
		if matchPointer(c.p, c.q) != c.ok {
			t.Errorf("%s vs %s", c.p, c.q)
		}
	}
}

func TestCleanRelAgreesWithStoreRule(t *testing.T) {
	s, _ := testStore(t)
	var paths []string
	paths = append(paths, "", ".", "..", "a", "a/b", "a/../b", "/abs", "a//b", "a/./b", "./a", "a/", "a\\b", "a\x00b",
		"héllo/ü.txt", "dir/with space/f", ".hidden/x", "a/b/c/d/e/f", "../x", "x/..", "a/b/.", "-x", "a b", "日本語/ファイル",
		"a/b..c", "...", "a/...", "@x", "x:y", "a?b", "a*b", "tab\there", "nl\nx", "COM1", "a/ ", " a", "a ", ".forgia/x", "a.b/c.d")
	for i := 0; i < 8; i++ {
		paths = append(paths, strings.Repeat("seg/", i)+"file.go")
	}
	if len(paths) < 40 {
		t.Fatalf("only %d paths", len(paths))
	}
	for _, p := range paths {
		got := CleanRel(p) == nil
		err := s.CheckRead(p)
		storeOK := vault.CodeOf(err) != vault.CodeInvalidInput || err == nil
		if err == nil {
			storeOK = true
		}
		if got != storeOK {
			t.Errorf("%q: CleanRel ok=%v, store ok=%v (%v)", p, got, storeOK, err)
		}
	}
	if CleanRel(strings.Repeat("a", 1024)) != nil || CleanRel(strings.Repeat("a", 1025)) == nil {
		t.Error("the 1024 byte bound")
	}
}

func TestCheckURI(t *testing.T) {
	ok := []string{"https://example.org/x", "https://example.org:8443/a?b=c#d", "https://a.b"}
	bad := []string{"http://example.org/x", "file:///etc/passwd", "javascript:alert(1)", "https://user@example.org/x",
		"https://user:pw@example.org/x", "https:///path", "https://", "example.org/x", "", "ftp://x.y/z", "HTTP://x.y",
		"https://example.org/" + strings.Repeat("a", 2049), "%zz", "https://exa mple.org"}
	for _, u := range ok {
		if err := CheckURI(u); err != nil {
			t.Errorf("%q rejected: %v", u, err)
		}
	}
	for _, u := range bad {
		if err := CheckURI(u); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if err := CheckURI("https://e.org/" + strings.Repeat("a", 2034)); err != nil {
		t.Errorf("2048 bytes: %v", err)
	}
}

func TestCheckPayloadRefs(t *testing.T) {
	s, root := testStore(t)
	ctx := context.Background()
	writeFile(t, root, "out/log.txt", "hello\n")
	good := vault.Revision([]byte("hello\n"))
	base := func() obj {
		p := reportPayload()
		p["changes"] = list(obj{"path": "internal/x/x.go", "change": "added"})
		p["artifacts"] = list(obj{"path": "out/log.txt", "sha256": good, "description": "log"},
			obj{"uri": "https://example.org/x", "sha256": hex64('9'), "description": "unverified claim"})
		return p
	}
	if err := checkPayloadRefs(ctx, s, tree(t, base())); err != nil {
		t.Fatalf("clean: %v", err)
	}
	expect := func(name string, p obj, code vault.ErrorCode, rule string) {
		t.Helper()
		err := checkPayloadRefs(ctx, s, tree(t, p))
		var ie *IssueError
		if !asIssueError(err, &ie) || ie.Code != code || ie.Details[0].Rule != rule {
			t.Errorf("%s: want %s/%s, got %v", name, code, rule, err)
		}
	}
	p := base()
	p["artifacts"].([]any)[0].(obj)["sha256"] = hex64('0')
	expect("digest mismatch", p, vault.CodeInvalidInput, RuleArtifactDigest)
	p = base()
	p["artifacts"].([]any)[0].(obj)["path"] = "out/missing.txt"
	expect("missing artifact", p, vault.CodeInvalidInput, RuleArtifactDigest)
	p = base()
	p["artifacts"].([]any)[1].(obj)["uri"] = "http://example.org/x"
	expect("http", p, vault.CodeInvalidInput, RuleURIScheme)
	p = base()
	p["changes"] = list(obj{"path": "../escape", "change": "added"})
	expect("traversal", p, vault.CodeInvalidInput, RulePathInvalid)
	p = base()
	p["changes"] = list(obj{"path": "a\\b", "change": "added"})
	expect("backslash", p, vault.CodeInvalidInput, RulePathInvalid)
	p = base()
	p["findings"] = nil
	r := reviewPayload()
	r["findings"] = list(obj{"severity": "note", "text": "t", "path": strings.Repeat("p", 1025)})
	if err := checkPayloadRefs(ctx, s, tree(t, r)); err == nil {
		t.Error("1025 byte finding path accepted")
	}
	// denied for read
	setReadDeny(t, root, "secrets/**")
	p = base()
	p["changes"] = list(obj{"path": "secrets/key.txt", "change": "added"})
	expect("denied change path", p, vault.CodePolicyDenied, "policy_denied")
	r = reviewPayload()
	r["findings"] = list(obj{"severity": "note", "text": "t", "path": "secrets/key.txt"})
	err := checkPayloadRefs(ctx, s, tree(t, r))
	if vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Errorf("denied finding path: %v", err)
	}
	p = base()
	p["artifacts"] = list(obj{"path": "secrets/key.txt", "sha256": hex64('0'), "description": "d"})
	expect("denied artifact path", p, vault.CodePolicyDenied, "policy_denied")
	// a uri digest is a claim: not verified
	p = base()
	p["artifacts"] = list(obj{"uri": "https://example.org/y", "sha256": hex64('7'), "description": "d"})
	if err := checkPayloadRefs(ctx, s, tree(t, p)); err != nil {
		t.Errorf("uri digest must be a claim: %v", err)
	}
	_ = fmt.Sprint
}

func TestIDsAndFiles(t *testing.T) {
	for _, id := range []string{"a", "a-1", "a.b_c", "0x", strings.Repeat("a", 64)} {
		if err := ValidateAttemptID(id); err != nil {
			t.Errorf("%q: %v", id, err)
		}
	}
	for _, id := range []string{"", "A", "-a", ".a", "_a", "a b", "a/b", "a\\b", strings.Repeat("a", 65), "é"} {
		if err := ValidateAttemptID(id); err == nil {
			t.Errorf("%q accepted", id)
		}
	}
	if ReviewFile(1) != "review-01.json" || ReviewFile(99) != "review-99.json" {
		t.Error("review file names")
	}
	for name, want := range map[string]int{"review-01.json": 1, "review-99.json": 99, "review-00.json": 0, "review-100.json": 0, "review-1.json": 0, "x": 0} {
		got, ok := parseReviewFile(name)
		if got != want || ok != (want != 0) {
			t.Errorf("%s: %d %v", name, got, ok)
		}
	}
	if validateSDDRef("FD-1", "SDD-1") != nil || validateSDDRef("fd", "SDD-1") == nil || validateSDDRef("FD-1", "x") == nil {
		t.Error("ref validation")
	}
	if KindReport.Schema() != "forgia.executor-report/v1" || KindReview.SchemaFile() != "review.schema.json" {
		t.Error("kind names")
	}
}

func TestBuildRecordCanonicalAndLimits(t *testing.T) {
	p := tree(t, obj{"attempt": "a-1", "text": "a<b>&c é"})
	b, err := buildRecord(KindDecision, "FD-1", "SDD-1", p.Serialize(), parseT("2026-12-05T10:00:00.9Z"), map[string]any{"bindings": obj{"b": 1}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := contract.Canonical(b)
	if string(c)+"\n" != string(b) {
		t.Errorf("not canonical plus newline: %s", b)
	}
	if !strings.Contains(string(b), `"recorded_at":"2026-12-05T10:00:00Z"`) || !strings.Contains(string(b), `a<b>&c é`) {
		t.Errorf("recorded_at truncated, no HTML escaping: %s", b)
	}
	big := tree(t, obj{"x": strings.Repeat("x", 8000)})
	huge := make([]string, 0)
	for i := 0; i < 140; i++ {
		huge = append(huge, big.Get("x").Str)
	}
	pay, _ := contract.CanonicalOf(obj{"a": huge})
	_, err = buildRecord(KindDecision, "FD-1", "SDD-1", pay, parseT("2026-12-05T10:00:00Z"), nil)
	var ie *IssueError
	if !asIssueError(err, &ie) || ie.Details[0].Rule != RuleDocumentTooLarge {
		t.Errorf("want document_too_large, got %v", err)
	}
	if payloadOf(tree(t, obj{"payload": obj{"a": 1}})) == nil || payloadOf(tree(t, obj{})) != nil {
		t.Error("payloadOf")
	}
}
