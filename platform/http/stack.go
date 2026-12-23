package httpx

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/datakaveri/dx-common-go/internal/transport/clientip"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// This file is the standard middleware stack every service gets from
// NewRouter.
//
// # Why it exists
//
// It should have existed from the first migration. The gin services installed
// `dxmw.Gin(logger, 30*time.Second, WithTracing())` — tracing, request id, real
// ip, request logging, CORS, compression, recovery and a timeout — and
// NewRouter replaced that with recovery ALONE. So every service that adopted
// the platform router silently lost six of the eight, and the router's own doc
// comment claimed tracing was always-on while nothing installed it. Nine
// services ran with no request log and no trace.
//
// That is exactly the failure the platform exists to prevent, arriving through
// the platform itself: a default that must be remembered per service is a
// default that will be forgotten. So the stack is not optional and there is no
// WithTracing() to omit.
//
// # Global vs per-route
//
// Recovery, tracing, request id, real ip, logging and CORS are GLOBAL — they
// apply to health probes and /metrics too, because "why is readiness flapping"
// is answered by the same request log as everything else.
//
// The timeout and compression are PER-ROUTE, and that split is the whole
// reason this is not one r.Use() chain: both are actively harmful to a
// streaming response. A context deadline kills an SSE stream mid-flight, and a
// buffering compressor holds events until the buffer fills, which is
// indistinguishable from a hung agent. Routes marked Streaming() skip both.

// DefaultTimeout bounds a non-streaming request.
//
// It matches what the gin stack used, so migrating a service does not change
// how long a slow upstream is tolerated.
const DefaultTimeout = 30 * time.Second

// DefaultMaxBodyBytes caps a request body when a service does not choose its
// own limit. 1 MiB is ample for the JSON these APIs accept and small enough
// that an unbounded body cannot exhaust memory. A service that must accept
// larger bodies — GeoJSON in dx-dataplane-ogc-go, uploads in
// dx-files-connect-api-go — raises RouterSpec.MaxBodyBytes, and one that
// streams and bounds its own upload sets it negative to opt out.
const DefaultMaxBodyBytes = 1 << 20 // 1 MiB

// compressionLevel is gzip's default. Higher costs CPU on every response for
// single-digit percentage gains on the JSON these services return.
const compressionLevel = 5

// CORSConfig configures the CORS middleware.
type CORSConfig struct {
	AllowedOrigins []string
	AllowedMethods []string
	AllowedHeaders []string
	// MaxAge is the pre-flight cache lifetime in seconds.
	MaxAge int
}

// DefaultCORS mirrors the legacy default the gin services ran, so migrating
// does not silently change which origins a browser may call from.
func DefaultCORS() CORSConfig {
	return CORSConfig{
		AllowedOrigins: []string{"*"},
		AllowedMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		// Browsers preflight non-standard headers and block any not listed:
		// Idempotency-Key (checkout retries) and did (delegation, appid.HeaderDID).
		AllowedHeaders: []string{"Accept", "Authorization", "Content-Type", "X-Request-ID", "Idempotency-Key", "did"},
		MaxAge:         86400,
	}
}

// globalStack is the middleware every request passes, in order.
//
// Recovery is installed by NewRouter BEFORE this, so a panic in any of these
// is caught too.
func globalStack(log *slog.Logger, cors CORSConfig) []func(http.Handler) http.Handler {
	return []func(http.Handler) http.Handler{
		// Tracing outermost of the observability group, so the span covers the
		// whole request including the time spent in the rest of the stack.
		otelhttp.NewMiddleware("http.server"),
		// RED metrics next, so the measured duration matches the span's and
		// covers everything below. Bounded labels only (route template, status
		// class) — see redMetrics.
		redMetrics,
		requestID,
		// Capture BEFORE RealIP, and the order is load-bearing. RealIP
		// overwrites RemoteAddr with a value taken from a client-supplied
		// header, destroying the one address that cannot be forged; Capture
		// stashes the real transport peer first so anything making a SECURITY
		// decision (rate-limit keys, audit attribution) has something
		// trustworthy to fall back to. Swap these two and transport/clientip's
		// fallback silently becomes attacker-controlled (ROADMAP P1-4).
		clientip.Capture,
		// The request id goes onto the context as a log correlation
		// attribute, so every line logged under this request — by the
		// platform or by the service, with any *Context method — carries it.
		// The trace and span ids need no step: the log pipeline reads them
		// from the span otelhttp started above.
		correlate(log),
		// RealIP rewrites RemoteAddr from X-Forwarded-For / X-Real-IP. Every
		// service here sits behind the gateway, so without it the request log
		// records the gateway's address for every caller.
		//
		// It takes the LEFTMOST X-Forwarded-For entry, which is the one a
		// remote client can write, so its output is fit for a log line and not
		// for a decision. Use transport/clientip for the latter.
		//nolint:staticcheck // SA1019: deprecated for exactly the spoofing described above; kept for logs, see clientip
		middleware.RealIP,
		requestLogger(log),
		corsMiddleware(cors),
	}
}

// RequestIDHeader carries the correlation id in and out.
const RequestIDHeader = "X-Request-ID"

type requestIDKey struct{}

// RequestID honours a valid inbound X-Request-ID header (non-empty, up to 128
// URL-safe identifier characters), generates a fresh UUID otherwise, echoes it
// on the X-Request-ID response header, and stores it on the request context
// for RequestIDFrom.
//
// NewRouter installs this automatically; edges that build a custom proxy
// handler outside NewRouter (such as dx-gateway-go) call RequestID directly so
// correlation-id validation and lookup stay identical across the fleet.
func RequestID(next http.Handler) http.Handler {
	return requestID(next)
}

// requestID honours an inbound correlation id, generates one when absent, puts
// it on the context and ECHOES it on the response.
//
// chi's own RequestID is not used: it neither honours the inbound header
// reliably nor sets a response header. Both matter here. Every service sits
// behind dx-gateway, so the id has to survive the gateway→service hop to join
// the two log lines, and echoing it is what lets a client quote the id of the
// request that failed.
func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if !validRequestID(id) {
			id = uuid.NewString()
		}
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

// maxRequestIDLen bounds a client-supplied correlation id — generous for any
// real id (a UUID is 36), small enough that an oversized header cannot bloat
// every log line and index entry the id lands in.
const maxRequestIDLen = 128

// validRequestID reports whether a client-supplied X-Request-ID is safe to
// honour: non-empty, within the length bound, URL-safe identifier characters
// only. An invalid one is replaced with a generated id rather than propagated —
// it is echoed to clients and stamped onto logs, traces and downstream
// requests, so honouring an arbitrary one is a log-injection and cardinality
// vector (GW-3).
func validRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLen {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return false
		}
	}
	return true
}

// RequestIDFrom returns the correlation id for this request, or "" outside the
// stack. Include it when logging from a handler so the line joins the request.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// requestLogger logs one line per completed request.
//
//	request  method=POST path=/iudx/v2/apd/dmp/mor status=201 duration_ms=12.4
//	         bytes=310 request_id=… user_id=… remote_addr=…
//
// request_id joins it to every other line of the request (and the client
// sees the same id in X-Request-ID); status and duration_ms answer a latency
// question without a tracing backend. Milliseconds as a number, rounded to
// 0.1 ms, because "duration": 0.170177447 is read wrong at a glance.
//
// user_id is the authenticated caller's id (the Keycloak subject UUID) when
// the route authenticated one. It is a pseudonymous id, never a name or an
// email: it lets "what did this user's requests do" be answered from the logs,
// while the person behind the id stays in Keycloak and the audit store.
//
// Health probes and /metrics are logged at DEBUG: kubelet and Prometheus call
// them every few seconds, and at INFO they bury every real request.
func requestLogger(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			facts := &requestFacts{}

			next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), requestFactsKey{}, facts)))

			level := slog.LevelInfo
			if isOpsPath(r.URL.Path) {
				level = slog.LevelDebug
			}
			ctx := r.Context()
			if !log.Enabled(ctx, level) {
				return
			}
			attrs := []slog.Attr{
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rec.status),
				slog.Float64("duration_ms", durationMS(time.Since(start))),
				slog.Int("bytes", rec.bytes),
				slog.String("request_id", RequestIDFrom(ctx)),
			}
			if facts.userID != "" {
				attrs = append(attrs, slog.String("user_id", facts.userID))
			}
			attrs = append(attrs, slog.String("remote_addr", r.RemoteAddr))
			// trace_id and span_id are added by the log pipeline from ctx: they
			// are absent when tracing is off rather than written empty.
			log.LogAttrs(ctx, level, "request", attrs...)
		})
	}
}

// requestFacts carries what the request line learns from further down the
// stack. Authentication runs per route, INSIDE requestLogger, so the subject
// it puts on the context is invisible to requestLogger's own context; the
// route records it here instead (recordSubject).
type requestFacts struct{ userID string }

type requestFactsKey struct{}

// recordSubject notes the authenticated caller for the request line, and adds
// user_id to the request's log correlation so the handler's own lines carry it
// too. It runs right after the route's Authenticate middleware.
func recordSubject(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sub, ok := identity.From(r.Context()); ok && sub.ID != "" {
			if f, ok := r.Context().Value(requestFactsKey{}).(*requestFacts); ok {
				f.userID = sub.ID
			}
			r = r.WithContext(dxlog.With(r.Context(), slog.String("user_id", sub.ID)))
		}
		next.ServeHTTP(w, r)
	})
}

// isOpsPath reports the operational endpoints NewRouter mounts itself.
func isOpsPath(p string) bool {
	return p == "/healthz/live" || p == "/healthz/ready" || p == "/metrics"
}

// durationMS is d in milliseconds, rounded to 0.1 ms.
func durationMS(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Millisecond)*10) / 10
}

// correlate adds the request id to the request's log correlation attributes
// (platform/observability/log.With), so every line logged under the request
// joins it. It carries no user identity yet: authentication has not run;
// recordSubject adds user_id once it has.
//
// It also records which logger this router writes to, for the handler
// adapters under it (routerLogger).
func correlate(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := dxlog.With(r.Context(), slog.String("request_id", RequestIDFrom(r.Context())))
			ctx = context.WithValue(ctx, routerLoggerKey{}, log)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

type routerLoggerKey struct{}

// routerLogger returns the logger of the router serving r, or nil outside one.
//
// A handler adapter logs a failure to the logger it was given with
// WithLogger, else to its router's (so RouterSpec.Logger decides for every
// handler under it, as it always has), else to the platform logger. This is
// private plumbing between the router and its adapters: service code never
// reads a logger from a context.
func routerLogger(r *http.Request) *slog.Logger {
	l, _ := r.Context().Value(routerLoggerKey{}).(*slog.Logger)
	return l
}

// statusRecorder captures the status and size for the request log.
//
// It forwards Flush so a streaming handler still reaches the client
// incrementally — without it, wrapping the writer would turn SSE into a
// response delivered all at once at the end, which is the same bug as
// compressing it.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusRecorder) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

func (w *statusRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer, so a
// handler can set a write deadline on a long-lived stream.
func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// corsMiddleware adds CORS headers and answers pre-flight requests.
func corsMiddleware(cfg CORSConfig) func(http.Handler) http.Handler {
	methods := strings.Join(cfg.AllowedMethods, ", ")
	headers := strings.Join(cfg.AllowedHeaders, ", ")
	maxAge := strconv.Itoa(cfg.MaxAge)
	allowAll := len(cfg.AllowedOrigins) == 1 && cfg.AllowedOrigins[0] == "*"

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if origin := r.Header.Get("Origin"); origin != "" {
				if !allowAll {
					// Always Vary on Origin when using an explicit allowlist so
					// shared caches do not serve a disallowed response (lacking
					// Access-Control-Allow-Origin) to an allowed origin later.
					w.Header().Add("Vary", "Origin")
				}
				switch {
				case allowAll:
					w.Header().Set("Access-Control-Allow-Origin", "*")
					w.Header().Set("Access-Control-Allow-Methods", methods)
					w.Header().Set("Access-Control-Allow-Headers", headers)
					w.Header().Set("Access-Control-Max-Age", maxAge)
				case originAllowed(cfg.AllowedOrigins, origin):
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Access-Control-Allow-Methods", methods)
					w.Header().Set("Access-Control-Allow-Headers", headers)
					w.Header().Set("Access-Control-Max-Age", maxAge)
				}
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func originAllowed(allowed []string, origin string) bool {
	for _, a := range allowed {
		if a == origin {
			return true
		}
	}
	return false
}

// perRoute wraps a route handler with the middleware that must NOT apply to a
// streaming route: the request timeout and response compression. On streaming
// routes it also clears any socket write deadline set by http.Server.WriteTimeout
// so SSE feeds and large downloads are not terminated at 30s.
func perRoute(h http.HandlerFunc, streaming bool, timeout time.Duration) http.HandlerFunc {
	if streaming {
		return func(w http.ResponseWriter, r *http.Request) {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
			h(w, r)
		}
	}
	var wrapped http.Handler = h
	wrapped = middleware.Compress(compressionLevel)(wrapped)
	if timeout > 0 {
		wrapped = middleware.Timeout(timeout)(wrapped)
	}
	return wrapped.ServeHTTP
}

// resolveTimeout maps the RouterSpec value onto an effective duration: zero
// takes the default, negative disables.
//
// Negative-means-off rather than zero-means-off because zero is what a struct
// literal that forgot the field produces, and "forgot to set it" must not be
// the way a service ends up with no request timeout at all.
func resolveTimeout(d time.Duration) time.Duration {
	switch {
	case d == 0:
		return DefaultTimeout
	case d < 0:
		return 0
	default:
		return d
	}
}

// resolveMaxBodyBytes maps the RouterSpec value onto an effective cap: zero
// takes the default, negative disables it. Mirrors resolveTimeout, and for the
// same reason — zero is what a struct literal that omitted the field produces,
// and "forgot to set it" must not be how a service ends up with no body limit
// at all.
func resolveMaxBodyBytes(n int64) int64 {
	switch {
	case n == 0:
		return DefaultMaxBodyBytes
	case n < 0:
		return 0 // disabled — unlimited
	default:
		return n
	}
}

// carryMaxBody records the effective request-body cap on the context so the
// JSON binder and BodyReader enforce the operator-configured limit.
//
// It does NOT wrap r.Body. A blanket MaxBytesReader at the default would
// truncate the services that legitimately read larger bodies themselves —
// dx-files-connect-api-go streams 64 MiB uploads, dx-dataplane-ogc-go accepts
// multi-megabyte GeoJSON — before their own bound ever ran. Enforcement is at
// the point of the read instead: decodeBody for the JSON path, BodyReader for
// a custom Binder, each reading this limit.
func carryMaxBody(n int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(withMaxBodyBytes(r.Context(), n)))
		})
	}
}
