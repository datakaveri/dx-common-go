package httpx_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/errors"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
)

// fakeOpenAPI refuses ?bad=1 and serves "docs" for any docs path.
type fakeOpenAPI struct{}

func (fakeOpenAPI) Docs() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("docs " + r.URL.Path)) })
}

func (fakeOpenAPI) Validator(fail func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("bad") != "" {
				fail(w, r, errors.Validation("request validation failed", `query parameter "bad": no`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func openapiRouter(spec httpx.RouterSpec) http.Handler {
	spec.OpenAPI = fakeOpenAPI{}
	return httpx.NewRouter(spec, httpx.RouteSet{Routes: []httpx.Route{{
		Method: http.MethodGet, Path: "/x", Public: true,
		Handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) },
	}}})
}

func getOpenAPI(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// RouterSpec.OpenAPI mounts the document's docs at DocsPath and refuses
// through the router's error shape.
func TestOpenAPIDocsAndRefusal(t *testing.T) {
	h := openapiRouter(httpx.RouterSpec{})
	if rec := getOpenAPI(h, "/docs/openapi.json"); rec.Body.String() != "docs /openapi.json" {
		t.Errorf("docs: %d %s", rec.Code, rec.Body)
	}
	if rec := getOpenAPI(h, "/x"); rec.Code != 200 || rec.Body.String() != "ok" {
		t.Errorf("pass: %d %s", rec.Code, rec.Body)
	}
	rec := getOpenAPI(h, "/x?bad=1")
	var p struct {
		Type, Title, Detail string
		Errors              []string
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != 400 || p.Type != "urn:dx:as:InvalidParamValue" || p.Title != "Bad Request" ||
		p.Detail != "request validation failed" || len(p.Errors) != 1 {
		t.Errorf("refusal: %d %s", rec.Code, rec.Body)
	}
}

// A service's ProblemWriter shapes the refusal; its own Docs handler wins
// over the document's.
func TestOpenAPIRefusalUsesProblemWriterAndDocsOverride(t *testing.T) {
	h := openapiRouter(httpx.RouterSpec{
		DocsPath: "/api-docs",
		Docs:     http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("own")) }),
		ProblemWriter: func(w http.ResponseWriter, _ *http.Request, p httpx.Problem) {
			w.WriteHeader(p.Status)
			_, _ = w.Write([]byte("mine: " + p.Detail))
		},
	})
	if rec := getOpenAPI(h, "/x?bad=1"); rec.Code != 400 || rec.Body.String() != "mine: request validation failed" {
		t.Errorf("refusal: %d %s", rec.Code, rec.Body)
	}
	if rec := getOpenAPI(h, "/api-docs/openapi.json"); rec.Body.String() != "own" {
		t.Errorf("docs: %s", rec.Body)
	}
}
