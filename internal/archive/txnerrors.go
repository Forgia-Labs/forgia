package archive

import (
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Rule IDs of the transactions (the stable names of section 3 to 5).
const (
	ruleJournalUnfinished  = "journal_unfinished"
	ruleJournalState       = "journal_state"
	ruleJournalConflict    = "journal_conflict"
	ruleSourceChanged      = "source_changed"
	rulePackVerification   = "pack_verification_failed"
	ruleTooManyItems       = "too_many_items"
	ruleIndexConflict      = "index_conflict"
	ruleCatalogConflict    = "catalog_conflict"
	ruleSourceInvalid      = "source_invalid"
	ruleRetireUnsafe       = "retire_unsafe"
	rulePackMissing        = "pack_missing"
	ruleNothingToDo        = "nothing_to_do"
	ruleItemTooLarge       = "item_too_large"
	ruleUnsupportedPlatfom = "unsupported_platform"
	ruleMemberMismatch     = "member_mismatch"
)

// abortBlocked lists the rules of failures that must not start an abort:
// the journal itself cannot be written (somebody else owns it, or the
// transition is not allowed), so the run stops and recovery decides.
var abortBlocked = map[string]bool{ruleJournalConflict: true, ruleJournalState: true}

func errJournalUnfinished(txns []string) error {
	return errf(vault.CodePreconditionFailed, ruleJournalUnfinished,
		"an archive transaction is unfinished (%s); run forgia archive recover", strings.Join(txns, ", "))
}

func errSourceChanged(what string) error {
	return errf(vault.CodeConflict, ruleSourceChanged, "%s changed while the transaction ran", what)
}

func errPackVerification(pack string) error {
	return errf(vault.CodeConflict, rulePackVerification, "pack %s does not verify against the journal", pack)
}

// requireUnix refuses pack, repack and recover where the SDD-001 mutations are
// unavailable (everything except darwin and linux).
func requireUnix(supported bool) error {
	if !supported {
		return errf(vault.CodeIO, ruleUnsupportedPlatfom, "archive transactions are only available on darwin and linux")
	}
	return nil
}

// abortable reports whether err is a failure of the transaction that moves it
// to aborted (decision 9). Errors without a rule (I/O, a simulated crash, a
// cancelled context) leave the journal for recovery.
func abortable(err error) bool {
	rule, ok := RuleOf(err)
	return ok && !abortBlocked[rule]
}

// trunc cuts s to at most n bytes on a rune boundary.
func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && s[len(s)-1]&0xC0 == 0x80 {
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] >= 0xC0 {
		s = s[:len(s)-1]
	}
	return s
}
