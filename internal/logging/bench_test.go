package logging_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/datakaveri/dx-common-go/internal/logging"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// These benchmarks compare the slog pipeline with the zap logger it replaces,
// on the line a service writes most: a request line with a handful of
// attributes. Both write JSON to io.Discard with sampling off, so what is
// measured is the pipeline (correlation, error facts, redaction, encoding),
// not the disk. Run:
//
//	go test -run '^$' -bench . -benchmem ./logging/
//
// Results are recorded in dx-common-go-docs, platform/logging.

func oldZap() *zap.Logger {
	enc := zap.NewProductionEncoderConfig()
	enc.TimeKey = "ts"
	enc.EncodeTime = zapcore.ISO8601TimeEncoder
	core := zapcore.NewCore(zapcore.NewJSONEncoder(enc), zapcore.AddSync(io.Discard), zapcore.InfoLevel)
	return zap.New(logging.NewRedactingCore(core), zap.AddCaller()).
		With(zap.String("service", "bench"), zap.String("version", "v1"))
}

func newSlog(b *testing.B) *slog.Logger {
	off := false
	l, err := dxlog.New(dxlog.Config{Level: "info", Format: "json", Service: "bench", Version: "v1", Output: io.Discard, Sampling: &off})
	if err != nil {
		b.Fatal(err)
	}
	return l
}

func BenchmarkRequestLine(b *testing.B) {
	b.Run("zap", func(b *testing.B) {
		l := oldZap().With(zap.String("request_id", "3f2a"))
		b.ReportAllocs()
		for b.Loop() {
			l.Info("request",
				zap.String("method", "GET"), zap.String("path", "/iudx/v2/acl/policies"),
				zap.Int("status", 200), zap.Float64("duration_ms", 1.25), zap.Int("bytes", 512))
		}
	})
	b.Run("slog", func(b *testing.B) {
		l := newSlog(b)
		ctx := dxlog.With(context.Background(), slog.String("request_id", "3f2a"))
		b.ReportAllocs()
		for b.Loop() {
			l.LogAttrs(ctx, slog.LevelInfo, "request",
				slog.String("method", "GET"), slog.String("path", "/iudx/v2/acl/policies"),
				slog.Int("status", 200), slog.Float64("duration_ms", 1.25), slog.Int("bytes", 512))
		}
	})
}

func BenchmarkErrorLine(b *testing.B) {
	err := errors.New("dial tcp 10.0.0.7:5432: connection refused")
	b.Run("zap", func(b *testing.B) {
		l := oldZap()
		b.ReportAllocs()
		for b.Loop() {
			l.Error("request failed", zap.String("path", "/x"), zap.Int("status", 500), zap.Error(err))
		}
	})
	b.Run("slog", func(b *testing.B) {
		l := newSlog(b)
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			l.LogAttrs(ctx, slog.LevelError, "request failed", slog.String("path", "/x"), slog.Int("status", 500), dxlog.Err(err))
		}
	})
}

// A disabled level must cost next to nothing in either: debug lines stay in
// hot paths in production.
func BenchmarkDisabledDebug(b *testing.B) {
	b.Run("zap", func(b *testing.B) {
		l := oldZap()
		b.ReportAllocs()
		for b.Loop() {
			l.Debug("cache miss", zap.String("key", "k"), zap.Duration("took", time.Millisecond))
		}
	})
	b.Run("slog", func(b *testing.B) {
		l := newSlog(b)
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			l.LogAttrs(ctx, slog.LevelDebug, "cache miss", slog.String("key", "k"), slog.Duration("took", time.Millisecond))
		}
	})
}
