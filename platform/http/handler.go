package httpx

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"reflect"

	"github.com/datakaveri/dx-common-go/internal/logging"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/paging"
)

// Handler is the platform handler shape.
//
// No framework type appears in it, so the same function runs under any router
// and is called directly in a test — no engine, no ResponseRecorder.
type Handler[Req, Res any] func(ctx context.Context, req Req) (Res, error)

// Created wraps a result to render as 201.
type Created[T any] struct{ Value T }

// Accepted wraps a result to render as 202, for work that continues after the
// response.
type Accepted[T any] struct{ Value T }

// options carries what the adapter needs from the router.
type options struct {
	urns    URNSpace
	mappers []ErrorMapper
	log     *slog.Logger // nil: the router's logger, else the platform logger
	title   string
	detail  string
	headers map[string]string
}

// Option configures a handler adapter.
type Option func(*options)

// WithURNs sets the service's URN namespace.
func WithURNs(s URNSpace) Option { return func(o *options) { o.urns = s } }

// WithMappers registers error mappers, tried before the platform's own rules.
func WithMappers(m ...ErrorMapper) Option {
	return func(o *options) { o.mappers = append(o.mappers, m...) }
}

// WithLogger sets the logger this handler's failures are written to. Without
// it they go to the router's logger (RouterSpec.Logger), and without that to
// the platform logger, which is what a service wants: leave it unset.
//
// It takes a *slog.Logger. Until roadmap Phase 5 it also takes a *zap.Logger,
// so services that pass one keep compiling.
func WithLogger[L logging.Compat](l L) Option {
	return func(o *options) { o.log = logging.ToSlog(l) }
}

// logger returns the logger for a failure on r: the handler's own, else its
// router's, else the platform logger.
func (o *options) logger(r *http.Request) *slog.Logger {
	if o.log != nil {
		return o.log
	}
	if l := routerLogger(r); l != nil {
		return l
	}
	return slog.Default()
}

// WithMessage sets the envelope's title and detail for a successful response.
func WithMessage(title, detail string) Option {
	return func(o *options) { o.title, o.detail = title, detail }
}

// WithResponseHeaders sets static response headers on EVERY response from the
// route (success and error alike), before the body is written. The common use
// is signalling a deprecated endpoint — Deprecation (RFC 8594) and a Link to its
// successor — but it is general. Keys are canonicalised by http.Header.Set.
func WithResponseHeaders(h map[string]string) Option {
	return func(o *options) {
		if o.headers == nil {
			o.headers = make(map[string]string, len(h))
		}
		for k, v := range h {
			o.headers[k] = v
		}
	}
}

func resolve(opts []Option) *options {
	o := &options{title: "Success"}
	for _, f := range opts {
		f(o)
	}
	return o
}

// applyStaticHeaders writes the route's WithResponseHeaders onto the response
// before any body, so they ride both success and error responses.
func applyStaticHeaders(w http.ResponseWriter, o *options) {
	for k, v := range o.headers {
		w.Header().Set(k, v)
	}
}

// Handle adapts a Handler to an http.HandlerFunc: decode, authenticate,
// validate, invoke, then render.
//
// Every step a handler repeats today happens here exactly once.
func Handle[Req, Res any](h Handler[Req, Res], opts ...Option) http.HandlerFunc {
	// A request embedding OptionalActor on a Handle route would be served the
	// adapter's 401 before the handler ran, defeating the point of the type.
	// Caught at construction, in Wire, rather than at runtime.
	mustEmbedOptionalActor[Req](false, "Handle")
	return handle(h, opts...)
}

// handle is the shared adapter core. Handle and HandleOptional differ only in
// which request types they accept and what headers they add, so the actual
// decode/invoke/render path exists once.
func handle[Req, Res any](h Handler[Req, Res], opts ...Option) http.HandlerFunc {
	o := resolve(opts)
	return func(w http.ResponseWriter, r *http.Request) {
		applyStaticHeaders(w, o)
		req, err := bind[Req](r)
		if err != nil {
			writeError(w, r, err, o)
			return
		}
		res, err := h(r.Context(), req)
		if err != nil {
			writeError(w, r, err, o)
			return
		}
		writeResult(w, r, res, o)
	}
}

// HandleVoid is Handle for a handler with no response body. It writes 204.
func HandleVoid[Req any](h func(context.Context, Req) error, opts ...Option) http.HandlerFunc {
	o := resolve(opts)
	return func(w http.ResponseWriter, r *http.Request) {
		applyStaticHeaders(w, o)
		req, err := bind[Req](r)
		if err != nil {
			writeError(w, r, err, o)
			return
		}
		if err := h(r.Context(), req); err != nil {
			writeError(w, r, err, o)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleRaw is the escape hatch for responses the envelope cannot express:
// streams, blobs, SSE, redirects, 304s, negotiated media types.
//
// Roughly 20 of the fleet's 220 handlers need it — GeoJSON in
// dx-dataplane-ogc-go, downloads in dx-files-connect-api-go, SSE in
// dx-agent-runtime-go. Everything else should use Handle: an escape hatch that
// is easier than the main path stops being an escape hatch.
func HandleRaw[Req any](h func(context.Context, Req) (Response, error), opts ...Option) http.HandlerFunc {
	o := resolve(opts)
	return func(w http.ResponseWriter, r *http.Request) {
		applyStaticHeaders(w, o)
		req, err := bind[Req](r)
		if err != nil {
			writeError(w, r, err, o)
			return
		}
		res, err := h(r.Context(), req)
		if err != nil {
			writeError(w, r, err, o)
			return
		}
		if res == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err := res.Write(w, r); err != nil && !IsClientGone(err) {
			// Headers are already sent by this point, so the only honest thing
			// left is to record it.
			o.logger(r).ErrorContext(r.Context(), "writing raw response failed",
				slog.String("path", r.URL.Path), dxlog.Err(err))
		}
	}
}

// Response is anything that writes itself — the sanctioned exemptions from the
// envelope.
type Response interface {
	Write(w http.ResponseWriter, r *http.Request) error
}

// ResponseFunc adapts a function to Response.
type ResponseFunc func(http.ResponseWriter, *http.Request) error

// Write implements Response.
func (f ResponseFunc) Write(w http.ResponseWriter, r *http.Request) error { return f(w, r) }

// JSON writes a value as bare JSON, outside the envelope. For contracts the
// platform does not own — OGC GeoJSON, an MCP payload, a third-party webhook
// reply.
func JSON(status int, v any) Response {
	return ResponseFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		return json.NewEncoder(w).Encode(v)
	})
}

// Blob streams bytes with an explicit content type. size may be -1 when unknown.
func Blob(contentType string, size int64, body io.ReadCloser) Response {
	return ResponseFunc(func(w http.ResponseWriter, _ *http.Request) error {
		defer body.Close() //nolint:errcheck
		w.Header().Set("Content-Type", contentType)
		if size >= 0 {
			w.Header().Set("Content-Length", itoa(size))
		}
		w.WriteHeader(http.StatusOK)
		_, err := io.Copy(w, body)
		return err
	})
}

// Redirect issues a redirect.
func Redirect(status int, url string) Response {
	return ResponseFunc(func(w http.ResponseWriter, r *http.Request) error {
		http.Redirect(w, r, url, status)
		return nil
	})
}

// NotModified writes 304 with the validator that matched.
func NotModified(etag string) Response {
	return ResponseFunc(func(w http.ResponseWriter, _ *http.Request) error {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.WriteHeader(http.StatusNotModified)
		return nil
	})
}

// ── rendering ──────────────────────────────────────────────────────────────

func writeResult[Res any](w http.ResponseWriter, r *http.Request, res Res, o *options) {
	status := http.StatusOK
	urn := o.urns.Success()
	var body any = res
	var info *paging.Info

	switch v := any(res).(type) {
	case Response:
		// A Handle handler that returned a Response: honour it rather than
		// wrapping a writer in an envelope.
		if err := v.Write(w, nil); err != nil && !IsClientGone(err) {
			o.logger(r).ErrorContext(r.Context(), "writing response failed", dxlog.Err(err))
		}
		return
	case nil:
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Unwrap the status sentinels and the page envelope. Done reflectively
	// through an interface rather than a type switch on Created[T] because Go
	// cannot switch on a generic instantiation.
	if c, ok := any(res).(interface{ createdValue() any }); ok {
		status, urn, body = http.StatusCreated, o.urns.Created(), c.createdValue()
	} else if a, ok := any(res).(interface{ acceptedValue() any }); ok {
		status, body = http.StatusAccepted, a.acceptedValue()
	} else if p, ok := any(res).(interface{ Parts() (any, paging.Info) }); ok {
		items, pi := p.Parts()
		body, info = items, &pi
	}

	// None means "no payload", so drop the field entirely rather than emitting
	// "result": {}. Handlers for actions that acknowledge without returning
	// anything — a bookmark, a vote, a status change — are the users of this,
	// and the writer this package replaced omitted the key for them. Rendering
	// an empty object instead would be a visible envelope change for every such
	// endpoint. Setting the interface to nil is what lets omitempty fire.
	_, none := body.(None)
	if none {
		body = nil
	}

	if s := styleOf(r); s != nil {
		writeStyledResult(w, r, s, status, body, info, none, o.logger(r))
		return
	}

	env := envelope{Type: urn, Title: o.title, Detail: o.detail, Result: body, PaginationInfo: info}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(env)
}

func (c Created[T]) createdValue() any   { return c.Value }
func (a Accepted[T]) acceptedValue() any { return a.Value }

// writeJSON encodes v to w. Extracted so the panic recovery path can render a
// Problem without importing the encoder itself.
func writeJSON(w http.ResponseWriter, v any) error {
	return json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, err error, o *options) {
	if IsClientGone(err) {
		// The socket is closed. Writing is pointless and logging at error level
		// turns ordinary client behaviour into noise.
		o.logger(r).DebugContext(r.Context(), "client disconnected before the response",
			slog.String("path", r.URL.Path))
		return
	}

	// Per-handler mappers first, then the router's. A handler that registered
	// its own translation for an error type wins over the service-wide one,
	// which is the order a reader expects: the more specific registration is
	// the nearer one.
	mappers := o.mappers
	if shared := mappersFrom(r.Context()); len(shared) > 0 {
		mappers = append(append(make([]ErrorMapper, 0, len(o.mappers)+len(shared)), o.mappers...), shared...)
	}

	p := ToProblem(err, mappers)
	if p.Status >= http.StatusInternalServerError {
		logFailure(r, p.Status, err, o.logger(r))
	}

	respondProblem(w, r, p)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// HandleOptional adapts a handler whose request embeds OptionalActor — an
// endpoint that serves anonymous callers and widens for identified ones.
//
// It PANICS at construction if Req does not embed OptionalActor, and Handle
// panics if Req DOES. That pairing is what makes the contract type-safe
// without asking any handler to check anything:
//
//   - a handler embedding Actor cannot be reached anonymously, because Handle
//     lets the adapter 401 first;
//   - a handler embedding OptionalActor cannot forget it might be anonymous,
//     because the type says so and Authenticated must be consulted to use the
//     subject.
//
// Routes are built in Wire, so a mismatch is a BOOT failure naming the
// handler, not a runtime leak discovered later.
//
// It also sets cache headers. An optional-auth endpoint returns different
// bodies for the same URL, so any shared cache keying on URL alone would serve
// one caller's widened results to a stranger. That is the highest-severity
// pitfall of this feature and it is handled here rather than left to each
// service to remember.
func HandleOptional[Req, Res any](h Handler[Req, Res], opts ...Option) http.HandlerFunc {
	mustEmbedOptionalActor[Req](true, "HandleOptional")
	inner := handle(h, opts...)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Add("Vary", "Authorization")
		w.Header().Add("Vary", "X-Subject-Id")
		inner(w, r)
	}
}

// mustEmbedOptionalActor enforces the Handle/HandleOptional pairing.
func mustEmbedOptionalActor[Req any](want bool, fn string) {
	var zero Req
	t := reflect.TypeOf(zero)
	if t == nil || t.Kind() != reflect.Struct {
		if want {
			panic(fn + ": request type must be a struct embedding httpx.OptionalActor")
		}
		return
	}
	got := embedsOptionalActor(t)
	switch {
	case want && !got:
		panic(fn + ": " + t.String() + " does not embed httpx.OptionalActor — use Handle, or embed it")
	case !want && got:
		panic(fn + ": " + t.String() + " embeds httpx.OptionalActor — use HandleOptional")
	}
}

func embedsOptionalActor(t reflect.Type) bool {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Type == reflect.TypeOf(OptionalActor{}) {
			return true
		}
		if f.Anonymous && f.Type.Kind() == reflect.Struct && embedsOptionalActor(f.Type) {
			return true
		}
	}
	return false
}

// logFailure writes the one line that explains a 5xx. The real cause is
// logged here and nowhere else: the client body carries only the generic
// message ToProblem produced, and the service layer returns the error rather
// than logging it too, so one failure is one cause line (plus the request
// line, which it joins by request_id).
//
// It logs through the request-scoped logger, so the line carries request_id
// and trace_id; fallback is used only outside the platform stack.
//
// Level:
//   - WARN for a dependency that is down or slow (502, 503, 504, or an error
//     whose chain says so): the request was handled, it clears by itself, and
//     nobody has to act on one occurrence;
//   - ERROR for everything else — a bug or a misconfiguration a person must
//     fix.
//
// No stack trace either way: the platform logger attaches stacks only to
// panics (see bootstrap), and for an error returned up the call chain the
// cause chain is the useful part.
func logFailure(r *http.Request, status int, err error, log *slog.Logger) {
	level := slog.LevelError
	if transientStatus(status) || dxlog.IsDependencyFailure(err) {
		level = slog.LevelWarn
	}
	log.LogAttrs(r.Context(), level, "request failed",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
		dxlog.Err(err))
}

// transientStatus is a 5xx that says "a dependency is down or slow; try
// again", as opposed to 500, which says "this service is broken".
func transientStatus(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}
