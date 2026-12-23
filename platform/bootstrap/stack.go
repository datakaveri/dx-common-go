package bootstrap

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/datakaveri/dx-common-go/platform/cache"
	"github.com/datakaveri/dx-common-go/platform/config"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/observability/health"
	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/stack"
	"github.com/datakaveri/dx-common-go/platform/storage"
)

// The accessors below hand Wire the components the application's stack runs.
// Each returns the kind's interface, never a driver.
//
// Asking for a kind the stack does not run is a mistake in the application,
// not a runtime condition, so it stops the boot with a message that says
// which line of config.yaml would turn the kind on. A kind declared optional
// (`optional: true`) that failed to start gives nil, and Wire must cope.

// Database is the SQL database: the stack's (`stack: database: postgres`) or,
// for an application without a Profile, the one Deps.Postgres opened.
//
// Prefer it to the DB field: when the application has no database (the kind
// is off, or nothing declared one), Database stops the boot with the fix
// spelled out, where DB is a nil that fails at the first query. It is nil
// only for a database declared optional that failed to start.
func (a *App[C]) Database() dxsql.DB {
	switch {
	case a.DB != nil:
		return a.DB
	case a.stack != nil:
		return Use[dxsql.DB](a, stack.Database)
	case a.dbDeclared:
		return nil // Deps.Postgres optional, and it failed to start
	default:
		panic(errNoDatabase)
	}
}

// Transactions is the database's transaction manager (Do, DoRetry, Lock).
// Like Database, it stops the boot when the application has no database, and
// is nil only for an optional database that failed to start.
func (a *App[C]) Transactions() dxsql.Manager {
	if a.Database() == nil {
		return nil
	}
	return a.Tx
}

// errNoDatabase is Database's boot error for an application that declared
// neither a Profile nor Deps.Postgres.
var errNoDatabase = &noDatabaseError{}

type noDatabaseError struct{}

func (*noDatabaseError) Error() string {
	return "database is not available: the application uses it but declares none. " +
		"Set Profile in its bootstrap.Spec (profile.Plain() and profile.DX() run PostgreSQL by default, " +
		"from the postgres: block of config.yaml), or declare Deps.Postgres"
}

// Cache is the cache (`stack: cache: redis` or `memory`).
func (a *App[C]) Cache() cache.Cache { return Use[cache.Cache](a, stack.Cache) }

// Events is the event bus (`stack: events: rabbitmq` or `memory`).
func (a *App[C]) Events() events.Bus { return Use[events.Bus](a, stack.Events) }

// Storage is the object store (`stack: storage: minio`, `s3` or `memory`).
func (a *App[C]) Storage() storage.Store { return Use[storage.Store](a, stack.Storage) }

// Search is the search engine (`stack: search: elasticsearch` or `memory`).
func (a *App[C]) Search() search.Engine { return Use[search.Engine](a, stack.Search) }

// Use returns the handle of any kind the stack runs, including a kind a
// custom profile added:
//
//	payments := bootstrap.Use[payments.Client](app, "payments")
func Use[T any, C config.Configurer](a *App[C], k stack.Kind) T {
	var zero T
	if a.stack == nil {
		panic(&stack.NotEnabledError{Kind: k})
	}
	v, ok := a.stack.Value(k)
	if !ok {
		panic(a.stack.NotEnabled(k))
	}
	if v == nil {
		return zero // optional, and it failed to start
	}
	t, ok := v.(T)
	if !ok {
		if p, isP := v.(stack.AuthenticatorProvider); isP {
			if fn, ok2 := any(p.Authenticator()).(T); ok2 {
				return fn
			}
		}
		panic(fmt.Sprintf("bootstrap: the %s driver returned a %T, which is not a %T", k, v, zero))
	}
	return t
}

// Stack is the resolved stack, or nil when the application declares no
// Profile.
func (a *App[C]) Stack() *stack.Plan {
	if a.stack == nil {
		return nil
	}
	return a.stack.Plan()
}

// HealthChecks is the readiness registry. It and the two methods below let
// the router take what it needs from the application
// (httpx.RouterSpec{App: app}).
func (a *App[C]) HealthChecks() *health.Registry { return a.Health }

// Authenticator is the identity component's middleware, or nil when the
// stack runs none.
func (a *App[C]) Authenticator() func(http.Handler) http.Handler {
	if a.stack == nil {
		return nil
	}
	v, _ := a.stack.Value(stack.Identity)
	switch auth := v.(type) {
	case stack.Authenticator:
		return auth
	case stack.AuthenticatorProvider:
		return auth.Authenticator()
	default:
		return nil
	}
}

// OptionalAuthenticator is the identity component's optional-mode middleware
// (serving anonymous requests while verifying credentials when present), or
// nil when the identity driver does not expose one.
func (a *App[C]) OptionalAuthenticator() func(http.Handler) http.Handler {
	if a.stack == nil {
		return nil
	}
	v, _ := a.stack.Value(stack.Identity)
	if opt, ok := v.(interface{ OptionalAuthenticator() stack.Authenticator }); ok {
		return opt.OptionalAuthenticator()
	}
	return nil
}

// ResponseStyle is the api component's style, or nil (the DX style) when the
// stack runs none.
func (a *App[C]) ResponseStyle() *style.Style {
	if a.stack == nil {
		return nil
	}
	v, _ := a.stack.Value(stack.API)
	s, _ := v.(*style.Style)
	return s
}

// startStack opens the plan's components and hooks each into readiness and
// the ordered shutdown.
func (a *App[C]) startStack(ctx context.Context, plan *stack.Plan, src stack.Source) error {
	started, err := stack.Start(ctx, plan, src, a.logger(), a.Name)
	if err != nil {
		return err
	}
	a.stack = started
	started.Each(func(c stack.Component, check, closeFn func(context.Context) error) {
		if check != nil {
			if c.Optional {
				a.Health.AddOptional(c.Driver.Name, health.CheckerFunc(check))
			} else {
				a.Health.Add(c.Driver.Name, health.CheckerFunc(check))
			}
		}
		if closeFn != nil {
			// Registered in start order, so the LIFO closers stop them newest
			// first: nothing closes while something that needs it is open.
			a.Closer(c.Name(), closeFn)
		}
	})
	return nil
}

// logPlan writes the resolved stack as one line.
func logPlan(ctx context.Context, log *slog.Logger, plan *stack.Plan) {
	running := make([]string, 0, len(plan.Components))
	for _, c := range plan.Components {
		running = append(running, c.Name())
	}
	off := make([]string, 0, len(plan.Off))
	for _, k := range plan.Off {
		off = append(off, string(k))
	}
	log.InfoContext(ctx, "stack", slog.String("profile", plan.Profile.Name()),
		slog.Any("running", running), slog.Any("off", off))
}

// callWire runs the service's Wire, turning an accessor's "not enabled" into
// a boot error rather than a crash.
func callWire[C config.Configurer](ctx context.Context, wire func(context.Context, *App[C]) (http.Handler, error),
	app *App[C]) (h http.Handler, err error) {
	defer recoverMissing(&err)
	return wire(ctx, app)
}

// callGRPC is callWire for Spec.GRPC, which may use the accessors too.
func callGRPC[C config.Configurer, S any](build func(*App[C]) (S, error), app *App[C]) (s S, err error) {
	defer recoverMissing(&err)
	return build(app)
}

// recoverMissing turns an accessor's panic for a component the application
// does not run into the boot error it describes. Any other panic goes on.
func recoverMissing(err *error) {
	r := recover()
	if r == nil {
		return
	}
	switch e := r.(type) {
	case *stack.NotEnabledError:
		*err = e
	case *noDatabaseError:
		*err = e
	default:
		panic(r)
	}
}
