package conditional_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/http/conditional"
)

// TestETagIsTheFixedFormula pins the tag for a known body. Clients hold tags
// computed with this formula, so a change to it must fail here.
func TestETagIsTheFixedFormula(t *testing.T) {
	// The first 16 bytes of SHA-256("hello"), in hex, quoted.
	const want = `"2cf24dba5fb0a30e26e83b2ac5b9e29e"`
	if got := conditional.ETag([]byte("hello")); got != want {
		t.Fatalf("ETag(hello) = %s, want %s", got, want)
	}
}

func TestNotModifiedAnswers304OnlyWhenIfNoneMatchNamesTheTag(t *testing.T) {
	etag := conditional.ETag([]byte("hello"))
	for name, tc := range map[string]struct {
		ifNoneMatch string
		want304     bool
	}{
		"no header":                  {"", false},
		"the same tag":               {etag, true},
		"another tag":                {`"other"`, false},
		"the tag in a list":          {`"other", ` + etag, true},
		"the weak form of the tag":   {"W/" + etag, true},
		"any version":                {"*", true},
		"any version with spaces":    {" * ", true},
		"the tag inside another tag": {`"x` + etag[1:], false},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/x", nil)
			if tc.ifNoneMatch != "" {
				r.Header.Set("If-None-Match", tc.ifNoneMatch)
			}

			got := conditional.NotModified(w, r, etag)

			if got != tc.want304 {
				t.Fatalf("NotModified = %v, want %v", got, tc.want304)
			}
			if tc.want304 && w.Code != http.StatusNotModified {
				t.Fatalf("status = %d, want 304", w.Code)
			}
			if !tc.want304 && w.Code != http.StatusOK {
				// httptest's recorder starts at 200: anything else means
				// NotModified wrote a status it should have left to the caller.
				t.Fatalf("status = %d, want nothing written", w.Code)
			}
			if w.Header().Get("ETag") != etag {
				t.Fatalf("ETag header = %q, want %q in both cases", w.Header().Get("ETag"), etag)
			}
		})
	}
}

// serve runs h behind the middleware and returns what the client receives.
func serve(t *testing.T, maxBytes int, method, ifNoneMatch string, h http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/x", nil)
	if ifNoneMatch != "" {
		r.Header.Set("If-None-Match", ifNoneMatch)
	}
	w := httptest.NewRecorder()
	conditional.Middleware(maxBytes)(h).ServeHTTP(w, r)
	return w
}

func writeBody(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func TestMiddlewareTagsASmallGETAndAnswers304OnItsTag(t *testing.T) {
	const body = `{"ok":true}`

	first := serve(t, 1<<20, http.MethodGet, "", writeBody(body))
	if first.Code != http.StatusOK || first.Body.String() != body {
		t.Fatalf("first request: status %d body %q", first.Code, first.Body.String())
	}
	if got, want := first.Header().Get("ETag"), conditional.ETag([]byte(body)); got != want {
		t.Fatalf("ETag = %q, want %q", got, want)
	}

	again := serve(t, 1<<20, http.MethodGet, first.Header().Get("ETag"), writeBody(body))
	if again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Fatalf("repeat request: status %d, %d body bytes; want 304 and none", again.Code, again.Body.Len())
	}
}

func TestMiddlewareTagsHEADLikeGET(t *testing.T) {
	const body = "same bytes"
	get := serve(t, 1<<20, http.MethodGet, "", writeBody(body))
	head := serve(t, 1<<20, http.MethodHead, "", writeBody(body))
	if head.Header().Get("ETag") == "" || head.Header().Get("ETag") != get.Header().Get("ETag") {
		t.Fatalf("HEAD tag %q, GET tag %q: want the same, non-empty", head.Header().Get("ETag"), get.Header().Get("ETag"))
	}
}

func TestMiddlewarePassesThroughUntaggedWhenTheResponseIsNotOneToTag(t *testing.T) {
	for name, tc := range map[string]struct {
		maxBytes int
		method   string
		handler  http.HandlerFunc
		wantCode int
		wantBody string
	}{
		"a POST": {
			maxBytes: 1 << 20, method: http.MethodPost,
			handler:  writeBody("done"),
			wantCode: http.StatusOK, wantBody: "done",
		},
		"a status other than 200": {
			maxBytes: 1 << 20, method: http.MethodGet,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("nope"))
			},
			wantCode: http.StatusNotFound, wantBody: "nope",
		},
		"a body that grows past the limit": {
			maxBytes: 4, method: http.MethodGet,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("12"))
				_, _ = w.Write([]byte("3456"))
			},
			wantCode: http.StatusOK, wantBody: "123456",
		},
		"a flushed stream": {
			maxBytes: 1 << 20, method: http.MethodGet,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("event 1\n"))
				w.(http.Flusher).Flush()
				_, _ = w.Write([]byte("event 2\n"))
			},
			wantCode: http.StatusOK, wantBody: "event 1\nevent 2\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := serve(t, tc.maxBytes, tc.method, "", tc.handler)
			if w.Code != tc.wantCode || w.Body.String() != tc.wantBody {
				t.Fatalf("status %d body %q, want %d %q", w.Code, w.Body.String(), tc.wantCode, tc.wantBody)
			}
			if etag := w.Header().Get("ETag"); etag != "" {
				t.Fatalf("ETag = %q, want none", etag)
			}
		})
	}
}

// TestMiddlewareFlushReachesTheClientBeforeTheHandlerReturns checks that a
// stream is not held: the first event must be at the client while the
// handler is still running.
func TestMiddlewareFlushReachesTheClientBeforeTheHandlerReturns(t *testing.T) {
	w := httptest.NewRecorder()
	h := conditional.Middleware(1 << 20)(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte("event 1\n"))
		rw.(http.Flusher).Flush()
		if !w.Flushed || w.Body.String() != "event 1\n" {
			t.Errorf("after Flush the client has %q (flushed %v), want the first event", w.Body.String(), w.Flushed)
		}
	}))
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
}

func TestMiddlewareLeavesAHandlerSetETagAlone(t *testing.T) {
	const own = `"handler-owned"`
	for name, handler := range map[string]http.HandlerFunc{
		"set before WriteHeader": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("ETag", own)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("body"))
		},
		// The legacy middleware replaced the handler's tag in this case; see
		// middleware/conditional_parity_test.go.
		"set, then written without WriteHeader": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("ETag", own)
			_, _ = w.Write([]byte("body"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := serve(t, 1<<20, http.MethodGet, "", handler)
			if w.Header().Get("ETag") != own || w.Body.String() != "body" {
				t.Fatalf("ETag %q body %q, want %q and the handler's body", w.Header().Get("ETag"), w.Body.String(), own)
			}
		})
	}
}

// TestMiddlewareLetsAHandlerAnswer304Itself is the pairing the package doc
// describes: a handler that calls NotModified owns the tag, and the
// middleware passes its 304 on.
func TestMiddlewareLetsAHandlerAnswer304Itself(t *testing.T) {
	tile := []byte("a large tile")
	etag := conditional.ETag(tile)
	handler := func(w http.ResponseWriter, r *http.Request) {
		if conditional.NotModified(w, r, etag) {
			return
		}
		_, _ = w.Write(tile)
	}

	w := serve(t, 1<<20, http.MethodGet, etag, handler)

	if w.Code != http.StatusNotModified || w.Body.Len() != 0 || w.Header().Get("ETag") != etag {
		t.Fatalf("status %d, %d body bytes, ETag %q; want 304, none, %q", w.Code, w.Body.Len(), w.Header().Get("ETag"), etag)
	}
}

// deadlineWriter is a client writer that supports write deadlines, which
// httptest's recorder does not.
type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadlineSet bool
}

func (d *deadlineWriter) SetWriteDeadline(time.Time) error {
	d.deadlineSet = true
	return nil
}

// TestMiddlewareLetsTheResponseControllerReachTheClientWriter checks Unwrap:
// without it, http.ResponseController cannot see past the middleware's writer
// and a handler's SetWriteDeadline fails with ErrNotSupported.
func TestMiddlewareLetsTheResponseControllerReachTheClientWriter(t *testing.T) {
	client := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	h := conditional.Middleware(1 << 20)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Minute)); err != nil {
			t.Errorf("SetWriteDeadline: %v", err)
		}
	}))

	h.ServeHTTP(client, httptest.NewRequest(http.MethodGet, "/x", nil))

	if !client.deadlineSet {
		t.Fatal("the deadline did not reach the client's writer")
	}
}
