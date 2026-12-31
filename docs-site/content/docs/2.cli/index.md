---
title: "CLI Reference"
description: "Every public Forgia command: init, doctor, status, validate, skill, skills, sync, mcp serve, contract, lifecycle, attempt, sdd finalize, archive, version and completion."
navigation:
  title: "CLI Reference"
---

# CLI Reference

The `forgia` CLI scaffolds the vault, validates SDDs, runs planning methods on a planning harness that you configure, serves the vault over MCP and reports project state. Forgia plans, validates and hands off. It does not execute SDDs.

To install the binary, see [Installation](/docs/getting-started/installation).

## Commands

| Command | Purpose |
|---------|---------|
| [`forgia init`](/docs/cli/init) | Scaffold the `.forgia/` vault in a project |
| [`forgia doctor`](/docs/cli/doctor) | Check the vault, tools and planning configuration |
| [`forgia status`](/docs/cli/status) | Show the FD and SDD dashboard |
| [`forgia validate`](/docs/cli/validate) | Validate an SDD file, or every SDD of an FD, before handoff |
| [`forgia skill`](/docs/cli/skill) | Run a planning method on a configured planning profile; `forgia skill show` prints a method |
| [`forgia skills`](/docs/cli/skills) | List the available methods and tools |
| [`forgia sync`](/docs/cli/sync) | Sync FD and SDD status between the vault and a project board |
| [`forgia mcp serve`](/docs/cli/mcp) | Serve the vault to an MCP client; see the [MCP section](/docs/mcp). `--role` restricts the ordinary tools |
| [`forgia contract`](/docs/cli/contract) | Create, show, update, validate, export, revalidate and repair paired FD and SDD contracts (0.9) |
| [`forgia lifecycle`](/docs/cli/lifecycle) | Show and set the stored lifecycle of paired contracts (0.9) |
| [`forgia attempt`](/docs/cli/attempt) | Open, report, review, decide, list, show, render and repair the attempts of a paired SDD (0.9) |
| [`forgia sdd finalize`](/docs/cli/finalize) | Finalize a paired SDD whose latest attempt is accepted (0.9) |
| [`forgia archive`](/docs/cli/archive) | Pack, verify, resolve, extract, release, repack and recover archived FDs and SDDs (0.9) |
| [`forgia migration`](/docs/cli/migration) | Plan and apply the move of a vault created by 0.9.1 or earlier to the managed layout; the whole original is kept as `forgia/` (0.9.2) |
| `forgia version` | Print the version, as `forgia <version>`; a development build prints `forgia dev`. Takes no flags. |
| `forgia completion <shell>` | Print a shell completion script for `bash`, `zsh`, `fish` or `powershell`. For example `forgia completion zsh > "${fpath[1]}/_forgia"`. Run `forgia completion <shell> --help` for the per-shell setup notes. |

`forgia help [command]` and `forgia <command> --help` print usage for any command.

## Prerequisites

- A vault: every command except `init`, `doctor`, `skills`, `skill show`, `version` and `completion` needs a `.forgia/` directory in the current directory and fails with `vault not found ... (run 'forgia init' first)` otherwise. `forgia mcp serve --authoring` is the exception among MCP modes: it can create the vault itself.
- `git` on `PATH` (checked by `doctor`).
- A planning harness configured in the user config, only for `forgia skill`; see [`forgia skill`](/docs/cli/skill#planning-profiles).
- Optional: `gh` for `forgia sync` with a GitHub board; `bd` and `codebase-memory-mcp` for the optional Beads and knowledge integrations.

## Exit codes and output

- `0` success. `1` any failure. The paired commands (`contract`, `lifecycle`, `attempt`, `sdd finalize`, `archive`) use the exit table of their own pages: `1` precondition failed or invalid, `2` usage or invalid input, `3` conflict, `4` policy, vault, format or I/O failure, and print a canonical JSON line with `--json`. Errors are printed to stderr as `Error: <message>`.
- Exceptions: `forgia skill` also uses `124` (timed out), `130` (cancelled by SIGINT) and `143` (cancelled by SIGTERM); see [`forgia skill`](/docs/cli/skill#report-and-exit-codes). `forgia doctor` exits `0` even when it reports failed checks.
- Diagnostic log lines (`INFO`, `WARN`) go to stderr, so stdout holds only the command result. `forgia mcp serve` writes protocol frames and nothing else to stdout.
- Commands read the current directory. They do not search parent directories, except that `forgia skill` and `forgia mcp serve --authoring` take an explicit absolute `--project-root`.

Commands that existed in earlier releases and are gone in 0.8 are covered on the [migration page](/docs/getting-started/migration). What 0.9 adds is covered in [Migrating to 0.9](/docs/getting-started/migrate-0-9).

## Claude Code slash commands (optional)

The repository ships 19 Claude Code slash commands (the method set is unchanged in 0.9; nine of them read paired records when the feature is paired) in `modules/claude-commands/`. They are an optional convenience for people who work in Claude Code: every planning step also works through `forgia skill` with any configured harness, or through an MCP client. Nothing in the CLI requires them.

| Group | Commands |
|-------|----------|
| Architecture | `/arch-init`, `/arch-review`, `/arch-update` |
| Feature Designs | `/fd-new`, `/fd-review`, `/fd-sdd`, `/fd-explore`, `/fd-deep`, `/fd-compare`, `/fd-arch-review`, `/fd-threat-model`, `/fd-feedback`, `/fd-verify`, `/fd-close`, `/fd-status` |
| SDDs | `/sdd-assign`, `/sdd-dry-run`, `/sdd-status` |
| Project | `/project-init` |

From a source checkout, `mise run claude:install` symlinks them into `~/.claude/commands/`. `forgia doctor` then counts the installed `fd-*` and `sdd-*` files; with no slash commands installed it reports a failed `claude-commands` check, which you can ignore if you do not use them. Only `arch-init`, `arch-update`, `fd-new`, `fd-review` and `fd-sdd` can be run from the shell with `forgia skill`.

Implementation of SDDs happens in your own execution environment: see [Handing off an SDD](/docs/sdd/handoff).
