package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// recordsState holds the record schemas of a provider, compiled once.
type recordsState struct {
	once sync.Once
	sc   *records.Schemas
	err  error
}

func (p *VaultProvider) recordSchemas() (*records.Schemas, error) {
	p.rec.once.Do(func() { p.rec.sc, p.rec.err = records.NewSchemas(forgia.SchemasFS()) })
	return p.rec.sc, p.rec.err
}

// brokenDerived answers every question with err: used only when the record
// schemas cannot be compiled, so nothing advances on a broken installation.
type brokenDerived struct{ err error }

func (b brokenDerived) AttemptsPresent(string, string) (bool, error)     { return false, b.err }
func (b brokenDerived) UndecidedAttempt(string, string) (bool, error)    { return false, b.err }
func (b brokenDerived) AcceptedFor(string, string, string) (bool, error) { return false, b.err }
func (b brokenDerived) Finalized(string, string) (bool, error)           { return false, b.err }
func (b brokenDerived) Archived(string) (string, string, bool, error)    { return "", "", false, b.err }
func (b brokenDerived) SteeringEvidence(string, string, string) (contract.SteeringEvidence, error) {
	return contract.SteeringEvidence{}, b.err
}

// recordsOps builds the shared operations of this provider (one Kit).
func (p *VaultProvider) recordsOps() (RecordsOps, error) {
	env, err := p.env()
	if err != nil {
		return RecordsOps{}, err
	}
	sc, err := p.recordSchemas()
	if err != nil {
		return RecordsOps{}, err
	}
	return RecordsOps{Store: p.store, Kit: records.Kit{Env: env, Schemas: sc}, Now: p.now}, nil
}

// RecordsOps are the record operations shared by the MCP tools and the CLI:
// every write runs the library under the vault lock and returns the result
// map built by records.ResultView; the clock is read once per call.
type RecordsOps struct {
	Store *vault.Store
	Kit   records.Kit
	Now   func() time.Time
}

func (o RecordsOps) now() time.Time { return o.Now().UTC().Truncate(time.Second) }

func (o RecordsOps) write(ctx context.Context, fn func(tx *vault.Tx) (*records.Result, error)) (map[string]any, error) {
	var res *records.Result
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		var err error
		res, err = fn(tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return records.ResultView(res), nil
}

// Open opens an attempt.
func (o RecordsOps) Open(ctx context.Context, r records.OpenRequest) (map[string]any, error) {
	r.Now = o.now()
	return o.write(ctx, func(tx *vault.Tx) (*records.Result, error) { return records.Open(ctx, tx, o.Kit, r) })
}

// Report, Review, Decide and Finalize write one payload record.
func (o RecordsOps) Report(ctx context.Context, fd, sdd string, payload []byte) (map[string]any, error) {
	return o.payload(ctx, records.Report, fd, sdd, payload)
}
func (o RecordsOps) Review(ctx context.Context, fd, sdd string, payload []byte) (map[string]any, error) {
	return o.payload(ctx, records.Review, fd, sdd, payload)
}
func (o RecordsOps) Decide(ctx context.Context, fd, sdd string, payload []byte) (map[string]any, error) {
	return o.payload(ctx, records.Decide, fd, sdd, payload)
}
func (o RecordsOps) Finalize(ctx context.Context, fd, sdd string, payload []byte) (map[string]any, error) {
	return o.payload(ctx, records.Finalize, fd, sdd, payload)
}

// SteeringRecheck records a steering recheck of a delivered attempt
// (FD-015). Results and refusals are those of records.SteeringRecheck.
func (o RecordsOps) SteeringRecheck(ctx context.Context, fd, sdd string, payload []byte) (map[string]any, error) {
	return o.payload(ctx, records.SteeringRecheck, fd, sdd, payload)
}

type payloadFn func(context.Context, *vault.Tx, records.Kit, records.PayloadRequest) (*records.Result, error)

func (o RecordsOps) payload(ctx context.Context, fn payloadFn, fd, sdd string, payload []byte) (map[string]any, error) {
	req := records.PayloadRequest{FD: fd, SDD: sdd, Payload: payload, Now: o.now()}
	return o.write(ctx, func(tx *vault.Tx) (*records.Result, error) { return fn(ctx, tx, o.Kit, req) })
}

// Show returns the attempt_get shape.
func (o RecordsOps) Show(ctx context.Context, fd, sdd, attempt string) (map[string]any, error) {
	return records.Show(ctx, o.Store, o.Kit, fd, sdd, attempt)
}

// List returns the attempt_list shape.
func (o RecordsOps) List(ctx context.Context, fd, sdd string) (map[string]any, error) {
	return records.List(ctx, o.Store, o.Kit, fd, sdd)
}

// Render regenerates WORKLOG.md under the lock: {path, written, replaced_sha256?}.
func (o RecordsOps) Render(ctx context.Context, fd, sdd string) (map[string]any, error) {
	var out map[string]any
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		var err error
		out, err = records.RenderWrite(ctx, tx, o.Kit, fd, sdd)
		return err
	})
	return out, err
}

// Repair removes Forgia's own uncommitted attempt files under the lock.
func (o RecordsOps) Repair(ctx context.Context, fd, sdd string) (map[string]any, error) {
	var out map[string]any
	err := o.Store.WithLock(ctx, func(tx *vault.Tx) error {
		var err error
		out, err = records.RepairAttempts(ctx, tx, o.Kit, fd, sdd)
		return err
	})
	return out, err
}

// --- tools ---

func recordRefProps() map[string]any {
	return map[string]any{"fd": prop("string", "Parent FD identifier"), "sdd": prop("string", "SDD identifier")}
}

func payloadProp(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc + " The actor of the record is inside the payload. " + numbersNote}
}

// recordsTools are the eight record tools (ordinary mode only).
func (p *VaultProvider) recordsTools() []ToolDefinition {
	ref := recordRefProps()
	return []ToolDefinition{
		tool("attempt_open", "Open an attempt of a ready SDD: recomputes the bundle, copies the consumed contract files and writes attempt.json; an identical repeat returns the stored record",
			strictSchema(withProps(ref, map[string]any{
				"attempt_id":        prop("string", "Attempt identifier: [a-z0-9][a-z0-9._-]{0,63}"),
				"contract_revision": revProp("Current SDD contract revision (lowercase SHA-256)"),
				"bundle_sha256":     prop("string", "Optional digest of the bundle as exported; a stale digest is a conflict"),
				"supersedes":        prop("string", "The previous attempt id; required once a committed attempt exists"),
				"actor":             actorProp(),
			}), "fd", "sdd", "attempt_id", "contract_revision", "actor")),
		tool("attempt_report", "Record the executor report of an attempt (outcome, changes, tests, criteria, escalations, artifacts); an identical repeat returns the stored record",
			strictSchema(withProps(ref, map[string]any{"payload": payloadProp("Executor report payload (forgia.executor-report/v1 payload).")}), "fd", "sdd", "payload")),
		tool("attempt_review", "Record one review round of an attempt by a reviewer other than the executor",
			strictSchema(withProps(ref, map[string]any{"payload": payloadProp("Review payload (forgia.review/v1 payload).")}), "fd", "sdd", "payload")),
		tool("attempt_decide", "Record the accept or reject decision of an attempt; acceptance is a recorded claim, never a verified signature",
			strictSchema(withProps(ref, map[string]any{"payload": payloadProp("Decision payload (forgia.decision/v1 payload).")}), "fd", "sdd", "payload")),
		tool("sdd_finalize", "Finalize an SDD whose latest attempt is accepted: records the retrospective in finalization.json",
			strictSchema(withProps(ref, map[string]any{"payload": payloadProp("Finalization payload (forgia.finalization/v1 payload).")}), "fd", "sdd", "payload")),
		tool("attempt_steering_recheck", "Record a steering recheck: a reviewer other than the executor checked the delivered artifact of an attempt again against the selected revision of a verify-only guide. Refused with steering_unselected when the project selects no steering; an identical repeat returns the stored record",
			strictSchema(withProps(ref, map[string]any{"payload": payloadProp("Steering recheck payload (forgia.steering-recheck/v1 payload).")}), "fd", "sdd", "payload")),
		tool("attempt_get", "Get one attempt with its records, state, verification result and issues",
			strictSchema(withProps(ref, map[string]any{"attempt_id": prop("string", "Attempt identifier")}), "fd", "sdd", "attempt_id")),
		tool("attempt_list", "List the attempts of an SDD with state, rounds, verification result and issues",
			strictSchema(ref, "fd", "sdd")),
	}
}

// dispatchRecords routes the record tools (ordinary mode only).
func (p *VaultProvider) dispatchRecords(ctx context.Context, tool string, a args) (result any, handled bool, err error) {
	var fn func(context.Context, args) (any, error)
	switch tool {
	case "attempt_open":
		fn = p.callAttemptOpen
	case "attempt_report":
		fn = func(ctx context.Context, a args) (any, error) { return p.callPayload(ctx, a, RecordsOps.Report) }
	case "attempt_review":
		fn = func(ctx context.Context, a args) (any, error) { return p.callPayload(ctx, a, RecordsOps.Review) }
	case "attempt_decide":
		fn = func(ctx context.Context, a args) (any, error) { return p.callPayload(ctx, a, RecordsOps.Decide) }
	case "sdd_finalize":
		fn = func(ctx context.Context, a args) (any, error) { return p.callPayload(ctx, a, RecordsOps.Finalize) }
	case "attempt_steering_recheck":
		fn = func(ctx context.Context, a args) (any, error) {
			return p.callPayload(ctx, a, RecordsOps.SteeringRecheck)
		}
	case "attempt_get":
		fn = p.callAttemptGet
	case "attempt_list":
		fn = p.callAttemptList
	default:
		return nil, false, nil
	}
	if p.authoring() {
		return nil, false, nil
	}
	res, err := fn(ctx, a)
	return res, true, err
}

func (p *VaultProvider) recordRef(a args) (fd, sdd string, err error) {
	if fd, err = p.fdID(a, "fd"); err != nil {
		return "", "", err
	}
	sdd, err = p.sddID(a, "sdd")
	return fd, sdd, err
}

func (p *VaultProvider) callAttemptOpen(ctx context.Context, a args) (any, error) {
	if err := a.only("fd", "sdd", "attempt_id", "contract_revision", "bundle_sha256", "supersedes", "actor"); err != nil {
		return nil, err
	}
	fd, sdd, err := p.recordRef(a)
	if err != nil {
		return nil, err
	}
	attempt, err := a.required("attempt_id")
	if err != nil {
		return nil, err
	}
	rev, err := a.required("contract_revision")
	if err != nil {
		return nil, err
	}
	if vault.ValidateRevision(rev) != nil {
		return nil, invalid("contract_revision must be a lowercase SHA-256 hex digest")
	}
	bundle, err := a.str("bundle_sha256")
	if err != nil {
		return nil, err
	}
	supersedes, err := a.str("supersedes")
	if err != nil {
		return nil, err
	}
	actor, err := actorArg(a)
	if err != nil {
		return nil, err
	}
	ops, err := p.recordsOps()
	if err != nil {
		return nil, err
	}
	return ops.Open(ctx, records.OpenRequest{FD: fd, SDD: sdd, Attempt: attempt, ContractRevision: rev,
		BundleSHA256: bundle, Supersedes: supersedes, Actor: actor})
}

// payloadArg re-serializes the payload object without HTML escaping.
func payloadArg(a args) ([]byte, error) {
	raw, ok := a.m["payload"]
	if !ok {
		return nil, invalid("payload is required")
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, invalid("payload must be an object")
	}
	n, err := normalizeNumbers(m, 0)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(n); err != nil {
		return nil, invalid("payload cannot be encoded")
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (p *VaultProvider) callPayload(ctx context.Context, a args, op func(RecordsOps, context.Context, string, string, []byte) (map[string]any, error)) (any, error) {
	if err := a.only("fd", "sdd", "payload"); err != nil {
		return nil, err
	}
	fd, sdd, err := p.recordRef(a)
	if err != nil {
		return nil, err
	}
	payload, err := payloadArg(a)
	if err != nil {
		return nil, err
	}
	ops, err := p.recordsOps()
	if err != nil {
		return nil, err
	}
	return op(ops, ctx, fd, sdd, payload)
}

func (p *VaultProvider) callAttemptGet(ctx context.Context, a args) (any, error) {
	if err := a.only("fd", "sdd", "attempt_id"); err != nil {
		return nil, err
	}
	fd, sdd, err := p.recordRef(a)
	if err != nil {
		return nil, err
	}
	attempt, err := a.required("attempt_id")
	if err != nil {
		return nil, err
	}
	ops, err := p.recordsOps()
	if err != nil {
		return nil, err
	}
	return ops.Show(ctx, fd, sdd, attempt)
}

func (p *VaultProvider) callAttemptList(ctx context.Context, a args) (any, error) {
	if err := a.only("fd", "sdd"); err != nil {
		return nil, err
	}
	fd, sdd, err := p.recordRef(a)
	if err != nil {
		return nil, err
	}
	ops, err := p.recordsOps()
	if err != nil {
		return nil, err
	}
	return ops.List(ctx, fd, sdd)
}
