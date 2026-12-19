package openapi_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/http/openapi"
)

// failure is the Failure the hook receives for one request.
func failure(t *testing.T, method, path, ct, body string) openapi.Failure {
	t.Helper()
	var got *openapi.Failure
	h := load(t).Validator(openapi.Options{ValidateRequests: true, Detail: func(f openapi.Failure) string {
		got = &f
		return "x"
	}}, writeErr)(ok)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got == nil {
		t.Fatalf("%s %s %s: no failure", method, path, body)
	}
	return *got
}

func f64(v float64) *float64 { return &v }
func u64(v uint64) *uint64   { return &v }

func TestFailureKinds(t *testing.T) {
	const json = "application/json"
	for name, tc := range map[string]struct {
		method, path, ct, body string
		want                   openapi.Failure
	}{
		"missing parameter": {"PATCH", "/apps/a", "", "",
			openapi.Failure{In: "query", Name: "status", Type: "string", Kind: openapi.KindMissing}},
		"empty integer": {"PATCH", "/apps/a?status=active&page=", "", "",
			openapi.Failure{In: "query", Name: "page", Type: "integer", Kind: openapi.KindEmpty}},
		"malformed integer": {"PATCH", "/apps/a?status=active&page=abc", "", "",
			openapi.Failure{In: "query", Name: "page", Type: "integer", Kind: openapi.KindMalformed, Value: "abc"}},
		"parameter below minimum": {"PATCH", "/apps/a?status=active&page=0", "", "",
			openapi.Failure{In: "query", Name: "page", Type: "integer", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "minimum", Types: []string{"integer"}, Min: f64(1)}}},
		"parameter enum": {"PATCH", "/apps/a?status=paused", "", "",
			openapi.Failure{In: "query", Name: "status", Type: "string", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "enum", Types: []string{"string"}}}},
		"no body": {"POST", "/apps", "", "",
			openapi.Failure{In: "body", Kind: openapi.KindMissing}},
		"wrong content type": {"POST", "/apps", "text/plain", "hi",
			openapi.Failure{In: "body", Kind: openapi.KindContentType, ContentType: "text/plain"}},
		"bad json": {"POST", "/apps", json, "{\n  \"a\": x}",
			openapi.Failure{In: "body", Kind: openapi.KindNotJSON, Line: 2, Column: 8}},
		"cut-off json": {"POST", "/apps", json, "{\"expiryAt\": \"é",
			openapi.Failure{In: "body", Kind: openapi.KindNotJSON, Line: 1, Column: 16, EndOfInput: true}},
		"missing property": {"POST", "/apps", json, `{"roles":[{}]}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "required", Path: []string{"roles", "0"}, Property: "role", Types: []string{"object"}}}},
		"missing root property": {"POST", "/apps", json, `{}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "required", Property: "expiryAt", Types: []string{"object"}}}},
		"nested enum": {"POST", "/apps", json, `{"expiryAt":"2026-01-01","roles":[{"role":"admin"}]}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "enum", Path: []string{"roles", "0", "role"}, Types: []string{"string"}}}},
		"pattern": {"POST", "/apps", json, `{"expiryAt":"soon"}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "pattern", Path: []string{"expiryAt"}, Types: []string{"string"}}}},
		"wrong type": {"POST", "/apps", json, `{"expiryAt":"2026-01-01","tags":"a"}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "type", Path: []string{"tags"}, Types: []string{"array"}}}},
		"maximum": {"POST", "/apps", json, `{"expiryAt":"2026-01-01","count":10}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "maximum", Path: []string{"count"}, Types: []string{"integer"}, Min: f64(1), Max: f64(9)}}},
		"minLength": {"POST", "/apps", json, `{"expiryAt":"2026-01-01","password":"short"}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "minLength", Path: []string{"password"}, Types: []string{"string"}, MinLength: 64}}},
		"maxLength": {"POST", "/apps", json, `{"expiryAt":"2026-01-01","tags":["long"]}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "maxLength", Path: []string{"tags", "0"}, Types: []string{"string"}, MaxLength: u64(3)}}},
		"additional property": {"POST", "/apps", json, `{"expiryAt":"2026-01-01","extra":1}`,
			openapi.Failure{In: "body", Kind: openapi.KindInvalid,
				Rule: openapi.Rule{Keyword: "additionalProperties", Property: "extra", Types: []string{"object"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := failure(t, tc.method, tc.path, tc.ct, tc.body); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// oneOf tells "matches none" from "matches several".
func TestFailureOneOf(t *testing.T) {
	d, err := openapi.Load([]byte(`
openapi: 3.0.0
info: {title: t, version: "1"}
paths:
  /x:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              oneOf:
                - {type: object, properties: {a: {type: string}}}
                - {type: object, properties: {b: {type: string}}}
      responses: {"200": {description: ok}}
`))
	if err != nil {
		t.Fatal(err)
	}
	var got openapi.Failure
	h := d.Validator(openapi.Options{ValidateRequests: true, Detail: func(f openapi.Failure) string { got = f; return "x" }}, writeErr)(ok)
	for body, multiple := range map[string]bool{`{"a":"1"}`: true, `5`: false} {
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(httptest.NewRecorder(), req)
		if got.Rule.Keyword != "oneOf" || got.Rule.Multiple != multiple {
			t.Errorf("%s: %+v", body, got)
		}
	}
}

// minProperties and maxProperties carry their limits in Rule.MinProps and Rule.MaxProps.
func TestFailureMinMaxProps(t *testing.T) {
	d, err := openapi.Load([]byte(`
openapi: 3.0.0
info: {title: t, version: "1"}
paths:
  /x:
    put:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              minProperties: 1
              maxProperties: 2
      responses: {"200": {description: ok}}
`))
	if err != nil {
		t.Fatal(err)
	}
	var got openapi.Failure
	h := d.Validator(openapi.Options{ValidateRequests: true, Detail: func(f openapi.Failure) string { got = f; return "x" }}, writeErr)(ok)

	req := httptest.NewRequest(http.MethodPut, "/x", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got.Rule.Keyword != "minProperties" || got.Rule.MinProps != 1 {
		t.Errorf("empty object: %+v", got)
	}

	req = httptest.NewRequest(http.MethodPut, "/x", strings.NewReader(`{"a":1,"b":2,"c":3}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got.Rule.Keyword != "maxProperties" || got.Rule.MaxProps == nil || *got.Rule.MaxProps != 2 {
		t.Errorf("too many properties: %+v", got)
	}
}
