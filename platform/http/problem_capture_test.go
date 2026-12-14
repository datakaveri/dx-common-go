package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	dxerrors "github.com/datakaveri/dx-common-go/internal/errors"
	"github.com/datakaveri/dx-common-go/platform/observability/health"
)

// refuseOn answers 401 itself (dxerrors.WriteError, next not called) when
// X-Case is on, a 204 preflight for X-Case "preflight", else sets X-<on> and
// passes.
func refuseOn(on string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Header.Get("X-Case") {
			case on:
				dxerrors.WriteError(w, dxerrors.NewUnauthorized(on+" refused"))
			case "preflight":
				w.Header().Set("X-Pre", "1")
				w.WriteHeader(http.StatusNoContent)
			default:
				w.Header().Set("X-"+on, "1")
				next.ServeHTTP(w, r)
			}
		})
	}
}

// Authentication and service middleware answer refusals themselves
// (dxerrors.WriteError) without calling next. With a ProblemWriter set those
// must render through it too (F58-u: rs-go's 401 must be Java's); a request
// they pass, or a non-error they write (a preflight 204), is untouched, and
// streaming still flushes.
func TestProblemWriterRendersMiddlewareRefusals(t *testing.T) {
	var got []Problem
	writer := func(w http.ResponseWriter, _ *http.Request, p Problem) {
		got = append(got, p)
		w.WriteHeader(p.Status)
		_, _ = w.Write([]byte("custom"))
	}
	stream := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("a"))
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
		_, _ = w.Write([]byte("b"))
	}
	authn := func(next http.Handler) http.Handler { return refuseOn("auth")(authAs("u-1")(next)) }
	r := NewRouter(RouterSpec{
		Base: "/", Health: health.New(), ProblemWriter: writer,
		Middleware: []func(http.Handler) http.Handler{refuseOn("mw")},
		Auth:       AuthSpec{Authenticate: authn},
	}, Routes("", GET("/s", http.HandlerFunc(stream))))

	for _, tc := range []struct {
		xcase  string
		status int
		body   string
	}{
		{"mw", 401, "custom"},
		{"auth", 401, "custom"},
		{"preflight", 204, ""},
		{"", 200, "ab"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/s", nil)
		req.Header.Set("X-Case", tc.xcase)
		r.ServeHTTP(rec, req)
		if rec.Code != tc.status || rec.Body.String() != tc.body {
			t.Errorf("%q: %d %q", tc.xcase, rec.Code, rec.Body)
		}
		if tc.xcase == "" && (rec.Header().Get("X-Mw") != "1" || rec.Header().Get("X-Auth") != "1" || !rec.Flushed) {
			t.Errorf("passed: headers %v flushed %v", rec.Header(), rec.Flushed)
		}
		if tc.xcase == "preflight" && rec.Header().Get("X-Pre") != "1" {
			t.Errorf("preflight headers %v", rec.Header())
		}
	}
	if len(got) != 2 || got[0].Detail != "mw refused" || got[1].Detail != "auth refused" ||
		got[1].Status != 401 || got[1].Title != "Not Authorized" {
		t.Fatalf("writer saw %+v", got)
	}
}
