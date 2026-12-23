// Package bootstrap is the platform's composition root.
//
// It owns the boot sequence, dependency resolution, worker supervision and
// shutdown ordering, so a service's main() is a declaration rather than a
// procedure. The block it replaces is 62-of-70 lines identical across 8–16
// services, and it carried two defects that no amount of care at the call site
// could fix:
//
//   - Three services built their logger with zap.NewProduction() BEFORE loading
//     config, so log_level was silently ignored. Here the logger cannot precede
//     config, because bootstrap owns the order of both.
//   - httpserver.Start() installed its own signal handler and blocked, while
//     background workers were cancelled by the SAME signal — so the server and
//     the workers shut down concurrently and raced. Here the server drains
//     first, then workers, then infrastructure.
//
// Layer: L3 (root). Nothing imports it, which is what makes it safe for it to
// import everything else.
package bootstrap

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/datakaveri/dx-common-go/internal/observability"
	"github.com/datakaveri/dx-common-go/platform/config"
	dxmigrate "github.com/datakaveri/dx-common-go/platform/database/migrate"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/observability/health"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/stack"
)

// Spec declares what a service needs.
//
// Everything except Name and Wire is optional; a zero Spec boots an HTTP server
// with health and metrics and nothing else.
type Spec[C config.Configurer] struct {
	Name    string
	Version string
	Config  config.Options

	// Load overrides how the configuration is read. Nil means config.Load,
	// which is what a service with nothing special to do wants.
	//
	// It exists because five services wrote their own `config.Load` wrapper —
	// promoting legacy environment names onto canonical ones, splitting a
	// comma-separated list, defaulting one secret from another — and NONE of it
	// ran, because bootstrap called config.Load directly and only ever took the
	// service's Options. The wrappers were dead code at boot while every test
	// exercised them, which is the worst possible arrangement: the behaviour
	// was covered, just not in the binary. `dx-files-connect-api-go` could not
	// start in ANY environment as a result (ROADMAP P0-3).
	//
	// The signature is deliberately identical to config.Load's instantiation,
	// so adopting it is `Load: config.Load` and nothing else.
	Load func(config.Options) (*C, error)

	// Deps is evaluated once, after config load, so dependency selection can
	// branch on configuration — events only when cfg.RabbitMQ.Enabled, say.
	Deps func(*C) Deps

	// Wire builds the service's own object graph from ready infrastructure and
	// returns the root handler. Called exactly once, after every dependency has
	// been resolved or degraded. This is the ONLY service-specific code in main.
	Wire func(context.Context, *App[C]) (http.Handler, error)

	// GRPC returns the service's internal gRPC surface, already constructed.
	// Nil means the service serves no gRPC and no socket is opened.
	//
	// It returns an INTERFACE, and the service builds the concrete server with
	// platform/grpc/server.New so bootstrap stays decoupled from the gRPC
	// server implementation and interceptor wiring.
	//
	// Called after Wire, so the implementation can close over the object graph
	// Wire built, and before serve, so a misconfigured surface fails the boot
	// rather than leaving the service half-listening.
	GRPC func(*App[C]) (Servable, error)

	// Profile is the application's stack: which infrastructure it runs,
	// picked from a curated set (platform/profile: Plain, DX, or a profile of
	// the project's own) and adjusted in config.yaml:
	//
	//	stack:
	//	  cache: redis
	//	  storage: minio
	//
	// Bootstrap starts the components in dependency order, registers their
	// readiness checks, hands them to Wire (app.DB, app.Cache(),
	// app.Storage() …) and closes them in reverse at shutdown.
	//
	// Leave it zero to keep declaring dependencies through Deps. Deps still
	// declares Migrations either way.
	Profile stack.Profile

	// TLS adjusts the HTTP listener's TLS configuration after server.tls has
	// been applied, for what a config file cannot say: a client-certificate
	// check against a trust store that changes at run time
	// (platform/security/mtls), say. Setting it turns HTTPS on even with no
	// server.tls.cert_file, provided the hook supplies the certificate.
	TLS func(*tls.Config) error
}

// Servable is a long-running listener bootstrap supervises. It exists so the
// gRPC server can join the shutdown sequence without bootstrap knowing what
// gRPC is.
type Servable interface {
	// Serve blocks until ctx is cancelled, then stops gracefully.
	Serve(ctx context.Context) error
}

// Deps is the dependency set. A nil field means the service does not use it;
// there is no auto-detection from config shape, because a dependency a service
// did not declare is one nobody decided to depend on.
type Deps struct {
	// Migrations run BEFORE the pool opens, on a throwaway connection closed
	// immediately: DDL takes locks, and no repository may be handed a pool whose
	// schema is not yet current. Always required — a failed migration is a
	// broken deploy, never a degraded one.
	Migrations *MigrationSpec

	Postgres *Dep[dxsql.Config]
}

// Dep is a dependency plus its failure policy.
type Dep[T any] struct {
	Config   T
	Optional bool
}

// Required fails the boot: log, exit 1, let the orchestrator restart. Use it
// whenever the service cannot serve one correct response without the dependency.
func Required[T any](c T) *Dep[T] { return &Dep[T]{Config: c} }

// Degrade logs a warning, leaves the handle NIL, and boots anyway.
//
// Use it only where a real degraded mode exists — a broker outage where writes
// still land in the transactional outbox and drain on a later restart. The nil
// handle is a programming contract: Wire must branch on it. A dependency that
// has no degraded mode should be Required, so the failure is loud.
func Degrade[T any](c T) *Dep[T] { return &Dep[T]{Config: c, Optional: true} }

// MigrationSpec locates a service's embedded migrations.
type MigrationSpec struct {
	FS    fs.FS
	Dir   string
	Table string
}

// Migrations builds a MigrationSpec. Table is the per-service history table,
// e.g. "schema_migrations_acl" — per-service so two services sharing a database
// cannot fight over one history.
func Migrations(fsys fs.FS, dir, table string) *MigrationSpec {
	return &MigrationSpec{FS: fsys, Dir: dir, Table: table}
}

// App is ready infrastructure plus registration surfaces.
//
// Every handle is an interface. No *pgxpool.Pool, *redis.Client or
// *amqp.Connection is reachable from here.
type App[C config.Configurer] struct {
	Cfg *C

	// Logger is the service logger, built by platform/observability/log.New
	// from log_level and log_format, and also installed as slog.Default, so a
	// library logging through the standard log or slog packages lands in the
	// same stream. Log with the *Context methods: the request id, trace id and
	// other correlation attributes come from the context.
	Logger *slog.Logger

	Name    string
	Version string

	// DB and Tx are the database and its transaction manager: the stack's,
	// or the one Deps.Postgres opened. Both are nil when the application has
	// no database. Database() and Transactions() return the same two, but
	// stop the boot instead of returning nil when there is none.
	DB dxsql.DB
	Tx dxsql.Manager

	// dbDeclared records that Deps.Postgres was declared, so Database() can
	// tell "optional and failed" (nil) from "never declared" (boot error).
	dbDeclared bool

	Health *health.Registry

	grpc Servable
	// tls is the HTTP listener's TLS configuration; nil serves plain HTTP.
	tls      *tls.Config
	group    *errgroup.Group
	groupCtx context.Context
	closers  []closer
	workers  []worker
	// started is when Run began, so the start-up summary can say how long
	// boot took.
	started time.Time
	// stack holds the running components when the Spec declares a Profile.
	stack *stack.Started
	// served is set once serve owns shutdown; until then a failed boot
	// closes what it opened itself.
	served bool
}

type closer struct {
	name string
	fn   func(context.Context) error
}

type worker struct {
	name       string
	fn         func(context.Context) error
	supervised bool // restart on failure rather than bringing the app down
}

// Go supervises fn. A non-nil error triggers coordinated shutdown — for a
// worker whose failure means the service is no longer doing its job.
func (a *App[C]) Go(name string, fn func(context.Context) error) {
	a.workers = append(a.workers, worker{name: name, fn: fn})
}

// Background supervises fn but does NOT let its failure stop the app: the error
// is logged and the worker restarted with capped backoff. fn is expected to run
// until its context is cancelled; returning early, even with nil, is treated
// as a failure and restarted the same way.
//
// Use it for broker consumers, which die on ordinary connection churn. Treating
// that as fatal turns a RabbitMQ restart into a fleet-wide outage.
func (a *App[C]) Background(name string, fn func(context.Context) error) {
	a.workers = append(a.workers, worker{name: name, fn: fn, supervised: true})
}

// Closer registers a shutdown hook. Hooks run LIFO, after the HTTP server has
// drained and after every worker has stopped.
func (a *App[C]) Closer(name string, fn func(context.Context) error) {
	a.closers = append(a.closers, closer{name: name, fn: fn})
}

// Probe adds a readiness check. Every declared dependency is registered
// automatically; call this only for a service-specific check.
func (a *App[C]) Probe(name string, c health.Checker) { a.Health.Add(name, c) }

// bootModeEnv selects what the process does with the image it was started from.
//
// One enum rather than a boolean per mode: these are mutually exclusive roles
// for the same binary, and independent booleans leave "both set" undefined the
// moment a third mode appears.
//
// DX_-prefixed on purpose. Every configuration key in this platform is
// unprefixed (AD-010), so the prefix marks this as an operational role rather
// than a setting, and makes it obvious in a manifest that it is not one.
const bootModeEnv = "DX_BOOT_MODE"

// Boot modes. Unset means modeServe, so the normal path needs no variable.
const (
	// modeServe loads config, resolves dependencies and serves. The default.
	modeServe = "serve"

	// modeConfigCheck loads and validates configuration, then exits 0 without
	// dialling a dependency or binding a port.
	//
	// It exists so a RENDERED environment can be tested: helm template, take
	// the resulting environment, run the real image, get a verdict without a
	// database, a broker or an object store in reach. That is the only way to
	// tell "this deployment's config is wrong" apart from "this deployment
	// cannot reach its dependencies", and until ROADMAP P0-3 those were
	// indistinguishable — both showed up as a pod that would not start.
	modeConfigCheck = "config-check"

	// modeMigrateOnly applies migrations and exits 0 without serving.
	//
	// This is the ArgoCD PreSync Job's role (ROADMAP P0-4). The Job runs the
	// SAME image as the service — migrations are embedded in the binary, so a
	// different image would apply a different schema than the code expects —
	// and without this mode it migrates and then starts serving, so the hook
	// never completes and burns its activeDeadlineSeconds instead.
	//
	// A mode rather than a per-service `migrate` subcommand: ten repositories
	// would each need one, and the eleventh service to declare migrations is
	// the one that would forget.
	modeMigrateOnly = "migrate-only"
)

// bootMode reads the mode, defaulting to serve.
//
// An unrecognised value is an ERROR, not a fallback to serving. A typo in an
// operational role must stop the process: a PreSync Job that silently served
// instead of migrating would hang the sync, and a pod that silently migrated
// instead of serving is the defect this item exists to remove.
func bootMode() (string, error) {
	switch m := os.Getenv(bootModeEnv); m {
	case "", modeServe:
		return modeServe, nil
	case modeConfigCheck, modeMigrateOnly:
		return m, nil
	default:
		return "", fmt.Errorf("%s=%q is not a boot mode (want %q, %q or %q)",
			bootModeEnv, m, modeServe, modeConfigCheck, modeMigrateOnly)
	}
}

// Run boots, serves and shuts down. It does not return: exit 0 on a clean
// shutdown, exit 1 on any Required failure.
func Run[C config.Configurer](spec Spec[C]) {
	if err := run(spec); err != nil {
		// The logger may not exist yet — a config failure happens before it.
		fmt.Fprintf(os.Stderr, "%s: %v\n", spec.Name, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// run is Run without the exit, so it is testable.
func run[C config.Configurer](spec Spec[C]) error {
	started := time.Now()

	// 0. What role is this process playing? Read before anything else, so a
	//    typo fails immediately rather than after a config load that may itself
	//    fail for an unrelated reason and mask it.
	mode, err := bootMode()
	if err != nil {
		return err
	}

	// 1. Signals first, so ^C during migration is clean rather than a half-
	//    applied schema.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 2. Config. No logger exists yet, so a failure here goes to stderr.
	load := spec.Load
	if load == nil {
		load = config.Load[C]
	}
	cfg, err := load(spec.Config)
	if err != nil {
		return err
	}
	base := (*cfg).PlatformConfig()

	// 2b. The stack, when the service declares a profile: the profile's
	//     defaults plus config.yaml's `stack:` block, ordered by what each
	//     component needs. Resolved before config-check returns, so a typo in
	//     the stack block fails the check too.
	var plan *stack.Plan
	var src *config.Source
	if !spec.Profile.IsZero() {
		if src, err = config.Open(spec.Config); err != nil {
			return err
		}
		if plan, err = stack.Resolve(spec.Profile, src); err != nil {
			return fmt.Errorf("stack: %w", err)
		}
	}
	configTook := time.Since(started)

	// 2a. config-check stops here: the configuration decoded and passed
	//     Validate(), which is the whole verdict this mode exists to give.
	//
	//     Deliberately an environment variable and not a flag: the thing under
	//     test is an image plus an environment, and adding a flag would mean
	//     overriding the container's command, which changes what is being
	//     tested. Deliberately not a config key either — it must be readable
	//     before any config exists.
	if mode == modeConfigCheck {
		if _, err := newLogger(base, spec.Name, spec.Version); err != nil {
			return fmt.Errorf("build logger: %w", err)
		}
		if base.SchemaMode != "" &&
			base.SchemaMode != dxmigrate.ModeMigrate &&
			base.SchemaMode != dxmigrate.ModeNone {
			return fmt.Errorf("schema_mode=%q is not valid (want %q or %q)",
				base.SchemaMode, dxmigrate.ModeMigrate, dxmigrate.ModeNone)
		}
		if plan != nil {
			if err := plan.CheckConfig(src); err != nil {
				return fmt.Errorf("stack: %w", err)
			}
			fmt.Fprintf(os.Stderr, "%s\n", plan)
		}
		fmt.Fprintf(os.Stderr, "%s: config ok (%s=%s — not starting)\n", spec.Name, bootModeEnv, mode)
		return nil
	}

	// 3. Logger. THE FIX: it cannot precede config, because bootstrap owns both.
	//    It becomes slog.Default too, so every component given no logger, every
	//    library on log or slog, and stray log.Printf calls all write here.
	log, err := newLogger(base, spec.Name, spec.Version)
	if err != nil {
		return fmt.Errorf("build logger: %w", err)
	}
	slog.SetDefault(log)
	stage(ctx, log, "config", configTook)

	app := &App[C]{
		Cfg: cfg, Logger: log, Name: spec.Name, Version: spec.Version,
		Health: health.New(), started: started,
	}

	// 3a. Observability. After the logger so a failure is logged, and before
	//     migrations/Wire so every driver seam Wire builds reads a live
	//     TracerProvider. Telemetry is availability-safe (OBSERVABILITY.md
	//     principle 3): an init failure is a WARNING, never a boot failure — a
	//     service must serve even when its collector is misconfigured. The
	//     empty-endpoint case builds no SDK at all.
	//
	//     Registered as the FIRST closer so it runs LAST (LIFO) and can flush
	//     spans emitted while the other closers ran. It shares the shutdown
	//     budget with them; a reserved telemetry flush budget is tracked
	//     separately (OBSERVABILITY_PLAN review P1-11).
	stageStart := time.Now()
	otelShutdown, oerr := observability.Init(ctx, observability.Config{
		ServiceName: spec.Name,
		Version:     spec.Version,
		Environment: base.Observability.Environment,
		Endpoint:    base.Observability.OTLPEndpoint,
		SampleRatio: base.Observability.SampleRatio,
		Secure:      base.Observability.Secure,
	})
	if oerr != nil {
		log.WarnContext(ctx, "observability init failed; continuing without tracing", dxlog.Err(oerr))
	}
	app.Closer("observability", otelShutdown)
	stage(ctx, log, "telemetry", time.Since(stageStart))

	// From here on something may be open. A boot that fails before serve
	// takes over closes it again, newest first, rather than leaving it to the
	// process exit.
	defer func() {
		if !app.served {
			app.closeAll(context.WithoutCancel(ctx))
		}
	}()

	var deps Deps
	if spec.Deps != nil {
		deps = spec.Deps(cfg)
	}
	if plan != nil {
		logPlan(ctx, log, plan)
		if deps.Postgres != nil && plan.Running(stack.Database) {
			return fmt.Errorf("the database is declared twice: in Deps.Postgres and in the %q profile's stack; "+
				"keep one (to use the stack's, remove Deps.Postgres)", plan.Profile.Name())
		}
		// Migrations read the stack database's block, so the schema is
		// applied by the same settings the pool will use.
		if deps.Migrations != nil && plan.Running(stack.Database) {
			var pg dxsql.Config
			if err := src.Decode("postgres", &pg, nil); err != nil {
				return err
			}
			deps.Postgres = Required(pg)
		}
	}

	// 4. Migrations, before the pool. DDL takes locks, and no repository may be
	//    handed a pool whose schema is not yet current.
	if deps.Migrations != nil {
		stageStart = time.Now()
		if err := runMigrations(ctx, deps, base, log, mode); err != nil {
			return err
		}
		stage(ctx, log, "migrations", time.Since(stageStart))
	}

	// 4a. migrate-only stops here — the PreSync Job's whole job is done.
	//
	//     A service with no migrations declared that is started in this mode is
	//     an ERROR, not a no-op success: a Job enabled against a service that
	//     applies no DDL would report a migration that never happened, and the
	//     rollout would proceed believing the schema is current.
	if mode == modeMigrateOnly {
		if deps.Migrations == nil {
			return fmt.Errorf("%s=%s but this service declares no migrations — "+
				"nothing would be applied and the deploy would proceed as if it had",
				bootModeEnv, modeMigrateOnly)
		}
		log.InfoContext(ctx, "migrations applied; exiting", slog.String("mode", mode))
		return nil
	}

	// 5. Stores: the stack's components, in dependency order, or the
	//    database declared through Deps.
	stageStart = time.Now()
	if plan != nil {
		if err := app.startStack(ctx, plan, src); err != nil {
			return err
		}
		if v, ok := app.stack.Value(stack.Database); ok && v != nil {
			db, isDB := v.(dxsql.DB)
			if !isDB {
				return fmt.Errorf("stack: the database driver returned a %T, not a dxsql.DB", v)
			}
			app.DB, app.Tx = db, dxsql.NewManager(db)
		}
	}
	if deps.Postgres != nil && (plan == nil || !plan.Running(stack.Database)) {
		app.dbDeclared = true
		db, err := dxsql.Open(ctx, deps.Postgres.Config, dxsql.WithLogger(log))
		switch {
		case err != nil && deps.Postgres.Optional:
			log.WarnContext(ctx, "postgres unavailable — continuing degraded", dxlog.Err(err))
		case err != nil:
			return fmt.Errorf("connect postgres: %w", err)
		default:
			app.DB = db
			app.Tx = dxsql.NewManager(db)
			app.Health.Add("postgres", db)
			app.Closer("postgres", func(context.Context) error { db.Close(); return nil })
		}
	}

	stage(ctx, log, "components", time.Since(stageStart))

	// 6. The only service-specific step.
	stageStart = time.Now()
	handler, err := callWire(ctx, spec.Wire, app)
	if err != nil {
		return fmt.Errorf("wire: %w", err)
	}

	// 6a. The internal gRPC surface, if the service declares one. After Wire so
	//     the registrars can close over the object graph it built, and BEFORE
	//     serve so a misconfigured gRPC surface fails the boot rather than
	//     leaving the service half-listening.
	//
	//     It is handed the SAME workload verifier and the SAME internal-auth
	//     secret the HTTP side uses. Two identity configurations for one process
	//     would mean the P0-2 rollout could land on one transport and not the
	//     other, which is indistinguishable from it having landed.
	if spec.GRPC != nil {
		gsrv, gerr := callGRPC(spec.GRPC, app)
		if gerr != nil {
			return fmt.Errorf("grpc server: %w", gerr)
		}
		app.grpc = gsrv
	}
	stage(ctx, log, "wire", time.Since(stageStart))

	if app.tls, err = serverTLS(base.Server.TLS, spec.TLS); err != nil {
		return fmt.Errorf("server.tls: %w", err)
	}

	app.served = true
	return app.serve(ctx, handler, base)
}

// serve runs the HTTP server, the gRPC server and every worker, then shuts
// down in order.
//
// Shutdown order, all inside ONE time budget (server.shutdown_timeout):
//
//  0. readiness reports down; on a stop signal the listeners keep serving for
//     server.drain_delay so the load balancer stops routing here first;
//  1. HTTP and gRPC drain together (up to the 50% mark of the budget);
//  2. workers are cancelled and awaited (up to the 75% mark);
//  3. closers run in reverse registration order (always at least the last 25%).
func (a *App[C]) serve(ctx context.Context, handler http.Handler, base config.Base) error {
	g, gctx := errgroup.WithContext(ctx)
	a.group, a.groupCtx = g, gctx

	// Workers get a context cancelled independently of the server's, so the
	// server can drain BEFORE they stop pulling new work. WithoutCancel keeps
	// any trace or request values on ctx while dropping its cancellation.
	workerCtx, stopWorkers := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWorkers()

	for _, w := range a.workers {
		g.Go(func() error { return a.runWorker(workerCtx, w) })
	}

	srv := &http.Server{
		Addr:        addr(base.Server.Port),
		Handler:     handler,
		ReadTimeout: orDuration(base.Server.ReadTimeout, 15*time.Second),
		// Write and idle accept a NEGATIVE value meaning "no limit". A service
		// that streams needs exactly that, and Go spells no-limit as zero —
		// which is also what an unset config key produces, so without the
		// distinction there is no way to ask for it. An SSE stream would then
		// die at 30s in the HTTP server however the router is configured.
		WriteTimeout:      serverTimeout(base.Server.WriteTimeout, 30*time.Second),
		IdleTimeout:       serverTimeout(base.Server.IdleTimeout, 120*time.Second),
		ReadHeaderTimeout: 10 * time.Second,
	}

	g.Go(func() error {
		// version is explicit so the console format, which drops the static
		// service/version attributes, still says what started. In JSON the
		// pipeline writes it once.
		attrs := []slog.Attr{slog.String("addr", srv.Addr), slog.Bool("tls", a.tls != nil)}
		if a.Version != "" {
			attrs = append(attrs, slog.String("version", a.Version))
		}
		a.logger().LogAttrs(ctx, slog.LevelInfo, "listening", attrs...)
		var err error
		if a.tls != nil {
			srv.TLSConfig = a.tls
			err = srv.ListenAndServeTLS("", "") // the certificate is in TLSConfig
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http server: %w", err)
		}
		return nil
	})

	// The gRPC listener gets its OWN stop, not the errgroup's context. Sharing
	// gctx stopped it the instant a signal arrived — before the drain delay and
	// in parallel with nothing — so internal callers lost the replica while it
	// still reported ready. Now it keeps serving through the drain delay and
	// drains beside HTTP. It stays in the errgroup, so a failure to bind still
	// brings the process down.
	grpcCtx, stopGRPC := context.WithCancel(context.WithoutCancel(ctx))
	defer stopGRPC()
	grpcDone := make(chan struct{})
	if a.grpc != nil {
		g.Go(func() error {
			defer close(grpcDone)
			return a.grpc.Serve(grpcCtx)
		})
	} else {
		close(grpcDone)
	}

	// One line that says what this process is running, so an operator does not
	// have to reconstruct it from a dozen start-up lines.
	a.logStarted(ctx, srv.Addr)

	// Wait for a signal or the first worker failure.
	<-gctx.Done()

	// ctx is the signal context: if it is done, a stop was requested. If only
	// gctx is done, a server or worker failed.
	signalled := ctx.Err() != nil
	shutdownStarted := time.Now()
	cause := "stop signal"
	if !signalled {
		cause = "a server or worker failed"
	}
	// WithoutCancel, not Background: ctx is already done by now, so deriving
	// from it directly would give an expired context — but its values (trace
	// id, deployment metadata) are still worth carrying into the shutdown.
	logCtx := context.WithoutCancel(ctx)
	a.logger().InfoContext(logCtx, "shutting down", slog.String("cause", cause))

	// (0) Stop advertising readiness, then keep serving for drain_delay, so the
	//     load balancer has removed this replica before its listeners close.
	//     Closing first drops the requests routed during that propagation
	//     window — on every rollout. Skipped when a component failed: that
	//     replica should exit promptly, not linger.
	if a.Health != nil {
		a.Health.SetDraining()
	}
	if delay := base.Server.DrainDelay; signalled && delay > 0 {
		a.logger().InfoContext(logCtx, "reporting not-ready before closing the listener",
			slog.Duration("drain_delay", delay))
		time.Sleep(delay)
	}

	// ONE budget for everything below, not one per phase. Per-phase limits let
	// shutdown run to three times shutdown_timeout — 60 s by default, past
	// Kubernetes' default 30 s grace period, so SIGKILL landed before closers
	// ran and buffered audit and telemetry data was lost.
	//
	// The budget is split so a slow phase cannot starve the ones after it:
	// draining may use up to the 50% mark, waiting for workers runs to the 75%
	// mark, and closers always have at least the last 25%.
	budget := orDuration(base.Server.ShutdownTimeout, 20*time.Second)
	phaseStart := time.Now()
	drainDeadline := phaseStart.Add(budget / 2)
	workerDeadline := phaseStart.Add(budget * 3 / 4)
	closeDeadline := phaseStart.Add(budget)

	// (1) Drain HTTP and gRPC together. In-flight requests and calls finish —
	//     including any that are mid-write. Together rather than one after the
	//     other: they serve different callers, and draining one first would
	//     only spend the other's share of the budget waiting.
	shutCtx, cancel := context.WithDeadline(logCtx, drainDeadline)
	defer cancel()
	stopGRPC()
	if err := srv.Shutdown(shutCtx); err != nil {
		a.logger().WarnContext(shutCtx, "server did not drain cleanly", dxlog.Err(err))
	}
	if a.grpc != nil {
		select {
		case <-grpcDone:
		case <-shutCtx.Done():
			a.logger().WarnContext(logCtx, "grpc server did not drain within the budget")
		}
	}
	a.logger().InfoContext(logCtx, "http drained", slog.Duration("took", time.Since(phaseStart)))

	// (2) Only now stop the workers, so a consumer is not killed while the
	//     server is still accepting requests that depend on it.
	stopWorkers()
	phaseStart = time.Now()

	// Wait for in-flight work to finish, BOUNDED.
	//
	// Two defects lived here (ROADMAP P0-7 / review H-05):
	//
	//   - The error was logged and then discarded, and serve() ended in
	//     `return nil`. So a worker whose failure means the service is no
	//     longer doing its job — and a failure to BIND THE PORT, which arrives
	//     through this same errgroup — exited 0. Kubernetes reads that as
	//     Completed, not CrashLoopBackOff: a service that never started looks
	//     exactly like one that shut down cleanly.
	//   - It was the only phase outside the timeout budget, so a worker that
	//     never returns hung shutdown until SIGKILL.
	//
	// The error is captured, not returned yet: the closers below must still run
	// so infrastructure is released either way.
	workerErr := a.waitForWorkers(time.Until(workerDeadline))
	if workerErr == nil {
		a.logger().InfoContext(logCtx, "workers stopped", slog.Duration("took", time.Since(phaseStart)))
	}

	// (3) Close infrastructure, LIFO — the reverse of construction, so nothing
	//     is closed while something that depends on it is still open. Each
	//     close is logged, so the order and any slow resource are visible.
	closeCtx, cancelClose := context.WithDeadline(logCtx, closeDeadline)
	defer cancelClose()
	for i := len(a.closers) - 1; i >= 0; i-- {
		c := a.closers[i]
		start := time.Now()
		cCtx := closeCtx
		var cCancel context.CancelFunc
		if i == 0 && c.name == "observability" && closeCtx.Err() != nil {
			// Reserve a brief telemetry flush window even if an earlier closer
			// consumed the shared deadline.
			cCtx, cCancel = context.WithTimeout(logCtx, 2*time.Second)
		}
		err := c.fn(cCtx)
		if cCancel != nil {
			cCancel()
		}
		if err != nil {
			a.logger().WarnContext(cCtx, "closer failed", slog.String("name", c.name), dxlog.Err(err))
			continue
		}
		a.logger().InfoContext(cCtx, "closed", slog.String("name", c.name),
			slog.Duration("took", time.Since(start)))
	}

	if workerErr != nil {
		// Non-nil here means the process must exit non-zero. Run() prints it
		// and calls os.Exit(1).
		return workerErr
	}
	a.logger().InfoContext(logCtx, "stopped", slog.Duration("took", time.Since(shutdownStarted)))
	return nil
}

// stage logs one finished boot stage and how long it took, so a slow start
// can be read from the logs: which stage, and (from the component lines)
// which component.
func stage(ctx context.Context, log *slog.Logger, name string, took time.Duration) {
	log.InfoContext(ctx, "boot stage done", slog.String("stage", name), slog.Duration("took", took))
}

// closeAll runs the closers, newest first, for a boot that failed before
// serve took over shutdown.
func (a *App[C]) closeAll(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for i := len(a.closers) - 1; i >= 0; i-- {
		c := a.closers[i]
		if err := c.fn(ctx); err != nil {
			a.logger().WarnContext(ctx, "closer failed", slog.String("name", c.name), dxlog.Err(err))
		}
	}
	a.closers = nil
}

// logStarted writes one summary line once every server and worker has been
// launched: how long boot took, what is listening, which workers run, which
// readiness checks exist, and the order closers will run at shutdown.
func (a *App[C]) logStarted(ctx context.Context, httpAddr string) {
	workers := make([]string, 0, len(a.workers))
	for _, w := range a.workers {
		name := w.name
		if w.supervised {
			name += " (supervised)"
		}
		workers = append(workers, name)
	}
	closeOrder := make([]string, 0, len(a.closers))
	for i := len(a.closers) - 1; i >= 0; i-- {
		closeOrder = append(closeOrder, a.closers[i].name)
	}
	var critical, optional []string
	if a.Health != nil {
		critical, optional = a.Health.Names()
	}
	attrs := []slog.Attr{
		slog.String("http", httpAddr),
		slog.Bool("grpc", a.grpc != nil),
		slog.Any("workers", workers),
		slog.Any("readiness_critical", critical),
		slog.Any("readiness_optional", optional),
		slog.Any("close_order", closeOrder),
	}
	if !a.started.IsZero() {
		attrs = append([]slog.Attr{slog.Duration("boot", time.Since(a.started))}, attrs...)
	}
	a.logger().LogAttrs(ctx, slog.LevelInfo, "started", attrs...)
}

// waitForWorkers waits for the errgroup within the shutdown budget.
//
// A worker that ignores its context must not be able to hang the process: the
// budget expires, the failure is named, and shutdown continues. That is worse
// than a clean stop and better than hanging until SIGKILL, which produces no
// diagnosis at all.
func (a *App[C]) waitForWorkers(timeout time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- a.group.Wait() }()

	finished := func(err error) error {
		// context.Canceled is the NORMAL path: stopWorkers cancelled them.
		if err != nil && !errors.Is(err, context.Canceled) {
			a.logger().Error("worker stopped with an error", dxlog.Err(err))
			return err
		}
		return nil
	}
	// The budget left may already be zero or negative if the drain used its
	// whole share. Workers that have already finished must still count as
	// finished, so a ready result wins over an expired timer — select would
	// otherwise pick between them at random.
	if timeout <= 0 {
		timeout = time.Millisecond
	}
	select {
	case err := <-done:
		return finished(err)
	default:
	}
	select {
	case err := <-done:
		return finished(err)
	case <-time.After(timeout):
		a.logger().Error("workers did not stop within the shutdown budget",
			slog.Duration("timeout", timeout))
		return fmt.Errorf("workers did not stop within %s", timeout)
	}
}

// Variables rather than constants so tests can shorten them.
var (
	workerRetryBase = 500 * time.Millisecond
	workerRetryMax  = 30 * time.Second
	// workerHealthyRun is how long a supervised worker must run before a
	// failure counts as a fresh one. Without the reset, a worker that failed a
	// few times at start-up and then ran for days still waited the full
	// workerRetryMax after its next failure.
	workerHealthyRun = time.Minute
)

// runWorker runs a worker, restarting a supervised one with capped backoff.
func (a *App[C]) runWorker(ctx context.Context, w worker) error {
	// Every line logged under the worker's context names the worker.
	ctx = dxlog.With(ctx, slog.String("worker", w.name))
	if !w.supervised {
		if err := w.fn(ctx); err != nil && !errors.Is(err, context.Canceled) {
			return fmt.Errorf("worker %s: %w", w.name, err)
		}
		return nil
	}

	delay := workerRetryBase
	for {
		ranFrom := time.Now()
		err := w.fn(ctx)
		if ctx.Err() != nil {
			return nil // shutting down
		}
		if time.Since(ranFrom) >= workerHealthyRun {
			delay = workerRetryBase
		}
		if err == nil {
			// A Background worker runs until its context is cancelled; that
			// is its contract. Returning early is a consumer loop that exited
			// by mistake (a closed delivery channel, a broken select), and
			// leaving it stopped meant the service silently stopped consuming
			// while every probe stayed green. So it is restarted like a
			// failure, with the same backoff, which also rules out a busy loop.
			a.logger().WarnContext(ctx, "background worker returned early — restarting",
				slog.Duration("in", delay))
		} else {
			a.logger().ErrorContext(ctx, "background worker failed — restarting",
				slog.Duration("in", delay), dxlog.Err(err))
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		if delay *= 2; delay > workerRetryMax {
			delay = workerRetryMax
		}
	}
}

func addr(port int) string {
	if port == 0 {
		port = 8080
	}
	return fmt.Sprintf(":%d", port)
}

func orDuration(d, fallback time.Duration) time.Duration {
	if d <= 0 {
		return fallback
	}
	return d
}

// serverTimeout resolves a server timeout that a service may legitimately want
// switched OFF: zero takes the fallback, a negative value disables the limit.
//
// The asymmetry with orDuration is deliberate. Zero cannot mean "disabled"
// here because zero is what an unset mapstructure key produces, so a service
// that never mentioned write_timeout would silently get an unbounded one. A
// service that genuinely streams says so with -1.
func serverTimeout(d, fallback time.Duration) time.Duration {
	switch {
	case d == 0:
		return fallback
	case d < 0:
		return 0 // http.Server: no timeout
	default:
		return d
	}
}

// logger is the App's logger, falling back to the platform default logger.
func (a *App[C]) logger() *slog.Logger {
	if a.Logger != nil {
		return a.Logger
	}
	return slog.Default()
}
