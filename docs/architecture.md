# Forgia architecture

This is a short description of how Forgia 0.8 is built. It is a map, not a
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
  Logs are checked by an independent reviewer; closing archives the FD and
  records a retrospective.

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
  fd/                    Feature Designs
  sdd/<FD-ID>/           SDDs, with Work Logs
  dev-guide/             principles and language conventions
```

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
  `skill` (and `skill show`), `skills`, `mcp serve`, `version`, `completion`.
- **MCP, ordinary mode** (`forgia mcp serve`, current directory): requires an existing vault
  and valid policy; exposes the FD/SDD read, list, create, update and validate
  tools, subprocess providers configured under `[mcp]` and `[knowledge]` in the
  project config, and the embedded methods as MCP tools.
- **MCP, authoring mode** (`--authoring --project-root ABS`): binds one explicit
  root, registers exactly 15 `forgia_vault_*` tools (init, authoring context,
  architecture and context read/write, FD and SDD create/get/list/update,
  validate), and starts no providers, models or other processes. Used by clients
  that author a vault from scratch and by `forgia skill`.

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

Dependency rules are in [CONTRIBUTING.md](../CONTRIBUTING.md#package-dependencies).

## Where to look next

- [`native-mcp-authoring.md`](native-mcp-authoring.md): exhaustive MCP reference
- [`knowledge-layer.md`](knowledge-layer.md): optional code-graph integration
- [`release-notes/v0.8.0.md`](release-notes/v0.8.0.md): what changed in 0.8
- Background, for the pre-0.8 runtime: [`history/`](history/README.md), notably
  [`functional-architecture.md`](history/functional-architecture.md),
  [`go-architecture.md`](history/go-architecture.md) and
  [`go-integration-guide.md`](history/go-integration-guide.md)
