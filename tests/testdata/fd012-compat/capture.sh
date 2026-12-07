#!/usr/bin/env bash
# capture.sh produces the static goldens of the v0.8 compatibility test.
#
#   GO_BIN=<go 1.25.14 binary> capture.sh <parent-dir>
#
# It (1) checks that tag v0.8.0 resolves to the recorded commit, (2) adds a
# temporary git worktree of the tag under a fresh mktemp directory below
# <parent-dir> (outside the repository), (3) builds the v0.8.0 binary there with
# Go 1.25.14, CGO_ENABLED=0 and the version ldflag, (4) copies the fixture to
# temporary directories with separate HOME, XDG_CONFIG_HOME, XDG_DATA_HOME and
# XDG_CACHE_HOME, runs the commands of commands.txt and the MCP sessions of
# mcp/*.jsonl in both modes, and records stdout, stderr and the exit code under
# golden/. For every attempted write on the copy with a paired FD it records
# whether the digest (path, mode, SHA-256) of the whole tree changed. The script
# never deletes anything; the temporary worktree is removed afterwards by the
# operator with `git worktree remove <tmp>/wt`.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../../.." && pwd)"
go_bin="${GO_BIN:?set GO_BIN to the Go 1.25.14 binary}"
parent="${1:?usage: capture.sh <parent-dir>}"
want_commit=35723b70cdc5e14d401faf09ce2b8f393fca92a2

got_commit="$(git -C "$repo" rev-parse 'v0.8.0^{commit}')"
if [ "$got_commit" != "$want_commit" ]; then
  echo "tag v0.8.0 resolves to $got_commit, expected $want_commit" >&2
  exit 1
fi
unset GOROOT
go_version="$("$go_bin" version)"
case "$go_version" in
  "go version go1.25.14 "*) ;;
  *) echo "need Go 1.25.14, got: $go_version" >&2; exit 1 ;;
esac

tmp="$(mktemp -d "$parent/fd012-compat.XXXXXX")"
tmp="$(cd "$tmp" && pwd -P)"
git -C "$repo" worktree add "$tmp/wt" v0.8.0 >&2
bin="$tmp/forgia-v0.8.0"
(cd "$tmp/wt" && GOTOOLCHAIN=local CGO_ENABLED=0 "$go_bin" build -trimpath \
  -ldflags "-X github.com/forgia-labs/forgia/cmd/forgia/cmd.Version=v0.8.0" -o "$bin" ./cmd/forgia)
bin_sha="$(shasum -a 256 "$bin" | cut -d' ' -f1)"

out="$here/golden"
mkdir -p "$out"
home="$tmp/home"; mkdir -p "$home/config" "$home/data" "$home/cache"

tree_digest() {
  # .forgia/.authoring.lock is the store's lock file, created by the first
  # lock-taking call even when it refuses; it is not an authored document.
  (cd "$1" && LC_ALL=C find . -print | LC_ALL=C sort | grep -v -x './.forgia/.authoring.lock' | while IFS= read -r p; do
    mode="$(stat -c %a "$p" 2>/dev/null || stat -f %Lp "$p")"
    if [ -f "$p" ]; then sum="$(shasum -a 256 "$p" | cut -d' ' -f1)"; else sum="-"; fi
    printf '%s %s %s\n' "$p" "$mode" "$sum"
  done) | shasum -a 256 | cut -d' ' -f1
}

copy_fixture() { # dir [paired]
  mkdir -p "$1"
  cp -R "$here/v08/." "$1/"
  if [ "${2:-}" = paired ]; then cp -R "$here/paired/." "$1/"; fi
}

normalize() { # physical-dir
  sed -E -e "s#$1#{{DIR}}#g" -e 's#^[0-9]{4}/[0-9]{2}/[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2} ##'
}

# run <dir> <name> <stdin-file|-> args...
run() {
  local dir="$1" name="$2" stdin="$3"; shift 3
  local code=0
  if [ "$stdin" = "-" ]; then stdin=/dev/null; fi
  (cd "$dir" && env -i HOME="$home" XDG_CONFIG_HOME="$home/config" XDG_DATA_HOME="$home/data" \
    XDG_CACHE_HOME="$home/cache" PATH=/usr/bin:/bin PWD="$dir" "$bin" "$@" <"$stdin" \
    >"$tmp/o" 2>"$tmp/e") || code=$?
  normalize "$dir" <"$tmp/o" >"$out/$name.stdout"
  normalize "$dir" <"$tmp/e" >"$out/$name.stderr"
  echo "$code" >"$out/$name.exit"
}

handshake='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"compat","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}'

session_input() { # request-file -> path of the full input
  { echo "$handshake"; cat "$1"; } >"$tmp/in"
  echo "$tmp/in"
}

# 1. Reads on a pristine copy; the digest must not change.
d1="$tmp/fixture"; copy_fixture "$d1"; d1="$(cd "$d1" && pwd -P)"
before="$(tree_digest "$d1")"
while IFS=$'\t' read -r name args; do
  case "$name" in ''|'#'*) continue ;; esac
  # shellcheck disable=SC2086
  run "$d1" "cli-$name" - $args
done <"$here/commands.txt"
run "$d1" "mcp-ordinary" "$(session_input "$here/mcp/ordinary.jsonl")" mcp serve
run "$d1" "mcp-authoring" "$(session_input "$here/mcp/authoring.jsonl")" mcp serve --authoring --project-root "$d1"
after="$(tree_digest "$d1")"
if [ "$before" = "$after" ]; then echo unchanged >"$out/reads.digest"; else echo CHANGED >"$out/reads.digest"; fi

# 2. One attempted write per legacy mutating tool on a copy with a paired FD.
for mode in ordinary authoring; do
  n=0
  while IFS= read -r line; do
    n=$((n + 1))
    d2="$tmp/paired-$mode-$n"; copy_fixture "$d2" paired; d2="$(cd "$d2" && pwd -P)"
    before="$(tree_digest "$d2")"
    printf '%s\n' "$line" >"$tmp/req"
    if [ "$mode" = ordinary ]; then
      run "$d2" "refuse-$mode-$n" "$(session_input "$tmp/req")" mcp serve
    else
      run "$d2" "refuse-$mode-$n" "$(session_input "$tmp/req")" mcp serve --authoring --project-root "$d2"
    fi
    after="$(tree_digest "$d2")"
    if [ "$before" = "$after" ]; then echo unchanged >"$out/refuse-$mode-$n.digest"; else echo CHANGED >"$out/refuse-$mode-$n.digest"; fi
  done <"$here/mcp/refuse-$mode.jsonl"
done

{
  echo "commit: $got_commit"
  echo "go: $go_version"
  echo "binary_sha256: $bin_sha"
  echo "command: GOTOOLCHAIN=local CGO_ENABLED=0 go build -trimpath -ldflags \"-X github.com/forgia-labs/forgia/cmd/forgia/cmd.Version=v0.8.0\" ./cmd/forgia"
} >"$out/PROVENANCE.txt"

echo "goldens written to $out" >&2
echo "remove the temporary worktree with: git -C $repo worktree remove $tmp/wt" >&2
