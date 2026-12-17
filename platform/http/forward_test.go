package httpx_test

import (
	"net/http/httptest"
	"testing"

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
