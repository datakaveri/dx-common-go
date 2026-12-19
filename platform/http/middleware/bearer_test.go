package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	keycloak "github.com/datakaveri/dx-common-go/internal/testkeycloak"
	pmw "github.com/datakaveri/dx-common-go/platform/http/middleware"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

func TestBearerJWTDevModeInjectsSyntheticSubjectWithoutHeader(t *testing.T) {
	var cfg pmw.AuthConfig
	cfg.JWT.Enabled = false

	var got identity.Subject
	var ok bool
	h := pmw.BearerJWT(cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok = identity.From(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if !ok || got.ID != "00000000-0000-0000-0000-000000000000" {
		t.Fatalf("subject = %+v (ok=%v), want synthetic dev user", got, ok)
	}
}

func TestBearerJWTValidatesTokenAndIgnoresSubjectHeaders(t *testing.T) {
	kc := keycloak.New(t)
	var cfg pmw.AuthConfig
	cfg.JWT.Enabled = true
	cfg.JWT.JwksURL = kc.JWKSURL()
	cfg.JWT.Issuer = kc.Issuer()
	cfg.JWT.Audience = "account"

	var got identity.Subject
	h := pmw.BearerJWT(cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = identity.From(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	// Spoofed X-Subject-Id without Bearer must be rejected with 401.
	spoofReq := httptest.NewRequest(http.MethodGet, "/test", nil)
	spoofReq.Header.Set("X-Subject-Id", "spoofed")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, spoofReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("spoofed subject header: status = %d, want 401", rec.Code)
	}

	// Valid Bearer token populates identity.Subject.
	now := time.Now()
	tok := kc.Sign(map[string]any{
		"iss":          kc.Issuer(),
		"sub":          "user-42",
		"aud":          "account",
		"realm_access": map[string]any{"roles": []string{"provider"}},
		"iat":          now.Unix(),
		"exp":          now.Add(5 * time.Minute).Unix(),
	})
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || got.ID != "user-42" || !got.HasRole("provider") {
		t.Fatalf("valid bearer: status=%d subject=%+v", rec.Code, got)
	}
}
