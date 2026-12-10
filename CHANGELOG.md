# Changelog

All notable changes to dx-common-go. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and releases follow [Semantic Versioning](https://semver.org/): until v1.0.0 a minor release may change the public
API, and says so here under **Changed** or **Removed**, with what a service has to do.

The `v2.4.RC*` tags predate this policy. Go does not accept them as module versions; `v0.3.0` is the first tag a
service can require.

## [Unreleased] — v0.4.0

The enforcement kit (roadmap Phase 2): one lint configuration and one set of analyzers for every service, shipped with
the SDK, so a service is held to the SDK's "one way" rules by the version it builds against. Nothing here changes a
service's build: the public API is unchanged (`scripts/apidiff.sh`), the library's `go.mod` is unchanged, and every
service builds and passes its tests against this release unchanged. A service adopts the kit when it chooses to.

### Added

- `dx lint config [-check] [-print]`: writes a service's `.golangci.yml` from the kit embedded in this SDK version,
  keeping the service's ratchet block (`# BEGIN dx-lint-ratchet` … `# END dx-lint-ratchet`); `-check` fails when
  the file differs, for CI. The kit: `depguard` lists `one-way-to-log`, `-serve-http`, `-sql`, `-message`, `-cache`,
  `-configure`, `-handle-tokens` (zap, logrus, std `log`, gin, chi, pgx, amqp091, go-redis, viper, godotenv,
  golang-jwt and their siblings); `sloglint` as the SDK uses it; `forbidigo` on `fmt.Print*` and `os.Getenv`/
  `LookupEnv`/`Environ` outside tests; paths relative to `go.mod`.
- `vet/`, a new Go module (`github.com/datakaveri/dx-common-go/vet`) with `dxvet` and two analyzers: `sqlpaging`
  (hand-written SQL `LIMIT`/`OFFSET`; page with `dxsql` `Query.Paged(ctx, paging.Request)` or `Query.Keyset`) and
  `ownserver` (a service starting its own HTTP/gRPC server or listener; `bootstrap.Run` serves `Spec.Wire` and
  `Spec.GRPC`). Exceptions are `//dxvet:allow <analyzer> <reason>`; a directive without a reason, or one that
  suppresses nothing, is itself reported. It is a separate module so `golang.org/x/tools` never enters the
  library's or a service's dependency graph.
- `dx vet [packages]`: builds `dxvet` from the SDK checkout the service resolves (its `replace` or `go.work`) and
  runs it. Not a `tool` directive in the service: that would raise the service's `x/crypto`, `x/net` and `x/sys`.
- `scripts/fleet-check.sh --lint`: per service, the findings of the bare kit and of `dxvet`, against this tree
  through a throwaway `go.work`. A report, not a gate.
- `scripts/apidiff.sh [BASE]`: every public API change since the merge base. CI runs it on pull requests and fails
  when there are incompatible changes and `CHANGELOG.md` does not change.
- CI: runs on `dev-next` pushes; jobs `vet` (the vet module), `lint-kit` (the kit loads; `examples/` passes it and
  `dxvet` with no exceptions) and `apidiff`.

### Changed

- `examples/minimal-service` no longer carries a default Postgres DSN in code (the kit's `gosec` flags it); the DSN
  comes from `config.yaml` or `POSTGRES_DSN`.

## v0.3.0 — not yet tagged

Logging moves from zap to the standard library's `log/slog` (ADR-0001). Every service builds and passes its tests
against this release unchanged (checked with `fleet-check`); nothing here requires a service change today.

### Added

- `platform/observability/log` (imported as `dxlog`): the one way to log.
  - `New(Config) (*slog.Logger, error)` builds the service logger. Bootstrap calls it; services do not.
  - `Err(err)` logs an error. The pipeline adds `dependency`, `target`, `grpc_code` and `timeout` when the error
    carries them, and masks credentials in its text.
  - `With(ctx, attrs...)` adds correlation attributes to a context; every `*Context` log call under it carries
    them.
  - `IsDependencyFailure(err)`, `GRPCCode(err)`.
  - `logtest.New(t)` records lines for assertions, replacing `zaptest/observer`.
- `bootstrap.App.Logger` (`*slog.Logger`), also installed as `slog.Default`, so the standard `log` package and any
  library on `slog` write to the same stream.
- Log correlation without code in services: `request_id` and `user_id` on every line logged during an HTTP request;
  `request_id` from the `x-request-id` metadata during a gRPC call; `topic`, `group` and `event_id` in event
  consumers; `worker` in `app.Go`/`app.Background` workers; `task` in executor tasks. `trace_id` and `span_id` come
  from the active span.
- `.golangci.yml`: `sloglint`; `depguard` rules that deny `go.uber.org/zap` outside the bridge (with a ratchet list
  that only shrinks) and the standard `log` package.
- `CHANGELOG.md`.

### Changed

- A component given no logger now logs to the platform logger. Before, a nil logger meant `zap.NewNop()` and its
  lines were dropped. This affects `RouterSpec.Logger`, `grpc/server.Options.Log`, `events/amqp`, `executor`,
  `authz/client.NewShadow`, `database/sql.Open`, the events outbox dispatcher and the legacy `notify/email`,
  `messaging`, `database/postgres/migrate` and `scheduler` packages.
- The console format (`log_format: console`, or `auto` at a terminal) is now slog's text format, without colour:
  `time=15:04:05.000 level=INFO caller=file.go:12 msg="order created" order_id=o-1`. The JSON format is unchanged:
  the same keys (`ts`, `level`, `caller`, `msg`, `service`, `version`) and values; only key order may differ.
- `logging.New` (deprecated) now writes the timestamp under `ts`, as bootstrap always has, instead of `time`.
- `httpx.WithLogger`, `dxsql.WithLogger`, `auditing.NewPublisher`, `notify/email.NewNotifier`, `scheduler.New`,
  `httpserver.New` and `appid.NewRevocationConsumer` accept a `*slog.Logger` as well as a `*zap.Logger`.
- `executor.New` takes a `*slog.Logger`. (No service called it.)
- The events outbox dispatcher logs errors under the key `error` (was `err`), so the pipeline expands them.
- CI reads the Go version from `go.mod` (it had drifted to 1.25) and runs golangci-lint v2.15.0.
- `examples/minimal-service` is rewritten on `bootstrap`, `platform/http`, `platform/database/sql` and `log/slog`.

### Deprecated

Removed in roadmap Phase 5, once no service uses them:

- The `logging` package: `New`, `Config`, `Into`, `From`, `FromOr`, `ErrorFields`, `TraceFields`,
  `NewRedactingCore`; and the bridge `Compat`, `ToSlog`, `ToZap`, `ToZapContext`, `AsZap`.
- `bootstrap.App.Log`: use `App.Logger`.
- `*zap.Logger` in `RouterSpec.Logger`, `grpc/server.Options.Log`, `events/amqp.Bus.WithLogger`,
  `authz/client.NewShadow`, `notify/email.NewSender`. Leave them nil: the platform logger is the default.

### Migrating a service

Nothing is required for this release. To move a service off zap, follow `guides/migrate-zap-to-slog` in
dx-common-go-docs; dx-user-go is the worked example.
