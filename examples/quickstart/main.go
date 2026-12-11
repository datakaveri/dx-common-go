// Command quickstart is a complete JSON API on PostgreSQL: create, read and
// list notes. It is the smallest useful application on dx-common-go, and
// everything in it is the application's own; logging, configuration, the
// database pool, migrations, health checks, metrics, graceful shutdown and
// the error format all come from the SDK.
//
// Run it with a local PostgreSQL:
//
//	POSTGRES_DSN=postgres://postgres:postgres@localhost:5432/postgres go run ./quickstart
//	curl -X POST localhost:8080/api/notes -d '{"title":"hello"}'
//	curl localhost:8080/api/notes
//
// To add a cache, object storage, search or events, turn them on in
// config.yaml's stack: block and ask app for them (see ../stack-tour).
package main

import (
	"context"
	"crypto/rand"
	"embed"
	"net/http"
	"time"

	"github.com/datakaveri/dx-common-go/platform/bootstrap"
	"github.com/datakaveri/dx-common-go/platform/config"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/errors"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/profile"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Config is the platform's settings; add your own fields beside Base.
type Config struct {
	config.Base `mapstructure:",squash"`
}

type note struct {
	ID        string    `db:"id" json:"id"`
	Title     string    `db:"title" json:"title"`
	Body      string    `db:"body" json:"body"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
}

func main() {
	bootstrap.Run(bootstrap.Spec[Config]{
		Name:    "quickstart",
		Profile: profile.Plain(), // PostgreSQL, plain JSON, standard errors
		Deps: func(*Config) bootstrap.Deps {
			return bootstrap.Deps{Migrations: bootstrap.Migrations(migrations, "migrations", "schema_migrations_quickstart")}
		},
		Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
			notes := dxsql.NewRepo[note](app.Database(), dxsql.WithTable[note]("notes"))
			api := &api{notes: notes}
			return httpx.NewRouter(httpx.RouterSpec{Base: "/api", App: app},
				httpx.Routes("/notes",
					httpx.POST("", httpx.Handle(api.create), httpx.Public()),
					httpx.GET("", httpx.Handle(api.list), httpx.Public()),
					httpx.GET("/{id}", httpx.Handle(api.get), httpx.Public()),
				)), nil
		},
	})
}

type api struct{ notes *dxsql.Repo[note] }

type newNote struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (a *api) create(ctx context.Context, in newNote) (httpx.Created[note], error) {
	if in.Title == "" {
		return httpx.Created[note]{}, errors.Validation("title is required")
	}
	n, err := a.notes.Insert(ctx, map[dxsql.Column]any{"id": rand.Text()[:12], "title": in.Title, "body": in.Body})
	return httpx.Created[note]{Value: n}, err
}

func (a *api) list(ctx context.Context, _ httpx.None) ([]note, error) {
	return a.notes.All().Order(dxsql.Desc("created_at")).Limit(100).Find(ctx)
}

type byID struct {
	ID string `path:"id"`
}

func (a *api) get(ctx context.Context, in byID) (note, error) { return a.notes.Get(ctx, in.ID) }
