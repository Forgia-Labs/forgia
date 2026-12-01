---
title: "Forgia Documentation"
description: "Spec-driven development framework. Forge specs into code."
navigation:
  title: "Overview"
---

# Forgia

Forgia is a spec-driven development framework that transforms Feature Designs into agent-ready specs. Forgia plans, validates and hands off; it does not execute SDDs.

```
FD (Feature Design)  →  SDD (Spec-Driven Dev)  →  Code
humans decide            agents implement           output
```

## How it works

1. **Create a Feature Design** — describe what to build and why, with architecture and trade-offs
2. **Review the FD** — a gate ensures problem clarity, diagrams, and interfaces are defined
3. **Generate SDDs** — one execution spec per component, ready for agents
4. **Validate and hand off** — give each SDD to your external execution environment, or implement it manually
5. **Verify and close** — confirm work logs are filled, acceptance criteria met

## Quick links

- [Getting Started](/docs/getting-started) — install and run your first workflow
- [FD Guide](/docs/fd) — create, review, and close Feature Designs
- [SDD Guide](/docs/sdd) — generate Spec-Driven Dev specs and hand them off
- [Migrating from 0.7](/docs/getting-started/migration) — what changed in 0.8
- [CLI Reference](/docs/cli) — all `forgia` commands
- [Constitution](/docs/constitution) — project rules and conventions
