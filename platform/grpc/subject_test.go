package grpc_test

import (
	"context"
	"testing"

	"google.golang.org/grpc/metadata"

	"github.com/datakaveri/dx-common-go/internal/auth"
	dxheaders "github.com/datakaveri/dx-common-go/internal/transport/headers"
	dxgrpc "github.com/datakaveri/dx-common-go/platform/grpc"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// What WithSubject writes is what the server's subject interceptor parses,
// and identical to the legacy headers.Project the services used before.
func TestWithSubjectRoundTrip(t *testing.T) {
	s := identity.Subject{ID: "u1", Email: "a@example.org", Name: "José Ñ", Issuer: "https://kc.example.org/realms/dx",
		Roles: []string{"provider", "consumer"}, Org: "o1"}
	ctx := metadata.AppendToOutgoingContext(context.Background(), "x-dx-workload", "Bearer t")
	ctx, err := dxgrpc.WithSubject(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	md, _ := metadata.FromOutgoingContext(ctx)
	if md.Get("x-dx-workload")[0] != "Bearer t" {
		t.Error("existing metadata was dropped")
	}
	got, err := dxheaders.Parse(dxgrpc.MDToHeader(md))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "u1" || got.Email != "a@example.org" || got.Name != s.Name || got.Issuer != s.Issuer ||
		got.OrganisationID != "o1" || len(got.Roles) != 2 {
		t.Errorf("parsed %+v", got)
	}

	legacy, _ := dxheaders.Project(auth.DxUser{ID: "u1", Email: "a@example.org", Name: s.Name, Issuer: s.Issuer,
		Roles: s.Roles, OrganisationID: "o1"})
	if len(legacy) != len(dxgrpc.MDToHeader(md))-1 { // -1: the workload header added above
		t.Errorf("legacy projection has %d headers, WithSubject %d", len(legacy), len(dxgrpc.MDToHeader(md))-1)
	}
	for k := range legacy {
		if dxgrpc.MDToHeader(md).Get(k) != legacy.Get(k) {
			t.Errorf("%s differs from the legacy projection", k)
		}
	}
}

func TestWithSubjectRefuses(t *testing.T) {
	for name, s := range map[string]identity.Subject{
		"no id":     {Email: "a@example.org"},
		"comma":     {ID: "u1", Roles: []string{"a,b"}},
		"delegated": {ID: "u1", Delegation: &identity.Delegation{Actor: "agent", Kind: identity.KindAgent}},
	} {
		if _, err := dxgrpc.WithSubject(context.Background(), s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ForwardSubject passes a delegated caller on with its delegation, keeping
// the metadata the context already carries; the far side parses the same
// caller back.
func TestForwardSubjectCarriesTheDelegation(t *testing.T) {
	s := identity.Subject{ID: "delegator", Roles: []string{"consumer"}, Delegation: &identity.Delegation{
		Kind: identity.KindUser, Actor: "caller", Delegatee: "caller", App: "app-1", Agent: "agent-8",
		GrantID: "grant-1", Scopes: []identity.Scope{{Name: "data-access"}}}}
	ctx := metadata.AppendToOutgoingContext(context.Background(), "x-dx-workload", "Bearer t")
	ctx, err := dxgrpc.ForwardSubject(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	md, _ := metadata.FromOutgoingContext(ctx)
	if md.Get("x-dx-workload")[0] != "Bearer t" {
		t.Error("existing metadata was dropped")
	}
	got, err := dxheaders.Parse(dxgrpc.MDToHeader(md))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "delegator" || got.DelegateeID != "caller" || got.AppID != "app-1" || got.AgentSubject != "agent-8" ||
		got.DelegationID != "grant-1" || len(got.Scopes) != 1 || got.Scopes[0].Scope != "data-access" {
		t.Errorf("parsed %+v", got)
	}
}

// What WithSubject refuses for lack of an id or for a comma, ForwardSubject
// refuses too; and it refuses a delegation whose named claim is missing,
// since forwarding it would drop that claim.
func TestForwardSubjectRefuses(t *testing.T) {
	for name, s := range map[string]identity.Subject{
		"no id":         {Email: "a@example.org"},
		"comma":         {ID: "u1", Roles: []string{"a,b"}},
		"agent unnamed": {ID: "u1", Delegation: &identity.Delegation{Actor: "agent", Kind: identity.KindAgent}},
	} {
		if _, err := dxgrpc.ForwardSubject(context.Background(), s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
