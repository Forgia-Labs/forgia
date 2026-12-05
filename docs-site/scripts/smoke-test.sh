#!/usr/bin/env bash
set -euo pipefail

OUTPUT_DIR=".output/public"

# Critical pages that must be present after nuxt generate
PAGES=(
  "index.html"
  "docs/index.html"
  "docs/getting-started/index.html"
  "docs/getting-started/installation/index.html"
  "docs/getting-started/first-feature/index.html"
  "docs/fd/index.html"
  "docs/sdd/index.html"
  "docs/cli/index.html"
  "docs/cli/skill/index.html"
  "docs/sdd/handoff/index.html"
  "docs/getting-started/migration/index.html"
  "docs/constitution/index.html"
  "docs/cli/init/index.html"
  "docs/cli/doctor/index.html"
  "docs/cli/status/index.html"
  "docs/cli/validate/index.html"
  "docs/cli/skills/index.html"
  "docs/cli/sync/index.html"
  "docs/cli/mcp/index.html"
  "docs/mcp/index.html"
  "docs/mcp/authoring/index.html"
  "docs/examples/index.html"
  "docs/examples/task-list/index.html"
)

# Ensure generate has been run
if [[ ! -d "$OUTPUT_DIR" ]]; then
  echo "ERROR: $OUTPUT_DIR not found — run 'pnpm run generate' first" >&2
  exit 1
fi

errors=0

# Check each required page exists
for page in "${PAGES[@]}"; do
  local_path="$OUTPUT_DIR/$page"
  if [[ ! -f "$local_path" ]]; then
    echo "MISSING: $local_path" >&2
    errors=$(( errors + 1 ))
  fi
done

# Check content source files don't contain hardcoded /forgia/ prefix in links
# (internal links must use /docs/... and let Nuxt handle baseURL)
while IFS= read -r -d '' file; do
  if grep -q '/forgia/docs/' "$file"; then
    echo "HARDCODED BASEURL: $file contains /forgia/docs/ — use /docs/ instead" >&2
    errors=$(( errors + 1 ))
  fi
done < <(find content -name "*.md" -print0 2>/dev/null)

# Every internal /docs/... link in content and app sources must resolve to a
# generated page; a #fragment must exist as an id in that page.
links=$(grep -rhoE "\(/docs(/[A-Za-z0-9._#-]+)*\)|[\"']/docs(/[A-Za-z0-9._#-]+)*[\"']" content app 2>/dev/null \
        | tr -d "()\"'" | sort -u || true)
if [[ -z "$links" ]]; then
  echo "LINK CHECK: no internal links found (extraction broken?)" >&2
  errors=$(( errors + 1 ))
fi
nlinks=0
while IFS= read -r link; do
  [[ -n "$link" ]] || continue
  nlinks=$(( nlinks + 1 ))
  page="${link%%#*}"
  page="${page%/}"
  file="$OUTPUT_DIR${page}/index.html"
  [[ -f "$file" ]] || file="$OUTPUT_DIR${page}.html"
  if [[ ! -f "$file" ]]; then
    echo "BROKEN LINK: $link" >&2
    errors=$(( errors + 1 ))
  elif [[ "$link" == *"#"* ]] && ! grep -q "id=\"${link#*#}\"" "$file"; then
    echo "BROKEN ANCHOR: $link" >&2
    errors=$(( errors + 1 ))
  fi
done <<< "$links"

if [[ $errors -gt 0 ]]; then
  echo "Smoke test FAILED: $errors error(s)" >&2
  exit 1
fi

echo "Smoke test passed — $((${#PAGES[@]})) pages and ${nlinks} internal links verified"
