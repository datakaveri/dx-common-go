package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/observability/health"
)

// RouteSet is a declarative route table.
//
// Routes are DATA rather than imperative registration calls, which is what
// makes them diffable against the OpenAPI spec in a test (AssertNoDrift). The
// current middleware silently passes a request whose route is absent from the
// spec, so drift has had nothing to catch it.
type RouteSet struct {
	// Prefix is prepended to every route's path, relative to the router's Base.
	Prefix string
	Routes []Route
}

// Route is one endpoint.
type Route struct {
	Method string
	Path   string
	// Handler comes from Handle, HandleVoid or HandleRaw. It is a plain
	// http.HandlerFunc so the router backend stays swappable — nothing in a
	// service knows which router is mounted underneath.
	Handler http.HandlerFunc
	// Roles restricts the route to callers holding at least one of them. Empty
	// means any authenticated subject.
	Roles []string
	// Public bypasses authentication entirely. Name it explicitly at the route
	// rather than by path convention: a route that is public by accident is the
	// kind of mistake nobody notices in review.
	Public bool
	// Optional serves anonymous callers but still resolves identity when one
	// is supplied, so the handler can widen its result.
	//
	// Distinct from Public, which means "no identity expected at all" — a JWKS
	// document or a health probe. Conflating them is how a public read ends up
	// anonymous even for a signed-in caller.
	Optional bool
	// Stream marks a long-lived streaming response — SSE, a chunked feed, a
	// large download.
	//
	// It exempts the route from the request timeout and from response
	// compression, both of which are correct for a request/response endpoint
	// and wrong for a stream: the deadline cuts the stream off mid-flight, and
	// a buffering compressor holds events until its buffer fills, which looks
	// exactly like an agent that has stopped responding.
	Stream bool

	// OpID is the OpenAPI operationId, used by AssertNoDrift.
	OpID string
}

// AuthSpec is the router's authentication wiring.
//
// One type replacing `type AuthConfig struct{SharedSecret string; JWT ...}`,
// which is currently redeclared in 17 service files.
type AuthSpec struct {
	// Authenticate verifies the caller and puts a Subject on the context. It is
	// supplied rather than constructed here so platform/http stays free of any
	// dependency on JWT or workload verification — an edge package should route and
	// render, not decide what a valid credential is.
	Authenticate func(http.Handler) http.Handler
	// OptionalAuthenticate verifies a credential when one is present and passes
	// anonymous callers through untouched, for routes marked httpx.Optional().
	// Populated automatically by RouterSpec{App: app} when the identity driver
	// supports optional resolution.
	OptionalAuthenticate func(http.Handler) http.Handler
	// AllowAnonymous lets an unauthenticated request reach a non-Public route.
	//
	// It is spelled as an opt-OUT so the zero value is the safe one: a service
	// that forgets to configure this gets authentication enforced, not skipped.
	// A bool named RequireAuth would default to false and quietly open every
	// route in the group.
	AllowAnonymous bool
}

// RouterSpec configures NewRouter.
type RouterSpec struct {
	// Base is the API base path, e.g. "/iudx/v2/acl".
	Base string
	// URNs is the service's URN namespace token, e.g. "acl".
	URNs URNSpace
	// Health is mounted at /healthz/live and /healthz/ready.
	Health *health.Registry
	// Metrics is mounted at /metrics when non-nil.
	Metrics http.Handler
	// Docs is mounted at DocsPath when non-nil.
	Docs     http.Handler
	DocsPath string
	// OpenAPI, when set, serves the service's OpenAPI document at DocsPath
	// (unless Docs is set) and checks requests, and optionally responses,
	// against it. A request that does not match is answered with a 400
	// through the router's error path, so ProblemWriter and Style shape it.
	//
	//	OpenAPI: doc.Mount(openapi.FromConfig(cfg.OpenAPI)),
	OpenAPI OpenAPI
	// Auth wires authentication onto Base. Routes marked Public bypass it.
	Auth AuthSpec
	// Mappers are error mappers applied to every handler under this router, and
	// to its auth gates.
	//
	// They reach a handler through the request context rather than through the
	// adapter's options, because Handle has already run by the time NewRouter
	// sees a route. A mapper registered per handler with WithMappers is tried
	// FIRST; these run after it.
	Mappers []ErrorMapper
	// Middleware runs on every request, after the platform's own stack.
	Middleware []func(http.Handler) http.Handler

	// Logger receives the router's own lines: the request line, 5xx causes,
	// recovered panics, unmatched routes and role denials. Leave it nil: the
	// router then logs to the platform logger that bootstrap installs
	// (slog.Default, which is App.Logger).
	Logger *slog.Logger

	// Timeout bounds a non-streaming request. Zero selects DefaultTimeout;
	// NEGATIVE disables it. Routes marked Streaming() are exempt either way —
	// a deadline kills an SSE stream mid-flight.
	Timeout time.Duration

	// MaxBodyBytes caps a request body on the binding path. Zero selects
	// DefaultMaxBodyBytes (1 MiB); NEGATIVE disables the cap for a service that
	// enforces its own bound on a streaming upload. The limit reaches the JSON
	// binder and httpx.BodyReader through the request context, so a custom
	// Binder that reads the body itself honours the same policy. Feed it from
	// config.Server.MaxBodyBytes so SERVER_MAX_BODY_BYTES is the effective cap.
	MaxBodyBytes int64

	// CORS configures the CORS middleware. Nil selects DefaultCORS(), which
	// matches what the gin stack served, so migrating changes nothing a
	// browser can observe.
	CORS *CORSConfig

	// Style is the response style: how results and errors look on the wire
	// (platform/http/style). Nil selects the DX style, which is what every
	// router built before styles existed produces, byte for byte. A
	// ProblemWriter, when set, still renders errors.
	Style *style.Style

	// App, when set, fills Health, Auth.Authenticate and Style from the
	// application's stack wherever the spec leaves them unset. Pass the
	// *bootstrap.App.
	App App

	// ProblemWriter renders every error the router writes (handler errors,
	// auth gates, no-route, wrong-method, recovered panics) in the service's
	// own shape. Nil keeps the platform Problem shape.
	ProblemWriter ProblemWriter
}

// OpenAPI is what RouterSpec.OpenAPI takes: an OpenAPI document with what to
// do with it. platform/http/openapi provides one (Document.Mount); the router
// does not depend on it, so a service without a document does not build the
// OpenAPI library in.
type OpenAPI interface {
	// Docs serves the document, at paths relative to where it is mounted.
	Docs() http.Handler
	// Validator checks requests (and, if configured, responses); a refusal
	// is written with fail.
	Validator(fail func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler
}

// chiPathValue reads a chi route parameter — the platform's single point of chi
// knowledge for path extraction. Stateless (it reads the per-request route
// context), so one shared value serves every router.
var chiPathValue PathValueFunc = func(req *http.Request, name string) string {
	return chi.URLParam(req, name)
}

// NewRouter builds the standard router: the platform middleware stack, the
// operational endpoints, then the service's routes under Base with
// authentication applied.
//
// It replaces, per service: a redeclared AuthConfig (17 files), an identical
// okHandler (13), an identical 5-line auth-resolver block (19 places), and a
// hand-wired 7-line middleware stack (14 services).
//
// Tracing is not an option and not a WithTracing() opt-in. That opt-in is
// precisely why 13 of 18 services run with no tracing middleware today: an
// observability default that must be asked for is an observability default
// that will be forgotten.
func NewRouter(spec RouterSpec, sets ...RouteSet) http.Handler {
	spec = spec.fromApp()
	log := spec.Logger
	if log == nil {
		log = slog.Default()
	}
	r := chi.NewRouter()

	// The response style, for the handler adapters and the error writers. A
	// nil or DX style changes nothing, so it is not even installed.
	if spec.Style != nil && spec.Style.Format != style.DX {
		r.Use(withStyle(spec.Style))
	}

	// A service's own error shape, when it has one. Ahead of recovery only so
	// the recovered-panic 500 renders through it too; it cannot panic.
	if spec.ProblemWriter != nil {
		r.Use(withProblemWriter(spec.ProblemWriter))
	}

	// Recovery FIRST, so it wraps every other middleware and every handler. A
	// panic in a later middleware is just as fatal as one in a handler.
	r.Use(recoverPanics(log))

	// The router backend reports path parameters, carried on each request's
	// context rather than a process-global, so nothing else in the platform
	// knows chi is here AND two routers never clobber each other's accessor
	// (ROADMAP P2-5). The func only reads chi's route context, which chi has
	// populated by the time a handler calls PathValue.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, withPathValue(req, chiPathValue))
		})
	})

	// Then the standard stack: tracing, request id, real ip, request logging,
	// CORS. Not optional and not opt-in — see stack.go for why the previous
	// arrangement (recovery alone, plus a doc comment claiming tracing was
	// always-on) left nine services with no request log and no traces.
	cors := DefaultCORS()
	if spec.CORS != nil {
		cors = *spec.CORS
	}
	for _, mw := range globalStack(log, cors) {
		r.Use(mw)
	}
	// Recover inside globalStack as well so handler/middleware panics carry
	// request_id and trace_id, emit an access log line, and increment 5xx RED
	// metrics (while the outer recoverPanics above guards globalStack itself).
	r.Use(recoverPanics(log))

	if spec.URNs != "" {
		urns := spec.URNs
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), routerURNsKey{}, urns)))
			})
		})
	}

	maxBody := resolveMaxBodyBytes(spec.MaxBodyBytes)
	r.Use(carryMaxBody(maxBody))

	// Service middleware last, so it sees a request that already carries a
	// request id and a trace context.
	for _, mw := range spec.Middleware {
		r.Use(spec.renders(mw))
	}

	// The OpenAPI check after the service's middleware, where services
	// placed it when they wired it themselves (an audit layer then records a
	// refused request too). Enforce MaxBodyBytes before OpenAPI buffers the
	// request body on non-streaming routes so oversized unauthenticated
	// payloads cannot exhaust memory.
	if spec.OpenAPI != nil {
		streamMatcher := buildStreamMatcher(spec.Base, sets)
		o := &options{log: log, urns: spec.URNs}
		validatorMW := spec.OpenAPI.Validator(func(w http.ResponseWriter, req *http.Request, err error) {
			writeError(w, req, err, o)
		})
		r.Use(func(next http.Handler) http.Handler {
			checked := validatorMW(next)
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if maxBody > 0 && req.Body != nil && (streamMatcher == nil || !streamMatcher(req)) {
					req.Body = http.MaxBytesReader(w, req.Body, maxBody)
				}
				checked.ServeHTTP(w, req)
			})
		})
	}

	// Publish the service's error mappers so every handler adapter under this
	// router can reach them. Installed for the whole router rather than only
	// the Base group: a Public route's handler renders errors the same way.
	if len(spec.Mappers) > 0 {
		mappers := spec.Mappers
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				next.ServeHTTP(w, req.WithContext(withMappers(req.Context(), mappers)))
			})
		})
	}

	// A request that matches NO route, and one that matches a path but not its
	// method, are answered by chi's defaults: the bare text "404 page not
	// found", logged as an ordinary 404 and nothing else. Both are then
	// indistinguishable from a handler's own 404 — "this entity does not
	// exist" reads exactly like "this ENDPOINT does not exist", which is the
	// single most expensive minute in debugging a new client. Say which it is,
	// in the log and in the body, and answer in the platform's error shape so
	// a client parses one format rather than two.
	r.NotFound(noRouteHandler(log))
	r.MethodNotAllowed(methodNotAllowedHandler(log))

	timeout := resolveTimeout(spec.Timeout)

	// Operational endpoints sit OUTSIDE Base and outside authentication:
	// kubelet does not carry a bearer token, and a readiness probe that needs
	// one fails closed for the wrong reason.
	if spec.Health != nil {
		r.Get("/healthz/live", spec.Health.Live())
		r.Get("/healthz/ready", spec.Health.Ready())
	}
	if spec.Metrics != nil {
		r.Method(http.MethodGet, "/metrics", spec.Metrics)
	}
	if spec.Docs == nil && spec.OpenAPI != nil {
		spec.Docs = spec.OpenAPI.Docs()
	}
	if spec.Docs != nil {
		path := spec.DocsPath
		if path == "" {
			path = "/docs"
		}
		// StripPrefix, so the handler sees paths RELATIVE to where it is
		// mounted — "/" and "/openapi.json" rather than "/docs" and
		// "/docs/openapi.json".
		//
		// chi's Mount alone does not do this: it records the remainder on the
		// route context but leaves r.URL.Path untouched, so any handler that
		// routes on URL.Path (a http.ServeMux, openapi.Handler, anything not
		// chi) matched nothing and 404'd on every docs route. A mounted chi
		// sub-router is unaffected — it reads the route context, not the URL.
		r.Mount(path, http.StripPrefix(strings.TrimSuffix(path, "/"), spec.Docs))
	}

	base := spec.Base
	if base == "" {
		base = "/"
	}

	// A route cannot be Optional AND carry Roles: Optional short-circuits below
	// and the roles would be silently dropped, leaving a route that DECLARES a
	// role gate and enforces nothing.
	//
	// A panic at registration rather than a validation error, because this is
	// unreachable in a correct program and reachable only by writing the two
	// options together — the same reasoning as the Handle/HandleOptional
	// pairing check. A drift check cannot catch it: the spec and the route
	// would agree about the roles while nothing enforced them.
	for _, set := range sets {
		for _, rt := range set.Routes {
			if rt.Optional && len(rt.Roles) > 0 {
				panic("httpx.NewRouter: " + rt.Method + " " + set.Prefix + rt.Path +
					" declares both Optional and Roles — Optional serves anonymous callers, so " +
					"the role gate would never run. Drop one.")
			}
			if rt.Public && len(rt.Roles) > 0 {
				panic("httpx.NewRouter: " + rt.Method + " " + set.Prefix + rt.Path +
					" declares both Public and Roles — a public route has no subject to read " +
					"roles from. Drop one.")
			}
		}
	}

	r.Route(base, func(br chi.Router) {
		public, optional, protected := splitRoutesThree(sets)

		// perRoute adds the timeout and compression, which are per-route rather
		// than global because both break a streaming response: a deadline kills
		// an SSE stream mid-flight and a buffering compressor withholds events.
		for _, rt := range public {
			br.Method(rt.Method, rt.Path, perRoute(rt.Handler, rt.Stream, timeout))
		}

		if len(optional) > 0 {
			br.Group(func(or chi.Router) {
				optAuth := spec.Auth.OptionalAuthenticate
				if optAuth == nil {
					optAuth = spec.Auth.Authenticate
				}
				if optAuth != nil {
					or.Use(spec.renders(optAuth))
				}
				or.Use(recordSubject)
				for _, rt := range optional {
					or.Method(rt.Method, rt.Path, perRoute(rt.Handler, rt.Stream, timeout))
				}
			})
		}

		if len(protected) == 0 {
			return
		}
		br.Group(func(pr chi.Router) {
			if spec.Auth.Authenticate != nil {
				pr.Use(spec.renders(spec.Auth.Authenticate))
			}
			// After authentication, so the request line can name the caller.
			pr.Use(recordSubject)
			for _, rt := range protected {
				h := rt.Handler
				if len(rt.Roles) > 0 {
					h = requireRoles(h, rt.Roles, spec.Mappers, log)
				} else if !spec.Auth.AllowAnonymous {
					// Enforce a verified subject at the ROUTE, not by relying on
					// the handler's request type embedding Actor. Otherwise a
					// handler that happens not to need the caller's identity —
					// one taking httpx.None — is silently public despite sitting
					// in the protected group. That is precisely the "public by
					// accident" mistake nobody catches in review.
					h = requireSubject(h, spec.Mappers, log)
				}
				pr.Method(rt.Method, rt.Path, perRoute(h, rt.Stream, timeout))
			}
		})
	})

	return r
}

type routerURNsKey struct{}

func routerURNs(r *http.Request) URNSpace {
	if r == nil {
		return ""
	}
	u, _ := r.Context().Value(routerURNsKey{}).(URNSpace)
	return u
}

func buildStreamMatcher(base string, sets []RouteSet) func(*http.Request) bool {
	if base == "" {
		base = "/"
	}
	var count int
	mux := chi.NewRouter()
	mux.Route(base, func(br chi.Router) {
		for _, set := range sets {
			for _, rt := range set.Routes {
				if rt.Stream {
					count++
					br.MethodFunc(rt.Method, joinPath(set.Prefix, rt.Path), func(http.ResponseWriter, *http.Request) {})
				}
			}
		}
	})
	if count == 0 {
		return nil
	}
	return func(r *http.Request) bool {
		return mux.Match(chi.NewRouteContext(), r.Method, r.URL.Path)
	}
}

// splitRoutesThree separates public, optional-auth, and required-auth routes,
// flattening each set's prefix into the route path.
func splitRoutesThree(sets []RouteSet) (public, optional, protected []Route) {
	for _, set := range sets {
		for _, rt := range set.Routes {
			rt.Path = joinPath(set.Prefix, rt.Path)
			switch {
			case rt.Public:
				public = append(public, rt)
			case rt.Optional:
				optional = append(optional, rt)
			default:
				protected = append(protected, rt)
			}
		}
	}
	return public, optional, protected
}

func joinPath(prefix, path string) string {
	prefix = strings.TrimSuffix(prefix, "/")
	switch {
	case path == "" || path == "/":
		if prefix == "" {
			return "/"
		}
		return prefix
	case !strings.HasPrefix(path, "/"):
		path = "/" + path
	}
	return prefix + path
}

// Routes is a small helper for assembling a RouteSet.
func Routes(prefix string, routes ...Route) RouteSet {
	return RouteSet{Prefix: prefix, Routes: routes}
}

// GET/POST/PUT/PATCH/DELETE build a Route. They keep a route table readable as
// a table rather than as five-field struct literals.
func GET(path string, h http.HandlerFunc, opts ...RouteOption) Route {
	return route(http.MethodGet, path, h, opts)
}
func POST(path string, h http.HandlerFunc, opts ...RouteOption) Route {
	return route(http.MethodPost, path, h, opts)
}
func PUT(path string, h http.HandlerFunc, opts ...RouteOption) Route {
	return route(http.MethodPut, path, h, opts)
}
func PATCH(path string, h http.HandlerFunc, opts ...RouteOption) Route {
	return route(http.MethodPatch, path, h, opts)
}
func DELETE(path string, h http.HandlerFunc, opts ...RouteOption) Route {
	return route(http.MethodDelete, path, h, opts)
}

// RouteOption configures a Route.
type RouteOption func(*Route)

// Roles restricts a route to callers holding at least one of them.
func Roles(roles ...string) RouteOption {
	return func(r *Route) { r.Roles = roles }
}

// Public marks a route as unauthenticated — no identity is resolved or
// expected. For a route that should serve anonymous callers but still see a
// caller when one is present, use Optional.
func Public() RouteOption { return func(r *Route) { r.Public = true } }

// Optional marks a route that serves anonymous callers AND sees a verified
// caller when one is supplied.
//
// Its handler must take a request embedding httpx.OptionalActor and be built
// with HandleOptional; Handle rejects such a request type at construction, so
// a mismatch fails at boot rather than leaking at runtime.
func Optional() RouteOption { return func(r *Route) { r.Optional = true } }

// Streaming marks a route as a long-lived streaming response, exempting it
// from the request timeout and from response compression.
//
// Use it for SSE, chunked feeds and large downloads. Pair it with HandleRaw —
// the envelope cannot express a stream — and remember the handler must flush.
func Streaming() RouteOption { return func(r *Route) { r.Stream = true } }

// OpID records the OpenAPI operationId, for the spec-drift test.
func OpID(id string) RouteOption { return func(r *Route) { r.OpID = id } }

func route(method, path string, h http.HandlerFunc, opts []RouteOption) Route {
	rt := Route{Method: method, Path: path, Handler: h}
	for _, o := range opts {
		o(&rt)
	}
	return rt
}

// noRouteHandler answers a request whose path matches no registered route.
//
// Logged at WARN, not Info: nothing in the service asked for this path, so it
// is either a client pointed at the wrong version/prefix or a route that was
// meant to be registered and is not. Both deserve to be visible without
// turning on debug.
func noRouteHandler(log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.WarnContext(r.Context(), "no route matched — the path is not registered on this service",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path))
		respondProblem(w, markNoRoute(r), ToProblem(errors.NotFound(
			"no endpoint is registered for "+r.Method+" "+r.URL.Path), nil))
	}
}

// methodNotAllowedHandler answers a request whose path exists under a
// different method. Distinguished from the no-route case because the fix is
// different: the caller has the right URL and the wrong verb.
func methodNotAllowedHandler(log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.WarnContext(r.Context(), "method not allowed — the path is registered under a different method",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path))
		p := ToProblem(errors.Validation(
			r.Method+" is not allowed on "+r.URL.Path), nil)
		p.Status = http.StatusMethodNotAllowed
		respondProblem(w, markNoRoute(r), p)
	}
}
