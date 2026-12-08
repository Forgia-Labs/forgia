---
title: "Getting Started"
description: "Why Forgia exists, the shortest path to a validated task, and where to go next."
navigation:
  title: "Getting Started"
---

# Getting Started

## The problem Forgia solves

A coding agent can write code quickly. What it usually lacks is the reason for the task and the limits around it: which business goal the change serves, which architectural boundaries apply, which interfaces it must keep, and how anyone will decide it is done. When that context sits in chat history, a ticket or someone's head, tasks drift from the requirements and nobody can say which version of the plan an agent actually received.

Forgia keeps that context in your repository as human-readable documents: architecture and bounded contexts, a Feature Design (FD) that says what to build and why, and one or more Software Design Documents (SDDs), each a small, self-contained task contract for an executor. Forgia plans, validates and hands off. It does not run the work: an external executor (an agent client, a coordinator, CI or a developer) does.

## The short path

1. [Install](/docs/getting-started/installation) Forgia and check `forgia version`.
2. Run `forgia init` in your project.
3. Write the architecture and a Feature Design for one small feature.
4. Review and approve the FD yourself.
5. Generate an SDD, validate it, hand it to your executor.

Version 0.9 adds an optional layout for the same path, with paired contracts, attempt records and an archive: see [Paired features](/docs/getting-started/paired-features).

The tutorial below walks through exactly this. To understand why the artifacts are shaped this way, and how they connect to requirements written elsewhere, read [From business intent to a small task](/docs/getting-started/from-intent-to-contract).

## Which path should I take?

| You want to... | Use | Needs a model? |
|---|---|---|
| Learn Forgia on your own project, step by step | This page | Only for the planning steps |
| Follow the paired path (contracts, attempts, finalize, archive) with commands you can run | [Paired features](/docs/getting-started/paired-features) and the [paired contract example](/docs/examples/paired-contract) | No model. Needs Forgia v0.9.0 |
| See the files a Forgia planning run produces, and replay them without a model | [getting-start](https://github.com/Forgia-Labs/getting-start): standalone examples with a smoke test, 01 (a task list) and 02 (a paired contract) | No model. Example 01 needs Forgia v0.8.0+, example 02 v0.9.0+; Python 3 and bash |
| See the whole chain: BMAD planning, Forgia contracts, an agent executing and an independent review, then a safe resume | [getting-start-agent-workflow](https://github.com/Forgia-Labs/getting-start-agent-workflow): an example (a slug library) that uses BMAD, Forgia and an agent host together | CI needs none; the agent steps use your own subscriptions |

The second repository is a guide to one optional way of working. Forgia does not require BMAD or that guide. See [Working with BMAD](/docs/getting-started/bmad-workflow).

The standalone repository demonstrates Forgia v0.9.0, with paired features in its example 02; its example 01 still runs on v0.8.0 or later. The workflow guide uses Forgia v0.9.0 paired contracts and execution records, with BMAD 7.1.0; its v0.8.0 version is kept under the tag `guide-forgia-v0.8.0`.

## Prerequisites

- Forgia v0.8.0 or later for the tutorial below, v0.9.0 for [paired features](/docs/getting-started/paired-features); see [Installation](/docs/getting-started/installation).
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
```

```toml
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

Check: `forgia doctor` now shows the resolved profile. Details: [`forgia skill`](/docs/cli/skill).

## 5. Architecture, FD and SDD

These steps run a model: **requires a configured planning harness; output varies**. For validated sample files see [Examples](/docs/examples).

```bash
forgia skill arch-init --profile architect -- "<one-paragraph project brief>"
```

Expected: `.forgia/architecture/*.yaml` and `.forgia/contexts/<name>.yaml` written. If you already have requirements or an architecture from another tool, put the relevant text in the brief and keep a pointer to the source document, as described in [From business intent to a small task](/docs/getting-started/from-intent-to-contract).

```bash
forgia skill fd-new    --profile architect -- "Add rate limiting"
forgia skill fd-review --profile architect -- FD-001
```

Expected: an FD file for FD-001 under `.forgia/fd/`. Review it yourself: a completed `fd-review` is not an approval, and the methods never set `reviewed`, `reviewer` or an approved status for you.

After you have reviewed the FD yourself, record the approval in its frontmatter (`status: approved`, `reviewed: true`, `reviewer: <your name>`), or with `forgia_vault_fd_update` from an MCP client. Only record a review that happened. `fd-sdd` refuses an FD that is not approved.

```bash
forgia skill fd-sdd    --profile architect -- FD-001
```

Expected: SDD files under `.forgia/sdd/FD-001/` (for example `SDD-001.md`), one SDD per component.

Check progress at any time with `forgia status`.

## 6. Validate

```bash
forgia validate .forgia/sdd/FD-001/SDD-001.md
forgia validate FD-001
```

Expected: `✓ SDD-001.md — valid` and exit code 0. A non-zero exit lists the problems; fix and rerun. Validation checks structure. It does not check that the design is complete or that code written from it is correct.

## 7. Hand off

Give the validated SDD to your external execution environment. The executor implements it and records the work: it fills the SDD Work Log for a legacy SDD, or records attempts for a paired SDD, where the Work Log is generated from the records ([Paired features](/docs/getting-started/paired-features)). See [Handing off an SDD](/docs/sdd/handoff). Forgia does not execute it.

## Alternative: an MCP client

An MCP client can do the same without `forgia skill`: connect it to `forgia mcp serve --authoring --project-root <dir>` and call the authoring tools. See [MCP](/docs/mcp).

## Next

- [Paired features](/docs/getting-started/paired-features): contracts as JSON plus Markdown, attempt records, finalize and archive (0.9)
- [From business intent to a small task](/docs/getting-started/from-intent-to-contract): how requirements, architecture, FD and SDD fit together
- [Working with BMAD](/docs/getting-started/bmad-workflow): the optional, documented BMAD workflow and its example repository
- [Your first feature](/docs/getting-started/first-feature): the same flow with slash commands, issues and verification
- [Feature Lifecycle](/docs/getting-started/lifecycle): every phase and gate
- [Migrating from 0.7](/docs/getting-started/migration): removed commands
- [Migrating to 0.9](/docs/getting-started/migrate-0-9): what 0.9 adds and how layouts coexist
