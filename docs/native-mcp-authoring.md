# Native MCP project authoring

`forgia mcp serve` can author a Forgia vault end to end for an MCP client: bootstrap
the vault, write the architecture and bounded contexts, create and review a
Feature Design (FD), create a complete SDD, and let a second client continue the
SDD Work Log. Everything goes through one safe store. In authoring mode the server never starts a
model, a knowledge provider, an installer, a tracker or an implementation agent.

This guide documents the implemented interfaces. Anything marked *future* does not
exist yet.

## What Forgia does and does not do

| Concern | Who does it |
| --- | --- |
| Create and read vault files, enforce policy, revisions and locking | Forgia (this server) |
| Structural validation: YAML shape of architecture/contexts, required SDD sections | Forgia |
| Writing the architecture, FD and SDD *content*, and judging whether it is sound | The client and its model |
| Independent review and approval of an FD | A reviewer outside Forgia; Forgia only records the fields you send |
| Executing an SDD, dispatching agents, accepting results | The coordinator outside Forgia |
| Migration of legacy architecture data, a task runner, a tracker | *Future*; not provided |

Structural validation never proves that an architecture is correct, that an FD was
really reviewed, or that an SDD was implemented. Record only what actually happened.

## Starting the server

```bash
forgia mcp serve --project-root /absolute/path/to/project --authoring
```

- `--project-root` and `--authoring` are a **pair**. Either flag alone is an error
  reported on stderr (exit code 1) before any file is touched. An empty root is an
  error too.
- The root is an explicit, fixed directory. It is resolved once; the filesystem
  root, missing paths, files and a pathname that is later replaced are rejected.
  There is no parent-directory or Git discovery and the process working directory
  is irrelevant.
- The project need not contain `.forgia`; `forgia_vault_init` creates it.
- Without the flags, `forgia mcp serve` keeps its ordinary current-directory mode
  (see [Ordinary mode changes](#ordinary-mode-changes)).
- Stdout carries JSON-RPC frames only; logs and startup errors go to stderr.
- `forgia skill` starts this same server for the duration of a shell planning run; see the `forgia skill` page of the documentation site.

Example client configuration:

```json
{
  "mcpServers": {
    "forgia": {
      "command": "forgia",
      "args": ["mcp", "serve", "--project-root", "/absolute/path/to/project", "--authoring"]
    }
  }
}
```

## Tool catalog

Authoring mode registers exactly these 20 authoring tools (the 15 of 0.8 and five paired-contract tools added in 0.9; a client that pins the catalog to 15 tools must accept five new ones). Results use the standard MCP
`CallToolResult`: the application JSON is the text of `content[0]`. A failed call
has `isError: true` and `{"error":{"code":"...","message":"..."}}`; an unknown
tool is a JSON-RPC protocol error. Arguments are strict: an unknown or mistyped
argument fails with `invalid_input` and nothing is written.

| Tool | Purpose |
| --- | --- |
| `forgia_vault_init` | Create the vault (`project_name`, `document_language`) |
| `forgia_vault_authoring_context` | Read the real rules and templates (`kind`: `architecture`, `fd`, `sdd`) |
| `forgia_vault_architecture_get` / `forgia_vault_architecture_write` | Read / write the six architecture files |
| `forgia_vault_context_get` / `forgia_vault_context_write` | Read / write bounded contexts |
| `forgia_vault_fd_create` / `forgia_vault_fd_get` / `forgia_vault_fd_list` / `forgia_vault_fd_update` | Feature Designs |
| `forgia_vault_sdd_create` / `forgia_vault_sdd_get` / `forgia_vault_sdd_list` / `forgia_vault_sdd_update` | SDDs |
| `forgia_vault_validate` | Structural SDD validation (legacy layout) |
| `forgia_vault_contract_create` | Create a paired FD or SDD (JSON plus generated Markdown plus lifecycle) from the v1 input form |
| `forgia_vault_contract_get` | Read a paired contract: stored JSON, exact Markdown, effective status, revisions, findings |
| `forgia_vault_contract_update` | Replace the contract under `expected_revision`; `rationale` is required after a hand edit of the Markdown |
| `forgia_vault_contract_validate` | Validate a paired contract read-only (schema, pair, lifecycle, staleness, permission narrowing, dependencies) |
| `forgia_vault_lifecycle_get` | Read the stored lifecycle with effective status, binding and history |

Error codes: `vault_not_initialized`, `invalid_input`, `invalid_policy`,
`policy_denied`, `conflict`, `unsupported_format`, `io_error` and, since 0.9,
`precondition_failed`.

`precondition_failed` means the call was valid but the state does not allow it. Its
envelope carries `details`, up to 50 entries `{rule, path, message, repair}`, with every
blocker of the call listed together:

```json
{"error":{"code":"precondition_failed","message":"the parent FD is planned, not approved",
 "details":[{"rule":"fd_not_approved","path":".forgia/fd/FD-001/lifecycle.json",
   "message":"the parent FD is planned, not approved","repair":"approve the FD first"}]}}
```

Authoring mode has no lifecycle writes, no export, no attempt records and no archive
tools: planning cannot approve or accept anything. The ordinary catalog has the full
set; see the [paired tools](https://forgia-labs.github.io/forgia/docs/mcp/paired-tools)
page. `contract_repair` is an ordinary-only tool.

### Paired contracts (0.9)

`forgia_vault_authoring_context` accepts `kind: "contract"`: the constitution, the deny
policy, the guides and the embedded v1 schemas, within a 2 MiB budget (the other kinds
are unchanged). `fd_get`, `sdd_get`, `fd_list` and `sdd_list` return `layout: "paired"`
or `"legacy"` per item; a paired item also returns `contract_path` and `markdown_revision`, and `flags` (for example `approval_stale`) only when its status carries any. The legacy write tools
(`fd_create`, `fd_update`, `sdd_create`, `sdd_update`) and the legacy `validate` refuse a
paired ID with `precondition_failed` and the rule `paired_layout`; the `repair` text names
the paired tool. An ID that exists in both layouts is a `conflict`.

Markdown rendering: the generated Markdown has one block per contract member between
`<!-- forgia:generated NAME -->` and `<!-- forgia:end NAME -->`; prose outside the blocks
is free. The stored JSON is canonical. A hand edit inside a block is `pair_block_drift`; a
Markdown that no longer matches the digest bound in the JSON is `pair_unbound`; valid but
non-canonical JSON is the warning `json_not_canonical`. `contract_update` accepts a hand
edit only with `expected_markdown_revision` and a `rationale`.

Numbers in contracts are integers within plus or minus 9007199254740991; MCP arguments
arrive as decoded floats, so a non-integral number or a larger one is `number_not_integer`
(`invalid_input`), and duplicate member names or raw number spellings cannot be seen over
MCP. `extensions` values follow the same rules, may not contain NUL or lone surrogates,
and the FD allows integers only.

### Path conventions (read this once)

Two conventions coexist and both are stable:

- **FD/SDD/init/context documents** (`fd_*`, `sdd_*`, `validate`,
  `authoring_context`, `init`) return **project-relative** paths such as
  `.forgia/fd/FD-901-equipment-reservation.md`.
- **Architecture and context tools** take and return paths **relative to `.forgia`**:
  `architecture/system-context.yaml`, `contexts/reservations.yaml`.

A client that joins them must prefix `.forgia/` itself.

### Revisions

A revision is the lowercase SHA-256 of the **exact stored bytes** of the whole
file. It is returned by every read and write. Writes and updates require the
revision you read (`expected_revision`); a stale revision fails with `conflict`
and changes nothing. A file that does not exist has the revision `"absent"`.
Writes return after reading the file back, with the actual hash.

## Step 1: initialize the vault

```json
{"name":"forgia_vault_init","arguments":{"project_name":"Equipment Reservation","document_language":"en"}}
```

Result: `{"created":true,"path":".forgia","ready":true}`. Before this call every
other tool fails with `vault_not_initialized`. The vault is staged and published
atomically with mode `0700`. Repeating `init` on a valid vault changes nothing
(`created:false`); it never repairs or fills in an existing vault. An existing
vault keeps its permissions.

## Step 2: read the real rules

```json
{"name":"forgia_vault_authoring_context","arguments":{"kind":"architecture"}}
```

Returns `{"documents":[{"path","content","revision"}],"project_name","document_language"}`:
the constitution, the deny policy, the developer guides, the six architecture
files, `contexts/_template.yaml` and every authored context. Record these
revisions; the content is the current bytes on disk, so after you author the
architecture this call returns your YAML, not the empty templates. Nothing is
truncated; a response over 2 MiB fails explicitly.

### Managed vault: the steering index and the `guides` argument

A vault is managed when it holds `.forgia/steering.toml`. The description above is
that of an unmanaged vault and is unchanged; there the argument `guides` is refused
with `invalid_input`. In a managed vault:

- No file under `.forgia/dev-guide/` is read or listed. If the directory is still
  there, the result has `warnings` with one entry that names `forgia migration plan`.
  In such a vault that command answers `migration_not_applicable`, because the vault
  is already managed: the migration runs before a vault is made managed. The way out
  by hand, and the migration itself, are described in
  `docs-site/content/docs/2.cli/15.migration.md`. No MCP tool starts a migration.
- The result gains the member `steering`:
  `{"pins_revision": "<sha256>", "guides": [{"ref", "package", "version", "document",
  "title", "path", "sha256", "size", "phases", "scopes"}]}`. It is the resolved list of
  `forgia steering resolve`, read offline, one entry per guide and without guide text.
  A vault with no active package has `"guides": []`.
- The optional argument `guides` is an array of `ref` strings from that index, at most
  32 and none twice. Exactly those guides are appended to `documents`, after every
  other document and in the order named, as `{"path","content","revision"}`; `revision`
  equals the `sha256` of the index entry.

```json
{"name":"forgia_vault_authoring_context","arguments":{"kind":"sdd",
 "guides":["steering:pcb-example@1.1.0#cad-layout-rules"]}}
```

Integrity read and content read are two different accesses:

- **Integrity read.** Before the index is returned, the resolver checks every indexed
  guide against the size and SHA-256 of its package manifest, which reads and hashes the
  installed file. It covers every guide, named or not, and it is the only access to a
  guide that was not named. A guide that was modified, removed or grown fails the call
  with `precondition_failed` and the rule of the resolver (`steering_modified`, or
  another `steering_*` rule for a receipt, a manifest or a pin). A failed resolve never
  reads as an empty index, and no document is returned with it.
- **Content read.** The bytes of a guide are read once per call, and only for a guide
  named in `guides`. They must still be the bytes the index describes; otherwise the
  call fails with `steering_modified`. No byte of a guide that was not named is
  returned, logged or stored.

Refusals: a `ref` that the index does not hold, a `ref` named twice, an empty or
multi-line `ref`, or more than 32 refs is `invalid_input`, and nothing partial is
returned. A guide path that the deny policy denies is `policy_denied` and its content
is not disclosed. The named guides count toward the 2 MiB bound: a guide that does not
fit fails the call with the same size error and is not read for content. The tool
catalogue stays at 20 tools; `guides` is the only change to a tool definition.

## Step 3: architecture and contexts

### Reading

`forgia_vault_architecture_get` takes `{}` and always returns all six slots in
lexical path order:

```json
{
  "artifacts": [
    {"path": "architecture/constraints.yaml", "content": "...", "revision": "<sha256>", "state": "template"}
  ],
  "legacy": [],
  "conflict": false
}
```

`forgia_vault_context_get` takes an optional `{"name":"reservations"}`. With a
name it returns that one slot (a missing context is `content:""`,
`revision:"absent"`, `state:"missing"`); without it, every authored context in
lexical order. `contexts/_template.yaml` is never listed as an authored context.

`state` is `missing` (no file), `template` (the bytes equal the **current embedded
template exactly**; a template with one extra byte is `authored`) or `authored`.

### Writing

```json
{"name":"forgia_vault_architecture_write","arguments":{
  "path": "architecture/system-context.yaml",
  "content": "name: Equipment Reservation Service\ndescription: Lets staff reserve shared lab equipment.\nactors: []\n",
  "expected_revision": "<revision from architecture_get>",
  "mode": "initialize"}}
```

Result: `{"path":"architecture/system-context.yaml","revision":"<sha256>","created":false}`.

| Rule | Detail |
| --- | --- |
| Paths | Exactly: `architecture/system-context.yaml`, `containers.yaml`, `technology-decisions.yaml`, `quality-attributes.yaml`, `constraints.yaml`, `glossary.yaml` |
| Context names | `^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`, at most 80 characters, stored as `contexts/<name>.yaml` |
| `mode` (required) | `initialize`: create an absent file or replace an exact embedded template; refuses authored content. `update`: replace authored content explicitly |
| `expected_revision` (required) | The current revision, or `"absent"` for a missing file (both modes may then create it) |
| `created` | `true` only when the file did not exist before |
| Content | One UTF-8 YAML mapping, at most 1 MiB, no duplicate keys, no YAML merge keys (`<<`), bounded alias reuse (benign anchors/aliases are fine), stored byte for byte |

There is no delete, rename, arbitrary path, configuration, constitution or policy
write. Comments and unknown extension fields in your content are preserved exactly.

Known fields are type-checked against the scaffold templates; unknown fields are
not. Required roots: system context needs string `name` and `description` and an
`actors` sequence of mappings; `containers`, `decisions`, `attributes`,
`constraints` and `terms` need their sequence of mappings; a bounded context
needs a string `name` equal to the requested name and a `responsibilities`
sequence of strings, with optional `ubiquitous_language`, `interfaces`,
`dependencies` and `status` in their template shape. This is a *structural*
check; it does not claim the architecture is sound.

### Complete example (equipment reservation)

`architecture/containers.yaml` — the client/API/storage boundary:

```yaml
containers:
  - name: Web client
    technology: TypeScript
    description: Browser UI used by staff to book equipment.
    bounded_context: reservations
    ports: ["443"]
    depends_on: [Reservation API]
  - name: Reservation API
    technology: Go
    description: Validates and stores reservations.
    bounded_context: reservations
    ports: ["8080"]
    depends_on: [Reservation database]
  - name: Reservation database
    technology: PostgreSQL
    description: Stores equipment and reservations.
    depends_on: []
```

`contexts/reservations.yaml` — responsibilities and an explicit interface:

```yaml
name: reservations
responsibilities:
  - accept, cancel and list equipment reservations
  - reject overlapping slots for the same equipment
interfaces:
  - with: web-client
    protocol: http
    contract: openapi/reservations.yaml
    direction: inbound
```

Other files follow the same rule: a decision (`decisions: [{id: TD-001, ...}]`), a
measurable quality attribute (`target: p95 < 300 ms at 50 concurrent users`), a
constraint and a glossary term. After writing, call the `_get` tools again and
compare the returned `content` and `revision` with what you sent.

### Retry and reconciliation

A multi-file authoring run can stop part-way (client crash, one stale revision).
Do not blindly replay every write: call `architecture_get`/`context_get` first and
write only slots whose current revision is still the one you expect. A replayed
`initialize` against a slot you already authored fails with `conflict`, by design.

## Step 4: the Feature Design

Create with an explicit `id` so an uncertain create can be reconciled by `fd_get`:

```json
{"name":"forgia_vault_fd_create","arguments":{
  "id":"FD-901","title":"Equipment reservation","author":"alice",
  "body":"# FD-901: Equipment reservation\n\n## Problem\n...\n\n## Architecture\n\n```mermaid\nflowchart LR\n  Client[Web client] -->|http| API[Reservation API] --> DB[(PostgreSQL)]\n```\n\n## Interfaces\nPOST /reservations ...\n\n## Constraints\n...\n\n## Tests\n...\n\n## Acceptance\n...\n\n## Context\n...\n\n## Constitution check\n...\n"}}
```

- **Body authority.** `body` is the complete Markdown body without frontmatter
  and is stored verbatim. Forgia generates the frontmatter (status `planned`,
  `reviewed: false`); you cannot pass `status`/`reviewed` to create.
- The result has `id`, `path`, `frontmatter`, `body`, `revision`.
- **Review.** After an independent reviewer approves the FD (outside Forgia),
  record it with the revision you reviewed:

```json
{"name":"forgia_vault_fd_update","arguments":{"id":"FD-901","expected_revision":"<fd revision>",
 "status":"approved","reviewed":true,"reviewer":"<the actual reviewer>"}}
```

Forgia stores these fields; it cannot verify them. Never record an approval that
did not happen. Metadata-only updates keep the body bytes and body-only updates
keep the frontmatter bytes.

### ID ambiguity

If two files declare the same FD or SDD ID, `get`, `update` and `create` fail with
`conflict` and `list` returns each file with its own `path`, `revision` and
`ambiguous_id:true` (also when a status filter would hide one of them). Resolve the
duplicate in the vault first; Forgia never picks one.

## Step 5: the SDD

An SDD requires a parent FD that is reviewed and `approved` (or `in-progress`).

### Step 5b: a paired SDD

For a **paired** FD, create the SDD with `forgia_vault_contract_create` instead. The ID must
already be listed in the FD's `planned_sdds` (an FD planner picks a free FD ID with
`forgia_vault_fd_list` plus the hash-ID syntax; an occupied ID is `conflict`), the FD must be
approved by a person other than its author, and the permissions may not widen the FD's:

```json
{"name":"forgia_vault_contract_create","arguments":{"kind":"sdd","fd":"FD-001","id":"SDD-001",
 "contract":{"schema":"forgia.sdd/v1","id":"SDD-001","fd":"FD-001","title":"Store","...":"..."},
 "rationale":"Store design.","actor":{"kind":"agent","name":"example-author"}}}
```

The full input is shown on the [paired example](https://forgia-labs.github.io/forgia/docs/examples/paired-contract).

```json
{"name":"forgia_vault_sdd_create","arguments":{"fd":"FD-901","title":"Reservation API","body":"# SDD-001: Reservation API\n\n## Scope\n...\n\n## Interfaces\n\n```mermaid\nsequenceDiagram\n  Client->>API: POST /reservations\n  API->>DB: INSERT\n  DB-->>API: ok or conflict\n  API-->>Client: 201 or 409\n```\n\n## Constraints\n...\n\n## Test Requirements\n...\n\n## Acceptance Criteria\n- [ ] Overlapping slots are rejected.\n\n## Context\n\n- `.forgia/architecture/system-context.yaml`\n- `.forgia/contexts/reservations.yaml`\n\n## Constitution Check\n- [ ] ...\n\n## Work Log\n\n### Agent\n- Executor: not started\n"}}
```

The ID is allocated (`SDD-001`) unless you pass an explicit `id`; an existing ID
conflicts. Then validate:

```json
{"name":"forgia_vault_validate","arguments":{"fd":"FD-901"}}
```

`validate` checks the frontmatter fields, the eight required sections
(`## Scope`, `## Interfaces`, `## Constraints`, `## Test Requirements`,
`## Acceptance Criteria`, `## Context`, `## Constitution Check`, `## Work Log`),
that the parent FD resolves to exactly one document, and that backticked context
paths are safe, allowed by the policy and present. It is structural only.

## Step 6: resuming with a second client

A second client connects to the same `--project-root`, calls `sdd_get` (it
returns the body and the current `revision`), and continues the Work Log with
`sdd_update`:

```json
{"name":"forgia_vault_sdd_update","arguments":{"fd":"FD-901","id":"SDD-001",
 "expected_revision":"<revision from sdd_get>","body":"<complete body with the new Work Log entry>"}}
```

An older revision fails with `conflict`. Forgia does not record or guess session
identity or model: write the client/model name into the Work Log yourself only
when the client supplies it. Replaying `sdd_create` with an existing ID conflicts
instead of creating a duplicate task. Dispatching the SDD to an implementation
agent and accepting its result happen outside Forgia.

### Resuming a paired SDD

For a paired SDD the second client reads, it does not edit a Work Log: `forgia_vault_contract_get`
returns the contract and revisions, `forgia_vault_lifecycle_get` the stored and effective status,
and (ordinary mode) `forgia_vault_attempt_list` the attempts. `WORKLOG.md` is generated from the
attempt records; nobody edits it.

## Policy and safety

- Every read and write is checked against the **actual** path using the vault's
  `guardrails/deny.toml`, reloaded on every request. A missing, unreadable or
  malformed policy fails the request (`invalid_policy`); a denied path fails with
  `policy_denied` and never discloses content. Writes need both write and read
  access because every write is read back.
- Symlinks are never followed at any path component, including a symlinked
  `contexts` directory or architecture file, and non-regular files are rejected.
- Writes take the fixed vault lock and compare revisions under it, so two server
  processes that race from one revision produce exactly one success and one
  `conflict`.
- `.forgia/constitution.md`, `config.toml` and the deny policy are never writable
  through these tools.

### Legacy architecture data

Older Forgia versions wrote `architecture/system.yaml` and
`architecture/contexts/*`. Authoring leaves them untouched. `architecture_get` and
`context_get` list their paths and revisions under `legacy`; if any of them has
content, `conflict:true` and **both write tools (`architecture_write`, `context_write`) refuse** with `conflict`.
Forgia does not choose a representation, migrate silently or treat unfamiliar
legacy data as a disposable template. A denied, unreadable, non-UTF-8 or syntactically invalid legacy
entry is an explicit failure (`unsupported_format`/`policy_denied`), not proof of absence; its bytes are never modified. YAML-format SDDs
(`SDD-*.yaml`) are likewise `unsupported_format` in authoring mode. No migration
tool is provided; resolve the legacy files yourself before authoring.

## Vault mode and the lock

- A vault created by `init` has mode `0700`. An existing vault keeps whatever mode
  it has; Forgia does not change it.
- The lock is `.forgia/.authoring.lock`, created owner-only (`0600`) the first
  time a mutation needs it (not by `init`). It is an advisory `flock`, never
  unlinked, and every writer uses the same inode. Waiting is bounded to 15
  seconds (then `conflict`). An existing lock that is group/other accessible is
  rejected, not repaired. It protects cooperating writers only.
- Do not commit the lock and never delete it while a writer may run. Git is
  operator-managed; if you want to ignore it, add one line yourself:

```gitignore
/.forgia/.authoring.lock
```

  (or `.authoring.lock` in the vault's own ignore file). Forgia never edits an
  existing ignore file and runs no Git command.
- A crash can leave staging entries: `.forgia-init-<random>` in the project root
  (from `init`) or `.tmp-<hex>` files beside a document. Forgia only warns about
  stale init stages. Before removing one, identify its owner (no running
  `forgia mcp serve` for that root, and the contents/timestamp match a failed
  run) and remove that single entry yourself. Never delete every matching entry
  automatically.

## Ordinary mode changes

The shared safe store also changed the **ordinary** `forgia mcp serve` (no
flags), not only authoring mode:

- A missing, unreadable, non-regular or malformed `.forgia/guardrails/deny.toml`
  now prevents startup (and therefore provider startup) with the cause on stderr.
  A valid empty or comment-only policy stays valid.
- FD/SDD reads use the safe store: actual-path policy, no symlink following.
- Duplicate IDs conflict on `get`/`update`/`create` and `list` returns every
  conflicting path with `ambiguous_id:true`.
- Errors are now `isError` envelopes with `{"error":{"code","message"}}` instead
  of plain text; results gained `path`, `revision`, `frontmatter` and `body`.
  Body updates require `expected_revision`.
- The four architecture/context tools are **not** registered in ordinary mode.
- Since 0.9 the ordinary catalog also serves the paired-contract tools, the lifecycle, export,
  revalidate and repair tools, the seven attempt and finalization tools (`attempt_open`,
  `attempt_report`, `attempt_review`, `attempt_decide`, `sdd_finalize`, `attempt_get`,
  `attempt_list`), the steering recheck tool (`attempt_steering_recheck`, reviewer and
  coordinator sets; it refuses with `steering_unselected` while the project selects no
  steering) and the read-only archive tools (`archive_resolve`, `archive_get`,
  `release_get`): 31 ordinary vault tools in all. `forgia mcp serve --role executor|reviewer|coordinator`
  restricts them to a role set; it is a convenience, not a security boundary.

## Not covered here

- Real selected-client acceptance (a live client with an actual independent
  review) is recorded separately by the coordinator; `go test` does not perform
  it. The automated equipment-reservation fixture uses an explicitly synthetic
  approval and is not evidence of a real review.
- The older analysis readers and composite `arch_init`/architecture analysis tools
  are not registered in authoring mode and were not changed.
- Windows is unsupported for `init` and locking; they fail explicitly.
