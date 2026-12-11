#!/usr/bin/env bash
#
# apiguard.sh — check that dx-common-go's public API shows no third-party type
# except the escape hatches named in api-escape-hatches.txt.
#
# WHY
#
# The SDK promises that a service sees only the standard library and SDK types
# (principle 2), so a library can be replaced inside the SDK without touching
# any service. A pgx, Redis or Prometheus type in one exported signature breaks
# that for every caller, and a reviewer reading a diff rarely notices: the
# type arrives as a parameter of an otherwise ordinary function. apiguard
# reads the type-checked API, so it notices every one.
#
# The allow list only shrinks: an entry that matches nothing fails the check,
# so an exception cannot outlive the code it excused.
#
# USAGE
#   scripts/apiguard.sh              # check ./platform/...
#   scripts/apiguard.sh -list        # print every finding and its class
#   scripts/apiguard.sh ./platform/http/...
#
# Exits 0 when every foreign type is listed, 1 otherwise.

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT

# Built from the vet module (its own go.mod), so the analysis toolchain never
# enters the SDK module's dependency graph. GOWORK=off: a developer's go.work
# must not change what is built or what the API is.
(cd "$ROOT/vet" && GOWORK=off go build -o "$bin/apiguard" ./cmd/apiguard)

cd "$ROOT"
GOWORK=off "$bin/apiguard" -allow api-escape-hatches.txt "$@"
