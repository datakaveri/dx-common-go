## What & Why

<!-- Explain the problem being solved and why this belongs in dx-common-go (and which layer: platform/, drivers/*, apis/, or internal/). -->

## Type of change

- [ ] Bug fix (non-breaking, preserves existing wire contracts)
- [ ] New capability in `platform/` or `drivers/*`
- [ ] Breaking public API change (requires `CHANGELOG.md` entry + migration note)
- [ ] Docs / tests / CI only

## SDK Guardrails Checklist

Before requesting review, confirm all applicable items (full rules in `AGENTS.md` and https://datakaveri.github.io/dx-common-go-docs/next/architecture):

- [ ] **Public API stays sealed:** No third-party or `/internal/` types exposed in `platform/` signatures; `scripts/apiguard.sh` passes without casually adding new entries to `api-escape-hatches.txt`.
- [ ] **Core `go.mod` stays lean:** Heavy vendor SDKs (AWS/S3, Elasticsearch, RabbitMQ/AMQP, Redis, Testcontainers, Gin, Zap) are **not** added to the root `go.mod` — heavy drivers belong in `drivers/*` nested modules.
- [ ] **One standard way & clean layering:** Uses `log/slog` for logging, respects L0–L3 package layers, and does not re-introduce legacy top-level packages or duplicate helpers.
- [ ] **Platform-agnostic core:** DX-specific conventions (`urn:dx`, DX envelopes, Keycloak/gateway rules) live under `platform/profile/` (or `dxappid`), not hardcoded inside core `platform/` mechanisms.
- [ ] **Wire contracts preserved:** Existing HTTP/gRPC/AMQP/SQL payloads, status codes, error shapes, and config keys are unchanged (or verified by parity tests + documented in `CHANGELOG.md`).
- [ ] **Docs & changelog updated:** Exported symbols have godoc; public API changes or behaviour shifts are noted in `CHANGELOG.md`.

## Verification run locally

```bash
GOWORK=off go build ./...
GOWORK=off go vet ./...
GOWORK=off go test -race -count=1 ./...
golangci-lint run ./...
scripts/apiguard.sh
# If you touched a nested module (drivers/*, apis, vet, dxtest, dxtest/integration, examples/quickstart):
# (cd <module-dir> && GOWORK=off go test -race ./...)
```

- [ ] All checks above passed locally (include any relevant test output or notes below).
