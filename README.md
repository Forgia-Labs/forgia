```
  ███████╗ ██████╗ ██████╗  ██████╗ ██╗ █████╗
  ██╔════╝██╔═══██╗██╔══██╗██╔════╝ ██║██╔══██╗
  █████╗  ██║   ██║██████╔╝██║  ███╗██║███████║
  ██╔══╝  ██║   ██║██╔══██╗██║   ██║██║██╔══██║
  ██║     ╚██████╔╝██║  ██║╚██████╔╝██║██║  ██║
  ╚═╝      ╚═════╝ ╚═╝  ╚═╝ ╚═════╝ ╚═╝╚═╝  ╚═╝

  Forge specs into code. FD → SDD → handoff to your agents.
```

> Spec-driven development framework for AI agents.
> Forgia turns human design decisions into execution contracts that agents implement.
> Forgia plans, validates and hands off. It does not execute SDDs: implementation
> happens in your own external execution environment.

## The Model

```
You ──→ FD (what & why) ──→ SDD (how, for agents) ──→ handoff ──→ Agent ──→ Code
         functional           execution contract        validated     in your
         design               agent-ready prompt        by Forgia     environment
         1 per feature        N per FD
```

| Layer | Who | What |
|-------|-----|------|
| **FD** (Feature Design) | Human + AI | Architecture, trade-offs, interfaces |
| **SDD** (Spec-Driven Dev) | AI generates, human approves | Scope, constraints, tests, acceptance criteria |
| **Constitution** | Human | Immutable project rules |
| **Code** | Agent in an external execution environment | Implementation guided by SDD |

## Quick Start

```bash
# Install with mise (recommended)
mise use github:forgia-labs/forgia

# Or download binary from GitHub Releases
# https://github.com/forgia-labs/forgia/releases

# Or build from source
git clone git@github.com:forgia-labs/forgia.git
cd forgia
mise run go:build
# Or: go install github.com/forgia-labs/forgia/cmd/forgia@latest

# Trust the mise config to allow running tasks
mise trust

# Install Claude Code slash commands
mise run claude:install

# Install optional tools (yq)
mise run tools:install

# Install Beads task tracker (optional)
mise run bd:install

# Initialize a new project
cd /path/to/your/project
forgia init
```

### Plan from the shell: configure a planning profile

`forgia skill` runs a planning method (`arch-init`, `arch-update`, `fd-new`,
`fd-review`, `fd-sdd`) on a harness **you configure explicitly**. Forgia never
picks one for you. Profiles live only in your user config
(`$XDG_CONFIG_HOME/forgia/config.toml`, default `~/.config/forgia/config.toml`);
a `[planning]` table in a project file is ignored.

```toml
# ~/.config/forgia/config.toml
[planning]
default_profile = "architect"

[planning.profiles.architect]
adapter = "claude"          # runs the Claude Code CLI
command = "claude"
model   = "opus"            # required for the claude adapter
```

```bash
forgia doctor                                  # shows the resolved planning profile
forgia skill fd-new --profile architect -- "Add rate limiting to the API"
forgia skill show fd-new                       # print the method text, runs nothing
```

The harness writes only through the Forgia authoring MCP server, and the run ends
with a report of the changes found under `.forgia/`. Completion never means review
approval. Details: [`forgia skill`](docs-site/content/docs/cli/skill.md).

### Plan from an agent client (MCP)

Agent clients can use Forgia directly over MCP:

```bash
forgia mcp serve                                                   # current directory, vault tools
forgia mcp serve --project-root /absolute/path --authoring         # native authoring tools
```

See the [native MCP authoring guide](docs/native-mcp-authoring.md).

### Migrating from 0.7

Version 0.8.0 removes the `exec`, `batch` and `watch` commands, the container-based
agent runtime and the `[runner]`, `[docker]` and `[watcher]` config.
See the [migration guide](docs-site/content/docs/getting-started/migration.md).

## Workflow

Forgia enforces a 3-gate workflow with optional analysis steps:

```
FD Review ──→ Arch Review ──→ Threat Model ──→ SDD Generation ──→ Implementation ──→ Verification ──→ Close
 /fd-review   /fd-arch-review  /fd-threat-model  /fd-sdd           agent executes     /fd-verify       /fd-close
 GATE 1        (optional)       (optional)                                              GATE 2           GATE 3
```

- **Gate 1** (`/fd-review`): FD must pass review before SDDs can be generated
- **Arch Review** (`/fd-arch-review`): Pattern detection, SOLID compliance, dependency graph (advisory)
- **Threat Model** (`/fd-threat-model`): STRIDE security analysis, feeds mitigations into SDD constraints (advisory)
- **Gate 2** (`/fd-verify`): Acceptance criteria met, tests pass, Work Logs filled
- **Gate 3** (`/fd-close`): Archive, retrospective, changelog

## Vault Structure

After `forgia init`, your project gets:

```
your-project/
  .forgia/
    config.toml               # beads, knowledge, MCP provider config
    constitution.md            # immutable project rules
    _dashboard.md              # Obsidian dataview overview
    guardrails/
      deny.toml                # security deny patterns (read/write/execute)
      ignore                   # files to exclude from agent context
    fd/                        # Feature Designs (what & why)
    sdd/                       # Execution Specs (how, for agents)
      _templates/
        sdd-template.md        # markdown format
        sdd-template.yaml      # YAML format (machine-parseable)
    ops/                       # manual operational tasks
    architecture/              # C4/DDD system design (YAML)
    contexts/                  # bounded context definitions
    learnings/                 # retrospective feedback loop
    dev-guide/
      principles/              # clean-code, SOLID, design-patterns
      lang/                    # per-language conventions (auto-detected)
      coding-conventions.md
      commit-conventions.md
      review-process.md
```

## Spells (Slash Commands)

> Methods used by agent clients as slash commands (`/command` in Claude Code). Five of
> them (`arch-init`, `arch-update`, `fd-new`, `fd-review`, `fd-sdd`) can also be run from
> the shell with `forgia skill <name> --profile NAME`; the others need an agent client.

### Feature Design

| Spell | What it does |
|-------|--------------|
| `/fd-new` | **Forge a new design** — create FD from issue or description |
| `/fd-review` | **Trial by fire** — mandatory review gate (GATE 1) |
| `/fd-arch-review` | **Inspect the blueprint** — pattern detection, SOLID compliance, dependency graph |
| `/fd-threat-model` | **Test the armor** — STRIDE security analysis, guardrails suggestions |
| `/fd-compare` | **Weigh the options** — compare competing FDs side-by-side |
| `/fd-sdd` | **Temper the specs** — generate N SDDs from approved FD |
| `/fd-deep` | **Deep analysis** — parallel exploration for complex problems |
| `/fd-explore` | **Study the piece** — load FD context into session |
| `/fd-verify` | **Quality check** — verify implementation vs spec (GATE 2) |
| `/fd-close` | **Seal the work** — archive FD + retrospective (GATE 3) |
| `/fd-feedback` | **Learn from the forge** — route Work Log insights to architecture/learnings |
| `/fd-status` | **Forge status** — FD + SDD dashboard |

### SDD Handoff

| Spell | What it does |
|-------|--------------|
| `/sdd-dry-run` | **Test the fire** — simulate an implementation on paper, feasibility report (GO/NO-GO) |
| `/sdd-assign` | **Hand the hammer** — record who implements an SDD (external handoff) |
| `/sdd-status` | **Check the anvil** — status of all SDDs as recorded in the vault |

### Architecture (DDD)

| Spell | What it does |
|-------|--------------|
| `/arch-init` | **Lay the foundation** — initialize DDD architecture from brief |
| `/arch-review` | **Survey the structure** — review coherence across vault |
| `/arch-update` | **Record the build** — update architecture from SDD Work Logs |

### Setup

| Spell | What it does |
|-------|--------------|
| `/project-init` | **Light the forge** — scaffold vault in current project |

## CLI Commands

| Command | What it does |
|---------|--------------|
| `forgia init` | Scaffold the vault in the current project |
| `forgia status` | Dashboard: FDs, SDDs, OPS tasks, Beads, knowledge stats |
| `forgia doctor` | Health check: vault, config, planning profile, guardrails, tools, knowledge layer |
| `forgia validate <sdd>` | Validate an SDD before handing it off |
| `forgia sync` | Sync vault with project board (GitHub Projects) |
| `forgia skill <method>` | Run a planning method on the configured planning profile (`--profile`, `--model`, `--timeout`, `--project-root`, `--json`) |
| `forgia skill show <method>` | Print a method's text; runs nothing |
| `forgia skills` | List all available methods and MCP tools |
| `forgia mcp serve` | Serve the vault over MCP; `--project-root <dir> --authoring` enables native project authoring ([guide](docs/native-mcp-authoring.md)) |
| `forgia version` | Show version |

> **Guardrail validation:** `forgia validate` loads `.forgia/guardrails/deny.toml`
> before validating any SDD. If the file cannot be read or parsed, the command
> stops with an explicit error and preserves the underlying cause. A present,
> valid policy, including an empty or comment-only file, retains the parser's
> existing semantics. The MCP server and `forgia skill` also fail closed on a
> missing or malformed policy.

### Handing off an SDD

Forgia does not run SDDs. Validate one, then give it to your external execution
environment (an agent client, a coordinator, a CI job, or a developer):

```bash
forgia validate .forgia/sdd/FD-001/SDD-001.md
```

The executor reads the SDD, implements it within its scope and constraints, and fills
the Work Log. Acceptance is done by an independent reviewer. See the
[handoff guide](docs-site/content/docs/sdd/handoff.md).

## Guardrails

Security deny patterns in `.forgia/guardrails/deny.toml` control what Forgia's own file access and the planning context may read or write:

```toml
[read]    # Files agents must NEVER read (.env, *.pem, .ssh/*, etc.)
[execute] # Commands agents must NEVER run (pass show, gpg --export-secret, etc.)
[write]   # Files agents must NEVER modify (constitution.md, config.toml, deny.toml)
```

Guardrails are **fail-closed** — if a pattern matches, the action is blocked, and a
missing or malformed policy stops the command. Forgia does not sandbox the harness
you configure; see the security notes in the `forgia skill` page.

## Beads Integration

[Beads (bd)](https://github.com/steveyegge/beads) is an optional task tracker.
The vault remains authoritative for specifications and evidence; the selected
coordinator or tracker owns assignments and operational state. Existing records
must be preserved when changing trackers.

```bash
# When the project has selected and initialized Beads
bd ready              # inspect tasks considered ready by Beads
```

Some CLI integrations detect Beads by availability, so `beads.enabled = false`
alone does not reliably disable every call. A Dolt remote is optional and must be
configured and authorized before sync.

## Document Language

Follow the language already established by the project's documents and vault.
SDDs inherit their parent FD's language unless the user/project explicitly chooses
another. Chat language does not change artifact language. Forgia's own new
documentation and specifications use English; machine keys, IDs, status values,
paths, and parser-required headings remain unchanged.

## Knowledge Stack

Planning methods load (through the policy-checked context):

```
.forgia/dev-guide/
  principles/          ← ALWAYS loaded (clean-code, SOLID, design-patterns)
  lang/                ← auto-detected per project (rust, python, ts, go, k8s, shell)
  coding-conventions   ← operational rules
  commit-conventions   ← commit format
  review-process       ← workflow gates
```

Optional: [codebase-memory-mcp](https://github.com/nicobailey-ai/codebase-memory-mcp) provides Tier 3 semantic indexing (symbols, edges, dependency graph). Auto-indexed during `forgia init` if installed.

## Work Log

Every SDD includes a mandatory Work Log — filled by whoever implements it in the external execution environment:

```yaml
work_log:
  executor: claude-code
  started: 2026-03-15T10:00:00
  completed: 2026-03-15T11:30:00
  decisions:
    - what: "Used tower middleware instead of manual auth"
      why: "Composable, testable, idiomatic axum"
  output:
    commits: ["abc123"]
    files_changed: ["src/auth.rs", "tests/auth_test.rs"]
  retrospective:
    worked: "Builder pattern for config was clean"
    suggestions: "Add integration test template to SDD"
```

## Prerequisites

| Tool | Required | Purpose | Install |
|------|----------|---------|---------|
| `go` | Yes | Build the CLI | [go.dev](https://go.dev/dl/) (1.25+) |
| `mise` | Yes | Task runner | [mise.jdx.dev](https://mise.jdx.dev) |
| `claude` | Optional | Claude Code CLI: slash commands, and the `claude` planning adapter | [claude.ai/claude-code](https://claude.ai/claude-code) |
| `bd` | Optional | Beads task tracker | `mise run bd:install` |
| `yq` | Optional | YAML SDD validation | `brew install yq` |
| `codebase-memory-mcp` | Optional | Knowledge layer (Tier 3) | [GitHub](https://github.com/nicobailey-ai/codebase-memory-mcp) |

## Inspired By

- [AutoSpec](https://github.com/ariel-frischer/autospec) — YAML specs, auto-validation, session isolation
- [Beads](https://github.com/steveyegge/beads) — distributed graph issue tracker for AI agents
- [GitHub Spec Kit](https://github.com/github/spec-kit) — spec/plan separation, constitution

## License

MIT
