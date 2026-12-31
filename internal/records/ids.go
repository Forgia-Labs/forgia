package records

import (
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Kind names one record kind. The value is also the schema name stem.
type Kind string

// Record kinds.
const (
	KindAttempt      Kind = "attempt"
	KindReport       Kind = "executor-report"
	KindReview       Kind = "review"
	KindDecision     Kind = "decision"
	KindFinalization Kind = "finalization"
	// KindSteeringRecheck is the recheck evidence of FD-015. It is stored
	// beside an attempt and is not part of the attempt's review and decision
	// chain.
	KindSteeringRecheck Kind = "steering-recheck"
)

// Kinds lists the kinds in a stable order: the five lifecycle kinds, then the
// steering recheck.
var Kinds = []Kind{KindAttempt, KindReport, KindReview, KindDecision, KindFinalization, KindSteeringRecheck}

// Schema returns the schema identifier ("forgia.<kind>/v1").
func (k Kind) Schema() string { return "forgia." + string(k) + "/v1" }

// SchemaFile returns the schema file name.
func (k Kind) SchemaFile() string { return string(k) + ".schema.json" }

// Limits.
const (
	// MaxRecordBytes bounds every record file.
	MaxRecordBytes = 1 << 20
	// MaxRounds is the highest review round.
	MaxRounds = 99
	// MaxRechecks is the highest steering recheck sequence of one attempt.
	MaxRechecks = 99
	// Attestation is the constant attestation of every record.
	Attestation = "recorded-claim"
	timeLayout  = "2006-01-02T15:04:05Z"
)

var (
	attemptIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	reviewRe    = regexp.MustCompile(`^review-([0-9]{2})\.json$`)
	recheckRe   = regexp.MustCompile(`^steering-recheck-([0-9]{6})\.json$`)
)

// ValidateAttemptID checks an attempt identifier (invalid_input).
func ValidateAttemptID(id string) error {
	if !attemptIDRe.MatchString(id) {
		return vault.Errorf(vault.CodeInvalidInput, "invalid attempt ID: it must match [a-z0-9][a-z0-9._-]{0,63}")
	}
	return nil
}

// ReviewFile returns the file name of a review round (1..99).
func ReviewFile(round int) string { return fmt.Sprintf("review-%02d.json", round) }

// parseReviewFile returns the round of a review file name.
func parseReviewFile(name string) (int, bool) {
	m := reviewRe.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// RecheckFile returns the file name of a steering recheck sequence.
func RecheckFile(sequence int) string { return fmt.Sprintf("steering-recheck-%06d.json", sequence) }

// parseRecheckFile returns the sequence of a steering recheck file name.
func parseRecheckFile(name string) (int, bool) {
	m := recheckRe.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

func validateSDDRef(fd, sdd string) error {
	if err := vault.ValidateID(vault.DocFD, fd); err != nil {
		return err
	}
	return vault.ValidateID(vault.DocSDD, sdd)
}

func formatTime(t time.Time) string { return t.UTC().Truncate(time.Second).Format(timeLayout) }
