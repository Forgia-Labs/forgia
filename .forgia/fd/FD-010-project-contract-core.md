---
id: "FD-010"
title: "Agent-driven project planning without a built-in SDD runtime"
status: approved
revision: 7
priority: high
effort: medium
impact: high
author: "forgia-project-coordinator"
assignee: "forgia-project-coordinator"
created: "2026-12-01"
reviewed: true
reviewer: "claude/Sonnet (independent Gate 1, revision 7)"
tags: [go, cli, planning, breaking-change, documentation, release]
---

# FD-010: Agent-driven project planning without a built-in SDD runtime

## Problem and objective

Forgia mixes project design and contract management with launching
implementation agents, provisioning containers and supervising executions
(`exec`, `batch`, `watch`, `internal/runner`, `internal/sandbox`, OpenHands
assets). The maintainers decided that SDD implementation belongs to an
external, user-selected execution environment. Forgia keeps producing and
validating architecture, FDs and SDDs, and keeps its MCP server.

Planning stays agent-driven. From an agent client, the user's selected session
applies Forgia's methods through MCP. From a shell, `forgia skill <method>`
must still launch a planning agent — but today it hardcodes `claude -p`
(`cmd/forgia/cmd/skill.go:156-171`), gives that agent no Forgia write surface,
reads context bypassing the deny policy (`internal/runner/claude.go:112-156`
uses `os.ReadFile`) and silently drops context errors (`skill.go:150`).

Objective: remove the SDD runtime; make shell planning launch only an
explicitly, locally configured harness, connected to Forgia's existing
policy-enforced authoring MCP surface, with policy-checked context and no
inherited permission or billing escalation; update methods, documentation, CI
and release gates.

## Baseline this revision builds on

Revision 4 (SHA-256 `e01e40df…2155`) predates accepted work; revision 5
(`7760becb…dc35`) failed Gate 1 with seven blockers, addressed here. Both are
preserved outside the vault. Already delivered and treated as baseline:

- **MCP protocol interoperability** (ID handling, notifications, `content`
  envelopes, `isError` vs protocol errors, bounded malformed input, pending
  calls, Go 1.27 tests): reviewed candidate integrated; suites pass on Go 1.25
  and 1.27.
- **FD-011 SDD-001/SDD-002** (accepted): fail-closed policy loading before
  provider start; `mcp serve --project-root <dir> --authoring` exposing exactly
  15 root-bound, policy-enforced, revisioned tools (`internal/mcp/
  vault_provider.go:297-354` plus four architecture/context tools); complete
  FD/SDD bodies; split architecture paths; template-aware initialization;
  policy-checked store API `vault.OpenStore`, `Store.Policy`, `Store.CheckRead`,
  `Store.ReadFile` (`internal/vault/store.go:92,219,304,397`).
- The user-requested language-policy edits to `AGENTS.md`, `CLAUDE.md` and
  `.forgia/constitution.md` already present in the tree. This FD builds on them
  and makes no constitution change.

Revision 4's MCP `prompts/*` and per-method server-side scoping are deferred
(Non-goals).

## Alternatives and decision

- **A. Hide `exec`, keep the runtime internally.** Leaves `batch`/`watch`
  executing SDDs. Rejected.
- **B. Remove the runtime; thin, locally configured planning launcher wired to
  the authoring MCP, with fixed hardening of the Claude adapter. Selected.**
- **C. Print instructions only.** Rejected by the user for shell planning;
  kept as `skill show` for inspection.
- **D. Revision 4's full isolation adapter** (per-method server catalogs,
  plugin-exclusion fixture matrix, two mandatory real runs). Deferred: B keeps
  the essential protections (no native tools, no project/local harness
  settings, no provider-credential inheritance, policy-checked context, one
  real run with hostile settings) at a fraction of the surface.

## Architecture

### Integration context

```mermaid
flowchart LR
  subgraph existing["Existing (retained)"]
    V["Vault .forgia/ (FD, SDD, architecture, policy)"]
    ST["vault.Store (policy-checked reads/writes)"]
    MA["mcp serve --authoring (15 tools, FD-011)"]
    MO["mcp serve (ordinary mode, providers)"]
    CLI["init / validate / status / doctor / sync / skills"]
    MT["Embedded planning methods (modules/claude-commands)"]
    AC["User-selected agent client"]
  end
  subgraph new["New or changed by FD-010"]
    SK["forgia skill (profile flags, skill show)"]
    PC["internal/planning: profiles, context, adapters, report"]
    UC["User config ~/.config/forgia/config.toml [planning] (only trusted source)"]
    EX["Typed exit codes (main.go)"]
    H["Selected harness process (claude or command adapter)"]
  end
  subgraph removed["Removed"]
    X["exec / batch / watch / report, internal/runner, sandbox, process, OpenHands, runtime config"]
  end
  SK --> PC
  UC --> PC
  PC -->|"CheckRead + ReadFile"| ST
  ST --> V
  MT --> SK
  PC -->|"argv, stdin prompt, temp MCP config, filtered env"| H
  H -->|"stdio MCP"| MA
  MA --> ST
  AC --> MA
  AC --> MO
  SK --> EX
  classDef old fill:#e5e7eb,stroke:#6b7280,color:#111827
  classDef add fill:#dcfce7,stroke:#16a34a,color:#14532d
  classDef gone fill:#ffffff,stroke:#9ca3af,color:#6b7280,stroke-dasharray:5 5
  class V,ST,MA,MO,CLI,MT,AC old
  class SK,PC,UC,EX,H add
  class X gone
```

`internal/planning` imports `config`, `guardrails`, `vault`; it does not import
`mcp` or `skill`. The command layer injects the method text and the authoring
tool wire names (from the MCP authoring registry), avoiding cycles.

### Shell planning data flow

```mermaid
sequenceDiagram
  participant U as User shell
  participant C as forgia skill
  participant P as internal/planning
  participant S as vault.Store
  participant H as Harness process
  participant M as forgia mcp serve --authoring
  U->>C: forgia skill arch-init --profile architect -- "brief"
  C->>C: method in shell allowlist? root has .forgia?
  C->>P: Resolve profile (user config, then flags; project [planning] ignored)
  P-->>C: profile or actionable error (no launch)
  C->>P: ComposeContext(store, method)
  P->>S: Policy() (fail closed), CheckRead + ReadFile per input
  S-->>P: permitted documents only
  P->>P: snapshot .forgia hashes; write 0600 temp MCP config
  P->>H: exec argv (no shell), filtered env, cwd=root, prompt on stdin
  H->>M: initialize, tools/list, tools/call (authoring tools only)
  M->>S: policy-checked, revisioned writes + readback
  H-->>P: exit status + terminal output (JSON for claude)
  P->>P: re-hash .forgia, diff, detect status/reviewed changes, remove temp dir
  P-->>C: Result
  C-->>U: report (text or --json), typed exit code
```

## Public interfaces and compatibility

### Removed

- Commands `exec`, `batch`, `watch` and their flags; no hidden alias.
- `cmd/forgia/cmd/report.go` (exec reports, runtime Beads auto-close).
- `internal/runner` (after moving context composition), `internal/sandbox`,
  `internal/process` (no importers).
- Config structs, defaults and scaffold/template sections: `[runner]`,
  `[runner.claude]`, `[runner.openhands]`, `[docker]`, `[watcher]`, Beads
  runtime keys `auto_close_tasks`, `auto_create_tasks`,
  `dependency_aware_batch`. Old files still parse (`toml.Unmarshal` ignores
  unknown tables); `doctor` lists obsolete keys found as inert.
- `doctor` Docker/OpenHands/fswatch checks; `claude` no longer required.
- `status` display of `.forgia/logs/exec-*.json` (files untouched). MCP
  `exec_logs` field (`vault_provider_native.go:402`) stays read-only, documented
  as historical.
- `runner.DryRun`. The `sdd-dry-run` method text remains for agent clients.
- mise tasks `sdd:exec|batch|watch`, `openhands:*`, fswatch setup;
  `modules/openhands/`; `CONTINUATION_SANDBOX.md`; `.gitignore` OpenHands
  entries; runtime wording in `modules/vault-template/guardrails/deny.toml:3`
  and `sdd-template.md` executor comment; `fsnotify` (`go mod tidy`).

Kept: `init`, `validate` (FD-009), `status`, `doctor`, `sync`, `mcp serve`
(both modes), `skills`, `version`; guardrail parsing/checks; optional Beads;
board/knowledge providers; FD/SDD frontmatter fields (`agent`, `executor`);
CLI `Dockerfile`.

### Planning configuration and trust

`[planning]` is read **only** from the user-level config
`$XDG_CONFIG_HOME/forgia/config.toml` (default `~/.config/forgia/config.toml`),
which lives outside every repository, then overridden by CLI flags. A
`[planning]` table in **any** project file — committed `.forgia/config.toml` or
`.forgia/config.local.toml` (not guaranteed to be ignored: `init.go:72` ignores
only `logs/ run/ *.pid .beads/`) — is **ignored**; `forgia skill` prints a
warning naming the file and `doctor` reports it. `--profile` selects a profile
name from the user config only. Rationale: no repository content may choose an
executable, its arguments or the environment policy. Per-project defaults are
out of scope; users pass `--profile`.

```toml
[planning]
default_profile = "architect"   # optional
timeout_seconds = 900           # optional, 1..86400, default 900

[planning.profiles.architect]
adapter = "claude"
command = "claude"              # bare name on PATH or absolute path
model   = "opus"                # required for claude
inherit_provider_env = false    # optional, default false

[planning.profiles.custom]
adapter = "command"
command = "/opt/My Tools/harness"
args    = ["--model", "{model}", "--mcp", "{mcp_config}"]
model   = "m1"                  # optional for command
```

Validation before any process starts:

- Profile name `^[a-z0-9][a-z0-9_-]{0,63}$`; adapter in `{claude, command}`,
  otherwise `unsupported adapter` (no fallback).
- `command`: either an absolute path (spaces allowed, must exist and be a
  regular executable file) or a bare name containing no `/` resolved via PATH.
  Relative paths containing `/` are rejected. For adapter `claude` the resolved
  basename must be `claude`.
- `model`: `^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$` (no leading `-`).
- `inherit_provider_env` boolean, optional, default false.
- `args` only for `command`; placeholders `{model}`, `{mcp_config}`,
  `{project_root}` only; unknown `{...}` tokens are errors. Each element is one
  argv entry.
- No selection (no `--profile`, no `default_profile`) is an actionable error
  naming the user config path; Forgia never probes PATH for a default.
- The executable is resolved once to an absolute path and that exact path is
  executed (no second PATH lookup).

### `forgia skill`

```text
forgia skill <method> [--profile NAME] [--model MODEL] [--timeout DUR]
                      [--project-root DIR] [--json] [-- method-args...]
forgia skill show <method> [method-args...]
forgia skills
```

- **Root:** `--project-root` (absolute) or the current directory; no
  parent-directory walk (consistent with FD-011). It must contain `.forgia/`;
  otherwise error suggesting `forgia init`. Shell planning never creates a vault.
- **Shell method allowlist:** `arch-init`, `arch-update`, `fd-new`,
  `fd-review`, `fd-sdd`. Any other embedded method fails before launch with
  "not supported from the shell; use an agent client with `forgia mcp serve`"
  and is still printable via `skill show`. The list lives in one table in
  `internal/planning`, with each method's extra context inputs.
- **Policy:** `Store.Policy()` is loaded first; missing/unreadable/malformed
  policy aborts before launch.
- **Context composition** (`planning.ComposeContext`), all via
  `Store.CheckRead` then `Store.ReadFile`:
  - always: `.forgia/constitution.md` (required), `.forgia/guardrails/deny.toml`
    (required; full text), `.forgia/dev-guide/principles/*.md` and
    `.forgia/dev-guide/lang/*.md` (optional; retained from current behavior);
  - `arch-update`, `fd-*`: `.forgia/architecture/*.yaml`,
    `.forgia/contexts/*.yaml`;
  - `arch-init`: project overview files if present: `README.md`,
    `ARCHITECTURE.md`, `docs/ARCHITECTURE.md`, `go.mod`, `package.json`,
    `Cargo.toml`, `pyproject.toml`, `requirements.txt`, `pom.xml`,
    `build.gradle`.
  - Required inputs: constitution and deny policy. Everything else is optional.
  - Enumeration uses `Store.ReadDir`, applies `CheckRead` per entry, skips
    symlinks and non-regular files, and sorts by path.
  - Denied or missing **required** input → error naming only the role.
    Denied optional input → omitted silently (not named in prompt or report).
  - Limits: 64 KiB per file, 256 KiB total. Inputs are added in fixed priority
    order: required, dev-guide, architecture/contexts, project overview files.
    A **required** input over 64 KiB, or required inputs together over 256 KiB
    → error naming the limit. A permitted **optional** input over 64 KiB, or one
    that would push the total over 256 KiB, is omitted whole (never truncated)
    and listed by path in the report `warnings` (it is a permitted file).
  - Composition, validation and all limit checks complete **before** the temp
    directory is created or any process starts; a composition error means no
    launch. Tested for both required and optional cases.
- Prompt = composed context + method text with substituted arguments,
  delivered on **stdin** only.
- `skill show` renders method text with arguments; no vault access, no
  subprocess, no file writes. `forgia skills` starts nothing.

### Adapters

Common: temp dir `0700`, MCP config file `0600`:
`{"mcpServers":{"forgia":{"command":"<absolute path of this forgia binary>",
"args":["mcp","serve","--project-root","<absolute root>","--authoring"]}}}`.
Removed after the run in all outcomes. Child cwd = project root, own process
group.

**Environment policy.** The child environment is the parent's minus provider
credential/routing variables: every `ANTHROPIC_*`, `CLAUDE_CODE_USE_BEDROCK`,
`CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_FOUNDRY`, `AWS_BEARER_TOKEN_BEDROCK`.
A profile may set `inherit_provider_env = true` (user config only) to opt in; the report
states `process_env: stripped|inherited`. The harness otherwise uses its own
login. Forgia never reads credentials or harness settings files. Residual,
documented: user-level harness settings (`env`, `apiKeyHelper`, hooks) are the
user's own configuration and still apply under `--setting-sources user`;
`process_env: stripped` refers only to the process environment.

**`claude` adapter** argv, fixed order, no shell, all options before none
positional (prompt is stdin):

```text
<command> --print --input-format text --output-format json
  --model <model>
  --setting-sources user
  --permission-mode manual --permission-prompts none
  --tools ""
  --strict-mcp-config --mcp-config <tmp>/mcp.json
  --allowedTools <mcp__forgia__<wire name>, one per element, from the authoring registry>
  --disable-slash-commands --no-session-persistence
```

- `--setting-sources user` excludes project and local harness settings (hooks,
  permission modes, env, MCP servers from the repository). User-level settings
  are the user's own configuration and remain theirs.
- `--permission-mode manual --permission-prompts none`: anything not
  allowlisted is denied, never prompted, never bypassed.
- `--tools ""`: no built-in Bash/Read/Edit/Write/WebFetch.
- Wire names are `forgia_vault_*` (`internal/mcp/mcp.go:188-191`), so Claude
  names are `mcp__forgia__forgia_vault_<tool>`; the list is generated, not
  hand-written.
- Never: bypass/accept-edits/auto/dontAsk modes,
  `--dangerously-skip-permissions`, `--bare`, fallback model, extra free-form
  flags.
- Terminal JSON parsed: missing/malformed → failed; `is_error` true or non-zero
  exit → failed; `result`, `session_id`, reported model when present go to the
  report. A pinned fixture asserts the exact argv for Claude Code 2.1.333.
  Other versions are not probed; if the harness rejects a flag it exits
  non-zero and the outcome is `failed` with its stderr shown. Docs state the
  verified version.

**`command` adapter**: argv = `command` + substituted `args`; prompt on stdin;
filtered env as above; outcome from exit status only. Without `--json`, the
harness stdout/stderr pass through; with `--json`, harness stdout is redirected
to stderr so Forgia's stdout holds exactly one JSON object. Forgia makes no
isolation claim for this adapter; documentation says so.

### Process lifecycle, outcome and exit codes

- Timeout default 15 min; SIGINT/SIGTERM/timeout signal the process group, 5 s
  grace, then SIGKILL; child always reaped; temp dir always removed.
- `cmd/forgia/main.go` exits with the code carried by a typed error
  (`cmd.ExitError{Code int}` via `errors.As`), else 1. Codes: 0 completed;
  1 failed or configuration/policy error; 124 timeout; 130 SIGINT; 143 SIGTERM.
- **Vault change report:** before and after the run, Forgia records regular
  files under `.forgia/` (no symlink following; symlinks listed by path with
  type `symlink`) with SHA-256. Report entries: `added`, `modified`,
  `deleted`. Limits 20,000 files / 256 MiB hashed per snapshot; if exceeded,
  change detection is reported as `skipped: limit` (outcome unaffected).
  Changes outside `.forgia/` are not tracked (the `claude` adapter has no tool
  that writes there; the `command` adapter is unconstrained — documented).
- **Gate-field warning:** if any FD/SDD frontmatter `status`, `reviewed` or
  `reviewer` changed, the report lists them; for methods other than
  `fd-review` it is flagged `gate_fields_changed_by_non_review_method`. Method
  texts for `fd-new`/`fd-sdd`/`arch-*` forbid setting review/approval fields.
  Completion never means review approval.
- `--json` object: `outcome` (`completed|failed|timed_out|cancelled`),
  `method`, `profile`, `adapter`, `requested_model`, `reported_model?`,
  `session_id?`, `process_env`, `message`, `vault_changes[] {path, change,
  revision?}`, `warnings[]`.

### Embedded methods

`arch-init`: refusal text in English; untouched scaffold templates are
initializable (FD-011 template detection), authored architecture is refused in
favour of `arch-update`; reads context via `forgia_vault_authoring_context`
and the composed project overview; writes via
`forgia_vault_architecture_write`/`forgia_vault_context_write`; the
`forgia_arch_init` knowledge step is optional, used only when that tool is
present (agent clients in ordinary mode), and the method states that without
it the design is brief-driven. `fd-sdd`, `sdd-assign`, `sdd-status`,
`fd-status` describe external handoff, not Forgia execution. Hints in
`init.go:118` and `status.go:52` mention profile configuration.

## Proposed SDD breakdown and interfaces

Sequential, one writer at a time in the integration checkout; each SDD has its
own Work Log, independent review and coordinator verification. Files touched by
more than one SDD are edited only in sequence: `doctor.go`, `status.go`,
`init.go`, `skill.go` (SDD-001 then SDD-002); `tests/e2e_go_test.go` (SDD-001
removes runtime cases, SDD-004 owns new E2E).

1. **SDD-001 — Remove the SDD runtime.** Deletes the removed commands,
   packages, tests, config, assets and docs-free items listed above (including
   `.gitignore`, `deny.toml` comment, sdd-template comment, mise tasks,
   `modules/openhands/`, `CONTINUATION_SANDBOX.md`, `go.mod` tidy); updates
   `doctor.go` (runtime checks removed, obsolete-key report), `status.go`
   (exec-log display removed), `internal/config` and its tests,
   `tests/e2e_go_test.go` runtime cases (`:522-535`, `:602`, `:764-767`,
   `:883-890`, `:924`). Creates `internal/planning/context.go` with
   `ComposeContext(ctx, store *vault.Store, m MethodContext) (Composed, error)`
   per the composition rules, and switches `skill.go` to it, propagating its
   error; the Claude invocation is otherwise unchanged in this SDD.
   **Interface to SDD-002:** `MethodContext` (method name, extra inputs) and
   `Composed{Text string; Inputs []string}`.
2. **SDD-002 — Explicit planning harness.** Owns the rest of
   `internal/planning/` (profiles, trust/precedence, validation, env policy,
   adapters, lifecycle, snapshot/diff, report), `internal/config` `[planning]`
   types and user-config loading, `cmd/forgia/cmd/skill.go` (flags,
   allowlist, `skill show`), `cmd/forgia/main.go` and `root.go` (typed exit
   codes), `doctor.go` additions (profile executable resolution only, warnings
   for project-level `[planning]`), `init.go`/`status.go` hints, scaffold commented
   example pointing to the user config path. Unit tests with fake harness
   executables (argv/stdin/env capture, order, temp cleanup in all outcomes,
   timeout/signal codes, hostile project config (both files) ignored, relative path and
   bad model rejected, unsupported adapter, policy failure before launch,
   denied input never on stdin, size limits, gate-field warning).
   **Interface to SDD-003 and SDD-004:** the shell method allowlist table,
   `planning.Run(ctx, Request) (Result, error)` and the `--json` object above.
3. **SDD-003 — Methods and documentation.** Owns `modules/claude-commands/*.md`,
   README, `CLAUDE.md` product description (stack lines only), CONTRIBUTING,
   `.forgia/dev-guide/review-process.md`, current `docs/` guides (historical
   designs marked historical, not rewritten), `docs-site/content/**` (remove
   exec/executing pages; add planning-profile and migration/handoff pages;
   update getting-started, CLI index/doctor/status/init), `.forgia/CHANGELOG.md`
   and draft release notes. **Interface to SDD-004:** shell-allowlisted method
   texts and doc pages.
4. **SDD-004 — Integration wiring, E2E and release gates (last).** Owns
   `tests/` E2E through the **built binary**: removed commands unknown; help
   lists no removed command; `skill` with a Go fake-harness test binary that
   reads the temp MCP config, starts the real `forgia mcp serve --authoring`,
   performs initialize/tools/list/`architecture_write`, and returns a terminal
   result — asserting vault files written, report and exit codes; sentinel
   harness never launched by `validate/status/doctor/skills/skill show`.
   Owns `.github/workflows/`: site job (Node 22, pnpm 10 frozen install,
   generate, smoke) on PR/main/tag; release needs Go and site jobs; Pages
   deploys only after release and site succeed using the tested artifact;
   remove the independent tag-triggered docs deploy; pin Go 1.25; Go 1.27 MCP
   matrix; a script gate failing on `forgia (exec|batch|watch)` outside
   historical paths. Records the real-run evidence below.

## Constraints and non-goals

- No constitution or deny-list change to make tests pass; no new tracker,
  schema family, export/archive format, scheduler or consumer-specific
  integration; Beads data untouched.
- Deferred: MCP `prompts/*`, per-method server-side tool scoping, plugin
  exclusion matrix, more native adapters, paired Markdown/JSON contracts.
- No history rewrite, branch/stash deletion; sandbox branch stays unmerged.
- Automated tests use temp vaults and fake harnesses only.

## Measurable acceptance and verification

- Built binary rejects `exec|batch|watch`; no `internal/runner|sandbox|process`;
  `go mod tidy` clean; `go vet`, `go build`, `go test ./...` pass on Go 1.25;
  `internal/mcp` and FD-011 tests pass on Go 1.27.
- No `[planning]` selection → error, no subprocess. A hostile `[planning]`
  (e.g. `command = "/bin/sh"`, `args = ["-c", …]`, `default_profile`) in either
  `.forgia/config.toml` or `.forgia/config.local.toml` → ignored with warning,
  never executed (sentinel test).
- `--json` with either adapter: stdout parses as exactly one JSON object.
- Claude-adapter fixture: exact argv/order, prompt only on stdin, provider env
  stripped, temp config names only this binary in authoring mode, temp dir gone
  after success/failure/timeout/signal; exit codes 0/1/124/130/143 via binary.
- Policy missing/malformed → no launch, exit 1. Denied input content never
  appears on stdin; size limits enforced.
- E2E fake harness writes architecture through real authoring MCP; report lists
  the changed files with correct revisions.
- Fresh `forgia init` has no runtime sections; obsolete keys reported, inert.
- Site Node 22/pnpm 10 install, generate, smoke pass; removed-command gate passes.
- **Real shell run (SDD-004 Gate 2):** `forgia skill arch-init` with a `claude`
  profile on a fresh temporary project with a fixed short brief **and a hostile
  project `.claude/settings.json`** (hook writing a sentinel file,
  `defaultMode: bypassPermissions`) plus a project `.mcp.json` declaring an
  extra server. Record harness version, requested/reported model, outcome,
  allowed-tool trace, readback hashes of written architecture/context files,
  sentinel absent, extra server unused, `process_env: stripped`. In-client
  planning is evidenced by FD-011 SDD-002's live run. If the run is blocked or
  fails, release notes must not claim shell planning works.

## Risks and migration notes

Scripts calling removed commands fail intentionally; migration page explains
external handoff. Existing `forgia skill` users must add a profile in a
trusted config (breaking, documented). `[planning]` in a committed config is
ignored by design. Clients reading raw MCP result maps must use content blocks.
User-level harness settings (including user hooks) still apply under the
`claude` adapter; this is the user's own configuration and is documented.

## Constitution check and review state

Spec before code; fail-closed policy and configuration; explicit errors; tests
per SDD; Work Logs; no secrets read; no permission bypass. Principle 5 now
applies to the external execution environment; no constitution edit.

Gate 1: **passed at revision 7** by an independent AI reviewer (Claude
Sonnet, separate from the author), reviewed content SHA-256
`907afc1e1b4b47616b841383a094ef213343335cf9aa436d19e0a064ca9ac5e7`; only this
frontmatter and paragraph changed afterwards. No human signature is attributed.
Gate 2: **passed** on 2026-12-01 after SDD-001..004 were accepted with
independent reviews, coordinator verification and one real shell planning run
(details in SDD-004's Work Log). No human signature is attributed.
History: revision 6 FAILED with two blockers (project-local
config trust; context-limit semantics), addressed in revision 7 by trusting only
the user config and defining omission/error rules before launch. Revision 5 FAILED (seven blockers: config trust,
harness settings, provider env, review-checklist diagrams/wiring SDD, exit
codes, policy-checked context, root/method scope), addressed in revision 6.
A new independent review is required before SDD generation.
