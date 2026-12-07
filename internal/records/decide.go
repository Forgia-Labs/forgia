package records

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Decide records the decision of an attempt (decision.json). The bindings to
// the stored digests are computed by the server.
func Decide(ctx context.Context, tx *vault.Tx, k Kit, r PayloadRequest) (*Result, error) {
	return writeRecord(ctx, tx, k, decideSpec, r)
}

var decideSpec = writeSpec{
	kind:        KindDecision,
	needAttempt: true,
	rel: func(c *wctx) string {
		return path.Join(attemptDir(c.fd, c.sdd, c.attempt), fileDecision)
	},
	guard: func(c *wctx) ([]contract.Issue, error) {
		var p DecisionPayload
		if err := json.Unmarshal(c.canon, &p); err != nil {
			return nil, vault.Errorf(vault.CodeIO, "a validated payload does not decode")
		}
		a := c.att
		var out []contract.Issue
		if a.Decision != nil {
			out = append(out, issue(RuleAttemptDecided, a.Dir+"/"+fileDecision, "", "the attempt is already decided", "nothing to do"))
		}
		if n := len(a.Reviews); p.ReviewedRounds != n {
			out = append(out, issue(RuleReviewsChanged, "", "/reviewed_rounds",
				fmt.Sprintf("the decision saw %d review rounds but %d are stored", p.ReviewedRounds, n), "read the attempt again and decide on what is stored"))
		}
		switch p.Decision {
		case "rejected":
			if strings.TrimSpace(p.Reason) == "" {
				out = append(out, issue(RuleReasonRequired, "", "/reason", "a rejection needs a non-blank reason", "state why the attempt is rejected"))
			}
		case "accepted":
			rep := a.ReportDoc
			switch {
			case rep == nil:
				out = append(out, issue(RuleReportNotDelivered, a.Dir+"/"+fileReport, "", "the attempt has no report", "only a delivered report can be accepted"))
			case rep.Payload.Outcome != "delivered":
				out = append(out, issue(RuleReportNotDelivered, a.Dir+"/"+fileReport, "/payload/outcome", "the report outcome is not delivered", "only a delivered report can be accepted"))
			}
			if n := len(a.ReviewDocs); n == 0 || a.ReviewDocs[n-1] == nil || a.ReviewDocs[n-1].Payload.Verdict != "accept" {
				out = append(out, issue(RuleReviewNotAccept, "", "", "the latest review does not have the verdict accept", "a reviewer accepts first"))
			}
			if c.sp == nil || c.sp.JSON == nil || c.sp.ContractRevision != a.Doc.Consumed.ContractRevision {
				out = append(out, issue(RuleAttemptOutdated, a.Dir+"/"+fileAttempt, "", "the attempt consumed an older contract revision than the current one", "reject the attempt; mark the SDD ready again and open a new attempt"))
			}
			if rep != nil && p.Actor.Name == rep.Payload.Actor.Name {
				out = append(out, issue(RuleDeciderNotIndep, "", "/actor/name", "the decider has the same declared name as the executor", "a different actor accepts"))
			}
		}
		return out, nil
	},
	extra: func(c *wctx) (map[string]any, error) {
		a := c.att
		b := Bindings{ContractRevision: a.Doc.Consumed.ContractRevision, ReviewSHA256: make([]string, 0, len(a.Reviews))}
		if a.Report != nil {
			b.ReportSHA256 = a.Report.SHA
			cr := a.ReportDoc.Payload.CodeRevision
			b.CodeRevision = &cr
		}
		for _, r := range a.Reviews {
			b.ReviewSHA256 = append(b.ReviewSHA256, r.SHA)
		}
		return map[string]any{"bindings": b}, nil
	},
}
