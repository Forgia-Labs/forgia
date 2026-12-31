package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"sync"
	"time"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

// VaultMode selects the vault tool surface.
type VaultMode int

const (
	// ModeOrdinary serves the project vault of the current directory with the
	// established tool shapes (status, threat model, optional enrichment).
	ModeOrdinary VaultMode = iota
	// ModeAuthoring serves one explicitly bound project root with strict
	// arguments, revisioned writes and no optional integrations.
	ModeAuthoring
)

// VaultProvider exposes vault operations as MCP tools. Every operation goes
// through a vault.Store: root-bound, symlink-free, policy-checked against the
// actual path (policy reloaded per call) and locked for mutation.
type VaultProvider struct {
	store    *vault.Store
	mode     VaultMode
	registry *ProviderRegistry // ordinary-mode enrichment only; never used in authoring
	now      func() time.Time

	// steering is the steering selection passed at construction
	// (WithSteering); nil means no selection. It is never set afterwards.
	steering contract.SteeringView

	// guides is the access of authoring_context to the installed guides of a
	// managed vault (WithGuideIndex, FD-017). It is separate from steering:
	// it never reaches the contract environment, in either mode.
	guides steering.ContextGuides

	dv      contract.Derived // test seam; nil means derived() decides
	envOnce sync.Once
	envVal  contract.Env
	envErr  error

	rec recordsState // record schemas, compiled once (SDD-004)

	archive archiveState // archive read tools (SDD-006)
}

var (
	_ ToolProvider            = (*VaultProvider)(nil)
	_ NativeMCPResultProvider = (*VaultProvider)(nil)
)

// VaultOption configures a VaultProvider at construction.
type VaultOption func(*VaultProvider)

// WithSteering passes the steering selection of the project to an
// ordinary-mode provider (FD-015). The record tools read it through the
// contract environment. A nil view means no selection.
func WithSteering(view contract.SteeringView) VaultOption {
	return func(p *VaultProvider) { p.steering = view }
}

// GuideResolver is the port through which authoring_context reads the
// verified steering index of a managed vault: the unfiltered resolved list of
// the FD-016 resolver (steering.View implements it). A failed resolve fails
// the tool call with that error.
type GuideResolver interface {
	Resolved(ctx context.Context, s *vault.Store) (contract.SteeringResolved, error)
}

// WithGuideIndex gives the provider the steering index that
// authoring_context lists in a managed vault (FD-017). Unlike WithSteering it
// does not set the steering view of the contract environment, and it applies
// in authoring mode. Without it, or with a nil resolver, authoring_context
// refuses a managed vault instead of answering with an empty index.
func WithGuideIndex(resolver GuideResolver) VaultOption {
	return func(p *VaultProvider) {
		if resolver == nil {
			p.guides.Resolve = nil
			return
		}
		p.guides.Resolve = resolver.Resolved
	}
}

// NewVaultProvider creates the vault provider. registry may be nil; it is
// ignored in authoring mode, and so is a steering view. Options are applied
// before the provider is returned; nothing changes them afterwards.
func NewVaultProvider(store *vault.Store, mode VaultMode, registry *ProviderRegistry, opts ...VaultOption) *VaultProvider {
	p := &VaultProvider{store: store, mode: mode, registry: registry, now: time.Now}
	for _, opt := range opts {
		opt(p)
	}
	if mode == ModeAuthoring {
		p.registry, p.steering = nil, nil
	}
	if p.guides.Resolve == nil {
		// No index was given: a managed vault is refused, never read as empty.
		p.guides.Resolve = func(context.Context, *vault.Store) (contract.SteeringResolved, error) {
			return contract.SteeringResolved{}, vault.Errorf(vault.CodeIO, "this server was started without a steering index; the authoring context of a managed vault is not available")
		}
	}
	return p
}

func (p *VaultProvider) Name() string                  { return "vault" }
func (p *VaultProvider) Start(_ context.Context) error { return nil }
func (p *VaultProvider) Stop() error                   { return nil }
func (p *VaultProvider) Healthy() bool                 { return p.store != nil }

// ReturnsMCPResult marks results as already conformant CallToolResult envelopes.
func (p *VaultProvider) ReturnsMCPResult() bool { return true }

func (p *VaultProvider) authoring() bool { return p.mode == ModeAuthoring }

// Call dispatches a tool and returns an MCP envelope. Tool failures are
// isError envelopes carrying {error:{code,message}}; only an unknown tool is
// returned as a Go error (a protocol error upstream).
func (p *VaultProvider) Call(ctx context.Context, tool string, params map[string]any) (any, error) {
	if params == nil {
		params = map[string]any{}
	}
	if !slices.Contains(p.toolNames(), tool) {
		return nil, fmt.Errorf("%w: %s", ErrUnknownTool, tool)
	}
	res, err := p.dispatch(ctx, tool, args{params})
	if err != nil {
		return errorEnvelope(err), nil
	}
	return successEnvelope(res), nil
}

func (p *VaultProvider) dispatch(ctx context.Context, tool string, a args) (any, error) {
	if tool == "init" {
		return p.callInit(ctx, a)
	}
	state, err := p.store.State(ctx)
	if err != nil {
		return nil, err
	}
	if state != vault.VaultPresent {
		return nil, vault.Errorf(vault.CodeNotInitialized, "vault is not initialized; call forgia_vault_init first")
	}
	switch tool {
	case "authoring_context":
		return p.callContext(ctx, a)
	case "architecture_get", "architecture_write", "context_get", "context_write":
		if !p.authoring() {
			return nil, fmt.Errorf("%w: %s", ErrUnknownTool, tool)
		}
		return p.dispatchArchitecture(ctx, tool, a)
	case "fd_get":
		return p.callFDGet(ctx, a)
	case "fd_list":
		return p.callFDList(ctx, a)
	case "fd_create":
		return p.callFDCreate(ctx, a)
	case "fd_update":
		return p.callFDUpdate(ctx, a)
	case "sdd_get":
		return p.callSDDGet(ctx, a)
	case "sdd_list":
		return p.callSDDList(ctx, a)
	case "sdd_create":
		return p.callSDDCreate(ctx, a)
	case "sdd_update":
		return p.callSDDUpdate(ctx, a)
	case "validate":
		return p.callValidate(ctx, a)
	case "status":
		return p.callStatus(ctx, a)
	case "threat_model_get":
		return p.callThreatModelGet(ctx, a)
	}
	for _, route := range []func(context.Context, string, args) (any, bool, error){p.dispatchContract, p.dispatchRecords, p.dispatchArchive} {
		if res, handled, err := route(ctx, tool, a); handled {
			return res, err
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrUnknownTool, tool)
}

func (p *VaultProvider) dispatchArchitecture(ctx context.Context, tool string, a args) (any, error) {
	switch tool {
	case "architecture_get":
		return p.callArchitectureGet(ctx, a)
	case "architecture_write":
		return p.callArchitectureWrite(ctx, a)
	case "context_get":
		return p.callContextGet(ctx, a)
	}
	return p.callContextWrite(ctx, a)
}

func successEnvelope(result any) map[string]any {
	text, err := json.Marshal(result)
	if err != nil {
		return errorEnvelope(fmt.Errorf("marshal result: %w", err))
	}
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(text)}}}
}

// maxErrorDetails bounds the details of a precondition_failed envelope.
const maxErrorDetails = 50

// ErrorBody classifies err for a client: the stable code, the client-safe
// message and, for a *contract.PreconditionError, the details list of
// {rule, path, message, repair} (at most 50). known is false for an
// unclassified cause, which the MCP envelope reports as a generic io_error.
// The MCP envelope and the CLI use this single mapping.
func ErrorBody(err error) (code vault.ErrorCode, msg string, details []map[string]any, known bool) {
	var pe *contract.PreconditionError
	if errors.As(err, &pe) && len(pe.Details) > 0 {
		msg, details = issueDetails(pe.Details)
		return vault.CodePreconditionFailed, msg, details, true
	}
	// A *records.IssueError carries its own code (invalid_input, conflict,
	// policy_denied or precondition_failed) next to the rule details.
	var ie *records.IssueError
	if errors.As(err, &ie) {
		if len(ie.Details) == 0 {
			return ie.Code, string(ie.Code), nil, true
		}
		msg, details = issueDetails(ie.Details)
		return ie.Code, msg, details, true
	}
	var ve *vault.Error
	if errors.As(err, &ve) {
		return ve.Code, ve.Message, nil, true
	}
	return vault.CodeIO, "internal error", nil, false
}

// issueDetails builds the client message and the details list (at most 50) of
// a rule failure.
func issueDetails(is []contract.Issue) (msg string, details []map[string]any) {
	msg = is[0].Message
	if n := len(is) - 1; n > 0 {
		msg += fmt.Sprintf(" (+%d more)", n)
	}
	n := min(len(is), maxErrorDetails)
	details = make([]map[string]any, 0, n)
	for _, d := range is[:n] {
		details = append(details, map[string]any{"rule": d.Rule, "path": d.Location(), "message": d.Message, "repair": d.Repair})
	}
	return msg, details
}

// errorEnvelope encodes {error:{code,message}} (with details for a
// precondition failure). Unclassified causes are logged to stderr and reported
// as a generic io_error; client messages never carry denied content.
func errorEnvelope(err error) map[string]any {
	code, msg, details, _ := ErrorBody(err)
	slog.Warn("vault tool failed", "code", string(code), "error", err)
	body := map[string]any{"code": string(code), "message": msg}
	if details != nil {
		body["details"] = details
	}
	text, _ := json.Marshal(map[string]any{"error": body})
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(text)}},
		"isError": true,
	}
}

// --- argument helpers ---

type args struct{ m map[string]any }

func invalid(format string, a ...any) error {
	return vault.Errorf(vault.CodeInvalidInput, format, a...)
}

func (a args) has(key string) bool { _, ok := a.m[key]; return ok }

// only rejects any argument outside the allowed set.
func (a args) only(allowed ...string) error {
	for k := range a.m {
		if !slices.Contains(allowed, k) {
			return invalid("argument %q is not accepted by this tool", k)
		}
	}
	return nil
}

func (a args) str(key string) (string, error) {
	v, ok := a.m[key]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", invalid("%s must be a string", key)
	}
	return s, nil
}

func (a args) required(key string) (string, error) {
	s, err := a.str(key)
	if err != nil {
		return "", err
	}
	if s == "" {
		return "", invalid("%s is required", key)
	}
	return s, nil
}

func (a args) boolean(key string) (bool, error) {
	b, ok := a.m[key].(bool)
	if !ok {
		return false, invalid("%s must be a boolean", key)
	}
	return b, nil
}

func (a args) strs(key string) ([]string, error) {
	raw, ok := a.m[key].([]any)
	if !ok {
		return nil, invalid("%s must be an array of strings", key)
	}
	if len(raw) > 50 {
		return nil, invalid("%s has too many entries", key)
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, invalid("%s must be an array of strings", key)
		}
		if err := vault.ValidateLine(key+" entry", s, 80); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// line reads an optional single-line string (empty allowed when allowEmpty).
func (a args) line(key string, max int, allowEmpty bool) (string, bool, error) {
	if !a.has(key) {
		return "", false, nil
	}
	s, err := a.str(key)
	if err != nil {
		return "", false, err
	}
	if s == "" && allowEmpty {
		return "", true, nil
	}
	return s, true, vault.ValidateLine(key, s, max)
}

// --- tool catalog ---

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func prop(typ, desc string) map[string]any { return map[string]any{"type": typ, "description": desc} }

func strArray(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

var (
	fdStatuses  = []string{"planned", "approved", "in-progress", "complete", "closed", "rejected", "abandoned"}
	sddStatuses = []string{"planned", "validated", "in-progress", "done", "failed", "cancelled"}
)

func (p *VaultProvider) toolNames() []string {
	defs := p.Tools()
	names := make([]string, len(defs))
	for i, d := range defs {
		names[i] = d.Name
	}
	return names
}

func tool(name, desc string, params map[string]any) ToolDefinition {
	return ToolDefinition{Name: name, Description: desc, Namespace: "vault", Parameters: params}
}

// Tools returns the catalog of the selected mode. The catalog is the same
// before and after initialization.
//
// Order: the v0.8 base list, then the shared contract tools (both modes), then
// the ordinary-only contract tools, record tools and archive tools.
func (p *VaultProvider) Tools() []ToolDefinition {
	if p.authoring() {
		return append(p.authoringTools(), contractSharedTools()...)
	}
	out := append(p.ordinaryTools(), contractSharedTools()...)
	out = append(out, contractOrdinaryTools()...)
	out = append(out, p.recordsTools()...)
	return append(out, p.archiveTools()...)
}

func (p *VaultProvider) authoringTools() []ToolDefinition {
	rev := prop("string", "Current revision (lowercase SHA-256 of the whole stored file) read earlier; required for every update")
	fdUpdateProps := map[string]any{
		"id": prop("string", "FD identifier"), "expected_revision": rev,
		"body":     prop("string", "Complete replacement Markdown body (no leading frontmatter)"),
		"status":   enumProp("New status", fdStatuses...),
		"reviewed": prop("boolean", "Record that an independent review happened; supply real evidence"),
		"reviewer": prop("string", "Actual reviewer"), "priority": prop("string", "Priority"),
		"tags": strArray("Tags"), "assignee": prop("string", "Assignee"), "upstream_issue": prop("string", "Upstream issue link"),
	}
	sddUpdateProps := map[string]any{
		"fd": prop("string", "Parent FD identifier"), "id": prop("string", "SDD identifier"), "expected_revision": rev,
		"body":   prop("string", "Complete replacement Markdown body (no leading frontmatter)"),
		"status": enumProp("New status", sddStatuses...),
		"agent":  prop("string", "Executing agent"), "assigned_to": prop("string", "Assignee"),
		"started": prop("string", "Start timestamp"), "completed": prop("string", "Completion timestamp"),
		"tags": strArray("Tags"),
	}
	return append([]ToolDefinition{
		tool("init", "Initialize the project vault from the embedded scaffold (the only call that succeeds before a vault exists). Repeating it on a valid vault changes nothing.",
			schema(map[string]any{
				"project_name":      prop("string", "Single-line project name, at most 120 characters"),
				"document_language": prop("string", "Document language tag such as en, it or pt-BR"),
			}, "project_name", "document_language")),
		tool("authoring_context", "Read the actual constitution, deny policy, guides and templates needed before authoring architecture, an FD or an SDD",
			schema(map[string]any{
				"kind":   enumProp("Context family", "architecture", "fd", "sdd", "contract"),
				"guides": strArray("Managed vault only: refs from steering.guides of an earlier result; exactly these guides are added to documents"),
			}, "kind")),
		tool("fd_create", "Create a complete Feature Design (planned, unreviewed) from a full Markdown body; create-only",
			schema(map[string]any{
				"title": prop("string", "Title"), "body": prop("string", "Complete Markdown body (no leading frontmatter)"),
				"id":     prop("string", "Optional explicit FD-<alnum> identifier; recommended so a client can reconcile an uncertain create"),
				"author": prop("string", "Author"), "priority": prop("string", "Priority"),
				"tags": strArray("Tags"), "upstream_issue": prop("string", "Upstream issue link"),
			}, "title", "body")),
		tool("fd_get", "Get a Feature Design with parsed frontmatter, exact body and revision",
			schema(map[string]any{"id": prop("string", "FD identifier")}, "id")),
		tool("fd_list", "List Feature Designs with actual paths and revisions; duplicate identities are flagged ambiguous_id",
			schema(map[string]any{"status": prop("string", "Optional status filter")})),
		tool("fd_update", "Update a Feature Design under an expected revision; metadata-only and body-only changes preserve the complementary bytes",
			schema(fdUpdateProps, "id", "expected_revision")),
		tool("sdd_create", "Create a complete SDD (planned) under a reviewed approved/in-progress parent FD from a full Markdown body; create-only",
			schema(map[string]any{
				"fd": prop("string", "Parent FD identifier"), "title": prop("string", "Title"),
				"body": prop("string", "Complete Markdown body (no leading frontmatter)"),
				"id":   prop("string", "Optional explicit SDD-<alnum> identifier"), "tags": strArray("Tags"),
			}, "fd", "title", "body")),
		tool("sdd_get", "Get an SDD with parsed frontmatter, exact body and revision",
			schema(map[string]any{"fd": prop("string", "Parent FD identifier"), "id": prop("string", "SDD identifier")}, "fd", "id")),
		tool("sdd_list", "List SDDs of a Feature Design with actual paths and revisions",
			schema(map[string]any{"fd": prop("string", "Parent FD identifier"), "status": prop("string", "Optional status filter")}, "fd")),
		tool("sdd_update", "Update an SDD under an expected revision",
			schema(sddUpdateProps, "fd", "id", "expected_revision")),
		tool("validate", "Structurally validate an FD's SDDs (fd) or one canonical project-relative Markdown SDD path; no knowledge provider, no semantic approval",
			schema(map[string]any{
				"path": prop("string", "Project-relative SDD path, e.g. .forgia/sdd/FD-001/SDD-001.md"),
				"fd":   prop("string", "FD identifier whose SDDs are validated"),
			})),
	}, p.architectureTools()...)
}

func (p *VaultProvider) ordinaryTools() []ToolDefinition {
	rev := prop("string", "Current revision; required when body is supplied")
	return []ToolDefinition{
		tool("fd_get", "Get a Feature Design by ID, returning frontmatter and body",
			schema(map[string]any{"id": prop("string", "FD identifier (e.g., FD-001)")}, "id")),
		tool("fd_list", "List Feature Designs with optional status filter",
			schema(map[string]any{"status": prop("string", "Filter by status")})),
		tool("sdd_get", "Get an SDD by FD and SDD ID, returning frontmatter and body",
			schema(map[string]any{"fd": prop("string", "Parent FD identifier"), "id": prop("string", "SDD identifier")}, "fd", "id")),
		tool("sdd_list", "List SDDs for a Feature Design with optional status filter",
			schema(map[string]any{"fd": prop("string", "Parent FD identifier"), "status": prop("string", "Filter by status")}, "fd")),
		tool("status", "Get full project dashboard with FDs, SDDs, OPS tasks, and execution logs", schema(map[string]any{})),
		tool("validate", "Validate an SDD or all SDDs under an FD against the template",
			schema(map[string]any{
				"path": prop("string", "Path to a specific SDD file"), "fd": prop("string", "FD identifier — validates all its SDDs"),
			})),
		tool("threat_model_get", "Get the threat model for a Feature Design, or null if not present",
			schema(map[string]any{"fd": prop("string", "FD identifier")}, "fd")),
		tool("fd_create", "Create a new Feature Design with auto-generated hash-based ID",
			schema(map[string]any{
				"title": prop("string", "Feature Design title"), "author": prop("string", "Author name"),
				"status":   enumProp("FD status (default: planned)", fdStatuses...),
				"priority": prop("string", "Priority level"), "tags": strArray("Tags"),
				"upstream_issue": prop("string", "Upstream issue link"),
				"body":           prop("string", "Markdown body content"), "id": prop("string", "Optional explicit FD identifier"),
			}, "title")),
		tool("fd_update", "Update an existing Feature Design's frontmatter fields (and body with expected_revision)",
			schema(map[string]any{
				"id": prop("string", "FD identifier"), "expected_revision": rev, "body": prop("string", "Replacement Markdown body"),
				"status": enumProp("New status", fdStatuses...), "reviewed": prop("boolean", "Whether the FD has been reviewed"),
				"reviewer": prop("string", "Reviewer name"), "priority": prop("string", "Priority level"),
				"tags": strArray("Tags"), "assignee": prop("string", "Assigned person"), "upstream_issue": prop("string", "Upstream issue link"),
			}, "id")),
		tool("sdd_create", "Create a new SDD under a Feature Design with auto-generated sequential ID",
			schema(map[string]any{
				"fd": prop("string", "Parent FD identifier"), "title": prop("string", "SDD title"),
				"scope": prop("string", "Scope description"), "body": prop("string", "Markdown body content"),
				"id": prop("string", "Optional explicit SDD identifier"),
				"constraints": map[string]any{"type": "object", "properties": map[string]any{
					"language": map[string]any{"type": "string"}, "framework": map[string]any{"type": "string"}},
					"description": "Language and framework constraints"},
				"acceptance_criteria": strArray("Acceptance criteria"), "tags": strArray("Tags"),
			}, "fd", "title")),
		tool("sdd_update", "Update an existing SDD's frontmatter fields (and body with expected_revision)",
			schema(map[string]any{
				"fd": prop("string", "Parent FD identifier"), "id": prop("string", "SDD identifier"),
				"expected_revision": rev, "body": prop("string", "Replacement Markdown body"),
				"status": enumProp("New status", sddStatuses...), "agent": prop("string", "Executing agent"),
				"assigned_to": prop("string", "Assignee"), "started": prop("string", "Start timestamp"),
				"completed": prop("string", "Completion timestamp"), "tags": strArray("Tags"),
			}, "fd", "id")),
	}
}

func templateFS() fs.FS { return forgia.VaultTemplateFS() }
