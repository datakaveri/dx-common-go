package profile

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	dxjwt "github.com/datakaveri/dx-common-go/internal/auth/jwt"
	"github.com/datakaveri/dx-common-go/platform/cache"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/platform/http/middleware"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/security/workload"
	"github.com/datakaveri/dx-common-go/platform/stack"
	"github.com/datakaveri/dx-common-go/platform/storage"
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

	// MemoryEvents is an in-process event bus: delivers synchronously inside
	// Publish, to subscribers in the same process. For tests and laptops.
	MemoryEvents = stack.Driver{
		Kind: stack.Events, Name: "memory", Summary: "in-process, delivered synchronously",
		Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			bus := events.NewMemory()
			return &stack.Unit{Value: events.Bus(bus), Close: func(context.Context) error { return bus.Close() }}, nil
		},
	}

	// MemoryStorage keeps objects in process memory. For tests and laptops.
	MemoryStorage = stack.Driver{
		Kind: stack.Storage, Name: "memory", Summary: "in-process, lost on exit",
		Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			return &stack.Unit{Value: storage.Store(storage.NewMemory())}, nil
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
		Check: func(src stack.Source) error {
			var jwt dxjwt.Config
			var wcfg workload.VerifierConfig
			return errors.Join(
				src.Decode("jwt", &jwt, nil),
				src.Decode("workload_verifier", &wcfg, nil),
			)
		},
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
			resolve := middleware.AuthConfig{
				TrustSubjectHeaders: cfg.TrustSubjectHeaders, JWT: jwt, Workload: verifier,
			}
			auth := middleware.Resolve(resolve)
			resolve.Mode = middleware.Optional
			optional := middleware.Resolve(resolve)
			u := &stack.Unit{Value: &DXAuth{authenticate: auth, optional: optional, verifier: verifier}}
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
			// development user. Build both required and optional checks so
			// httpx.Optional() routes serve anonymous callers cleanly under
			// RouterSpec{App: app}.
			ac := middleware.AuthConfig{JWT: cfg.jwt()}
			reqAuth := middleware.Resolve(ac)
			ac.Mode = middleware.Optional
			optAuth := middleware.Resolve(ac)
			return &stack.Unit{Value: &oidcAuth{authenticate: reqAuth, optional: optAuth}}, nil
		},
	}
}

type oidcAuth struct {
	authenticate stack.Authenticator
	optional     stack.Authenticator
}

func (a *oidcAuth) Authenticator() stack.Authenticator {
	if a == nil {
		return nil
	}
	return a.authenticate
}

func (a *oidcAuth) OptionalAuthenticator() stack.Authenticator {
	if a == nil {
		return nil
	}
	return a.optional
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
	optional     stack.Authenticator
	verifier     *workload.Verifier
}

// Authenticator is the HTTP check the router puts on its routes.
func (a *DXAuth) Authenticator() stack.Authenticator {
	if a == nil {
		return nil
	}
	return a.authenticate
}

// OptionalAuthenticator is the same check from the same settings, in
// optional mode (middleware.Optional): a request that carries no credential
// at all goes on with no caller, while one whose credential is present but
// invalid is still refused. It is for a service whose callers are other
// services asking about someone named in the request rather than acting for
// a user, such as a decision point. With a workload verifier the workload
// gate inside still refuses a call that has no valid workload credential.
// Use it in RouterSpec.Auth together with AllowAnonymous, or the router's
// route gate refuses the callers it lets through.
func (a *DXAuth) OptionalAuthenticator() stack.Authenticator {
	if a == nil {
		return nil
	}
	return a.optional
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
