// Package scheduler is the old import path of the SDK's job scheduler, which
// now lives in platform/schedule. The types are aliases, so existing code
// builds unchanged; New still accepts a *zap.Logger, and WithSingleton still
// takes a *pgxpool.Pool and takes the same PostgreSQL advisory lock as before.
//
// New code: platform/schedule, with WithSingleton(app.Transactions()).
//
// This path is removed in roadmap Phase 6, after every service has moved off it.
package scheduler

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/datakaveri/dx-common-go/logging"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/schedule"
)

type (
	// Job is platform/schedule.Job.
	Job = schedule.Job
	// JobOption is platform/schedule.JobOption.
	JobOption = schedule.JobOption
	// Option is platform/schedule.Option.
	Option = schedule.Option
	// Runner is platform/schedule.Runner.
	Runner = schedule.Runner
)

// New constructs a Runner logging to logger (either logger type; nil logs to
// the platform logger).
func New[L logging.Compat](logger L, opts ...Option) *Runner {
	return schedule.New(logging.ToSlog(logger), opts...)
}

// WithSingleton guards a job with a non-blocking PostgreSQL advisory lock on
// pool, keyed by the job's name.
func WithSingleton(pool *pgxpool.Pool) JobOption {
	return schedule.WithSingleton(poolLocker{pool})
}

// poolLocker takes the advisory lock on one pooled connection: the lock is
// per session, so it must stay on the connection that took it.
type poolLocker struct{ pool *pgxpool.Pool }

func (l poolLocker) Lock(ctx context.Context, key string, fn func(context.Context) error) error {
	unlock, ok, err := tryAdvisoryLock(ctx, l.pool, lockKey(key))
	if err != nil {
		return err
	}
	if !ok {
		return dxsql.ErrLockHeld
	}
	defer unlock()
	return fn(ctx)
}
