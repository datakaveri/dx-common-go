package check_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	keycloak "github.com/datakaveri/dx-common-go/internal/testkeycloak"
	"github.com/datakaveri/dx-common-go/internal/transport/headers"
	"github.com/datakaveri/dx-common-go/platform/authz/check"
	"github.com/datakaveri/dx-common-go/platform/authz/policy"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/security/workload"
	"github.com/datakaveri/dx-common-go/platform/security/workload/issuer"
)

// The client is deprecated on purpose (see package doc); these tests still
// have to call it.
//
//nolint:staticcheck // exercising the deprecated client is the point of this file
func newClient(t *testing.T, cfg check.Config) *check.Client {
	t.Helper()
	c, err := check.New(cfg)
	if err != nil {
		t.Fatalf("check.New: %v", err)
	}
	return c
}

// aRequest is a valid check; its contents do not matter to the tests that
// use it.
func aRequest() check.Request {
	return check.Request{
		SubjectType:  policy.SubjectTypeUser,
		SubjectID:    "u1",
		ResourceType: "resource",
		ResourceID:   "r1",
		Relation:     "query",
	}
}

// answering is a dx-authz-go stand-in that answers every call with body.
func answering(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNewRequiresABaseURL(t *testing.T) {
	if _, err := check.New(check.Config{}); err == nil { //nolint:staticcheck // deprecated client under test
		t.Fatal("a config without BaseURL was accepted")
	}
}

// TestCheckSendsTheContract pins what goes over the wire: the method, path,
// headers and the request as JSON.
func TestCheckSendsTheContract(t *testing.T) {
	var method, path, contentType, accept, auth, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		contentType, accept = r.Header.Get("Content-Type"), r.Header.Get("Accept")
		auth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = w.Write([]byte(`{"allowed":true}`))
	}))
	defer srv.Close()

	c := newClient(t, check.Config{BaseURL: srv.URL + "/", ServiceToken: "tok"})
	if _, err := c.Check(context.Background(), aRequest()); err != nil {
		t.Fatalf("Check: %v", err)
	}

	want := `{"subject_type":"user","subject_id":"u1","resource_type":"resource","resource_id":"r1","relation":"query"}`
	if method != http.MethodPost || path != "/v1/check" {
		t.Errorf("called %s %s, want POST /v1/check (a trailing slash on BaseURL must not double up)", method, path)
	}
	if contentType != "application/json" || accept != "application/json" {
		t.Errorf("Content-Type %q, Accept %q, want application/json for both", contentType, accept)
	}
	if auth != "Bearer tok" {
		t.Errorf("Authorization = %q, want the service token as a bearer token", auth)
	}
	if body != want {
		t.Errorf("body\n got %s\nwant %s", body, want)
	}
}

// TestCheckSendsNoPseudoUser: the client has no user to speak for. It once
// signed X-Subject-* headers naming a made-up user "svc:<ServiceName>"; any
// holder of the shared secret could mint that for any name (review finding
// C-02). Its absence is the property now, even with ServiceName set.
func TestCheckSendsNoPseudoUser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if headers.Asserts(r.Header) {
			t.Errorf("the client asserted a subject %q; it must not invent one", r.Header.Get(headers.HdrSubjectID))
		}
		_, _ = w.Write([]byte(`{"allowed":true}`))
	}))
	defer srv.Close()

	c := newClient(t, check.Config{BaseURL: srv.URL, ServiceName: "gateway"})
	if _, err := c.Check(context.Background(), aRequest()); err != nil {
		t.Fatalf("Check: %v", err)
	}
}

// TestCheckReadsTheRealAuthzEnvelope serves the answer through httpx.Handle
// with the options dx-authz-go's POST /v1/check uses, so the body is the one
// dx-authz-go really sends: {"type":…,"title":…,"result":{"allowed":…}}.
// Reading the wrong key here once turned every allow into a deny (F34).
func TestCheckReadsTheRealAuthzEnvelope(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		srv := httptest.NewServer(httpx.Handle(
			func(_ context.Context, req check.Request) (check.Response, error) {
				return check.Response{
					Allowed:  allowed,
					Subject:  "user:" + req.SubjectID,
					Object:   req.ResourceType + ":" + req.ResourceID,
					Relation: req.Relation,
				}, nil
			},
			httpx.WithURNs(httpx.URNSpace("authz")),
			httpx.WithMessage("Authorization check", "decision computed"),
		))
		c := newClient(t, check.Config{BaseURL: srv.URL})
		resp, err := c.Check(context.Background(), aRequest())
		srv.Close()
		if err != nil {
			t.Fatalf("allowed=%v: Check: %v", allowed, err)
		}
		want := check.Response{Allowed: allowed, Subject: "user:u1", Object: "resource:r1", Relation: "query"}
		if *resp != want {
			t.Errorf("allowed=%v: read %+v, want %+v", allowed, *resp, want)
		}
	}
}

// TestCheckReadsOlderBodies: the "results" envelope and a bare decision are
// still accepted, and an empty body is a deny.
func TestCheckReadsOlderBodies(t *testing.T) {
	for name, tc := range map[string]struct {
		body    string
		allowed bool
	}{
		"results envelope": {`{"type":"urn:dx:authz:success","results":{"allowed":true}}`, true},
		"bare decision":    {`{"allowed":true}`, true},
		"empty body":       {``, false},
	} {
		c := newClient(t, check.Config{BaseURL: answering(t, tc.body).URL})
		resp, err := c.Check(context.Background(), aRequest())
		if err != nil {
			t.Fatalf("%s: Check: %v", name, err)
		}
		if resp.Allowed != tc.allowed {
			t.Errorf("%s: Allowed = %v, want %v", name, resp.Allowed, tc.allowed)
		}
	}
}

// TestCheckFailsWithoutADecision: when no decision was obtained the caller
// gets an error, never a Response it could mistake for one.
func TestCheckFailsWithoutADecision(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no such tenant", http.StatusForbidden)
	}))
	defer refusing.Close()

	for name, baseURL := range map[string]string{
		"4xx answer":     refusing.URL,
		"not JSON":       answering(t, `<html>`).URL,
		"no such server": "http://127.0.0.1:1",
	} {
		c := newClient(t, check.Config{BaseURL: baseURL})
		resp, err := c.Check(context.Background(), aRequest())
		if err == nil {
			t.Errorf("%s: no error (response %+v)", name, resp)
		}
	}
	c := newClient(t, check.Config{BaseURL: refusing.URL})
	if _, err := c.Check(context.Background(), aRequest()); err == nil || !strings.Contains(err.Error(), "status 403: no such tenant") {
		t.Errorf("a refusal's error must carry the status and dx-authz-go's text: %v", err)
	}
}

// TestCheckCarriesAWorkloadCredential: with Workload set, each call carries a
// Keycloak credential addressed to dx-authz-go, which dx-authz-go can verify,
// and still no made-up user.
func TestCheckCarriesAWorkloadCredential(t *testing.T) {
	kc := keycloak.New(t)
	kc.RegisterWorkload("dx-gateway-go", "gateway-secret", check.AuthzWorkload)
	src, err := issuer.New(issuer.Config{
		Enabled: true, TokenURL: kc.TokenURL(),
		ClientID: "dx-gateway-go", ClientSecret: "gateway-secret",
	})
	if err != nil {
		t.Fatalf("issuer.New: %v", err)
	}

	var credential, subject string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential, subject = r.Header.Get(workload.HdrWorkload), r.Header.Get(headers.HdrSubjectID)
		_, _ = w.Write([]byte(`{"result":{"allowed":true}}`))
	}))
	defer srv.Close()

	c := newClient(t, check.Config{BaseURL: srv.URL, Workload: src})
	if _, err := c.Check(context.Background(), aRequest()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if subject != "" {
		t.Errorf("X-Subject-Id = %q, want none", subject)
	}
	caller, err := kc.Verifier(check.AuthzWorkload).Verify(strings.TrimPrefix(credential, "Bearer "))
	if err != nil {
		t.Fatalf("dx-authz-go would reject the credential: %v", err)
	}
	if caller.ID != "dx-gateway-go" {
		t.Errorf("credential names %q, want dx-gateway-go", caller.ID)
	}
}

// TestCheckFailsWhenTheCredentialCannotBeMinted: with no other identity to
// fall back to, sending the call anyway would only be refused by dx-authz-go,
// so the caller gets the error at once.
func TestCheckFailsWhenTheCredentialCannotBeMinted(t *testing.T) {
	kc := keycloak.New(t)
	// Registered without the dx-authz-go audience, so Keycloak refuses to
	// mint a credential for it.
	kc.RegisterWorkload("dx-catalogue-go", "catalogue-secret")
	src, err := issuer.New(issuer.Config{
		Enabled: true, TokenURL: kc.TokenURL(),
		ClientID: "dx-catalogue-go", ClientSecret: "catalogue-secret",
	})
	if err != nil {
		t.Fatalf("issuer.New: %v", err)
	}

	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		_, _ = w.Write([]byte(`{"allowed":true}`))
	}))
	defer srv.Close()

	c := newClient(t, check.Config{BaseURL: srv.URL, Workload: src})
	if _, err := c.Check(context.Background(), aRequest()); err == nil {
		t.Error("Check succeeded without a credential")
	}
	if called {
		t.Error("the call was sent without a credential")
	}
}
