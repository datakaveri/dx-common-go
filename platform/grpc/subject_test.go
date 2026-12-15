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
