package conditional_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/datakaveri/dx-common-go/platform/http/conditional"
)

// A client asks twice for the same resource. The first answer carries the
// tag; the second request sends it back and gets 304 with no body.
func ExampleMiddleware() {
	h := conditional.Middleware(1 << 20)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"pune"}`))
	}))

	first := httptest.NewRecorder()
	h.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/cities/pune", nil))
	fmt.Println(first.Code, first.Header().Get("ETag"))

	again := httptest.NewRequest(http.MethodGet, "/cities/pune", nil)
	again.Header.Set("If-None-Match", first.Header().Get("ETag"))
	second := httptest.NewRecorder()
	h.ServeHTTP(second, again)
	fmt.Println(second.Code, second.Body.Len())

	// Output:
	// 200 "dfbcb5607bb9241076ac7630ab6a1b2b"
	// 304 0
}

// A handler that already holds the whole body tags it itself. Behind
// Middleware this is also what keeps a large body from being held in memory
// a second time: the middleware leaves a response with an ETag alone.
func ExampleNotModified() {
	tile := []byte("…a map tile, already rendered…")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conditional.NotModified(w, r, conditional.ETag(tile)) {
			return
		}
		w.Header().Set("Content-Type", "application/vnd.mapbox-vector-tile")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(tile)
	})

	r := httptest.NewRequest(http.MethodGet, "/tiles/1/2/3", nil)
	r.Header.Set("If-None-Match", conditional.ETag(tile))
	w := httptest.NewRecorder()
	conditional.Middleware(1<<20)(h).ServeHTTP(w, r)
	fmt.Println(w.Code, w.Body.Len())

	// Output:
	// 304 0
}
