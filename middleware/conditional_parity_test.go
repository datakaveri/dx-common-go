package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datakaveri/dx-common-go/middleware"
	"github.com/datakaveri/dx-common-go/platform/http/conditional"
)

// This file pins the legacy conditional-GET helpers to their platform home,
// platform/http/conditional, until the legacy package is deleted in Phase 6.
// A service that moves from one to the other must send the same tags and the
// same answers, or every copy its clients have cached would look changed.

func TestConditionalParityETag(t *testing.T) {
	for _, body := range []string{"", "hello", `{"type":"FeatureCollection","features":[]}`} {
		if old, now := middleware.ETagFor([]byte(body)), conditional.ETag([]byte(body)); old != now {
			t.Errorf("body %q: legacy tag %s, platform tag %s", body, old, now)
		}
	}
}

func TestConditionalParityNotModified(t *testing.T) {
	etag := conditional.ETag([]byte("hello"))
	for _, ifNoneMatch := range []string{"", etag, `"other"`, `"other", ` + etag, "W/" + etag, "*", " * "} {
		oldW, newW := httptest.NewRecorder(), httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		if ifNoneMatch != "" {
			r.Header.Set("If-None-Match", ifNoneMatch)
		}

		old := middleware.NotModified(oldW, r, etag)
		now := conditional.NotModified(newW, r, etag)

		if old != now || oldW.Code != newW.Code || oldW.Header().Get("ETag") != newW.Header().Get("ETag") {
			t.Errorf("If-None-Match %q: legacy (%v, %d, %q), platform (%v, %d, %q)", ifNoneMatch,
				old, oldW.Code, oldW.Header().Get("ETag"), now, newW.Code, newW.Header().Get("ETag"))
		}
	}
}

func TestConditionalParityMiddleware(t *testing.T) {
	small := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
	for name, tc := range map[string]struct {
		method      string
		ifNoneMatch string
		maxBytes    int
		handler     http.HandlerFunc
	}{
		"small GET":              {http.MethodGet, "", 1 << 20, small},
		"small GET, tag matches": {http.MethodGet, conditional.ETag([]byte(`{"ok":true}`)), 1 << 20, small},
		"small GET, other tag":   {http.MethodGet, `"other"`, 1 << 20, small},
		"HEAD":                   {http.MethodHead, "", 1 << 20, small},
		"POST":                   {http.MethodPost, "", 1 << 20, small},
		"body past the limit":    {http.MethodGet, "", 4, small},
		"status other than 200":  {http.MethodGet, "", 1 << 20, status(http.StatusNotFound)},
		"handler's tag, status set": {http.MethodGet, "", 1 << 20, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("ETag", `"handler-owned"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("body"))
		}},
		"handler answers 304 itself": {http.MethodGet, `"tile"`, 1 << 20, func(w http.ResponseWriter, r *http.Request) {
			if conditional.NotModified(w, r, `"tile"`) {
				return
			}
			_, _ = w.Write([]byte("tile"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			old := serveThrough(middleware.Conditional(tc.maxBytes), tc.method, tc.ifNoneMatch, tc.handler)
			now := serveThrough(conditional.Middleware(tc.maxBytes), tc.method, tc.ifNoneMatch, tc.handler)
			if old.Code != now.Code || old.Body.String() != now.Body.String() ||
				old.Header().Get("ETag") != now.Header().Get("ETag") {
				t.Fatalf("legacy (%d, %q, ETag %q), platform (%d, %q, ETag %q)",
					old.Code, old.Body.String(), old.Header().Get("ETag"),
					now.Code, now.Body.String(), now.Header().Get("ETag"))
			}
		})
	}
}

// TestConditionalParityDeliberateDifference records the one case where the
// two differ on purpose: a handler that sets its own ETag and writes without
// calling WriteHeader. The legacy middleware replaced the handler's tag with
// its own; the platform keeps the handler's, as both packages' docs promise.
func TestConditionalParityDeliberateDifference(t *testing.T) {
	handler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"handler-owned"`)
		_, _ = w.Write([]byte("body"))
	}

	old := serveThrough(middleware.Conditional(1<<20), http.MethodGet, "", handler)
	now := serveThrough(conditional.Middleware(1<<20), http.MethodGet, "", handler)

	if got := old.Header().Get("ETag"); got != conditional.ETag([]byte("body")) {
		t.Errorf("legacy ETag = %q; if the legacy package changed, this test is out of date", got)
	}
	if got := now.Header().Get("ETag"); got != `"handler-owned"` {
		t.Errorf("platform ETag = %q, want the handler's", got)
	}
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(http.StatusText(code)))
	}
}

func serveThrough(mw func(http.Handler) http.Handler, method, ifNoneMatch string, h http.HandlerFunc) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/x", nil)
	if ifNoneMatch != "" {
		r.Header.Set("If-None-Match", ifNoneMatch)
	}
	w := httptest.NewRecorder()
	mw(h).ServeHTTP(w, r)
	return w
}
