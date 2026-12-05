# Knowledge layer: codebase-memory-mcp (optional)

The knowledge layer is an optional integration. When the `codebase-memory-mcp`
binary is on your `PATH`, Forgia can use it as a code-graph provider (symbols,
relations, call chains). Forgia works fully without it.

In Forgia's tiered knowledge model this is **Tier 3**: structural intelligence that
goes beyond file contents (Tier 1) and dev-guide conventions (Tier 2).

## Install

Forgia does not install `codebase-memory-mcp` and does not document its release
assets. Install it by following the instructions of the `codebase-memory-mcp`
project, then check that it is found:

```bash
command -v codebase-memory-mcp   # should print the path
```

## What `forgia init` does

`forgia init` always scaffolds the vault. If `codebase-memory-mcp` is available it
also:

1. Indexes the codebase, unless `auto_index = false` (see below). A failed index
   is a warning, not an error.
2. Creates `.mcp.json` with a `codebase-memory-mcp` stdio server entry, or merges
   the entry into an existing `.mcp.json` without overwriting an entry that
   already exists. No other tool is needed for the merge.

If the binary is not available, this step is skipped silently.

## Verification

```bash
forgia doctor
```

`doctor` reports a `codebase-memory-mcp` line: not installed (optional), installed
but no index, or installed with the index statistics. `forgia status` shows a
**Knowledge Layer** section when an index exists.

## Manual setup

If you prefer not to rely on `forgia init`, create `.mcp.json` in your project root:

```json
{
  "mcpServers": {
    "codebase-memory-mcp": {
      "type": "stdio",
      "command": "codebase-memory-mcp"
    }
  }
}
```

Then index the repository:

```bash
codebase-memory-mcp cli index_repository path=./
```

## Config reference

The `[knowledge]` section in `.forgia/config.toml`:

```toml
[knowledge]
provider = "codebase-memory-mcp"
auto_index = true
auto_sync = true
```

| Field | Type | Description |
|-------|------|-------------|
| `provider` | string | Name of the knowledge provider binary; must be on `PATH`. When set, `forgia mcp serve` (ordinary mode) registers it as a provider in the `code` namespace. |
| `auto_index` | bool | Index during `forgia init`. Set to `false` to skip. |
| `auto_sync` | bool | Parsed but not acted on; reserved. |

The `[knowledge]` provider is used by ordinary `forgia mcp serve`; authoring mode
(`--authoring`) never starts a knowledge provider.

## Troubleshooting

- **Binary not on `PATH`:** `doctor` reports it as not installed (optional). Check
  `command -v codebase-memory-mcp`.
- **No index:** run `codebase-memory-mcp cli index_repository path=./` in the
  project root.
- **`.mcp.json` missing:** re-run `forgia init` or create it manually (see above).
- **Indexing skipped:** `auto_index = false` in `[knowledge]` disables it during
  `forgia init`.
