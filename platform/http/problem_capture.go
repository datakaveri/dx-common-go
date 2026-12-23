package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/datakaveri/dx-common-go/platform/http/style"
)

// Middleware (authentication, OpenAPI validation, …) answers a refusal itself
// — dxerrors.WriteError — without calling next, so it never reaches the
// router's error path. When the service set a ProblemWriter, throughWriter
// wraps each such layer: a refusal it writes is held back, read as a Problem
// and rendered through the writer. A request the layer passes on, or a
// non-error answer it writes itself, goes out unchanged and unbuffered.

// throughWriter wraps mw for a router that has a ProblemWriter.
func throughWriter(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		key := new(int) // this layer's capture on the request context
		inner := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c, ok := r.Context().Value(key).(*capture); ok {
				c.pass()
			}
			next.ServeHTTP(w, r)
		}))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := &capture{real: w, header: http.Header{}}
			inner.ServeHTTP(c, r.WithContext(context.WithValue(r.Context(), key, c)))
			c.finish(r)
		})
	}
}

// capture holds what a layer writes until it either passes the request on
// (then everything goes straight to real) or returns.
type capture struct {
	real   http.ResponseWriter
	header http.Header
	status int
	body   bytes.Buffer
	passed bool
}

// pass switches to the real writer, keeping headers the layer already set.
func (c *capture) pass() {
	if c.passed {
		return
	}
	c.passed = true
	copyHeader(c.real.Header(), c.header)
}

func (c *capture) Header() http.Header {
	if c.passed {
		return c.real.Header()
	}
	return c.header
}

func (c *capture) WriteHeader(status int) {
	if c.passed {
		c.real.WriteHeader(status)
	} else if c.status == 0 {
		c.status = status
	}
}

func (c *capture) Write(b []byte) (int, error) {
	if c.passed {
		return c.real.Write(b)
	}
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.body.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer (Flush,
// deadlines) once the request is passed on.
func (c *capture) Unwrap() http.ResponseWriter { return c.real }

// Flush keeps streaming working through the wrapper.
func (c *capture) Flush() {
	if f, ok := c.real.(http.Flusher); ok && c.passed {
		f.Flush()
	}
}

// finish sends what a layer that answered itself wrote: an error through the
// ProblemWriter, anything else as written.
func (c *capture) finish(r *http.Request) {
	if c.passed || c.status == 0 {
		return
	}
	var p Problem
	if c.status >= 400 && json.Unmarshal(c.body.Bytes(), &p) == nil && (p.Type != "" || p.Title != "") {
		p.Status = c.status
		respondProblem(c.real, r, p)
		return
	}
	copyHeader(c.real.Header(), c.header)
	c.real.WriteHeader(c.status)
	_, _ = c.real.Write(c.body.Bytes())
}

func copyHeader(dst, src http.Header) {
	for k, v := range src {
		dst[k] = v
	}
}

// renders is mw as the router installs it: through throughWriter whenever the
// service set a custom ProblemWriter OR a non-DX response Style (Plain RFC 9457
// or custom Envelope), so auth refusals never leak urn:dx envelopes on Plain
// or Envelope routers while DX routers stay byte-for-byte unchanged.
func (spec RouterSpec) renders(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	if spec.ProblemWriter == nil && (spec.Style == nil || spec.Style.Format == style.DX) {
		return mw
	}
	return throughWriter(mw)
}
