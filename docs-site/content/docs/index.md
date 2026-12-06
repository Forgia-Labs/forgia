---
title: "Forgia Documentation"
description: "Spec-driven development framework. Forge specs into code."
navigation:
  title: "Overview"
---

# Forgia

Forgia is a spec-driven development framework. It turns an idea into an architecture, a Feature Design (FD) and agent-ready specs (SDDs), and keeps them in a `.forgia/` vault inside your repository. **Forgia plans, validates and hands off; it does not execute SDDs.** Implementation happens in an external environment of your choice: an agent client, a coordinator, CI, or a developer.

```
FD (Feature Design)  →  SDD (Spec-Driven Dev)  →  Code
humans decide            external executors         output
```

> **See the whole workflow in practice.** [getting-start-agent-workflow](https://github.com/Forgia-Labs/getting-start-agent-workflow) is a worked guide that combines BMAD planning, Forgia contracts, an agent executing the task, an independent review and a safe resume. It is an optional, separate repository and demonstrates Forgia v0.8.0. Read [Working with BMAD](/docs/getting-started/bmad-workflow) first to see where it fits and what it does and does not prove.

## Start here

- [Getting Started](/docs/getting-started) — why Forgia exists and one linear path: install, initialize, plan, validate, hand off
- [From business intent to a small task](/docs/getting-started/from-intent-to-contract) — how requirements, architecture, FDs and SDDs fit together
- [Paired features](/docs/getting-started/paired-features) — contracts as JSON plus Markdown, attempt records and an archive (0.9)
- [CLI Reference](/docs/cli) — every `forgia` command, flags and expected output
- [MCP](/docs/mcp) — connect an MCP client, ordinary and authoring modes, tools and revisions
- [Examples](/docs/examples) — a runnable example repository with a checked-in sample vault and a smoke test

## Going deeper

- [Feature Designs](/docs/fd) — create, review and close FDs
- [Spec-Driven Dev](/docs/sdd) — generate SDDs and [hand them off](/docs/sdd/handoff)
- [Constitution](/docs/constitution) — project rules and conventions
- [Feature Lifecycle](/docs/getting-started/lifecycle) — how a feature moves through Forgia
- [Migrating from 0.7](/docs/getting-started/migration) — what changed in 0.8
- [Migrating to 0.9](/docs/getting-started/migrate-0-9) — what 0.9 adds; nothing was removed
