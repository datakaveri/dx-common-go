# Changelog

All notable changes to dx-common-go. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and releases follow [Semantic Versioning](https://semver.org/): until v1.0.0 a minor release may change the public
API, and says so here under **Changed** or **Removed**, with what a service has to do.

The `v2.4.RC*` tags predate this policy. Go does not accept them as module versions; `v0.3.0` is the first tag a
service can require.

## [Unreleased] — v0.3.0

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
