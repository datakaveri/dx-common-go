package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/observability/health"
)

// A service whose wire contract is not the platform Problem shape (rs-go must
// answer as the Java dx-dataplane-rs does, F58-u) sets RouterSpec.ProblemWriter.
// Every error the router itself renders must then go through it: handler
// errors, the auth gates, no-route, wrong-method and a recovered panic. The
// writer gets the request too (Java puts the Host in "instance").
func TestRouterSpecProblemWriterRendersEveryError(t *testing.T) {
	var got []Problem
	var noRoute []bool
	writer := func(w http.ResponseWriter, r *http.Request, p Problem) {
		got = append(got, p)
		noRoute = append(noRoute, IsNoRoute(r))
		w.Header().Set("X-Writer", r.URL.Path)
		w.WriteHeader(p.Status)
		_, _ = w.Write([]byte("custom"))
	}
	fail := func(context.Context, None) (string, error) { return "", notFoundErr{} }
	boom := func(context.Context, None) (string, error) { panic("boom") }

	r := NewRouter(RouterSpec{
		Base:          "/",
		Health:        health.New(),
		Mappers:       []ErrorMapper{notFoundMapper},
		ProblemWriter: writer,
		Auth:          AuthSpec{Authenticate: authAs("u-1")},
	}, Routes("", GET("/thing", Handle(fail)), GET("/boom", Handle(boom))))

	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/thing", http.StatusNotFound},
		{http.MethodGet, "/nowhere", http.StatusNotFound},
		{http.MethodPost, "/thing", http.StatusMethodNotAllowed},
		{http.MethodGet, "/boom", http.StatusInternalServerError},
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status || rec.Body.String() != "custom" || rec.Header().Get("X-Writer") != tc.path {
			t.Errorf("%s %s: %d %q writer=%q, want %d via the ProblemWriter",
				tc.method, tc.path, rec.Code, rec.Body.String(), rec.Header().Get("X-Writer"), tc.status)
		}
	}
	if len(got) != 4 || got[0].Detail != "thing not found" {
		t.Fatalf("writer saw %+v", got)
	}
	// Java answers its router's own no-route / wrong-method with Vert.x's
	// plain 404, not its error JSON: the writer must tell those apart from a
	// handler's 404.
	if want := []bool{false, true, true, false}; !slices.Equal(noRoute, want) {
		t.Fatalf("IsNoRoute = %v, want %v", noRoute, want)
	}
}
