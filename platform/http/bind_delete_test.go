package httpx

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// These tests pin F81: a DELETE whose request type has json fields reads its
// JSON body, as POST/PUT/PATCH do. Before, the body was never decoded, so
// DELETE /roles (userId + role in the body) always answered "userId is
// required" and DELETE /delegation/{id}/constraints never saw its roles.

// TestDeleteBodyIsDecoded proves the body fields reach the request.
func TestDeleteBodyIsDecoded(t *testing.T) {
	r := httptest.NewRequest("DELETE", "/x", strings.NewReader(`{"v":"gone"}`))
	got, err := bind[bodyOnlyReq](r)
	if err != nil {
		t.Fatalf("DELETE with a JSON body must bind: %v", err)
	}
	if got.V != "gone" {
		t.Fatalf("DELETE body not decoded: got %q", got.V)
	}
}

// TestDeleteWithoutBodyStillBinds keeps the common case working: most DELETE
// calls carry no body at all, and that is not an error.
func TestDeleteWithoutBodyStillBinds(t *testing.T) {
	r := httptest.NewRequest("DELETE", "/x", nil)
	if _, err := bind[bodyOnlyReq](r); err != nil {
		t.Fatalf("DELETE without a body must bind: %v", err)
	}
}

// TestDeleteBodyIgnoredWithoutJSONFields keeps path-only DELETE routes as they
// were: a request type with no json fields never reads the body, so a client
// that sends one anyway is not refused.
func TestDeleteBodyIgnoredWithoutJSONFields(t *testing.T) {
	type pathOnly struct {
		ID string `path:"id"`
	}
	r := httptest.NewRequest("DELETE", "/x", strings.NewReader(`{"anything":1}`))
	if _, err := bind[pathOnly](r); err != nil {
		t.Fatalf("path-only DELETE must ignore a body: %v", err)
	}
}

// TestDeleteBodyKeepsBodyRules proves DELETE gets the same body rules as POST:
// unknown fields and a second JSON document are refused.
func TestDeleteBodyKeepsBodyRules(t *testing.T) {
	for name, body := range map[string]string{
		"unknown field": `{"v":"a","x":1}`,
		"two documents": `{"v":"a"}{"v":"b"}`,
	} {
		r := httptest.NewRequest("DELETE", "/x", strings.NewReader(body))
		if _, err := bind[bodyOnlyReq](r); err == nil {
			t.Errorf("%s: DELETE body must be refused like a POST body", name)
		}
	}
}

// TestGetBodyStillIgnored keeps the documented GET rule: a body on a GET is a
// client quirk, never decoded.
func TestGetBodyStillIgnored(t *testing.T) {
	r := httptest.NewRequest("GET", "/x", strings.NewReader(`{"v":"x"}`))
	got, err := bind[bodyOnlyReq](r)
	if err != nil {
		t.Fatalf("GET with a body must bind: %v", err)
	}
	if got.V != "" {
		t.Fatalf("GET body must not be decoded, got %q", got.V)
	}
}
