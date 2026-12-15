package grpc

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc/metadata"

	"github.com/datakaveri/dx-common-go/internal/auth"
	dxheaders "github.com/datakaveri/dx-common-go/internal/transport/headers"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// WithSubject returns ctx carrying s as the subject of the next outgoing gRPC
// call: the end user on whose behalf this service asks, in the same metadata
// the SDK's gRPC server reads back into identity.From on the other side.
//
//	ctx, err := dxgrpc.WithSubject(ctx, caller)
//	resp, err := client.GetItemWithAccess(ctx, req)
//
// The server honours it only from a caller whose workload credential it has
// verified (platform/grpc/client.WithWorkload), so a call without one is
// refused there, not trusted.
//
// The metadata is added to whatever ctx already carries. A subject with no ID
// is refused, as is a role containing a comma (roles travel comma-joined).
//
// A delegated subject (s.Delegation set) is refused too, for now: forwarding
// one must carry the delegation's actor and scopes, and dropping them would
// hand the downstream service the delegator's full authority. To ask as the
// principal alone, pass a copy without the delegation — explicitly.
func WithSubject(ctx context.Context, s identity.Subject) (context.Context, error) {
	if s.Delegation != nil {
		return ctx, errors.New("grpc: WithSubject does not forward a delegated subject")
	}
	// Name and Issuer travel as the legacy headers.Project sends them (dev PR
	// #46), so a downstream service sees the same caller whichever path the
	// calling service is on.
	h, err := dxheaders.Project(auth.DxUser{
		ID: s.ID, Email: s.Email, Name: s.Name, Issuer: s.Issuer,
		Roles: s.Roles, OrganisationID: s.Org,
	})
	if err != nil {
		return ctx, fmt.Errorf("grpc: subject: %w", err)
	}
	var kv []string
	for k, vs := range HeaderToMD(h) {
		for _, v := range vs {
			kv = append(kv, k, v)
		}
	}
	return metadata.AppendToOutgoingContext(ctx, kv...), nil
}
