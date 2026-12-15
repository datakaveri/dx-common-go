package headers

import (
	"net/http"
	"testing"

	"github.com/datakaveri/dx-common-go/internal/auth"
)

// The display name survives the trip to a service whatever it holds, and as a
// plain ASCII header value.
func TestNameRoundTrip(t *testing.T) {
	for _, name := range []string{"PM consumer", "अंकित सिंह", "José, \"J\" 100%", "a\r\nX-Subject-Roles: cos_admin"} {
		h, err := Project(auth.DxUser{ID: "u-1", Name: name})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range h.Get(HdrSubjectName) {
			if c < 0x20 || c > 0x7e {
				t.Fatalf("%q travels as %q", name, h.Get(HdrSubjectName))
			}
		}
		if u, err := Parse(h); err != nil || u.Name != name || len(u.Roles) != 0 {
			t.Errorf("%q came back as %+v, %v", name, u, err)
		}
	}
}

func TestNameIsOptional(t *testing.T) {
	h, err := Project(auth.DxUser{ID: "u-1"})
	if _, set := h[HdrSubjectName]; err != nil || set {
		t.Errorf("no name: %v, %v", h, err)
	}
	h.Set(HdrSubjectName, "100%zz")
	if u, err := Parse(h); err != nil || u.ID != "u-1" || u.Name != "" {
		t.Errorf("broken encoding: %+v, %v", u, err)
	}
}

// A client cannot name the caller: the edge strips the header.
func TestNameIsStripped(t *testing.T) {
	h := http.Header{}
	h.Set(HdrSubjectName, "spoof")
	if Strip(h); len(h) != 0 {
		t.Errorf("left %v", h)
	}
}

func TestIssuerRoundTrip(t *testing.T) {
	const iss = "https://v2.dev.iudx.io/auth/realms/iudx-v2"
	h, err := Project(auth.DxUser{ID: "u-1", Issuer: iss})
	if err != nil {
		t.Fatal(err)
	}
	if u, err := Parse(h); err != nil || u.Issuer != iss {
		t.Errorf("%+v, %v", u, err)
	}
}
