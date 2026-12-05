> **Historical:** describes the execution runtime removed in v0.8.0 (FD-010). Kept for reference; it does not describe the current product.

# Agent Orchestrators — Reference Landscape

> Reference catalog for tools and frameworks that orchestrate coding agents
> (Claude Code, Codex, OpenCode, etc.) on top of a kanban-like work queue.
> Used as input to FD-009 (custom dispatcher) and similar harness designs.

## A. Agent CLI orchestrators (shell level)

Run multiple coding-agent CLIs in parallel, usually one per git worktree.

- **Conductor.build** — macOS desktop app. 1 worktree per task, orchestrates Claude Code + Codex locally, marks task done on PR open. Closed-source, Mac-only. Good reference for the worktree-per-card pattern.
- **OpenHands** (ex OpenDevin) — self-hostable agent runtime. Supports multiple agent backends (Claude Code, Codex, local models). Has primitives for "agent calls another agent". Most production-ready open option.
- **Aider** — multi-file edit mode, but single-agent. Not an orchestrator, listed for completeness.

## B. Multi-agent SDK frameworks

Build agentic workflows in code; the framework owns state, retries, delegation.

- **LangGraph** — graph of agent nodes with explicit shared state and checkpoint persistence. Closest match to the kanban-as-state model.
- **CrewAI** — role-based delegation between agents. Higher abstraction, more opinionated.
- **AutoGen** (Microsoft) — conversation-based multi-agent. Strong for negotiation/debate patterns.
- **Pydantic AI** + **Pydantic Graph** — type-safe, lightweight, recent. Good fit if the rest of the stack is already Pydantic.

## C. Distributed runtimes (infra level)

Provide durable execution + scheduling primitives that survive process restarts.

- **Rivet Actors** — 1 actor = 1 stateful agent, hibernation, broadcasts, scheduling. Open source, self-hostable. See ADR notes in Hermellino.
- **Temporal** — durable workflow engine. Excellent when an agent run is a multi-hour, multi-step process that must survive crashes.
- **Restate.dev** — leaner alternative to Temporal, durable-execution model.
- **Inngest** — event-driven workflow, ideal for "when X happens, fire agent Y" pipelines.

## How to choose (rule of thumb)

| Need | Layer | Pick |
|---|---|---|
| Run N agent CLIs in parallel, see PRs | A | Conductor or OpenHands |
| Compose agents into a workflow in code | B | LangGraph or Pydantic Graph |
| Survive crashes, retry, multi-node coordination | C | Temporal or Rivet |
| All three at once | A+B+C | OpenHands on top of Temporal, kanban as queue |

## Pattern: kanban-driven agent harness

The recurring pattern in this space:

```
kanban DB (source of truth)
   └── dispatcher (claim_task with TTL + heartbeat)
         └── worktree per card
               └── agent CLI (Claude Code / Codex / OpenCode)
                     └── commits → PR → card moves to done
```

The dispatcher's job is *just* to:

1. Read `ready` cards
2. `claim_task` atomically (lock + TTL)
3. Spawn the worker (subprocess or actor or workflow)
4. Heartbeat from worker → keep claim alive
5. On exit: move card to `done` or `failed`, write event

The agent harness's job is *just* to:

1. Receive a brief + workspace + budget
2. Run the chosen agent CLI inside a worktree
3. Emit events back to the kanban (progress, decisions, output)
4. Exit cleanly with a status

This separation is what makes the architecture portable across runtimes:
the kanban primitives stay the same whether the dispatcher is a Python
loop, a Temporal workflow, or a Rivet actor.

## See also

- ADR-002 (Hermellino) — control + read plane over Hermes-Agent kanban
- ADR-003 (Hermellino) — SQLite mirror for dev/test
- Hermellino FD-009 — custom dispatcher (target FD for this decision)
- herzimes Mission YAML — example of a brief format that travels with the card
