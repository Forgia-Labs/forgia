package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/forgia-labs/forgia/internal/vault"
)

// maxGuidelineBytes bounds a guideline file hashed into a pin.
const maxGuidelineBytes = 8 << 20

var sha256Form = regexp.MustCompile(`^[0-9a-f]{64}$`)

// zeros64 is the placeholder digest of the write pipeline (stage 2); it never
// reaches disk.
const zeros64 = "0000000000000000000000000000000000000000000000000000000000000000"

// Plan is the result of Prepare: the exact bytes Commit writes. Lifecycle is
// set only for a create that is not a Noop. ExpectedJSON and ExpectedMarkdown
// are the revisions (SHA-256 of the bytes) of the files the plan was computed
// from; for a create they are empty. Noop means the files already hold exactly
// these bytes: Commit writes nothing.
type Plan struct {
	Ref              Ref
	Create, Noop     bool
	Markdown, JSON   []byte
	Lifecycle        []byte
	ExpectedJSON     string
	ExpectedMarkdown string
	v                *Validator
}

// supplied is the side record of stage 2: computed fields the client supplied
// in the exact stored shape, kept for the comparison of stage 8.
type supplied struct {
	markdown     *MarkdownRef
	inputs       []Pin
	inputsSet    bool
	guidelineSHA map[int]string
}

type prepared struct {
	issues []Issue
}

func (p *prepared) add(is ...Issue) { p.issues = append(p.issues, is...) }

func (p *prepared) failed() bool { return HasErrors(p.issues) }

func mkStr(s string) *Value { return &Value{Kind: KindString, Str: s} }

func mkPin(ref, sha string) *Value {
	return &Value{Kind: KindObject, Members: []Member{{"ref", mkStr(ref)}, {"sha256", mkStr(sha)}}}
}

func exactShape(v *Value, keys ...string) bool {
	if v == nil || v.Kind != KindObject || len(v.Members) != len(keys) {
		return false
	}
	for _, k := range keys {
		if v.Get(k) == nil {
			return false
		}
	}
	return true
}

func isHex64(v *Value) bool { return v != nil && v.Kind == KindString && sha256Form.MatchString(v.Str) }

// extractComputed is stage 2: remove the supplied markdown, inputs and
// guideline digests into the side record and insert placeholders.
func extractComputed(tree *Value, ref Ref, jsonPath string) (supplied, []Issue) {
	sup := supplied{guidelineSHA: map[int]string{}}
	var out []Issue
	bad := func(ptr, msg string) {
		out = append(out, Issue{Rule: "schema", Severity: SeverityError, Path: jsonPath, Pointer: ptr, Message: msg,
			Repair: "omit the computed field or supply it in the exact stored shape"})
	}
	if md := tree.Get("markdown"); md != nil {
		if exactShape(md, "path", "sha256") && md.Get("path").Kind == KindString && isHex64(md.Get("sha256")) {
			sup.markdown = &MarkdownRef{Path: md.Get("path").Str, SHA256: md.Get("sha256").Str}
		} else {
			bad("/markdown", "markdown must be an object with path and a 64 hex sha256, or be omitted")
		}
	}
	tree.Set("markdown", &Value{Kind: KindObject, Members: []Member{{"path", mkStr(ref.ID() + ".md")}, {"sha256", mkStr(zeros64)}}})
	if in := tree.Get("inputs"); in != nil {
		ok := in.Kind == KindArray
		var pins []Pin
		if ok {
			for i, it := range in.Items {
				if exactShape(it, "ref", "sha256") && it.Get("ref").Kind == KindString && isHex64(it.Get("sha256")) {
					pins = append(pins, Pin{Ref: it.Get("ref").Str, SHA256: it.Get("sha256").Str})
				} else {
					ok = false
					bad(fmt.Sprintf("/inputs/%d", i), "an input must be an object with ref and a 64 hex sha256")
				}
			}
		} else {
			bad("/inputs", "inputs must be an array of {ref, sha256}, or be omitted")
		}
		if ok {
			sup.inputs, sup.inputsSet = pins, true
		}
	}
	refs := fixedInputs(ref.Kind)
	items := make([]*Value, len(refs))
	for i, r := range refs {
		items[i] = mkPin(r, zeros64)
	}
	tree.Set("inputs", &Value{Kind: KindArray, Items: items})
	if g := tree.Get("guidelines"); g != nil && g.Kind == KindArray {
		for i, it := range g.Items {
			if it.Kind != KindObject {
				continue
			}
			if sv := it.Get("sha256"); sv != nil {
				if isHex64(sv) {
					sup.guidelineSHA[i] = sv.Str
				} else {
					bad(fmt.Sprintf("/guidelines/%d/sha256", i), "sha256 must be 64 lowercase hex digits, or be omitted")
				}
			}
			it.Set("sha256", mkStr(zeros64))
		}
	}
	return sup, out
}

// decodeDoc decodes a tree into the typed document of ref.
func decodeDoc(tree *Value, ref Ref) (*FD, *SDD, error) {
	raw := tree.Serialize()
	if ref.Kind == vault.DocSDD {
		var d SDD
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, nil, err
		}
		return nil, &d, nil
	}
	var d FD
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, nil, err
	}
	return &d, nil, nil
}

func isMarkdownBound(p *Pair) bool {
	switch {
	case p.FD != nil:
		return sha256Hex(p.Markdown) == p.FD.Markdown.SHA256
	case p.SDD != nil:
		return sha256Hex(p.Markdown) == p.SDD.Markdown.SHA256
	}
	return false
}

// legacyFDExists reports a legacy fd/<ID>.md or fd/<ID>-*.md file.
func legacyFDExists(ctx context.Context, s *vault.Store, id string) (bool, error) {
	ents, err := s.ReadDir(ctx, vault.VaultDir+"/fd")
	if err != nil {
		if vault.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	for _, e := range ents {
		if e.Kind == vault.KindFile && strings.HasSuffix(e.Name, ".md") &&
			(e.Name == id+".md" || strings.HasPrefix(e.Name, id+"-")) {
			return true, nil
		}
	}
	return false, nil
}

// classifyReadError turns a read failure of a guideline into a precise,
// content-free message.
func classifyReadError(err error) string {
	switch {
	case vault.IsNotFound(err):
		return "the file does not exist"
	case vault.CodeOf(err) == vault.CodePolicyDenied:
		return "reading the file is denied by the vault policy"
	case vault.CodeOf(err) == vault.CodeInvalidInput:
		return "the file is too large"
	case vault.CodeOf(err) == vault.CodeConflict:
		return "the path is not a regular file"
	}
	return "the file cannot be read"
}

// Prepare computes the bytes of a create or an update without writing, in the
// nine stages of the SDD. cur nil means create: Prepare then loads the pair at
// ref read-only (the caller already ran LoadForWrite) to refuse an existing
// folder or legacy file, or to return a Noop plan when the committed pair
// already holds exactly these bytes. cur non-nil means update of that
// post-recovery pair. rationale: required on create; on update nil keeps the
// current rationale (refused with rationale_required when the pair is unbound
// or its rationale cannot be extracted) and a value replaces it. A stage with
// an error issue ends the run after reporting all of its issues; any error
// issue yields a *PreconditionError. Warnings are returned with a nil error.
// Invalid arguments (identifiers, rationale body, actor) are vault
// invalid_input. The plan is deterministic: the same input twice gives
// identical bytes. Policy: reads only (guideline files, parent FD, pins).
func Prepare(ctx context.Context, tx *vault.Tx, v *Validator, c Checks, ref Ref, in Input,
	rationale *string, cur *Pair, actor Actor, now time.Time) (Plan, []Issue, error) {
	if err := ref.Validate(); err != nil {
		return Plan{}, nil, err
	}
	create := cur == nil
	paths := ref.Paths()
	var pr prepared
	fail := func() (Plan, []Issue, error) {
		return Plan{}, pr.issues, &PreconditionError{Details: pr.issues}
	}

	// Arguments and rationale.
	var rat string
	switch {
	case create:
		if rationale == nil {
			return Plan{}, nil, vault.Errorf(vault.CodeInvalidInput, "rationale is required on create")
		}
		if err := vault.ValidateBody(*rationale); err != nil {
			return Plan{}, nil, err
		}
		rat = *rationale
	case cur.Ref != ref:
		return Plan{}, nil, vault.Errorf(vault.CodeInvalidInput, "the current pair belongs to a different reference")
	case rationale != nil:
		if err := vault.ValidateBody(*rationale); err != nil {
			return Plan{}, nil, err
		}
		rat = *rationale
	default:
		if cur.Markdown == nil || (cur.FD == nil && cur.SDD == nil) || !isMarkdownBound(cur) {
			pr.add(Issue{Rule: "rationale_required", Severity: SeverityError, Path: paths.Markdown,
				Message: "the Markdown is not bound to the JSON (or the pair is not loadable); a rationale must be supplied",
				Repair:  "supply the rationale that replaces the hand-edited text"})
			return fail()
		}
		r, err := ExtractRationale(cur.Markdown)
		if err != nil {
			pr.add(Issue{Rule: "rationale_required", Severity: SeverityError, Path: paths.Markdown,
				Message: "the current rationale cannot be extracted; a rationale must be supplied", Repair: "supply the rationale"})
			return fail()
		}
		rat = r
	}
	rat = Rationale(rat)
	if hasMarkerLine(rat) {
		pr.add(Issue{Rule: "marker_injection", Severity: SeverityError, Path: paths.Markdown,
			Message: "a rationale line starts with a Forgia marker comment", Repair: "remove the marker text from the rationale"})
		return fail()
	}
	var lifecycle []byte
	if create {
		var err error
		lifecycle, err = buildLifecycle(v, ref, actor, now, zeros64)
		if err != nil {
			return Plan{}, nil, err
		}
	}
	if len(in) > MaxContractBytes {
		pr.add(Issue{Rule: "document_too_large", Severity: SeverityError, Path: paths.JSON,
			Message: fmt.Sprintf("the input exceeds the %d byte limit", MaxContractBytes)})
		return fail()
	}

	// State of the target.
	var existing *Pair
	if create {
		if ref.Kind == vault.DocFD {
			legacy, err := legacyFDExists(ctx, tx.Store, ref.FD)
			if err != nil {
				return Plan{}, nil, err
			}
			if legacy {
				return Plan{}, nil, vault.Errorf(vault.CodeConflict, "duplicate_id: %s already exists as a legacy document", ref.FD)
			}
		}
		var err error
		existing, err = Load(ctx, tx.Store, v, ref)
		if err != nil {
			return Plan{}, nil, err
		}
		dirExists, err := tx.Exists(paths.Dir)
		if err != nil {
			return Plan{}, nil, err
		}
		if dirExists && existing.JSON != nil && existing.Markdown != nil && !existing.Pending {
			if ok, err := tx.Exists(paths.Lifecycle); err != nil {
				return Plan{}, nil, err
			} else if !ok {
				pr.add(Issue{Rule: "lifecycle_missing", Severity: SeverityError, Path: paths.Lifecycle,
					Message: "the pair is committed but lifecycle.json is missing", Repair: repairLifecycleMissing})
				return fail()
			}
		}
		if dirExists && (existing.JSON == nil || existing.Markdown == nil || existing.Pending) {
			return Plan{}, nil, vault.Errorf(vault.CodeConflict,
				"duplicate_id: the folder of %s exists but is not a committed pair; run '%s'", ref.ID(), repairRepairCmd)
		}
	} else {
		if cur.Pending {
			pr.add(Issue{Rule: "pair_pending", Severity: SeverityError, Path: paths.Pending, Message: "an interrupted write left a pending Markdown file", Repair: repairRepairCmd})
			return fail()
		}
		if cur.FD == nil && cur.SDD == nil {
			for _, i := range cur.Issues {
				if i.Severity == SeverityError {
					pr.add(i)
				}
			}
			if len(pr.issues) == 0 {
				pr.add(Issue{Rule: "pair_missing", Severity: SeverityError, Path: paths.JSON, Message: "the pair is not loadable", Repair: repairRestoreFile})
			}
			return fail()
		}
	}
	// Parent FD of an SDD.
	var parent *Pair
	if ref.Kind == vault.DocSDD {
		var err error
		parent, err = Load(ctx, tx.Store, v, Ref{Kind: vault.DocFD, FD: ref.FD})
		if err != nil {
			return Plan{}, nil, err
		}
		if parent.FD == nil {
			pr.add(Issue{Rule: "pair_missing", Severity: SeverityError, Path: parent.Paths.JSON,
				Message: "the parent FD pair is missing or not loadable", Repair: "create or repair the parent FD first"})
			return fail()
		}
	}

	// Stage 1: size (checked above) and strict parse.
	tree, err := ParseStrict(in)
	if err != nil {
		pr.add(Issue{Rule: "json_invalid", Severity: SeverityError, Path: paths.JSON, Message: err.Error()})
		return fail()
	}
	// Stage 2: shape-tolerant extraction and placeholders.
	sup, s2 := extractComputed(tree, ref, paths.JSON)
	pr.add(s2...)
	if pr.failed() {
		return fail()
	}
	// Stage 3: schema on the placeholder document, marker injection.
	s3 := v.ValidateTree(ref.Schema(), tree)
	for i := range s3 {
		s3[i].Path = paths.JSON
	}
	s3 = append(s3, markerIssues(tree, paths.JSON)...)
	pr.add(s3...)
	if pr.failed() {
		return fail()
	}
	fd, sdd, err := decodeDoc(tree, ref)
	if err != nil {
		return Plan{}, nil, vault.Errorf(vault.CodeIO, "validated input does not decode into its type")
	}
	// Stage 4: document-only semantic rules.
	pr.add(semantic{ref: ref, path: paths.JSON}.check(tree, fd, sdd)...)
	if pr.failed() {
		return fail()
	}
	// Stage 5: Checks.Check on the placeholder document.
	cand := Candidate{Ref: ref, FD: fd, SDD: sdd, Parent: parent}
	chk, err := c.Check(ctx, tx.Store, cand)
	if err != nil {
		return Plan{}, nil, err
	}
	pr.add(chk...)
	if pr.failed() {
		return fail()
	}
	// Stage 6: computed inputs and guideline digests.
	pins, ins, err := c.Inputs(ctx, tx.Store, cand)
	if err != nil {
		return Plan{}, nil, err
	}
	pr.add(ins...)
	guidelines := fd2guidelines(fd, sdd)
	digests := make([]string, len(guidelines))
	for i, g := range guidelines {
		res, err := tx.HashFile(ctx, g.Path, maxGuidelineBytes)
		if err != nil {
			if vault.CodeOf(err) == vault.CodeIO || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return Plan{}, nil, err
			}
			pr.add(Issue{Rule: "guideline_unreadable", Severity: SeverityError, Path: paths.JSON,
				Pointer: fmt.Sprintf("/guidelines/%d/path", i), Message: classifyReadError(err),
				Repair: "restore the guideline file, remove the guideline, or change the vault policy"})
			continue
		}
		digests[i] = res.SHA256
	}
	if pr.failed() {
		return fail()
	}
	want := fixedInputs(ref.Kind)
	if len(pins) != len(want) {
		return Plan{}, nil, vault.Errorf(vault.CodeIO, "Checks.Inputs returned %d pins, expected %d", len(pins), len(want))
	}
	for i := range pins {
		if pins[i].Ref != want[i] || !sha256Form.MatchString(pins[i].SHA256) {
			return Plan{}, nil, vault.Errorf(vault.CodeIO, "Checks.Inputs returned an unexpected pin at position %d", i)
		}
	}
	// Stage 7: fill, render, bind.
	inputsVal := make([]*Value, len(pins))
	for i, p := range pins {
		inputsVal[i] = mkPin(p.Ref, p.SHA256)
	}
	tree.Set("inputs", &Value{Kind: KindArray, Items: inputsVal})
	if g := tree.Get("guidelines"); g != nil {
		for i, it := range g.Items {
			it.Set("sha256", mkStr(digests[i]))
		}
	}
	fd, sdd, err = decodeDoc(tree, ref)
	if err != nil {
		return Plan{}, nil, vault.Errorf(vault.CodeIO, "filled document does not decode into its type")
	}
	var md []byte
	if fd != nil {
		md, err = RenderFD(fd, rat)
	} else {
		md, err = RenderSDD(sdd, rat)
	}
	if err != nil {
		return Plan{}, nil, err
	}
	if len(md) > MaxMarkdownBytes {
		pr.add(Issue{Rule: "document_too_large", Severity: SeverityError, Path: paths.Markdown,
			Message: fmt.Sprintf("the rendered Markdown exceeds the %d byte limit", MaxMarkdownBytes)})
		return fail()
	}
	if msg := selfCheck(md, fd, sdd, rat); msg != "" {
		pr.add(Issue{Rule: "marker_injection", Severity: SeverityError, Path: paths.Markdown, Message: msg,
			Repair: "remove marker-like text from the values"})
		return fail()
	}
	mdSum := sha256Hex(md)
	tree.Set("markdown", &Value{Kind: KindObject, Members: []Member{{"path", mkStr(ref.ID() + ".md")}, {"sha256", mkStr(mdSum)}}})
	// Stage 8: compare the side record with the computed values.
	pr.add(compareSupplied(sup, ref, paths.JSON, mdSum, pins, digests)...)
	if pr.failed() {
		return fail()
	}
	// Stage 9: final validation and canonical bytes.
	jsonBytes := append(tree.Serialize(), '\n')
	s9 := v.Validate(ref.Schema(), jsonBytes)
	for i := range s9 {
		s9[i].Path = paths.JSON
	}
	pr.add(s9...)
	if pr.failed() {
		return fail()
	}
	plan := Plan{Ref: ref, Create: create, Markdown: md, JSON: jsonBytes, v: v}
	if create {
		if existing.JSON != nil && existing.Markdown != nil {
			if !bytes.Equal(existing.JSON, jsonBytes) || !bytes.Equal(existing.Markdown, md) {
				return Plan{}, nil, vault.Errorf(vault.CodeConflict,
					"%s already exists with different content; use contract_update", ref.ID())
			}
			plan.Noop = true
			return plan, pr.issues, nil
		}
		lifecycle, err = buildLifecycle(v, ref, actor, now, vault.Revision(jsonBytes))
		if err != nil {
			return Plan{}, nil, err
		}
		plan.Lifecycle = lifecycle
		return plan, pr.issues, nil
	}
	plan.ExpectedJSON, plan.ExpectedMarkdown = cur.ContractRevision, cur.MarkdownRevision
	if bytes.Equal(cur.JSON, jsonBytes) && bytes.Equal(cur.Markdown, md) {
		plan.Noop = true
	}
	return plan, pr.issues, nil
}

func fd2guidelines(fd *FD, sdd *SDD) []Guideline {
	if fd != nil {
		return fd.Guidelines
	}
	return sdd.Guidelines
}

// selfCheck verifies that the rendered Markdown parses back to the same
// rationale and blocks. It returns a message on failure.
func selfCheck(md []byte, fd *FD, sdd *SDD, rat string) string {
	got, err := ExtractRationale(md)
	if err != nil || got != rat {
		return "the rendered Markdown does not parse back to the same rationale"
	}
	body, ok := splitFrontmatter(md)
	if !ok {
		return "the rendered Markdown has no frontmatter"
	}
	found, problems := parseBlocks(string(body))
	var exp []block
	if fd != nil {
		exp = fdBlocks(fd)
	} else {
		exp = sddBlocks(sdd)
	}
	if len(problems) > 0 || len(found) != len(exp) {
		return "the rendered Markdown does not parse back to the expected blocks"
	}
	for i := range exp {
		if found[i].block != exp[i] {
			return "the rendered Markdown does not parse back to the expected blocks"
		}
	}
	return ""
}

// compareSupplied is stage 8: a supplied computed field that differs from the
// computed value is input_mismatch naming the field and the computed value.
func compareSupplied(sup supplied, ref Ref, jsonPath, mdSum string, pins []Pin, digests []string) []Issue {
	var out []Issue
	mis := func(ptr, msg string) {
		out = append(out, Issue{Rule: "input_mismatch", Severity: SeverityError, Path: jsonPath, Pointer: ptr, Message: msg,
			Repair: "omit the computed field, or supply the computed value"})
	}
	if sup.markdown != nil {
		if sup.markdown.Path != ref.ID()+".md" {
			mis("/markdown/path", fmt.Sprintf("supplied markdown.path differs from the computed value %s", ref.ID()+".md"))
		}
		if sup.markdown.SHA256 != mdSum {
			mis("/markdown/sha256", fmt.Sprintf("supplied markdown.sha256 differs from the computed value %s", mdSum))
		}
	}
	if sup.inputsSet {
		if len(sup.inputs) != len(pins) {
			mis("/inputs", fmt.Sprintf("supplied inputs have %d entries, the computed inputs have %d", len(sup.inputs), len(pins)))
		} else {
			for i, p := range pins {
				if sup.inputs[i].Ref != p.Ref {
					mis(fmt.Sprintf("/inputs/%d/ref", i), fmt.Sprintf("supplied ref differs from the computed value %s", p.Ref))
				}
				if sup.inputs[i].SHA256 != p.SHA256 {
					mis(fmt.Sprintf("/inputs/%d/sha256", i), fmt.Sprintf("supplied sha256 differs from the computed value %s", p.SHA256))
				}
			}
		}
	}
	for i := range digests {
		if s, ok := sup.guidelineSHA[i]; ok && s != digests[i] {
			mis(fmt.Sprintf("/guidelines/%d/sha256", i), fmt.Sprintf("supplied sha256 differs from the computed value %s", digests[i]))
		}
	}
	return out
}

// buildLifecycle returns the canonical lifecycle.json of a new pair: status
// planned and one history entry null -> planned by actor at now.
func buildLifecycle(v *Validator, ref Ref, actor Actor, now time.Time, revision string) ([]byte, error) {
	doc := map[string]any{
		"schema": SchemaLifecycle, "kind": string(ref.Kind), "fd": ref.FD, "status": StatusPlanned,
		"history": []any{map[string]any{
			"at": now.UTC().Format("2006-01-02T15:04:05Z"), "from": nil, "to": StatusPlanned,
			"actor": actor, "contract_revision": revision,
		}},
	}
	if ref.Kind == vault.DocSDD {
		doc["sdd"] = ref.SDD
	}
	// The schema pattern is RE2 and its \s is ASCII only; a leading or
	// trailing Unicode space (NBSP, U+2028, ...) is refused here.
	if n := actor.Name; strings.TrimLeftFunc(n, unicode.IsSpace) != n || strings.TrimRightFunc(n, unicode.IsSpace) != n {
		return nil, vault.Errorf(vault.CodeInvalidInput, "actor is invalid: /history/0/actor/name has leading or trailing whitespace")
	}
	c, err := CanonicalOf(doc)
	if err != nil {
		return nil, vault.Errorf(vault.CodeInvalidInput, "actor cannot be recorded: %v", err)
	}
	c = append(c, '\n')
	if is := v.Validate(SchemaLifecycle, c); len(is) > 0 {
		return nil, vault.Errorf(vault.CodeInvalidInput, "actor is invalid: %s %s", is[0].Pointer, is[0].Message)
	}
	return c, nil
}

// Commit writes a plan under the vault lock held by the caller. It first calls
// recoverPending once more as a defensive check: if recovery had to act it
// returns conflict without writing, so a plan computed before recovery is never
// applied (the caller reloads with LoadForWrite and prepares again).
//
// Create (lifecycle first): Mkdir(D); Create(lifecycle.json); Create(pending
// Markdown); Create(JSON), which is the commit marker; RenameNoReplace(pending,
// Markdown). Update: Create(pending Markdown); Replace(JSON, ExpectedJSON);
// RenameReplace(pending, Markdown, ExpectedMarkdown). The previous Markdown is
// never removed before the JSON commits; lifecycle.json is not touched by an
// update. A Noop plan writes nothing and returns the existing pair. A crash at
// any step leaves a state that Repair resolves. The result is the committed
// pair as written.
func Commit(ctx context.Context, tx *vault.Tx, p Plan) (*Pair, error) {
	if p.v == nil || p.Ref.Validate() != nil {
		return nil, vault.Errorf(vault.CodeInvalidInput, "the plan was not produced by Prepare")
	}
	ref, paths := p.Ref, p.Ref.Paths()
	rep, err := recoverPending(ctx, tx, p.v, ref)
	if err != nil {
		return nil, err
	}
	if rep.Outcome == OutcomeBlocked {
		return nil, &PreconditionError{Details: append([]Issue(nil), rep.Blockers...)}
	}
	if len(rep.Actions) > 0 {
		return nil, vault.Errorf(vault.CodeConflict, "recovery changed the pair while committing; reload and prepare again")
	}
	if p.Noop {
		cur, err := Load(ctx, tx.Store, p.v, ref)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(cur.JSON, p.JSON) || !bytes.Equal(cur.Markdown, p.Markdown) {
			return nil, vault.Errorf(vault.CodeConflict, "the pair changed; reload and prepare again")
		}
		if !p.Create && (cur.ContractRevision != p.ExpectedJSON || cur.MarkdownRevision != p.ExpectedMarkdown) {
			// An update the caller prepared from an older revision is stale even
			// when its bytes happen to equal the current ones (a rolled-forward
			// interrupted update).
			return nil, vault.Errorf(vault.CodeConflict, "the pair changed since the expected revisions")
		}
		return cur, nil
	}
	if p.Create {
		if len(p.Lifecycle) == 0 {
			return nil, vault.Errorf(vault.CodeInvalidInput, "a create plan needs a lifecycle")
		}
		exists, err := tx.Exists(paths.Dir)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, vault.Errorf(vault.CodeConflict, "%s already exists", ref.ID())
		}
		if err := tx.Mkdir(ctx, paths.Dir); err != nil {
			return nil, err
		}
		if _, err := tx.Create(ctx, paths.Lifecycle, p.Lifecycle); err != nil {
			return nil, err
		}
		if _, err := tx.Create(ctx, paths.Pending, p.Markdown); err != nil {
			return nil, err
		}
		if _, err := tx.Create(ctx, paths.JSON, p.JSON); err != nil {
			return nil, err
		}
		if err := tx.RenameNoReplace(ctx, paths.Pending, paths.Markdown); err != nil {
			return nil, err
		}
	} else {
		if p.ExpectedJSON == "" || p.ExpectedMarkdown == "" {
			return nil, vault.Errorf(vault.CodeInvalidInput, "an update plan needs the expected revisions")
		}
		curJ, err := tx.ReadFile(ctx, paths.JSON, MaxContractBytes)
		if err != nil {
			return nil, err
		}
		if curJ.Revision != p.ExpectedJSON {
			return nil, vault.Errorf(vault.CodeConflict, "the JSON changed: current revision is %s", curJ.Revision)
		}
		curM, err := tx.ReadFile(ctx, paths.Markdown, MaxMarkdownBytes)
		if err != nil {
			return nil, err
		}
		if curM.Revision != p.ExpectedMarkdown {
			return nil, vault.Errorf(vault.CodeConflict, "the Markdown changed: current revision is %s", curM.Revision)
		}
		if _, err := tx.Create(ctx, paths.Pending, p.Markdown); err != nil {
			return nil, err
		}
		if _, err := tx.Replace(ctx, paths.JSON, p.ExpectedJSON, p.JSON); err != nil {
			return nil, err
		}
		if err := tx.RenameReplace(ctx, paths.Pending, paths.Markdown, p.ExpectedMarkdown, MaxMarkdownBytes); err != nil {
			return nil, err
		}
	}
	out := &Pair{Ref: ref, Paths: paths, JSON: p.JSON, Markdown: p.Markdown,
		ContractRevision: vault.Revision(p.JSON), MarkdownRevision: vault.Revision(p.Markdown)}
	if ref.Kind == vault.DocSDD {
		var d SDD
		if err := json.Unmarshal(p.JSON, &d); err != nil {
			return nil, vault.Errorf(vault.CodeIO, "committed JSON does not decode")
		}
		out.SDD = &d
	} else {
		var d FD
		if err := json.Unmarshal(p.JSON, &d); err != nil {
			return nil, vault.Errorf(vault.CodeIO, "committed JSON does not decode")
		}
		out.FD = &d
	}
	return out, nil
}
