package logging

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/datakaveri/dx-common-go/internal/logx"
	// The pipeline registers itself with logx in its init.
	_ "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// Compat is the set of logger types a bridged dx-common-go API accepts while
// the fleet moves from zap to slog. A function written
//
//	func NewPublisher[L logging.Compat](cfg Config, logger L) (*Publisher, error)
//
// is called unchanged by a service that still passes a *zap.Logger and by a
// migrated service that passes a *slog.Logger. When the last service has
// migrated, the type parameter becomes a plain *slog.Logger parameter and
// this type is deleted with the package.
//
// Deprecated: transitional. New code passes *slog.Logger.
type Compat interface {
	*zap.Logger | *slog.Logger
}

// ToSlog returns l as a *slog.Logger.
//
//   - A *slog.Logger is returned as is.
//   - A *zap.Logger made by ToZap (bootstrap's App.Log, New) is unwrapped back
//     to the slog logger it came from, so a line is encoded once.
//   - Any other *zap.Logger (a service's own zap.NewProduction, a test's
//     observer) is wrapped, so its lines still reach that zap core and a
//     test that observes them keeps passing.
//   - nil, of either type, means the platform logger: slog.Default(), which
//     bootstrap sets to App.Logger. A missing logger therefore logs; it no
//     longer drops lines silently, as the old zap.NewNop() fallbacks did.
//
// Deprecated: transitional. New code passes *slog.Logger.
func ToSlog[L Compat](l L) *slog.Logger {
	switch v := any(l).(type) {
	case *slog.Logger:
		if v != nil {
			return v
		}
	case *zap.Logger:
		if v != nil {
			if c, ok := v.Core().(*slogCore); ok {
				return slog.New(c.h)
			}
			// Behind the pipeline, so the zap logger's lines get the same
			// correlation, error facts and redaction as everyone's.
			return slog.New(logx.Wrap(&zapHandler{core: v.Core()}))
		}
	}
	return slog.Default()
}

// ToZap returns a *zap.Logger whose lines go through l's handler: the same
// pipeline, format and redaction as l. It is how bootstrap still offers
// App.Log to services that have not migrated, without a second logger.
//
// Lines logged through it carry no request context, because zap's API has
// none; use ToZapContext where a context is at hand.
//
// Deprecated: transitional. New code uses *slog.Logger.
func ToZap(l *slog.Logger) *zap.Logger {
	return ToZapContext(context.Background(), l)
}

// ToZapContext is ToZap with every line logged under ctx, so lines get the
// request_id, trace_id and other correlation attributes the platform put on
// ctx.
//
// Deprecated: transitional. New code uses *slog.Logger and the *Context
// methods.
func ToZapContext(ctx context.Context, l *slog.Logger) *zap.Logger {
	if l == nil {
		l = slog.Default()
	}
	if h, ok := logx.Unwrap(l.Handler()).(*zapHandler); ok {
		return zap.New(h.core, zap.AddCaller(), zap.AddStacktrace(zapcore.DPanicLevel))
	}
	return zap.New(&slogCore{h: l.Handler(), ctx: ctx}, zap.AddCaller(), zap.AddStacktrace(zapcore.DPanicLevel))
}

// ── zap → slog: a zapcore.Core that writes into a slog.Handler ───────────────

type slogCore struct {
	h   slog.Handler
	ctx context.Context
}

func (c *slogCore) Enabled(l zapcore.Level) bool { return c.h.Enabled(c.ctx, slogLevel(l)) }

func (c *slogCore) With(fs []zapcore.Field) zapcore.Core {
	h := c.h
	attrs, ns := zapAttrs(fs)
	if len(attrs) > 0 {
		h = h.WithAttrs(attrs)
	}
	// A zap.Namespace in With opens a group for every later field.
	for _, name := range ns {
		h = h.WithGroup(name)
	}
	return &slogCore{h: h, ctx: c.ctx}
}

func (c *slogCore) Check(e zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(e.Level) {
		return ce.AddCore(e, c)
	}
	return ce
}

func (c *slogCore) Write(e zapcore.Entry, fs []zapcore.Field) error {
	var pc uintptr
	if e.Caller.Defined {
		pc = e.Caller.PC
	}
	r := slog.NewRecord(e.Time, slogLevel(e.Level), e.Message, pc)
	if e.LoggerName != "" {
		r.AddAttrs(slog.String("logger", e.LoggerName))
	}
	attrs, ns := zapAttrs(fs)
	// Fields after an inline zap.Namespace nest inside it.
	if len(ns) > 0 {
		attrs = []slog.Attr{{Key: ns[0], Value: slog.GroupValue(attrs...)}}
	}
	r.AddAttrs(attrs...)
	if e.Stack != "" {
		r.AddAttrs(slog.String("stacktrace", e.Stack))
	}
	return c.h.Handle(c.ctx, r)
}

func (c *slogCore) Sync() error { return nil }

// zapAttrs converts zap fields to slog attributes. An error field stays an
// error value, so the platform pipeline adds its dependency/grpc_code facts
// exactly as it does for log.Err. Namespace fields are returned separately.
func zapAttrs(fs []zapcore.Field) (attrs []slog.Attr, namespaces []string) {
	for _, f := range fs {
		switch f.Type {
		case zapcore.SkipType:
			continue
		case zapcore.NamespaceType:
			namespaces = append(namespaces, f.Key)
			continue
		case zapcore.ErrorType:
			if err, ok := f.Interface.(error); ok {
				attrs = append(attrs, slog.Any(f.Key, err))
				continue
			}
		case zapcore.StringType:
			attrs = append(attrs, slog.String(f.Key, f.String))
			continue
		case zapcore.BoolType:
			attrs = append(attrs, slog.Bool(f.Key, f.Integer == 1))
			continue
		case zapcore.Int64Type, zapcore.Int32Type, zapcore.Int16Type, zapcore.Int8Type:
			attrs = append(attrs, slog.Int64(f.Key, f.Integer))
			continue
		case zapcore.DurationType:
			attrs = append(attrs, slog.Duration(f.Key, time.Duration(f.Integer)))
			continue
		}
		// Everything else (floats, unsigned, times, arrays, objects, Any)
		// goes through zap's own map encoder, which knows every field type.
		enc := zapcore.NewMapObjectEncoder()
		f.AddTo(enc)
		for k, v := range enc.Fields {
			attrs = append(attrs, slog.Any(k, v))
		}
	}
	return attrs, namespaces
}

func slogLevel(l zapcore.Level) slog.Level {
	switch {
	case l <= zapcore.DebugLevel:
		return slog.LevelDebug
	case l == zapcore.InfoLevel:
		return slog.LevelInfo
	case l == zapcore.WarnLevel:
		return slog.LevelWarn
	default: // error, dpanic, panic, fatal
		return slog.LevelError
	}
}

// ── slog → zap: a slog.Handler that writes into a zapcore.Core ───────────────

// zapHandler lets SDK code that now logs through slog still deliver to a zap
// logger a service handed it. That keeps a service's observer-based tests
// working until the service migrates.
type zapHandler struct {
	core zapcore.Core
}

func (h *zapHandler) Enabled(_ context.Context, l slog.Level) bool {
	return h.core.Enabled(zapLevel(l))
}

func (h *zapHandler) Handle(_ context.Context, r slog.Record) error {
	e := zapcore.Entry{Level: zapLevel(r.Level), Time: r.Time, Message: r.Message}
	if r.PC != 0 {
		f, _ := runtime.CallersFrames([]uintptr{r.PC}).Next()
		e.Caller = zapcore.NewEntryCaller(r.PC, f.File, f.Line, true)
	}
	ce := h.core.Check(e, nil)
	if ce == nil {
		return nil
	}
	fields := make([]zapcore.Field, 0, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		fields = append(fields, zapField(a))
		return true
	})
	ce.Write(fields...)
	return nil
}

func (h *zapHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	fields := make([]zapcore.Field, 0, len(attrs))
	for _, a := range attrs {
		fields = append(fields, zapField(a))
	}
	return &zapHandler{core: h.core.With(fields)}
}

func (h *zapHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &zapHandler{core: h.core.With([]zapcore.Field{zap.Namespace(name)})}
}

func zapField(a slog.Attr) zapcore.Field {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return zap.String(a.Key, v.String())
	case slog.KindInt64:
		return zap.Int64(a.Key, v.Int64())
	case slog.KindUint64:
		return zap.Uint64(a.Key, v.Uint64())
	case slog.KindFloat64:
		return zap.Float64(a.Key, v.Float64())
	case slog.KindBool:
		return zap.Bool(a.Key, v.Bool())
	case slog.KindDuration:
		return zap.Duration(a.Key, v.Duration())
	case slog.KindTime:
		return zap.Time(a.Key, v.Time())
	case slog.KindGroup:
		members := v.Group()
		return zap.Object(a.Key, zapcore.ObjectMarshalerFunc(func(enc zapcore.ObjectEncoder) error {
			for _, m := range members {
				zapField(m).AddTo(enc)
			}
			return nil
		}))
	}
	if err, ok := v.Any().(error); ok {
		return zap.NamedError(a.Key, err)
	}
	return zap.Any(a.Key, v.Any())
}

func zapLevel(l slog.Level) zapcore.Level {
	switch {
	case l < slog.LevelInfo:
		return zapcore.DebugLevel
	case l < slog.LevelWarn:
		return zapcore.InfoLevel
	case l < slog.LevelError:
		return zapcore.WarnLevel
	default:
		return zapcore.ErrorLevel
	}
}

// AsZap returns l as a *zap.Logger for the legacy packages, which still log
// through zap internally until they are deleted (roadmap Phase 6).
//
//   - A non-nil *zap.Logger is returned as is, with its name and options.
//   - A *slog.Logger is bridged with ToZap: its lines go through its handler.
//   - nil, of either type, means the platform logger (slog.Default, which
//     bootstrap sets to App.Logger) bridged to zap. It replaces the old
//     zap.NewNop() fallbacks, so a legacy component given no logger still
//     logs instead of dropping its lines.
//
// Deprecated: transitional, for SDK-internal use by the legacy packages.
func AsZap[L Compat](l L) *zap.Logger {
	if z, ok := any(l).(*zap.Logger); ok && z != nil {
		return z
	}
	return ToZap(ToSlog(l))
}
