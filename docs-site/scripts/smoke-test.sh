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
  "docs/getting-started/paired-features/index.html"
  "docs/getting-started/migrate-0-9/index.html"
  "docs/getting-started/from-intent-to-contract/index.html"
  "docs/getting-started/bmad-workflow/index.html"
  "docs/cli/contract/index.html"
  "docs/cli/lifecycle/index.html"
  "docs/cli/attempt/index.html"
  "docs/cli/finalize/index.html"
  "docs/cli/archive/index.html"
  "docs/mcp/paired-tools/index.html"
  "docs/mcp/schemas/index.html"
  "docs/examples/paired-contract/index.html"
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

# Published schemas: the generated output must hold exactly the files of
# ../schemas/v1, byte for byte, and each file must be valid JSON whose $id
# ends with its own published path.
SCHEMA_SRC="../schemas/v1"
SCHEMA_OUT="$OUTPUT_DIR/schemas/v1"
nschemas=0
shopt -s nullglob
src_files=("$SCHEMA_SRC"/*.schema.json)
out_files=("$SCHEMA_OUT"/*)
if [[ ${#src_files[@]} -eq 0 ]]; then
  echo "SCHEMAS: no source schemas in $SCHEMA_SRC" >&2
  errors=$(( errors + 1 ))
fi
if [[ ${#src_files[@]} -ne ${#out_files[@]} ]]; then
  echo "SCHEMAS: ${#out_files[@]} published file(s), ${#src_files[@]} in $SCHEMA_SRC" >&2
  errors=$(( errors + 1 ))
fi
for f in "${src_files[@]}"; do
  name="$(basename "$f")"
  nschemas=$(( nschemas + 1 ))
  if [[ ! -f "$SCHEMA_OUT/$name" ]]; then
    echo "SCHEMAS: missing $SCHEMA_OUT/$name" >&2
    errors=$(( errors + 1 ))
  elif ! cmp -s "$f" "$SCHEMA_OUT/$name"; then
    echo "SCHEMAS: $name differs from $SCHEMA_SRC/$name" >&2
    errors=$(( errors + 1 ))
  fi
done
for f in "${out_files[@]}"; do
  name="$(basename "$f")"
  if [[ ! -f "$SCHEMA_SRC/$name" ]]; then
    echo "SCHEMAS: unexpected published file $name" >&2
    errors=$(( errors + 1 ))
  fi
  id="$(node -e "const s=JSON.parse(require(\"fs\").readFileSync(process.argv[1],\"utf8\"));process.stdout.write(String(s.\$id||\"\"))" "$f" 2>/dev/null || true)"
  if [[ "$id" != *"/schemas/v1/$name" ]]; then
    echo "SCHEMAS: $name is not valid JSON or its \$id (\"$id\") does not end in /schemas/v1/$name" >&2
    errors=$(( errors + 1 ))
  fi
done

if [[ $errors -gt 0 ]]; then
  echo "Smoke test FAILED: $errors error(s)" >&2
  exit 1
fi

echo "Smoke test passed — $((${#PAGES[@]})) pages, ${nlinks} internal links and ${nschemas} schemas verified"
