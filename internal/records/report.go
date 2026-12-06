package records

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Report records the executor report of an attempt (executor-report.json).
func Report(ctx context.Context, tx *vault.Tx, k Kit, r PayloadRequest) (*Result, error) {
	return writeRecord(ctx, tx, k, reportSpec, r)
}

var reportSpec = writeSpec{
	kind:        KindReport,
	needAttempt: true,
	rel: func(c *wctx) string {
		return path.Join(attemptDir(c.fd, c.sdd, c.attempt), fileReport)
	},
	guard: func(c *wctx) ([]contract.Issue, error) {
		var p ReportPayload
		if err := json.Unmarshal(c.canon, &p); err != nil {
			return nil, vault.Errorf(vault.CodeIO, "a validated payload does not decode")
		}
		a := c.att
		var out []contract.Issue
		rel := a.Dir
		if a.Decision != nil {
			out = append(out, issue(RuleAttemptDecided, rel+"/"+fileDecision, "", "the attempt is decided: no further report", "open a new attempt after the contract is ready again"))
		}
		if p.ContractRevision != a.Doc.Consumed.ContractRevision {
			out = append(out, issue(RuleConsumedMismatch, rel+"/"+fileAttempt, "/contract_revision",
				"the report names another contract revision than the attempt consumed", "report the consumed contract revision"))
		}
		ids, err := a.acceptanceIDs()
		if err != nil {
			return nil, err
		}
		out = append(out, criteriaGuard(p, ids)...)
		return out, nil
	},
	extra: func(c *wctx) (map[string]any, error) { return nil, nil },
}

// criteriaGuard applies the criteria rules of a report: ids known and unique;
// for delivered every consumed acceptance id exactly once.
func criteriaGuard(p ReportPayload, ids []string) []contract.Issue {
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	seen := map[string]bool{}
	var out []contract.Issue
	for i, c := range p.Criteria {
		ptr := fmt.Sprintf("/criteria/%d/id", i)
		switch {
		case !known[c.ID]:
			out = append(out, issue(RuleCriteriaIncomplete, "", ptr, "the criterion id is not an acceptance id of the consumed SDD", "use the acceptance ids of the consumed contract"))
		case seen[c.ID]:
			out = append(out, issue(RuleCriteriaIncomplete, "", ptr, "the criterion id appears twice", "report each acceptance id once"))
		}
		seen[c.ID] = true
	}
	if p.Outcome == "delivered" {
		var missing []string
		for _, id := range ids {
			if !seen[id] {
				missing = append(missing, id)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			out = append(out, issue(RuleCriteriaIncomplete, "", "/criteria",
				fmt.Sprintf("a delivered report must cover every acceptance id of the consumed SDD; %d missing, first %s", len(missing), missing[0]),
				"add a claim for each acceptance id"))
		}
	}
	return out
}
