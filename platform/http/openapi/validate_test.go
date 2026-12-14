package openapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/http/openapi"
)

const spec = `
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
              additionalProperties: false
              properties:
                expiryAt: {type: string, pattern: '^\d{4}-\d{2}-\d{2}$'}
                password: {type: string, minLength: 64}
                count: {type: integer, minimum: 1, maximum: 9}
                tags: {type: array, items: {type: string, maxLength: 3}}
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
        - {name: id, in: path, required: true, schema: {type: string}}
        - {name: status, in: query, required: true, schema: {type: string, enum: [active, disable]}}
        - {name: page, in: query, schema: {type: integer, minimum: 1}}
      responses:
        "200": {description: ok}
  /widgets:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: object
                required: [name]
                properties:
                  name: {type: string}
  /stream:
    get:
      responses:
        "200": {description: a non-JSON stream}
`

func load(t *testing.T) *openapi.Document {
	t.Helper()
	d, err := openapi.Load([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// writeErr stands in for the router's error writer: status from the error,
// then detail and details as JSON.
func writeErr(w http.ResponseWriter, _ *http.Request, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(errors.HTTPStatusOf(err))
	_ = json.NewEncoder(w).Encode(map[string]any{"detail": errors.Message(err), "errors": errors.Details(err)})
}

type answer struct {
	code   int
	detail string
	errs   []string
}

func call(t *testing.T, h http.Handler, method, path, body string) answer {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var b struct {
		Detail string   `json:"detail"`
		Errors []string `json:"errors"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	return answer{rec.Code, b.Detail, b.Errors}
}

var ok = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

func validator(t *testing.T, o openapi.Options) http.Handler {
	return load(t).Validator(o, writeErr)(ok)
}

func TestValidationErrorNamesTheField(t *testing.T) {
	h := validator(t, openapi.Options{ValidateRequests: true})
	for _, tc := range []struct {
		name, method, path, body string
		want                     []string
	}{
		{"missing body property", http.MethodPost, "/apps", `{"roles":[]}`, []string{"body", `"expiryAt"`, "missing"}},
		{"nested enum", http.MethodPost, "/apps", `{"expiryAt":"2026-01-01","roles":[{"role":"admin"}]}`, []string{`body field "roles/0/role"`}},
		{"missing query parameter", http.MethodPatch, "/apps/abc", "", []string{`query parameter "status"`, "required"}},
		{"bad query enum", http.MethodPatch, "/apps/abc?status=paused", "", []string{`query parameter "status"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := call(t, h, tc.method, tc.path, tc.body)
			if a.code != http.StatusBadRequest || a.detail != openapi.DefaultDetail || len(a.errs) != 1 {
				t.Fatalf("%+v", a)
			}
			for _, w := range tc.want {
				if !strings.Contains(a.errs[0], w) {
					t.Errorf("errors[0] = %q, want %q in it", a.errs[0], w)
				}
			}
		})
	}
}

// The submitted values never appear in the answer: a body can carry a
// password.
func TestValidationErrorNeverEchoesInput(t *testing.T) {
	const secret = "hunter2-SUPER-SECRET"
	var seen []openapi.Failure
	h := validator(t, openapi.Options{ValidateRequests: true, Detail: func(f openapi.Failure) string {
		seen = append(seen, f)
		return ""
	}})
	for name, body := range map[string]string{
		"schema violation": `{"expiryAt":"2026-01-01","password":"` + secret + `"}`,
		"pattern mismatch": `{"expiryAt":"` + secret + `"}`,
		"malformed json":   `{"expiryAt": "` + secret,
	} {
		a := call(t, h, http.MethodPost, "/apps", body)
		all := a.detail + " " + strings.Join(a.errs, " ")
		if a.code != 400 || strings.Contains(all, "hunter2") || len(a.errs) != 1 {
			t.Errorf("%s: %+v", name, a)
		}
	}
	for _, f := range seen {
		if strings.Contains(f.Value+f.ContentType+f.Rule.Property+strings.Join(f.Rule.Path, "/"), "hunter2") {
			t.Errorf("failure carries the input: %+v", f)
		}
	}
}

func TestDetailWordsThe400(t *testing.T) {
	h := validator(t, openapi.Options{ValidateRequests: true, Detail: func(f openapi.Failure) string {
		return "Invalid " + f.In + " parameter '" + f.Name + "'"
	}})
	if a := call(t, h, http.MethodPatch, "/apps/abc?status=paused", ""); a.code != 400 || a.detail != "Invalid query parameter 'status'" {
		t.Fatalf("%+v", a)
	}
}

func TestOffPassesEverything(t *testing.T) {
	if a := call(t, validator(t, openapi.Options{}), http.MethodPost, "/apps", `{}`); a.code != 200 {
		t.Fatalf("%+v", a)
	}
}

func TestUnknownRouteAndHealthPass(t *testing.T) {
	h := validator(t, openapi.Options{ValidateRequests: true})
	for _, p := range []string{"/nowhere", "/healthz/ready"} {
		if a := call(t, h, http.MethodGet, p, ""); a.code != 200 {
			t.Errorf("%s: %+v", p, a)
		}
	}
}

func respond(t *testing.T, o openapi.Options, ct, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := load(t).Validator(o, writeErr)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	rec := httptest.NewRecorder()
	path := "/widgets"
	if ct != "application/json" {
		path = "/stream"
	}
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestValidateResponses(t *testing.T) {
	on := openapi.Options{ValidateResponses: true}
	if rec := respond(t, on, "application/json", `{"name":"ok"}`); rec.Code != 200 || rec.Body.String() != `{"name":"ok"}` {
		t.Errorf("conforming: %d %s", rec.Code, rec.Body)
	}
	if rec := respond(t, on, "application/json", `{"nope":1}`); rec.Code != 500 || !strings.Contains(rec.Body.String(), "does not match") {
		t.Errorf("violation: %d %s", rec.Code, rec.Body)
	}
	if rec := respond(t, openapi.Options{}, "application/json", `{"nope":1}`); rec.Code != 200 {
		t.Errorf("off: %d %s", rec.Code, rec.Body)
	}
	if rec := respond(t, on, "text/event-stream", "data: x\n\n"); rec.Code != 200 || rec.Body.String() != "data: x\n\n" {
		t.Errorf("stream: %d %s", rec.Code, rec.Body)
	}
}

func TestDocs(t *testing.T) {
	d := load(t)
	for _, tc := range []struct {
		ui   bool
		path string
		code int
		ct   string
	}{
		{true, "/openapi.json", 200, "application/json"},
		{false, "/openapi.json", 200, "application/json"},
		{true, "/", 200, "text/html; charset=utf-8"},
		{true, "", 200, "text/html; charset=utf-8"},
		{false, "/", 404, ""},
		{true, "/other", 404, ""},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.URL.Path = tc.path
		d.Docs(tc.ui).ServeHTTP(rec, req)
		if rec.Code != tc.code || (tc.ct != "" && rec.Header().Get("Content-Type") != tc.ct) {
			t.Errorf("ui=%v %q: %d %q", tc.ui, tc.path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	rec := httptest.NewRecorder()
	d.Docs(true).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/openapi.json", nil))
	if rec.Code != 405 || rec.Header().Get("Allow") != "GET" {
		t.Errorf("POST: %d", rec.Code)
	}
	if !json.Valid(d.JSON()) {
		t.Error("JSON() is not JSON")
	}
}

func TestLoadRefusesABadDocument(t *testing.T) {
	if _, err := openapi.Load([]byte("openapi: 3.0.0\npaths: {")); err == nil {
		t.Error("broken YAML loaded")
	}
	if _, err := openapi.Load([]byte("openapi: 3.0.0\ninfo: {title: t}\npaths: {}")); err == nil {
		t.Error("document without info.version loaded")
	}
	if _, err := openapi.LoadFile("/does/not/exist.yaml"); err == nil {
		t.Error("missing file loaded")
	}
}
