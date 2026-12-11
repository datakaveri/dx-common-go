# dx-common-go examples

A **separate Go module** (its own `go.mod`, `replace`-ing the parent) so demo-only
dependencies never enter the library's dependency graph. CI builds this module —
that build is what keeps the reference wiring from rotting as the framework evolves.

```bash
cd examples
go build ./...
```

## `quickstart`

A complete JSON API on PostgreSQL (create, read, list notes) for a developer who knows nothing about DX. It names
the `plain` profile, so responses are plain JSON and errors are RFC 9457 problem details; the database, migrations,
logging, health checks, metrics and shutdown come from the SDK.

```bash
cd examples/quickstart
POSTGRES_DSN="postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable" go run .
curl -X POST localhost:8080/api/notes -d '{"title":"hello"}'
curl localhost:8080/api/notes
```

## `stack-tour`

Every component kind the stack offers, used the way an application uses it: notes in PostgreSQL, cached on read,
attachments in object storage, full-text search fed by an event per new note. The code names no driver;
`config.yaml`'s `stack:` block picks them, so the same binary runs on real infrastructure or entirely in memory.

```bash
cd examples/stack-tour
docker compose up -d          # PostgreSQL, Redis, RabbitMQ, MinIO, Elasticsearch
go run .
DX_BOOT_MODE=config-check go run .                      # print the stack and check its settings
STACK_CACHE=memory STACK_EVENTS=memory STACK_STORAGE=memory STACK_SEARCH=memory go run .
```

## `minimal-service`

The canonical service wiring in one `main.go`. It is deliberately tiny (one table, one endpoint, one background
worker) so it reads as a template you copy and rename, not a service you study.

It imports only the standard library and `dx-common-go`'s `platform/` packages. No logging, router or database
driver package appears in it: those are the SDK's to choose and to change.

| Step | Package | What it shows |
|------|---------|---------------|
| Boot order | `platform/bootstrap` | `Run(Spec)`: config → logger → telemetry → migrations → pool → `Wire` → serve → ordered shutdown |
| Config | `platform/config` | embed `config.Base`; unprefixed env overrides (`LOG_LEVEL`, `POSTGRES_DSN`) |
| Logging | `log/slog` + `platform/observability/log` | `app.Logger`, `*Context` methods, `dxlog.Err`; correlation comes from the context |
| Migrations | `bootstrap.Migrations` | embedded `NNNN_*.up/.down.sql`, per-service history table |
| Repository | `platform/database/sql` | `NewRepo[T]`, projection from `db` tags, `All().Order(...).Find(ctx)` |
| HTTP | `platform/http` | `Handle(func(ctx, Req) (Res, error))`, `NewRouter`, `Public()` routes, health probes |
| Worker | `app.Background` | supervised, restarted on failure, stopped after the server drains |

### Run it

Needs a reachable Postgres (the default DSN targets `localhost:5432`).

```bash
cd examples/minimal-service
POSTGRES_DSN="postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable" go run .
# GET http://localhost:8080/widgets
# GET http://localhost:8080/healthz/ready
```

At a terminal the log is the console format; set `LOG_FORMAT=json` to see the lines a container writes.
