package fga_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/datakaveri/dx-common-go/auth/fga"
	"github.com/datakaveri/dx-common-go/platform/authz/check"
	"github.com/datakaveri/dx-common-go/platform/authz/policy"
)

// The platform homes of this package (platform/authz/policy for the policy
// message, platform/authz/check for POST /v1/check) must stay wire-identical
// to it until it is deleted: services move from one to the other one at a
// time, and a message or call from a moved service must read exactly as
// before. Kept here, not in platform/, so no platform package's tests import a
// legacy package; it is deleted with this package.

// TestTypesMatchTheirPlatformHomes compares each pair field by field: name,
// Go kind, and the json and validate tags, in order. The JSON a type produces
// follows from exactly these, so equal fields mean equal messages.
func TestTypesMatchTheirPlatformHomes(t *testing.T) {
	for _, pair := range []struct{ legacy, platform any }{
		{fga.PolicyRequest{}, policy.Request{}},
		{fga.CheckRequest{}, check.Request{}},
		{fga.CheckResponse{}, check.Response{}},
	} {
		old, cur := reflect.TypeOf(pair.legacy), reflect.TypeOf(pair.platform)
		if old.NumField() != cur.NumField() {
			t.Errorf("%v has %d fields, %v has %d", old, old.NumField(), cur, cur.NumField())
			continue
		}
		for i := range old.NumField() {
			a, b := old.Field(i), cur.Field(i)
			if a.Name != b.Name || a.Type.Kind() != b.Type.Kind() ||
				a.Tag.Get("json") != b.Tag.Get("json") || a.Tag.Get("validate") != b.Tag.Get("validate") {
				t.Errorf("%v.%s (%v, %q) differs from %v.%s (%v, %q)",
					old, a.Name, a.Type.Kind(), a.Tag, cur, b.Name, b.Type.Kind(), b.Tag)
			}
		}
	}
	// The subject kinds are values on the wire too.
	for old, cur := range map[fga.SubjectType]policy.SubjectType{
		fga.SubjectTypeUser:  policy.SubjectTypeUser,
		fga.SubjectTypeGroup: policy.SubjectTypeGroup,
		fga.SubjectTypeAgent: policy.SubjectTypeAgent,
	} {
		if string(old) != string(cur) {
			t.Errorf("subject kind %q became %q", old, cur)
		}
	}
	if fga.AuthzWorkload != check.AuthzWorkload {
		t.Errorf("workload audience %q became %q", fga.AuthzWorkload, check.AuthzWorkload)
	}
}

// sent is what a client put on the wire.
type sent struct {
	method, path, contentType, accept, authorization, body string
}

// outcome is what a client made of the answer.
type outcome struct {
	resp   check.Response // legacy answers are converted for comparison
	failed bool
}

// TestCheckClientMatchesItsPlatformHome sends the same check through both
// clients to the same server, for each kind of answer dx-authz-go can give,
// and requires the same request on the wire and the same reading of the
// answer. (Error texts differ: only whether there was an error is compared.)
func TestCheckClientMatchesItsPlatformHome(t *testing.T) {
	answers := map[string]struct {
		status int
		body   string
	}{
		"platform envelope, allow": {200, `{"type":"urn:dx:authz:success","title":"ok","result":{"allowed":true,"subject":"user:u1","object":"resource:r1","relation":"query"}}`},
		"platform envelope, deny":  {200, `{"type":"urn:dx:authz:success","title":"ok","result":{"allowed":false}}`},
		"older results envelope":   {200, `{"results":{"allowed":true}}`},
		"bare decision":            {200, `{"allowed":true}`},
		"empty body":               {200, ``},
		"not JSON":                 {200, `<html>`},
		"refused":                  {403, `forbidden`},
		"server error":             {500, `boom`},
	}
	for name, answer := range answers {
		var last sent
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			last = sent{r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("Accept"),
				r.Header.Get("Authorization"), string(b)}
			w.WriteHeader(answer.status)
			_, _ = w.Write([]byte(answer.body))
		}))

		legacyClient, err := fga.New(fga.Config{BaseURL: srv.URL, ServiceToken: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		platformClient, err := check.New(check.Config{BaseURL: srv.URL, ServiceToken: "tok"}) //nolint:staticcheck // the deprecated client is what is compared
		if err != nil {
			t.Fatal(err)
		}

		legacyResp, legacyErr := legacyClient.Check(context.Background(), fga.CheckRequest{
			SubjectType: fga.SubjectTypeUser, SubjectID: "u1", ResourceType: "resource", ResourceID: "r1",
			Relation: "query", SubjectRoles: []string{"consumer"}, DelegatorID: "d1",
		})
		legacySent := last
		platformResp, platformErr := platformClient.Check(context.Background(), check.Request{
			SubjectType: policy.SubjectTypeUser, SubjectID: "u1", ResourceType: "resource", ResourceID: "r1",
			Relation: "query", SubjectRoles: []string{"consumer"}, DelegatorID: "d1",
		})
		platformSent := last
		srv.Close()

		if legacySent != platformSent {
			t.Errorf("%s: sent differently\nlegacy:   %+v\nplatform: %+v", name, legacySent, platformSent)
		}
		var old, cur outcome
		old.failed, cur.failed = legacyErr != nil, platformErr != nil
		if legacyResp != nil {
			old.resp = check.Response(*legacyResp)
		}
		if platformResp != nil {
			cur.resp = *platformResp
		}
		if old != cur {
			t.Errorf("%s: read differently\nlegacy:   %+v (err %v)\nplatform: %+v (err %v)",
				name, old, legacyErr, cur, platformErr)
		}
	}
}
