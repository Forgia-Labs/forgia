> **Historical:** describes the execution runtime removed in v0.8.0 (FD-010). Kept for reference; it does not describe the current product.

# Forgia on Claude Code Workflows — Design (deferred)

> Design note, not yet implemented. Captures how Forgia's FD→SDD→exec→verify
> pipeline would map onto Claude Code **dynamic workflows** (JS orchestrators of
> subagents). Revisit once Claude Code ≥ 2.1.154 is installed (workflows require
> a paid plan; on Pro enable via `/config`).

## Why workflows fit Forgia

Forgia's current pain:

- SDD execution is **sequential** (opencode, one SDD at a time) via the fragile
  `nohup opencode run ... < /dev/null &` pattern (exit 144 otherwise).
- `fd-verify` / `fd-close` are LLM-driven skills that **stall** (~10 min no output).
- Work Log (constitution P3) has to be chased after the fact.

Claude Code workflows solve exactly this: the plan lives in a JS script (loops,
branching, intermediate results in script variables), a runtime executes it in
the background with fan-out (up to 16 concurrent agents, 1000/run), results are
verified adversarially, and runs are resumable.

## What a workflow is (recap)

- A **JavaScript** file: `export const meta = {...}` + body using `agent()`
  (one subagent), `pipeline()` (one per list item, no barrier), `parallel()`
  (barrier). Top-level `await`.
- Lives in `.claude/workflows/<name>.js` (project, committed) or
  `~/.claude/workflows/<name>.js` (personal). Invoked as `/<name>`.
- The script coordinates; **agents** do all FS/shell work. No mid-run user input.
- `args` global carries invocation input (e.g. an FD id).
- `agent(..., { isolation: 'worktree' })` runs an agent in an isolated git
  worktree — the native version of Forgia's worktree-per-SDD / FD-009 idea.

## Mapping

| Forgia phase | Today | As a workflow |
|---|---|---|
| exec SDD | opencode sequential | 1 agent per SDD, isolated worktree, parallel ⭐ |
| fd-arch-review | 1 reviewer, single-pass | panel of N reviewers, distinct lenses → synthesis |
| fd-verify | LLM skill that hangs | objective gates in parallel + adversarial review |

## Workflow 1 — `/forgia-exec-fd` ⭐ (highest value)

Execute all SDDs of an FD in parallel, each in an isolated worktree, force the
Work Log, then verify each with a *different* agent (adversarial).

```javascript
export const meta = {
  name: 'forgia-exec-fd',
  description: 'Execute all SDDs of a Forgia FD in parallel, then verify',
  phases: [{ title: 'Execute' }, { title: 'Verify' }],
}

const fd = args // e.g. "FD-001"

const found = await agent(
  `List every SDD file under .forgia/sdd/${fd}/ (SDD-*.md). Return their paths.`,
  { schema: { type: 'object', required: ['sdds'],
    properties: { sdds: { type: 'array', items: { type: 'string' } } } } }
)

const results = await pipeline(found.sdds,
  sdd => agent(
    `Implement the acceptance criteria in ${sdd}. Write code + tests.
     Then fill the SDD Work Log inline (Agent, Decisions, Output, Retrospective).
     The SDD is NOT done until the Work Log is filled.`,
    { label: sdd, phase: 'Execute', isolation: 'worktree' }
  ),
  (_impl, sdd) => agent(
    `Verify ${sdd}: run mise test, ruff, mypy. Confirm the Work Log is filled
     (grep "### Agent"). Report PASS/FAIL with evidence. Be skeptical.`,
    { label: `verify:${sdd}`, phase: 'Verify', schema: VERDICT_SCHEMA }
  )
)

return results.filter(Boolean)
```

Payoff: N SDDs run in parallel (hours → minutes), isolated (no file conflicts),
Work Log enforced, each SDD checked by a different agent than the one that wrote
it (fewer "green but broken" outcomes).

## Workflow 2 — `/forgia-fd-review`

Adversarial panel: 3–4 reviewers score the FD from distinct lenses
(completeness, anti-patterns, quality-attributes, security) via `parallel()`,
then a synthesizer aggregates. More trustworthy than the single-pass
`fd-arch-review`.

```javascript
const LENSES = ['completeness', 'anti-patterns', 'quality-attributes', 'security']
const reviews = await parallel(LENSES.map(lens => () =>
  agent(`Review .forgia/fd/${args}.md through the ${lens} lens. Score 0-100,
    list concrete gaps.`, { label: lens, schema: REVIEW_SCHEMA })))
const synthesis = await agent(
  `Synthesize these FD reviews into one verdict (PASS if all lenses ≥ 80):
   ${JSON.stringify(reviews.filter(Boolean))}`, { schema: VERDICT_SCHEMA })
return synthesis
```

## Workflow 3 — `/forgia-verify`

Replaces the stalling skill: run objective gates in parallel, return as soon as
all are green.

```javascript
const gates = ['mise run test', 'mise exec -- ruff check', 'mise exec -- mypy src/']
const outcomes = await parallel(gates.map(cmd => () =>
  agent(`Run \`${cmd}\` and report pass/fail with the tail of output.`,
    { label: cmd, schema: GATE_SCHEMA })))
return outcomes.filter(Boolean)
```

## Forgia-specific constraints

1. **No mid-run user input** → Forgia's human gates stay as separate workflows:
   `/forgia-fd-review` → *human approves* → `/forgia-exec-fd`. Not one mega-run.
2. **Work Log inline** (constitution P3) → baked into each exec agent's prompt.
3. **Sign-off** → agents edit; the final commit with
   `Signed-off-by: Eugenio Uccheddu <deepzima@outlook.com>` (no Co-Authored-By)
   is done outside the workflow.
4. **Guardrails** → `.forgia/guardrails/deny.toml` still applies to agent tool
   calls (they inherit the session's permission mode / allowlist).

## Prerequisites

- Claude Code **≥ 2.1.154** (workflows); `isolation: 'worktree'` per-agent.
- Paid plan; on Pro enable Dynamic workflows in `/config`.
- Save location: `clauzimus/.claude/workflows/` (shared) or the forgia repo, so
  the `/forgia-*` commands appear in every project's `/` autocomplete.

## Relationship to the rest of the stack

- **Replaces** the fragile opencode `nohup` pattern for SDD execution and the
  hand-rolled FD-009 dispatcher idea (worktree-per-card) — workflows give
  worktree isolation + parallel fan-out natively.
- **Complements** Conductor: Conductor is human-driven worktrees on macOS;
  workflows are script-driven fan-out inside one session. Use workflows for
  batch/parallel SDD exec, Conductor for interactive single-branch work.
- Cross-refs: `docs/history/conductor-integration.md`, `docs/history/agent-orchestrators.md`.
