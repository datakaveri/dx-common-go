// Package client dials another service over gRPC, the platform's way.
//
// One Dial for every outbound gRPC connection, so each one gets the same
// things without a service wiring them: keepalive, TLS from config, OpenTelemetry
// tracing, bounded retry on transient codes, the request id passed on (the
// receiving service logs it as request_id), and — when the service has a
// workload signer — this service's own identity on every call.
//
//	conn, err := client.Dial(cfg.Credits, client.WithWorkload(signer, "dx-credits-go"))
//	credits := creditspb.NewCreditsServiceClient(conn)
//
// A *Conn is a grpc.ClientConnInterface, which is what generated clients take.
// gRPC protocol types (*grpc.ClientConn, interceptors) are a named escape
// hatch of platform/grpc: this package is the gRPC edge.
//
// Layer: L2 (edge).
package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"reflect"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"

	"github.com/datakaveri/dx-common-go/internal/resilience"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/security/workload"
)

const (
	defaultKeepaliveTime    = 30 * time.Second
	defaultKeepaliveTimeout = 10 * time.Second
	requestIDKey            = "x-request-id" // what platform/grpc/server reads
)

// Config is one gRPC target. The keys are the ones services already use
// (target, tls, ca_cert_path, …), so a config block moves over unchanged.
type Config struct {
	// Target is host:port, or any gRPC target string (dns:///…).
	Target string `mapstructure:"target"`
	// TLS turns on transport security. Off: plaintext, for inside a cluster.
	TLS bool `mapstructure:"tls"`
	// CACertPath is a PEM file of CAs to trust instead of the system's.
	CACertPath string `mapstructure:"ca_cert_path"`
	// ServerNameOverride is the name the server's certificate must carry when
	// it differs from the target's host.
	ServerNameOverride string `mapstructure:"server_name_override"`
	// KeepaliveTime and KeepaliveTimeout ping an idle connection so a dead
	// peer is noticed. Defaults: 30 s and 10 s.
	KeepaliveTime    time.Duration `mapstructure:"keepalive_time"`
	KeepaliveTimeout time.Duration `mapstructure:"keepalive_timeout"`
}

// TokenSource mints this service's workload credential for a destination.
// *issuer.Source (platform/security/workload/issuer) is one.
type TokenSource interface {
	TokenFor(ctx context.Context, destination string) (string, error)
}

// Option adjusts a Dial.
type Option func(*options)

type options struct {
	tracing  bool
	retry    bool
	tokens   TokenSource
	audience string
	unary    []grpc.UnaryClientInterceptor
	extra    []grpc.DialOption
}

// WithWorkload presents this service's identity on every call: a credential
// for audience (the called service's workload name) from tokens, in the
// X-DX-Workload metadata the receiving server's workload verifier checks. A
// nil tokens (including a typed-nil pointer such as (*issuer.Source)(nil)) is
// allowed and adds nothing, so a service can pass its signer unconditionally
// and let config decide whether it exists.
func WithWorkload(tokens TokenSource, audience string) Option {
	return func(o *options) {
		if isNilTokenSource(tokens) {
			o.tokens, o.audience = nil, ""
			return
		}
		o.tokens, o.audience = tokens, audience
	}
}

// isNilTokenSource reports whether tokens is an untyped nil or an interface
// holding a nil pointer/reference. Services declare `var src *issuer.Source`
// and leave it nil when workload_issuer.enabled is false; passing that typed
// nil into WithWorkload boxes a non-nil interface that would otherwise panic
// inside workloadInterceptor on the first RPC.
func isNilTokenSource(tokens TokenSource) bool {
	if tokens == nil {
		return true
	}
	v := reflect.ValueOf(tokens)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// WithoutRetry turns off automatic retries, for a call that must not be
// repeated (one that is not idempotent and has no request key).
func WithoutRetry() Option { return func(o *options) { o.retry = false } }

// WithoutTracing turns off the tracing stats handler.
func WithoutTracing() Option { return func(o *options) { o.tracing = false } }

// WithUnaryInterceptors adds interceptors after the platform's own.
func WithUnaryInterceptors(i ...grpc.UnaryClientInterceptor) Option {
	return func(o *options) { o.unary = append(o.unary, i...) }
}

// WithDialOptions adds raw gRPC dial options, last.
func WithDialOptions(d ...grpc.DialOption) Option {
	return func(o *options) { o.extra = append(o.extra, d...) }
}

// Conn is a connection to one target. It embeds *grpc.ClientConn, so it is a
// grpc.ClientConnInterface for generated clients.
type Conn struct {
	*grpc.ClientConn
	target string
}

// Dial prepares a connection. Like grpc.NewClient it does not connect yet:
// the first call does, or Reachable.
func Dial(cfg Config, opts ...Option) (*Conn, error) {
	if cfg.Target == "" {
		return nil, errors.New("grpc client: target is required")
	}
	o := options{tracing: true, retry: true}
	for _, opt := range opts {
		opt(&o)
	}
	creds, err := transportCredentials(cfg)
	if err != nil {
		return nil, err
	}
	kaTime, kaTimeout := cfg.KeepaliveTime, cfg.KeepaliveTimeout
	if kaTime <= 0 {
		kaTime = defaultKeepaliveTime
	}
	if kaTimeout <= 0 {
		kaTimeout = defaultKeepaliveTimeout
	}
	dial := []grpc.DialOption{
		grpc.WithTransportCredentials(creds),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: kaTime, Timeout: kaTimeout}),
	}
	if o.tracing {
		dial = append(dial, grpc.WithStatsHandler(otelgrpc.NewClientHandler()))
	}
	// Order: request id and identity first, so a retried attempt carries them
	// too; then retry; then the caller's own.
	unary := []grpc.UnaryClientInterceptor{propagateRequestID}
	if !isNilTokenSource(o.tokens) {
		unary = append(unary, workloadInterceptor(o.tokens, o.audience))
	}
	if o.retry {
		unary = append(unary, resilience.UnaryClientInterceptor())
	}
	unary = append(unary, o.unary...)
	dial = append(dial, grpc.WithChainUnaryInterceptor(unary...))
	dial = append(dial, o.extra...)

	cc, err := grpc.NewClient(cfg.Target, dial...)
	if err != nil {
		return nil, fmt.Errorf("grpc client: dial %s: %w", cfg.Target, err)
	}
	return &Conn{ClientConn: cc, target: cfg.Target}, nil
}

// Target is the configured target.
func (c *Conn) Target() string { return c.target }

// Reachable connects and waits until the connection is ready, for at most
// timeout. For a start-up log line or a readiness check: a service usually
// starts anyway and lets calls fail until the peer is up, since requiring
// every peer at boot makes start-up order matter.
func (c *Conn) Reachable(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c.Connect()
	for {
		state := c.GetState()
		switch state {
		case connectivity.Ready:
			return nil
		case connectivity.Shutdown:
			return errors.New("grpc client: connection is closed")
		}
		if !c.WaitForStateChange(ctx, state) {
			return fmt.Errorf("grpc client: %s not reachable within %s (last state %s)", c.target, timeout, state)
		}
	}
}

// Check reports whether the connection is usable without waiting: ready or
// idle (an idle connection connects on the next call). For readiness.
func (c *Conn) Check(context.Context) error {
	switch s := c.GetState(); s {
	case connectivity.Ready, connectivity.Idle:
		return nil
	default:
		return fmt.Errorf("grpc client: %s is %s", c.target, s)
	}
}

// propagateRequestID passes the caller's request id on, so one request's lines
// join across services.
func propagateRequestID(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn,
	invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	if v, ok := dxlog.Lookup(ctx, "request_id"); ok {
		if id := v.String(); id != "" {
			if md, _ := metadata.FromOutgoingContext(ctx); len(md.Get(requestIDKey)) == 0 {
				ctx = metadata.AppendToOutgoingContext(ctx, requestIDKey, id)
			}
		}
	}
	return invoker(ctx, method, req, reply, cc, opts...)
}

// workloadInterceptor puts this service's credential for audience on the call.
func workloadInterceptor(tokens TokenSource, audience string) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn,
		invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		token, err := tokens.TokenFor(ctx, audience)
		if err != nil {
			return fmt.Errorf("mint workload credential for %s: %w", audience, err)
		}
		ctx = metadata.AppendToOutgoingContext(ctx, workload.HdrWorkload, "Bearer "+token)
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

func transportCredentials(cfg Config) (credentials.TransportCredentials, error) {
	if !cfg.TLS {
		return insecure.NewCredentials(), nil
	}
	tlsCfg := &tls.Config{ServerName: cfg.ServerNameOverride, MinVersion: tls.VersionTLS12}
	if cfg.CACertPath != "" {
		pem, err := os.ReadFile(cfg.CACertPath)
		if err != nil {
			return nil, fmt.Errorf("grpc client: read ca_cert_path: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("grpc client: no certificates in %s", cfg.CACertPath)
		}
		tlsCfg.RootCAs = pool
	}
	return credentials.NewTLS(tlsCfg), nil
}
