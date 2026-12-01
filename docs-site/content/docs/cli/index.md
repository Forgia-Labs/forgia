---
title: "CLI Reference"
description: "All Forgia CLI commands: init, status, doctor, validate, skill, mcp serve."
navigation:
  title: "CLI Reference"
---

# CLI Reference

The `forgia` CLI manages the local vault, runs planning methods on a configured harness, serves the vault over MCP, and inspects project state. It does not execute SDDs.

## Installation

Install via mise (recommended):

```bash
mise install forgia
```

Or build from source:

```bash
git clone https://github.com/Forgia-Labs/forgia
cd forgia
go build -o forgia ./cmd/forgia/
```

## Commands

| Command | Description |
|---------|-------------|
| [`forgia init`](/docs/cli/init) | Initialize the Forgia vault in a project |
| [`forgia status`](/docs/cli/status) | Show FD and SDD status across the vault |
| [`forgia doctor`](/docs/cli/doctor) | Diagnose missing dependencies |
| `forgia validate <sdd-file \| FD-NNN>` | Validate an SDD before handing it off |
| [`forgia skill`](/docs/cli/skill) | Run a planning method on an explicitly configured planning profile |
| [`forgia mcp serve`](/docs/cli/mcp) | Serve the vault over MCP, including native project authoring |

## Claude Code slash commands

Most of the Forgia workflow runs through Claude Code slash commands, not the CLI:

| Command | Description |
|---------|-------------|
| `/fd-new` | Create a new Feature Design |
| `/fd-review` | Gate review before SDD generation |
| `/fd-sdd` | Generate SDDs from an approved FD |
| `/fd-verify` | Verify all SDDs are done before closing |
| `/fd-close` | Archive and close a completed FD |
| `/sdd-assign` | Record who implements an SDD (external handoff) |

The CLI handles validation, planning runs and the MCP server; the slash commands handle the design and review workflow. Implementation of SDDs happens in your external execution environment: see [Handing off an SDD](/docs/sdd/handoff).
