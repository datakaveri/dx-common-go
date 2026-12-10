#!/usr/bin/env bash
#
# fleet-check.sh — build (and optionally test) every service that consumes this
# library, against the working tree.
#
# WHY THIS EXISTS
#
# Every service commits `replace github.com/datakaveri/dx-common-go => ../dx-common-go`,
# so HEAD of this library is what ~24 modules compile against simultaneously.
# That makes a breaking change here a fleet-wide breakage at the same commit —
# and there is no version skew to hide behind and no external consumer owed a
# deprecation window.
#
# The flip side is that the blast radius is fully knowable before merge. This
# script turns "a breaking change breaks 20 builds" from a hazard discovered in
# someone else's CI into a pre-merge check.
#
# It has already earned its keep: on its first run it found 15 repos that could
# not build because a dependency bump had been pushed here without running
# `go mod tidy` in the dependents.
#
# USAGE
#   scripts/fleet-check.sh              # build only (fast; the usual gate)
#   scripts/fleet-check.sh --test       # build + go test ./...
#   scripts/fleet-check.sh --tidy       # run `go mod tidy` first (after dep bumps)
#   scripts/fleet-check.sh --lint       # report: how far each service is from the
#                                       # enforcement kit (golangci + dxvet); no gate
#   FLEET_ROOT=/path scripts/fleet-check.sh
#
# Exits non-zero if any module fails, printing every failure rather than
# stopping at the first — one run should tell you the whole blast radius.
#
# --lint is a measurement, not a gate: it exits non-zero only when a tool
# cannot run on a service. It lints each service with the BARE kit (no
# ratchet), so a service that adopted the kit shows its ratchet as findings
# too: the number is the distance to "no exceptions". Each service is
# compiled against THIS working tree through a throwaway go.work, so stale
# go.mod files in the fleet do not hide it, and no service repo is touched.
# Needs golangci-lint v2.15+ and jq. Per-service JSON lands in $LINT_OUT
# (default: a temp dir, printed at the end).

set -uo pipefail

FLEET_ROOT="${FLEET_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"

SDK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

RUN_TESTS=0
RUN_TIDY=0
RUN_LINT=0
for arg in "$@"; do
  case "$arg" in
    --test) RUN_TESTS=1 ;;
    --tidy) RUN_TIDY=1 ;;
    --lint) RUN_LINT=1 ;;
    -h|--help) sed -n '2,45p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) echo "unknown flag: $arg" >&2; exit 2 ;;
  esac
done

# Excluded from the fleet:
#   dx-common-go      — this library; its own CI covers it
#   files-connect-go  — debris: a 2-file stub (go.mod + main.go), no .git, absent
#                       from scripts/clone-repos.sh, importing a package removed
#                       in the postgres reorg. Superseded by dx-files-connect-api-go.
is_excluded() {
  case "$1" in
    dx-common-go|files-connect-go) return 0 ;;
    *) return 1 ;;
  esac
}

# lint_report prints, per service, the findings of the enforcement kit: the
# kit's own rules (depguard lists, sloglint, forbidigo) one by one, the other
# linters as one number, and the dxvet analyzers.
lint_report() {
  local out="${LINT_OUT:-$(mktemp -d)}"
  mkdir -p "$out"
  command -v golangci-lint >/dev/null || { echo "golangci-lint not found" >&2; exit 2; }
  command -v jq >/dev/null || { echo "jq not found" >&2; exit 2; }

  # The kit as shipped (empty ratchet), and dxvet built from this tree's
  # vet module, once for the whole fleet.
  cp "$SDK_DIR/internal/lintkit/golangci.yml" "$out/kit.yml"
  if ! (cd "$SDK_DIR/vet" && GOWORK=off go build -o "$out/dxvet" ./cmd/dxvet); then
    echo "dxvet does not build" >&2; exit 1
  fi

  printf '\033[1mfleet-check --lint\033[0m  root=%s  sdk=%s\n\n' "$FLEET_ROOT" "$SDK_DIR"
  local broken=()
  for dir in "$FLEET_ROOT"/*/; do
    local name; name="$(basename "$dir")"
    [ -f "$dir/go.mod" ] || continue
    is_excluded "$name" && continue
    local w="$out/$name"; mkdir -p "$w"
    # The workspace's go line must be at least every member's; the local
    # toolchain's version covers them all.
    cat > "$w/go.work" <<W
go $(go env GOVERSION | sed 's/^go//; s/-.*//')

use ${dir%/}

replace github.com/datakaveri/dx-common-go => $SDK_DIR
replace github.com/datakaveri/dx-common-go/apis => $SDK_DIR/apis
W
    # golangci-lint exits 1 when it finds issues; only a missing or broken
    # report means the run failed.
    (cd "$dir" && GOWORK="$w/go.work" golangci-lint run --config "$out/kit.yml" \
      --output.json.path "$w/lint.json" --output.text.path /dev/null ./...) >"$w/lint.log" 2>&1
    (cd "$dir" && GOWORK="$w/go.work" "$out/dxvet" -json ./...) >"$w/dxvet.json" 2>"$w/dxvet.log"
    if ! jq -e '.Issues' "$w/lint.json" >/dev/null 2>&1 || ! jq -e 'type == "object"' "$w/dxvet.json" >/dev/null 2>&1; then
      printf '  %-28s \033[31mTOOL FAILED\033[0m  (see %s)\n' "$name" "$w"
      broken+=("$name"); continue
    fi
    local kit other vet
    # depguard findings are counted per list ("one-way-to-sql"); the list
    # name is in the message.
    kit=$(jq -r '[.Issues[] | select(.FromLinter=="depguard" or .FromLinter=="sloglint" or .FromLinter=="forbidigo")
                 | if .FromLinter=="depguard" then (.Text | capture("list .(?<l>[^'"'"']+).").l) else .FromLinter end]
                 | group_by(.) | map("\(.[0])=\(length)") | join(" ")' "$w/lint.json")
    other=$(jq '[.Issues[] | select(.FromLinter!="depguard" and .FromLinter!="sloglint" and .FromLinter!="forbidigo")] | length' "$w/lint.json")
    # dxvet -json reports a package twice when it has tests (the package, and
    # the package compiled with its tests), so count distinct positions.
    vet=$(jq -r '[.[] | to_entries[] | select(.value|type=="array") | .key as $a | .value[] | {a: $a, p: .posn}]
                 | unique | group_by(.a) | map("\(.[0].a)=\(length)") | join(" ")' "$w/dxvet.json")
    printf '  %-28s kit: %-60s other: %-4s dxvet: %s\n' "$name" "${kit:-0}" "$other" "${vet:-0}"
  done
  echo
  echo "per-service JSON: $out"
  [ ${#broken[@]} -eq 0 ] || { printf '\033[31mtools failed on: %s\033[0m\n' "${broken[*]}"; exit 1; }
  exit 0
}

[ "$RUN_LINT" -eq 1 ] && lint_report

printf '\033[1mfleet-check\033[0m  root=%s  tests=%s  tidy=%s\n\n' \
  "$FLEET_ROOT" "$RUN_TESTS" "$RUN_TIDY"

failed=()
checked=0

for dir in "$FLEET_ROOT"/*/; do
  name="$(basename "$dir")"
  [ -f "$dir/go.mod" ] || continue
  is_excluded "$name" && continue

  checked=$((checked + 1))
  printf '  %-30s ' "$name"

  if [ "$RUN_TIDY" -eq 1 ]; then
    if ! out=$(cd "$dir" && go mod tidy 2>&1); then
      printf '\033[31mTIDY FAILED\033[0m\n%s\n' "$out"
      failed+=("$name (tidy)")
      continue
    fi
  fi

  if ! out=$(cd "$dir" && go build ./... 2>&1); then
    printf '\033[31mBUILD FAILED\033[0m\n%s\n' "$out"
    failed+=("$name (build)")
    continue
  fi

  if [ "$RUN_TESTS" -eq 1 ]; then
    if ! out=$(cd "$dir" && go test ./... 2>&1); then
      printf '\033[31mTESTS FAILED\033[0m\n%s\n' "$(echo "$out" | grep -E '^(---|FAIL|\s+.*\.go:)' | head -30)"
      failed+=("$name (test)")
      continue
    fi
  fi

  printf '\033[32mok\033[0m\n'
done

echo
if [ ${#failed[@]} -eq 0 ]; then
  printf '\033[32m✓ %d modules green\033[0m\n' "$checked"
  exit 0
fi

printf '\033[31m✗ %d of %d modules failed:\033[0m\n' "${#failed[@]}" "$checked"
printf '    %s\n' "${failed[@]}"
echo
echo "If these are 'updates to go.mod needed', a dependency changed in this"
echo "library and the dependents are stale — re-run with --tidy, then commit"
echo "the go.mod/go.sum changes in each affected repo."
exit 1
