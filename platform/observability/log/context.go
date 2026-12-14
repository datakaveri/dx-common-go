package log

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

type ctxKey struct{}

// With returns a context whose log lines carry attrs. Every *Context call
// made with the returned context, or a context derived from it, writes them
// as top-level attributes.
//
// It is for boundary code: the place a request, message or job enters the
// process. The platform already calls it in the HTTP stack (request_id,
// user_id), the gRPC interceptors (request_id), event consumers (message_id,
// routing_key) and job runners (job). A service calls it only at a boundary
// of its own, such as a background loop:
//
//	ctx = dxlog.With(ctx, slog.String("job", "vm-session-sweep"))
//
// A later With with the same key replaces the earlier value. Values are
// redacted like any other attribute.
func With(ctx context.Context, attrs ...slog.Attr) context.Context {
	if len(attrs) == 0 {
		return ctx
	}
	prev, _ := ctx.Value(ctxKey{}).([]slog.Attr)
	next := make([]slog.Attr, len(prev), len(prev)+len(attrs))
	copy(next, prev)
	for _, a := range attrs {
		if a.Key == "" {
			continue
		}
		replaced := false
		for i := range next {
			if next[i].Key == a.Key {
				next[i] = a
				replaced = true
				break
			}
		}
		if !replaced {
			next = append(next, a)
		}
	}
	return context.WithValue(ctx, ctxKey{}, next)
}

// Lookup returns the value With put on ctx under key, such as "request_id".
// For code that passes correlation on to another process (the gRPC client
// sends request_id to the service it calls); a log line gets these values
// without asking.
func Lookup(ctx context.Context, key string) (slog.Value, bool) {
	attrs, _ := ctx.Value(ctxKey{}).([]slog.Attr)
	for _, a := range attrs {
		if a.Key == key {
			return a.Value, true
		}
	}
	return slog.Value{}, false
}

// correlation returns the attributes the context contributes to a line: those
// added with With, then trace_id and span_id when a span is active. A key the
// line already has is skipped, so an explicit attribute wins and no key is
// written twice.
func correlation(ctx context.Context, body []slog.Attr) []slog.Attr {
	fromCtx, _ := ctx.Value(ctxKey{}).([]slog.Attr)
	sc := trace.SpanContextFromContext(ctx)
	if len(fromCtx) == 0 && !sc.IsValid() {
		return nil
	}
	out := make([]slog.Attr, 0, len(fromCtx)+2)
	for _, a := range fromCtx {
		if !hasKey(body, a.Key) {
			out = appendClean(out, a)
		}
	}
	if sc.IsValid() {
		if !hasKey(body, "trace_id") {
			out = append(out, slog.String("trace_id", sc.TraceID().String()))
		}
		if !hasKey(body, "span_id") {
			out = append(out, slog.String("span_id", sc.SpanID().String()))
		}
	}
	return out
}

func hasKey(attrs []slog.Attr, key string) bool {
	for _, a := range attrs {
		if a.Key == key {
			return true
		}
	}
	return false
}
