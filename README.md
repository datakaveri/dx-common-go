# dx-common-go

`dx-common-go` is a general-purpose Go backend Software Development Kit (SDK) with a built-in DX platform profile. It
owns cross-cutting service concerns — start-up and graceful shutdown, typed configuration, structured logging, HTTP and
gRPC edges, PostgreSQL data access, event publishing and consumption, caching, object storage, search, identity, and
authorization — so each service repository contains only its domain logic.

**Core module:** `github.com/datakaveri/dx-common-go` · **Go:** `1.26` (`go.mod`) · **Docs:** `dx-common-go-docs` (*Next-gen SDK*)

## Architecture and module layout

Application code imports the Go standard library, `dx-common-go/platform/...` ports, and only the opt-in `drivers/*`
modules it links into its profile. Third-party client libraries (`chi`, `pgx`, `amqp091-go`, `go-redis`, AWS SDK v2,
`go-elasticsearch`, `viper`, OpenTelemetry SDK) stay behind sealed SDK interfaces so drivers can evolve without
rewriting service code.

```mermaid
flowchart TB
  S["service code: domain + handlers<br/>imports stdlib + platform/ (+ opt-in drivers/*)"]
  subgraph SDK["dx-common-go"]
    L3["L3 composition: platform/bootstrap · platform/profile · drivers/*"]
    L2["L2 edges & stack: platform/http · platform/grpc · platform/stack"]
    L1["L1 capabilities: database/sql · cache · events · storage · search · authz · security · health"]
    L0["L0 kernel: errors · paging · filter · config · security/identity · security/jwt"]
  end
  S --> L3 & L2 & L1 & L0
  L3 --> L2 --> L1 --> L0
```

Layering and driver containment are enforced automatically by `depguard` in [`.golangci.yml`](.golangci.yml),
`scripts/apiguard.sh`, and `dx vet`.

| Go module | Purpose |
|---|---|
| `github.com/datakaveri/dx-common-go` | Core SDK (`platform/...`, `cmd/dx`): PostgreSQL (`pgx` + `golang-migrate`), HTTP, gRPC, OIDC/JWT, in-memory drivers, zero cloud/broker SDKs |
| `github.com/datakaveri/dx-common-go/drivers/amqp` | RabbitMQ `events.Bus` (`amqp.RabbitMQ`), service-owned queue consumer (`amqp/queue`), and `platform/audit` AMQP opener |
| `github.com/datakaveri/dx-common-go/drivers/redis` | Redis `cache.Store` (`redis.Redis`) |
| `github.com/datakaveri/dx-common-go/drivers/s3` | S3 and MinIO `storage.Store` (`s3.S3`, `s3.MinIO`) plus `s3/sts` prefix-scoped STS policies |
| `github.com/datakaveri/dx-common-go/drivers/elastic` | Elasticsearch `search.Engine` (`elastic.Elasticsearch`) and `elastic/{client,indexing,mapping,query,repository}` |
| `github.com/datakaveri/dx-common-go/apis` | Shared gRPC protobuf contracts (`apis/acl/v1`, `apis/catalogue/v1`, `apis/user/v1`, `apis/{appidpb,cataloguepb,creditspb,userpb}`) |
| `github.com/datakaveri/dx-common-go/platform/profile/dxappid` | DX `appId` token verification and delegation middleware |
| `github.com/datakaveri/dx-common-go/dxtest` | Testcontainers (`dxtest/containers`), fake Keycloak (`dxtest/keycloak`), and shared SQL fixtures (`dxtest/fixtures`) |
| `github.com/datakaveri/dx-common-go/vet` | `dxvet` static analyzers (`sqlpaging`, `ownserver`) and `apiguard` |

## Quick start

Pick [`profile.Plain()`](examples/quickstart/main.go) for a standard JSON + RFC 9457 Problem Details service, or
`profile.DX()` for a DX platform service (`{type, title, result}` envelope, `urn:dx` errors, gateway subject headers +
workload identity + Keycloak JWT):

```go
bootstrap.Run(bootstrap.Spec[Config]{
    Name:    "notes-api",
    Profile: profile.Plain(), // or profile.DX().With(amqp.RabbitMQ, redis.Redis)
    Deps: func(*Config) bootstrap.Deps {
        return bootstrap.Deps{
            Migrations: bootstrap.Migrations(migrations, "migrations", "schema_migrations_notes"),
        }
    },
    Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
        repo := dxsql.NewRepo[note](app.Database(), dxsql.WithTable[note]("notes"))
        svc := newService(repo, app.Logger)
        return httpx.NewRouter(httpx.RouterSpec{Base: "/api", App: app}, routes(svc)), nil
    },
})
```

See [`examples/quickstart`](examples/quickstart/main.go), [`examples/minimal-service`](examples/minimal-service/main.go),
and [`examples/stack-tour`](examples/stack-tour/main.go).

## Core packages

| Package | What it provides |
|---|---|
| `platform/bootstrap` | Composition root: config load, logger, OpenTelemetry, migrations, stack start-up, HTTP/gRPC serving, and ordered LIFO shutdown |
| `platform/profile`, `platform/stack` | `profile.Plain()`, `profile.DX()`, custom profiles, `stack:` YAML resolution, and `DX_BOOT_MODE=config-check` |
| `platform/config` | Typed configuration from defaults, YAML, and unprefixed environment variables; `config.Base` holds shared platform keys |
| `platform/observability/log` | Structured `log/slog` pipeline with correlation (`request_id`, `user_id`, `trace_id`), secret redaction, sampling, and `logtest` |
| `platform/observability/health`, `…/metrics` | Liveness/readiness probes and Prometheus metrics registry |
| `platform/http`, `…/style`, `…/openapi`, `…/middleware` | Typed handlers `func(ctx, Req) (Res, error)`, Plain/DX/Envelope response styles, OpenAPI 3 validation, and auth middleware |
| `platform/grpc`, `…/server`, `…/client` | Unary and streaming gRPC server/client interceptors with workload and subject identity propagation |
| `platform/database/sql`, `…/migrate` | PostgreSQL `DB`, ambient `Tx` `Manager` (`Do`, `DoRetry`, `AfterCommit`), `Repo[T]`, keyset/offset paging (`…/sql/pgx` escape hatch) |
| `platform/events`, `platform/audit`, `platform/email` | Event `Bus`, `Topic[T]`, transactional `Outbox`, audit publishing, and templated SMTP email |
| `platform/cache`, `platform/storage`, `platform/search` | Storage-neutral ports with built-in in-memory drivers for tests and local runs |
| `platform/errors`, `platform/paging`, `platform/filter` | Unified error taxonomy (with `errors.Define` custom codes), pagination, and filter AST |
| `platform/security/{identity,jwt,workload,mtls,trust,envelope}` | Subject and workload identity, JWT config, dynamic mTLS + CRL trust store, and X25519 + AES-256-GCM hybrid envelopes |
| `platform/authz/...` | AuthZEN PEP client, gRPC PDP/PEP adapter (`authzgrpc`), single-use JWS attestations, and manifest drift checks |
| `platform/executor`, `platform/lease`, `platform/idempotency`, `platform/ratelimit`, `platform/schedule` | Bounded worker pools, PostgreSQL distributed leases and idempotency store, rate limiting, and cron/interval scheduling |

## Logging

Services log exclusively through `log/slog` (`app.Logger`); see [`LOGGING.md`](LOGGING.md):

```go
s.log.InfoContext(ctx, "order created", slog.String("order_id", id))
s.log.WarnContext(ctx, "mail not sent", dxlog.Err(err))
```

## Developing and verifying

```bash
GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test -race ./...
GOWORK=off golangci-lint run ./...          # v2.15+; enforces layering and slog rules
GOWORK=off bash scripts/apiguard.sh         # verifies zero unapproved third-party or internal types in exported APIs
(cd vet && GOWORK=off go test -race ./...)  # dxvet and apiguard unit tests
```

## Enforcement kit (for services)

```bash
go run github.com/datakaveri/dx-common-go/cmd/dx stack                 # inspect resolved profile & drivers
go run github.com/datakaveri/dx-common-go/cmd/dx lint config           # sync .golangci.yml preserving ratchet entries
go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check    # CI drift check
go run github.com/datakaveri/dx-common-go/cmd/dx vet ./...             # run sqlpaging + ownserver analyzers
```
