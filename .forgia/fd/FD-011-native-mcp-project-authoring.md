---
id: "FD-011"
title: "Native MCP bootstrap and complete project authoring"
status: approved
revision: 3
priority: high
effort: medium
impact: high
author: "codex-coordinator"
assignee: ""
created: "2026-12-01"
reviewed: true
reviewer: "claude/Opus"
tags: [go, mcp, vault, authoring, integration]
---

# FD-011: Native MCP bootstrap and complete project authoring

## Problem

A selected agent client cannot currently use native MCP to start a project
without an existing vault. FD creation advertises a Markdown body but does not
persist it; SDD creation likewise produces a heading rather than the complete
contract. Architecture and bounded-context authoring are not exposed as scoped
vault tools. A client therefore needs direct filesystem writes to complete the
project package, losing a single policy and revision boundary.

Provide a bounded path from an existing, explicitly selected project directory
to a complete architecture, FD and SDD, using native MCP only. A second selected
client must read the same artifacts and continue from their actual revisions.
The model does the reasoning; Forgia performs deterministic bootstrap, storage,
policy checks and readback. External execution and acceptance remain outside
this server. No workflow vendor, session manager or model is required by this FD.

The user explicitly authorized this concrete integration and its necessary
product fixes. This design still requires independent Gate 1 review. FD-010
remains unchanged and unapproved; this FD neither implements its runtime removal
nor adopts its shell planning adapter. The reviewed MCP protocol candidate is
the integration base and must pass the regression gates below.
That candidate does not fix ordinary `mcp serve` policy startup: the current
command still starts providers before loading policy and discards read/parse
errors. Correcting that path is explicit SDD-001 work, not an assumed prerequisite.

## Solutions considered

### A. Let the client run initialization and edit files directly

- **Pros:** fewer product changes; existing templates can be used immediately.
- **Cons:** multiple write/policy boundaries; the current CLI init can invoke
  optional integrations and write outside the vault; complete MCP authoring
  still cannot be demonstrated. Not selected.

### B. Add a root-bound native authoring mode — selected

- **Pros:** one explicit repository, existing document formats and tool names,
  no agent/runtime dependency; safe initialization and revisioned readback.
- **Cons:** needs a pure scaffold path and corrections to the storage boundary;
  two sequential slices are needed for bootstrap/contracts and architecture/E2E.

### C. Implement the whole planning/runtime redesign first

- **Pros:** could consolidate every future interface at once.
- **Cons:** delays this bounded flow and couples it to provider adapters,
  schedulers, schema migrations and unrelated command removal. Out of scope.

## Architecture

```mermaid
flowchart LR
  subgraph existing["Existing"]
    C["Selected agent client"]
    M["MCP transport and registry"]
    V["Markdown/YAML vault and embedded templates"]
    G["Deny policy parser"]
    E["External implementation environment"]
  end
  subgraph added["Added or corrected"]
    B["Root-bound authoring startup and bootstrap"]
    S["Scoped revisioned document store"]
    A["Architecture/context tools"]
  end
  C -->|"stdio MCP"| M
  M --> B
  B -->|"fixed project root"| S
  S --> G
  S <--> V
  M --> A
  A --> S
  C -->|"reviewed contract handoff, outside Forgia"| E
  style existing fill:#e5e7eb,stroke:#6b7280
  style added fill:#dcfce7,stroke:#16a34a
```

```mermaid
sequenceDiagram
  participant C as Selected client
  participant M as Forgia authoring MCP
  participant V as Bound project vault
  C->>M: Start with explicit project root and --authoring
  M->>M: Resolve root; inspect exact .forgia entry
  alt .forgia absent
    M-->>C: Protocol ready; initialization required
    C->>M: forgia_vault_init(name, language)
    M->>V: Publish validated scaffold without replacement
  else valid existing vault
    M->>V: Load policy; preserve existing bytes
  else invalid existing vault
    M-->>C: Startup failure; no repair or provider startup
  end
  C->>M: Read architecture/context revisions; write full YAML
  C->>M: Create FD with complete Markdown body
  C->>C: Obtain independent review under project gates
  C->>M: Record actual review outcome with expected revision
  C->>M: Create complete SDD under approved parent
  C->>M: Read documents, validate SDD, retain IDs and hashes
  Note over C,V: Another client resumes by native IDs and actual revisions
```

## Public interfaces

### Startup and tool surface

`forgia mcp serve --project-root <directory> --authoring` selects this mode.
The path is a launch-time host/client decision, never an MCP request parameter.
It must name an existing directory; resolve it once to an absolute canonical
root, reject the filesystem root and keep that binding for the server lifetime.
Do not create the project directory, search parents for a vault, discover a Git
root, change repository, or follow a replaced root/vault through a symlink.
The two flags require each other: `--authoring` without an explicitly supplied
`--project-root`, or `--project-root` without `--authoring`, is a usage error
before filesystem writes or provider startup. Empty root values are invalid.
With neither flag, ordinary current-directory behavior remains; SDD-001 must
load/parse policy before `WireProviders` and route native vault calls through
the safe store described below. Provider availability does not bypass this gate.

Authoring mode bypasses `WireProviders`, composite registration, optional
enrichment, installers, Git commands and all agent execution. It exposes only
`forgia_vault_init`, `forgia_vault_authoring_context`, FD/SDD create/get/list/update,
`forgia_vault_validate`, and
the four architecture/context tools specified below. No general file-write,
policy-edit, delete, execution, status-enrichment or arbitrary-path read tool is
added. Native MCP envelopes use text content containing the application JSON;
tool failures set `isError`; malformed requests and unknown methods/tools retain
the protocol error behavior. Stdout contains protocol frames only.
Authoring tool errors encode `{error:{code,message}}` in that text content, with
codes `vault_not_initialized`, `invalid_input`, `invalid_policy`, `policy_denied`,
`conflict`, `unsupported_format` or `io_error`. Do not include denied file bytes
or credentials in diagnostics. A client must inspect `isError` before using data.

The final catalog is stable across initialization. Before a vault exists, only
protocol operations and `forgia_vault_init` can succeed; every other tool returns
`vault_not_initialized` without opening project files. Each implemented slice
advertises only tools it implements. No automatic reconnect or catalog-change
notification is required after init. General-client prompt discovery is outside
this FD; clients supply their selected method and authored content.

### Native initialization

`forgia_vault_init({project_name, document_language})` returns
`{created: boolean, path: ".forgia", ready: true, warnings?: string[]}`.
Both arguments are required: name is a nonempty single-line UTF-8 string of at
most 120 characters without control characters; language matches
`^[a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$`, at most 35 ASCII characters, such as `en`,
`it` or `pt-BR`. This deliberately bounded syntax is not a full BCP 47 validator.
Preserve the accepted tag exactly. These values label the new project's constitution;
they do not execute templates or select an agent. The embedded constitution
body is preserved and its new frontmatter records `project_name` and
`document_language`. No arbitrary constitution or deny-policy input is accepted.

- Only complete absence of `.forgia`, determined with `Lstat`, permits creation.
  An existing regular file, symlink, incomplete directory, unreadable policy or
  malformed policy is an error. Never reinterpret it as a new project.
- Reuse `VaultTemplateFS()` data through a pure scaffold helper, not `runInit`
  or `FileVault.Init`. Copy the existing template tree into an exclusive private
  `0700` staging directory named `.forgia-init-<random>` under the bound root;
  verify the embedded nonempty deny policy and
  required constitution/config/templates before publication. No CLI stdout,
  stack scan, `.mcp.json`, CODEOWNERS, Beads, knowledge indexing or installation.
- Bootstrap is a narrow creation exception: the trusted embedded scaffold may
  initially create its constitution/config/deny files, which the resulting policy
  protects against later writes. Ordinary writes are unavailable until that
  policy has been parsed successfully. It is not an exception for repairing or
  weakening any existing policy.
- Do not create a lock file or directory before the vault exists. Independent
  initializers stage separately and race only at atomic **no-replace**
  publication. Plain `Stat` then `WriteFile`, or ordinary directory rename that can
  replace an existing empty directory, is insufficient. Support macOS/Linux
  explicitly; fail without publication if the required primitive is unavailable.
  On handled failure remove only this invocation's staging directory. A losing
  initializer cleans its own stage, opens the winner and applies the same
  existing-vault validation/metadata checks; it never merges trees. Successful
  publication leaves no owned staging or lock artifact outside `.forgia`.
  Crash leftovers with that staging prefix produce a warning, are never treated
  as a vault and are never automatically read, resumed or deleted; their owner
  must reconcile them separately. Atomic publication, not an outside lock, is
  the initialization race boundary.
- For an existing valid vault, init is a byte-for-byte no-op: no filling missing
  templates, upgrading configuration or rewriting policy. Require a readable
  regular constitution and valid deny policy; parse configuration if present
  without enabling integrations. Known stored name/language differences return
  conflict. Older vaults without that metadata return `created:false` with a
  warning that requested metadata was not applied. Their existing rules remain
  authoritative. Repeating the same successful init is safe.

### Native project context

`forgia_vault_authoring_context({kind:"architecture"|"fd"|"sdd"})` returns
`{documents:[{path,content,revision}], project_name:string|null,
document_language:string|null}`. Paths are project-relative and revisions hash
exact bytes. This is a fixed-scope read tool, not prompt execution or arbitrary
file access. It returns the actual constitution and deny policy, existing
top-level dev-guide Markdown and `principles/`/`lang/` Markdown, plus the selected
family's existing templates. Architecture returns the six **current canonical
architecture files**, which may now contain authored content, plus the context
template; it does not pretend those live files are untouched embedded templates.
FD/SDD select their `_templates` documents. Required
constitution, policy or family templates missing/unreadable/denied are errors;
optional dev-guide folders may be absent. Read checks precede enumeration and
parsing. Reject symlinks, duplicate YAML metadata and responses exceeding a
bounded 2 MiB total rather than truncating rules silently. Unknown legacy
project/language metadata returns null, never a guess from chat language.

The client uses this result together with its supplied method and intent before
authoring, and records the relevant context revisions for review/handoff. A
second client reads the same live context and detects changes; this tool does
not promise a transaction across separately edited documents. No new method
registry, MCP prompt family or external context provider is introduced.

### Complete FD/SDD create, read and update

Keep the existing tool names and metadata arguments:

| Tool | Required authoring arguments | Result |
| --- | --- | --- |
| `forgia_vault_fd_create` | `title`, `body`; optional existing metadata and new optional `id` | Full document result |
| `forgia_vault_fd_get` | `id` | Full document result |
| `forgia_vault_fd_update` | `id`, `expected_revision`, at least one update field or `body` | Full document result |
| `forgia_vault_sdd_create` | `fd`, `title`, `body`; optional existing metadata and new optional `id` | Full document result |
| `forgia_vault_sdd_get` | `fd`, `id` | Full document result |
| `forgia_vault_sdd_update` | `fd`, `id`, `expected_revision`, at least one update field or `body` | Full document result |

A full document result retains existing top-level metadata and adds
`{id, fd?, path, frontmatter, body, revision}`. `path` is project-relative;
`frontmatter` is the parsed YAML object; `body` is the exact Markdown after the
frontmatter delimiter; `revision` is lowercase SHA-256 of the entire stored
file's bytes. Create/update return only after successful readback. Bodies are
nonempty UTF-8 Markdown, at most 1 MiB. Reject a first significant line equal to
`---` (after an optional UTF-8 BOM and leading whitespace), rather than accepting
or stripping a leading frontmatter block or ambiguous leading separator.
Preserve body bytes, diagrams, tables and Work Log text; never replace
them with a heading, trim significant whitespace or drop unknown frontmatter.

Reuse existing ID formats and directories, including existing slugged filenames.
Explicit IDs must have the correct `FD-` or `SDD-` prefix for their document kind,
with the existing bounded alphanumeric suffix; path syntax is never an ID.
Optional explicit IDs are recommended for resumable clients. Existing automatic
FD IDs are four hexadecimal characters derived from time/counter/hash input;
they are not deterministic title identities or collision-proof identifiers.
SDD IDs remain sequential per parent. Preserve these automatic formats, but
check occupancy under the vault lock and fail on collision without retrying a
guessed ID. Explicit IDs let a client address uncertain create outcomes.
Create is always create-only:
an occupied ID produces a conflict, never an overwrite or a second guessed ID.
Allocate automatic IDs and create files under one interprocess vault lock.
`fd_list({status?})` and `sdd_list({fd,status?})` retain their existing result
shape and add `path`/`revision` to each item. Resolve an ID against every eligible
document before get/update/create, and before using an FD as an SDD parent. More
than one document with the same ID is `conflict`, never first-match selection;
an occupied unique ID also conflicts on create. Lists expose duplicate documents
as separate items with their actual paths/revisions and `ambiguous_id:true`;
they never merge them into one ID-keyed entry. A status filter does not change
ambiguity detection over the underlying candidate set. Existing duplicate FD
identities in this repository make this a required behavior, not a hypothetical
future migration. Denied/corrupt candidates still fail without disclosure.
A client can reconcile an uncertain
create with an explicit ID and get; non-unique title matches are not proof of
success and must not trigger an automatic duplicate create.

All authoring updates, including metadata-only updates, require
`expected_revision`. Compare, patch and atomically replace under the same lock.
Stale/missing revisions produce conflict with no change. Preserve ID, FD parent,
unknown fields and nested YAML types; body-only changes must preserve original
frontmatter bytes, and metadata-only changes must preserve original body bytes.
Existing YAML SDD artifacts are not converted: return `unsupported_format` for
get/mutation in authoring mode rather than treating them as Markdown. A list
encountering such an artifact also returns `unsupported_format` without partial
success. Any YAML SDD candidate in the selected parent directory also blocks
authoring create/allocation with `unsupported_format`: do not skip it, reuse its
ID, convert it or choose the next number from Markdown files alone. Existing
ordinary-mode legacy representation remains supported through policy-aware
reads; it is not permission to bypass the safe store. Do not silently skip a corrupt
or denied candidate during ID resolution or list operations.

In authoring mode reject `status`, `reviewed` and `reviewer` arguments on either
create tool, including values equal to defaults. Create FDs as `planned`,
`reviewed:false` and SDDs as `planned`; these fields can change only through an
explicit revision-guarded update after creation. An SDD requires a
parent with `reviewed:true` and status `approved` or `in-progress`. Review updates
remain explicit caller actions using existing fields and actual evidence; the
server must not invent a reviewer, human signature or approval. Body persistence
does not certify semantic completeness or acceptance. Existing clients outside
authoring mode keep metadata-only calls; `body` updates there also require the
revision guard. All new body paths share the safe storage implementation.

### Minimal architecture and bounded-context authoring

Use the existing scaffold's six files, relative to `.forgia`:
`architecture/system-context.yaml`, `containers.yaml`,
`technology-decisions.yaml`, `quality-attributes.yaml`, `constraints.yaml`, and
`glossary.yaml`, all inside `architecture/`; contexts are
`contexts/<kebab-case-name>.yaml`. No new architecture schema family.

| Tool | Arguments | Application result |
| --- | --- | --- |
| `forgia_vault_architecture_get` | `{}` | `{artifacts:[{path,content,revision,state}],legacy:[{path,revision}],conflict:boolean}` |
| `forgia_vault_architecture_write` | `{path,content,expected_revision,mode}` | `{path,revision,created}` |
| `forgia_vault_context_get` | optional `{name}` | Same read result, one or all contexts |
| `forgia_vault_context_write` | `{name,content,expected_revision,mode}` | Same write result |

Architecture `path` is an enum of those six complete paths, not a general path.
Context names match `^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`, at most 80 characters.
Context template filenames are not authored contexts. `content` is complete
YAML, at most 1 MiB; reject duplicate keys, invalid shapes and a context name
different from the selected basename. Preserve raw content, including fields
allowed by existing scaffold schemas; do not round-trip through the current
lossy architecture structs. Shape checks are not a semantic architecture review.
At minimum require a mapping root: system context has string `name` and
`description` plus an `actors` sequence; the other files have respectively
`containers`, `decisions`, `attributes`, `constraints` or `terms` sequences of
mappings. Contexts have string `name`, a `responsibilities` sequence, and the
existing `interfaces`/`dependencies` structures when supplied. Check known fields
against the embedded template types, retaining unknown extension fields; do not
silently convert the old monolithic schema into this layout.

`state` is `missing`, `template` or `authored`; only exact current embedded
template bytes qualify as `template`. Missing revision is the literal `absent`.
Required `mode` is `initialize` (missing or exact template only) or `update`
(explicit replacement of authored content). Both require the current revision;
an absent target accepts only `expected_revision:"absent"`. These operations
share the document store's policy, lock, containment and readback rules.

Report legacy `architecture/system.yaml` and `architecture/contexts/` explicitly;
authored legacy files set `conflict:true` and block writes in that scope. Preserve
them without migration or choosing between representations. Do not silently
overwrite existing authored canonical files during initialization. Correcting
all legacy analysis readers/composite tools is outside this slice: this mode
does not register them, and its own readback uses canonical raw files.

### Policy and filesystem boundary

In both modes, read and parse an existing vault's actual deny policy before
`WireProviders`, composite registration or exposure of vault tools. SDD-001
implements the FD-009 semantics at MCP startup: missing/unreadable/malformed
policy is a contextual startup error, never a nil guard or empty-rule fallback.
All ordinary native vault operations, including get/list/create/update/validate,
status aggregation and threat-model reads, route through the
same policy-aware store and actual-path resolution as authoring calls; keeping
an older response shape does not preserve an unsafe filesystem path. Existing
ordinary metadata-only update compatibility remains as specified above, while
body changes require revisions. This FD does not claim control over arbitrary
external-provider side effects. Before each native vault tool operation,
reload the policy so a long-lived session cannot retain permission after it was
removed or tightened. A present valid empty policy retains existing parser
semantics; init nevertheless always installs the full embedded default policy.

Enforce read/write rules against the **actual** canonical project-relative path,
including slugged documents; do not check a synthesized `FD-ID.md` path while
writing a different discovered file. Check before enumeration/parsing/body reads
and metadata aggregation. Denied data must not leak via list results or errors.
Reject absolute request paths, traversal, symlink components/targets and paths
outside the bound root. Use read rules for reads, not write rules, so a protected
constitution can still be read when its read policy permits it. Writes can target
only the enumerated artifact families, never config/constitution/guardrails.

Once a valid vault exists, use a single fixed `.forgia/.authoring.lock` regular
file for cooperating writers in both modes. Create it owner-only with exclusive
creation if absent, reject symlinks/non-regular entries, and use an OS advisory
lock with bounded context-aware acquisition. Never unlink the lock file during
normal cleanup: changing its inode would split concurrent lock holders. The
server must distinguish internal lock bookkeeping from user document mutation;
init never changes existing document/config/policy bytes, even if a subsequent
authoring write creates this internal lock. No lock is written beside `.forgia`.
The lock covers ID allocation, ambiguity checks, actual-path resolution,
revision comparison and publication. Recheck policy immediately before writing.
Use root-relative filesystem operations and no-follow/no-replace primitives;
do not claim security from lexical `filepath.Join` alone. This is not a sandbox
against another process with the same OS identity, nor a multi-document atomic
transaction. Partial multi-document success remains visible in returned receipts;
the client reads and reconciles it rather than replaying the whole sequence.

In authoring mode `forgia_vault_validate` accepts an FD selector or a canonical
project-relative Markdown SDD path only. Apply policy/containment before reading
the SDD, parent or referenced paths; never contact a knowledge provider. Reuse
the existing structural checks without claiming full semantic completeness or
adding new schema families. Neither validation nor successful writes mark a task
accepted or start implementation.

## Planned SDDs and ownership

Gate 1 must pass before these SDD files are generated. Both require isolated
worktrees, tests and a completed Work Log. They execute sequentially because
their MCP/vault surfaces overlap.

1. **SDD-001 — Bound startup, safe bootstrap and complete contract storage.**
   Own command startup flags/wiring, pure embedded scaffold helper, native init
   provider, fixed-scope authoring-context read tool, root/policy/file helpers,
   native authoring validation, FD/SDD CRUD/list revisions and body
   preservation. Own the relevant `cmd/forgia/cmd/mcp.go`, `internal/mcp/vault*`,
   `internal/vault` storage code and focused tests. Do not call or change optional
   integration initializers. Correct ordinary-mode startup to load policy before
   provider wiring with FD-009 failure semantics; route ordinary native vault
   operations through the same safe store. Implement authoring validate here,
   using scoped native structural checks and zero knowledge-provider calls.
   Implement process-safe initialization/create/update, duplicate-ID conflicts,
   fail-closed reads/writes and required parent review gating. Add real stdio
   tests for absent/existing vaults, complete document round trips and conflicts.
   The interface to SDD-002 is the scoped store: read exact bytes/revision,
   create-only publication and guarded replacement under the common lock.
2. **SDD-002 — Canonical architecture/context tools and integration wiring.**
   After SDD-001 integration, take ownership of its affected MCP/vault files for
   the four tools, fixed schemas/path scopes and legacy-conflict behavior. Add
   user-facing MCP documentation and binary E2E tests covering all steps below.
   Keep existing architecture data and FD-010 untouched. This is the final
   integration wiring SDD, including the selected-client handoff evidence.

Before either slice, verify that the integrated protocol candidate passes its
existing suite on Go 1.25 and Go 1.27. Retain string/numeric IDs, notification
silence, standard content envelopes, bounded malformed-reader termination,
pending-call cancellation, same-ID upstream-request discrimination and unknown
tool behavior. This FD adds native authoring, not a transport rewrite. Candidate
code is not accepted merely because it was copied into a worktree.

## Acceptance and tests

- Real binary/stdin MCP test: start in a fresh existing project with no vault,
  initialize, fetch actual constitution/guides/templates via authoring_context,
  create all six architecture documents and one meaningful context,
  create a full FD, record an explicitly simulated review in the test fixture,
  create a complete SDD, validate and read back exact bodies and file hashes.
- End that connection, start a second client at the same root, read the same
  native IDs and update a Work Log using the observed revision. The first
  client's stale revision must fail without changing bytes.
- Initialization repeat preserves all hashes; existing invalid policy, symlink
  vault, incomplete directory and metadata conflict never trigger repair.
  Concurrent initializers never replace another vault, including an empty one.
  No pre-init lock exists. Handled failure cleans only its own stage; crash-stage
  fixtures warn and remain untouched. After success this invocation leaves no
  persistent artifact outside the vault; pre-existing crash stages remain
  warned and untouched. Two writer processes use the same in-vault lock inode
  across operations.
- All four flag combinations are tested. Either lone flag fails before writes
  or providers start; both enable authoring; neither preserves ordinary cwd mode.
  In ordinary mode invalid policy prevents a sentinel provider from starting.
  Valid empty policy retains FD-009 parser semantics without silently becoming
  the fallback for a load failure.
- Invalid root/path/ID/YAML/body, denied read/write, actual slugged-path denial,
  unreadable or removed policy, symlink escape and corrupt candidates fail
  explicitly without exposing denied content or modifying unrelated files.
- Two processes cannot both replace a document from one expected revision or
  allocate the same automatic SDD ID successfully. Explicit occupied IDs conflict;
  an ambiguous create can be reconciled by ID/readback, never title-only replay.
- A fixture with two differently named Markdown FDs both declaring `FD-006`
  proves get/update/create and SDD-parent resolution return conflict; list keeps
  both actual paths and ambiguity markers. Add duplicate SDD and denied candidate
  cases. A legacy YAML SDD blocks authoring allocation without any ID reuse.
- Unknown frontmatter and nested values survive updates; body-only and
  metadata-only updates preserve the complementary bytes. Full bodies include
  diagrams, Unicode, leading/trailing whitespace and a Work Log; no heading-only
  success. Existing YAML SDDs remain byte-identical on rejected mutation.
  Authoring create tools reject status/review flags; leading frontmatter bodies and invalid
  language tags fail explicitly. Authoring context returns authored architecture
  bytes after template replacement, never stale embedded content.
- Sentinel executables prove zero calls to Git, trackers, provider binaries,
  package installers, shells or agents. Project files outside the new vault and
  owned staging/lock artifacts remain unchanged; stdout is protocol only.
- Architecture tests distinguish exact templates from authored/legacy data,
  exercise explicit updates and stale revisions, and prove canonical readback.
- Go tests, vet and build pass on the Go 1.25 baseline; MCP regressions also pass
  on Go 1.27. Record exact commands/toolchains and outcomes in Work Logs.
- Before claiming the integration ready, record a bounded real-client run on an
  authorized disposable project, including handoff to a second selected client,
  native IDs, model/client identity when available, artifact hashes and actual
  review evidence. Unit doubles alone are not proof of the selected-client flow.
  External implementation execution is a separately coordinated acceptance step,
  not a Forgia subprocess or this FD's test runner.

## Constraints and review state

Threat considerations: bootstrap must not turn a missing policy into permission
to overwrite an existing vault; exact root binding and no-follow operations
prevent path substitution; atomic publication and a stable lock prevent competing
writers from choosing different authorities. Policy errors, duplicate identities
and stale revisions fail closed. Native tools do not verify that a caller's
review attribution is truthful; the coordinator must retain actual review
evidence. The same OS account can still modify files outside this protocol, and
external providers remain outside the authoring-mode guarantee.

No embedded SDD execution, scheduler, agent selection, optional installation,
tracker migration, generic filesystem API, new contract schema family or
automatic commit/push/deploy. Preserve existing config, policy, documents and
history. Do not change the project's constitution or deny file to make tests
pass. Product documentation uses English and contains no private consumer names.

This approved scope takes ownership only of the bounded
authoring subset that FD-010 also proposes. Reconcile future FD-010 implementation
against it before assigning overlapping work; this document does not modify or
approve FD-010. Missing APIs must remain explicit errors until implemented.

Gate 1 **passed for revision 3** on 2026-12-01, reviewed by **claude/Opus (AI)**.
The coordinator verified that result live and requested recording it here. The
reviewed, frozen document had SHA-256
`92317cffdd8a87e8110b152b0b89a86ca5d8f62266183126092df1a0b0c7f2bb`;
its hash was checked before this review metadata was applied. This is not a
human signature, implementation verification, Gate 2 or release approval.
The coordinator retains the exact independent review report and hash evidence.

For provenance, independent Opus review of revision 2 returned **FAIL**
for missing ordinary-mode policy work, ambiguous-ID handling, flag combinations,
validation ownership and lock/staging lifecycle. Revision 3 addressed those
findings and the associated input/legacy-format clarifications before passing.
Revision 2 adds fixed-scope native project context and explicit legacy YAML read
behavior after the internal consistency check; it did not pass independent Gate 1.
The two sequential execution contracts were generated only after that PASS:
`sdd/FD-011/SDD-001-native-mcp-bootstrap-contracts.md` and
`sdd/FD-011/SDD-002-architecture-authoring-integration.md`, relative to the vault.
Nonblocking review clarifications are specified there: private final vault mode,
lock-ignore documentation, ordinary-mode behavior changes and a single body
authority for new SDD creation. Gate 2/3 evidence still precedes merge or
publication. No publication is performed by this design task.
