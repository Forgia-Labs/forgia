package contract

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func TestPreconditionError(t *testing.T) {
	details := []Issue{
		{Rule: "schema", Severity: SeverityError, Path: "a.json", Pointer: "/x", Message: "first", Repair: "fix"},
		{Rule: "pair_identity", Severity: SeverityError, Path: "b.md", Message: "second"},
		{Rule: "json_not_canonical", Severity: SeverityWarning, Path: "a.json", Message: "third"},
	}
	var err error = fmt.Errorf("wrapped: %w", &PreconditionError{Details: details})

	var ve *vault.Error
	if !errors.As(err, &ve) || ve.Code != vault.CodePreconditionFailed {
		t.Fatalf("errors.As to *vault.Error: %v %+v", err, ve)
	}
	if vault.CodeOf(err) != vault.CodePreconditionFailed || vault.CodePreconditionFailed != "precondition_failed" {
		t.Fatalf("CodeOf = %q", vault.CodeOf(err))
	}
	var pe *PreconditionError
	if !errors.As(err, &pe) {
		t.Fatal("errors.As to *PreconditionError failed")
	}
	if len(pe.Details) != 3 || pe.Details[0] != details[0] || pe.Details[1] != details[1] || pe.Details[2] != details[2] {
		t.Fatalf("details changed: %+v", pe.Details)
	}
	if got := pe.Error(); !strings.Contains(got, "first") || !strings.Contains(got, "(+2 more)") {
		t.Fatalf("Error() = %q", got)
	}
	if got := (&PreconditionError{Details: details[:1]}).Error(); strings.Contains(got, "more") {
		t.Fatalf("single detail must not say more: %q", got)
	}
	if got := (&PreconditionError{}).Error(); !strings.Contains(got, "precondition") {
		t.Fatalf("empty Error() = %q", got)
	}
	if details[0].Location() != "a.json#/x" || details[1].Location() != "b.md" {
		t.Fatal("Location")
	}
}

func TestMessagesDoNotEchoContentAndAreBounded(t *testing.T) {
	v := testValidator(t)
	secret := "SECRET-VALUE-" + strings.Repeat("z", 300)
	d := fdDoc()
	d["id"] = secret
	for _, is := range v.Validate(SchemaFD, mustJSON(t, d)) {
		if strings.Contains(is.Message, "SECRET") {
			t.Errorf("message echoes document content: %q", is.Message)
		}
	}
	d = fdDoc()
	d["x"+strings.Repeat("y", 2000)] = 1
	is := v.Validate(SchemaFD, mustJSON(t, d))
	if len(is) != 1 || len(is[0].Message) > maxMessageBytes+3 || !strings.HasSuffix(is[0].Message, "...") {
		t.Errorf("long message not bounded: %d %v", len(is[0].Message), is)
	}
	// rune-safe cut
	d = fdDoc()
	d[strings.Repeat("é", 400)] = 1
	is = v.Validate(SchemaFD, mustJSON(t, d))
	if len(is) != 1 || !strings.HasSuffix(is[0].Message, "...") {
		t.Errorf("got %v", is)
	}
}
