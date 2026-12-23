package log

import (
	"context"
	"log/slog"
	"net/http"
)

// pipeline is the slog.Handler behind every platform logger. It runs the
// stages documented on the package in order and hands the finished record to
// the backend.
//
// It does not forward WithAttrs or WithGroup to the backend. It keeps them in
// pre instead and builds the record's final shape itself in Handle. Two
// reasons:
//
//   - Static and correlation attributes (service, request_id, trace_id …)
//     are added per record, skipping any key the line already has, so no key
//     is ever written twice. They must also stay top-level when the logger has
//     an open group: if the groups lived in the backend, anything added at
//     Handle time would land inside them.
//   - Redaction and error expansion must see every attribute, including those
//     attached earlier with With. Here they are cleaned once, eagerly, when
//     attached (an unredacted With would leak on every later line), and record
//     attributes are cleaned when the record arrives.
type pipeline struct {
	next    slog.Handler // the backend
	level   slog.Leveler // nil: the backend decides (a wrapped foreign handler)
	sampler *sampler     // nil = no sampling
	static  []slog.Attr  // service and version, on every line
	pre     []groupOrAttrs
}

// groupOrAttrs is one WithGroup or WithAttrs call, in call order.
type groupOrAttrs struct {
	group string      // set for WithGroup
	attrs []slog.Attr // set for WithAttrs; already cleaned
}

func newPipeline(backend slog.Handler, level slog.Leveler, sampling bool, static []slog.Attr) *pipeline {
	p := &pipeline{next: backend, level: level, static: static}
	if sampling {
		p.sampler = newSampler()
	}
	return p
}

// Enabled is the level gate.
func (p *pipeline) Enabled(ctx context.Context, l slog.Level) bool {
	if p.level == nil {
		return p.next.Enabled(ctx, l)
	}
	return l >= p.level.Level()
}

// Handle runs one record through the pipeline.
func (p *pipeline) Handle(ctx context.Context, r slog.Record) error { //nolint:contextcheck // a nil context has nothing to inherit
	if ctx == nil {
		ctx = context.Background()
	}
	if p.sampler != nil && !p.sampler.allow(r.Level, r.Message, r.Time) {
		return nil
	}

	var own []slog.Attr
	if n := r.NumAttrs(); n > 0 {
		own = make([]slog.Attr, 0, n)
		r.Attrs(func(a slog.Attr) bool {
			own = appendClean(own, a)
			return true
		})
	}
	body := nest(p.pre, own)

	out := slog.NewRecord(r.Time, r.Level, maskBearer(r.Message), r.PC)
	for _, a := range p.static {
		if !hasKey(body, a.Key) {
			out.AddAttrs(a)
		}
	}
	out.AddAttrs(correlation(ctx, body)...)
	out.AddAttrs(body...)
	return p.next.Handle(ctx, out)
}

// WithAttrs cleans attrs now and remembers them.
func (p *pipeline) WithAttrs(attrs []slog.Attr) slog.Handler {
	var clean []slog.Attr
	for _, a := range attrs {
		clean = appendClean(clean, a)
	}
	if len(clean) == 0 {
		return p
	}
	return p.with(groupOrAttrs{attrs: clean})
}

// WithGroup opens a group that later attributes are written inside.
func (p *pipeline) WithGroup(name string) slog.Handler {
	if name == "" {
		return p
	}
	return p.with(groupOrAttrs{group: name})
}

func (p *pipeline) with(g groupOrAttrs) *pipeline {
	c := *p
	// Full slice expression so two loggers derived from one parent never
	// write into the same backing array.
	c.pre = append(p.pre[:len(p.pre):len(p.pre)], g)
	return &c
}

// nest builds the record's attributes from the remembered With calls and the
// record's own attributes. Attributes attached after WithGroup("g") belong
// inside g, and so do the record's own attributes. A group that ends up empty
// is left out, as slog requires.
func nest(pre []groupOrAttrs, own []slog.Attr) []slog.Attr {
	inner := own
	for i := len(pre) - 1; i >= 0; i-- {
		g := pre[i]
		if g.group == "" {
			merged := make([]slog.Attr, 0, len(g.attrs)+len(inner))
			merged = append(merged, g.attrs...)
			inner = append(merged, inner...)
			continue
		}
		if len(inner) == 0 {
			continue
		}
		inner = []slog.Attr{{Key: g.group, Value: slog.GroupValue(inner...)}}
	}
	return inner
}

// appendClean resolves, filters and masks one attribute and appends the
// result. It is the single place an attribute's value is inspected:
//
//   - a LogValuer is resolved, so redaction sees the real value;
//   - an empty attribute is dropped, and a group with an empty key is inlined
//     (slog's rules);
//   - a denylisted key is dropped, however deeply it is nested;
//   - an error is written as its message, with any bearer credential masked;
//     under the key "error" its facts follow (errfacts.go);
//   - a string has any bearer credential masked.
func appendClean(dst []slog.Attr, a slog.Attr) []slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return dst
	}
	if a.Value.Kind() == slog.KindGroup {
		members := a.Value.Group()
		if a.Key == "" {
			for _, m := range members {
				dst = appendClean(dst, m)
			}
			return dst
		}
		if prohibited(a.Key) {
			return dst
		}
		var inner []slog.Attr
		for _, m := range members {
			inner = appendClean(inner, m)
		}
		if len(inner) == 0 {
			return dst
		}
		return append(dst, slog.Attr{Key: a.Key, Value: slog.GroupValue(inner...)})
	}
	if prohibited(a.Key) {
		return dst
	}
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(maskBearer(a.Value.String()))
	case slog.KindAny:
		switch v := a.Value.Any().(type) {
		case error:
			if v != nil {
				dst = append(dst, slog.String(a.Key, maskBearer(v.Error())))
				if a.Key == ErrorKey {
					dst = appendErrorFacts(dst, v)
				}
				return dst
			}
		case http.Header:
			return appendCleanGroupMapSlice(dst, a.Key, map[string][]string(v))
		case map[string][]string:
			return appendCleanGroupMapSlice(dst, a.Key, v)
		case map[string]string:
			return appendCleanGroupMapString(dst, a.Key, v)
		case map[string]any:
			return appendCleanGroupMapAny(dst, a.Key, v)
		}
	}
	return append(dst, a)
}

func appendCleanGroupMapSlice(dst []slog.Attr, key string, m map[string][]string) []slog.Attr {
	var inner []slog.Attr
	for k, vals := range m {
		if prohibited(k) {
			continue
		}
		cleaned := make([]string, len(vals))
		for i, s := range vals {
			cleaned[i] = maskBearer(s)
		}
		inner = append(inner, slog.Any(k, cleaned))
	}
	if len(inner) == 0 {
		return dst
	}
	return append(dst, slog.Attr{Key: key, Value: slog.GroupValue(inner...)})
}

func appendCleanGroupMapString(dst []slog.Attr, key string, m map[string]string) []slog.Attr {
	var inner []slog.Attr
	for k, v := range m {
		inner = appendClean(inner, slog.String(k, v))
	}
	if len(inner) == 0 {
		return dst
	}
	return append(dst, slog.Attr{Key: key, Value: slog.GroupValue(inner...)})
}

func appendCleanGroupMapAny(dst []slog.Attr, key string, m map[string]any) []slog.Attr {
	var inner []slog.Attr
	for k, v := range m {
		inner = appendClean(inner, slog.Any(k, v))
	}
	if len(inner) == 0 {
		return dst
	}
	return append(dst, slog.Attr{Key: key, Value: slog.GroupValue(inner...)})
}
