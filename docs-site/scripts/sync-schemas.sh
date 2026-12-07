#!/usr/bin/env bash
# Copies the published JSON Schemas (../schemas/v1) into the site's public
# directory so that they are served under /schemas/v1/. The copies are
# untracked (see .gitignore): schemas/v1 stays the only source of truth.
# The script removes nothing; a stale file in the destination is found by the
# smoke test, which compares the file sets. SCHEMA_DEST overrides the target
# (used by the docs test).
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
src="$here/../../schemas/v1"
dest="${SCHEMA_DEST:-$here/../public/schemas/v1}"

shopt -s nullglob
files=("$src"/*.schema.json)
if [[ ${#files[@]} -eq 0 ]]; then
  echo "sync-schemas: no schemas found in $src" >&2
  exit 1
fi

mkdir -p "$dest"
for f in "${files[@]}"; do
  cp "$f" "$dest/$(basename "$f")"
done
echo "sync-schemas: ${#files[@]} schemas copied to $dest"
