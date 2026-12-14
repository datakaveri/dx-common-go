package openapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	legacy "github.com/datakaveri/dx-common-go/openapi"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/http/openapi"
)

// The platform home (httpx.RouterSpec.OpenAPI) answers every request exactly
// as this package's ValidationMiddleware did inside the same router: same
// status, Content-Type and body bytes, with the platform's error shape and
// with a service's own ProblemWriter. Kept here, not in platform/, so no
// platform package's tests import a legacy package.

const paritySpec = `
openapi: 3.0.0
info: {title: test, version: "1.0"}
paths:
  /apps:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [expiryAt]
              properties:
                expiryAt: {type: string, pattern: '^\d{4}-\d{2}-\d{2}$'}
                password: {type: string, minLength: 8}
                roles:
                  type: array
                  items:
                    type: object
                    required: [role]
                    properties:
                      role: {type: string, enum: [consumer, provider]}
      responses:
        "200": {description: ok}
  /apps/{id}:
    patch:
      parameters:
        - {name: id, in: path, required: true, schema: {type: string, format: uuid}}
        - {name: status, in: query, required: true, schema: {type: string, enum: [active, disable]}}
        - {name: page, in: query, schema: {type: integer, minimum: 1, maximum: 1000}}
      responses:
        "200": {description: ok}
  /widgets:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {type: object, required: [name], properties: {name: {type: string}}}
`

// javaWriter is a service ProblemWriter of the kind dx-user-go has: its own
// type, no errors list, HTML left unescaped.
func javaWriter(w http.ResponseWriter, _ *http.Request, p httpx.Problem) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(p.Status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]string{"type": "urn:dx:svc:" + p.Title, "detail": p.Detail})
}

func routes() httpx.RouteSet {
	okJSON := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("bad") != "" {
			_, _ = w.Write([]byte(`{"nope":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"ok"}`))
	}
	return httpx.RouteSet{Routes: []httpx.Route{
		{Method: http.MethodPost, Path: "/apps", Handler: okJSON, Public: true},
		{Method: http.MethodPatch, Path: "/apps/{id}", Handler: okJSON, Public: true},
		{Method: http.MethodGet, Path: "/widgets", Handler: okJSON, Public: true},
	}}
}

type req struct{ method, path, ct, body string }

var corpus = []req{
	{"POST", "/apps", "application/json", `{"expiryAt":"2026-01-01"}`},
	{"POST", "/apps", "application/json", `{"roles":[]}`},
	{"POST", "/apps", "application/json", `{"expiryAt":"soon"}`},
	{"POST", "/apps", "application/json", `{"expiryAt":"2026-01-01","password":"<short>"}`},
	{"POST", "/apps", "application/json", `{"expiryAt":"2026-01-01","roles":[{"role":"admin"}]}`},
	{"POST", "/apps", "application/json", `{"expiryAt":"2026-01-01","roles":[{}]}`},
	{"POST", "/apps", "application/json", "{\n \"expiryAt\": x}"},
	{"POST", "/apps", "application/json", `{"expiryAt": "2026`},
	{"POST", "/apps", "text/plain", `hello`},
	{"POST", "/apps", "", ``},
	{"PATCH", "/apps/3fa85f64-5717-4562-b3fc-2c963f66afa6?status=active", "", ""},
	{"PATCH", "/apps/3fa85f64-5717-4562-b3fc-2c963f66afa6", "", ""},
	{"PATCH", "/apps/3fa85f64-5717-4562-b3fc-2c963f66afa6?status=paused", "", ""},
	{"PATCH", "/apps/not-a-uuid?status=active", "", ""},
	{"PATCH", "/apps/3fa85f64-5717-4562-b3fc-2c963f66afa6?status=active&page=0", "", ""},
	{"PATCH", "/apps/3fa85f64-5717-4562-b3fc-2c963f66afa6?status=active&page=abc", "", ""},
	{"PATCH", "/apps/3fa85f64-5717-4562-b3fc-2c963f66afa6?status=active&page=", "", ""},
	{"PATCH", "/apps/3fa85f64-5717-4562-b3fc-2c963f66afa6?status=active&page=1001", "", ""},
	{"GET", "/widgets", "", ""},
	{"GET", "/widgets?bad=1", "", ""},
	{"GET", "/nowhere", "", ""},
	{"GET", "/docs/openapi.json", "", ""},
	{"GET", "/docs", "", ""},
	{"GET", "/docs/", "", ""},
}

// detail is one service-style wording hook, written both ways.
func legacyDetail(err error) string {
	if strings.Contains(err.Error(), "page") {
		return "page is wrong"
	}
	return ""
}

func platformDetail(f openapi.Failure) string {
	if f.Name == "page" {
		return "page is wrong"
	}
	return ""
}

func TestPlatformHomeAnswersAsTheLegacyMiddleware(t *testing.T) {
	loader, err := legacy.NewLoaderFromBytes([]byte(paritySpec))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := openapi.Load([]byte(paritySpec))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []struct {
		name      string
		writer    httpx.ProblemWriter
		responses bool
		detail    bool
	}{
		{"platform shape", nil, false, false},
		{"service writer", javaWriter, false, false},
		{"responses checked", nil, true, false},
		{"service wording", javaWriter, false, true},
	} {
		lcfg := legacy.Config{ValidateRequests: true, ValidateResponses: mode.responses, SwaggerUIEnabled: true}
		popt := openapi.Options{ValidateRequests: true, ValidateResponses: mode.responses, SwaggerUI: true}
		if mode.detail {
			lcfg.ValidationDetail, popt.Detail = legacyDetail, platformDetail
		}
		old := httpx.NewRouter(httpx.RouterSpec{
			ProblemWriter: mode.writer,
			Middleware:    []func(http.Handler) http.Handler{legacy.ValidationMiddleware(loader, lcfg)},
			Docs:          legacy.Handler(loader, lcfg),
		}, routes())
		cur := httpx.NewRouter(httpx.RouterSpec{
			ProblemWriter: mode.writer,
			OpenAPI:       doc.Mount(popt),
		}, routes())
		for _, c := range corpus {
			a, b := serve(old, c), serve(cur, c)
			if a.Code != b.Code || a.Header().Get("Content-Type") != b.Header().Get("Content-Type") || a.Body.String() != b.Body.String() {
				t.Errorf("%s: %s %s %s\nlegacy:   %d %q %s\nplatform: %d %q %s", mode.name, c.method, c.path, c.body,
					a.Code, a.Header().Get("Content-Type"), a.Body, b.Code, b.Header().Get("Content-Type"), b.Body)
			}
		}
	}
}

func serve(h http.Handler, c req) *httptest.ResponseRecorder {
	r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
	if c.ct != "" {
		r.Header.Set("Content-Type", c.ct)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}
