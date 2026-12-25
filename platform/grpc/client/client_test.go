package client_test

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"

	"github.com/datakaveri/dx-common-go/platform/grpc/client"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/security/workload"
)

// server is a real gRPC server on loopback that records the metadata of the
// last call.
func server(t *testing.T) (addr string, last func() metadata.MD) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var md metadata.MD
	s := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo,
		h grpc.UnaryHandler) (any, error) {
		got, _ := metadata.FromIncomingContext(ctx)
		mu.Lock()
		md = got
		mu.Unlock()
		return h(ctx, req)
	}))
	healthpb.RegisterHealthServer(s, health.NewServer())
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	return lis.Addr().String(), func() metadata.MD {
		mu.Lock()
		defer mu.Unlock()
		return md
	}
}

type tokens struct{ audience string }

func (t *tokens) TokenFor(_ context.Context, destination string) (string, error) {
	t.audience = destination
	return "tok-for-" + destination, nil
}

func TestCallCarriesRequestIDAndWorkload(t *testing.T) {
	addr, last := server(t)
	src := &tokens{}
	conn, err := client.Dial(client.Config{Target: addr}, client.WithWorkload(src, "dx-credits-go"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	ctx := dxlog.With(context.Background(), slog.String("request_id", "req-7"))
	if _, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatal(err)
	}
	md := last()
	if got := md.Get("x-request-id"); len(got) != 1 || got[0] != "req-7" {
		t.Errorf("x-request-id = %v, want [req-7]", got)
	}
	if got := md.Get(strings.ToLower(workload.HdrWorkload)); len(got) != 1 || got[0] != "Bearer tok-for-dx-credits-go" {
		t.Errorf("workload metadata = %v", got)
	}
	if src.audience != "dx-credits-go" {
		t.Errorf("credential minted for %q", src.audience)
	}
}

// No signer, no request id: nothing extra is sent, and a nil token source is
// allowed so a service can pass its optional signer unconditionally.
func TestNothingExtraWithoutSignerOrRequestID(t *testing.T) {
	addr, last := server(t)
	conn, err := client.Dial(client.Config{Target: addr}, client.WithWorkload(nil, "x"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatal(err)
	}
	md := last()
	if len(md.Get("x-request-id")) != 0 || len(md.Get(strings.ToLower(workload.HdrWorkload))) != 0 {
		t.Errorf("unexpected metadata %v", md)
	}
}

// A service with workload_issuer.enabled=false often holds a typed-nil
// *issuer.Source variable and passes it unconditionally to WithWorkload;
// Dial must treat that typed nil identically to an untyped nil rather than
// installing workloadInterceptor and panicking on the first RPC.
func TestTypedNilTokenSourceAddsNoWorkloadInterceptor(t *testing.T) {
	addr, last := server(t)
	var nilTokens *tokens
	conn, err := client.Dial(client.Config{Target: addr}, client.WithWorkload(nilTokens, "dx-catalogue-go"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatal(err)
	}
	md := last()
	if got := md.Get(strings.ToLower(workload.HdrWorkload)); len(got) != 0 {
		t.Errorf("unexpected workload metadata %v", got)
	}
}

func TestReachable(t *testing.T) {
	addr, _ := server(t)
	conn, err := client.Dial(client.Config{Target: addr})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.Reachable(context.Background(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := conn.Check(context.Background()); err != nil {
		t.Errorf("ready connection failed Check: %v", err)
	}

	down, err := client.Dial(client.Config{Target: "127.0.0.1:1"}, client.WithoutRetry())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = down.Close() }()
	if err := down.Reachable(context.Background(), 300*time.Millisecond); err == nil {
		t.Error("a refused target reported reachable")
	}
}

func TestDialNeedsATarget(t *testing.T) {
	if _, err := client.Dial(client.Config{}); err == nil {
		t.Fatal("dial with no target succeeded")
	}
}

func TestBadCAFile(t *testing.T) {
	_, err := client.Dial(client.Config{Target: "x:1", TLS: true, CACertPath: "/nonexistent/ca.pem"})
	if err == nil || !strings.Contains(err.Error(), "ca_cert_path") {
		t.Fatalf("err = %v", err)
	}
}
