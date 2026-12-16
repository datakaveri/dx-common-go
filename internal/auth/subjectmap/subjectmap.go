// Package subjectmap converts the legacy caller, auth.DxUser, into the
// platform caller, identity.Subject.
//
// It is the one place that conversion is written. The HTTP middleware uses it
// to publish the platform Subject; keeping it out of that package lets the
// platform's outgoing paths reuse the same rules rather than restating them.
//
// It is transitional: it goes with the legacy auth package in roadmap Phase 6.
package subjectmap

import (
	"github.com/datakaveri/dx-common-go/internal/auth"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// FromUser converts u into a platform Subject. It reports false when u names
// no principal, since a Subject without an ID is not a caller.
func FromUser(u auth.DxUser) (identity.Subject, bool) {
	if u.ID == "" {
		return identity.Subject{}, false
	}

	sub := identity.Subject{
		ID: u.ID, Email: u.Email, Name: u.Name, Issuer: u.Issuer,
		Org: u.OrganisationID, OrgName: u.OrganisationName,
		Roles: u.Roles,
	}

	// Delegation. The legacy type carries three separate mechanisms in flat
	// fields; the platform models them as one "constrained credential acting
	// for a principal", distinguished by Kind so a policy can treat an
	// autonomous agent differently from a colleague acting on your behalf.
	switch {
	case u.DelegateeID != "":
		// A resolved user-to-user delegation (Java Bearer/Basic + did,
		// F58-r): the subject is the delegator, the delegatee is acting for
		// them with the delegation's capped scopes — through an app when it
		// authenticated with one.
		sub.Delegation = &identity.Delegation{
			Actor: u.DelegateeID, GrantID: u.DelegationID,
			Kind: identity.KindUser, Scopes: scopesOf(u), App: u.AppID,
		}
	case u.AppID != "":
		// An application credential (Basic appId:appSecret): the subject is
		// the app's owner, acting through the app with exactly its scopes —
		// none is a valid, refusing state, so it is a delegation even then.
		sub.Delegation = &identity.Delegation{
			Actor: u.AppID, GrantID: u.DelegationID,
			Kind: identity.KindApp, Scopes: scopesOf(u),
		}
	case u.AgentSubject != "":
		sub.Delegation = &identity.Delegation{
			Actor: u.AgentSubject, GrantID: u.DelegationID,
			Kind: identity.KindAgent, Scopes: scopesOf(u),
		}
	case u.DelegatorID != "":
		sub.Delegation = &identity.Delegation{
			Actor: u.DelegatorID, GrantID: u.DelegationID,
			Kind: identity.KindUser, Scopes: scopesOf(u),
		}
	case len(u.Scopes) > 0:
		// Scopes with no named actor is an application credential: the app is
		// acting for the user, and the token names the scopes but not itself.
		sub.Delegation = &identity.Delegation{
			GrantID: u.DelegationID, Kind: identity.KindApp, Scopes: scopesOf(u),
		}
	}
	// The switch picks the one mechanism Kind and Actor name; every claim
	// the credential carried is kept as well, so none is lost when the
	// request names more than one (identity.Delegation explains why).
	if d := sub.Delegation; d != nil {
		d.Delegator, d.Agent, d.Delegatee = u.DelegatorID, u.AgentSubject, u.DelegateeID
	}
	return sub, true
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
