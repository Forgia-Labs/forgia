# Forgia Docs

Documentation website for [Forgia](https://github.com/forgia-labs/forgia), built with Nuxt 4, Nuxt UI v4, and Nuxt Content v3. Deployed to GitHub Pages on every `v*.*.*` release tag.

Live site: **https://forgia-labs.github.io/forgia/**

## Stack

- **Nuxt 4**: Vue framework with static generation (`nuxt generate`)
- **Nuxt UI v4**: component library (navigation, TOC, layout)
- **Nuxt Content v3**: Markdown-based content with SQLite index at build time
- **pnpm 10**: package manager

## Local development

```bash
pnpm install
pnpm dev        # http://localhost:3000/forgia/
```

## Build & verify

```bash
pnpm generate   # builds to .output/public/
pnpm smoke      # verifies critical pages exist in .output/public/
pnpm typecheck  # TypeScript check
pnpm lint       # ESLint
```

---

## Content layout

All content lives in `content/docs/`. Nuxt Content reads every `.md` file there and assigns it a URL path matching the directory structure. Section directories carry a numeric prefix that only sets the navigation order:

| Directory | Section |
|-----------|---------|
| `1.getting-started/` | Getting started: install, initialize, first FD and SDD, migration |
| `2.cli/` | CLI reference: one page per public command |
| `3.mcp/` | MCP: overview, ordinary versus authoring mode |
| `4.examples/` | Examples, matching the separate `Forgia-Labs/getting-start` repository |
| `5.fd/` | Feature Design guide |
| `6.sdd/` | SDD guide |
| `7.constitution/` | Constitution and guardrails |

**Nuxt strips the `N.` prefix from every path segment, so URLs do not contain it**:
`content/docs/1.getting-started/1.installation.md` is served at
`/docs/getting-started/installation`. Because the regular expression strips any
`<digits>.` prefix, do not name a file `2.md` or `1.0-notes.md` unless you mean it as an ordering prefix.

## Adding documentation pages

### 1. Create the Markdown file

```
content/docs/<N.section>/<page-name>.md
```

Every file needs this frontmatter:

```md
---
title: "Page Title"
description: "One-sentence description, used for SEO and link previews."
navigation:
  title: "Sidebar label"   # optional: shorter label for the left nav
---

# Page Title

Content here...
```

### 2. URL mapping

| File path | URL |
|-----------|-----|
| `content/docs/1.getting-started/1.installation.md` | `/docs/getting-started/installation` |
| `content/docs/2.cli/04.validate.md` | `/docs/cli/validate` |
| `content/docs/3.mcp/index.md` | `/docs/mcp` |
| `content/docs/8.my-section/index.md` | `/docs/my-section` |

### 3. Add a new section

Create a numbered directory with an `index.md` for the section landing page:

```
content/docs/8.my-section/index.md
```

The left sidebar picks up the section and its pages from the directory structure and frontmatter; no manual registration is needed.

### 4. Internal links

Use root-relative paths without the `/forgia/` baseURL prefix and without the numeric prefix. Nuxt rewrites them at build time:

```md
See [Creating an FD](/docs/fd/creating) for details.        ✅
See [Creating an FD](/docs/5.fd/creating) ...                ❌ prefixes are not part of the URL
See [Creating an FD](/forgia/docs/fd/creating) ...           ❌ don't hardcode the baseURL
```

### 5. Table of contents

The right sidebar TOC is built automatically from the `##` and `###` headings in the page. Use a proper heading hierarchy.

### 6. Verify before pushing

```bash
pnpm generate && pnpm smoke
```

The smoke test checks that all critical pages rendered correctly. If you added a new required page, add it to `scripts/smoke-test.sh`.

---

## Deployment

The site deploys automatically when a release tag matching `v*.*.*` is pushed:

```bash
git tag v1.2.0
git push origin v1.2.0
```

The GitHub Actions workflow (`.github/workflows/ci.yml`, jobs `site` and `pages`) runs `pnpm generate` and the smoke test on every PR, main push and tag; on a release tag it uploads `.output/public/` and, after the release job succeeds, deploys to GitHub Pages via OIDC. No PAT is required.

Pushing to `main` or opening a PR does **not** trigger a deploy.

## Published JSON Schemas

`../schemas/v1/*.schema.json` are served under `/schemas/v1/`. `scripts/sync-schemas.sh` copies them into `public/schemas/v1/` before `dev`, `generate` and `build` (the `predev`, `pregenerate` and `prebuild` npm hooks). The copies are untracked (see the repository `.gitignore`): `schemas/v1` stays the only source of truth. The script removes nothing; `pnpm run smoke` compares the file set and the bytes of `.output/public/schemas/v1/` with `../schemas/v1/` and checks that each `$id` ends with its own published path.

## Numeric prefixes

Sidebar order follows the file names as strings. Pages that may reach ten or more siblings use two-digit prefixes (`2.cli/01.init.md` ... `2.cli/13.archive.md`), so that `10.` does not sort before `2.`. The prefixes are not part of the URL.
