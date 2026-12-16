// Package subjectmap converts between the legacy caller, auth.DxUser, and the
// platform caller, identity.Subject.
//
// It is the one place that conversion is written. The HTTP middleware turns
// the resolved caller into a Subject with FromUser; the platform's outgoing
// gRPC and HTTP paths turn a Subject back with ToUser, to send it in the same
// headers the legacy transport/headers.Project sends. Both directions live
// here so the trip back can be checked against the trip out.
//
// It is transitional: it goes with the legacy auth package in roadmap Phase 6.
package subjectmap

import (
	"errors"
	"slices"

	"github.com/datakaveri/dx-common-go/internal/auth"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// FromUser converts u into a platform Subject. It reports false when u names
// no principal, since a Subject without an ID is not a caller.
func FromUser(u auth.DxUser) (identity.Subject, bool) {
	if u.ID == "" {
		return identity.Subject{}, false
	}

	return identity.Subject{
		ID: u.ID, Email: u.Email, Name: u.Name, Issuer: u.Issuer,
		Org: u.OrganisationID, OrgName: u.OrganisationName,
		Roles:      u.Roles,
		Delegation: delegationOf(u),
	}, true
}

// delegationOf reads the delegation u carries, or nil for a direct caller.
func delegationOf(u auth.DxUser) *identity.Delegation {
	var d *identity.Delegation
	// The legacy type carries three separate mechanisms in flat
	// fields; the platform models them as one "constrained credential acting
	// for a principal", distinguished by Kind so a policy can treat an
	// autonomous agent differently from a colleague acting on your behalf.
	switch {
	case u.DelegateeID != "":
		// A resolved user-to-user delegation (Java Bearer/Basic + did,
		// F58-r): the subject is the delegator, the delegatee is acting for
		// them with the delegation's capped scopes — through an app when it
		// authenticated with one.
		d = &identity.Delegation{
			Actor: u.DelegateeID, GrantID: u.DelegationID,
			Kind: identity.KindUser, Scopes: scopesOf(u), App: u.AppID,
		}
	case u.AppID != "":
		// An application credential (Basic appId:appSecret): the subject is
		// the app's owner, acting through the app with exactly its scopes —
		// none is a valid, refusing state, so it is a delegation even then.
		d = &identity.Delegation{
			Actor: u.AppID, GrantID: u.DelegationID,
			Kind: identity.KindApp, Scopes: scopesOf(u),
		}
	case u.AgentSubject != "":
		d = &identity.Delegation{
			Actor: u.AgentSubject, GrantID: u.DelegationID,
			Kind: identity.KindAgent, Scopes: scopesOf(u),
		}
	case u.DelegatorID != "":
		d = &identity.Delegation{
			Actor: u.DelegatorID, GrantID: u.DelegationID,
			Kind: identity.KindUser, Scopes: scopesOf(u),
		}
	case len(u.Scopes) > 0:
		// Scopes with no named actor is an application credential: the app is
		// acting for the user, and the token names the scopes but not itself.
		d = &identity.Delegation{
			GrantID: u.DelegationID, Kind: identity.KindApp, Scopes: scopesOf(u),
		}
	}
	// The switch picks the one mechanism Kind and Actor name; every claim
	// the credential carried is kept as well, so none is lost when the
	// request names more than one (identity.Delegation explains why).
	if d != nil {
		d.Delegator, d.Agent, d.Delegatee = u.DelegatorID, u.AgentSubject, u.DelegateeID
	}
	return d
}

func scopesOf(u auth.DxUser) []identity.Scope {
	if len(u.Scopes) == 0 {
		return nil
	}
	out := make([]identity.Scope, 0, len(u.Scopes))
	for _, s := range u.Scopes {
		// Expiry is carried on the legacy entry but has never been enforced
		// anywhere, so it is deliberately not copied: a field that looks like a
		// constraint and is not one is worse than its absence.
		out = append(out, identity.Scope{Name: s.Scope, EntityID: s.EntityID})
	}
	return out
}

// ErrUnforwardable reports a delegation ToUser cannot convert without losing
// part of it.
var ErrUnforwardable = errors.New("delegation does not carry the claims its Kind and Actor name")

// ToUser converts s back into the legacy caller FromUser read it from, for
// the legacy header projection the platform's outgoing paths send through.
//
// Every field FromUser fills is read back: the identity, the grant, the
// scopes (name and entity), and each delegation claim. The application is
// the delegation's App, or its Actor for KindApp, which is where FromUser
// puts it. A scope's expiry does not come back, since FromUser never keeps
// it.
//
// A delegation FromUser could not have produced is refused with
// ErrUnforwardable: for example one built by hand with Kind and Actor but
// without the Agent, Delegator or Delegatee they name. Converting it would
// drop part of the delegation, and a caller forwarded without its delegation
// reads downstream as the principal acting with full authority.
func ToUser(s identity.Subject) (auth.DxUser, error) {
	u := auth.DxUser{
		ID: s.ID, Email: s.Email, Name: s.Name, Issuer: s.Issuer,
		Roles: s.Roles, OrganisationID: s.Org, OrganisationName: s.OrgName,
	}
	d := s.Delegation
	if d == nil {
		return u, nil
	}
	u.DelegatorID, u.AgentSubject, u.DelegateeID = d.Delegator, d.Agent, d.Delegatee
	u.DelegationID = d.GrantID
	u.AppID = d.App
	if d.Kind == identity.KindApp {
		u.AppID = d.Actor
	}
	u.Scopes = scopeEntries(d.Scopes)

	// The trip back must lead to the same delegation; if it does not, the
	// legacy fields cannot express this one and some of it would be lost.
	if !sameDelegation(delegationOf(u), d) {
		return auth.DxUser{}, ErrUnforwardable
	}
	return u, nil
}

func scopeEntries(scopes []identity.Scope) []auth.DelegationScopeEntry {
	if len(scopes) == 0 {
		return nil
	}
	out := make([]auth.DelegationScopeEntry, 0, len(scopes))
	for _, s := range scopes {
		out = append(out, auth.DelegationScopeEntry{Scope: s.Name, EntityID: s.EntityID})
	}
	return out
}

// sameDelegation compares every field. An empty and a nil scope list are the
// same: both grant nothing, and FromUser keeps no difference between them.
func sameDelegation(a, b *identity.Delegation) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Actor == b.Actor && a.GrantID == b.GrantID && a.Kind == b.Kind && a.App == b.App &&
		a.Delegator == b.Delegator && a.Agent == b.Agent && a.Delegatee == b.Delegatee &&
		slices.Equal(a.Scopes, b.Scopes)
}
