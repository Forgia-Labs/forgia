> **Historical:** describes the execution runtime removed in v0.8.0 (FD-010). Kept for reference; it does not describe the current product.

# Forgia inside Conductor — Roadmap

> How to make Forgia (FD/SDD spec-driven workflow) usable inside Conductor
> workspaces, with Claude Code and a worker agent (opencode or codex)
> routed through a chosen provider (Anthropic sub, OpenAI sub, or
> OpenCode Zen gateway).

## Goal

Each Conductor workspace = one Forgia branch (typically one FD or one SDD).
Inside the workspace:

1. Claude Code drives the Forgia loop (`/fd-new`, `/fd-arch-review`,
   `/fd-sdd`, `/fd-verify`, `/fd-close`).
2. A worker agent (opencode or codex) executes individual SDDs.
3. Provider configuration is **scoped to the workspace** — leaves the
   user's global `~/.claude` and `~/.codex` untouched, so non-Conductor
   work keeps its normal setup.

## What Conductor actually gives us

Verified empirically (docs don't fully cover this):

| Mechanism | Verified behavior |
|---|---|
| Workspace = full git clone, not worktree | Each workspace has its own `.git` |
| `.context/` directory | Ephemeral, gitignored, not committed |
| `AGENTS.md` / `CLAUDE.md` | Auto-loaded as durable guidance |
| `.claude/settings.json` with `env` block | ✅ CC reads it on launch |
| `.claude/skills/` (project skills) | ✅ CC loads them |
| `.codex/config.toml` with `model_provider`, `model_providers` | ❌ Project-level keys are IGNORED with warning |
| `~/.codex/config.toml` | ✅ Read as user config |
| `CODEX_HOME` env var | ✅ Overrides user codex dir wholesale |
| `.conductor/setup.sh` | ✅ Runs once at workspace creation |
| Custom checks/hooks pre-merge | ❌ Not supported — Checks tab is read-only |

## The four-file pattern

Every Forgia-managed repo intended to run under Conductor needs:

```
repo/
├── .claude/
│   ├── settings.json         (committed — base URL + model)
│   └── settings.local.json   (gitignored — token)
├── .codex/
│   ├── config.toml           (committed — provider definition)
│   └── auth.env              (gitignored — token)
├── .conductor/
│   └── setup.sh              (committed — bootstraps secrets per workspace)
├── .envrc                    (committed — switches CODEX_HOME to project)
├── AGENTS.md  +  CLAUDE.md   (committed — Forgia foreman protocol)
└── .forgia/                  (committed — vault: constitution, fd/, sdd/, ...)
```

### Why `.envrc` is mandatory for Codex

Codex's `model_providers` block is **only** honored at user level
(`$CODEX_HOME/config.toml`). Project-level `.codex/config.toml` is
ignored. Workaround: `.envrc` exports `CODEX_HOME=$PWD/.codex` via
direnv, so Codex treats the repo's `.codex/` as its home for the
duration of the cwd. Outside the repo, the user's normal
`~/.codex/` takes over again.

### Setup script responsibilities

`.conductor/setup.sh` runs once when Conductor creates a workspace.
It must:

1. Copy or generate `.claude/settings.local.json` (token) from a
   user-level secret source (e.g. `~/.config/opencode/zen-key.txt`).
2. Copy or generate `.codex/auth.env` from the same source.
3. Run `direnv allow .` so `.envrc` activates automatically when the
   user enters the workspace directory.
4. Install project deps (mise, npm, pip) so the workspace is ready.

## Provider matrices

### Anthropic subscription (default — no extra config)

Inside a Conductor workspace, if `.claude/settings.json` is absent or
empty, CC uses the host's claude.ai login. Workspace inherits the
user's subscription automatically. Nothing to do.

### OpenCode Zen "Go" plan

Two distinct endpoints, two distinct CLIs:

| CLI | Endpoint | Auth header | Models |
|---|---|---|---|
| Claude Code | `https://opencode.ai/zen/go` (SDK appends `/v1/messages`) | `x-api-key` (via `ANTHROPIC_API_KEY`) | `qwen3.7-max/plus`, `qwen3.6-plus`, `minimax-m2.5/2.7/3` |
| Codex | `https://opencode.ai/zen/go/v1` | `Bearer` (via `OPENCODE_ZEN_API_KEY`) | `deepseek-v4-pro/flash`, `kimi-k2.5/2.6`, `glm-5/5.1`, `mimo-v2.5/pro` |

**Compatibility gotchas observed**:

- `glm-5.1`, `minimax-m3`, `deepseek-v4-pro` emit content only via
  `reasoning_content`. Via the Anthropic-compat endpoint, the
  reasoning is dropped — CC sees empty responses. Use only
  non-reasoning-output models for CC (qwen3.7-max recommended).
- Codex 0.137+ removed `wire_api = "chat"` (deprecation hard error).
  OpenCode Zen Go has no `/responses` endpoint, so **Codex 0.137+ is
  incompatible** with the Go gateway until either side adds support.
  Workaround: use `opencode run` as worker instead of `codex exec`.

### Sample `.claude/settings.json` for OpenCode Zen Go

```json
{
  "$schema": "https://json.schemastore.org/claude-code-settings.json",
  "env": {
    "ANTHROPIC_BASE_URL": "https://opencode.ai/zen/go",
    "ANTHROPIC_MODEL": "qwen3.7-max"
  }
}
```

`.claude/settings.local.json` (gitignored) holds the token:

```json
{ "env": { "ANTHROPIC_API_KEY": "sk-..." } }
```

### Sample `.codex/config.toml` for OpenCode Zen Go (Codex ≤ 0.136 only)

```toml
model_provider = "opencode-zen-go"
model = "deepseek-v4-flash"

[model_providers.opencode-zen-go]
name = "OpenCode Zen Gateway (Go plan)"
base_url = "https://opencode.ai/zen/go/v1"
env_key = "OPENCODE_ZEN_API_KEY"
wire_api = "chat"
```

### Sample `.envrc`

```bash
export CODEX_HOME="$PWD/.codex"
[ -f .codex/auth.env ] && dotenv .codex/auth.env
```

## Foreman protocol inside Conductor

Document in repo `AGENTS.md` and `CLAUDE.md`:

1. The workspace already has a branch checked out — never switch.
2. Drive the Forgia loop: `/fd-new` → `/fd-arch-review` → `/fd-sdd` →
   delegate each SDD to worker → `/fd-verify` → `/fd-close`.
3. Delegate to opencode worker with the nohup pattern (avoid the
   Claude Code background-runner exit 144):
   ```bash
   nohup opencode run --agent build --model deepseek-v4-flash \
     "<sdd brief>" < /dev/null > /tmp/oc-<slug>.log 2>&1 &
   ```
4. Force-fill the SDD Work Log inline (constitution P3). Verify:
   ```bash
   grep -L "### Agent" .forgia/sdd/FD-NNN/SDD-*.md  # must be empty
   ```
5. Commits use `Signed-off-by:` only, no `Co-Authored-By: Claude`.
6. After `/fd-close`, stop and hand off to the user for PR + merge +
   archive (Conductor's `Cmd+Shift+P`).

## Roadmap

### Phase 1 — Manual setup per repo (current state)

For each repo, hand-roll the four-file pattern above. Conductor docs
provide no provider UI, so configuration lives in the repo.

### Phase 2 — `forgia conductor init` skill

Build a Forgia skill `/forgia-conductor-init` that scaffolds:

- `.claude/settings.{json,local.json}` with chosen provider
- `.codex/{config.toml,auth.env}` with chosen provider
- `.envrc` + `direnv allow` in setup script
- `.conductor/setup.sh` parameterized by provider + key path
- `AGENTS.md` + `CLAUDE.md` foreman protocol blocks (append if
  files already exist)
- `.gitignore` entries

Interactive prompts: which provider for CC, which for worker, where
the secret file lives.

### Phase 3 — `forgia conductor doctor`

Diagnostic skill that, run inside any workspace, verifies:

- direnv active and CODEX_HOME scoped
- gateway endpoints reachable (curl ping)
- chosen models exist in catalog
- foreman protocol present in CLAUDE.md
- Work Log enforcement reminder in CLAUDE.md
- `.forgia/` vault present and valid

Output: green/yellow/red per check, fix commands inline.

### Phase 4 — Provider adapters as Forgia plugins

Each gateway has quirks (auth header, model name format, wire_api,
reasoning_content handling). Encode them as `forgia/providers/*.yaml`
so `/forgia-conductor-init` can apply provider-specific tweaks
without hand-tuning each repo.

Initial adapters:
- `anthropic-direct.yaml`
- `opencode-zen-go.yaml`
- `openai-direct.yaml`
- `openrouter.yaml`

### Phase 5 — Mission YAML in Conductor workspaces

Connect ADR-004 (Hermellino Mission schema) to Conductor: when CC
foreman in a workspace receives a Mission YAML, it knows lane,
budget, acceptance, refs, overrides. No more freeform briefs.

The Mission lives in `.conductor/missions/<slug>.yaml` and is read by
the foreman as the first action of the workspace. Conductor never
parses it — that stays a Forgia concern.

## Open questions

- Does Conductor inherit `launchctl setenv` env vars? (Untested. If
  yes, would let user define `OPENCODE_ZEN_API_KEY` globally for GUI
  apps without per-repo files.)
- Can Conductor's setup script export persistent env into the
  workspace's terminal sessions? (Currently we use direnv as the
  workaround.)
- Can two Conductor workspaces on the same repo cooperate via the
  shared kanban (Hermellino) when both run a foreman in parallel?
  (Coordination via card claim is the natural answer; not yet
  tested at scale.)

## References

- `docs/history/agent-orchestrators.md` — landscape of agent orchestrators
- Hermellino ADR-004 — Mission schema
- Conductor docs (sparse): https://www.conductor.build/docs
- OpenCode Zen Go model catalog and endpoint matrix:
  https://opencode.ai/docs/zen
- Codex deprecation thread: https://github.com/openai/codex/discussions/7782
