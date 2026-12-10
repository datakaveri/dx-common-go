#!/usr/bin/env bash
#
# apidiff.sh — report every change to dx-common-go's public API between a
# base and the working tree (ADR-0002: "apidiff in CI reports every public API
# change").
#
# WHY
#
# Before v1.0.0 a minor release may break the API, but its CHANGELOG entry must
# say what a service has to do. That promise is only as good as the list of
# what changed, and a reviewer reading a diff misses an exported field turned
# into a method, or a function moved between packages. apidiff compares the
# type-checked API of every public package, so the list is complete.
#
# Compared against the merge base with BASE, not BASE's tip, so changes that
# landed on the base branch after this branch forked are not reported as this
# branch's.
#
# USAGE
#   scripts/apidiff.sh [BASE]            # BASE defaults to origin/dev-next
#   APIDIFF=/path/to/apidiff scripts/apidiff.sh origin/dev
#
# Prints the report. Exits 0 when the API is unchanged or only grew
# (compatible), 3 when there are incompatible changes, 1 on a tool failure.
# Internal packages are not part of the API and are not compared. The nested
# modules (apis/, examples/, vet/) are not part of this module.
#
# apidiff: go install golang.org/x/exp/cmd/apidiff@v0.0.0-20261206190424-7640f1e0f9bf

set -uo pipefail

BASE="${1:-origin/dev-next}"
APIDIFF="${APIDIFF:-apidiff}"
MODULE=github.com/datakaveri/dx-common-go
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

command -v "$APIDIFF" >/dev/null || { echo "apidiff not found (see the header of this script)" >&2; exit 1; }

base_sha=$(git -C "$ROOT" merge-base HEAD "$BASE") || { echo "no merge base with $BASE" >&2; exit 1; }
tmp=$(mktemp -d)
cleanup() {
  git -C "$ROOT" worktree remove --force "$tmp/base" >/dev/null 2>&1
  rm -rf "$tmp"
}
trap cleanup EXIT

# The base is checked out as a detached worktree, so the working tree being
# compared is never touched.
git -C "$ROOT" worktree add --detach "$tmp/base" "$base_sha" >/dev/null 2>&1 \
  || { echo "cannot check out $base_sha" >&2; exit 1; }

# -w must run in the module's own directory, or apidiff reads the module
# cache instead (see apidiff -h). GOWORK=off: a developer's go.work must not
# change what the module's API is.
if ! (cd "$tmp/base" && GOWORK=off "$APIDIFF" -m -w "$tmp/base.api" "$MODULE"); then
  echo "apidiff could not read the base API ($base_sha)" >&2; exit 1
fi
if ! report=$(cd "$ROOT" && GOWORK=off "$APIDIFF" -m "$tmp/base.api" "$MODULE"); then
  echo "apidiff could not read the working tree's API" >&2; exit 1
fi

echo "Public API of $MODULE: $(git -C "$ROOT" rev-parse --short "$base_sha") (merge base with $BASE) -> working tree"
echo
if [ -z "$report" ]; then
  echo "No changes."
  exit 0
fi
echo "$report"
# apidiff prints an "Incompatible changes:" section only when there are some.
if grep -q '^Incompatible changes:' <<<"$report"; then
  exit 3
fi
exit 0
