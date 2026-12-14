package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/cache"
	"github.com/datakaveri/dx-common-go/platform/config"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/stack"
	"github.com/datakaveri/dx-common-go/platform/storage"
)

// These tests run bootstrap with testProfile, small drivers defined here,
// never the built-in profiles: bootstrap is what is under test (the real
// drivers are tested in platform/profile), and the imports of a package's
// tests reach every service that uses the package. `go mod tidy` records
// checksums for its dependencies' test imports, so importing
// platform/profile here put the S3 and Elasticsearch clients into every
// bootstrap service's go.sum.
func testProfile() stack.Profile {
	value := func(k stack.Kind, name string, v func() any) stack.Driver {
		return stack.Driver{Kind: k, Name: name, Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			return &stack.Unit{Value: v()}, nil
		}}
	}
	return stack.NewProfile("test", "bootstrap's tests").
		With(
			// postgres checks its block like the real driver and never connects.
			stack.Driver{Kind: stack.Database, Name: "postgres", Config: func() any { return new(dsnBlock) },
				Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
					var b dsnBlock
					if err := env.Config(&b); err != nil {
						return nil, err
					}
					return nil, errors.New("postgres at " + b.DSN + ": unreachable")
				}},
			value(stack.Cache, "memory", func() any { return cache.New(cache.NewMemory()) }),
			stack.Driver{Kind: stack.Cache, Name: "broken", Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
				return nil, errors.New("cache at 127.0.0.1:1: unreachable")
			}},
			value(stack.Events, "memory", func() any { return events.Bus(events.NewMemory()) }),
			value(stack.Storage, "memory", func() any { return storage.Store(storage.NewMemory()) }),
			stack.Driver{Kind: stack.Storage, Name: "files", Section: "files", Config: func() any { return new(bucketBlock) },
				Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
					return &stack.Unit{Value: storage.Store(storage.NewMemory())}, nil
				}},
			value(stack.Search, "memory", func() any { return search.Engine(search.NewMemory()) }),
			value(stack.API, "plain", func() any { return style.ForPlain() }),
			// Two identity drivers: one whose handle is the check itself, one
			// whose handle carries it (as the dx driver's does).
			value(stack.Identity, "check", func() any { return stack.Authenticator(markCaller) }),
			value(stack.Identity, "provider", func() any { return providerAuth{} }),
		).
		Enable(stack.Database, "postgres").
		Enable(stack.API, "plain")
}

type dsnBlock struct {
	DSN string `mapstructure:"dsn"`
}

func (b dsnBlock) Validate() error {
	if b.DSN == "" {
		return errors.New("dsn is required")
	}
	return nil
}

type bucketBlock struct {
	Bucket string `mapstructure:"bucket"`
}

func (b bucketBlock) Validate() error {
	if b.Bucket == "" {
		return errors.New("bucket is required")
	}
	return nil
}

// stackConfig writes config.yaml into a temp dir and returns options that
// find it.
func stackConfig(t *testing.T, yaml string) config.Options {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Options{Paths: []string{dir}}
}

var errStopAfterWire = errors.New("stop: wire reached")

// TestStackComponentsReachWire: the components config.yaml turns on are
// started and handed to Wire through the accessors, and the router-facing
// methods report the stack's identity and style.
func TestStackComponentsReachWire(t *testing.T) {
	opts := stackConfig(t, `
stack:
  database: off
  cache: memory
  events: memory
  storage: memory
  search: memory
`)
	var checked bool
	err := run(Spec[testConfig]{
		Name: "svc", Config: opts, Profile: testProfile(),
		Wire: func(ctx context.Context, app *App[testConfig]) (http.Handler, error) {
			checked = true
			if app.Cache() == nil || app.Events() == nil || app.Storage() == nil || app.Search() == nil {
				t.Error("an enabled component reached Wire as nil")
			}
			if err := app.Cache().Set(ctx, "k", "v"); err != nil {
				t.Errorf("cache from the stack does not work: %v", err)
			}
			if s := app.ResponseStyle(); s == nil || s.Format != style.Plain {
				t.Errorf("style = %+v, want the plain profile's", s)
			}
			if app.Authenticator() != nil {
				t.Error("identity is off in the plain profile, but an authenticator was returned")
			}
			if app.DB != nil {
				t.Error("database is off, but app.DB is set")
			}
			if p := app.Stack(); p == nil || p.Profile.Name() != "test" || len(p.Components) != 5 {
				t.Errorf("Stack() = %+v", p)
			}
			return nil, errStopAfterWire
		},
	})
	if !checked {
		t.Fatalf("Wire never ran: %v", err)
	}
	if !errors.Is(err, errStopAfterWire) {
		t.Fatalf("run = %v", err)
	}
}

// TestAskingForAKindThatIsOffFailsTheBoot: the message tells a newcomer
// exactly what to write.
func TestAskingForAKindThatIsOffFailsTheBoot(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Config: stackConfig(t, "stack:\n  database: off\n"), Profile: testProfile(),
		Wire: func(_ context.Context, app *App[testConfig]) (http.Handler, error) {
			_ = app.Storage()
			t.Error("Storage() returned although storage is off")
			return nil, nil
		},
	})
	var ne *stack.NotEnabledError
	if !errors.As(err, &ne) {
		t.Fatalf("err = %v, want a NotEnabledError", err)
	}
	for _, want := range []string{"storage is not enabled", "stack:\n    storage: files", "files, memory"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%s", want, err)
		}
	}
}

func TestAccessorWithoutAProfileExplainsWhy(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Config: stackConfig(t, ""),
		Wire: func(_ context.Context, app *App[testConfig]) (http.Handler, error) {
			_ = app.Cache()
			return nil, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "declares no profile") {
		t.Fatalf("err = %v", err)
	}
}

func TestRequiredComponentFailureFailsTheBoot(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Profile: testProfile(),
		Config: stackConfig(t, "stack:\n  database: off\n  cache: broken\n"),
		Wire: func(context.Context, *App[testConfig]) (http.Handler, error) {
			t.Error("Wire ran although a required component failed")
			return nil, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "start cache: broken: cache at 127.0.0.1:1") {
		t.Fatalf("err = %v", err)
	}
}

func TestOptionalComponentFailureGivesNil(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Profile: testProfile(),
		Config: stackConfig(t, `
stack:
  database: off
  cache:
    use: broken
    optional: true
`),
		Wire: func(_ context.Context, app *App[testConfig]) (http.Handler, error) {
			if app.Cache() != nil {
				t.Error("a failed optional cache reached Wire as non-nil")
			}
			return nil, errStopAfterWire
		},
	})
	if !errors.Is(err, errStopAfterWire) {
		t.Fatalf("err = %v, want the boot to continue to Wire", err)
	}
}

func TestStackTypoFailsConfigCheck(t *testing.T) {
	t.Setenv(bootModeEnv, modeConfigCheck)
	err := run(Spec[testConfig]{Name: "svc", Profile: testProfile(),
		Config: stackConfig(t, "stack:\n  cahce: redis\n")})
	if err == nil || !strings.Contains(err.Error(), `has no kind "cahce"`) {
		t.Fatalf("err = %v", err)
	}
}

// TestConfigCheckValidatesComponentBlocks: config-check decodes every
// enabled component's block without opening it.
func TestConfigCheckValidatesComponentBlocks(t *testing.T) {
	t.Setenv(bootModeEnv, modeConfigCheck)
	err := run(Spec[testConfig]{Name: "svc", Profile: testProfile(),
		Config: stackConfig(t, "stack:\n  storage: files\n")})
	if err == nil {
		t.Fatal("config-check approved a stack with no postgres dsn and no storage bucket")
	}
	for _, want := range []string{"database: postgres", "dsn is required", "storage: files", "bucket is required"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%s", want, err)
		}
	}

	ok := run(Spec[testConfig]{Name: "svc", Profile: testProfile(),
		Config: stackConfig(t, "stack:\n  storage: files\npostgres:\n  dsn: postgres://x@db/app\nfiles:\n  bucket: b\n")})
	if ok != nil {
		t.Errorf("a complete stack failed config-check: %v", ok)
	}
}

func TestDatabaseDeclaredTwiceIsRefused(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Profile: testProfile(),
		Config: stackConfig(t, "postgres:\n  dsn: postgres://x@127.0.0.1:1/app\n"),
		Deps: func(*testConfig) Deps {
			return Deps{Postgres: Required(dxsql.Config{DSN: "postgres://x@127.0.0.1:1/app"})}
		},
		Wire: func(context.Context, *App[testConfig]) (http.Handler, error) { return nil, nil },
	})
	if err == nil || !strings.Contains(err.Error(), "database is declared twice") {
		t.Fatalf("err = %v", err)
	}
}

// TestFailedBootClosesWhatItOpened: a Wire error after components started
// closes them, newest first, instead of leaving it to the process exit.
func TestFailedBootClosesWhatItOpened(t *testing.T) {
	var closed []string
	tracked := func(k stack.Kind, name string) stack.Driver {
		return stack.Driver{Kind: k, Name: name, Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			return &stack.Unit{Value: name, Close: func(context.Context) error { closed = append(closed, name); return nil }}, nil
		}}
	}
	p := stack.NewProfile("t", "").With(tracked("first", "a"), tracked("second", "b")).
		Enable("first", "a").Enable("second", "b")
	err := run(Spec[testConfig]{Name: "svc", Profile: p, Config: stackConfig(t, ""),
		Wire: func(context.Context, *App[testConfig]) (http.Handler, error) { return nil, errStopAfterWire }})
	if !errors.Is(err, errStopAfterWire) {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(closed, ",") != "b,a" {
		t.Errorf("closed = %v, want b then a", closed)
	}
}

// TestDatabaseWhenOffFailsTheBoot: Database() catches at start-up what the DB
// field cannot (a nil that would fail at the first query), with the line of
// config.yaml that turns it back on.
func TestDatabaseWhenOffFailsTheBoot(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Profile: testProfile(),
		Config: stackConfig(t, "stack:\n  database: off\n"),
		Wire: func(_ context.Context, app *App[testConfig]) (http.Handler, error) {
			_ = app.Database()
			t.Error("Database() returned although the database is off")
			return nil, nil
		},
	})
	var ne *stack.NotEnabledError
	if !errors.As(err, &ne) {
		t.Fatalf("err = %v, want a NotEnabledError", err)
	}
	for _, want := range []string{"database is not enabled", "database: postgres"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%s", want, err)
		}
	}
}

// TestDatabaseNeverDeclaredFailsTheBoot: without a profile, Database() names
// both ways to declare one.
func TestDatabaseNeverDeclaredFailsTheBoot(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Config: stackConfig(t, ""),
		Wire: func(_ context.Context, app *App[testConfig]) (http.Handler, error) {
			_ = app.Transactions()
			t.Error("Transactions() returned although no database was declared")
			return nil, nil
		},
	})
	if err == nil {
		t.Fatal("boot succeeded with no database")
	}
	for _, want := range []string{"declares none", "Profile", "Deps.Postgres"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%s", want, err)
		}
	}
}

// TestDatabaseOptionalAndDownIsNil: a database declared optional that failed
// to start is the one case Database() returns nil, on both paths.
func TestDatabaseOptionalAndDownIsNil(t *testing.T) {
	const down = "postgres://x@127.0.0.1:1/app?connect_timeout=1"
	cases := map[string]Spec[testConfig]{
		"Deps.Postgres": {
			Name: "svc", Config: stackConfig(t, ""),
			Deps: func(*testConfig) Deps {
				return Deps{Postgres: &Dep[dxsql.Config]{Config: dxsql.Config{DSN: down}, Optional: true}}
			},
		},
		"stack": {
			Name: "svc", Profile: testProfile(),
			Config: stackConfig(t, "stack:\n  database: {use: postgres, optional: true}\npostgres:\n  dsn: "+down+"\n"),
		},
	}
	for name, spec := range cases {
		t.Run(name, func(t *testing.T) {
			spec.Wire = func(_ context.Context, app *App[testConfig]) (http.Handler, error) {
				if app.Database() != nil || app.Transactions() != nil {
					t.Error("an optional database that failed is not nil")
				}
				return nil, errStopAfterWire
			}
			if err := run(spec); !errors.Is(err, errStopAfterWire) {
				t.Fatalf("err = %v, want the boot to reach Wire", err)
			}
		})
	}
}

// TestAccessorInGRPCHookFailsTheBoot: Spec.GRPC may use the accessors too, and
// the same mistake there is a boot error, not a crash.
func TestAccessorInGRPCHookFailsTheBoot(t *testing.T) {
	err := run(Spec[testConfig]{
		Name: "svc", Config: stackConfig(t, "stack:\n  database: off\n"), Profile: testProfile(),
		Wire: func(context.Context, *App[testConfig]) (http.Handler, error) { return http.NotFoundHandler(), nil },
		GRPC: func(app *App[testConfig]) (Servable, error) {
			_ = app.Database()
			return nil, nil
		},
	})
	var ne *stack.NotEnabledError
	if !errors.As(err, &ne) {
		t.Fatalf("err = %v, want a NotEnabledError from the gRPC hook", err)
	}
}

// markCaller is the test identity check: it tags the request it passes on.
func markCaller(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("X-Checked", "yes")
		next.ServeHTTP(w, r)
	})
}

// providerAuth is an identity handle that carries its check, like
// profile.DXAuth.
type providerAuth struct{}

func (providerAuth) Authenticator() stack.Authenticator { return markCaller }

// TestAuthenticatorFromEitherHandle: the router gets the identity check
// whether the driver's handle is the check or carries it.
func TestAuthenticatorFromEitherHandle(t *testing.T) {
	for _, driver := range []string{"check", "provider"} {
		t.Run(driver, func(t *testing.T) {
			err := run(Spec[testConfig]{
				Name: "svc", Profile: testProfile(),
				Config: stackConfig(t, "stack:\n  database: off\n  identity: "+driver+"\n"),
				Wire: func(_ context.Context, app *App[testConfig]) (http.Handler, error) {
					auth := app.Authenticator()
					if auth == nil {
						t.Fatal("no authenticator")
					}
					r := httptest.NewRequest(http.MethodGet, "/", nil)
					var seen string
					auth(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
						seen = r.Header.Get("X-Checked")
					})).ServeHTTP(nil, r)
					if seen != "yes" {
						t.Error("the check from the handle did not run")
					}
					return nil, errStopAfterWire
				},
			})
			if !errors.Is(err, errStopAfterWire) {
				t.Fatalf("run = %v", err)
			}
		})
	}
}
