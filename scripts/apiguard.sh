#!/usr/bin/env bash
#
# apiguard.sh — check that dx-common-go's public API (core + driver modules)
# shows no third-party type except the escape hatches named in
# api-escape-hatches.txt.
#
# USAGE
#   scripts/apiguard.sh              # check core ./platform/... and all drivers/*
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

if [[ $# -gt 0 ]]; then
    cd "$ROOT"
    GOWORK=off "$bin/apiguard" -allow api-escape-hatches.txt "$@"
    exit 0
fi

cd "$ROOT"
GOWORK=off "$bin/apiguard" -allow api-escape-hatches.txt ./platform/...

for drv in drivers/s3 drivers/elastic drivers/amqp drivers/redis platform/profile/dxappid; do
    allow="$ROOT/drivers/empty-escape-hatches.txt"
    if [[ -f "$ROOT/$drv/api-escape-hatches.txt" ]]; then
        allow="$ROOT/$drv/api-escape-hatches.txt"
    fi
    (cd "$ROOT/$drv" && GOWORK=off "$bin/apiguard" -module github.com/datakaveri/dx-common-go -allow "$allow" ./...)
done
