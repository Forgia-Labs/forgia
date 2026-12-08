# Forgia architecture

This is a short description of how Forgia 0.9 is built. It is a map, not a
specification: the command and tool references are the authoritative sources
(see [Where to look next](#where-to-look-next)).

## Scope

Forgia **plans, validates and hands off**. It owns the `.forgia/` vault (the
artifacts and the rules for changing them), the gates between lifecycle steps, and
the interfaces through which people and agents read and write the vault. It does
not execute SDDs, dispatch implementation agents, run containers or sandboxes, or
accept implementation results. Those belong to the external execution environment
and its coordinator.

## Lifecycle and gates

```
Architecture ──→ FD ──→ Gate 1 ──→ SDD(s) ──→ validate ──→ handoff ──→ (external) ──→ Gate 2 ──→ Gate 3
 arch-init      fd-new  FD review   fd-sdd   forgia validate            implementation  verify    close
```

- **Architecture** (optional first step): six architecture files (system context,
  containers, technology decisions, quality attributes, constraints, glossary) and
  bounded contexts, written by `arch-init` / `arch-update`.
- **Feature Design (FD):** one per feature. Statuses: `planned`, `approved`,
  `in-progress`, `complete`, `closed`, `rejected`, `abandoned`.
- **Gate 1 (FD review):** an FD must be reviewed and approved before SDDs are
  generated. Forgia records the reviewer fields it is given; the review itself
  happens outside Forgia.
- **SDD:** an execution contract per component. Statuses: `planned`, `validated`,
  `in-progress`, `done`, `failed`, `cancelled`. `forgia validate` checks
  frontmatter, required sections, the deny policy and declared boundaries.
- **Handoff:** the validated SDD is given to an external executor, which fills the
  mandatory Work Log. Forgia does not observe the implementation.
- **Gate 2 (verify)** and **Gate 3 (close):** acceptance criteria, tests and Work
  Logs (or, for paired SDDs, the attempt records and the generated `WORKLOG.md`)
  are checked by an independent reviewer; closing sets the FD status `closed` and
  records a retrospective. Closing never archives; archiving is a separate step.

### Stored and derived statuses (paired features, 0.9)

The statuses above are the legacy ones. A paired FD stores `planned`, `approved`,
`rejected`, `abandoned` or `closed`; a paired SDD stores `planned`, `ready` or
`cancelled`. Everything else is **derived** each time it is read (`internal/contract`
and `internal/records`), never stored: an SDD is, by first match, `finalized`,
`cancelled`, `accepted` (the latest attempt is accepted for the current contract
revision), `in-progress` (an attempt exists), `ready` (bound to the current revision)
or `planned`; an FD is `complete` when every planned SDD is finalized or cancelled and
at least one is finalized, `in-progress` when an SDD is in progress, accepted or
finalized, otherwise `approved`. The flag `approval_stale` marks an approval or
readiness bound to an older contract revision. A contract change after acceptance
returns the SDD to `in-progress`. Words: **finalize** (`sdd_finalize`, an SDD is
accepted and bound), **close** (stored FD status `closed`), **archive** (`forgia archive
pack` only).

### Planning gate

A planning run (`forgia skill`) is judged on the files it changes: for legacy documents
the frontmatter gate fields; for paired features any change to a `lifecycle.json`, to
records (attempts, `finalization.json`) and to the contract files of an approved FD or a
ready SDD. `fd-review` is not exempt: no planning method can write a lifecycle. Archive
packs, retired and quarantine files and `tmp/` are snapshotted as metadata only.

Optional advisory steps (architecture review, threat model) exist as methods but
do not gate anything.

## The vault

The vault is a plain-file directory, `.forgia/`, committed with the project:

```
.forgia/
  constitution.md        immutable project rules
  config.toml            project configuration
  guardrails/deny.toml   read / write / execute deny patterns
  architecture/          the six architecture files
  contexts/              bounded contexts
  fd/                    Feature Designs (legacy files) and paired FD folders
  sdd/<FD-ID>/           SDDs, with Work Logs (legacy)
  archive/               verified ZIP packs, catalog, releases (optional, 0.9)
  dev-guide/             principles and language conventions
```

### Layout of a paired feature

```
.forgia/fd/FD-001/
  FD-001.json            authoritative contract (canonical JSON)
  FD-001.md              generated Markdown for people
  lifecycle.json         stored status, approval binding, history
  sdd/SDD-001/
    SDD-001.json         the SDD contract
    SDD-001.md           generated Markdown
    lifecycle.json
    attempts/a-1/        attempt.json, bundle.json, executor-report.json,
                         review-01.json, decision.json (immutable records)
      contract/          FD-001.json/.md and SDD-001.json/.md as the attempt consumed them
    finalization.json    the accepted attempt, decision digest, retrospective
    WORKLOG.md           generated view of the records
```

The contract copies an attempt consumed (the FD and the SDD, under `contract/`) live in that attempt's own folder, so a later contract
change cannot rewrite what the attempt saw. Rendering: the JSON is canonical; the
Markdown has generated blocks between `forgia:generated` and `forgia:end` markers and
free prose outside them (`pair_block_drift` and `pair_unbound` report edits;
`json_not_canonical` is a warning; `contract_update` takes a `rationale` to accept a hand
edit). `WORKLOG.md` is a generated view: the records are the truth.

All reads and writes made on behalf of the MCP server and planning harness go
through one safe store (`internal/vault`). It resolves paths against a fixed
project root, never follows symlinks, checks every actual path against the deny
policy, stores a revision (SHA-256 of the whole file) with every document, and takes an advisory
lock for mutations. A write that carries a stale `expected_revision` fails with
`conflict` and changes nothing. Details: [`native-mcp-authoring.md`](native-mcp-authoring.md).

## Guardrail layers (no sandbox)

Forgia makes policy and integrity guarantees about its own file access. It makes no
isolation guarantee about the harness or executor you choose.

1. **Deny policy, fail closed.** `.forgia/guardrails/deny.toml` is loaded before any
   read or write. A missing, unreadable or malformed policy stops `forgia validate`,
   `forgia skill` and `forgia mcp serve`.
2. **Safe store.** Actual-path checks, no symlink traversal, no writes to
   `constitution.md`, `config.toml` or the deny policy through MCP tools.
3. **Planning context.** The context a planning method receives is composed from
   policy-checked files and includes the deny rules as instructions to the harness.
4. **Change report.** After a `forgia skill` run, Forgia reports the changes it
   finds under `.forgia/`. Completion never means review approval.
5. **Credential hygiene.** The `claude` adapter strips provider credentials from
   the harness environment; Forgia itself never reads them.

Anything stronger (OS isolation, network limits, container sandboxes) is the
responsibility of the environment in which you run the harness or executor.

## Interfaces

- **CLI** (`cmd/forgia/cmd`): `init`, `doctor`, `status`, `validate`, `sync`,
  `skill` (and `skill show`), `skills`, `mcp serve`, `version`, `completion`, and,
  since 0.9, `contract`, `lifecycle`, `attempt`, `sdd finalize` and `archive`. Their
  exit codes: `0` success, `1` precondition failed or invalid, `2` usage or invalid
  input, `3` conflict, `4` policy, vault, format or I/O failure.
- **MCP, ordinary mode** (`forgia mcp serve`, current directory): requires an existing vault
  and valid policy; exposes the FD/SDD read, list, create, update and validate
  tools, the paired-contract, lifecycle, attempt and archive-read tools (30 ordinary vault tools; `--role executor|reviewer|coordinator` restricts them, a convenience and not a security boundary), subprocess providers configured under `[mcp]` and `[knowledge]` in the
  project config, and the embedded methods as MCP tools.
- **MCP, authoring mode** (`--authoring --project-root ABS`): binds one explicit
  root, registers exactly 20 authoring tools (init, authoring context,
  architecture and context read/write, FD and SDD create/get/list/update,
  validate, and the five paired-contract tools `contract_create`, `contract_get`,
  `contract_update`, `contract_validate`, `lifecycle_get`), and starts no providers, models or other processes. Used by clients
  that author a vault from scratch and by `forgia skill`.

## Archive model

Archiving moves finished FDs and SDDs out of the active vault into **immutable ZIP packs**
under `.forgia/archive/` (`internal/archive`):

```
.forgia/archive/
  packs/        pack-YYYYMMDD-xxxxxxxx.zip and .index.json
  catalog/      one entry per item revision, by identity
  releases/     named sets of pinned item revisions (JSON and generated Markdown)
  journal/      one record per transaction (the recovery state)
  retired/      packs replaced by repack: moved, never deleted
  quarantine/   files recovery could not attribute: moved, never deleted
  tmp/          per-transaction scratch space
  .archive.lock
```

An item is an FD, an SDD or a legacy FD, identified as `fd:FD-x`, `sdd:FD-x/SDD-y` or
`legacy-fd:FD-x`; an **item revision** is a SHA-256 over its files, and `identity@revision`
pins one exact version. A release cites item revisions, not packs, so a `repack` does not
break it. Every write is a journaled transaction (`planned`, `built`, `published`,
`committed` or, for a repack, `retiring`, ending `done` or `aborted`); `forgia archive recover` completes or aborts an
interrupted one and never deletes a pack, an index, a retired or a quarantined file. The
lock order is the archive lock first, the vault lock second.

### What compression does and does not do

ZIP shrinks the working tree and gives integrity checks and stable references. It does
not remove anything from Git history. It does not hide denied content: the read policy is
re-checked on every read of an archived file. It does not delete retired or quarantined
packs. The first read of an archived file in a new process hashes its whole pack once (up to
1 GiB).

| Limit | Value |
|-------|-------|
| Members per pack | 2,000 |
| One member | 32 MiB |
| One pack | 1 GiB |
| Compression ratio of a member | 1,000 (stored uncompressed when exceeded on write) |
| Path in a pack | 240 bytes |

Accepted limitations: there are no signatures; attribution (actors, reviewers, deciders)
is a recorded claim; a pack rewritten with the same size and modification time is not
noticed by a planning run that already took its snapshot; and a time-of-check to time-of-use window
remains: a file can change between a check and the use that follows it by a process that does not take
Forgia's locks. The crash hook that the end-to-end tests
use is compiled only with `-tags fd012crash`, never in a release.

## Planning harness profiles

`forgia skill <method> --profile NAME` runs one of five planning methods
(`arch-init`, `arch-update`, `fd-new`, `fd-review`, `fd-sdd`) on a harness the user
configures explicitly under `[planning]` in the **user** config
(`$XDG_CONFIG_HOME/forgia/config.toml`); a `[planning]` table in a project file is
ignored. Two adapters exist: `claude` (the Claude Code CLI, model required) and
`command` (any executable). Forgia composes the context, starts the harness with a
timeout, serves it the authoring MCP, and reports what changed. Without a profile
nothing starts.

## Board sync

`forgia sync` mirrors FD/SDD status between the vault and a project board
(GitHub Projects) through the `board.ProjectBoard` interface and the
`boardsync` adapter. The vault stays authoritative for specifications and evidence;
the board (or coordinator) owns assignment and operational state. Beads is an
optional tracker and is never required.

## Package map

```
cmd/forgia/cmd   Cobra commands; wiring only
internal/vault       safe store, FD/SDD/architecture documents, revisions, locking
internal/guardrails  deny.toml parsing and checks
internal/contract    paired contracts: schemas, canonical JSON, pairs, lifecycle, permissions, bundle
internal/records     attempt, review, decision and finalization records, derived statuses, WORKLOG.md
internal/archive     packs, catalog, releases, journal, recovery, extraction
schemas/v1           published JSON Schemas (embedded and served by the site)
internal/config      config loading, planning profiles
internal/planning    context composition, harness launch, change report
internal/mcp         JSON-RPC server, vault provider, subprocess providers
internal/skill       embedded method texts and composites
internal/board       board interface (GitHub Projects)
internal/boardsync   vault <-> board adapter
internal/knowledge   optional codebase-memory-mcp client
internal/beads       optional Beads client
internal/scm         Git/GitHub/GitLab abstraction
```

Import graph of the paired packages: `contract` imports `guardrails` and `vault`;
`records` imports `contract`, `guardrails` and `vault`; `archive` imports `contract`,
`guardrails`, `records` and `vault`; `mcp` imports `archive`, `board`, `config`,
`contract`, `records` and `vault`. Dependency rules are in
[CONTRIBUTING.md](../CONTRIBUTING.md#package-dependencies).

## Where to look next

- [`native-mcp-authoring.md`](native-mcp-authoring.md): exhaustive MCP reference
- [`knowledge-layer.md`](knowledge-layer.md): optional code-graph integration
- [`release-notes/v0.9.1.md`](release-notes/v0.9.1.md): documentation-only patch
- [`release-notes/v0.9.0.md`](release-notes/v0.9.0.md): what changed in 0.9
- [`release-notes/v0.8.0.md`](release-notes/v0.8.0.md): what changed in 0.8
- Background, for the pre-0.8 runtime: [`history/`](history/README.md), notably
  [`functional-architecture.md`](history/functional-architecture.md),
  [`go-architecture.md`](history/go-architecture.md) and
  [`go-integration-guide.md`](history/go-integration-guide.md)
