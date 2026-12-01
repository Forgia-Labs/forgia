---
title: "forgia skill"
description: "Run a planning method on an explicitly configured planning profile."
navigation:
  title: "skill"
---

# forgia skill

```
forgia skill <method> [--profile NAME] [--model MODEL] [--timeout DURATION]
                      [--project-root DIR] [--json] [-- method-args...]
forgia skill show <method> [method-args...]
forgia skills
```

Runs a planning method (a Forgia method text such as `fd-new`) on a **planning
harness that you configure explicitly**. Forgia validates the profile, composes the
policy-checked project context, starts the harness, and reports what changed under
`.forgia/`. It never chooses a harness for you and never probes `PATH` for a default.

Forgia plans, validates and hands off. It does not execute SDDs.

## Methods available from the shell

| Method | Purpose |
|--------|---------|
| `arch-init` | Initialize the DDD architecture from a brief |
| `arch-update` | Update architecture from the Work Logs of a closed FD |
| `fd-new` | Create a Feature Design |
| `fd-review` | Review a Feature Design |
| `fd-sdd` | Generate SDDs from an approved Feature Design |

Every other method (for example `fd-deep`, which needs source analysis and
sub-agents) fails before anything is launched with *not supported from the shell; use
an agent client with `forgia mcp serve`*. You can still print any method with
`forgia skill show <method>`.

## Planning profiles

Profiles live only in the **user config**, outside every repository:
`$XDG_CONFIG_HOME/forgia/config.toml`, or `~/.config/forgia/config.toml` when
`XDG_CONFIG_HOME` is unset or not an absolute path.

```toml
[planning]
default_profile = "architect"   # optional
timeout_seconds = 900           # optional, 1..86400, default 900

[planning.profiles.architect]
adapter = "claude"
command = "claude"              # bare name on PATH or absolute path
model   = "opus"                # required for the claude adapter
inherit_provider_env = false    # optional, default false

[planning.profiles.custom]
adapter = "command"
command = "/opt/tools/harness"
args    = ["--model", "{model}", "--mcp", "{mcp_config}"]
model   = "m1"                  # optional for the command adapter
```

A `[planning]` table in a project file (`.forgia/config.toml` or
`.forgia/config.local.toml`) is **ignored**: no repository content may choose an
executable, its arguments or its environment. `forgia skill` prints a warning naming
the file, and [`forgia doctor`](/docs/cli/doctor) reports it. Unknown keys inside the
user `[planning]` table are an error.

Validation happens before any process starts:

- Profile name matches `^[a-z0-9][a-z0-9_-]{0,63}$`; `adapter` is `claude` or `command`.
- `command` is an absolute path to an existing executable file, or a bare name with no
  path separator that is resolved on `PATH` exactly once; that resolved path is the one
  executed. A relative path containing a path separator (`/` or `\`) is rejected.
- `model` matches `^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`.
- `args` are allowed only for `command`. Each element is one argument. Only the
  placeholders `{model}`, `{mcp_config}` and `{project_root}` are known; any other
  `{...}` token is an error, and `{model}` requires a model.
- With no `--profile` and no `default_profile` the command fails and names the user
  config path.

## Flags

| Flag | Description |
|------|-------------|
| `--profile NAME` | Planning profile from the user config |
| `--model MODEL` | Override the profile's model (validated the same way) |
| `--timeout DURATION` | Harness timeout, 1s to 24h (default: `planning.timeout_seconds` or 15 minutes) |
| `--project-root DIR` | Absolute project root; default is the current directory. There is no parent-directory search, and the root must contain `.forgia/` |
| `--json` | Print exactly one JSON report object on stdout |

Arguments after `--` are passed to the method as its arguments.

## Adapters

Both adapters get the composed context plus the method text on **stdin**. The harness
is started with the project root as its working directory, in its own process group,
and receives a temporary MCP configuration (mode `0600` in a `0700` directory, removed
after the run) that names only the running Forgia binary in authoring mode bound to the
project root: `forgia mcp serve --project-root <root> --authoring`.

### `claude`

Runs the Claude Code CLI (the executable must be named `claude`) with a fixed argument
list: print mode with text input and JSON output, `--model`, `--setting-sources user`,
`--permission-mode manual --permission-prompts none`, `--tools ""` (no built-in Bash,
read, edit, write or web tools), `--strict-mcp-config` with the temporary MCP config,
an `--allowedTools` list containing only the Forgia authoring tools,
`--disable-slash-commands` and `--no-session-persistence`. There is no permission-bypass
flag, no fallback model and no free-form flag.

Forgia parses the terminal JSON result: a missing or malformed result, `is_error: true`
or a non-zero exit is a failure. The reported model and session id are shown when
present. The `claude` adapter argument list is pinned to **Claude Code 2.1.333** and was
checked in one real `arch-init` authoring run on that version.
Other versions are not probed; if the harness rejects a flag it exits non-zero and the run is reported
as failed with its stderr shown.

### `command`

Runs `command` with the substituted `args`. The outcome comes from the exit status only.
Without `--json` the harness output passes through; with `--json` the harness stdout is
redirected to stderr so that Forgia's stdout holds exactly one JSON object.

## Context and policy

Before anything is launched Forgia loads `.forgia/guardrails/deny.toml`. A missing,
unreadable or malformed policy fails the command. The prompt context is read through
the same policy-checked store: the constitution and the deny policy are required, and
the dev-guide, architecture and contexts (and, for `arch-init`, project overview files
such as `README.md` or `go.mod`) are optional. Denied optional files are omitted
silently. Each file is limited to 64 KiB and the total to 256 KiB; nothing is ever
truncated. An oversize required input is an error; an oversize optional input is
omitted and listed in `warnings`. All of this is checked before the harness starts.

## Report and exit codes

After a launched run Forgia prints a report (or the JSON object with `--json`):

```json
{
  "outcome": "completed",
  "method": "fd-new",
  "profile": "architect",
  "adapter": "claude",
  "requested_model": "opus",
  "reported_model": "claude-opus-...",
  "session_id": "...",
  "process_env": "stripped",
  "message": "...",
  "vault_changes": [
    {"path": ".forgia/fd/FD-901-example.md", "change": "added", "revision": "<sha256>"}
  ],
  "warnings": []
}
```

- `outcome` is `completed`, `failed`, `timed_out` or `cancelled`. `reported_model` and
  `session_id` appear only when the harness reports them.
- `vault_changes` compares SHA-256 snapshots of the regular files under `.forgia/`
  before and after the run: `added`, `modified` or `deleted`, plus `symlink` for a new
  or retargeted symlink. Changes outside `.forgia/` are not tracked. If the tree
  exceeds 20,000 files or 256 MiB, change detection is skipped and a warning says so.
- If an FD or SDD `status`, `reviewed` or `reviewer` changed, a `gate field changed`
  warning names the file; for any method other than `fd-review` the warning
  `gate_fields_changed_by_non_review_method` is added. **Completion never means review
  approval.**
- With `--json`, every failure after flag parsing still prints exactly one object with
  `outcome: "failed"`.

| Exit code | Meaning |
|-----------|---------|
| `0` | Completed |
| `1` | Failed: configuration, policy, validation or harness error |
| `124` | Timed out |
| `130` | Cancelled by SIGINT |
| `143` | Cancelled by SIGTERM |

On timeout or signal Forgia signals the harness process group, waits 5 seconds, then
kills it, and always removes the temporary directory.

## Troubleshooting

If `forgia skill` is launched from inside another agent session, the inherited
environment settings of that session (for example a safe mode that disables MCP
servers in child processes) can prevent the harness from connecting to Forgia's MCP
tools. Run it from a normal shell. A run that ends `completed` with an empty
`vault_changes` list carries the `no_vault_changes` warning, which signals this case.

## Security notes

- **Environment.** By default the harness receives your environment minus provider
  credential and routing variables: every `ANTHROPIC_*` variable,
  `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_FOUNDRY` and
  `AWS_BEARER_TOKEN_BEDROCK`. The harness then uses its own login. A profile can set
  `inherit_provider_env = true` to keep them; the report states
  `process_env: stripped` or `inherited`. Forgia never reads credentials or harness
  settings files.
- **User-level harness settings still apply.** `--setting-sources user` excludes
  project and local harness settings (hooks, permission modes, environment, MCP
  servers from the repository), but your own user-level settings (`env`,
  `apiKeyHelper`, hooks) remain yours and still apply. `process_env: stripped` refers
  only to the process environment.
- **No isolation claim for `command`.** Forgia makes no isolation or sandbox claim for
  the `command` adapter: the program you configure runs with your privileges and can
  touch anything you can. Only configure programs you trust.
- **The `claude` adapter** limits the harness to the Forgia authoring tools; it has no
  other tools. This depends on the Claude Code behavior of the pinned version above.
- Forgia does not sandbox either harness and does not replace review: the
  independent review of an FD is performed outside Forgia.

## `forgia skill show` and `forgia skills`

`forgia skill show <method> [args...]` prints the method text with `$ARGUMENTS`
substituted. It opens no vault, starts no process and writes no file. `forgia skills`
lists all methods and MCP tools and starts nothing.
