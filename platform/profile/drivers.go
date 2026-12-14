package profile

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	dxjwt "github.com/datakaveri/dx-common-go/auth/jwt"
	"github.com/datakaveri/dx-common-go/platform/cache"
	rediscache "github.com/datakaveri/dx-common-go/platform/cache/redis"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/platform/events/amqp"
	"github.com/datakaveri/dx-common-go/platform/http/middleware"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/search/elastic"
	"github.com/datakaveri/dx-common-go/platform/security/workload"
	"github.com/datakaveri/dx-common-go/platform/stack"
	"github.com/datakaveri/dx-common-go/platform/storage"
	"github.com/datakaveri/dx-common-go/platform/storage/s3"
)

// The built-in drivers. Each is a plain stack.Driver value, exported so a
// custom profile can pick exactly the ones it wants:
//
//	stack.NewProfile("lean", "Postgres and memory only").
//		With(profile.Postgres, profile.MemoryCache, profile.PlainAPI).
//		Enable(stack.Database, "postgres").Enable(stack.API, "plain")
var (
	// Postgres is the database. Block `postgres:` (dxsql.Config); dsn is
	// required.
	Postgres = stack.Driver{
		Kind: stack.Database, Name: "postgres", Summary: "PostgreSQL",
		Defaults: map[string]any{"max_conns": 10, "connect_timeout": "10s"},
		Config:   func() any { return new(postgresConfig) },
		Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg postgresConfig
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			db, err := dxsql.Open(ctx, cfg.Config, dxsql.WithLogger(env.Logger))
			if err != nil {
				return nil, err
			}
			return &stack.Unit{Value: db, Check: db.Check,
				Close: func(context.Context) error { db.Close(); return nil }}, nil
		},
	}

	// Redis is the cache on Redis. Block `redis:` (addr, password, db, …).
	Redis = stack.Driver{
		Kind: stack.Cache, Name: "redis", Summary: "Redis",
		Defaults: map[string]any{"addr": "localhost:6379", "dial_timeout": "5s"},
		Config:   func() any { return new(rediscache.Config) },
		Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg rediscache.Config
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			st, err := rediscache.Open(ctx, cfg)
			if err != nil {
				return nil, fmt.Errorf("redis at %s: %w", cfg.Addr, err)
			}
			// Keys are prefixed with the service name, so services sharing
			// one Redis cannot collide.
			return &stack.Unit{Value: cache.New(st, cache.WithPrefix(env.Service)), Check: st.Check,
				Close: func(context.Context) error { return st.Close() }}, nil
		},
	}

	// MemoryCache is an in-process cache: for tests and laptops, and for a
	// single replica that does not need to share its cache.
	MemoryCache = stack.Driver{
		Kind: stack.Cache, Name: "memory", Summary: "in-process, not shared between replicas",
		Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
			m := cache.NewMemory()
			return &stack.Unit{Value: cache.New(m, cache.WithPrefix(env.Service)),
				Close: func(context.Context) error { return m.Close() }}, nil
		},
	}

	// RabbitMQ is the event bus on RabbitMQ. Block `rabbitmq:` (url,
	// exchange, …); url is required, and the exchange defaults to the
	// service name. There is no default url: a default would carry
	// credentials, and a deployment that forgot to set one would silently
	// try them.
	RabbitMQ = stack.Driver{
		Kind: stack.Events, Name: "rabbitmq", Summary: "RabbitMQ",
		Config: func() any { return new(rabbitConfig) },
		Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
			var rc rabbitConfig
			if err := env.Config(&rc); err != nil {
				return nil, err
			}
			cfg := rc.Config
			if cfg.Exchange == "" {
				cfg.Exchange = env.Service
			}
			bus, err := amqp.Open(cfg) //nolint:contextcheck // Open takes no context; WaitConnected below uses ctx
			if err != nil {
				return nil, fmt.Errorf("rabbitmq: %w", redactURL(err, cfg.URL))
			}
			// The publisher redials in the background instead of failing, so
			// wait for the first connection: a wrong URL must fail the boot.
			waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := bus.WaitConnected(waitCtx); err != nil {
				_ = bus.Close()
				return nil, fmt.Errorf("rabbitmq at %s: %w", hostOf(cfg.URL), err)
			}
			check := func(ctx context.Context) error {
				if !bus.Connected() {
					return errors.New("rabbitmq: not connected")
				}
				return bus.Check(ctx) // and every subscription consuming
			}
			return &stack.Unit{Value: events.Bus(bus), Check: check,
				Close: func(context.Context) error { return bus.Close() }}, nil
		},
	}

	// MemoryEvents is an in-process event bus: delivers synchronously inside
	// Publish, to subscribers in the same process. For tests and laptops.
	MemoryEvents = stack.Driver{
		Kind: stack.Events, Name: "memory", Summary: "in-process, delivered synchronously",
		Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			bus := events.NewMemory()
			return &stack.Unit{Value: events.Bus(bus), Close: func(context.Context) error { return bus.Close() }}, nil
		},
	}

	// MinIO is object storage on MinIO. Block `minio:` (endpoint, bucket,
	// access_key_id, secret_access_key, use_ssl); bucket is required and must
	// exist.
	MinIO = s3Driver("minio", "MinIO", map[string]any{"endpoint": "localhost:9000", "force_path_style": true})

	// S3 is object storage on Amazon S3. Block `s3:` (region, bucket,
	// credentials; endpoint only for another S3-compatible service).
	S3 = s3Driver("s3", "Amazon S3", nil)

	// MemoryStorage keeps objects in process memory. For tests and laptops.
	MemoryStorage = stack.Driver{
		Kind: stack.Storage, Name: "memory", Summary: "in-process, lost on exit",
		Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			return &stack.Unit{Value: storage.Store(storage.NewMemory())}, nil
		},
	}

	// Elasticsearch is search on Elasticsearch (or OpenSearch). Block
	// `elasticsearch:` (addresses, username, password, index_prefix, …).
	Elasticsearch = stack.Driver{
		Kind: stack.Search, Name: "elasticsearch", Summary: "Elasticsearch",
		Defaults: map[string]any{"addresses": []string{"http://localhost:9200"}},
		Config:   func() any { return new(elastic.Config) },
		Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg elastic.Config
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			if cfg.IndexPrefix == "" {
				cfg.IndexPrefix = env.Service + "-"
			}
			e, err := elastic.Open(cfg)
			if err != nil {
				return nil, err
			}
			return &stack.Unit{Value: search.Engine(e), Check: e.Check,
				Close: func(context.Context) error { return e.Close() }}, nil
		},
	}

	// MemorySearch searches documents held in process memory. For tests and
	// laptops.
	MemorySearch = stack.Driver{
		Kind: stack.Search, Name: "memory", Summary: "in-process, scans every document",
		Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			return &stack.Unit{Value: search.Engine(search.NewMemory())}, nil
		},
	}

	// OIDC verifies bearer tokens from any OpenID Connect provider (Keycloak,
	// Auth0, Okta, Entra ID …). Block `oidc:` (jwks_url, issuer, audience);
	// all three are required.
	OIDC = oidcDriver("oidc", "any OpenID Connect provider")

	// Keycloak is OIDC under the name people look for. Block `keycloak:`.
	Keycloak = oidcDriver("keycloak", "Keycloak (OpenID Connect)")

	// DXIdentity is the DX platform's caller resolution: identity headers
	// projected by the gateway (accepted only from a verified workload), with
	// a bearer-token fallback. Blocks `auth:` (trust_subject_headers),
	// `jwt:` and `workload_verifier:`, the keys DX services already use.
	//
	// Its handle is a *DXAuth: the router takes the HTTP check from it, and
	// the service hands DXAuth.Workload to its gRPC server, so both
	// transports check calling services with the one verifier.
	DXIdentity = stack.Driver{
		Kind: stack.Identity, Name: "dx", Summary: "DX gateway headers + workload identity + Keycloak JWT",
		Section:  "auth",
		Defaults: map[string]any{"trust_subject_headers": true},
		Config:   func() any { return new(dxAuthConfig) },
		Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg dxAuthConfig
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			var jwt dxjwt.Config
			if err := env.Section("jwt", &jwt); err != nil {
				return nil, err
			}
			var wcfg workload.VerifierConfig
			if err := env.Section("workload_verifier", &wcfg); err != nil {
				return nil, err
			}
			// FromConfig, not NewVerifier: an unset enforcement must stop the
			// boot rather than switch verification off (ROADMAP P0-17), as it
			// does for a service that builds its verifier itself.
			verifier, err := workload.FromConfig(wcfg)
			if err != nil {
				return nil, fmt.Errorf("workload_verifier: %w", err)
			}
			auth := middleware.Resolve(middleware.AuthConfig{
				TrustSubjectHeaders: cfg.TrustSubjectHeaders, JWT: jwt, Workload: verifier,
			})
			u := &stack.Unit{Value: &DXAuth{authenticate: auth, verifier: verifier}}
			if verifier != nil {
				u.Close = func(context.Context) error { return verifier.Close() }
			}
			return u, nil
		},
	}

	// DXAPI is the DX response style: {type, title, result, paginationInfo}
	// and urn:dx error types.
	DXAPI = apiDriver(style.DX, "DX envelope and urn:dx errors")
	// PlainAPI is plain JSON results and RFC 9457 errors.
	PlainAPI = apiDriver(style.Plain, "plain JSON, RFC 9457 errors")
	// EnvelopeAPI is fixed fields around results and errors, configured in
	// the `api:` block (see platform/http/style).
	EnvelopeAPI = apiDriver(style.Envelope, "your own fields, set in the api: block")
)

type postgresConfig struct {
	dxsql.Config `mapstructure:",squash"`
}

// Validate makes the one setting without a sensible default loud.
func (c postgresConfig) Validate() error {
	if strings.TrimSpace(c.DSN) == "" {
		return errors.New("dsn is required (set postgres.dsn, or POSTGRES_DSN); a service with no database sets `database: off` under stack: in config.yaml")
	}
	return nil
}

type rabbitConfig struct {
	amqp.Config `mapstructure:",squash"`
}

func (c rabbitConfig) Validate() error {
	if strings.TrimSpace(c.URL) == "" {
		return errors.New("url is required (set rabbitmq.url, or RABBITMQ_URL)")
	}
	return nil
}

type s3Config struct {
	s3.Config `mapstructure:",squash"`
}

func (c s3Config) Validate() error {
	if strings.TrimSpace(c.Bucket) == "" {
		return errors.New("bucket is required")
	}
	return nil
}

func s3Driver(name, summary string, defaults map[string]any) stack.Driver {
	return stack.Driver{
		Kind: stack.Storage, Name: name, Summary: summary, Defaults: defaults,
		Config: func() any { return new(s3Config) },
		Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg s3Config
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			st, err := s3.Open(cfg.Config) //nolint:contextcheck // the S3 client builder takes no context; Check below dials with ctx
			if err != nil {
				return nil, err
			}
			// Fail the boot on a wrong endpoint, wrong credentials or a
			// missing bucket, not on the first upload.
			checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := st.Check(checkCtx); err != nil {
				where := cfg.Endpoint
				if where == "" {
					where = "Amazon S3"
				}
				return nil, fmt.Errorf("bucket %q at %s does not exist or these credentials cannot read it: %w",
					cfg.Bucket, where, err)
			}
			return &stack.Unit{Value: storage.Store(st), Check: st.Check,
				Close: func(context.Context) error { return st.Close() }}, nil
		},
	}
}

type oidcConfig struct {
	JwksURL         string        `mapstructure:"jwks_url"`
	Issuer          string        `mapstructure:"issuer"`
	Audience        string        `mapstructure:"audience"`
	LeewaySeconds   int           `mapstructure:"leeway_seconds"`
	RefreshInterval time.Duration `mapstructure:"refresh_interval"`
}

func (c oidcConfig) jwt() dxjwt.Config {
	return dxjwt.Config{Enabled: true, JwksURL: c.JwksURL, Issuer: c.Issuer, Audience: c.Audience,
		LeewaySeconds: c.LeewaySeconds, RefreshInterval: c.RefreshInterval}
}

func (c oidcConfig) Validate() error { return c.jwt().Validate() }

func oidcDriver(name, summary string) stack.Driver {
	return stack.Driver{
		Kind: stack.Identity, Name: name, Summary: summary,
		Config: func() any { return new(oidcConfig) },
		Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg oidcConfig
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			// Only the bearer-token path: no gateway headers, no synthetic
			// development user.
			auth := middleware.Resolve(middleware.AuthConfig{JWT: cfg.jwt()})
			return &stack.Unit{Value: stack.Authenticator(auth)}, nil
		},
	}
}

type dxAuthConfig struct {
	TrustSubjectHeaders bool `mapstructure:"trust_subject_headers"`
}

// DXAuth is the dx identity component's handle. Read it with
//
//	auth := bootstrap.Use[*profile.DXAuth](app, stack.Identity)
//
// It is nil only when identity is optional and failed to start; its methods
// are safe on nil.
type DXAuth struct {
	authenticate stack.Authenticator
	verifier     *workload.Verifier
}

// Authenticator is the HTTP check the router puts on its routes.
func (a *DXAuth) Authenticator() stack.Authenticator {
	if a == nil {
		return nil
	}
	return a.authenticate
}

// Workload is the verifier of calling services, or nil when
// workload_verifier.enforcement is off. Give it to the gRPC server
// (grpcserver.Options{Workload: …}) so gRPC checks callers as HTTP does.
func (a *DXAuth) Workload() *workload.Verifier {
	if a == nil {
		return nil
	}
	return a.verifier
}

func apiDriver(f style.Format, summary string) stack.Driver {
	return stack.Driver{
		Kind: stack.API, Name: string(f), Summary: summary, Section: "api",
		Config: func() any { return &style.Config{Format: f} },
		Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg style.Config
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			cfg.Format = f // the stack: api: choice decides the format
			s, err := cfg.Build()
			if err != nil {
				return nil, err
			}
			return &stack.Unit{Value: s}, nil
		},
	}
}

// hostOf is the host:port of an amqp URL, for an error message.
func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return "the configured url"
}

// redactURL keeps a broker password out of a boot error.
func redactURL(err error, url string) error {
	if i := strings.Index(url, "@"); i > 0 {
		if j := strings.Index(url, "://"); j > 0 && j < i {
			return errors.New(strings.ReplaceAll(err.Error(), url[j+3:i], "***"))
		}
	}
	return err
}
