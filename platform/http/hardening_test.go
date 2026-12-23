package httpx_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/errors"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/http/middleware"
	"github.com/datakaveri/dx-common-go/platform/http/openapi"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

func TestPlainStyleRendersMiddleware401AsRFC9457(t *testing.T) {
	// Exercise the real middleware.Resolve path (exactly what profile.Plain()'s
	// oidc/keycloak identity driver builds) so a missing bearer token goes
	// through internal/auth/jwt's urn:dx JSON writer and is captured + re-styled
	// into RFC 9457 application/problem+json.
	reject401 := middleware.Resolve(middleware.AuthConfig{
		JWT: middleware.JWTConfig{
			Enabled:  true,
			JwksURL:  "http://127.0.0.1:1/certs",
			Issuer:   "https://idp.example/realms/r",
			Audience: "api",
		},
	})
	router := httpx.NewRouter(httpx.RouterSpec{
		Style: style.ForPlain(),
		Auth:  httpx.AuthSpec{Authenticate: reject401},
	}, httpx.Routes("/orders",
		httpx.GET("", httpx.Handle(func(context.Context, httpx.None) (map[string]string, error) {
			return map[string]string{"ok": "true"}, nil
		})),
	))

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/orders", nil))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("Content-Type = %q, want application/problem+json", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["type"] != "about:blank" || body["code"] != "ERR_UNAUTHORIZED" {
		t.Errorf("expected RFC 9457 problem without urn:dx leak, got %v", body)
	}
}

func TestOptionalRouteUsesOptionalAuthenticateAndRouterSpecURNsPropagate(t *testing.T) {
	type optReq struct {
		httpx.OptionalActor
	}
	optAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tok := r.Header.Get("X-Test-User"); tok != "" {
				ctx := identity.With(r.Context(), identity.Subject{ID: tok})
				r = r.WithContext(ctx)
			}
			next.ServeHTTP(w, r)
		})
	}
	strictAuth := middleware.Resolve(middleware.AuthConfig{
		JWT: middleware.JWTConfig{
			Enabled:  true,
			JwksURL:  "http://127.0.0.1:1/certs",
			Issuer:   "https://idp.example/realms/r",
			Audience: "api",
		},
	})

	router := httpx.NewRouter(httpx.RouterSpec{
		URNs: httpx.URNSpace("shop"),
		Auth: httpx.AuthSpec{
			Authenticate:         strictAuth,
			OptionalAuthenticate: optAuth,
		},
	}, httpx.Routes("/catalog",
		httpx.GET("", httpx.HandleOptional(func(_ context.Context, req optReq) (map[string]any, error) {
			return map[string]any{"authenticated": req.Authenticated, "user": req.ID}, nil
		}), httpx.Optional()),
	))

	// Anonymous call succeeds and carries RouterSpec.URNs ("urn:dx:shop:success").
	anonRec := httptest.NewRecorder()
	router.ServeHTTP(anonRec, httptest.NewRequest(http.MethodGet, "/catalog", nil))
	if anonRec.Code != http.StatusOK {
		t.Fatalf("anonymous status = %d, want 200 (body=%s)", anonRec.Code, anonRec.Body.String())
	}
	if !strings.Contains(anonRec.Body.String(), `"urn:dx:shop:success"`) {
		t.Errorf("RouterSpec.URNs did not propagate to handler response: %s", anonRec.Body.String())
	}

	// Authenticated call resolves caller via OptionalAuthenticate.
	authReq := httptest.NewRequest(http.MethodGet, "/catalog", nil)
	authReq.Header.Set("X-Test-User", "alice")
	authRec := httptest.NewRecorder()
	router.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK || !strings.Contains(authRec.Body.String(), `"alice"`) {
		t.Fatalf("authenticated optional route failed: code=%d body=%s", authRec.Code, authRec.Body.String())
	}
}

func TestRedirectThroughHandleAndPanicPreservesCorrelation(t *testing.T) {
	router := httpx.NewRouter(httpx.RouterSpec{
		URNs: httpx.URNSpace("test"),
	}, httpx.Routes("",
		httpx.GET("/go", httpx.Handle(func(context.Context, httpx.None) (httpx.Response, error) {
			return httpx.Redirect(http.StatusFound, "/target"), nil
		}), httpx.Public()),
		httpx.GET("/boom", httpx.Handle(func(context.Context, httpx.None) (map[string]string, error) {
			panic("unexpected nil deref")
		}), httpx.Public()),
	))

	redirRec := httptest.NewRecorder()
	router.ServeHTTP(redirRec, httptest.NewRequest(http.MethodGet, "/go", nil))
	if redirRec.Code != http.StatusFound || redirRec.Header().Get("Location") != "/target" {
		t.Fatalf("Redirect via Handle: code=%d loc=%q", redirRec.Code, redirRec.Header().Get("Location"))
	}

	panicReq := httptest.NewRequest(http.MethodGet, "/boom", nil)
	panicReq.Header.Set("X-Request-Id", "req-panic-123")
	panicRec := httptest.NewRecorder()
	router.ServeHTTP(panicRec, panicReq)
	if panicRec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", panicRec.Code)
	}
	if got := panicRec.Header().Get("X-Request-Id"); got != "req-panic-123" {
		t.Errorf("X-Request-Id = %q, want req-panic-123 preserved across handler panic", got)
	}
}

func TestBindPointerQueryAndIntegerOverflow(t *testing.T) {
	type req struct {
		Count *int  `query:"count"`
		Small int8  `query:"small"`
		Flag  *bool `query:"flag"`
	}
	var captured req
	h := httpx.Handle(func(_ context.Context, in req) (map[string]any, error) {
		captured = in
		return map[string]any{"ok": true}, nil
	}, httpx.WithURNs(httpx.URNSpace("bind")))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x?count=42&small=127&flag=true", nil))
	if rec.Code != http.StatusOK || captured.Count == nil || *captured.Count != 42 || captured.Flag == nil || !*captured.Flag {
		t.Fatalf("pointer bind failed: code=%d captured=%+v body=%s", rec.Code, captured, rec.Body.String())
	}

	overRec := httptest.NewRecorder()
	h.ServeHTTP(overRec, httptest.NewRequest(http.MethodGet, "/x?small=999", nil))
	if overRec.Code != http.StatusBadRequest {
		t.Fatalf("int8 overflow status = %d, want 400", overRec.Code)
	}
}

func TestBearerJWTDisabledPanicsOutsideLocalDev(t *testing.T) {
	t.Setenv("DX_ENV", "staging")
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected standalone BearerJWT with Enabled=false to panic under DX_ENV=staging")
		}
	}()
	_ = middleware.BearerJWT(middleware.AuthConfig{JWT: middleware.JWTConfig{Enabled: false}})
}

func TestOpenAPIBodyCapRunsBeforeValidatorAndGzipResponseValidates(t *testing.T) {
	const specYAML = `openapi: 3.0.3
info:
  title: Test
  version: "1.0"
paths:
  /items:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [name]
              properties:
                name:
                  type: string
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: object
                required: [name]
                properties:
                  name:
                    type: string
`
	doc, err := openapi.Load([]byte(specYAML))
	if err != nil {
		t.Fatalf("openapi.Load: %v", err)
	}
	opts := openapi.Options{
		ValidateRequests:  true,
		ValidateResponses: true,
	}
	router := httpx.NewRouter(httpx.RouterSpec{
		Style:        style.ForPlain(),
		OpenAPI:      doc.Mount(opts),
		MaxBodyBytes: 32,
	}, httpx.Routes("/items",
		httpx.POST("", httpx.Handle(func(_ context.Context, body struct {
			Name string `json:"name"`
		}) (map[string]string, error) {
			return map[string]string{"name": body.Name}, nil
		}), httpx.Public()),
	))

	// 1. Oversized body is rejected with 400 before OpenAPI slurps unbounded memory.
	big := `{"name":"` + strings.Repeat("a", 128) + `"}`
	bigReq := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(big))
	bigReq.Header.Set("Content-Type", "application/json")
	bigRec := httptest.NewRecorder()
	router.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusBadRequest {
		t.Fatalf("oversized body status = %d, want 400 (body=%s)", bigRec.Code, bigRec.Body.String())
	}

	// 2. Small valid body passes request + response validation.
	okReq := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":"widget"}`))
	okReq.Header.Set("Content-Type", "application/json")
	okRec := httptest.NewRecorder()
	router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid request status = %d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
	}

	// 3. ValidateResponses decompresses gzip-encoded responses before schema validation.
	failWriter := func(w http.ResponseWriter, _ *http.Request, err error) {
		w.WriteHeader(errors.HTTPStatusOf(err))
		_, _ = w.Write([]byte(errors.Message(err)))
	}
	gzHandler := doc.Validator(opts, failWriter)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write([]byte(`{"name":"compressed"}`))
		_ = zw.Close()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	}))
	gzReq := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":"in"}`))
	gzReq.Header.Set("Content-Type", "application/json")
	gzRec := httptest.NewRecorder()
	gzHandler.ServeHTTP(gzRec, gzReq)
	if gzRec.Code != http.StatusOK {
		t.Fatalf("gzip response failed ValidateResponses: status=%d body=%s", gzRec.Code, gzRec.Body.String())
	}
}
