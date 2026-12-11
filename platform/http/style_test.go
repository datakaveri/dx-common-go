package httpx_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/errors"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/observability/health"
	"github.com/datakaveri/dx-common-go/platform/paging"
)

type contract struct {
	ID    string `json:"id"`
	Price int64  `json:"price"`
}

var contractNotFound = errors.Define("CONTRACT_NOT_FOUND", http.StatusNotFound)

// styledRouter serves a few typical endpoints in style s.
func styledRouter(s *style.Style) http.Handler {
	return httpx.NewRouter(httpx.RouterSpec{Base: "/api", URNs: urns, Style: s, Auth: httpx.AuthSpec{AllowAnonymous: true}},
		httpx.RouteSet{Routes: []httpx.Route{
			httpx.GET("/one", httpx.Handle(func(context.Context, httpx.None) (contract, error) {
				return contract{ID: "c1", Price: 9007199254740993}, nil
			}), httpx.Public()),
			httpx.GET("/list", httpx.Handle(func(context.Context, httpx.None) ([]string, error) {
				return []string{"a", "b"}, nil
			}), httpx.Public()),
			httpx.GET("/page", httpx.Handle(func(context.Context, httpx.None) (paging.Page[string], error) {
				return paging.NewPage([]string{"a"}, paging.Request{Page: 1, Size: 1}, 3), nil
			}), httpx.Public()),
			httpx.POST("/create", httpx.Handle(func(context.Context, httpx.None) (httpx.Created[contract], error) {
				return httpx.Created[contract]{Value: contract{ID: "c2"}}, nil
			}), httpx.Public()),
			httpx.POST("/ack", httpx.Handle(func(context.Context, httpx.None) (httpx.None, error) {
				return httpx.None{}, nil
			}), httpx.Public()),
			httpx.GET("/missing", httpx.Handle(func(context.Context, httpx.None) (contract, error) {
				return contract{}, errors.New(contractNotFound, "no contract with that id")
			}), httpx.Public()),
			httpx.GET("/invalid", httpx.Handle(func(context.Context, httpx.None) (contract, error) {
				return contract{}, errors.Validation("bad input", "price: must be positive")
			}), httpx.Public()),
			httpx.GET("/boom", httpx.Handle(func(context.Context, httpx.None) (contract, error) {
				return contract{}, context.Canceled // client gone: nothing written
			}), httpx.Public()),
		}})
}

func call(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

type want struct {
	status int
	ctype  string
	body   string
}

func check(t *testing.T, h http.Handler, method, path string, w want) {
	t.Helper()
	rec := call(t, h, method, path)
	if rec.Code != w.status {
		t.Errorf("%s %s: status %d, want %d", method, path, rec.Code, w.status)
	}
	if got := rec.Header().Get("Content-Type"); w.ctype != "" && got != w.ctype {
		t.Errorf("%s %s: content type %q, want %q", method, path, got, w.ctype)
	}
	if got := body(rec); got != w.body {
		t.Errorf("%s %s: body\n%s\nwant\n%s", method, path, got, w.body)
	}
}

func TestPlainStyle(t *testing.T) {
	h := styledRouter(style.ForPlain())
	check(t, h, "GET", "/api/one", want{200, "application/json", `{"id":"c1","price":9007199254740993}`})
	check(t, h, "GET", "/api/list", want{200, "application/json", `["a","b"]`})
	check(t, h, "GET", "/api/page", want{200, "application/json",
		`{"items":["a"],"pagination":{"page":1,"size":1,"totalCount":3,"totalPages":3,"hasNext":true,"hasPrevious":false}}`})
	check(t, h, "POST", "/api/create", want{201, "application/json", `{"id":"c2","price":0}`})
	check(t, h, "POST", "/api/ack", want{204, "", ``})
	check(t, h, "GET", "/api/missing", want{404, "application/problem+json",
		`{"code":"CONTRACT_NOT_FOUND","detail":"no contract with that id","status":404,"title":"Not Found","type":"about:blank"}`})
	check(t, h, "GET", "/api/invalid", want{400, "application/problem+json",
		`{"code":"ERR_VALIDATION","detail":"bad input","errors":["price: must be positive"],"status":400,"title":"Bad Request","type":"about:blank"}`})
	// The router's own answers use the style too.
	check(t, h, "GET", "/api/nope", want{404, "application/problem+json",
		`{"code":"ERR_NOT_FOUND","detail":"no endpoint is registered for GET /api/nope","status":404,"title":"Not Found","type":"about:blank"}`})
}

func p3dxStyle(t *testing.T) *style.Style {
	t.Helper()
	s, err := style.Config{
		Format:  style.Envelope,
		Success: style.Success{Fields: map[string]any{"status": "SUCCESS"}},
		Error:   style.Error{Fields: map[string]any{"status": "FAILED"}, Code: "error", Message: "message"},
	}.Build()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEnvelopeStyle(t *testing.T) {
	h := styledRouter(p3dxStyle(t))
	check(t, h, "GET", "/api/one", want{200, "application/json", `{"id":"c1","price":9007199254740993,"status":"SUCCESS"}`})
	check(t, h, "GET", "/api/list", want{200, "application/json", `{"result":["a","b"],"status":"SUCCESS"}`})
	check(t, h, "GET", "/api/page", want{200, "application/json",
		`{"items":["a"],"pagination":{"page":1,"size":1,"totalCount":3,"totalPages":3,"hasNext":true,"hasPrevious":false},"status":"SUCCESS"}`})
	check(t, h, "POST", "/api/create", want{201, "application/json", `{"id":"c2","price":0,"status":"SUCCESS"}`})
	check(t, h, "POST", "/api/ack", want{200, "application/json", `{"status":"SUCCESS"}`})
	check(t, h, "GET", "/api/missing", want{404, "application/json",
		`{"error":"CONTRACT_NOT_FOUND","message":"no contract with that id","status":"FAILED"}`})
	check(t, h, "GET", "/api/invalid", want{400, "application/json",
		`{"details":["price: must be positive"],"error":"ERR_VALIDATION","message":"bad input","status":"FAILED"}`})
}

func TestEnvelopeResultKey(t *testing.T) {
	s, err := style.Config{Format: style.Envelope, Success: style.Success{Result: "data"}}.Build()
	if err != nil {
		t.Fatal(err)
	}
	check(t, styledRouter(s), "GET", "/api/one", want{200, "application/json", `{"data":{"id":"c1","price":9007199254740993}}`})
}

func TestStyleConfigRejectsClashes(t *testing.T) {
	_, err := style.Config{Format: style.Envelope,
		Error: style.Error{Fields: map[string]any{"message": "x"}}}.Build()
	if err == nil {
		t.Error("a fixed field named like the message key was accepted")
	}
	if _, err := (style.Config{Format: "xml"}).Build(); err == nil {
		t.Error("unknown format accepted")
	}
}

// TestDXStyleIsTheDefault: nil and ForDX render exactly as a router without a
// style always has.
func TestDXStyleIsTheDefault(t *testing.T) {
	none, dx := styledRouter(nil), styledRouter(style.ForDX())
	for _, path := range []string{"/api/one", "/api/page", "/api/missing", "/api/invalid", "/api/nope"} {
		a, b := call(t, none, "GET", path), call(t, dx, "GET", path)
		if a.Code != b.Code || body(a) != body(b) || a.Header().Get("Content-Type") != b.Header().Get("Content-Type") {
			t.Errorf("%s: ForDX differs from no style:\n%d %s\n%d %s", path, a.Code, body(a), b.Code, body(b))
		}
	}
	check(t, dx, "GET", "/api/missing", want{404, "application/json",
		`{"type":"urn:dx:rs:ResourceNotFound","title":"Not Found","detail":"no contract with that id"}`})
}

type fakeApp struct {
	reg   *health.Registry
	auth  func(http.Handler) http.Handler
	style *style.Style
}

func (a fakeApp) HealthChecks() *health.Registry                 { return a.reg }
func (a fakeApp) Authenticator() func(http.Handler) http.Handler { return a.auth }
func (a fakeApp) ResponseStyle() *style.Style                    { return a.style }

func TestRouterTakesHealthAuthAndStyleFromApp(t *testing.T) {
	called := false
	app := fakeApp{
		reg: health.New(),
		auth: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; next.ServeHTTP(w, r) })
		},
		style: style.ForPlain(),
	}
	h := httpx.NewRouter(httpx.RouterSpec{Base: "/api", App: app}, httpx.RouteSet{Routes: []httpx.Route{
		httpx.GET("/me", httpx.Handle(func(context.Context, httpx.None) (contract, error) {
			return contract{ID: "me"}, nil
		})),
	}})
	if rec := call(t, h, "GET", "/healthz/ready"); rec.Code != 200 {
		t.Errorf("readiness from App not mounted: %d", rec.Code)
	}
	rec := call(t, h, "GET", "/api/me")
	if !called {
		t.Error("the App's authenticator did not run")
	}
	// The authenticator set no subject, so the route refuses — in the plain style.
	if rec.Code != 401 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Errorf("unauthenticated: %d %s %s", rec.Code, rec.Header().Get("Content-Type"), body(rec))
	}
}
