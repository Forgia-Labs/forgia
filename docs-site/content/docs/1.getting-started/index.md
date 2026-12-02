---
title: "Getting Started"
description: "Install Forgia, initialize a project, plan a feature, validate and hand off."
navigation:
  title: "Getting Started"
---

# Getting Started

One linear path from an empty project to a validated SDD ready for handoff. Forgia plans, validates and hands off; it does not execute SDDs.

## What Forgia produces

In your repository, a vault `.forgia/` holding: a constitution, architecture files, bounded contexts, Feature Designs (`fd/`) and SDDs (`sdd/FD-NNN/`). The Forgia CLI, a planning harness you configure, or an MCP client writes and checks them.

## Prerequisites

- Forgia v0.8.0 or later, see [Installation](/docs/getting-started/installation).
- A git repository (or any project directory) to plan in.
- For the agent steps: a planning harness. [Claude Code](https://claude.ai/claude-code) is optional: it is only needed for slash commands or the `claude` adapter. Any harness works through the generic `command` adapter.
- [GitHub CLI](https://cli.github.com/) is optional, only to create FDs from GitHub issues.

## 1. Install

Follow [Installation](/docs/getting-started/installation), then:

```bash
forgia version
```

## 2. Initialize the project

```bash
cd /path/to/your/project
forgia init
```

Expected: `✓ Vault scaffolded at .../.forgia`, and in `.forgia/`: `constitution.md`, `config.toml`, `architecture/` (six YAML files), `contexts/`, `fd/`, `sdd/`, `dev-guide/`, `guardrails/deny.toml`, `ops/`, `learnings/` and `_dashboard.md`. Optional tools (`bd`, `codebase-memory-mcp`) are skipped with a warning when absent. Commit `.forgia/` and edit `constitution.md` with your rules.

## 3. Check the setup

```bash
forgia doctor
```

Expected: `✓` for vault, config, guardrails and git. A `○` on `planning profile` means none is configured yet (next step). `claude-commands` shows `✗` unless you installed the optional slash commands; that is fine for the paths below.

## 4. Configure a planning profile

`forgia skill` never picks a harness implicitly. Add a profile to your **user** config, `~/.config/forgia/config.toml` (`$XDG_CONFIG_HOME/forgia/config.toml` when set). Project files cannot set it.

```toml
[planning]
default_profile = "architect"

[planning.profiles.architect]
adapter = "claude"
command = "claude"
model   = "opus"
```

For any other harness use the generic adapter:

```toml
[planning.profiles.custom]
adapter = "command"
command = "/opt/tools/harness"
args    = ["--model", "{model}", "--mcp", "{mcp_config}"]
model   = "m1"
```

Check: `forgia doctor` now shows the resolved profile. Details, exit codes and security notes: [`forgia skill`](/docs/cli/skill).

## 5. Architecture, FD and SDD

These steps run a model: **requires a configured planning harness; output varies**. For validated sample files see [Examples](/docs/examples).

```bash
forgia skill arch-init --profile architect -- "<one-paragraph project brief>"
```

Expected: `.forgia/architecture/*.yaml` and `.forgia/contexts/<name>.yaml` written.

```bash
forgia skill fd-new    --profile architect -- "Add rate limiting"
forgia skill fd-review --profile architect -- FD-001
```

Expected: an FD file for FD-001 under `.forgia/fd/`. Review it yourself: a completed `fd-review` is not an approval, and the methods never set `reviewed`, `reviewer` or an approved status for you.

After you have reviewed the FD yourself, record the approval in its frontmatter (`status: approved`, `reviewed: true`, `reviewer: <your name>`), or with `forgia_vault_fd_update` from an MCP client. Only record a review that happened. `fd-sdd` refuses an FD that is not approved.

```bash
forgia skill fd-sdd    --profile architect -- FD-001
```

Expected: SDD files under `.forgia/sdd/FD-001/` (for example `SDD-001.md`), one SDD per component. Forgia requires an approved FD before it creates an SDD.

Check progress at any time with `forgia status`, which lists each FD and its SDDs.

## 6. Validate

```bash
forgia validate .forgia/sdd/FD-001/SDD-001.md
forgia validate FD-001
```

Expected: `✓ SDD-001.md — valid` and exit code 0. A non-zero exit lists the problems; fix and rerun.

## 7. Hand off

Give the validated SDD to your external execution environment: an agent client, a coordinator, CI, or a developer. The executor implements it and fills the SDD Work Log. See [Handing off an SDD](/docs/sdd/handoff). Forgia does not execute it.

## Alternative: an MCP client

An MCP client can do the same without `forgia skill`: connect it to `forgia mcp serve --authoring --project-root <dir>` and call the authoring tools. See [MCP](/docs/mcp).

## Next

- [Your first feature](/docs/getting-started/first-feature): the same flow with slash commands, issues and verification
- [Feature Lifecycle](/docs/getting-started/lifecycle): every phase and gate
- [Migrating from 0.7](/docs/getting-started/migration): removed commands
