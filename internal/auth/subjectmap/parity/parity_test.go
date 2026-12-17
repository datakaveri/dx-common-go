// Package parity_test proves that the platform caller carries every legacy
// delegation field, and that the platform's forwarders send what the legacy
// transport/headers.Project sends, for every combination of the legacy
// caller's fields.
//
// It lives in a package of its own, imported by nothing, because it reaches
// across the HTTP middleware, platform/grpc and platform/http. A test in one of
// those packages would make every service that imports it record checksums
// for the others' dependencies in its go.sum.
package parity_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"google.golang.org/grpc/metadata"

	"github.com/datakaveri/dx-common-go/internal/auth"
	"github.com/datakaveri/dx-common-go/internal/auth/subjectmap"
	dxheaders "github.com/datakaveri/dx-common-go/internal/transport/headers"
	dxgrpc "github.com/datakaveri/dx-common-go/platform/grpc"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/http/middleware"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// same is the id every id-valued field may also take, so the cases include
// a caller whose delegator, agent, app or delegatee is the principal itself
// or one another.
const same = "u-1"

// Every value each legacy field takes below. The test runs the product of
// them all: 124,416 callers. Values that the legacy projection refuses are
// included (a comma in a role or a forwarded scope), so refusals are compared
// as well as successes.
var (
	ids       = []string{"", same}
	emails    = []string{"", "a@example.org"}
	names     = []string{"", "José Ñ, Jr."} // percent-encoded on the wire
	issuers   = []string{"", "https://kc.example.org/realms/dx"}
	roleSets  = [][]string{nil, {"provider", "consumer"}, {"a,b"}}
	orgIDs    = []string{"", "org-1"}
	orgNames  = []string{"", "Org One"}
	delegator = []string{"", "delegator-1", same}
	scopeSets = [][]auth.DelegationScopeEntry{
		nil,
		{}, // the JWT middleware's empty, non-nil list
		{{Scope: "data-access", EntityID: "item-1", Expiry: "2030-01-01T00:00:00Z"}, {Scope: "catalogue:read"}},
		{{Scope: "a,b"}},
	}
	agents      = []string{"", "agent-8", same}
	grants      = []string{"", "grant-1"}
	apps        = []string{"", "app-1", same}
	delegatees  = []string{"", "caller-1", same}
	legacyField = 13 // fields of auth.DxUser the sets above cover
)

// allUsers returns every combination of the values above.
func allUsers() []auth.DxUser {
	var out []auth.DxUser
	for _, id := range ids {
		for _, email := range emails {
			for _, name := range names {
				for _, iss := range issuers {
					for _, roles := range roleSets {
						for _, org := range orgIDs {
							for _, orgName := range orgNames {
								for _, did := range delegator {
									for _, scopes := range scopeSets {
										for _, agent := range agents {
											for _, grant := range grants {
												for _, app := range apps {
													for _, delegatee := range delegatees {
														out = append(out, auth.DxUser{
															ID: id, Email: email, Name: name, Issuer: iss, Roles: roles,
															OrganisationID: org, OrganisationName: orgName,
															DelegatorID: did, Scopes: scopes, AgentSubject: agent,
															DelegationID: grant, AppID: app, DelegateeID: delegatee,
														})
													}
												}
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
	return out
}

// A field added to either caller type must be added to the value sets above
// and to subjectmap; this fails first so it is not forgotten.
func TestTheCaseListCoversEveryField(t *testing.T) {
	for typ, want := range map[reflect.Type]int{
		reflect.TypeFor[auth.DxUser]():               legacyField,
		reflect.TypeFor[auth.DelegationScopeEntry](): 3,
		reflect.TypeFor[identity.Subject]():          8,
		reflect.TypeFor[identity.Delegation]():       8,
		reflect.TypeFor[identity.Scope]():            2,
	} {
		if got := typ.NumField(); got != want {
			t.Errorf("%s has %d fields, this test knows %d: cover the new one here and in subjectmap", typ, got, want)
		}
	}
}

// subjectFrom runs the HTTP middleware's conversion, as a request sees it.
func subjectFrom(u auth.DxUser) (identity.Subject, bool) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	return middleware.SubjectFrom(r.WithContext(auth.WithUser(r.Context(), u)))
}

// The one input the platform caller cannot carry: a grant id with no
// delegation mechanism (no delegator, agent, app, delegatee or scope). The
// legacy projection sends it as X-Delegation-Id; the platform caller has no
// delegation to hold it in, and making one would change IsDelegated for
// that caller. No resolver in the SDK produces it from a token unless the
// token names a grant and nothing else.
func grantOnly(u auth.DxUser) bool {
	return u.DelegationID != "" && u.DelegatorID == "" && u.AgentSubject == "" && u.AppID == "" &&
		u.DelegateeID == "" && len(u.Scopes) == 0
}

// For every legacy caller, the fields the platform caller had before the
// delegation claims were added keep exactly the value they had.
func TestExistingSubjectFieldsUnchanged(t *testing.T) {
	for _, u := range allUsers() {
		got, ok := subjectFrom(u)
		want, wantOK := subjectFromBefore(u)
		if ok != wantOK {
			t.Fatalf("%+v: ok %v, was %v", u, ok, wantOK)
		}
		if got.Delegation != nil {
			d := *got.Delegation
			d.Delegator, d.Agent, d.Delegatee = "", "", ""
			got.Delegation = &d
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v:\n got %+v %+v\nwant %+v %+v", u, got, got.Delegation, want, want.Delegation)
		}
	}
}

// For every legacy caller, the platform caller converted back gives the same
// legacy caller: every field transport/headers.Project and platform/audit
// read, and the rest too, except a scope's expiry (never kept) and the
// grant-only case.
func TestRoundTripLosesNothing(t *testing.T) {
	for _, u := range allUsers() {
		s, ok := subjectFrom(u)
		if !ok {
			continue
		}
		back, err := subjectmap.ToUser(s)
		if err != nil {
			t.Fatalf("%+v: %v", u, err)
		}
		want := u
		want.Scopes = nil
		for _, sc := range u.Scopes {
			want.Scopes = append(want.Scopes, auth.DelegationScopeEntry{Scope: sc.Scope, EntityID: sc.EntityID})
		}
		if grantOnly(u) {
			want.DelegationID = ""
		}
		if !reflect.DeepEqual(back, want) {
			t.Fatalf("round trip\n got %+v\nwant %+v", back, want)
		}
	}
}

// For every legacy caller, the platform forwarders send what the legacy
// projection sends, byte for byte: the same header names and values over
// HTTP, the same metadata over gRPC, and a refusal exactly where the legacy
// projection refuses.
func TestForwardersSendWhatTheLegacyProjectionSends(t *testing.T) {
	var sent, refused, grantOnlyCases int
	for _, u := range allUsers() {
		legacy, legacyErr := dxheaders.Project(u)
		s, ok := subjectFrom(u)
		if !ok {
			// No principal: no Subject reaches a handler, and the legacy
			// projection refuses the same caller.
			if legacyErr == nil {
				t.Fatalf("%+v: legacy projected a caller with no id", u)
			}
			refused++
			continue
		}
		if grantOnly(u) {
			grantOnlyCases++
			if legacyErr == nil {
				legacy.Del(dxheaders.HdrDelegationID)
			}
		}

		ctx, grpcErr := dxgrpc.ForwardSubject(context.Background(), s)
		req := httptest.NewRequest(http.MethodGet, "http://neighbour/", nil)
		httpErr := httpx.ForwardSubject(req, s)

		if (grpcErr == nil) != (legacyErr == nil) || (httpErr == nil) != (legacyErr == nil) {
			t.Fatalf("%+v: legacy err %v, gRPC err %v, HTTP err %v", u, legacyErr, grpcErr, httpErr)
		}
		if legacyErr != nil {
			refused++
			continue
		}
		sent++

		md, _ := metadata.FromOutgoingContext(ctx)
		if want := dxgrpc.HeaderToMD(legacy); !reflect.DeepEqual(md, want) {
			t.Fatalf("%+v: gRPC metadata\n got %v\nwant %v", u, md, want)
		}
		wantReq := httptest.NewRequest(http.MethodGet, "http://neighbour/", nil)
		dxheaders.Apply(wantReq, legacy)
		if !reflect.DeepEqual(req.Header, wantReq.Header) {
			t.Fatalf("%+v: HTTP headers\n got %v\nwant %v", u, req.Header, wantReq.Header)
		}
	}
	t.Logf("%d callers: %d forwarded identically, %d refused by both, %d grant-only (X-Delegation-Id not carried)",
		sent+refused, sent, refused, grantOnlyCases)
}

// subjectFromBefore is middleware.SubjectFrom as it was before the delegation
// claims were added (dev-next 22e0f1e), copied verbatim apart from reading
// the user directly: the reference TestExistingSubjectFieldsUnchanged holds
// the new code to.
func subjectFromBefore(u auth.DxUser) (identity.Subject, bool) {
	if u.ID == "" {
		return identity.Subject{}, false
	}

	sub := identity.Subject{
		ID: u.ID, Email: u.Email, Name: u.Name, Issuer: u.Issuer,
		Org: u.OrganisationID, OrgName: u.OrganisationName,
		Roles: u.Roles,
	}

	switch {
	case u.DelegateeID != "":
		sub.Delegation = &identity.Delegation{
			Actor: u.DelegateeID, GrantID: u.DelegationID,
			Kind: identity.KindUser, Scopes: scopesBefore(u), App: u.AppID,
		}
	case u.AppID != "":
		sub.Delegation = &identity.Delegation{
			Actor: u.AppID, GrantID: u.DelegationID,
			Kind: identity.KindApp, Scopes: scopesBefore(u),
		}
	case u.AgentSubject != "":
		sub.Delegation = &identity.Delegation{
			Actor: u.AgentSubject, GrantID: u.DelegationID,
			Kind: identity.KindAgent, Scopes: scopesBefore(u),
		}
	case u.DelegatorID != "":
		sub.Delegation = &identity.Delegation{
			Actor: u.DelegatorID, GrantID: u.DelegationID,
			Kind: identity.KindUser, Scopes: scopesBefore(u),
		}
	case len(u.Scopes) > 0:
		sub.Delegation = &identity.Delegation{
			GrantID: u.DelegationID, Kind: identity.KindApp, Scopes: scopesBefore(u),
		}
	}
	return sub, true
}

func scopesBefore(u auth.DxUser) []identity.Scope {
	if len(u.Scopes) == 0 {
		return nil
	}
	out := make([]identity.Scope, 0, len(u.Scopes))
	for _, s := range u.Scopes {
		out = append(out, identity.Scope{Name: s.Scope, EntityID: s.EntityID})
	}
	return out
}
