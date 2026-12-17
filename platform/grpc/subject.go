package grpc

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"google.golang.org/grpc/metadata"

	"github.com/datakaveri/dx-common-go/internal/auth"
	"github.com/datakaveri/dx-common-go/internal/auth/subjectmap"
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
// A delegated subject (s.Delegation set) is refused too: forwarding one must
// carry the delegation's actor and scopes, and dropping them would hand the
// downstream service the delegator's full authority. To pass the caller on
// with its delegation, use ForwardSubject; to ask as the principal alone, pass
// a copy without the delegation — explicitly.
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
	return appendHeaders(ctx, h), nil
}

// ForwardSubject returns ctx carrying s as the subject of the next outgoing
// gRPC call, delegation included: the request's caller passed on as it
// arrived, for a service asking a neighbour on that caller's behalf.
//
//	caller, _ := identity.From(ctx)
//	ctx, err := dxgrpc.ForwardSubject(ctx, caller)
//
// The metadata is exactly what the legacy transport/headers.Project sends for
// the same caller, so the receiving service sees the same caller whichever
// path the sending service is on. That includes the legacy projection's
// choices: the agent, grant, application and delegatee travel; scope names
// travel only for an application credential or a resolved delegation; a
// delegation token's delegator, scope entities and expiry do not travel.
// internal/auth/subjectmap/parity compares the two for every combination of
// the legacy caller's fields.
//
// It is a separate function rather than a change to WithSubject because
// WithSubject's refusal of a delegated subject is a promise its callers rely
// on: what they send never carries more than the principal.
//
// Refused, as by WithSubject: a subject with no ID, a role or forwarded scope
// containing a comma. Refused as well: a delegation the SDK's resolver could
// not have produced, such as Kind and Actor set by hand without the Agent,
// Delegator or Delegatee they name, since part of it would not travel.
func ForwardSubject(ctx context.Context, s identity.Subject) (context.Context, error) {
	u, err := subjectmap.ToUser(s)
	if err != nil {
		return ctx, fmt.Errorf("grpc: subject: %w", err)
	}
	h, err := dxheaders.Project(u)
	if err != nil {
		return ctx, fmt.Errorf("grpc: subject: %w", err)
	}
	return appendHeaders(ctx, h), nil
}

// appendHeaders adds h to the metadata ctx already carries for the next
// outgoing call.
func appendHeaders(ctx context.Context, h http.Header) context.Context {
	var kv []string
	for k, vs := range HeaderToMD(h) {
		for _, v := range vs {
			kv = append(kv, k, v)
		}
	}
	return metadata.AppendToOutgoingContext(ctx, kv...)
}
