---
title: "MCP"
description: "Connect an MCP client to Forgia: ordinary mode, authoring mode and what the server does and does not do."
navigation:
  title: "MCP"
---

# MCP

`forgia mcp serve` is a local [Model Context Protocol](https://modelcontextprotocol.io) server over stdio. An MCP client, such as an agent client or an editor, uses it to read and write the Forgia vault through one policy-checked, revision-checked store instead of editing `.forgia/` files directly.

## Two modes

| | Ordinary mode | Authoring mode |
|---|---|---|
| Command | `forgia mcp serve` | `forgia mcp serve --authoring --project-root /absolute/path` |
| Root | Current directory, which must already hold `.forgia/` | The explicit root; `.forgia/` may not exist yet |
| Tools | FD and SDD tools, status, and analysis tools that rely on optional providers such as a knowledge index | The 15 native `forgia_vault_*` tools |
| Starts other processes | Optional providers you configured | Never: no model, knowledge provider, installer, tracker or implementation agent |

`--authoring` and `--project-root` must be given together; either one alone is an error (see [`forgia mcp serve`](/docs/cli/mcp)). Authoring mode is the one to use for planning: it can bootstrap the vault, write the architecture, and create FDs and SDDs. See [Authoring over MCP](/docs/mcp/authoring).

## Connect a client

Most clients accept a JSON configuration like this one. Use an absolute path for the project.

```json
{
  "mcpServers": {
    "forgia": {
      "command": "forgia",
      "args": ["mcp", "serve", "--project-root", "/absolute/path/to/project", "--authoring"]
    }
  }
}
```

`forgia` must be on the client's `PATH`, or `command` must be its absolute path. The project does not need a `.forgia/` directory: the first tool call is `forgia_vault_init`. The server answers `initialize` and `tools/list` in the usual way and reports its name as `forgia`.

## Behavior to rely on

- **Stdout carries JSON-RPC frames only.** Logs and startup errors go to stderr, so a client can parse stdout without filtering.
- **Results are standard `CallToolResult` objects.** The application JSON is the text of `content[0]`. A failed call has `isError: true` and `{"error":{"code","message"}}`. An unknown tool is a JSON-RPC error.
- **Strict arguments.** An unknown or mistyped argument fails with `invalid_input` and nothing is written.
- **Safe writes.** Every path is checked against `.forgia/guardrails/deny.toml`, symlinks are never followed, and updates compare a content revision under a lock.

## What Forgia does and does not do

| Forgia does | Forgia does not |
|-------------|-----------------|
| Create and read vault files, enforce the deny policy, revisions and locking | Write the architecture, FD or SDD content: the client and its model do |
| Check structure: architecture YAML shape, required SDD sections, parent FD, context paths | Judge whether a design is sound or an SDD is implemented |
| Record the review fields a client sends | Verify that a review happened; the review is performed outside Forgia |
| Plan, validate and hand off | Execute SDDs, dispatch implementation agents or accept results |

## How `forgia skill` uses it

[`forgia skill`](/docs/cli/skill) runs a planning method on the harness you configured. It starts this same authoring server, bound to the project root, hands the harness a temporary MCP configuration that names only that server, and reports what changed under `.forgia/`. The harness therefore writes through the same tools and checks documented here.

## Reference

- [Authoring over MCP](/docs/mcp/authoring): tool families, paths, revisions, errors and a complete sequence.
- [`forgia mcp serve`](/docs/cli/mcp): command-line flags and startup errors.
- [Examples](/docs/examples): a runnable project that replays an authoring session.
- [Exhaustive native reference](https://github.com/Forgia-Labs/forgia/blob/v0.9.0/docs/native-mcp-authoring.md): every rule, legacy-data handling, lock and crash behavior.
