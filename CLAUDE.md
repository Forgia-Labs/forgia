# Forgia

Spec-driven development framework. Forge specs into code.

## Architecture

```
FD (Feature Design)  →  SDD (Spec-Driven Development)  →  handoff
 "what and why"         "agent-ready prompt"              to an external
 1 FD                    N SDD                             execution environment
```

- **FD** = functional design document for humans (decisions, trade-offs, architecture)
- **SDD** = structured execution contract for agents (scope, interfaces, constraints, tests, acceptance criteria)
- **Constitution** = immutable project rules (style, security, conventions)

Forgia plans, validates and hands off. It does not execute SDDs. See
`docs/architecture.md` for the current design.

## Stack

- **CLI**: `cmd/forgia/` (Go, Cobra)
- **Task runner**: mise (build, test, optional tool installs)
- **Agent runtime**: none in Forgia; SDDs are handed off to an external execution environment
- **MCP server**: `forgia mcp serve` (ordinary mode) and `--authoring` mode, see `docs/native-mcp-authoring.md`
- **Planning harness**: `forgia skill` runs a planning method on a user-configured profile
- **Archive**: `forgia archive` packs finished FDs and SDDs into verified ZIP packs (optional, 0.9)
- **Vault**: `.forgia/` directory, Obsidian-compatible (dataview, kanban, templater)
- **Methods**: `/fd-*`, `/sdd-*`, `/arch-*`, `/project-init` as optional Claude Code slash commands

## Key Concepts

1. FD is a design document — humans decide
2. SDD is an agent-ready prompt — an agent in the external execution environment implements it
3. 1 FD produces N SDD (one per component/crate/service)
4. Each SDD is implemented in isolation by the external execution environment (worktree or container)
5. Work Log in SDD is mandatory (legacy) / generated `WORKLOG.md` from attempt records (paired) — tracks decisions, output, retrospective
6. Constitution is the immutable ruleset applied to every change

## Conventions

- Preserve the established language of project documents; SDDs inherit their FD's language, new FDs inherit the vault's language. An explicit user/project decision takes precedence. Do not infer document language from the chat.
- Forgia's own new documentation and specifications use English. User conversations follow the user's language. Keep code, identifiers, and parser-required section markers unchanged.
- Beads is optional; follow the source-of-truth and tracking rules in `AGENTS.md`. Preserve existing tracker records and do not require a Dolt push without a configured, authorized remote.
- Commit format: `feat|fix|docs|refactor: description`
- FD-linked commits: `feat(FD-NNN): description`
- `Co-Authored-By` when AI-generated
- Shell: `set -euo pipefail`, local vars, explicit errors
- Do not describe removed commands (`exec`, `batch`, `watch`) or the former agent runtime in current docs; `scripts/check-removed-commands.sh` enforces this outside `docs/history/` and `docs/release-notes/`.
