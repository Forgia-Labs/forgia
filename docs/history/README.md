# Archived design documents

These documents describe Forgia before 0.8, when it also ran SDDs in an agent
runtime with containers and sandboxes. That runtime and the `exec`, `batch` and
`watch` commands were removed in 0.8.0. The documents are kept for reference and
background on past decisions; they do not describe current behavior and are not
maintained. For the current design see [`../architecture.md`](../architecture.md),
and for upgrading see the 0.8 [release notes](../release-notes/v0.8.0.md).

- [`functional-architecture.md`](functional-architecture.md): system overview, data model, artifact lifecycle and security layers of the pre-0.8 design
- [`go-architecture.md`](go-architecture.md): Go package composition and dependency rules of the pre-0.8 code
- [`go-integration-guide.md`](go-integration-guide.md): Go implementation patterns, including the removed execution commands
- [`agent-orchestrators.md`](agent-orchestrators.md): survey of agent orchestrators used as input to an earlier design
- [`claude-workflows-design.md`](claude-workflows-design.md): deferred design for executing SDDs on Claude Code workflows
- [`conductor-integration.md`](conductor-integration.md): roadmap for running Forgia in workspace-based coordinators
