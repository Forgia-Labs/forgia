---
title: "Migrating from 0.7 to 0.8"
description: "What was removed in 0.8.0, what changed, and how to set up planning profiles."
navigation:
  title: "Migration"
---

# Migrating from 0.7 to 0.8

Version 0.8.0 removes the built-in SDD execution runtime. Forgia plans, validates and
hands off; implementation happens in an external execution environment. This page lists
what to change.

## Removed commands

| Removed | Instead |
|---------|---------|
| `exec <sdd>` | Validate with `forgia validate`, then [hand the SDD off](/docs/sdd/handoff) |
| `batch <FD-NNN>` | Hand off each SDD of the FD to your executor |
| `watch <FD-NNN>` | Not replaced |
| `--runner`, `--mode`, `--dry-run` flags | Gone with the commands |

There is no hidden alias: scripts that call a removed command fail with an unknown
command error. Update them.

Also removed: the container-based agent runtime and its Docker integration, the sandbox
and runner code, fswatch setup, the `sdd:*` execution mise tasks and the agent-runtime
mise tasks, and the `doctor` checks for Docker, the agent runtime and fswatch. `claude` is no longer a required tool.
`forgia status` no longer shows `.forgia/logs/exec-*.json`; existing files are left
untouched.

## Shell methods

**`forgia skill` runs only five methods from the shell.** It previously ran any embedded slash command; from the shell it now runs only `arch-init`, `arch-update`, `fd-new`, `fd-review` and `fd-sdd`. Other methods fail with "not supported from the shell"; they remain usable from an agent client via `forgia mcp serve` and printable with `forgia skill show`.

## Configuration

The `[runner]`, `[runner.claude]`, `[runner.<backend>]`, `[docker]` and `[watcher]`
tables and the Beads keys `auto_close_tasks`, `auto_create_tasks` and
`dependency_aware_batch` are no longer used. Old files still load: the keys are ignored,
and `forgia doctor` lists them as obsolete. Remove them at your convenience.

## Planning profile setup

`forgia skill` no longer picks a harness implicitly. Add a profile to your **user**
config, `~/.config/forgia/config.toml` (`$XDG_CONFIG_HOME/forgia/config.toml` when set):

```toml
[planning]
default_profile = "architect"

[planning.profiles.architect]
adapter = "claude"
command = "claude"
model   = "opus"
```

Then:

```bash
forgia doctor                              # shows the resolved profile
forgia skill fd-new --profile architect -- "Add rate limiting"
```

A `[planning]` table in `.forgia/config.toml` or `.forgia/config.local.toml` is ignored
by design (and reported by `doctor`). Without a profile, `forgia skill` fails with an
actionable error and starts nothing. Only five methods run from the shell: `arch-init`,
`arch-update`, `fd-new`, `fd-review` and `fd-sdd`. See [`forgia skill`](/docs/cli/skill)
for adapters, exit codes, the JSON report and security notes.

## MCP changes

- **Result envelopes.** Tool results are standard MCP `CallToolResult` objects: the
  application JSON is the text of `content[0]`, and failures are `isError: true` with
  `{"error":{"code","message"}}` instead of plain text. Clients that read the raw result
  map must read the content blocks.
- **Policy is fail-closed.** A missing, unreadable or malformed
  `.forgia/guardrails/deny.toml` now prevents `forgia mcp serve` from starting, and fails
  `forgia validate` and `forgia skill`, with the cause on stderr. A valid empty policy
  stays valid.
- **Safer reads.** FD and SDD reads use actual-path policy checks and never follow
  symlinks. Duplicate IDs conflict, and `list` marks them `ambiguous_id`.
- **Native authoring.** `forgia mcp serve --project-root <dir> --authoring` serves the
  root-bound authoring tools that create the vault, architecture, FDs and SDDs. See
  [`forgia mcp serve`](/docs/cli/mcp).

## Methods

`/fd-sdd`, `/sdd-assign`, `/sdd-status` and `/fd-status` now describe validation and
external handoff instead of Forgia execution. `/arch-init` initializes an untouched
scaffold and refuses only already-authored architecture. `/fd-new`, `/fd-sdd`,
`/arch-init` and `/arch-update` never set `reviewed`, `reviewer` or an approval status.
