package stack

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// Started is a running stack: the handles, and what to check and close.
type Started struct {
	plan   *Plan
	values map[Kind]any
	units  []startedUnit // in start order
}

type startedUnit struct {
	comp Component
	unit *Unit
}

// Start opens every component of the plan: one wave at a time, the
// components of a wave in parallel. A required component that fails stops
// the start: everything already open is closed again (newest first) and the
// error names the component. An optional one that fails is logged and left
// out; the application gets a nil handle for it.
func Start(ctx context.Context, plan *Plan, src Source, log *slog.Logger, service string) (*Started, error) {
	s := &Started{plan: plan, values: map[Kind]any{}}
	for _, wave := range plan.Levels {
		type result struct {
			comp Component
			unit *Unit
			err  error
			took time.Duration
		}
		results := make([]result, len(wave))
		var wg sync.WaitGroup
		for i, c := range wave {
			env := &Env{
				Logger: log, Service: service, Optional: c.Optional, src: src,
				section: c.Driver.section(), defaults: c.Driver.Defaults,
				deps: map[Kind]any{},
			}
			for _, need := range c.Driver.Needs {
				env.deps[need] = s.values[need]
			}
			wg.Go(func() {
				start := time.Now()
				u, err := open(ctx, c.Driver, env)
				results[i] = result{comp: c, unit: u, err: err, took: time.Since(start)}
			})
		}
		wg.Wait()

		var failed []error
		for _, r := range results {
			attrs := []any{slog.String("kind", string(r.comp.Kind)), slog.String("driver", r.comp.Driver.Name),
				slog.Duration("took", r.took)}
			switch {
			case r.err == nil:
				s.values[r.comp.Kind] = r.unit.Value
				s.units = append(s.units, startedUnit{comp: r.comp, unit: r.unit})
				log.InfoContext(ctx, "component started", attrs...)
			case r.comp.Optional:
				s.values[r.comp.Kind] = nil
				log.WarnContext(ctx, "optional component unavailable — continuing without it",
					append(attrs, slog.String("error", r.err.Error()))...)
			default:
				failed = append(failed, fmt.Errorf("start %s: %w", r.comp.Name(), r.err))
			}
		}
		if len(failed) > 0 {
			s.Stop(context.WithoutCancel(ctx), log)
			return nil, errors.Join(failed...)
		}
	}
	return s, nil
}

// open calls the driver, turning a panic into an error naming the driver: a
// third-party driver's bug must fail the boot, not crash it without context.
func open(ctx context.Context, d Driver, env *Env) (u *Unit, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("driver %s/%s panicked: %v", d.Kind, d.Name, r)
		}
	}()
	u, err = d.Open(ctx, env)
	if err == nil && u == nil {
		err = fmt.Errorf("driver %s/%s returned no unit", d.Kind, d.Name)
	}
	return u, err
}

// Plan is the plan this stack was started from.
func (s *Started) Plan() *Plan { return s.plan }

// Value returns kind's handle. ok is false when the kind is not part of the
// plan; a planned optional component that failed gives (nil, true).
func (s *Started) Value(k Kind) (v any, ok bool) {
	v, ok = s.values[k]
	return v, ok
}

// Each calls fn for every component that started, in start order, with its
// readiness check and closer (either may be nil). Bootstrap uses it to
// register health checks and shutdown hooks.
func (s *Started) Each(fn func(c Component, check, closeFn func(context.Context) error)) {
	for _, u := range s.units {
		fn(u.comp, u.unit.Check, u.unit.Close)
	}
}

// Stop closes every started component, newest first. Errors are logged, not
// returned: shutdown continues past a component that fails to close.
func (s *Started) Stop(ctx context.Context, log *slog.Logger) {
	for _, u := range slices.Backward(s.units) {
		if u.unit.Close == nil {
			continue
		}
		if err := u.unit.Close(ctx); err != nil {
			log.WarnContext(ctx, "component did not close cleanly",
				slog.String("component", u.comp.Name()), slog.String("error", err.Error()))
		}
	}
	s.units = nil
}

// NotEnabled builds the error for an application asking for kind when the
// plan does not run it.
func (s *Started) NotEnabled(k Kind) *NotEnabledError {
	return &NotEnabledError{Kind: k, Profile: s.plan.Profile.name, Available: s.plan.Profile.DriverNames(k)}
}
