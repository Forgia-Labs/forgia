package records

import (
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
)

// Head is the envelope common to every record file.
type Head struct {
	Schema      string `json:"schema"`
	FD          string `json:"fd"`
	SDD         string `json:"sdd"`
	RecordedAt  string `json:"recorded_at"`
	Attestation string `json:"attestation"`
}

// CodeRevision names the code a report or review refers to.
type CodeRevision struct {
	VCS    string `json:"vcs"`
	Commit string `json:"commit"`
	Dirty  bool   `json:"dirty"`
}

// FileDigest is one consumed file of an attempt.
type FileDigest struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Consumed is what an attempt consumed, written by the server.
type Consumed struct {
	ContractRevision   string       `json:"contract_revision"`
	FDContractRevision string       `json:"fd_contract_revision"`
	BundleSHA256       string       `json:"bundle_sha256"`
	Files              []FileDigest `json:"files"`
}

// AttemptPayload is the client part of attempt.json.
type AttemptPayload struct {
	Attempt          string         `json:"attempt"`
	ContractRevision string         `json:"contract_revision"`
	Actor            contract.Actor `json:"actor"`
	BundleSHA256     string         `json:"bundle_sha256,omitempty"`
	Supersedes       string         `json:"supersedes,omitempty"`
}

// AttemptDoc is attempt.json.
type AttemptDoc struct {
	Head
	Payload  AttemptPayload `json:"payload"`
	Sequence int            `json:"sequence"`
	Consumed Consumed       `json:"consumed"`
}

// ReportPayload is the client part of executor-report.json.
type ReportPayload struct {
	Attempt          string         `json:"attempt"`
	ContractRevision string         `json:"contract_revision"`
	Actor            contract.Actor `json:"actor"`
	Outcome          string         `json:"outcome"`
	CodeRevision     CodeRevision   `json:"code_revision"`
	Changes          []struct {
		Path   string `json:"path"`
		Change string `json:"change"`
		SHA256 string `json:"sha256"`
	} `json:"changes"`
	Environment struct {
		OS         string `json:"os"`
		Arch       string `json:"arch"`
		Toolchains []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"toolchains"`
	} `json:"environment"`
	Tests []struct {
		ID       string `json:"id"`
		Command  string `json:"command"`
		Result   string `json:"result"`
		Evidence string `json:"evidence"`
	} `json:"tests"`
	Criteria []struct {
		ID       string `json:"id"`
		Claim    string `json:"claim"`
		Evidence string `json:"evidence"`
	} `json:"criteria"`
	Decisions []struct {
		What string `json:"what"`
		Why  string `json:"why"`
	} `json:"decisions"`
	MissingEvidence []string `json:"missing_evidence"`
	Deviations      []string `json:"deviations"`
	Problems        []string `json:"problems"`
	Escalations     []struct {
		When   string `json:"when"`
		Route  string `json:"route"`
		Status string `json:"status"`
	} `json:"escalations"`
	Artifacts []struct {
		URI         string `json:"uri"`
		Path        string `json:"path"`
		SHA256      string `json:"sha256"`
		Description string `json:"description"`
	} `json:"artifacts"`
}

// ReportDoc is executor-report.json.
type ReportDoc struct {
	Head
	Payload ReportPayload `json:"payload"`
}

// ReviewPayload is the client part of review-NN.json.
type ReviewPayload struct {
	Attempt  string         `json:"attempt"`
	Round    int            `json:"round"`
	Actor    contract.Actor `json:"actor"`
	Reviewed struct {
		ContractRevision string       `json:"contract_revision"`
		CodeRevision     CodeRevision `json:"code_revision"`
		ReportSHA256     string       `json:"report_sha256"`
	} `json:"reviewed"`
	Verdict  string `json:"verdict"`
	Criteria []struct {
		ID       string `json:"id"`
		Verdict  string `json:"verdict"`
		Evidence string `json:"evidence"`
	} `json:"criteria"`
	TestsRerun []struct {
		ID       string `json:"id"`
		Command  string `json:"command"`
		Result   string `json:"result"`
		Evidence string `json:"evidence"`
	} `json:"tests_rerun"`
	Findings []struct {
		Severity string `json:"severity"`
		Text     string `json:"text"`
		Path     string `json:"path"`
	} `json:"findings"`
	Independence struct {
		Statement string `json:"statement"`
	} `json:"independence"`
}

// ReviewDoc is review-NN.json.
type ReviewDoc struct {
	Head
	Payload ReviewPayload `json:"payload"`
}

// DecisionPayload is the client part of decision.json.
type DecisionPayload struct {
	Attempt        string         `json:"attempt"`
	Decision       string         `json:"decision"`
	Actor          contract.Actor `json:"actor"`
	HumanApproval  bool           `json:"human_approval"`
	Reason         string         `json:"reason"`
	ReviewedRounds int            `json:"reviewed_rounds"`
}

// Bindings are the server-computed digests of a decision.
type Bindings struct {
	ContractRevision string        `json:"contract_revision"`
	ReportSHA256     string        `json:"report_sha256,omitempty"`
	ReviewSHA256     []string      `json:"review_sha256"`
	CodeRevision     *CodeRevision `json:"code_revision,omitempty"`
}

// DecisionDoc is decision.json.
type DecisionDoc struct {
	Head
	Payload  DecisionPayload `json:"payload"`
	Bindings Bindings        `json:"bindings"`
}

// FinalizationPayload is the client part of finalization.json.
type FinalizationPayload struct {
	Attempt          string         `json:"attempt"`
	DecisionSHA256   string         `json:"decision_sha256"`
	ContractRevision string         `json:"contract_revision"`
	Actor            contract.Actor `json:"actor"`
	Retrospective    struct {
		Worked    string `json:"worked"`
		DidntWork string `json:"didnt_work"`
		Suggest   string `json:"suggestions"`
	} `json:"retrospective"`
}

// FinalizationDoc is finalization.json.
type FinalizationDoc struct {
	Head
	Payload FinalizationPayload `json:"payload"`
}

// RecheckCheck is one check of a guide in a steering recheck.
type RecheckCheck struct {
	ID       string `json:"id"`
	Result   string `json:"result"`
	Evidence string `json:"evidence"`
}

// RecheckGuide is one guide revision a steering recheck was made against.
type RecheckGuide struct {
	Package  string         `json:"package"`
	Document string         `json:"document"`
	Path     string         `json:"path"`
	SHA256   string         `json:"sha256"`
	Checks   []RecheckCheck `json:"checks"`
}

// RecheckPayload is the client part of steering-recheck-NNNNNN.json.
type RecheckPayload struct {
	Attempt  string         `json:"attempt"`
	Actor    contract.Actor `json:"actor"`
	Reviewed struct {
		ContractRevision string       `json:"contract_revision"`
		CodeRevision     CodeRevision `json:"code_revision"`
		ReportSHA256     string       `json:"report_sha256"`
	} `json:"reviewed"`
	Guides []RecheckGuide `json:"guides"`
}

// RecheckBindings are the server-computed digests of a steering recheck: the
// reported local artifacts as verified when the recheck was recorded.
type RecheckBindings struct {
	Artifacts []FileDigest `json:"artifacts"`
}

// RecheckDoc is steering-recheck-NNNNNN.json.
type RecheckDoc struct {
	Head
	Payload  RecheckPayload  `json:"payload"`
	Sequence int             `json:"sequence"`
	Bindings RecheckBindings `json:"bindings"`
}

// Kit bundles what every operation needs: the contract Env (Validator, Checks
// and a Derived that should be the records Derived) and the record schemas. It
// is built once per process; no code path compiles validators twice.
type Kit struct {
	Env     contract.Env
	Schemas *Schemas
}

func (k Kit) check() error {
	if k.Schemas == nil || k.Env.Validator == nil {
		return invalid("", "", "the kit has no schema validators")
	}
	return nil
}

// OpenRequest is the input of Open.
type OpenRequest struct {
	FD, SDD, Attempt, ContractRevision, BundleSHA256, Supersedes string
	Actor                                                        contract.Actor
	Now                                                          time.Time
}

// PayloadRequest is the input of Report, Review, Decide and Finalize.
type PayloadRequest struct {
	FD, SDD string
	Payload []byte
	Now     time.Time
}

// Result is the outcome of a write. Record is the stored envelope as a parsed
// tree; RecordSHA256 is vault.Revision of the stored bytes (clients quote it in
// later payloads). Written is false when an identical request returned the
// stored record unchanged.
type Result struct {
	Kind, FD, SDD, Attempt, File, Path, RecordSHA256, RecordedAt string
	Written, ViewStale                                           bool
	Record                                                       map[string]any
	Warnings                                                     []string
	// Sequence and BundleSHA256 are set for attempt_open; Sequence also for a
	// steering recheck.
	Sequence     int
	BundleSHA256 string
}
