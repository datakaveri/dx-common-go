package log

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/slogtest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	perrors "github.com/datakaveri/dx-common-go/platform/errors"
)

// newJSON returns a debug logger writing JSON, unsampled, into a buffer.
func newJSON(t *testing.T) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	off := false
	l, err := New(Config{Level: "debug", Format: FormatJSON, Service: "dx-svc", Version: "v1.2.3", Output: &buf, Sampling: &off})
	require.NoError(t, err)
	return l, &buf
}

// lines decodes every JSON line in buf.
func lines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m), line)
		out = append(out, m)
	}
	return out
}

// ── Field shape: identical to the zap logger it replaces ─────────────────────

// tsPattern is zap's ISO8601 encoder output, e.g. 2026-12-09T16:44:43.767+0530.
var tsPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}(Z|[+-]\d{4})$`)

// TestJSONShapeMatchesZap pins the JSON line to what platform/bootstrap's zap
// logger wrote before slog. The expected maps were captured from that logger
// (bootstrap.newLogger at commit bcc86f1) with the same calls. Dashboards, the
// collector's json_parser and the Elasticsearch template read these keys, so a
// change here is a breaking change for operations, not a refactor.
func TestJSONShapeMatchesZap(t *testing.T) {
	l, buf := newJSON(t)
	ctx := context.Background()

	l.InfoContext(ctx, "order created",
		slog.String("order_id", "o-1"), slog.Int("count", 3), slog.Bool("ok", true),
		slog.Duration("wait", 1500*time.Millisecond), slog.Float64("duration_ms", 12.3))
	l.WarnContext(ctx, "send failed; will retry", Err(errors.New("boom")))
	l.DebugContext(ctx, "probe")
	l.ErrorContext(ctx, "request failed", slog.Any("roles", []string{"a", "b"}), slog.Any("m", map[string]int{"x": 1}))
	l.With(slog.String("request_id", "r-1")).InfoContext(ctx, "with field",
		slog.String("authorization", "Bearer abc.def"), slog.String("note", "Bearer abc.def"))

	// Captured from zap; ts and caller are checked by pattern below.
	want := []map[string]any{
		{"level": "info", "msg": "order created", "service": "dx-svc", "version": "v1.2.3", "order_id": "o-1", "count": 3.0, "ok": true, "wait": 1.5, "duration_ms": 12.3},
		{"level": "warn", "msg": "send failed; will retry", "service": "dx-svc", "version": "v1.2.3", "error": "boom"},
		{"level": "debug", "msg": "probe", "service": "dx-svc", "version": "v1.2.3"},
		{"level": "error", "msg": "request failed", "service": "dx-svc", "version": "v1.2.3", "roles": []any{"a", "b"}, "m": map[string]any{"x": 1.0}},
		{"level": "info", "msg": "with field", "service": "dx-svc", "version": "v1.2.3", "request_id": "r-1", "note": "bearer ***"},
	}

	got := lines(t, buf)
	require.Len(t, got, len(want))
	for i := range want {
		assert.Regexp(t, tsPattern, got[i]["ts"], "line %d ts", i)
		assert.Regexp(t, `^log/log_test\.go:\d+$`, got[i]["caller"], "line %d caller is dir/file:line of the call site", i)
		delete(got[i], "ts")
		delete(got[i], "caller")
		assert.Equal(t, want[i], got[i], "line %d", i)
	}
}

func TestVersionOmittedWhenEmpty(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Config{Format: FormatJSON, Service: "svc", Output: &buf})
	require.NoError(t, err)
	l.Info("x")
	m := lines(t, &buf)[0]
	assert.Equal(t, "svc", m["service"])
	assert.NotContains(t, m, "version")
}

func TestConsoleFormat(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Config{Format: FormatConsole, Service: "svc", Version: "v1", Output: &buf})
	require.NoError(t, err)
	l.Info("order created", slog.String("order_id", "o-1"), slog.Duration("wait", 1500*time.Millisecond))

	out := buf.String()
	assert.Regexp(t, `^time=\d{2}:\d{2}:\d{2}\.\d{3} level=INFO caller=log/log_test\.go:\d+ msg="order created" order_id=o-1 wait=1\.5s\n$`, out)
	assert.NotContains(t, out, "service=", "the text format leaves service/version out")
}

func TestAutoFormatIsJSONWhenNotATerminal(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Config{Output: &buf})
	require.NoError(t, err)
	l.Info("x")
	assert.True(t, json.Valid(bytes.TrimSpace(buf.Bytes())), buf.String())
}

// ── Levels ───────────────────────────────────────────────────────────────────

func TestLevels(t *testing.T) {
	cases := map[string]slog.Level{
		"": slog.LevelInfo, "info": slog.LevelInfo, " INFO ": slog.LevelInfo,
		"debug": slog.LevelDebug, "warn": slog.LevelWarn, "warning": slog.LevelWarn,
		"error": slog.LevelError, "fatal": slog.LevelError,
	}
	for in, want := range cases {
		got, err := parseLevel(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := New(Config{Level: "verbose"})
	assert.ErrorContains(t, err, `unknown level "verbose"`)
}

func TestLevelGate(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Config{Level: "warn", Format: FormatJSON, Output: &buf})
	require.NoError(t, err)
	l.Info("dropped")
	l.Warn("kept")
	got := lines(t, &buf)
	require.Len(t, got, 1)
	assert.Equal(t, "kept", got[0]["msg"])
	assert.False(t, l.Enabled(context.Background(), slog.LevelInfo))
}

// ── Handler conformance (the standard library's own test suite) ──────────────

// TestSlogConformance runs testing/slogtest, the standard library's test of
// what every slog.Handler must do (groups, inlining, empty attrs, zero time,
// LogValuer resolution …). A pipeline that passes it behaves like any other
// handler to code that logs.
func TestSlogConformance(t *testing.T) {
	var buf bytes.Buffer
	newHandler := func(*testing.T) slog.Handler {
		buf.Reset()
		off := false
		l, err := New(Config{Level: "debug", Format: FormatJSON, Output: &buf, Sampling: &off})
		require.NoError(t, err)
		return l.Handler()
	}
	result := func(t *testing.T) map[string]any {
		var m map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &m), buf.String())
		// slogtest looks for slog's built-in key names; the fleet shape
		// renames them.
		if ts, ok := m["ts"]; ok {
			m[slog.TimeKey] = ts
			delete(m, "ts")
		}
		delete(m, "caller")
		return m
	}
	slogtest.Run(t, newHandler, result)
}

// ── Redaction (S13.2) ────────────────────────────────────────────────────────

func TestRedaction(t *testing.T) {
	l, buf := newJSON(t)
	ctx := With(context.Background(), slog.String("token", "ctx-secret"), slog.String("request_id", "r-1"))

	l.With(slog.String("Authorization", "Bearer with-secret")). //nolint:sloglint // the header name as a caller would write it is the case under test
		InfoContext(ctx, "call with Bearer msg-secret",
			slog.String("password", "pw-secret"),
			slog.Group("req", slog.String("cookie", "c-secret"), slog.String("url", "/x")),
			slog.Any("detail", errors.New("upstream said Bearer err-secret")),
			slog.String("note", "header was Bearer note-secret"),
			slog.Any("lazy", lazy{slog.StringValue("Bearer lazy-secret")}),
		)

	out := buf.String()
	for _, secret := range []string{"ctx-secret", "with-secret", "msg-secret", "pw-secret", "c-secret", "err-secret", "note-secret", "lazy-secret"} {
		assert.NotContains(t, out, secret)
	}
	for _, key := range []string{`"token"`, `"Authorization"`, `"password"`, `"cookie"`} {
		assert.NotContains(t, out, key, "a prohibited key never reaches the line")
	}
	m := lines(t, buf)[0]
	assert.Equal(t, "call with bearer ***", m["msg"])
	assert.Equal(t, map[string]any{"url": "/x"}, m["req"])
	assert.Equal(t, "upstream said bearer ***", m["detail"])
	assert.Equal(t, "header was bearer ***", m["note"])
	assert.Equal(t, "bearer ***", m["lazy"])
	assert.Equal(t, "r-1", m["request_id"])
}

type lazy struct{ v slog.Value }

func (l lazy) LogValue() slog.Value { return l.v }

// ── Context correlation ──────────────────────────────────────────────────────

func TestWithAddsCorrelation(t *testing.T) {
	l, buf := newJSON(t)
	ctx := With(context.Background(), slog.String("request_id", "r-1"), slog.String("user_id", "u-1"))
	ctx = With(ctx, slog.String("request_id", "r-2")) // replaces
	l.WithGroup("g").InfoContext(ctx, "inside", slog.String("k", "v"))
	l.InfoContext(ctx, "explicit wins", slog.String("user_id", "u-explicit"))
	l.Info("no context")

	got := lines(t, buf)
	assert.Equal(t, "r-2", got[0]["request_id"], "correlation stays top-level even under a group")
	assert.Equal(t, "u-1", got[0]["user_id"])
	assert.Equal(t, map[string]any{"k": "v"}, got[0]["g"])
	assert.Equal(t, "u-explicit", got[1]["user_id"], "an explicit attribute wins and the key is written once")
	assert.Equal(t, 1, strings.Count(strings.Split(buf.String(), "\n")[1], `"user_id"`))
	assert.NotContains(t, got[2], "request_id")
}

func TestTraceIDs(t *testing.T) {
	l, buf := newJSON(t)
	tid, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	sid, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled,
	}))
	l.InfoContext(ctx, "traced")
	l.InfoContext(context.Background(), "untraced")

	got := lines(t, buf)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", got[0]["trace_id"])
	assert.Equal(t, "00f067aa0ba902b7", got[0]["span_id"])
	assert.NotContains(t, got[1], "trace_id", "absent, not empty, without a span")
}

// ── Errors ───────────────────────────────────────────────────────────────────

func TestErrFacts(t *testing.T) {
	l, buf := newJSON(t)
	ctx := context.Background()

	dep := perrors.Dependency("dx-user", "dx-user-go:9090", status.Error(codes.Unavailable, "connection refused"))
	l.WarnContext(ctx, "lookup failed", Err(fmt.Errorf("lookup: %w", dep)))
	l.WarnContext(ctx, "slow", Err(fmt.Errorf("query: %w", context.DeadlineExceeded)))
	l.WarnContext(ctx, "same via Any", slog.Any("error", fmt.Errorf("lookup: %w", dep)))
	l.InfoContext(ctx, "nil error", Err(nil))

	got := lines(t, buf)
	assert.Equal(t, "lookup: dx-user: rpc error: code = Unavailable desc = connection refused", got[0]["error"])
	assert.Equal(t, "dx-user", got[0]["dependency"])
	assert.Equal(t, "dx-user-go:9090", got[0]["target"])
	assert.Equal(t, "Unavailable", got[0]["grpc_code"])
	assert.Equal(t, true, got[1]["timeout"])

	delete(got[0], "caller")
	delete(got[2], "caller")
	delete(got[0], "ts")
	delete(got[2], "ts")
	got[2]["msg"] = got[0]["msg"]
	assert.Equal(t, got[0], got[2], "Err and slog.Any(\"error\", err) produce the same line")
	assert.NotContains(t, got[3], "error", "Err(nil) adds nothing")
}

func TestIsDependencyFailure(t *testing.T) {
	assert.True(t, IsDependencyFailure(context.DeadlineExceeded))
	assert.True(t, IsDependencyFailure(status.Error(codes.Unavailable, "x")))
	assert.False(t, IsDependencyFailure(status.Error(codes.PermissionDenied, "x")))
	assert.True(t, IsDependencyFailure(perrors.Dependency("acl", "", errors.New("x"))))
	assert.False(t, IsDependencyFailure(errors.New("bug")))
}

// ── Sampling ─────────────────────────────────────────────────────────────────

func TestSamplingMatchesZap(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Config{Format: FormatJSON, Output: &buf}) // JSON samples by default
	require.NoError(t, err)
	for i := 0; i < 250; i++ {
		l.Info("hot loop")
	}
	l.Info("other message")
	l.Warn("hot loop") // separate budget per level

	n := strings.Count(buf.String(), `"msg":"hot loop"`)
	assert.Equal(t, 100+1+1, n, "first 100, then every 100th (the 200th), plus the warn")
	assert.Contains(t, buf.String(), "other message")
}

func TestSamplerWindowResets(t *testing.T) {
	s := newSampler()
	start := time.Unix(1000, 0)
	for i := 0; i < 150; i++ {
		s.allow(slog.LevelInfo, "m", start)
	}
	assert.False(t, s.allow(slog.LevelInfo, "m", start), "151st in the window is dropped")
	assert.True(t, s.allow(slog.LevelInfo, "m", start.Add(sampleTick+time.Millisecond)), "a new window starts over")
}

// ── Concurrency ──────────────────────────────────────────────────────────────

func TestConcurrentUse(t *testing.T) {
	l, buf := newJSON(t)
	child := l.With(slog.String("a", "1")).WithGroup("g")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := With(context.Background(), slog.Int("worker", i))
			for j := 0; j < 50; j++ {
				child.With(slog.Int("j", j)).InfoContext(ctx, "tick")
			}
		}(i)
	}
	wg.Wait()
	assert.Len(t, lines(t, buf), 400)
}

// Derived loggers must not share attribute storage: appending to one must not
// change what the other writes.
func TestDerivedLoggersAreIndependent(t *testing.T) {
	l, buf := newJSON(t)
	base := l.With(slog.String("a", "1"))
	x := base.With(slog.String("b", "x"))
	y := base.With(slog.String("b", "y"))
	x.Info("x")
	y.Info("y")
	got := lines(t, buf)
	assert.Equal(t, "x", got[0]["b"])
	assert.Equal(t, "y", got[1]["b"])
}

// A line that names service or version itself keeps its own value, written
// once (the zap logger wrote such keys twice).
func TestStaticKeysNeverDuplicate(t *testing.T) {
	l, buf := newJSON(t)
	l.Info("listening", slog.String("version", "v9"))
	line := strings.TrimSpace(buf.String())
	assert.Equal(t, 1, strings.Count(line, `"version"`), line)
	assert.Equal(t, "v9", lines(t, buf)[0]["version"])
	assert.Equal(t, "dx-svc", lines(t, buf)[0]["service"])
}
