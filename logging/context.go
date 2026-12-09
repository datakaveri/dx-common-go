package logging

import (
	"context"

	"go.uber.org/zap"
)

type ctxKey struct{}

// Into returns a context carrying l, for From to return.
//
// Deprecated: no logger is stored in a context any more. Boundary code adds
// correlation attributes with platform/observability/log.With, and code logs
// with an injected *slog.Logger and its *Context methods.
func Into(ctx context.Context, l *zap.Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// From returns the logger stored by Into. When there is none it returns the
// platform logger bound to ctx, so a line still carries the request_id and
// trace_id the platform put on the context. (Before the slog pipeline, the
// HTTP stack stored a request-bound logger with Into; it no longer does, and
// this keeps From's output the same.)
//
// Deprecated: inject a *slog.Logger and use its *Context methods.
func From(ctx context.Context) *zap.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*zap.Logger); ok {
		return l
	}
	return ToZapContext(ctx, nil)
}

// FromOr returns the logger stored by Into, or fallback. A fallback built by
// the bridge (bootstrap's App.Log, New) is re-bound to ctx, so its lines carry
// the request's correlation attributes as they did when the HTTP stack stored
// a logger.
//
// Deprecated: inject a *slog.Logger and use its *Context methods.
func FromOr(ctx context.Context, fallback *zap.Logger) *zap.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*zap.Logger); ok {
		return l
	}
	if fallback != nil {
		if c, ok := fallback.Core().(*slogCore); ok {
			return zap.New(&slogCore{h: c.h, ctx: ctx}, zap.AddCaller())
		}
	}
	return fallback
}
