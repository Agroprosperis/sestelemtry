#!/usr/bin/env bash
# compare.sh — do two builds of the edge decide the same on a day of real
# telemetry (docs/reports/edge_refactoring_plan_2026-11.md, stage 0.6)?
#
#   scripts/edge_replay/compare.sh OLD_REF NEW_REF DAY.csv [MANIFEST.json ...]
#   make edge-replay-compare OLD=origin/main NEW=HEAD DAY=… MANIFESTS="…"
#
# Builds cmd/edge of both commits outside the repository and runs each
# with -replay over DAY.csv: once without a manifest, then once with each
# MANIFEST.json. The decisions must be the same byte for byte; the first
# lines that differ are printed and the script fails.
#
# DAY.csv is a wide export of the IoT2050's ticks (ts, then a column per
# metric_key) and stays outside the repository. NEW_REF may be WORKTREE:
# the working tree as it is on disk.
set -euo pipefail

if [[ $# -lt 3 ]]; then
  sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
  exit 2
fi
old_ref=$1 new_ref=$2 day=$3
shift 3
manifests=("$@")

root=$(git rev-parse --show-toplevel)
config="$root/scripts/edge_replay/ze.replay.yaml"
[[ -f $day ]] || { echo "no such file: $day" >&2; exit 2; }
for m in "${manifests[@]}"; do
  [[ -f $m ]] || { echo "no such file: $m" >&2; exit 2; }
done

tmp=$(mktemp -d "${TMPDIR:-/tmp}/edge-replay.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

# build REF NAME: cmd/edge of REF (or the working tree) into $tmp/NAME.
build() {
  local ref=$1 name=$2 src="$tmp/src-$2"
  mkdir -p "$src"
  if [[ $ref == WORKTREE ]]; then
    (cd "$root" && git ls-files -z -co --exclude-standard -- go.mod go.sum cmd internal registers) |
      (cd "$root" && xargs -0 tar -cf -) | tar -x -C "$src"
  else
    git -C "$root" archive --format=tar "$ref" -- go.mod go.sum cmd internal registers | tar -x -C "$src"
  fi
  (cd "$src" && GOWORK=off CGO_ENABLED=0 go build -o "$tmp/$name" ./cmd/edge)
  echo "built $name: $ref ($(cd "$root" && git rev-parse --short "${ref/WORKTREE/HEAD}" 2>/dev/null || echo "?")$([[ $ref == WORKTREE ]] && echo ", working tree"))"
}

build "$old_ref" old
build "$new_ref" new

runs=("")
runs+=("${manifests[@]}")
failed=0
for i in "${!runs[@]}"; do
  m=${runs[$i]}
  label=${m:+$(basename "$m")}
  label=${label:-no manifest}
  for b in old new; do
    args=(-config "$config" -replay "$day" -replay-out "$tmp/$b-$i.csv")
    [[ -n $m ]] && args+=(-replay-manifest "$m")
    "$tmp/$b" "${args[@]}" > "$tmp/$b-$i.log"
  done
  rows=$(($(wc -l < "$tmp/new-$i.csv") - 1))
  # The reasons the engine gave, as the new build counted them.
  reasons=$(grep -o '"reasons":"[^"]*"' "$tmp/new-$i.log" | sed 's/"reasons":"//; s/"$//')
  if cmp -s "$tmp/old-$i.csv" "$tmp/new-$i.csv"; then
    echo "same      $label: $rows decisions — $reasons"
  else
    failed=1
    echo "DIFFERENT $label: $rows decisions — first differences (< old, > new):"
    diff "$tmp/old-$i.csv" "$tmp/new-$i.csv" | head -20 || true
  fi
done
exit $failed
