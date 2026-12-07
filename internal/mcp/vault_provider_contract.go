package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// maxSafeInteger is the largest integer a JSON number may carry over MCP: the
// transport decodes numbers as float64, exact only up to 2^53-1.
const maxSafeInteger = 9007199254740991

const numbersNote = "MCP decodes numbers as floats: only integers with an absolute value up to 9007199254740991 are accepted (number_not_integer otherwise); raw number spellings and duplicate member names cannot be seen over MCP, the CLI parses the file strictly."

var storedStatuses = []string{"planned", "approved", "rejected", "abandoned", "closed", "ready", "cancelled"}

func strictSchema(props map[string]any, required ...string) map[string]any {
	s := schema(props, required...)
	s["additionalProperties"] = false
	return s
}

func contractArgProps() map[string]any {
	return map[string]any{
		"kind": enumProp("Document kind", "fd", "sdd"),
		"id":   prop("string", "FD or SDD identifier"),
		"fd":   prop("string", "Parent FD identifier (kind sdd only)"),
	}
}

func withProps(base map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func actorProp() map[string]any {
	return map[string]any{"type": "object", "description": "Who acts, asserted by the client and never defaulted: {kind: human|agent|service, name, model?, harness?, session?}",
		"properties": map[string]any{
			"kind": enumProp("Actor kind", "human", "agent", "service"), "name": prop("string", "Actor name"),
			"model": prop("string", "Model"), "harness": prop("string", "Harness"), "session": prop("string", "Session"),
		}, "required": []string{"kind", "name"}, "additionalProperties": false}
}

func contractProp(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc + " " + numbersNote}
}

func revProp(desc string) map[string]any { return prop("string", desc) }

// contractSharedTools are the contract tools of both modes.
func contractSharedTools() []ToolDefinition {
	base := contractArgProps()
	return []ToolDefinition{
		tool("contract_create", "Create a paired FD or SDD contract (JSON plus generated Markdown plus lifecycle) from the input form of the v1 schemas; an identical repeat is a no-op",
			strictSchema(withProps(base, map[string]any{
				"contract":  contractProp("Contract in input form (no markdown, inputs or guideline digests)."),
				"rationale": prop("string", "Human rationale Markdown for the generated file"), "actor": actorProp(),
			}), "kind", "id", "contract", "rationale", "actor")),
		tool("contract_get", "Get a paired contract: stored JSON, exact Markdown, effective status, author, revisions and findings",
			strictSchema(base, "kind", "id")),
		tool("contract_update", "Replace the contract of a paired FD or SDD under the expected JSON revision",
			strictSchema(withProps(base, map[string]any{
				"contract":                   contractProp("Complete replacement contract in input form."),
				"expected_revision":          revProp("Current contract JSON revision (lowercase SHA-256)"),
				"expected_markdown_revision": revProp("Revision of the Markdown file as seen; supply it with a rationale to acknowledge a hand edit (default: the revision bound by the JSON)"),
				"rationale":                  prop("string", "Replacement rationale; omitted keeps the current one"), "actor": actorProp(),
			}), "kind", "id", "contract", "expected_revision", "actor")),
		tool("contract_validate", "Validate a paired contract read-only: schema, pair, lifecycle, staleness, permission narrowing and dependencies",
			strictSchema(base, "kind", "id")),
		tool("lifecycle_get", "Get the stored lifecycle of a paired contract with effective status, binding and history",
			strictSchema(base, "kind", "id")),
	}
}

// contractOrdinaryTools are the contract tools of ordinary mode only.
func contractOrdinaryTools() []ToolDefinition {
	base := contractArgProps()
	reviewer := map[string]any{"type": "object", "description": "Reviewer of an FD approval: {actor, ref?: {path, sha256?}}; the file at ref.path is hashed by the server",
		"properties": map[string]any{"actor": actorProp(), "ref": map[string]any{"type": "object",
			"properties": map[string]any{"path": prop("string", "Project-relative review record"), "sha256": prop("string", "Optional expected digest")},
			"required":   []string{"path"}, "additionalProperties": false}},
		"required": []string{"actor"}, "additionalProperties": false}
	return []ToolDefinition{
		tool("lifecycle_set", "Apply one stored lifecycle transition (approve, reject, ready, cancel, close ...) under the expected lifecycle revision",
			strictSchema(withProps(base, map[string]any{
				"to": enumProp("Target stored status", storedStatuses...), "expected_revision": revProp("Current lifecycle.json revision"),
				"actor": actorProp(), "reason": prop("string", "Reason"), "reviewer": reviewer,
			}), "kind", "id", "to", "expected_revision", "actor")),
		tool("contract_export", "Export the dispatch bundle of a ready, non-stale SDD: exact canonical JSON and its SHA-256",
			strictSchema(map[string]any{"fd": prop("string", "Parent FD identifier"), "id": prop("string", "SDD identifier")}, "fd", "id")),
		tool("contract_revalidate", "Re-pin a stale contract under the expected JSON revision; a changed revision makes bound approvals stale",
			strictSchema(withProps(base, map[string]any{"expected_revision": revProp("Current contract JSON revision"), "actor": actorProp()}),
				"kind", "id", "expected_revision", "actor")),
		tool("contract_repair", "Recover an interrupted write of a paired contract: rolls back an uncommitted create or removes an empty or incomplete paired folder; it never invents a lifecycle or an author",
			strictSchema(base, "kind", "id")),
	}
}

func (p *VaultProvider) dispatchContract(ctx context.Context, tool string, a args) (result any, handled bool, err error) {
	var fn func(context.Context, args) (any, error)
	switch tool {
	case "contract_create":
		fn = p.callContractCreate
	case "contract_get":
		fn = p.callContractGet
	case "contract_update":
		fn = p.callContractUpdate
	case "contract_validate":
		fn = p.callContractValidate
	case "lifecycle_get":
		fn = p.callLifecycleGet
	case "lifecycle_set":
		fn = p.callLifecycleSet
	case "contract_export":
		fn = p.callContractExport
	case "contract_revalidate":
		fn = p.callContractRevalidate
	case "contract_repair":
		fn = p.callContractRepair
	default:
		return nil, false, nil
	}
	res, err := fn(ctx, a)
	return res, true, err
}

// --- argument parsing ---

// refArgs reads kind, id and fd.
func refArgs(a args) (contract.Ref, error) {
	kind, err := a.required("kind")
	if err != nil {
		return contract.Ref{}, err
	}
	id, err := a.required("id")
	if err != nil {
		return contract.Ref{}, err
	}
	switch kind {
	case "fd":
		if a.has("fd") {
			return contract.Ref{}, invalid("fd must be absent for kind fd")
		}
		ref := contract.Ref{Kind: vault.DocFD, FD: id}
		return ref, ref.Validate()
	case "sdd":
		fd, err := a.required("fd")
		if err != nil {
			return contract.Ref{}, err
		}
		ref := contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: id}
		return ref, ref.Validate()
	}
	return contract.Ref{}, invalid("kind must be fd or sdd")
}

func parseActor(raw any) (contract.Actor, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return contract.Actor{}, invalid("actor must be an object")
	}
	var act contract.Actor
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return act, invalid("actor.%s must be a string", k)
		}
		switch k {
		case "kind":
			act.Kind = s
		case "name":
			act.Name = s
		case "model":
			act.Model = s
		case "harness":
			act.Harness = s
		case "session":
			act.Session = s
		default:
			return act, invalid("actor.%s is not accepted", k)
		}
	}
	if !slices.Contains([]string{"human", "agent", "service"}, act.Kind) {
		return act, invalid("actor.kind must be human, agent or service")
	}
	if act.Name == "" {
		return act, invalid("actor.name is required")
	}
	return act, nil
}

// actorArg reads the required asserted actor; it is never defaulted.
func actorArg(a args) (contract.Actor, error) {
	raw, ok := a.m["actor"]
	if !ok {
		return contract.Actor{}, invalid("actor is required")
	}
	return parseActor(raw)
}

// normalizeNumbers rewrites decoded numbers to integers; a non-integral number
// or one beyond 2^53-1 is number_not_integer.
func normalizeNumbers(v any, depth int) (any, error) {
	if depth > 128 {
		return nil, invalid("contract nesting is too deep")
	}
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			n, err := normalizeNumbers(e, depth+1)
			if err != nil {
				return nil, err
			}
			out[k] = n
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			n, err := normalizeNumbers(e, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x != math.Trunc(x) || math.Abs(x) > maxSafeInteger {
			return nil, invalid("number_not_integer: a number is not an integer within +-9007199254740991")
		}
		return int64(x), nil
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return nil, invalid("number_not_integer: a number is not an integer within +-9007199254740991")
		}
		return normalizeNumbers(f, depth)
	case int:
		return normalizeNumbers(float64(x), depth)
	case int64:
		return normalizeNumbers(float64(x), depth)
	}
	return v, nil
}

// contractArg re-serializes the contract object without HTML escaping.
func contractArg(a args) (contract.Input, error) {
	raw, ok := a.m["contract"]
	if !ok {
		return nil, invalid("contract is required")
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, invalid("contract must be an object")
	}
	n, err := normalizeNumbers(m, 0)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(n); err != nil {
		return nil, invalid("contract cannot be encoded")
	}
	return contract.Input(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

func revArg(a args, key string) (string, error) {
	s, err := a.required(key)
	if err != nil {
		return "", err
	}
	return s, vault.ValidateRevision(s)
}

func (p *VaultProvider) contractEnv() (contract.Env, error) { return p.env() }

// --- tools ---

func (p *VaultProvider) callContractCreate(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "contract", "rationale", "actor", "fd"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	rationale, err := a.required("rationale")
	if err != nil {
		return nil, err
	}
	if err := vault.ValidateBody(rationale); err != nil {
		return nil, err
	}
	actor, err := actorArg(a)
	if err != nil {
		return nil, err
	}
	in, err := contractArg(a)
	if err != nil {
		return nil, err
	}
	ops, err := p.ops()
	if err != nil {
		return nil, err
	}
	return ops.Create(ctx, ref, in, rationale, actor)
}

// ContractOps are the contract operations shared by the MCP tools and the CLI:
// every one takes parsed arguments, runs the library under the vault lock and
// returns the result map whose shape is built in internal/contract.
type ContractOps struct {
	Store *vault.Store
	Env   contract.Env
	Now   func() time.Time
}

func (o ContractOps) now() time.Time { return o.Now().UTC().Truncate(time.Second) }

func (p *VaultProvider) ops() (ContractOps, error) {
	env, err := p.contractEnv()
	return ContractOps{Store: p.store, Env: env, Now: p.now}, err
}

// Create creates the pair of ref; an identical repeat succeeds with written
// false, other input on an existing identity is a conflict.
func (o ContractOps) Create(ctx context.Context, ref contract.Ref, in contract.Input, rationale string, actor contract.Actor) (map[string]any, error) {
	now := o.now()
	written := false
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		if err := CheckCreateOccupancy(ctx, tx, o.Env.Derived, ref); err != nil {
			return err
		}
		before, err := contract.Load(ctx, tx.Store, o.Env.Validator, ref)
		if err != nil {
			return err
		}
		if ref.Kind == vault.DocFD {
			_, _, err = contract.CreateFD(ctx, tx, o.Env, ref, in, rationale, actor, now)
		} else {
			_, _, err = contract.CreateSDD(ctx, tx, o.Env, ref, in, rationale, actor, now)
		}
		if err != nil {
			return pairRecovered(ctx, tx, o.Env, ref, before, err)
		}
		written = before.JSON == nil
		return nil
	})
	if err != nil {
		return nil, err
	}
	return o.writeResult(ctx, ref, written)
}

// pairRecovered adds the pair_recovered detail to a precondition refusal of a
// create when the library has meanwhile rolled a crashed pair forward (the
// recovery write stays, the guard then refuses): the pair exists although the
// call failed, and contract_get shows it. Other errors pass through unchanged.
func pairRecovered(ctx context.Context, tx *vault.Tx, env contract.Env, ref contract.Ref, before *contract.Pair, err error) error {
	var pe *contract.PreconditionError
	if !errors.As(err, &pe) || before.JSON != nil && before.Markdown != nil && !before.Pending {
		return err
	}
	after, lerr := contract.Load(ctx, tx.Store, env.Validator, ref)
	if lerr != nil || after.JSON == nil || after.Markdown == nil || after.Pending {
		return err
	}
	details := append(append([]contract.Issue(nil), pe.Details...), contract.Issue{
		Rule: "pair_recovered", Severity: contract.SeverityWarning, Path: after.Paths.JSON,
		Message: "an interrupted create was completed by recovery: the pair now exists although this call was refused",
		Repair:  "read it with contract_get or forgia contract get"})
	return &contract.PreconditionError{Details: details}
}

func (o ContractOps) writeResult(ctx context.Context, ref contract.Ref, written bool) (map[string]any, error) {
	v, err := contract.PairView(ctx, o.Store, o.Env, ref)
	if err != nil {
		return nil, err
	}
	v["written"] = written
	return v, nil
}

// CheckCreateOccupancy refuses a create whose identity is occupied outside the
// pair: a legacy FD (declared id, stem or slugged name), legacy SDD files under
// the FD, or a catalog identity. The CLI uses the same check.
func CheckCreateOccupancy(ctx context.Context, tx *vault.Tx, d contract.Derived, ref contract.Ref) error {
	if ref.Kind == vault.DocFD {
		fds, err := vault.ListFDs(ctx, tx)
		if err != nil {
			return err
		}
		if vault.IDOccupied(fds, ref.FD) {
			return vault.Errorf(vault.CodeConflict, "%s already exists as a legacy document", ref.FD)
		}
		if _, _, ok, err := d.Archived("fd:" + ref.FD); err != nil {
			return err
		} else if ok {
			return vault.Errorf(vault.CodeConflict, "%s already exists in the archive catalog", ref.FD)
		}
		return nil
	}
	sdds, err := vault.ListSDDs(ctx, tx, ref.FD, false)
	if err != nil {
		return err
	}
	if len(sdds) > 0 {
		return vault.Errorf(vault.CodeConflict, "legacy SDD files exist under %s; resolve the duplicate identity first", ref.FD)
	}
	if _, _, ok, err := d.Archived("sdd:" + ref.FD + "/" + ref.SDD); err != nil {
		return err
	} else if ok {
		return vault.Errorf(vault.CodeConflict, "%s already exists in the archive catalog", ref.SDD)
	}
	return nil
}

func (p *VaultProvider) callContractGet(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "fd"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, ref); err != nil {
		return nil, err
	}
	env, err := p.contractEnv()
	if err != nil {
		return nil, err
	}
	return contract.PairView(ctx, p.store, env, ref)
}

func (p *VaultProvider) callContractUpdate(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "contract", "expected_revision", "actor", "fd", "rationale", "expected_markdown_revision"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, ref); err != nil {
		return nil, err
	}
	expected, err := revArg(a, "expected_revision")
	if err != nil {
		return nil, err
	}
	expectedMD := ""
	if a.has("expected_markdown_revision") {
		if expectedMD, err = revArg(a, "expected_markdown_revision"); err != nil {
			return nil, err
		}
	}
	var rationale *string
	if a.has("rationale") {
		r, err := a.str("rationale")
		if err != nil {
			return nil, err
		}
		if err := vault.ValidateBody(r); err != nil {
			return nil, err
		}
		rationale = &r
	}
	actor, err := actorArg(a)
	if err != nil {
		return nil, err
	}
	in, err := contractArg(a)
	if err != nil {
		return nil, err
	}
	ops, err := p.ops()
	if err != nil {
		return nil, err
	}
	return ops.Update(ctx, ref, in, rationale, expected, expectedMD, actor)
}

// Update replaces the contract under the expected JSON revision. An empty
// expectedMD uses the Markdown digest bound by the stored JSON, so a
// hand-edited Markdown is a conflict until acknowledged with its revision and
// a rationale.
func (o ContractOps) Update(ctx context.Context, ref contract.Ref, in contract.Input, rationale *string, expected, expectedMD string, actor contract.Actor) (map[string]any, error) {
	now := o.now()
	written := false
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		before, err := contract.Load(ctx, tx.Store, o.Env.Validator, ref)
		if err != nil {
			return err
		}
		md := expectedMD
		if md == "" {
			md = before.MarkdownRevision
			switch {
			case before.FD != nil:
				md = before.FD.Markdown.SHA256
			case before.SDD != nil:
				md = before.SDD.Markdown.SHA256
			}
		}
		if md == "" {
			md = expected // an absent pair: the library reports pair_missing
		}
		after, _, err := contract.Update(ctx, tx, o.Env, ref, in, rationale, expected, md, actor, now)
		if err != nil {
			return err
		}
		written = after.ContractRevision != before.ContractRevision || after.MarkdownRevision != before.MarkdownRevision
		return nil
	})
	if err != nil {
		return nil, err
	}
	return o.writeResult(ctx, ref, written)
}

func (p *VaultProvider) callContractValidate(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "fd"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, ref); err != nil {
		return nil, err
	}
	env, err := p.contractEnv()
	if err != nil {
		return nil, err
	}
	var rep contract.Report
	if ref.Kind == vault.DocFD {
		rep, err = contract.ValidateFD(ctx, p.store, env, ref.FD)
	} else {
		rep, err = contract.ValidateSDD(ctx, p.store, env, ref.FD, ref.SDD)
	}
	if err != nil {
		return nil, err
	}
	return contract.ReportView(rep), nil
}

func (p *VaultProvider) callLifecycleGet(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "fd"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, ref); err != nil {
		return nil, err
	}
	env, err := p.contractEnv()
	if err != nil {
		return nil, err
	}
	return contract.LifecycleView(ctx, p.store, env, ref)
}

func (p *VaultProvider) parseReviewer(ctx context.Context, raw any) (*contract.Reviewer, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, invalid("reviewer must be an object")
	}
	for k := range m {
		if k != "actor" && k != "ref" {
			return nil, invalid("reviewer.%s is not accepted", k)
		}
	}
	act, err := parseActor(m["actor"])
	if err != nil {
		return nil, err
	}
	r := &contract.Reviewer{Actor: act}
	refRaw, has := m["ref"]
	if !has {
		return r, nil
	}
	rm, ok := refRaw.(map[string]any)
	if !ok {
		return nil, invalid("reviewer.ref must be an object")
	}
	path, supplied := "", ""
	for k, v := range rm {
		s, ok := v.(string)
		if !ok {
			return nil, invalid("reviewer.ref.%s must be a string", k)
		}
		switch k {
		case "path":
			path = s
		case "sha256":
			supplied = s
		default:
			return nil, invalid("reviewer.ref.%s is not accepted", k)
		}
	}
	if path == "" {
		return nil, invalid("reviewer.ref.path is required")
	}
	sum, err := HashReviewRef(ctx, p.store, path, supplied)
	if err != nil {
		return nil, err
	}
	r.Ref = &contract.ReviewerRef{Path: path, SHA256: sum}
	return r, nil
}

// HashReviewRef hashes the review record at rel through the Store read policy
// (2 MiB bound) and refuses a different supplied digest; the CLI --review-ref
// uses the same call.
func HashReviewRef(ctx context.Context, s *vault.Store, rel, supplied string) (string, error) {
	res, err := s.HashFile(ctx, rel, vault.MaxStoredDocumentBytes)
	if err != nil {
		return "", err
	}
	if supplied != "" && supplied != res.SHA256 {
		return "", invalid("reviewer.ref.sha256 differs from the digest of the file")
	}
	return res.SHA256, nil
}

func (p *VaultProvider) callLifecycleSet(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "to", "expected_revision", "actor", "fd", "reason", "reviewer"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, ref); err != nil {
		return nil, err
	}
	expected, err := revArg(a, "expected_revision")
	if err != nil {
		return nil, err
	}
	to, err := a.required("to")
	if err != nil {
		return nil, err
	}
	if !slices.Contains(storedStatuses, to) {
		return nil, invalid("to must be one of the stored statuses")
	}
	reason, err := a.str("reason")
	if err != nil {
		return nil, err
	}
	actor, err := actorArg(a)
	if err != nil {
		return nil, err
	}
	var reviewer *contract.Reviewer
	if a.has("reviewer") {
		if reviewer, err = p.parseReviewer(ctx, a.m["reviewer"]); err != nil {
			return nil, err
		}
	}
	ops, err := p.ops()
	if err != nil {
		return nil, err
	}
	return ops.SetLifecycle(ctx, ref, to, reason, reviewer, expected, actor)
}

// SetLifecycle applies one stored transition under the expected lifecycle
// revision and returns the lifecycle view plus the appended entry.
func (o ContractOps) SetLifecycle(ctx context.Context, ref contract.Ref, to, reason string, reviewer *contract.Reviewer, expected string, actor contract.Actor) (map[string]any, error) {
	now := o.now()
	var lc *contract.Lifecycle
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		var err error
		lc, _, err = contract.Transition(ctx, tx, o.Env, contract.TransitionRequest{
			Ref: ref, To: to, Actor: actor, Reason: reason, Reviewer: reviewer, ExpectedRevision: expected, Now: now})
		return err
	})
	if err != nil {
		return nil, err
	}
	v, err := contract.LifecycleView(ctx, o.Store, o.Env, ref)
	if err != nil {
		return nil, err
	}
	if lc != nil && len(lc.History) > 0 {
		raw, err := json.Marshal(lc.History[len(lc.History)-1])
		if err != nil {
			return nil, vault.Errorf(vault.CodeIO, "encode entry")
		}
		var entry any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&entry)
		v["entry"] = entry
	}
	return v, nil
}

func (p *VaultProvider) callContractExport(ctx context.Context, a args) (any, error) {
	if err := a.only("fd", "id"); err != nil {
		return nil, err
	}
	fd, err := p.fdID(a, "fd")
	if err != nil {
		return nil, err
	}
	id, err := p.sddID(a, "id")
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: id}); err != nil {
		return nil, err
	}
	ops, err := p.ops()
	if err != nil {
		return nil, err
	}
	return ops.Export(ctx, fd, id)
}

// Export returns the bundle of a ready SDD with its digest and the contract
// revisions it was computed from (read under the lock, so they match).
func (o ContractOps) Export(ctx context.Context, fd, id string) (map[string]any, error) {
	var out map[string]any
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		b, err := contract.Bundle(ctx, tx.Store, o.Env, fd, id)
		if err != nil {
			return err
		}
		sp, err := contract.Load(ctx, tx.Store, o.Env.Validator, contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: id})
		if err != nil {
			return err
		}
		fp, err := contract.Load(ctx, tx.Store, o.Env.Validator, contract.Ref{Kind: vault.DocFD, FD: fd})
		if err != nil {
			return err
		}
		out = map[string]any{"fd": fd, "id": id, "contract_revision": sp.ContractRevision,
			"fd_contract_revision": fp.ContractRevision, "bundle_sha256": contract.BundleSHA256(b), "bundle_json": string(b)}
		return nil
	})
	return out, err
}

func (p *VaultProvider) callContractRevalidate(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "expected_revision", "actor", "fd"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, ref); err != nil {
		return nil, err
	}
	expected, err := revArg(a, "expected_revision")
	if err != nil {
		return nil, err
	}
	actor, err := actorArg(a)
	if err != nil {
		return nil, err
	}
	ops, err := p.ops()
	if err != nil {
		return nil, err
	}
	return ops.Revalidate(ctx, ref, expected, actor)
}

// Revalidate re-pins a stale contract under the expected JSON revision.
func (o ContractOps) Revalidate(ctx context.Context, ref contract.Ref, expected string, actor contract.Actor) (map[string]any, error) {
	now := o.now()
	var res contract.RevalidateResult
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		var err error
		res, err = contract.Revalidate(ctx, tx, o.Env.Validator, ref, expected, actor, now, o.Env.Derived)
		return err
	})
	if err != nil {
		return nil, err
	}
	pair, err := contract.PairView(ctx, o.Store, o.Env, ref)
	if err != nil {
		return nil, err
	}
	return map[string]any{"changed": res.Changed, "changes": contract.ChangesView(res.Changes), "pair": pair}, nil
}

func (p *VaultProvider) callContractRepair(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "id", "fd"); err != nil {
		return nil, err
	}
	ref, err := refArgs(a)
	if err != nil {
		return nil, err
	}
	if err := p.archivedGuard(ctx, ref); err != nil {
		return nil, err
	}
	ops, err := p.ops()
	if err != nil {
		return nil, err
	}
	return ops.Repair(ctx, ref)
}

// Repair recovers an interrupted write of ref under the vault lock.
func (o ContractOps) Repair(ctx context.Context, ref contract.Ref) (map[string]any, error) {
	var rep contract.RepairReport
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		var err error
		rep, err = contract.Repair(ctx, tx, o.Env.Validator, ref)
		return err
	})
	if err != nil {
		return nil, err
	}
	return contract.RepairView(rep), nil
}
