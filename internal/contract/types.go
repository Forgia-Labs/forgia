package contract

import (
	"encoding/json"
	"fmt"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Lifecycle status values.
const (
	StatusPlanned   = "planned"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusAbandoned = "abandoned"
	StatusClosed    = "closed"
	StatusReady     = "ready"
	StatusCancelled = "cancelled"
)

// Ref names one contract: an FD (SDD empty) or an SDD under its FD.
type Ref struct {
	Kind vault.DocKind
	FD   string
	SDD  string // empty for an FD
}

// ID returns the identifier of the contract itself.
func (r Ref) ID() string {
	if r.Kind == vault.DocSDD {
		return r.SDD
	}
	return r.FD
}

// Paths returns the pair file locations.
func (r Ref) Paths() PairPaths {
	if r.Kind == vault.DocSDD {
		return SDDFiles(r.FD, r.SDD)
	}
	return FDFiles(r.FD)
}

// Schema returns the contract schema identifier of the reference.
func (r Ref) Schema() string {
	if r.Kind == vault.DocSDD {
		return SchemaSDD
	}
	return SchemaFD
}

// Validate checks the identifiers with vault.ValidateID (invalid_input).
func (r Ref) Validate() error {
	switch r.Kind {
	case vault.DocFD:
		if r.SDD != "" {
			return vault.Errorf(vault.CodeInvalidInput, "an FD reference carries no SDD ID")
		}
		return vault.ValidateID(vault.DocFD, r.FD)
	case vault.DocSDD:
		if err := vault.ValidateID(vault.DocFD, r.FD); err != nil {
			return err
		}
		return vault.ValidateID(vault.DocSDD, r.SDD)
	}
	return vault.Errorf(vault.CodeInvalidInput, "unknown document kind %q", string(r.Kind))
}

func (r Ref) String() string {
	if r.Kind == vault.DocSDD {
		return fmt.Sprintf("%s/%s", r.FD, r.SDD)
	}
	return r.FD
}

// Actor identifies who performed an action.
type Actor struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Model   string `json:"model,omitempty"`
	Harness string `json:"harness,omitempty"`
	Session string `json:"session,omitempty"`
}

// Status is a lifecycle status; Flags carry derived conditions such as
// "approval_stale" (computed by SDD-002C, never stored).
type Status struct {
	Value string
	Flags []string
}

// Pin binds a reference to the SHA-256 of its resolved content.
type Pin struct {
	Ref    string `json:"ref"`
	SHA256 string `json:"sha256"`
}

// Permissions is the stored shape of the permissions member.
type Permissions struct {
	Write     []string `json:"write"`
	Forbidden []string `json:"forbidden"`
}

// Input is a client JSON object in input form (stored form without the
// computed markdown, inputs and guideline digests).
type Input []byte

// MarkdownRef binds the paired Markdown file.
type MarkdownRef struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Scope lists what a contract includes and excludes.
type Scope struct {
	Includes []string `json:"includes"`
	Excludes []string `json:"excludes"`
}

// Guideline is a pinned guideline file.
type Guideline struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Applies string `json:"applies"`
}

// Interface is a provided or consumed interface; Ref is only used by SDDs.
type Interface struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Ref         string `json:"ref,omitempty"`
}

// PlannedSDD is an SDD the FD plans to create.
type PlannedSDD struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Acceptance is one acceptance criterion.
type Acceptance struct {
	ID           string `json:"id"`
	Text         string `json:"text"`
	Verification string `json:"verification"`
}

// Dependency is an SDD this SDD requires.
type Dependency struct {
	SDD      string `json:"sdd"`
	Requires string `json:"requires"`
}

// Toolchain names a toolchain and version.
type Toolchain struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Environment describes the verification environment.
type Environment struct {
	OS         []string    `json:"os"`
	Toolchains []Toolchain `json:"toolchains"`
	Notes      string      `json:"notes"`
}

// Command is a verification command.
type Command struct {
	ID     string `json:"id"`
	Run    string `json:"run"`
	Expect string `json:"expect"`
}

// RequiredTest is a test the execution must provide.
type RequiredTest struct {
	ID    string `json:"id"`
	Level string `json:"level"`
	What  string `json:"what"`
}

// Verification groups the verification members of an SDD.
type Verification struct {
	Environment   Environment    `json:"environment"`
	Commands      []Command      `json:"commands"`
	RequiredTests []RequiredTest `json:"required_tests"`
}

// Escalation is one escalation rule.
type Escalation struct {
	When   string `json:"when"`
	Route  string `json:"route"`
	Action string `json:"action"`
}

// Limits bounds execution.
type Limits struct {
	MaxAttempts int `json:"max_attempts"`
}

// FD mirrors forgia.fd/v1. Extensions keeps the raw object when present.
type FD struct {
	Schema      string          `json:"schema"`
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Markdown    MarkdownRef     `json:"markdown"`
	Goal        string          `json:"goal"`
	Scope       Scope           `json:"scope"`
	Permissions Permissions     `json:"permissions"`
	Guidelines  []Guideline     `json:"guidelines"`
	Interfaces  []Interface     `json:"interfaces"`
	PlannedSDDs []PlannedSDD    `json:"planned_sdds"`
	Acceptance  []Acceptance    `json:"acceptance"`
	Inputs      []Pin           `json:"inputs"`
	Extensions  json.RawMessage `json:"extensions,omitempty"`
}

// SDD mirrors forgia.sdd/v1.
type SDD struct {
	Schema       string          `json:"schema"`
	ID           string          `json:"id"`
	FD           string          `json:"fd"`
	Title        string          `json:"title"`
	Markdown     MarkdownRef     `json:"markdown"`
	Goal         string          `json:"goal"`
	Scope        Scope           `json:"scope"`
	Permissions  Permissions     `json:"permissions"`
	Guidelines   []Guideline     `json:"guidelines"`
	Interfaces   []Interface     `json:"interfaces"`
	Dependencies []Dependency    `json:"dependencies"`
	Inputs       []Pin           `json:"inputs"`
	Acceptance   []Acceptance    `json:"acceptance"`
	Verification Verification    `json:"verification"`
	Escalation   []Escalation    `json:"escalation"`
	Limits       Limits          `json:"limits"`
	Extensions   json.RawMessage `json:"extensions,omitempty"`
}

// ReviewerRef is the optional review record reference of a reviewer.
type ReviewerRef struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Reviewer is the actor that reviewed a transition.
type Reviewer struct {
	Actor Actor        `json:"actor"`
	Ref   *ReviewerRef `json:"ref,omitempty"`
}

// HistoryEntry is one lifecycle transition. From is nil for the first entry.
type HistoryEntry struct {
	At               string    `json:"at"`
	From             *string   `json:"from"`
	To               string    `json:"to"`
	Actor            Actor     `json:"actor"`
	ContractRevision string    `json:"contract_revision"`
	Reason           string    `json:"reason,omitempty"`
	Reviewer         *Reviewer `json:"reviewer,omitempty"`
}

// Lifecycle mirrors forgia.lifecycle/v1.
type Lifecycle struct {
	Schema           string         `json:"schema"`
	Kind             string         `json:"kind"`
	FD               string         `json:"fd"`
	SDD              string         `json:"sdd,omitempty"`
	Status           string         `json:"status"`
	ContractRevision string         `json:"contract_revision,omitempty"`
	History          []HistoryEntry `json:"history"`
}

// Pair is a loaded contract pair: the exact bytes read, their revisions and
// the parsed contract. FD or SDD is set only when the JSON parsed and is
// schema-valid; Issues holds every finding of the loader's rules.
type Pair struct {
	Ref              Ref
	Paths            PairPaths
	JSON, Markdown   []byte // exact bytes read
	ContractRevision string // vault.Revision of the JSON file
	MarkdownRevision string // vault.Revision of the Markdown file
	FD               *FD
	SDD              *SDD
	Pending          bool
	Issues           []Issue

	jsonTooLarge, markdownTooLarge bool
}

// Absent reports whether neither file of the pair nor a pending file exists.
func (p *Pair) Absent() bool {
	return p.JSON == nil && p.Markdown == nil && !p.Pending && !p.jsonTooLarge && !p.markdownTooLarge
}
