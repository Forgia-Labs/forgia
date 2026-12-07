package records

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// parsePayload parses and validates a client payload for kind and returns the
// parsed tree and its canonical bytes. Failures are invalid_input.
func (s *Schemas) parsePayload(k Kind, raw []byte) (*contract.Value, []byte, error) {
	tree, is := parseDoc(raw, MaxRecordBytes)
	if is != nil {
		return nil, nil, payloadError(is)
	}
	if is := s.ValidatePayload(k, tree); len(is) > 0 {
		return nil, nil, payloadError(is)
	}
	return tree, tree.Serialize(), nil
}

// buildRecord returns the stored bytes of a record: Canonical(envelope)+"\n".
// extra holds the server fields of the kind (sequence and consumed, or
// bindings). A record above MaxRecordBytes is document_too_large.
func buildRecord(k Kind, fd, sdd string, payload []byte, at time.Time, extra map[string]any) ([]byte, error) {
	doc := map[string]any{
		"schema":      k.Schema(),
		"fd":          fd,
		"sdd":         sdd,
		"payload":     json.RawMessage(payload),
		"recorded_at": formatTime(at),
		"attestation": Attestation,
	}
	for key, v := range extra {
		doc[key] = v
	}
	c, err := contract.CanonicalOf(doc)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the record cannot be canonicalized")
	}
	c = append(c, '\n')
	if len(c) > MaxRecordBytes {
		return nil, &IssueError{Code: vault.CodeInvalidInput, Details: []contract.Issue{issue(RuleDocumentTooLarge, "", "",
			"the record exceeds the 1 MiB limit", "shorten the payload or reference evidence as an artifact")}}
	}
	return c, nil
}

// payloadOf extracts the canonical payload bytes of a stored record tree.
func payloadOf(tree *contract.Value) []byte {
	if p := tree.Get("payload"); p != nil {
		return p.Serialize()
	}
	return nil
}

// wctx is the context of one write: the parsed request and what was loaded
// under the lock.
type wctx struct {
	ctx     context.Context
	tx      *vault.Tx
	k       Kit
	fd, sdd string
	attempt string
	tree    *contract.Value
	canon   []byte
	now     time.Time
	sp, fp  *contract.Pair
	st      *sddState
	att     *attemptRec
}

// writeSpec describes one record kind of the generic write pipeline.
type writeSpec struct {
	kind Kind
	// rel returns the project-relative target file of the request.
	rel func(c *wctx) string
	// guard returns every blocker (nothing means allowed).
	guard func(c *wctx) ([]contract.Issue, error)
	// extra returns the server fields of the stored envelope.
	extra func(c *wctx) (map[string]any, error)
	// needAttempt requires a committed attempt named by the payload.
	needAttempt bool
}

func (c *wctx) loadPairs() error {
	var err error
	if c.sp, _, err = contract.LoadForWrite(c.ctx, c.tx, c.k.Env.Validator, contract.Ref{Kind: vault.DocSDD, FD: c.fd, SDD: c.sdd}); err != nil {
		return err
	}
	c.fp, _, err = contract.LoadForWrite(c.ctx, c.tx, c.k.Env.Validator, contract.Ref{Kind: vault.DocFD, FD: c.fd})
	return err
}

// existing is step 2 of every write: when the target record exists, an
// identical canonical payload returns the stored record unchanged (no other
// rule runs) and a different one is conflict. The second result reports that
// the request was answered.
func (c *wctx) existing(kind Kind, rel string) (*Result, bool, error) {
	doc, err := c.tx.ReadFile(c.ctx, rel, MaxRecordBytes)
	switch {
	case err == nil:
	case vault.IsNotFound(err):
		return nil, false, nil
	case tooLarge(err):
		return nil, false, &contract.PreconditionError{Details: []contract.Issue{issue(RuleDocumentTooLarge, rel, "",
			"the stored record exceeds the 1 MiB limit", "restore the record from a backup")}}
	default:
		return nil, false, err
	}
	tree, perr := contract.ParseStrict(doc.Data)
	if perr != nil {
		return nil, false, &contract.PreconditionError{Details: []contract.Issue{issue(RuleAttemptCorrupt, rel, "",
			"the stored record cannot be parsed", "restore the record from a backup")}}
	}
	same := bytes.Equal(payloadOf(tree), c.canon)
	if h := tree.Get("fd"); same && (h == nil || h.Str != c.fd) {
		same = false
	}
	if h := tree.Get("sdd"); same && (h == nil || h.Str != c.sdd) {
		same = false
	}
	if !same {
		return nil, false, vault.Errorf(vault.CodeConflict, "a record with a different payload already exists at %s", rel)
	}
	rf := &recFile{Name: path.Base(rel), Rel: rel, Data: doc.Data, SHA: doc.Revision, Tree: tree, OK: true}
	res := resultFrom(kind, c.fd, c.sdd, c.attempt, rf, false)
	st, err := loadSDDMode(c.ctx, c.tx.Store, c.k.Schemas, c.fd, c.sdd, false)
	if err != nil {
		return nil, false, err
	}
	if res.ViewStale, err = viewStale(c.ctx, c.tx.Store, c.k, st); err != nil {
		return nil, false, err
	}
	return res, true, nil
}

// finish writes the record, regenerates the view (a view failure is not an
// error of the operation: view_stale and a warning) and builds the result.
func (c *wctx) finish(kind Kind, rel string, data []byte) (*Result, error) {
	doc, err := c.tx.Create(c.ctx, rel, data)
	if err != nil {
		return nil, err
	}
	tree, perr := contract.ParseStrict(doc.Data)
	if perr != nil {
		return nil, vault.Errorf(vault.CodeIO, "a written record cannot be parsed")
	}
	rf := &recFile{Name: path.Base(rel), Rel: rel, Data: doc.Data, SHA: doc.Revision, Tree: tree, OK: true}
	res := resultFrom(kind, c.fd, c.sdd, c.attempt, rf, true)
	c.renderView(res)
	return res, nil
}

func (c *wctx) renderView(res *Result) {
	if _, err := RenderWrite(c.ctx, c.tx, c.k, c.fd, c.sdd); err != nil {
		res.ViewStale = true
		res.Warnings = append(res.Warnings, fmt.Sprintf("WORKLOG.md could not be written (%s); records are authoritative, run forgia attempt render", vault.CodeOf(err)))
	}
}

// writeRecord is the generic write pipeline of report, review, decide and
// finalize (section 3 of SDD-004): schema and canonicalization, the
// identical-payload check, scan and path rules, recovery and loading with the
// strict check, guards collected into one error, the write, the view.
func writeRecord(ctx context.Context, tx *vault.Tx, k Kit, spec writeSpec, req PayloadRequest) (*Result, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	if err := validateSDDRef(req.FD, req.SDD); err != nil {
		return nil, err
	}
	if req.Now.IsZero() {
		return nil, invalid("", "", "now is required: the recording time is taken from the request only")
	}
	tree, canon, err := k.Schemas.parsePayload(spec.kind, req.Payload)
	if err != nil {
		return nil, err
	}
	c := &wctx{ctx: ctx, tx: tx, k: k, fd: req.FD, sdd: req.SDD, tree: tree, canon: canon, now: req.Now,
		attempt: tree.Get("attempt").Str}
	rel := spec.rel(c)
	if res, done, err := c.existing(spec.kind, rel); done || err != nil {
		return res, err
	}
	if err := scanError(ScanPayload(spec.kind, tree)); err != nil {
		return nil, err
	}
	if err := checkPayloadRefs(ctx, tx.Store, tree); err != nil {
		return nil, err
	}
	if err := c.loadPairs(); err != nil {
		return nil, err
	}
	if c.st, err = strictState(ctx, tx.Store, k.Schemas, c.fd, c.sdd); err != nil {
		return nil, err
	}
	if spec.needAttempt {
		if c.att = c.st.find(c.attempt); c.att == nil {
			if inc := c.st.findIncomplete(c.attempt); inc != nil {
				return nil, blockersError([]contract.Issue{issue(RuleAttemptIncomplete, inc.Dir, "",
					"the attempt directory has no attempt.json: it is incomplete", "repeat the identical attempt_open or run forgia attempt repair")})
			}
			return nil, blockersError([]contract.Issue{issue(RuleAttemptMissing, attemptDir(c.fd, c.sdd, c.attempt), "/attempt",
				"no committed attempt has this id", "open the attempt first")})
		}
	}
	blockers, err := spec.guard(c)
	if err != nil {
		return nil, err
	}
	if err := blockersError(blockers); err != nil {
		return nil, err
	}
	extra, err := spec.extra(c)
	if err != nil {
		return nil, err
	}
	data, err := buildRecord(spec.kind, c.fd, c.sdd, canon, c.now, extra)
	if err != nil {
		return nil, err
	}
	return c.finish(spec.kind, rel, data)
}
