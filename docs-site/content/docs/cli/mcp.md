---
title: "forgia mcp serve"
description: "Serve the vault over MCP and author architecture, FDs and SDDs natively."
navigation:
  title: "mcp serve"
---

# forgia mcp serve

```
forgia mcp serve
forgia mcp serve --project-root <absolute-directory> --authoring
```

Serves the vault to an MCP client over stdio. Stdout carries protocol frames only;
logs and startup errors go to stderr.

- **Ordinary mode** (no flags) serves the vault of the current directory with the
  established FD/SDD, status and enrichment tools.
- **Authoring mode** (`--project-root` and `--authoring`, always together) binds
  one explicit root and exposes only the native authoring tools. In authoring mode it never starts a
  model, knowledge provider, installer, tracker or implementation agent. Either
  flag alone is an error reported on stderr before any file is touched.

From the shell, [`forgia skill`](/docs/cli/skill) starts the authoring server for you
(bound to the project root) for the duration of a planning run.

The complete reference is [`docs/native-mcp-authoring.md`](https://github.com/Forgia-Labs/forgia/blob/main/docs/native-mcp-authoring.md)
in the repository. This page summarizes it.

## Client configuration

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

The project does not need a `.forgia` directory yet; `forgia_vault_init` creates it.

## Authoring tools

| Tool | Purpose |
|------|---------|
| `forgia_vault_init` | Create the vault from `project_name` and `document_language` |
| `forgia_vault_authoring_context` | Read the real constitution, policy, guides and templates (`kind`: `architecture`, `fd`, `sdd`) |
| `forgia_vault_architecture_get` / `forgia_vault_architecture_write` | Read or write the six architecture YAML files |
| `forgia_vault_context_get` / `forgia_vault_context_write` | Read or write `contexts/<name>.yaml` |
| `forgia_vault_fd_create`, `_get`, `_list`, `_update` | Feature Designs, body authored by the client |
| `forgia_vault_sdd_create`, `_get`, `_list`, `_update` | SDDs under a reviewed, approved FD |
| `forgia_vault_validate` | Structural SDD validation |

Results are standard MCP `CallToolResult` objects. A failure is `isError: true` with
`{"error":{"code","message"}}`; codes are `vault_not_initialized`, `invalid_input`,
`invalid_policy`, `policy_denied`, `conflict`, `unsupported_format` and `io_error`.
Unknown or mistyped arguments fail and write nothing.

### Path conventions

FD, SDD, `init` and `authoring_context` results use **project-relative** paths
(`.forgia/fd/FD-901-….md`). The architecture and context tools use paths
**relative to `.forgia`** (`architecture/system-context.yaml`,
`contexts/reservations.yaml`).

### Revisions

A revision is the lowercase SHA-256 of the exact stored bytes. Every update needs
the `expected_revision` you read; a stale one returns `conflict` and changes
nothing. A missing file has the revision `absent`.

## Architecture and contexts

```json
{"name":"forgia_vault_architecture_write","arguments":{
  "path":"architecture/system-context.yaml",
  "content":"name: Equipment Reservation Service\ndescription: Lets staff reserve shared lab equipment.\nactors: []\n",
  "expected_revision":"<revision from architecture_get>",
  "mode":"initialize"}}
```

Result: `{"path":"architecture/system-context.yaml","revision":"<sha256>","created":false}`.

- Writable paths are exactly the six architecture files; context names match
  `^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$` (at most 80 characters).
- `mode: initialize` creates an absent file or replaces an exact embedded template.
  It never overwrites authored content. `mode: update` replaces authored content.
- Content is one UTF-8 YAML mapping of at most 1 MiB without duplicate keys or merge keys (`<<`); alias reuse is bounded. Known
  fields are type-checked; comments and unknown fields are stored byte for byte.
- `architecture_get` returns `{artifacts:[{path,content,revision,state}],legacy,conflict}`;
  `state` is `missing`, `template` or `authored`.
- Legacy `architecture/system.yaml` and `architecture/contexts/` are never touched.
  Invalid UTF-8 or invalid YAML there is an explicit error, not a conflict. When they hold valid content, `conflict` is `true` and both architecture/context write tools are refused. No
  migration tool exists.
- After a partial multi-file run, read the current revisions before writing again.

## From brief to second client

1. `forgia_vault_init`, then `forgia_vault_authoring_context` and record the revisions.
2. Author the six architecture files and at least one context; read them back.
3. `forgia_vault_fd_create` with an explicit `id` and a complete body (scope,
   diagrams, interfaces, constraints, tests, acceptance, context, constitution
   check); the independent review happens outside Forgia and is recorded with
   `forgia_vault_fd_update` (`reviewed`, `reviewer`) using the reviewed revision.
4. `forgia_vault_sdd_create` with a complete body including a Work Log, then
   `forgia_vault_validate`.
5. A second client reconnects to the same root, calls `forgia_vault_sdd_get` and
   continues the Work Log through `forgia_vault_sdd_update` with the revision it read.

Validation is structural only. Forgia records the review, model and executor
values a client sends; it cannot verify them. Executing an SDD and accepting the
result happen outside Forgia.

If two files declare the same FD or SDD ID, `get`/`update`/`create` return
`conflict` and `list` returns every file with `ambiguous_id: true`.

## Ordinary mode changes

The shared safe store also changed ordinary mode, not only authoring:

- A missing, unreadable or malformed `.forgia/guardrails/deny.toml` now prevents
  startup and provider startup. A valid empty policy remains valid.
- Reads follow actual-path policy and never follow symlinks.
- Duplicate identities conflict, and list results keep every conflicting path.
- Errors are JSON `{"error":{"code","message"}}` envelopes instead of plain text.

## Vault mode and lock

A vault created by `init` has mode `0700`; an existing vault keeps its mode. The
fixed lock `.forgia/.authoring.lock` is created owner-only on the first mutation,
never unlinked and protects cooperating writers only; waiting is bounded to 15
seconds. Do not commit it or delete it while a writer may run. To ignore it, add
this line yourself (Forgia edits no ignore file and runs no Git command):

```gitignore
/.forgia/.authoring.lock
```

After a crash, a stale `.forgia-init-<random>` directory or `.tmp-<hex>` file may
remain. Identify its owner first and remove that single entry yourself; never
delete all matching entries automatically.
