# Contributor & Coding Agent Guide — `dx-common-go`

Read this file before editing any code in `dx-common-go`. `CLAUDE.md` and `GEMINI.md` are symbolic links to this file so every coding agent and human
contributor follows the same architectural contract.

## 1. Purpose and audiences

`dx-common-go` is the single shared platform Software Development Kit (**SDK**) for:

1. **Every Data Exchange (DX) Go microservice** (`dx-*-go` under `datakaveri`).
2. **Any other Go platform or standalone production JSON API** that wants structured logging, PostgreSQL, HTTP routing, configuration, health/metrics,
   and graceful shutdown without carrying DX-specific conventions or unused infrastructure drivers.

Reference docs (architecture, profiles, principles, and roadmap):
- https://datakaveri.github.io/dx-common-go-docs/next/architecture
- https://datakaveri.github.io/dx-common-go-docs/next/profiles
- https://datakaveri.github.io/dx-common-go-docs/next/principles

## 2. Non-negotiable architectural guardrails

Do not compromise these rules for convenience or speed:

1. **One standard way per concern.** Never add a second logger, second router, second config loader, or second error helper. Never re-introduce deleted
   legacy top-level packages (`auditing/`, `auth/`, `errors/`, `logging/`, `messaging/`, etc.), `github.com/gin-gonic/gin`, or `go.uber.org/zap`.
2. **Sealed public API (`platform/`).** Third-party library types and `/internal/` types must **never** appear in exported `platform/` function
   signatures, struct fields, or interfaces unless explicitly listed in `api-escape-hatches.txt`. Every change must pass `scripts/apiguard.sh` without
   casually expanding `api-escape-hatches.txt`.
3. **Lean core `go.mod` — heavy drivers live in nested modules.** The root module (`github.com/datakaveri/dx-common-go`) owns core mechanisms plus
   PostgreSQL (`pgx` + `golang-migrate`). Heavy vendor dependencies belong strictly in their own opt-in Go modules:
   - `drivers/s3` (AWS S3 / MinIO)
   - `drivers/elastic` (Elasticsearch)
   - `drivers/amqp` (RabbitMQ / AMQP)
   - `drivers/redis` (Redis)
   - `dxtest` & `dxtest/integration` (Testcontainers and integration harnesses)
   - `apis` (shared gRPC protobuf contracts)
   - `platform/profile/dxappid` (AppID revocation & verification)
   - `vet` (`dxvet` static analyzers)
   Never pull AWS SDK, Elasticsearch, `amqp091-go`, `go-redis`, or Testcontainers into root `go.mod` or `examples/quickstart/go.mod`.
4. **Core mechanisms vs Profiles.** Core `platform/` packages must stay platform-agnostic. DX-specific response envelopes, `urn:dx` error URNs,
   Keycloak/gateway login rules, and DX header conventions belong in `platform/profile/` (`profile.DX()`, `dxaccess`, `dxappid`), leaving
   `profile.Plain()` and external custom profiles clean.
5. **Respect package layers (L0–L3) and depguard rules.** `.golangci.yml` enforces layering and driver containment in CI. Lower layers must never
   import higher layers, and drivers register through `platform/stack` or opener hooks rather than leaking vendor packages into `platform/`.
6. **Logging is `log/slog`.** `*slog.Logger` is the only logging API; never introduce a custom logger wrapper interface. Use context-aware methods
   (`InfoContext`, `WarnContext`, `ErrorContext`) and `platform/observability/log.Err(err)` so request/user correlation and secret redaction stay intact.
7. **Managed connections and lifecycles.** Every outbound or infrastructure client owned by the SDK must configure explicit timeouts, pooling,
   optional background reconnection where appropriate, and ordered graceful shutdown via `platform/bootstrap`.
8. **Preserve wire contracts ("same in, same out").** Do not break existing HTTP status codes, headers, JSON response/error shapes, gRPC descriptors,
   AMQP payloads, config keys, or SQL schemas relied on by services. Prove equivalence with parity tests before refactoring behaviour; any intentional
   public API change must be documented in `CHANGELOG.md` (enforced by CI `apidiff`).

## 3. Repository layout

| Directory | Role |
|---|---|
| `platform/` | Public SDK API (`bootstrap`, `config`, `http`, `database`, `events`, `cache`, `storage`, `search`, `security`, `authz`, `audit`, `email`, `grpc`, `observability`, `profile`, `stack`, …) |
| `internal/` | Unexported implementations and the shared service lint kit (`internal/lintkit/golangci.yml`) |
| `drivers/{s3,elastic,amqp,redis}/` | Opt-in nested Go modules implementing `platform/` driver interfaces |
| `apis/` | Standalone Go module for shared gRPC protobuf contracts |
| `dxtest/` & `dxtest/integration/` | Standalone test/container helper modules (never pulled into production binaries) |
| `vet/` & `cmd/dx/` | `dx` CLI (`dx vet`, `dx lint config`, `dx stack`) and static analyzers |
| `examples/` & `examples/quickstart/` | Reference services verified in CI to prove the public API and lean dependency graph |

## 4. Coding standards

- Favor plain, readable, idiomatic Go over clever abstractions; keep functions focused and easy to review line by line.
- Put godoc comments on every exported type, function, method, and constant, plus a package doc comment on every package.
- Write comments that explain **why** (constraints, wire contracts kept, trade-offs), not what the next line mechanically does.
- Name tests after the behaviour they prove (`TestAddRecordCopiesCallerAndPublishesAfterPrimary`, not `TestAddRecord2`).
- Keep commits scoped to one concern with commit messages explaining *why*.
- Never commit secrets, real credentials, tokens, or DSNs with passwords (use test placeholders or ephemeral local fixtures).

## 5. Mandatory checks before committing or opening a PR

Run these locally with `GOWORK=off` (every job below also runs in `.github/workflows/ci.yml`):

```bash
# Core module
GOWORK=off go build ./...
GOWORK=off go vet ./...
GOWORK=off go test -race -count=1 ./...
GOWORK=off golangci-lint run ./...
scripts/apiguard.sh

# Reference examples & enforcement kit
(cd examples && GOWORK=off go build -o /dev/null ./... && GOWORK=off go vet ./...)
(cd examples/quickstart && GOWORK=off go test -race -count=1 ./...)

# Any nested module you touched (drivers/{amqp,redis,s3,elastic}, apis, vet, dxtest, dxtest/integration, platform/profile/dxappid)
(cd drivers/amqp && GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test -race -count=1 ./...)
```

If you changed any exported symbol in `platform/`, update `CHANGELOG.md` under `## [Unreleased]` with what changed and what services (if anything)
need to do.
