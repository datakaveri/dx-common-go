package httpx_test

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	dxerrors "github.com/datakaveri/dx-common-go/platform/errors"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/observability/health"
	"github.com/datakaveri/dx-common-go/platform/observability/log/logtest"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// The request line and the failure line are what an operator reads first, so
// their shape is pinned here: one line per request with request_id, user_id
// and duration_ms; one cause line per 5xx, on the request's id, at WARN when a
// dependency is down and ERROR when this service is broken.

func entriesWithMessage(rec *logtest.Recorder, msg string) []logtest.Entry {
	var out []logtest.Entry
	for _, e := range rec.Entries() {
		if e.Message == msg {
			out = append(out, e)
		}
	}
	return out
}

func TestRequestLineCarriesUserIDAndDurationMS(t *testing.T) {
	log, rec := logtest.New(t)
	auth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(identity.With(r.Context(), identity.Subject{ID: "user-1", Email: "a@b.c"})))
		})
	}
	r := httpx.NewRouter(httpx.RouterSpec{Base: "/", Logger: log, Auth: httpx.AuthSpec{Authenticate: auth}},
		httpx.Routes("/", httpx.GET("/thing", okJSON)))

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/thing", nil))

	lines := entriesWithMessage(rec, "request")
	if len(lines) != 1 {
		t.Fatalf("got %d request lines, want 1", len(lines))
	}
	f := lines[0].Attrs
	if f["user_id"] != "user-1" {
		t.Errorf("user_id = %v, want user-1", f["user_id"])
	}
	if _, ok := f["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms = %#v, want a number of milliseconds", f["duration_ms"])
	}
	if _, ok := f["duration"]; ok {
		t.Error("the old seconds-valued duration field is still logged")
	}
	if f["request_id"] == "" || f["request_id"] == nil {
		t.Error("request line has no request_id")
	}
	for k, v := range f {
		if v == "a@b.c" {
			t.Errorf("field %s carries the caller's email; the request line names the caller by id only", k)
		}
	}
}

func TestPublicRequestLineHasNoUserID(t *testing.T) {
	log, rec := logtest.New(t)
	r := httpx.NewRouter(httpx.RouterSpec{Base: "/", Logger: log},
		httpx.Routes("/", httpx.GET("/thing", okJSON, httpx.Public())))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/thing", nil))
	if _, ok := entriesWithMessage(rec, "request")[0].Attrs["user_id"]; ok {
		t.Error("an unauthenticated request logged a user_id")
	}
}

func TestProbeRequestsAreDebugOnly(t *testing.T) {
	log, rec := logtest.New(t)
	r := httpx.NewRouter(httpx.RouterSpec{Base: "/", Logger: log, Health: health.New()})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz/live", nil))
	for _, e := range entriesWithMessage(rec, "request") {
		if e.Level != "debug" {
			t.Errorf("a liveness probe wrote a %s request line; probes every few seconds must be debug only", e.Level)
		}
	}
}

func TestFailureIsLoggedOnceWithTheRequestID(t *testing.T) {
	down := status.Error(codes.Unavailable, "connection refused")
	cases := []struct {
		name  string
		err   error
		level string
	}{
		{"bug", stderrors.New("nil map"), "error"},
		{"503", dxerrors.ServiceUnavailable("try again").WithCause(down), "warn"},
		{"unclassified dependency outage", fmt.Errorf("grant roles: %w", dxerrors.Dependency("apis.user", "dx-user:9090", down)), "warn"},
		{"dependency misconfigured", dxerrors.Dependency("apis.user", "", status.Error(codes.PermissionDenied, "no")), "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log, rec := logtest.New(t)
			h := httpx.Handle(func(context.Context, httpx.None) (httpx.None, error) { return httpx.None{}, tc.err })
			r := httpx.NewRouter(httpx.RouterSpec{Base: "/", Logger: log},
				httpx.Routes("/", httpx.GET("/x", h, httpx.Public())))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

			failures := entriesWithMessage(rec, "request failed")
			if len(failures) != 1 {
				t.Fatalf("got %d failure lines, want exactly 1", len(failures))
			}
			got := failures[0]
			if got.Level != tc.level {
				t.Errorf("level = %s, want %s", got.Level, tc.level)
			}
			if _, hasStack := got.Attrs["stack"]; hasStack {
				t.Error("a returned error carried a stack trace; stacks are for panics")
			}
			if id := got.Attrs["request_id"]; id == nil || id != w.Header().Get("X-Request-Id") {
				t.Errorf("failure line request_id = %v, want the response's %q", id, w.Header().Get("X-Request-Id"))
			}
		})
	}
}

func TestDependencyFieldsAreTyped(t *testing.T) {
	log, rec := logtest.New(t)
	err := dxerrors.ServiceUnavailable("try again").WithCause(
		dxerrors.Dependency("apis.user", "dx-user:9090", status.Error(codes.Unavailable, "refused")))
	h := httpx.Handle(func(context.Context, httpx.None) (httpx.None, error) { return httpx.None{}, err })
	r := httpx.NewRouter(httpx.RouterSpec{Base: "/", Logger: log}, httpx.Routes("/", httpx.GET("/x", h, httpx.Public())))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))

	f := entriesWithMessage(rec, "request failed")[0].Attrs
	for k, want := range map[string]string{"dependency": "apis.user", "target": "dx-user:9090", "grpc_code": "Unavailable"} {
		if f[k] != want {
			t.Errorf("%s = %v, want %q", k, f[k], want)
		}
	}
}
