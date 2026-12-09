package server

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/datakaveri/dx-common-go/platform/observability/log/logtest"
)

// usePlatformLogger installs a recording logger as the platform logger for one
// test, as bootstrap installs App.Logger, and restores the previous one.
// Not parallel-safe: it changes slog.Default.
func usePlatformLogger(t *testing.T) *logtest.Recorder {
	t.Helper()
	log, rec := logtest.New(t)
	prev := slog.Default()
	slog.SetDefault(log)
	t.Cleanup(func() { slog.SetDefault(prev) })
	return rec
}

// A gRPC call made on behalf of an HTTP request carries that request's id, so
// the lines it causes here join the lines it caused there. Without the
// correlation interceptor an operator following one request across two
// services loses it at the first internal call.
func TestCorrelation_RequestIDJoinsEveryLineOfTheCall(t *testing.T) {
	rec := usePlatformLogger(t)

	// A service interceptor standing in for the handler: it logs with the
	// call's context, naming nothing, and fails the call.
	handlerLine := func(ctx context.Context, _ any, _ *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
		slog.InfoContext(ctx, "handler working")
		return nil, status.Error(codes.Unavailable, "downstream unavailable")
	}
	conn := serveTest(t, Options{Interceptors: []grpc.UnaryServerInterceptor{handlerLine}})

	ctx := metadata.AppendToOutgoingContext(context.Background(), "x-request-id", "req-42")
	_, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("call error = %v, want Unavailable from the test handler", err)
	}

	for _, msg := range []string{"handler working", "grpc call failed"} {
		e, ok := rec.Find(msg)
		if !ok {
			t.Fatalf("no %q line; got %v", msg, rec.Lines())
		}
		if got := e.Str("request_id"); got != "req-42" {
			t.Errorf("%q request_id = %q, want the caller's %q", msg, got, "req-42")
		}
	}
	if e, _ := rec.Find("grpc call failed"); e.Level != "warn" || e.Str("error") == "" {
		t.Errorf("failure line = level %q error %q, want warn with the error", e.Level, e.Str("error"))
	}
}

// An oversized id is ignored rather than written onto every line of the call:
// the metadata is caller-controlled.
func TestCorrelation_OversizedRequestIDIsIgnored(t *testing.T) {
	rec := usePlatformLogger(t)
	failing := func(context.Context, any, *grpc.UnaryServerInfo, grpc.UnaryHandler) (any, error) {
		return nil, status.Error(codes.Unavailable, "no")
	}
	conn := serveTest(t, Options{Interceptors: []grpc.UnaryServerInterceptor{failing}})

	ctx := metadata.AppendToOutgoingContext(context.Background(), "x-request-id", strings.Repeat("a", maxRequestIDLen+1))
	_, _ = healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})

	e, ok := rec.Find("grpc call failed")
	if !ok {
		t.Fatalf("no failure line; got %v", rec.Lines())
	}
	if e.Has("request_id") {
		t.Errorf("request_id = %q, want none for an id over %d bytes", e.Str("request_id"), maxRequestIDLen)
	}
}
