# Concepts

## The Three Layers

Forgia organizes software development into three distinct layers:

```
FD (Feature Design)     →     SDD (Spec-Driven Dev)     →     Code
human decides                  agent implements                 output
```

### FD — Feature Design

The FD is a **functional design document written for humans**. It captures:

- **What** needs to be built and **why**
- Trade-offs between alternative solutions
- Architecture at the component level
- Interfaces between components
- Verification criteria

The FD is technology-aware but implementation-agnostic. It says "we need a REST API for authentication" but doesn't say "use axum with tower middleware on port 8080".

**Lifecycle**: `planned → design → review → approved → in-progress → complete → closed`

### SDD — Spec-Driven Development

The SDD is an **implementation contract written for agents**. It's not documentation — it's a structured prompt that contains everything an agent needs to work autonomously:

- **Scope**: exactly what to build (derived from the FD)
- **Interfaces**: types, traits, API contracts
- **Constraints**: language, framework, versions
- **Best Practices**: error handling, naming, style
- **Test Requirements**: what to test, expected coverage
- **Acceptance Criteria**: when the work is "done"
- **Context**: files to read, existing code to understand
- **Work Log**: mandatory record of the implementation (filled by the executor)

**Cardinality**: 1 FD → N SDDs. Each SDD covers one component, crate, or service.

**Lifecycle**: `planned → assigned → in-progress → done | failed`

### Constitution

The constitution is a set of **immutable project rules** that apply to every FD, SDD, and implementation. Inspired by [GitHub Spec Kit](https://github.com/github/spec-kit).

It defines: code standards, commit conventions, security requirements, and any project-specific invariants.

## The Workflow

```
/fd-new          Create FD (planned)
    ↓
/fd-deep         Optional: multi-agent exploration for complex problems
    ↓
/fd-review       GATE 1: mandatory review (planned → approved)
    ↓
/fd-sdd          Generate N SDDs from approved FD
    ↓
/sdd-assign      Record who implements each SDD (external handoff)
    ↓
forgia validate  Validate the SDD, then hand it off
                 An external execution environment (agent client,
                 coordinator, CI) or a developer implements it.
                 Forgia does not execute SDDs.
    ↓
/fd-verify       GATE 2: verify all SDDs complete + Work Logs filled
    ↓
/fd-close        GATE 3: archive, changelog, retrospective
```

## Handoff to an External Execution Environment

Forgia plans, validates and hands off. Where an SDD is implemented is your choice:

| Executor | Mode | Best For |
|----------|------|----------|
| **Agent client** | Interactive or autonomous, in your own environment | Complex SDDs, human-in-the-loop, parallel work |
| **Coordinator or CI** | Automated, outside Forgia | Isolated SDDs, repeatable pipelines |
| **Manual** | Developer reads SDD as spec | When AI isn't the right tool |

## Work Log

Every SDD includes a mandatory Work Log with four sections:

1. **Agent**: who implemented, when, how long
2. **Decisions**: deviations from plan, problems encountered
3. **Output**: commits, PRs, files created/modified
4. **Retrospective**: what worked, what didn't, suggestions

The retrospective feeds back into better FDs — it's the learning loop.

## Relationship to Other Frameworks

| Concept | Spec Kit | BMAD | Forgia |
|---------|----------|------|--------|
| Functional spec | spec.md | PRD | FD |
| Technical plan | plan.md | Architecture doc | SDD |
| Rules | constitution.md | Persona definitions | constitution.md |
| Agent roles | N/A | 12+ specialized agents | Flexible (any backend) |
| Task tracking | tasks/ | Scrum board | ops/ + Obsidian dataview |
| Execution | Manual | Multi-agent | External (not run by Forgia) |
| Work history | N/A | N/A | Work Log (mandatory) |
