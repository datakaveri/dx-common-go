package httpx_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datakaveri/dx-common-go/internal/transport/headers"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// ForwardSubject sets the caller's subject headers, delegation included, and
// leaves every other header alone.
func TestForwardSubjectSetsTheCallerOnTheRequest(t *testing.T) {
	req := httptest.NewRequest("GET", "http://acl/x", nil)
	req.Header.Set("X-Request-Id", "r-1")
	req.Header.Set("X-Agent-Subject", "stale")
	s := identity.Subject{ID: "u-1", Roles: []string{"provider", "consumer"}, Delegation: &identity.Delegation{
		Kind: identity.KindAgent, Actor: "agent-8", Agent: "agent-8", GrantID: "grant-1"}}
	if err := httpx.ForwardSubject(req, s); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"X-Subject-Id": "u-1", "X-Subject-Roles": "consumer,provider", "X-Agent-Subject": "agent-8",
		"X-Delegation-Id": "grant-1", "X-Request-Id": "r-1",
	} {
		if got := req.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

// A refused subject leaves the request as it was.
func TestForwardSubjectRefusalLeavesTheRequestAlone(t *testing.T) {
	for name, s := range map[string]identity.Subject{
		"no id":         {Email: "a@example.org"},
		"comma":         {ID: "u1", Roles: []string{"a,b"}},
		"agent unnamed": {ID: "u1", Delegation: &identity.Delegation{Actor: "agent", Kind: identity.KindAgent}},
	} {
		req := httptest.NewRequest("GET", "http://acl/x", nil)
		if err := httpx.ForwardSubject(req, s); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if len(req.Header) != 0 {
			t.Errorf("%s: headers set: %v", name, req.Header)
		}
	}
}

// StripSubjectHeaders removes every header that ForwardSubject/internal headers
// can mint while leaving non-subject headers (such as X-Request-Id) untouched.
func TestStripSubjectHeadersRemovesAllProjectedHeaders(t *testing.T) {
	h := http.Header{}
	for _, name := range headers.All {
		h.Set(name, "spoofed")
	}
	h.Set("X-Request-Id", "keep-me")
	h.Set(httpx.HeaderAttestation, "keep-attestation")

	httpx.StripSubjectHeaders(h)

	for _, name := range headers.All {
		if got := h.Get(name); got != "" {
			t.Errorf("header %s survived StripSubjectHeaders: %q", name, got)
		}
	}
	if got := h.Get("X-Request-Id"); got != "keep-me" {
		t.Errorf("X-Request-Id = %q, want keep-me", got)
	}
	if got := h.Get(httpx.HeaderAttestation); got != "keep-attestation" {
		t.Errorf("%s = %q, want keep-attestation", httpx.HeaderAttestation, got)
	}
	if httpx.HeaderAttestation != headers.HdrAttestation {
		t.Errorf("HeaderAttestation = %q, want %q", httpx.HeaderAttestation, headers.HdrAttestation)
	}
}

// RequestID middleware honours valid inbound IDs, replaces unsafe ones, echoes
// on the response header, and populates RequestIDFrom on the request context.
func TestRequestIDMiddlewarePopulatesContextAndHeader(t *testing.T) {
	var seenCtxID string
	h := httpx.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCtxID = httpx.RequestIDFrom(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("valid inbound id preserved", func(t *testing.T) {
		seenCtxID = ""
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(httpx.RequestIDHeader, "req_abc-123")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if seenCtxID != "req_abc-123" || rec.Header().Get(httpx.RequestIDHeader) != "req_abc-123" {
			t.Fatalf("ctx=%q header=%q, want req_abc-123", seenCtxID, rec.Header().Get(httpx.RequestIDHeader))
		}
	})

	t.Run("invalid inbound id replaced", func(t *testing.T) {
		seenCtxID = ""
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(httpx.RequestIDHeader, "bad id\r\n")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if seenCtxID == "" || seenCtxID == "bad id\r\n" {
			t.Fatalf("expected generated id, got %q", seenCtxID)
		}
		if got := rec.Header().Get(httpx.RequestIDHeader); got != seenCtxID {
			t.Fatalf("header=%q, ctx=%q", got, seenCtxID)
		}
	})
}
