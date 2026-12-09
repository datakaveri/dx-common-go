// Command minimal-service is the reference wiring for a DX Go service on
// dx-common-go. It is deliberately tiny (one table, one endpoint, one
// background worker) so it reads as a template to copy and rename, and it is
// built in CI so the template cannot rot.
//
// It shows the one way to do each thing:
//
//   - bootstrap owns the start-up order: config, logger, telemetry,
//     migrations, the database pool, then Wire, then serve and shut down.
//   - The service imports only the standard library and dx-common-go. No
//     logging, router or database driver package appears here, so any of
//     them can change inside the SDK without this file changing.
//   - Logging is log/slog. The logger is app.Logger (also slog.Default). Every
//     line is logged with a *Context method, so it carries the request id,
//     trace id, user id or worker name from the context, and errors are
//     logged with dxlog.Err.
//
// It lives in a separate Go module (examples/) so its demo-only code stays out
// of the library's dependency graph.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/datakaveri/dx-common-go/platform/bootstrap"
	dxconfig "github.com/datakaveri/dx-common-go/platform/config"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// Config embeds the platform's Base (log_level, log_format, server, grpc,
// openapi, observability) and adds what is this service's own.
type Config struct {
	dxconfig.Base `mapstructure:",squash"`

	Postgres dxsql.Config `mapstructure:"postgres"`
}

// widget is the demo domain row. The `db` tags drive the repository's
// projection and scanning, so the struct and the SELECT cannot drift apart.
type widget struct {
	ID        string    `db:"id" json:"id"`
	Name      string    `db:"name" json:"name"`
	Status    string    `db:"status" json:"status"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt time.Time `db:"updated_at" json:"updatedAt"`
}

// urns is this service's URN namespace: responses are typed urn:dx:minimal:….
const urns = httpx.URNSpace("minimal")

func main() {
	bootstrap.Run(bootstrap.Spec[Config]{
		Name:    "minimal-service",
		Version: "v0.0.0-example",
		Config: dxconfig.Options{
			Defaults: map[string]any{
				"postgres.dsn": "postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable",
			},
		},

		// What bootstrap opens before Wire runs. Migrations run first, so no
		// repository is handed a pool whose schema is not yet current.
		Deps: func(cfg *Config) bootstrap.Deps {
			return bootstrap.Deps{
				Migrations: bootstrap.Migrations(migrations, "migrations", "schema_migrations_minimal"),
				Postgres:   bootstrap.Required(cfg.Postgres),
			}
		},

		// The only service-specific step: build the object graph from ready
		// infrastructure and return the HTTP handler.
		Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
			repo := dxsql.NewRepo[widget](app.DB, dxsql.WithTable[widget]("widgets"))
			svc := &widgets{repo: repo, log: app.Logger}

			// A background worker. Its context names it ("worker":
			// "widget-census") on every line, and bootstrap stops it after
			// the server has drained.
			app.Background("widget-census", svc.census)

			return httpx.NewRouter(httpx.RouterSpec{
				Base:   "/",
				URNs:   urns,
				Health: app.Health,
			}, httpx.Routes("/widgets",
				httpx.GET("", httpx.Handle(svc.list, httpx.WithURNs(urns)), httpx.Public()),
			)), nil
		},
	})
}

// widgets is the service layer. It holds a *slog.Logger like any other
// dependency: passed in, never fetched from a global or a context.
type widgets struct {
	repo *dxsql.Repo[widget]
	log  *slog.Logger
}

// list returns the newest widgets first. The handler signature is
// func(ctx, Req) (Res, error): binding, the response envelope and error
// mapping belong to platform/http.
func (s *widgets) list(ctx context.Context, _ httpx.None) ([]widget, error) {
	items, err := s.repo.All().Order(dxsql.Desc("created_at")).Limit(50).Find(ctx)
	if err != nil {
		// No log line here: platform/http logs a failed request once, with its
		// request id and status, at the level the error deserves.
		return nil, err
	}
	// Debug, with the context: this line carries request_id and trace_id
	// without the handler naming either.
	s.log.DebugContext(ctx, "widgets listed", slog.Int("count", len(items)))
	return items, nil
}

// census logs the widget count once a minute until ctx is cancelled.
func (s *widgets) census(ctx context.Context) error {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			n, err := s.repo.All().Count(ctx)
			if err != nil {
				// dxlog.Err is the one way to log an error: the pipeline adds
				// what it knows about it (the dependency, the gRPC code, a
				// timeout) and masks credentials in its text.
				s.log.WarnContext(ctx, "widget census failed", dxlog.Err(err))
				continue
			}
			s.log.InfoContext(ctx, "widget census", slog.Int64("widgets", n))
		}
	}
}
