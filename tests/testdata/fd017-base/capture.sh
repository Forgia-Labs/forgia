#!/usr/bin/env bash
# capture.sh writes the goldens of the FD-017 SDD-001 base comparisons
# (cases I-02, I-06, I-07, C-01, K-01) from the code before FD-017.
#
#   GO_BIN=<go 1.25.14 binary> capture.sh <parent-dir>
#
# It exports the base commit with `git archive` into a fresh mktemp directory
# below <parent-dir> (outside the repository), copies the three capture-capable
# test files of the current tree into the export, and runs them there with
# FORGIA_FD017_CAPTURE set, so that the base code produces every golden. The
# results are written below <tmp>/golden/{mcp,planning,tests}; the script
# prints that directory and compares it with the goldens of the current tree.
# It never writes into the repository and never deletes anything.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../../.." && pwd)"
go_bin="${GO_BIN:?set GO_BIN to the Go 1.25.14 binary}"
parent="${1:?usage: capture.sh <parent-dir>}"
base_commit=00653d29dab32c009039479f15c064e473c13971

got_commit="$(git -C "$repo" rev-parse "$base_commit^{commit}")"
if [ "$got_commit" != "$base_commit" ]; then
  echo "the base commit $base_commit is not in this repository" >&2
  exit 1
fi
go_version="$("$go_bin" version)"
case "$go_version" in
  "go version go1.25.14 "*) ;;
  *) echo "need Go 1.25.14, got: $go_version" >&2; exit 1 ;;
esac

tmp="$(mktemp -d "$parent/fd017-base.XXXXXX")"
tmp="$(cd "$tmp" && pwd -P)"
mkdir "$tmp/src" "$tmp/golden"
git -C "$repo" archive "$base_commit" | tar -x -C "$tmp/src"

cp "$repo/internal/mcp/fd017_base_test.go" "$tmp/src/internal/mcp/"
cp "$repo/internal/planning/fd017_base_test.go" "$tmp/src/internal/planning/"
cp "$repo/tests/fd017_base_test.go" "$tmp/src/tests/"

run() { # <golden subdirectory> <package> <test pattern>
  local out="$tmp/golden/$1"
  (cd "$tmp/src" && GOTOOLCHAIN=local GOFLAGS=-mod=readonly FORGIA_FD017_CAPTURE="$out" \
    "$go_bin" test -count=1 -run "$3" "$2") >&2
}
run mcp ./internal/mcp 'TestFD017AuthoringContextUnmanagedEqualsBase'
run planning ./internal/planning 'TestFD017ComposeContextUnmanagedEqualsBase'
run tests ./tests 'TestFD017Base'

echo "$tmp/golden"
status=0
diff -r "$tmp/golden/mcp" "$repo/internal/mcp/testdata/fd017-base" >&2 || status=1
diff -r "$tmp/golden/planning" "$repo/internal/planning/testdata/fd017-base" >&2 || status=1
diff -r -x capture.sh "$tmp/golden/tests" "$here" >&2 || status=1
if [ "$status" -ne 0 ]; then
  echo "the goldens of the current tree differ from the base capture" >&2
fi
exit "$status"
