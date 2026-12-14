package logging

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	perrors "github.com/datakaveri/dx-common-go/platform/errors"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/observability/log/logtest"
)

// A service that has not migrated logs through App.Log (ToZap of App.Logger).
// Its line must be the line a migrated service would write.
func TestToZapWritesThroughThePlatformPipeline(t *testing.T) {
	sl, rec := logtest.New(t)
	zl := ToZap(sl)

	zl.Warn("mail not sent",
		zap.String("delegation_id", "d-1"),
		zap.Int("attempt", 2),
		zap.Bool("final", true),
		zap.Duration("wait", 1500*time.Millisecond),
		zap.Strings("roles", []string{"a", "b"}),
		zap.Error(perrors.Dependency("dx-mail", "smtp:25", errors.New("refused"))),
		zap.String("password", "never-logged"),
	)
	sl.Warn("mail not sent",
		slog.String("delegation_id", "d-1"),
		slog.Int("attempt", 2),
		slog.Bool("final", true),
		slog.Duration("wait", 1500*time.Millisecond),
		slog.Any("roles", []string{"a", "b"}),
		dxlog.Err(perrors.Dependency("dx-mail", "smtp:25", errors.New("refused"))),
		slog.String("password", "never-logged"),
	)

	got := rec.Entries()
	require.Len(t, got, 2)
	assert.Equal(t, got[1].Attrs, got[0].Attrs, "zap via the bridge and slog write the same attributes")
	assert.Equal(t, "warn", got[0].Level)
	assert.Equal(t, "dx-mail", got[0].Str("dependency"), "a zap.Error gets the same error facts as dxlog.Err")
	assert.False(t, got[0].Has("password"), "redaction applies to bridged lines")
	assert.Regexp(t, `^logging/bridge_test\.go:\d+$`, got[0].Caller, "caller is the zap call site, not the bridge")
}

func TestToZapWithAndNamed(t *testing.T) {
	sl, rec := logtest.New(t)
	zl := ToZap(sl).Named("elasticrepo").With(zap.String("index", "items"))
	zl.Info("query done", zap.Namespace("stats"), zap.Int("hits", 3))

	e, ok := rec.Find("query done")
	require.True(t, ok)
	assert.Equal(t, "elasticrepo", e.Str("logger"), "zap's logger name keeps its key")
	assert.Equal(t, "items", e.Str("index"))
	assert.Equal(t, map[string]any{"hits": 3.0}, e.Attrs["stats"], "fields after a Namespace nest inside it")
}

func TestToZapLevels(t *testing.T) {
	var buf safeBuffer
	sl, err := dxlog.New(dxlog.Config{Level: "warn", Format: dxlog.FormatJSON, Output: &buf})
	require.NoError(t, err)
	zl := ToZap(sl)
	assert.False(t, zl.Core().Enabled(zapcore.InfoLevel), "the slog level gate decides")
	assert.True(t, zl.Core().Enabled(zapcore.WarnLevel))
	assert.True(t, zl.Core().Enabled(zapcore.DPanicLevel))
}

// ToSlog of a bridged zap logger gives back the original handler: no double
// encoding, no second pipeline.
func TestRoundTripUnwraps(t *testing.T) {
	sl, _ := logtest.New(t)
	assert.Same(t, sl.Handler(), ToSlog(ToZap(sl)).Handler())

	core, _ := observer.New(zapcore.DebugLevel)
	zl := zap.New(core)
	assert.Same(t, core, ToZap(ToSlog(zl)).Core(), "a wrapped zap core comes back as itself")
}

// A service's own zap logger, or a test's observer, still receives what SDK
// code (which now logs through slog) writes for it.
func TestToSlogDeliversToForeignZap(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	sl := ToSlog(zap.New(core))

	sl.With(slog.String("svc", "x")).WithGroup("req").Warn("job failed",
		slog.String("job", "drain"),
		slog.Duration("took", time.Second),
		slog.Group("g", slog.Int("n", 1)),
		dxlog.Err(errors.New("boom")),
	)

	entries := logs.All()
	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.WarnLevel, entries[0].Level)
	assert.Equal(t, "job failed", entries[0].Message)
	ctx := entries[0].ContextMap()
	assert.Equal(t, "x", ctx["svc"])
	req, _ := ctx["req"].(map[string]any)
	assert.Equal(t, "drain", req["job"])
	assert.Equal(t, time.Second, req["took"])
	assert.Equal(t, "boom", req["error"])
	assert.Equal(t, map[string]any{"n": int64(1)}, req["g"])
	assert.True(t, entries[0].Caller.Defined)
}

func TestToSlogNilMeansPlatformLogger(t *testing.T) {
	assert.Same(t, slog.Default(), ToSlog[*zap.Logger](nil))
	assert.Same(t, slog.Default(), ToSlog[*slog.Logger](nil))
	l := slog.New(slog.DiscardHandler)
	assert.Same(t, l, ToSlog(l))
}

// The HTTP stack no longer stores a logger in the context; From and FromOr
// must still produce lines that carry the request's correlation attributes.
func TestFromAndFromOrKeepRequestCorrelation(t *testing.T) {
	sl, rec := logtest.New(t)
	prev := slog.Default()
	slog.SetDefault(sl)
	t.Cleanup(func() { slog.SetDefault(prev) })

	ctx := dxlog.With(context.Background(), slog.String("request_id", "r-1"))
	From(ctx).Info("via From")
	FromOr(ctx, ToZap(sl)).Info("via FromOr")

	for _, msg := range []string{"via From", "via FromOr"} {
		e, ok := rec.Find(msg)
		require.True(t, ok, msg)
		assert.Equal(t, "r-1", e.Str("request_id"), msg)
	}

	stored := zap.NewNop()
	assert.Same(t, stored, From(Into(ctx, stored)), "a logger stored with Into still wins")
	plain := zap.NewNop()
	assert.Same(t, plain, FromOr(ctx, plain), "a non-bridged fallback is returned as is")
}

func TestErrorFieldsLeavesFactsToThePipeline(t *testing.T) {
	assert.Nil(t, ErrorFields(nil))
	fs := ErrorFields(perrors.Dependency("acl", "", errors.New("x")))
	require.Len(t, fs, 1)
	assert.Equal(t, zapcore.ErrorType, fs[0].Type)
}

// safeBuffer is an io.Writer for tests that do not read the output.
type safeBuffer struct{}

func (safeBuffer) Write(p []byte) (int, error) { return len(p), nil }
