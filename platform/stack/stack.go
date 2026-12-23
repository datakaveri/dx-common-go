// Package stack decides which infrastructure an application runs with, and
// starts and stops it in order.
//
// An application needs some mix of a database, a cache, a message broker,
// object storage, search, a login provider, and a style for its HTTP
// responses. Each of those is a component kind. Each kind has interchangeable
// drivers: the cache can be Redis or memory, storage can be MinIO, S3 or
// memory. The application's code only ever sees the kind's interface
// (cache.Cache, storage.Store …), never the driver.
//
// A Profile is a named, curated set of drivers with defaults: which kinds are
// on and which driver each uses. The application picks a profile in code and
// adjusts it in config.yaml:
//
//	stack:
//	  cache: redis      # turn a kind on, with this driver
//	  storage: memory   # or swap the driver
//	  search: off       # or turn it off
//
// Bootstrap resolves the profile and the config into a Plan, starts every
// enabled component in dependency order (in parallel where nothing depends on
// anything else), registers each one's health check, hands the application
// ready handles, and closes them in reverse order at shutdown.
//
// Writing a new driver is writing one Driver value: its kind, its name, the
// config block it reads, and an Open function. See Driver.
//
// Layer: L2 (mechanism). Standard library plus platform/config only; the
// drivers themselves live in platform/profile, so importing this package
// costs nothing.
package stack

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
)

// Kind names a capability an application can need.
type Kind string

// The built-in kinds. A profile may add its own kinds as well; these are just
// the ones the platform has interfaces and accessors for.
const (
	// Database is a SQL database. Handle: dxsql.DB (platform/database/sql).
	Database Kind = "database"
	// Cache is a key-value cache. Handle: cache.Cache (platform/cache).
	Cache Kind = "cache"
	// Events is a message broker for publishing and consuming events.
	// Handle: events.Bus (platform/events).
	Events Kind = "events"
	// Storage is object storage for files. Handle: storage.Store
	// (platform/storage).
	Storage Kind = "storage"
	// Search is a full-text search engine. Handle: search.Engine
	// (platform/search).
	Search Kind = "search"
	// Identity verifies who is calling. Handle: Authenticator, or an
	// AuthenticatorProvider when the driver offers more (the dx driver also
	// shares its workload verifier).
	Identity Kind = "identity"
	// API is the shape of HTTP responses and errors. Handle: *style.Style
	// (platform/http/style).
	API Kind = "api"
)

// Kinds lists the built-in kinds in the order they are reported.
var Kinds = []Kind{Database, Cache, Events, Storage, Search, Identity, API}

// Off is the driver name that turns a kind off. "none" and "" mean the same.
const Off = "off"

// Authenticator is the Identity handle: HTTP middleware that verifies the
// caller and puts the subject on the request context, as the router's
// AuthSpec.Authenticate expects.
type Authenticator = func(http.Handler) http.Handler

// AuthenticatorProvider is an Identity handle that carries more than the HTTP
// check, for a driver whose identity setup other parts of the service need
// too (the dx driver's workload verifier, which the gRPC server must share).
// The router takes the check from Authenticator; the service reads the rest
// with bootstrap.Use and the driver's own handle type.
type AuthenticatorProvider interface {
	Authenticator() Authenticator
}

// Driver is one implementation of a kind: "redis" for Cache, "minio" for
// Storage. It is plain data plus one function, so writing a driver needs no
// framework knowledge:
//
//	var AzureBlob = stack.Driver{
//		Kind:     stack.Storage,
//		Name:     "azureblob",
//		Summary:  "Azure Blob Storage",
//		Defaults: map[string]any{"container": "files"},
//		Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
//			var cfg Config
//			if err := env.Config(&cfg); err != nil { // reads the azureblob: block
//				return nil, err
//			}
//			s, err := open(ctx, cfg)
//			if err != nil {
//				return nil, err
//			}
//			return &stack.Unit{Value: s, Check: s.Check, Close: s.Close}, nil
//		},
//	}
//
// and adding it to a profile: profile.Plain().With(AzureBlob).
type Driver struct {
	Kind Kind
	Name string
	// Summary is one line shown in the stack listing, e.g. "Redis".
	Summary string
	// Section is the config block the driver reads. Empty means Name, so the
	// redis driver reads `redis:`.
	Section string
	// Needs lists kinds that must be running before this driver opens; their
	// handles are available through Env.Use. Start order follows from it.
	Needs []Kind
	// Defaults are this driver's config defaults, keyed relative to its
	// block. They apply below the config file and the environment.
	Defaults map[string]any
	// Config, when set, returns a pointer to a new value of the driver's
	// config type. It lets a config check (DX_BOOT_MODE=config-check) decode
	// and validate the block without opening anything. Optional.
	Config func() any
	// Check, when set, runs additional configuration checks during
	// Plan.CheckConfig without opening network connections. Multi-section
	// drivers such as DXIdentity use it to validate companion blocks (jwt,
	// workload_verifier) alongside their primary Section. Optional.
	Check func(Source) error
	// Open builds and connects the component. It should verify the backend
	// is reachable, so a wrong address fails the boot with the driver named.
	Open func(ctx context.Context, env *Env) (*Unit, error)
}

func (d Driver) section() string {
	if d.Section != "" {
		return d.Section
	}
	return d.Name
}

// Unit is a running component.
type Unit struct {
	// Value is the handle the application receives, of the kind's type
	// (cache.Cache for Cache, and so on).
	Value any
	// Check backs the readiness probe. Nil means the component has nothing
	// to check.
	Check func(context.Context) error
	// Close releases the component at shutdown. Nil means nothing to release.
	Close func(context.Context) error
}

// Source is where configuration comes from; *config.Source implements it.
type Source interface {
	// Decode fills out from the block at section, applying defaults.
	Decode(section string, out any, defaults map[string]any) error
	// Value returns the setting at key, or nil.
	Value(key string) any
	// Keys lists the settings directly under section.
	Keys(section string) []string
}

// Env is what a driver's Open receives.
type Env struct {
	// Logger is the application logger.
	Logger *slog.Logger
	// Service is the application's name, for prefixes and client names.
	Service string
	// Optional is true when the application declared this component optional
	// (`optional: true`). A driver whose backend can come up later should
	// then return a unit that connects in the background instead of failing
	// Open: the application keeps a working handle, and readiness reports
	// the component without depending on it.
	Optional bool

	src      Source
	section  string
	defaults map[string]any
	deps     map[Kind]any
}

// Config decodes the driver's config block into out (a pointer to a struct).
func (e *Env) Config(out any) error { return e.src.Decode(e.section, out, e.defaults) }

// Section decodes another config block, for a driver that reads more than
// its own (the DX identity driver reads `jwt:` and `workload_verifier:`).
func (e *Env) Section(name string, out any) error { return e.src.Decode(name, out, nil) }

// Use returns the handle of a kind listed in the driver's Needs. It is nil
// for a kind the driver did not declare, which is a programming error in the
// driver, so it is reported loudly.
func (e *Env) Use(k Kind) any {
	v, ok := e.deps[k]
	if !ok {
		panic(fmt.Sprintf("stack: driver used %q without listing it in Needs", k))
	}
	return v
}

// NotEnabledError reports that the application asked for a kind its stack
// does not run. Bootstrap turns it into a boot error.
type NotEnabledError struct {
	Kind      Kind
	Profile   string
	Available []string
}

func (e *NotEnabledError) Error() string {
	if e.Profile == "" {
		return fmt.Sprintf("%s is not available: this application declares no profile, so it runs no stack. "+
			"Set Profile in its bootstrap.Spec (for example profile.Plain()), then turn %s on in config.yaml",
			e.Kind, e.Kind)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s is not enabled, but the application uses it. Turn it on in config.yaml:\n\n", e.Kind)
	example := "<driver>"
	if len(e.Available) > 0 {
		example = e.Available[0]
	}
	fmt.Fprintf(&b, "  stack:\n    %s: %s\n", e.Kind, example)
	if len(e.Available) > 0 {
		fmt.Fprintf(&b, "\nDrivers in profile %q: %s", e.Profile, strings.Join(e.Available, ", "))
	} else {
		fmt.Fprintf(&b, "\nProfile %q has no %s driver; add one with Profile.With", e.Profile, e.Kind)
	}
	return b.String()
}

func isOff(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", Off, "none", "false", "disabled":
		return true
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
