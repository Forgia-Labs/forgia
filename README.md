```
  ███████╗ ██████╗ ██████╗  ██████╗ ██╗ █████╗
  ██╔════╝██╔═══██╗██╔══██╗██╔════╝ ██║██╔══██╗
  █████╗  ██║   ██║██████╔╝██║  ███╗██║███████║
  ██╔══╝  ██║   ██║██╔══██╗██║   ██║██║██╔══██║
  ██║     ╚██████╔╝██║  ██║╚██████╔╝██║██║  ██║
  ╚═╝      ╚═════╝ ╚═╝  ╚═╝ ╚═════╝ ╚═╝╚═╝  ╚═╝
```

# Forgia

Spec-driven development for AI agents. Forgia turns human design decisions into
execution contracts that agents implement.

Forgia plans, validates and hands off. It does **not** execute SDDs: implementation
happens in an external execution environment of your choice (an agent client, a
coordinator, a CI job or a developer).

## The model

```
You ──→ FD (what & why) ──→ SDD (how, for agents) ──→ handoff ──→ your agent ──→ code
         Feature Design      execution contract       validated    external
         1 per feature       N per FD                 by Forgia    environment
```

| Layer | Who | What |
|-------|-----|------|
| **FD** (Feature Design) | Human + AI | Architecture, trade-offs, interfaces |
| **SDD** (Spec-Driven Development) | AI generates, human approves | Scope, constraints, tests, acceptance criteria |
| **Constitution** | Human | Immutable project rules |

Everything lives in a versioned `.forgia/` vault inside your project. Forgia checks
the gates between the steps (FD review, SDD validation, verification) and records
the evidence; it never runs the implementation.

## Documentation

The documentation site is at <https://forgia-labs.github.io/forgia/>. Start with one
of four paths:

| Path | Link |
|------|------|
| Getting started: install, initialize, produce a first FD and SDD | <https://forgia-labs.github.io/forgia/docs/getting-started> |
| CLI reference: every public command | <https://forgia-labs.github.io/forgia/docs/cli> |
| MCP: connect an agent client, ordinary and authoring modes | <https://forgia-labs.github.io/forgia/docs/mcp> |
| Examples: a runnable walkthrough | <https://forgia-labs.github.io/forgia/docs/examples> |

Deeper guides cover the Feature Design (`/docs/fd`), SDD (`/docs/sdd`) and
constitution (`/docs/constitution`) lifecycles.

## Install

Follow the
[installation guide](https://forgia-labs.github.io/forgia/docs/getting-started/installation),
which lists the supported methods. Check the result with `forgia doctor`.

## Try it

The [`Forgia-Labs/getting-start`](https://github.com/Forgia-Labs/getting-start)
repository holds a small, runnable example project with sample outputs and a smoke
test. The optional external
[`Forgia-Labs/getting-start-agent-workflow`](https://github.com/Forgia-Labs/getting-start-agent-workflow)
is a BMAD workflow guide for planning with an agent host; Forgia does not require it.

## Using Forgia

- **From the shell:** `forgia init`, `forgia status`, `forgia doctor`,
  `forgia validate <sdd>`, `forgia sync`, `forgia skill`, `forgia skills`,
  `forgia mcp serve`, `forgia version`. See the CLI reference.
- **From an agent client over MCP:** `forgia mcp serve` exposes the vault; with
  `--project-root <dir> --authoring` an MCP client can create the vault and author
  architecture, FDs and SDDs. The exhaustive reference is
  [`docs/native-mcp-authoring.md`](docs/native-mcp-authoring.md).
- **Planning from the shell:** `forgia skill <method> --profile NAME` runs a
  planning method (`arch-init`, `arch-update`, `fd-new`, `fd-review`, `fd-sdd`) on a
  harness you configure explicitly in your user config. Forgia never picks one for
  you.
- **Paired contracts, records and archives (0.9):** an FD or SDD can be a pair, JSON for
  tools and generated Markdown for people, with a lifecycle, immutable attempt records
  and an optional archive of verified ZIP packs. Commands: `forgia contract`,
  `forgia lifecycle`, `forgia attempt`, `forgia sdd finalize`, `forgia archive`; the
  same operations are MCP tools. Opt-in per feature; legacy features are unchanged.
  See the [paired features guide](https://forgia-labs.github.io/forgia/docs/getting-started/paired-features)
  and the [published schemas](https://forgia-labs.github.io/forgia/docs/mcp/schemas).
- **Slash commands** (`/fd-new`, `/fd-review`, `/fd-sdd`, ...) are an optional
  convenience for Claude Code. They are installed with `mise run claude:install`.
- **Beads** (task tracker) and the `codebase-memory-mcp` knowledge layer are
  optional integrations; Forgia works without them.

Guardrails in `.forgia/guardrails/deny.toml` are fail-closed: a missing or malformed
policy stops the command. Forgia does not sandbox the harness you configure.

## Upgrading

**From 0.8 to 0.9:** additive; nothing was removed. See the
[migration guide](https://forgia-labs.github.io/forgia/docs/getting-started/migrate-0-9)
and the [0.9.0 release notes](docs/release-notes/v0.9.0.md)
(0.9.1 is a documentation-only patch: [notes](docs/release-notes/v0.9.1.md)).

**From 0.7:**

Version 0.8.0 removes `exec`, `batch` and `watch`, the container-based agent
runtime and the related configuration. See the
[migration guide](https://forgia-labs.github.io/forgia/docs/getting-started/migration)
and the [0.8.0 release notes](docs/release-notes/v0.8.0.md).

## More

- [Architecture overview](docs/architecture.md) and the
  [archived design documents](docs/history/README.md)
- [Contributing](CONTRIBUTING.md)

## License

MIT. See [LICENSE](LICENSE). Forgia itself is MIT; the third-party modules it
distributes and their licenses are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
