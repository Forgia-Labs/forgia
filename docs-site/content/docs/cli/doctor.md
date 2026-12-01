---
title: "forgia doctor"
description: "Diagnose missing dependencies and configuration issues."
navigation:
  title: "doctor"
---

# forgia doctor

```
forgia doctor
```

Checks that the vault, tools, and configuration are set up correctly. Always exits `0` — it reports issues without failing, so it's safe to run in CI as a diagnostic step.

## Output format

```
=== Forgia Doctor ===

  ✓ vault — .forgia/ found and valid
  ✓ config — config.toml parsed
  ○ planning profile — no default_profile in ~/.config/forgia/config.toml (pass --profile to forgia skill)
  ✓ guardrails — deny.toml parsed
  ✓ git
  ○ bd — not found (optional)
  ○ yq — not found (optional)
  ✓ claude-commands — 15 commands
  ○ beads circuit-breaker — no circuit breaker files
  ○ codebase-memory-mcp — not installed (optional)

All checks passed.
```

The `claude-commands` count is the number of embedded methods (15 in this release). Optional tools such as `bd` and `yq` show `✓` when installed. `doctor` never checks or reads provider credentials such as `ANTHROPIC_API_KEY`.

Icons: `✓` pass, `✗` fail, `○` skipped/optional.

## Checks

| Check | Required | Purpose |
|-------|----------|---------|
| `vault` | Yes | `.forgia/` exists and is readable |
| `config` | Yes | `config.toml` parses without error |
| `obsolete keys` | — | Lists obsolete runtime keys (`runner`, `docker`, `watcher`, some `beads.*` keys) found in a project config; they are ignored |
| `planning config` | — | Reports a `[planning]` table in a project config file; it is ignored (planning is configured only in the user config) |
| `planning profile` | — | Resolves the default planning profile of the user config. It only checks the profile and never launches the harness |
| `guardrails` | Yes | `deny.toml` parses without error |
| `git` | Yes | `git` is in PATH |
| `bd` | Optional | Beads task tracker |
| `yq` | Optional | YAML processing |
| `claude-commands` | — | `/fd-*` and `/sdd-*` slash commands installed |
| `beads circuit-breaker` | — | Beads circuit breaker is closed (not tripped) |
| `codebase-memory-mcp` | Optional | Knowledge layer for codebase indexing |

## Common fixes

**planning profile not configured**

Add a profile to the user config. See [`forgia skill`](/docs/cli/skill).

**claude-commands not installed**

```bash
mise run claude:install
```

Running `forgia doctor` after fixing issues confirms everything is in order before you start work.
