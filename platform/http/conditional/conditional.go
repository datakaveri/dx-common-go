// Package conditional answers conditional GET requests.
//
// A client that already holds a copy of a resource sends the copy's entity tag
// (its ETag, a short fingerprint of the body) in an If-None-Match header. When
// the resource has not changed, the server answers 304 Not Modified with no
// body, and the client keeps using its copy. That saves the bytes and the
// time of sending an unchanged body again.
//
// There are two ways to use the package:
//
//   - Middleware tags small successful GET and HEAD responses of any handler.
//     It holds the body in memory to fingerprint it, up to a size limit.
//   - NotModified is for a handler that already has the whole body in memory,
//     such as a cached document or a map tile. It tags the response itself,
//     and Middleware then leaves that response alone, so a large body is not
//     held in memory a second time.
//
// It replaces ETagFor, NotModified and Conditional in the legacy middleware
// package. The tags are the same, so a tag a client cached before its service
// moved here still matches afterwards (middleware/conditional_parity_test.go
// compares the two).
package conditional

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// ETag returns a strong entity tag for body: the first 16 bytes of its
// SHA-256 hash, written as hex inside double quotes.
//
// Half of the hash is far more than enough to tell two versions of one
// resource apart, and it keeps the header short. The formula must not change:
// clients hold tags computed with it, and a new formula would make every
// cached copy look changed.
func ETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

// NotModified sets the ETag header to etag and reports whether the request's
// If-None-Match header already names it. When it does, NotModified has written
// 304 Not Modified and the caller must not write a body.
//
// The header is set in both cases, so a client that gets the full body also
// gets the tag to send next time.
func NotModified(w http.ResponseWriter, r *http.Request, etag string) bool {
	w.Header().Set("ETag", etag)
	if matches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	return false
}

// matches reports whether an If-None-Match header value names etag.
//
// It uses the weak comparison RFC 9110 §13.1.2 prescribes for If-None-Match:
// a W/ prefix on either side is ignored. The header may list several tags
// separated by commas, and "*" matches any current version.
func matches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" {
		return false
	}
	if strings.TrimSpace(ifNoneMatch) == "*" {
		return true
	}
	target := withoutWeakPrefix(etag)
	for candidate := range strings.SplitSeq(ifNoneMatch, ",") {
		if withoutWeakPrefix(candidate) == target {
			return true
		}
	}
	return false
}

func withoutWeakPrefix(tag string) string {
	return strings.TrimPrefix(strings.TrimSpace(tag), "W/")
}

// Middleware tags each 200 response to a GET or HEAD request whose body is at
// most maxBytes long, and answers 304 Not Modified when the request's
// If-None-Match names the tag.
//
// It has to hold the body in memory until the handler finishes, because the
// tag is a fingerprint of the whole body. maxBytes bounds that memory. These
// responses pass through untouched and untagged:
//   - a request with any other method, because only GET and HEAD are
//     answered from a cached copy;
//   - a response with a status other than 200;
//   - a response whose body grows past maxBytes;
//   - a response the handler flushes, because flushing means it is streaming;
//   - a response whose handler set its own ETag header, because that handler
//     already decides what 304 means for it (see NotModified).
//
// Mount it only on routes that need it. On a readiness probe, for example, a
// 304 would tell the probe nothing.
func Middleware(maxBytes int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				next.ServeHTTP(w, r)
				return
			}
			bw := &bufferingWriter{ResponseWriter: w, max: maxBytes, status: http.StatusOK}
			next.ServeHTTP(bw, r)
			bw.finish(r)
		})
	}
}

// bufferingWriter holds a response in memory until the handler returns, so
// finish can tag it. As soon as the response turns out not to be one to tag,
// it sends what it holds and lets the rest go straight through.
type bufferingWriter struct {
	http.ResponseWriter
	max    int
	status int
	body   bytes.Buffer
	// passthrough is set once the response is known not to be tagged. From
	// then on writes go straight to the client.
	passthrough bool
}

// WriteHeader only records the status while the response is held. The status
// line is sent later, by finish or by startPassthrough.
func (b *bufferingWriter) WriteHeader(status int) {
	if b.passthrough {
		// The status line has gone. Passing the call on lets net/http report
		// the handler's second WriteHeader as it would without this writer.
		b.ResponseWriter.WriteHeader(status)
		return
	}
	b.status = status
	if status != http.StatusOK || b.handlerSetETag() {
		b.startPassthrough()
	}
}

func (b *bufferingWriter) Write(p []byte) (int, error) {
	if b.passthrough {
		return b.ResponseWriter.Write(p)
	}
	// A handler may set its own ETag and write without calling WriteHeader
	// first. The tag must be checked here too, or finish would replace the
	// handler's tag with one of its own.
	if b.handlerSetETag() || b.body.Len()+len(p) > b.max {
		b.startPassthrough()
		return b.ResponseWriter.Write(p)
	}
	return b.body.Write(p)
}

// Flush switches to passthrough: a handler that flushes is streaming, and a
// stream held in memory would reach the client only at its end.
func (b *bufferingWriter) Flush() {
	b.startPassthrough()
	if f, ok := b.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap gives http.ResponseController the client's writer, so a handler can
// still set read and write deadlines on its connection.
func (b *bufferingWriter) Unwrap() http.ResponseWriter { return b.ResponseWriter }

func (b *bufferingWriter) handlerSetETag() bool { return b.Header().Get("ETag") != "" }

// startPassthrough sends the status line and anything held so far, and makes
// every later write go straight to the client.
func (b *bufferingWriter) startPassthrough() {
	if b.passthrough {
		return
	}
	b.passthrough = true
	b.ResponseWriter.WriteHeader(b.status)
	if b.body.Len() > 0 {
		// An error here reaches the handler on its next Write. If there is no
		// next Write, there is no one left to tell.
		_, _ = b.ResponseWriter.Write(b.body.Bytes())
		b.body.Reset()
	}
}

// finish tags a held response and sends either the response or, when the
// client already has this version, 304 Not Modified without the body.
func (b *bufferingWriter) finish(r *http.Request) {
	if b.passthrough {
		return
	}
	if NotModified(b.ResponseWriter, r, ETag(b.body.Bytes())) {
		return
	}
	b.ResponseWriter.WriteHeader(b.status)
	// The handler has returned, so a write error has no one to report to: the
	// client has gone, and the access log records the request either way.
	_, _ = b.ResponseWriter.Write(b.body.Bytes())
}
