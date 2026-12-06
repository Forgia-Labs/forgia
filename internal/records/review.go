package records

import (
	"context"
	"encoding/json"
	"fmt"
	"path"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Review records one review round of an attempt (review-NN.json).
func Review(ctx context.Context, tx *vault.Tx, k Kit, r PayloadRequest) (*Result, error) {
	return writeRecord(ctx, tx, k, reviewSpec, r)
}

var reviewSpec = writeSpec{
	kind:        KindReview,
	needAttempt: true,
	rel: func(c *wctx) string {
		round := int(c.tree.Get("round").Int)
		return path.Join(attemptDir(c.fd, c.sdd, c.attempt), ReviewFile(round))
	},
	guard: func(c *wctx) ([]contract.Issue, error) {
		var p ReviewPayload
		if err := json.Unmarshal(c.canon, &p); err != nil {
			return nil, vault.Errorf(vault.CodeIO, "a validated payload does not decode")
		}
		a := c.att
		var out []contract.Issue
		if a.Decision != nil {
			out = append(out, issue(RuleAttemptDecided, a.Dir+"/"+fileDecision, "", "the attempt is decided: no further review", "open a new attempt after the contract is ready again"))
		}
		if n := len(a.Reviews); p.Round > n+1 {
			out = append(out, issue(RuleRoundGap, "", "/round", fmt.Sprintf("round %d skips ahead: the next round is %d", p.Round, n+1), "review the next round"))
		}
		rep := a.ReportDoc
		if rep == nil {
			return append(out, issue(RuleReportMissing, a.Dir+"/"+fileReport, "", "the attempt has no report yet", "the executor reports first")), nil
		}
		if p.Reviewed.ReportSHA256 != a.Report.SHA {
			out = append(out, issue(RuleReviewBinding, "", "/reviewed/report_sha256", "the review does not bind the stored report digest", "quote record_sha256 of the report result"))
		}
		if p.Reviewed.ContractRevision != rep.Payload.ContractRevision {
			out = append(out, issue(RuleReviewBinding, "", "/reviewed/contract_revision", "the review names another contract revision than the report", "use the contract revision of the report"))
		}
		if p.Reviewed.CodeRevision != rep.Payload.CodeRevision {
			out = append(out, issue(RuleReviewBinding, "", "/reviewed/code_revision", "the review names another code revision than the report", "use the code revision of the report"))
		}
		if p.Actor.Name == rep.Payload.Actor.Name {
			out = append(out, issue(RuleReviewerNotIndep, "", "/actor/name", "the reviewer has the same declared name as the executor", "a different actor reviews"))
		}
		ids, err := a.acceptanceIDs()
		if err != nil {
			return nil, err
		}
		known := map[string]bool{}
		for _, id := range ids {
			known[id] = true
		}
		seen := map[string]bool{}
		for i, cr := range p.Criteria {
			ptr := fmt.Sprintf("/criteria/%d/id", i)
			if !known[cr.ID] {
				out = append(out, issue(RuleUnknownCriterion, "", ptr, "the criterion id is not an acceptance id of the consumed SDD", "use the acceptance ids of the consumed contract"))
			}
			if seen[cr.ID] {
				out = append(out, issue(RuleDuplicateID, "", ptr, "the criterion id appears twice", "review each criterion once"))
			}
			seen[cr.ID] = true
		}
		return out, nil
	},
	extra: func(c *wctx) (map[string]any, error) { return nil, nil },
}
