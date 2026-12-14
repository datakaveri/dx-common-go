// Command stack-tour uses every kind of component the stack offers, to show
// what each looks like from an application: notes in PostgreSQL, cached on
// read, attachments in object storage, full-text search, and an event on
// every new note.
//
// The handlers name no driver. main adds the opt-in drivers the tour may use
// (Redis, MinIO and S3, Elasticsearch: their libraries are large, so a
// service links only the ones it adds); which ones run is config.yaml's
// stack: block, so the same binary runs against real infrastructure
// (compose.yaml starts it) or entirely in memory:
//
//	docker compose -f stack-tour/compose.yaml up -d
//	go run ./stack-tour
//	STACK_CACHE=memory STACK_STORAGE=memory STACK_SEARCH=memory STACK_EVENTS=memory go run ./stack-tour
//
//	DX_BOOT_MODE=config-check go run ./stack-tour   # print the stack and check its settings
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/datakaveri/dx-common-go/platform/bootstrap"
	"github.com/datakaveri/dx-common-go/platform/cache"
	"github.com/datakaveri/dx-common-go/platform/config"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/events"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/profile"
	"github.com/datakaveri/dx-common-go/platform/profile/elasticdriver"
	"github.com/datakaveri/dx-common-go/platform/profile/redisdriver"
	"github.com/datakaveri/dx-common-go/platform/profile/s3driver"
	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/storage"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Config struct {
	config.Base `mapstructure:",squash"`
}

type note struct {
	ID        string    `db:"id" json:"id"`
	Title     string    `db:"title" json:"title"`
	Body      string    `db:"body" json:"body"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
}

// noteCreated is the event published for every new note.
var noteCreated = events.NewTopic[note]("note.created")

func main() {
	bootstrap.Run(bootstrap.Spec[Config]{
		Name:    "stack-tour",
		Profile: profile.Plain().With(redisdriver.Redis, s3driver.MinIO, s3driver.S3, elasticdriver.Elasticsearch),
		Deps: func(*Config) bootstrap.Deps {
			return bootstrap.Deps{Migrations: bootstrap.Migrations(migrations, "migrations", "schema_migrations_tour")}
		},
		Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
			a := &api{
				notes: dxsql.NewRepo[note](app.Database(), dxsql.WithTable[note]("notes")),
				cache: app.Cache().Namespace("notes").TTL(time.Minute),
				files: app.Storage(),
				index: app.Search().Index("notes"),
				bus:   app.Events(),
				log:   app.Logger,
			}
			// Every new note is also indexed for search, by a consumer of the
			// event, so the request that creates it does not wait for the index.
			if err := noteCreated.Subscribe(a.bus, "indexer", a.indexNote); err != nil {
				return nil, err
			}
			return httpx.NewRouter(httpx.RouterSpec{Base: "/api", App: app},
				httpx.Routes("/notes",
					httpx.POST("", httpx.Handle(a.create), httpx.Public()),
					httpx.GET("/search", httpx.Handle(a.search), httpx.Public()),
					httpx.GET("/{id}", httpx.Handle(a.get), httpx.Public()),
					httpx.PUT("/{id}/attachment", httpx.Handle(a.attach), httpx.Public()),
					httpx.GET("/{id}/attachment", httpx.HandleRaw(a.download), httpx.Public()),
				)), nil
		},
	})
}

type api struct {
	notes *dxsql.Repo[note]
	cache cache.Scope
	files storage.Store
	index search.Index
	bus   events.Bus
	log   *slog.Logger
}

type newNote struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (a *api) create(ctx context.Context, in newNote) (httpx.Created[note], error) {
	if in.Title == "" {
		return httpx.Created[note]{}, errors.Validation("title is required")
	}
	n, err := a.notes.Insert(ctx, map[dxsql.Column]any{"id": rand.Text()[:12], "title": in.Title, "body": in.Body})
	if err != nil {
		return httpx.Created[note]{}, err
	}
	if err := noteCreated.Publish(ctx, a.bus, n); err != nil {
		return httpx.Created[note]{}, err
	}
	return httpx.Created[note]{Value: n}, nil
}

type byID struct {
	ID string `path:"id"`
}

// get reads through the cache: the first read goes to PostgreSQL, the next
// ones (for a minute) do not.
func (a *api) get(ctx context.Context, in byID) (note, error) {
	return cache.GetOrLoad(ctx, a.cache, in.ID, func(ctx context.Context) (note, error) {
		return a.notes.Get(ctx, in.ID)
	})
}

type searchQuery struct {
	Q string `query:"q"`
}

func (a *api) search(ctx context.Context, in searchQuery) ([]note, error) {
	res, err := a.index.Search(ctx, search.Query{Text: in.Q, Size: 20})
	if err != nil {
		return nil, err
	}
	return search.Decode[note](res)
}

func (a *api) indexNote(ctx context.Context, n note) error {
	a.log.InfoContext(ctx, "indexing note", slog.String("note", n.ID))
	return a.index.Put(ctx, n.ID, n)
}

// upload binds a raw (non-JSON) request body: a request type that implements
// httpx.Binder reads the request itself.
type upload struct {
	ID   string
	Body []byte
}

func (u *upload) Bind(r *http.Request) error {
	u.ID = httpx.PathValue(r, "id")
	b, err := io.ReadAll(httpx.BodyReader(r)) // honours server.max_body_bytes
	u.Body = b
	return err
}

type stored struct {
	Key  string `json:"key"`
	Size int64  `json:"size"`
}

func (a *api) attach(ctx context.Context, in upload) (stored, error) {
	if _, err := a.notes.Get(ctx, in.ID); err != nil {
		return stored{}, err
	}
	key := "notes/" + in.ID
	if err := a.files.Put(ctx, key, bytes.NewReader(in.Body), int64(len(in.Body)), "application/octet-stream"); err != nil {
		return stored{}, err
	}
	obj, err := a.files.Stat(ctx, key)
	return stored{Key: obj.Key, Size: obj.Size}, err
}

func (a *api) download(ctx context.Context, in byID) (httpx.Response, error) {
	r, obj, err := a.files.Get(ctx, "notes/"+in.ID)
	if err != nil {
		return nil, errors.NotFound("no attachment for this note")
	}
	return httpx.ResponseFunc(func(w http.ResponseWriter, _ *http.Request) error {
		defer r.Close()
		w.Header().Set("Content-Type", obj.ContentType)
		_, err := io.Copy(w, r)
		return err
	}), nil
}
