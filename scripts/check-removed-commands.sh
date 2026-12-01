#!/usr/bin/env bash
# Fails if a removed command or the removed agent runtime is mentioned in the
# user-facing documentation and method files.
set -euo pipefail

cd "$(dirname "$0")/.."

paths=(README.md CLAUDE.md CONTRIBUTING.md install.sh docs-site/content modules/claude-commands)

for p in "${paths[@]}"; do
  [ -e "$p" ] || { echo "missing path: $p" >&2; exit 2; }
done

# Intentionally not scanned: docs/ (historical design documents) and
# .forgia/fd, .forgia/sdd (planning records) may mention removed features.
# grep exit status: 0 match, 1 no match, >=2 error (which must fail the gate).
rc=0
matches=$(grep -rnE 'forgia (exec|batch|watch)\b|[Oo][Pp][Ee][Nn][Hh][Aa][Nn][Dd][Ss]' "${paths[@]}") || rc=$?
if [ "$rc" -ge 2 ]; then
  echo "grep failed with status $rc" >&2
  exit "$rc"
fi
if [ "$rc" -eq 0 ]; then
  echo "removed commands or runtime referenced:" >&2
  echo "$matches"
  exit 1
fi
echo "removed-commands gate: ok"
