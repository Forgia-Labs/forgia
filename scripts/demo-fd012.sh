#!/usr/bin/env bash
# Scripted demonstration of the paired-contract, records and archive path
# (FD-012 acceptance 1) on a built forgia binary: contracts, rejected edits,
# attempts, finalization, an archive with releases, reads from new server
# processes, a repack and an interrupted pack with recovery. No network, no model.
#
# usage: scripts/demo-fd012.sh <forgia-binary> <output-dir>
#
# The output directory receives demo-fd012.log (the full test log) and
# demo-fd012-transcript.txt (the normalized transcript). The exit code is the
# exit code of the test. The script creates files only in <output-dir> and
# removes nothing.
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 <forgia-binary> <output-dir>" >&2
  exit 2
fi

bin="$1"
out="$2"

if [[ ! -f "$bin" || ! -x "$bin" ]]; then
  echo "demo-fd012: $bin is not an executable file" >&2
  exit 2
fi
mkdir -p "$out"
bin="$(cd "$(dirname "$bin")" && pwd)/$(basename "$bin")"
out="$(cd "$out" && pwd)"

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

echo "demo-fd012: binary $bin"
echo "demo-fd012: $("$bin" version)"

set +e
FORGIA_DEMO_BIN="$bin" FORGIA_DEMO_OUT="$out" \
  go test ./tests -run '^TestFD012Demo$' -v -count=1 -timeout 10m >"$out/demo-fd012.log" 2>&1
rc=$?
set -e

tail -n 5 "$out/demo-fd012.log"
echo "demo-fd012: test exit code $rc (log: $out/demo-fd012.log)"
exit "$rc"
