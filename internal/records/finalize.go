package records

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Finalize records the finalization of an SDD (finalization.json).
func Finalize(ctx context.Context, tx *vault.Tx, k Kit, r PayloadRequest) (*Result, error) {
	return writeRecord(ctx, tx, k, finalizeSpec, r)
}

var finalizeSpec = writeSpec{
	kind: KindFinalization,
	rel:  func(c *wctx) string { return finalizationPath(c.fd, c.sdd) },
	guard: func(c *wctx) ([]contract.Issue, error) {
		var p FinalizationPayload
		if err := json.Unmarshal(c.canon, &p); err != nil {
			return nil, vault.Errorf(vault.CodeIO, "a validated payload does not decode")
		}
		var out []contract.Issue
		r := p.Retrospective
		if strings.TrimSpace(r.Worked) == "" && strings.TrimSpace(r.DidntWork) == "" && strings.TrimSpace(r.Suggest) == "" {
			out = append(out, issue(RuleRetrospectiveEmpty, "", "/retrospective", "the retrospective has no non-blank part", "state what worked, what did not or a suggestion"))
		}
		top := c.st.latest()
		a := c.st.find(p.Attempt)
		switch {
		case a == nil:
			out = append(out, issue(RuleDecisionMissing, attemptDir(c.fd, c.sdd, p.Attempt), "/attempt", "no committed attempt has this id", "finalize the latest accepted attempt"))
		case top != nil && a != top:
			out = append(out, issue(RuleNotLatestAttempt, a.Dir, "/attempt", "only the attempt with the highest sequence can be finalized", "finalize "+top.ID))
		case a.Decision == nil:
			out = append(out, issue(RuleDecisionMissing, a.Dir+"/"+fileDecision, "/attempt", "the attempt has no decision", "decide the attempt first"))
		case a.DecisionDoc.Payload.Decision != "accepted":
			out = append(out, issue(RuleDecisionNotAccepted, a.Dir+"/"+fileDecision, "/attempt", "the decision is not accepted", "only an accepted attempt is finalized"))
		default:
			if a.Decision.SHA != p.DecisionSHA256 {
				out = append(out, issue(RuleDecisionHashMismatch, a.Dir+"/"+fileDecision, "/decision_sha256", "the digest does not match the stored decision", "quote record_sha256 of the decision result"))
			}
			cur := ""
			if c.sp != nil {
				cur = c.sp.ContractRevision
			}
			if b := a.DecisionDoc.Bindings.ContractRevision; b != cur || b != p.ContractRevision {
				out = append(out, issue(RuleContractChanged, a.Dir+"/"+fileDecision, "/contract_revision",
					"the accepted decision is not bound to the current contract revision named by the payload",
					"contract_revalidate or mark the SDD ready again, then open a new attempt"))
			}
		}
		iss, err := finalizeSDDGuards(c)
		return append(out, iss...), err
	},
	extra: func(c *wctx) (map[string]any, error) { return nil, nil },
}

// finalizeSDDGuards checks the state of the SDD and its parent FD.
func finalizeSDDGuards(c *wctx) ([]contract.Issue, error) {
	var out []contract.Issue
	rep, err := contract.ValidateSDD(c.ctx, c.tx.Store, c.k.Env, c.fd, c.sdd)
	if err != nil {
		return nil, err
	}
	for _, i := range rep.Issues {
		if i.Severity == contract.SeverityError {
			out = append(out, i)
		}
	}
	if rep.Stale {
		out = append(out, issue(RuleSDDStale, contract.SDDFiles(c.fd, c.sdd).JSON, "", "a recorded pin no longer matches the current sources", "contract_revalidate, mark the SDD ready again and open a new attempt"))
	}
	sref := contract.Ref{Kind: vault.DocSDD, FD: c.fd, SDD: c.sdd}
	lc, _, _, err := contract.LoadLifecycle(c.ctx, c.tx.Store, c.k.Env.Validator, sref)
	if err != nil {
		return nil, err
	}
	if lc != nil && lc.Status == contract.StatusCancelled {
		out = append(out, issue(RuleSDDCancelled, sref.Paths().Lifecycle, "", "the SDD is cancelled", "nothing to do"))
	}
	fref := contract.Ref{Kind: vault.DocFD, FD: c.fd}
	flc, _, _, err := contract.LoadLifecycle(c.ctx, c.tx.Store, c.k.Env.Validator, fref)
	if err != nil {
		return nil, err
	}
	if flc != nil {
		switch flc.Status {
		case contract.StatusRejected, contract.StatusAbandoned, contract.StatusClosed:
			out = append(out, issue(RuleFDTerminal, fref.Paths().Lifecycle, "", "the parent FD is "+flc.Status, "nothing to do"))
		}
	}
	return out, nil
}
