# dx-common-go

The SDK every DX Go service is built on. It owns the cross-cutting concerns (service start-up and shutdown,
configuration, logging, HTTP and gRPC edges, the database, events, caching, identity, authorization), so that a
service is only its own domain code.

**Module:** `github.com/datakaveri/dx-common-go` · **Go:** the version in `go.mod` (1.26) ·
**Full documentation:** the dx-common-go-docs site (start with *Design → Principles*).

## One way to do each thing

A service imports the standard library and dx-common-go's `platform/` packages. It never imports the libraries the
SDK is built on (zap, chi, gin, pgx, amqp091, go-redis, viper): those are the SDK's to choose and to replace, the
way an application calls `write()` and never learns which filesystem is underneath.

```mermaid
flowchart TB
  S["service code: domain + handlers<br/>imports stdlib + dx-common-go platform/ only"]
  subgraph SDK["dx-common-go"]
    L3["L3 bootstrap: composition root, boot order, shutdown"]
    L2["L2 edges: http · grpc · event consumers"]
    L1["L1 capabilities: database/sql · cache · events · authz · security · health"]
    L0["L0 kernel: errors · paging · filter · config · identity · observability/log"]
    D["drivers, private to the SDK: slog handlers · chi · pgx · amqp091 · go-redis · OTel SDK"]
  end
  S --> L3 & L2 & L1 & L0
  L3 --> L2 --> L1 --> L0
  L1 -.-> D
```

The layering is enforced by `depguard` in [`.golangci.yml`](.golangci.yml), not by convention.

## Start here

[`examples/minimal-service`](examples/minimal-service/main.go) is the template: one table, one endpoint, one
worker, wired the canonical way. Copy it and rename it.

```go
bootstrap.Run(bootstrap.Spec[Config]{
    Name:   "dx-thing-go",
    Config: dxconfig.Options{},
    Deps: func(cfg *Config) bootstrap.Deps {
        return bootstrap.Deps{Postgres: bootstrap.Required(cfg.Postgres)}
    },
    Wire: func(ctx context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
        svc := newService(app.DB, app.Logger) // app.Logger is a *slog.Logger
        return httpx.NewRouter(httpx.RouterSpec{Base: "/", URNs: urns, Health: app.Health}, routes(svc)), nil
    },
})
```

## Packages

| Package | What it is |
|---|---|
| `platform/bootstrap` | The composition root. Builds every dependency from config, in a fixed order, and shuts down in reverse. |
| `platform/config` | Typed configuration from file, environment and defaults; `config.Base` holds the platform's keys. |
| `platform/observability/log` | Logging: `log/slog` in front, the SDK's pipeline behind. `dxlog.Err`, `dxlog.With`, `logtest`. |
| `platform/observability/health` | Liveness and readiness probes. |
| `platform/http` | The HTTP edge: typed handlers `func(ctx, Req) (Res, error)`, the router, the response envelope, errors. |
| `platform/http/middleware` | Authentication (gateway subject headers, workload identity, JWT). |
| `platform/grpc`, `platform/grpc/server` | The internal gRPC edge, with the same identity checks as HTTP. |
| `platform/database/sql` | Postgres: `DB`, `Tx` manager, `Repo[T]`, typed queries. `…/sql/pgx` is the named escape hatch. |
| `platform/events`, `…/events/amqp` | Events: `Bus`, transactional outbox, at-least-once consumers, dead-letter replay. |
| `platform/cache`, `…/cache/redis` | Caching behind `cache.Scope`. |
| `platform/errors` | The error taxonomy every edge maps to a status. |
| `platform/paging`, `platform/filter` | One pagination model; one storage-neutral filter contract. |
| `platform/security/identity`, `…/workload` | Who the user is; which service is calling. |
| `platform/authz/...` | AuthZEN client and the shared authorization contracts. |
| `platform/executor`, `platform/lease`, `platform/idempotency`, `platform/ratelimit` | Owned goroutines, single-owner work, at-most-once actions, rate-limit policy. |

Everything outside `platform/` (`auth`, `database/postgres`, `messaging`, `middleware`, `httpserver`, `logging`, …)
is the previous generation. It still builds, for services not yet migrated, and is removed in roadmap Phase 6. New
code does not import it. [`FRAMEWORK.md`](FRAMEWORK.md) and [`docs/DATA_ACCESS.md`](docs/DATA_ACCESS.md) describe
that generation.

## Logging

Services log with `log/slog`; see [`LOGGING.md`](LOGGING.md) for the rules and `platform/observability/log` for the
pipeline. In short:

```go
s.log.InfoContext(ctx, "order created", slog.String("order_id", id))
s.log.WarnContext(ctx, "mail not sent", dxlog.Err(err))
```

`request_id`, `user_id`, `trace_id` and `span_id` come from the context; secrets are dropped or masked whatever a
call site logs. The zap-based `logging` package is a deprecated bridge, so services that still pass a `*zap.Logger`
keep compiling until they migrate.

## Developing

```bash
go build ./... && go vet ./... && go test -race ./...
golangci-lint run ./...           # v2.15+; enforces layering and the logging rules
scripts/fleet-check.sh --test     # every service in the workspace, against this tree
scripts/fleet-check.sh --lint     # report: each service's distance to the enforcement kit
scripts/apidiff.sh                # public API changes since the merge base with origin/dev-next
(cd vet && go test -race ./...)   # dxvet and its analyzers (a separate module)
```

A change here compiles into every service at once, so `fleet-check.sh` is the pre-merge gate. Releases are semver
tags; changes are listed in [`CHANGELOG.md`](CHANGELOG.md).

## Enforcement kit (for services)

```bash
go run github.com/datakaveri/dx-common-go/cmd/dx lint config    # write .golangci.yml from this SDK's kit
go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check
go run github.com/datakaveri/dx-common-go/cmd/dx vet ./...      # dxvet: rules lint cannot express
```

The kit is one golangci-lint configuration for every service, versioned with the SDK; a service edits only its
ratchet block (the files that still break a rule, each with its reason). Exceptions to `dxvet` are
`//dxvet:allow <analyzer> <reason>` lines.
