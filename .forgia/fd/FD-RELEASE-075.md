---
id: "FD-RELEASE-075"
title: "Release v0.7.5 — Sandbox hardening + onboarding fixes"
status: in-progress
priority: high
effort: medium
impact: high
author: "DeepZima"
assignee: ""
created: "2026-04-11"
reviewed: true
reviewer: "claude"
tags: [epic, release]
milestone: "v0.7.5"
upstream_issue: "forgia-labs/forgia/milestones/4"
---

# FD-RELEASE-075: v0.7.5 — Sandbox hardening + onboarding fixes

## Theme / Tema

Complete the dual-profile sandbox (the differentiating security feature) and fix the onboarding bugs that block new users from getting started with Forgia. This release makes Forgia safe to use for autonomous agent execution and smooth to install.

## Problem / Problema

Two classes of problems block Forgia adoption:

1. **Sandbox incomplete** — the dual-profile design (#32) has Go packages implemented but no CLI wiring. Agents run on the host with `--dangerously-skip-permissions`, exposing SSH keys, credentials, and the entire filesystem. Unsafe for autonomous execution.

2. **Onboarding broken** — new users hit bugs immediately:
   - `/arch-init` refuses to populate template-only architecture files (#82)
   - `forgia skill` can't write files due to Claude `-p` permission mode (#83)
   - `forgia init` doesn't install slash commands in `.claude/commands/` (#80)
   - Sandbox exec hangs due to Docker CLI stdout streaming (#90)

A user who tries Forgia for the first time hits at least 2 of these before completing the first FD.

## Solutions Considered / Soluzioni Considerate

### Option A: Ship sandbox alone, defer bug fixes

Ship v0.7.5 with only the sandbox wiring. Bug fixes in v0.7.6.

- **Pro:** Smaller release, faster to ship
- **Con / Contro:** New users still hit bugs immediately. The sandbox itself doesn't help if they can't even get through `arch-init`.

### Option B (chosen): Sandbox + onboarding bundle / Pacchetto sandbox + onboarding (scelta)

Ship sandbox wiring AND the 4 onboarding bug fixes together. The release theme is coherent: "Forgia is safe AND usable".

- **Pro:** First-time users complete the full flow without hitting bugs
- **Pro:** Coherent narrative for the changelog: "we made it safer and easier"
- **Pro:** All fixes are small, quick to review
- **Con / Contro:** 6 items instead of 1 — slightly more coordination

## Issues Included

| Issue | Title | Status | PR |
|-------|-------|--------|-----|
| #32   | Dual-profile runner — host (architect) + sandbox (builder) | in-progress | #89 |
| #80   | forgia init should install slash commands in .claude/commands/ | open | — |
| #82   | bug: /arch-init refuses to populate template-only architecture files | open | — |
| #83   | bug: forgia skill cannot write files — claude -p mode blocks on permissions | open | — |
| #90   | refactor: Docker provider — use Docker SDK instead of CLI exec | open | — |
| #92   | feat: epic/release management — milestones + release FD + forgia release command | open | — |

## Architecture / Architettura

### Integration Context / Contesto di Integrazione

```mermaid
flowchart TD
    subgraph existing ["v0.7.3 / existing"]
        CLI[Go CLI binary]
        VAULT[Vault / FD / SDD]
        MCP[MCP server]
        SANDBOX_CODE[internal/sandbox/<br/>Packages ready]
    end

    subgraph v075 ["v0.7.5 changes"]
        WIRING[Sandbox wiring<br/>#32]
        LOGIN[forgia sandbox login<br/>#32]
        SKILL_INSTALL[Skill install on init<br/>#80]
        ARCH_INIT_FIX[/arch-init fix<br/>#82]
        SKILL_WRITE[skill write fix<br/>#83]
        DOCKER_SDK[Docker SDK<br/>#90]
        RELEASE_CMD[forgia release cmd<br/>#92]
    end

    SANDBOX_CODE --> WIRING
    WIRING --> LOGIN
    WIRING --> DOCKER_SDK
    CLI --> SKILL_INSTALL
    CLI --> ARCH_INIT_FIX
    CLI --> SKILL_WRITE
    VAULT --> RELEASE_CMD

    style existing fill:#f0f0f0,stroke:#999
    style v075 fill:#d4edda,stroke:#28a745
```

### Release Flow / Flusso Release

```mermaid
sequenceDiagram
    participant Dev as Developer
    participant Forgia as forgia release
    participant GH as GitHub
    participant Vault as .forgia/ vault
    participant CI as GitHub Actions

    Dev->>Forgia: forgia release plan v0.7.5
    Forgia->>GH: create milestone v0.7.5
    Forgia->>Vault: create FD-RELEASE-075
    Dev->>Forgia: forgia release add --issue 32,82,83,80,90
    Forgia->>GH: assign issues to milestone
    Forgia->>Vault: update FD-RELEASE-075 issues list
    Dev->>Dev: implement + merge PRs
    Dev->>Forgia: forgia release status v0.7.5
    Forgia->>GH: query milestone progress
    Forgia-->>Dev: 6/6 closed ✓
    Dev->>Forgia: forgia release ship v0.7.5
    Forgia->>Forgia: run gate checks
    Forgia->>Vault: mark FD as verified
    Forgia->>GH: create tag v0.7.5
    GH->>CI: trigger release workflow
    CI->>GH: upload binaries
    CI-->>Dev: release published
```

## Interfaces / Interfacce

| Component | Input | Output | Protocol |
|-----------|-------|--------|----------|
| `forgia release plan` | version, theme | milestone + FD created | GitHub API + vault |
| `forgia release add/remove` | version, issue nums | milestone + FD updated | GitHub API + vault |
| `forgia release status` | version | progress report | terminal output |
| `forgia release ship` | version | tag + CI trigger | git + GitHub API |
| Release FD template | — | `.forgia/fd/_templates/release-fd-template.md` | file |

## Planned SDDs / SDD Previsti

This release FD does not generate SDDs directly — each underlying issue has its own FDs/SDDs. The release is a meta-tracking artifact.

## Exit Criteria

- [ ] **#32** Sandbox wiring complete (PR #89 merged)
- [ ] **#80** Slash commands installed by `forgia init`
- [ ] **#82** `/arch-init` populates template-only files without refusing
- [ ] **#83** `forgia skill` can write files in non-interactive mode
- [ ] **#90** Docker SDK replaces CLI exec for sandbox runs
- [ ] **#92** `forgia release` command implemented
- [ ] All PRs merged to `main`
- [ ] CI green on `main` for 24h before shipping
- [ ] No P0 bugs opened against v0.7.4
- [ ] Binaries smoke-tested on macOS (arm64) + Linux (amd64)
- [ ] `forgia exec --sandbox=docker` completes a hello-world SDD end-to-end

## Constraints / Vincoli

- Go 1.25+, all existing conventions (ctx, slog, %w wrapping)
- Backward compatible — existing `.forgia/` vaults keep working
- No breaking changes to config.toml schema (additions only)
- CI must still build binaries on tag push without manual intervention
- Release FD itself becomes the changelog source — keep it current

## Verification / Verifica

- [ ] Install v0.7.5 on a fresh macOS → `forgia init` → `/arch-init` → `/fd-new` → `/fd-review` → `/fd-sdd` → `forgia exec --sandbox=docker` all work
- [ ] `forgia release status v0.7.5` shows 6/6 closed after merges
- [ ] `forgia release ship v0.7.5` creates tag and triggers CI
- [ ] GitHub Release page shows changelog from FD
- [ ] Binaries downloadable from release page
- [ ] No regression in existing tests

## Notes / Note

- Upstream: GitHub Milestone v0.7.5 (https://github.com/Forgia-Labs/forgia/milestone/4)
- This is the **first release managed as an epic** — it validates the hybrid model (milestone + FD + tag) before we use it for v0.7.6 and beyond
- The `forgia release` command itself is part of this release (dogfooding)
- After shipping, retrospective goes in the "Retrospective" section below

## Changelog

_To be generated at ship time from closed issues + PR descriptions._

## Retrospective

_To be filled after shipping._
