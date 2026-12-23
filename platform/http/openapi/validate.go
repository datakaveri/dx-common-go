package openapi

import (
	"bytes"
	"compress/gzip"
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"

	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/errors"
)

// Options say what the router does with a Document.
type Options struct {
	// SwaggerUI serves the Swagger UI page beside /openapi.json.
	SwaggerUI bool
	// ValidateRequests answers a request that does not match the document
	// with a 400.
	ValidateRequests bool
	// ValidateResponses answers with a 500 when a JSON response does not
	// match the document. A development and CI gate: the response is held
	// in memory until it is checked. Streams and other non-JSON responses
	// pass unchecked.
	ValidateResponses bool
	// Detail words the 400's detail from the failure. Nil, or an empty
	// result, keeps DefaultDetail.
	Detail func(Failure) string
}

// DefaultDetail is the 400's detail when Options.Detail gives none.
const DefaultDetail = "request validation failed"

// FromConfig reads the options from the platform's openapi config block
// (Detail stays nil: it is code, not configuration).
func FromConfig(c config.OpenAPI) Options {
	return Options{
		SwaggerUI:         c.SwaggerUIEnabled,
		ValidateRequests:  c.ValidateRequests,
		ValidateResponses: c.ValidateResponses,
	}
}

// healthPaths are never checked: probes must not depend on the document.
var healthPaths = []string{"/health", "/healthz", "/ready", "/live"}

// Validator returns the middleware that checks requests (and, when asked,
// responses) against d. A request the document has no route for passes
// unchecked: the router answers it (404) or a drift test catches it. fail
// writes a refusal; the router passes its own error writer, so the answer
// has the router's error shape. The error is a validation error (400) whose
// details name the failing field without its value, or an internal error
// (500) for a response that does not match.
func (d *Document) Validator(o Options, fail func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !o.ValidateRequests && !o.ValidateResponses {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, p := range healthPaths {
				if strings.HasPrefix(r.URL.Path, p) {
					next.ServeHTTP(w, r)
					return
				}
			}
			route, pathParams, err := d.router.FindRoute(r)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			input := &openapi3filter.RequestValidationInput{
				Request:    r,
				PathParams: pathParams,
				Route:      route,
				Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
			}
			if o.ValidateRequests {
				if err := openapi3filter.ValidateRequest(r.Context(), input); err != nil {
					var maxErr *http.MaxBytesError
					if stderrors.As(err, &maxErr) {
						fail(w, r, errors.Validation(fmt.Sprintf("request body exceeds the %d byte limit", maxErr.Limit)))
						return
					}
					fail(w, r, errors.Validation(o.detail(err), describe(err)))
					return
				}
			}
			if !o.ValidateResponses {
				next.ServeHTTP(w, r)
				return
			}
			rec := &responseCapture{w: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			// A streamed or non-JSON response is already sent, and a handler
			// that wrote nothing has no body to check.
			if rec.passthrough || !rec.wroteHeader {
				return
			}
			bodyBytes := rec.buf.Bytes()
			hdr := w.Header().Clone()
			if strings.EqualFold(hdr.Get("Content-Encoding"), "gzip") {
				gz, gerr := gzip.NewReader(bytes.NewReader(bodyBytes))
				if gerr != nil {
					fail(w, r, errors.Internal("response does not match the OpenAPI spec").WithCause(gerr))
					return
				}
				decoded, rerr := io.ReadAll(gz)
				_ = gz.Close()
				if rerr != nil {
					fail(w, r, errors.Internal("response does not match the OpenAPI spec").WithCause(rerr))
					return
				}
				bodyBytes = decoded
				hdr.Del("Content-Encoding")
			}
			respInput := &openapi3filter.ResponseValidationInput{
				RequestValidationInput: input,
				Status:                 rec.status,
				Header:                 hdr,
				Body:                   io.NopCloser(bytes.NewReader(bodyBytes)),
				Options: &openapi3filter.Options{
					IncludeResponseStatus: true,
					AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
				},
			}
			if err := openapi3filter.ValidateResponse(r.Context(), respInput); err != nil {
				// Keep the full schema error (which may contain response field
				// values) in Cause for server logs, never in the client detail.
				fail(w, r, errors.Internal("response does not match the OpenAPI spec").WithCause(err))
				return
			}
			rec.emit()
		})
	}
}

// detail is the 400's detail: the service's wording, else DefaultDetail.
func (o Options) detail(err error) string {
	if o.Detail != nil {
		if f, ok := failureOf(err); ok {
			if s := o.Detail(f); s != "" {
				return s
			}
		}
	}
	return DefaultDetail
}

// maxDescription bounds the client-facing explanation of a failure.
const maxDescription = 300

// describe says which part of a request failed and why, safe to return to
// the client: built only from the document (parameter names, field paths)
// and the library's Reason strings, which never contain the submitted value.
// The full error text does contain it, and a body may hold a password, so
// err.Error() is never used. Examples:
//
//	body: property "expiryAt" is missing
//	body field "roles/0/role": value is not one of the allowed values [...]
//	query parameter "status": value is required but missing
func describe(err error) string {
	var reqErr *openapi3filter.RequestError
	if !stderrors.As(err, &reqErr) {
		return "the request does not match the API specification"
	}
	where := "request"
	switch {
	case reqErr.Parameter != nil:
		where = fmt.Sprintf("%s parameter %q", reqErr.Parameter.In, reqErr.Parameter.Name)
	case reqErr.RequestBody != nil:
		where = "body"
	}
	var schemaErr *openapi3.SchemaError
	switch {
	case stderrors.As(reqErr.Err, &schemaErr):
		if path := schemaErr.JSONPointer(); len(path) > 0 && where == "body" {
			where = fmt.Sprintf("body field %q", strings.Join(path, "/"))
		}
		return clip(where + ": " + schemaErr.Reason)
	case stderrors.Is(reqErr.Err, openapi3filter.ErrInvalidRequired):
		return clip(where + ": " + openapi3filter.ErrInvalidRequired.Error())
	case stderrors.Is(reqErr.Err, openapi3filter.ErrInvalidEmptyValue):
		return clip(where + ": " + openapi3filter.ErrInvalidEmptyValue.Error())
	case reqErr.Reason != "":
		// The filter's own reasons are fixed phrases ("failed to decode
		// request body"); the wrapped error, which may quote the input, is
		// left out.
		return clip(where + ": " + reqErr.Reason)
	default:
		return clip(where + ": invalid")
	}
}

func clip(s string) string {
	if len(s) <= maxDescription {
		return s
	}
	return s[:maxDescription] + "…"
}

// responseCapture holds a JSON response until it is checked and passes any
// other response straight through. Which, is decided at the first write from
// the Content-Type the handler set: a stream must never be held in memory.
type responseCapture struct {
	w           http.ResponseWriter
	status      int
	buf         bytes.Buffer
	passthrough bool
	decided     bool
	wroteHeader bool
}

func (c *responseCapture) Header() http.Header { return c.w.Header() }

func (c *responseCapture) decide() {
	if c.decided {
		return
	}
	c.decided = true
	c.passthrough = !strings.HasPrefix(c.w.Header().Get("Content-Type"), "application/json")
}

func (c *responseCapture) WriteHeader(code int) {
	if c.wroteHeader {
		return
	}
	c.status = code
	c.decide()
	c.wroteHeader = true
	if c.passthrough {
		c.w.WriteHeader(code)
	}
}

func (c *responseCapture) Write(b []byte) (int, error) {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	if c.passthrough {
		return c.w.Write(b)
	}
	return c.buf.Write(b)
}

// Flush forwards only a passed-through stream; flushing part of a held JSON
// response would send it unchecked.
func (c *responseCapture) Flush() {
	if !c.passthrough {
		return
	}
	if f, ok := c.w.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the real writer.
func (c *responseCapture) Unwrap() http.ResponseWriter { return c.w }

// emit sends a checked JSON response.
func (c *responseCapture) emit() {
	c.w.WriteHeader(c.status)
	_, _ = c.w.Write(c.buf.Bytes())
}
