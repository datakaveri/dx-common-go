package schedule

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"runtime/debug"
	"sync"
	"time"

	"log/slog"

	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// Option configures a Runner at construction time. None are defined yet;
// the parameter exists so New's signature doesn't need to change when one is.
type Option func(*Runner)

// JobOption configures one Job's registration.
type JobOption func(*registeredJob)

// WithSingleton guards j with a non-blocking lock keyed by Job.Name (pass
// App.Transactions() for a PostgreSQL advisory lock): when several replicas
// share the database and register the same job,
// only the replica that wins the try-lock on a given tick actually runs —
// the rest skip that tick (counted in scheduler_skipped_singleton_total)
// rather than piling up behind a blocking lock.
func WithSingleton(locker Locker) JobOption {
	return func(rj *registeredJob) { rj.locker = locker }
}

// Locker runs fn holding a named lock, or returns dxsql.ErrLockHeld at once
// when another holder has it. dxsql.Manager (App.Transactions()) is one: a
// session-level PostgreSQL advisory lock keyed by an FNV-64a hash of the name,
// the same key the legacy scheduler used, so old and new replicas exclude each
// other during a rolling deploy.
type Locker interface {
	Lock(ctx context.Context, key string, fn func(context.Context) error) error
}

type registeredJob struct {
	job    Job
	locker Locker
	kick   chan struct{}
}

// Runner runs registered Jobs on their own interval until Start's context is
// cancelled. Register every job before calling Start; Register after Start
// has begun is not supported.
type Runner struct {
	logger *slog.Logger
	jobs   []*registeredJob
}

// New constructs a Runner. A nil logger logs to slog.Default().
func New(logger *slog.Logger, opts ...Option) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	r := &Runner{logger: logger}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Register adds j to the set of jobs Start will run. Panics on a
// non-positive Every or a duplicate Name — both are programmer errors,
// caught at startup rather than surfacing as a silently-broken scheduler.
func (r *Runner) Register(j Job, opts ...JobOption) {
	if j.Every <= 0 {
		panic("scheduler: Job.Every must be positive: " + j.Name)
	}
	for _, existing := range r.jobs {
		if existing.job.Name == j.Name {
			panic("scheduler: duplicate job name: " + j.Name)
		}
	}
	rj := &registeredJob{job: j, kick: make(chan struct{}, 1)}
	for _, opt := range opts {
		opt(rj)
	}
	r.jobs = append(r.jobs, rj)
}

// Kick requests an immediate out-of-cycle run of the named job (coalesces
// with any already-pending kick for that job). No-op if name isn't
// registered.
func (r *Runner) Kick(name string) {
	for _, rj := range r.jobs {
		if rj.job.Name == name {
			select {
			case rj.kick <- struct{}{}:
			default:
			}
			return
		}
	}
}

// Start runs every registered job on its own goroutine until ctx is
// cancelled, then waits for all in-flight runs to finish before returning.
func (r *Runner) Start(ctx context.Context) error {
	var wg sync.WaitGroup
	for _, rj := range r.jobs {
		wg.Add(1)
		go func(rj *registeredJob) {
			defer wg.Done()
			r.runLoop(ctx, rj)
		}(rj)
	}
	wg.Wait()
	return nil
}

func (r *Runner) runLoop(ctx context.Context, rj *registeredJob) {
	if rj.job.Jitter > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(rand.Int63n(int64(rj.job.Jitter)))): //nolint:gosec // G404: non-crypto scheduling jitter; math/rand is correct
		}
	}

	ticker := time.NewTicker(rj.job.Every)
	defer ticker.Stop()

	for {
		r.runOnce(ctx, rj)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-rj.kick:
		}
	}
}

func (r *Runner) runOnce(ctx context.Context, rj *registeredJob) {
	runCtx := ctx
	if rj.job.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, rj.job.Timeout)
		defer cancel()
	}
	runCtx = dxlog.With(runCtx, slog.String("job", rj.job.Name))

	if rj.locker == nil {
		r.run(runCtx, rj)
		return
	}
	// The run happens inside the lock; its own error is handled by run, so
	// what Lock returns is only about the lock.
	err := rj.locker.Lock(runCtx, rj.job.Name, func(ctx context.Context) error {
		r.run(ctx, rj)
		return nil
	})
	switch {
	case err == nil:
	case errors.Is(err, dxsql.ErrLockHeld):
		skippedSingletonTotal.WithLabelValues(rj.job.Name).Inc()
	default:
		r.logger.ErrorContext(runCtx, "scheduler: advisory lock check failed", dxlog.Err(err))
	}
}

// run is one run of the job: span, metrics, and the log line on failure.
func (r *Runner) run(ctx context.Context, rj *registeredJob) {
	// One span per run (new root — a tick has no inbound trace), so a job's work
	// and any dependency spans it creates are a navigable trace, and a failure
	// is a failed trace. Started AFTER the singleton lock so a skipped tick
	// produces no span.
	spanCtx, span := startJobSpan(ctx, rj.job.Name)
	start := time.Now()
	err := runProtected(spanCtx, rj.job)
	duration := time.Since(start)
	endJobSpan(span, err)

	runsTotal.WithLabelValues(rj.job.Name).Inc()
	durationSeconds.WithLabelValues(rj.job.Name).Observe(duration.Seconds())
	if err == nil {
		return
	}
	failuresTotal.WithLabelValues(rj.job.Name).Inc()
	took := slog.Int64("duration_ms", duration.Milliseconds())
	var pe *panicError
	switch {
	case errors.As(err, &pe):
		r.logger.ErrorContext(ctx, "scheduler: job panicked", took,
			slog.Any("panic", pe.value), slog.String("stack", string(pe.stack)))
	case dxlog.IsDependencyFailure(err):
		// A dependency being down is retried by the next tick; WARN, so a
		// minute-by-minute job does not page anyone for an outage elsewhere.
		r.logger.WarnContext(ctx, "scheduler: job failed: dependency unavailable", took, dxlog.Err(err))
	default:
		r.logger.ErrorContext(ctx, "scheduler: job failed", took, dxlog.Err(err))
	}
}

// panicError is a recovered job panic, carrying the stack of the panic site.
type panicError struct {
	job   string
	value any
	stack []byte
}

func (e *panicError) Error() string {
	return fmt.Sprintf("scheduler: job %q panicked: %v", e.job, e.value)
}

// runProtected calls job.Run, converting a panic into an error so one
// failing job can never take down the process or another job's loop.
func runProtected(ctx context.Context, job Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &panicError{job: job.Name, value: p, stack: debug.Stack()}
		}
	}()
	return job.Run(ctx)
}
