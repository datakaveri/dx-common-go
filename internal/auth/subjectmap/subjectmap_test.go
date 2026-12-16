package subjectmap_test

import (
	"testing"

	"github.com/datakaveri/dx-common-go/internal/auth"
	"github.com/datakaveri/dx-common-go/internal/auth/subjectmap"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// A credential that carries several delegation claims keeps every one of
// them, while Kind and Actor still name the one mechanism they always named.
func TestFromUserKeepsEveryDelegationClaim(t *testing.T) {
	for name, tc := range map[string]struct {
		user  auth.DxUser
		kind  identity.Kind
		actor string
	}{
		"delegation token with an agent": {
			auth.DxUser{ID: "holder", DelegatorID: "delegator", AgentSubject: "agent-8"},
			identity.KindAgent, "agent-8",
		},
		"application credential with an agent": {
			auth.DxUser{ID: "owner", AppID: "app-1", AgentSubject: "agent-8", DelegatorID: "delegator"},
			identity.KindApp, "app-1",
		},
		"resolved delegation with every claim": {
			auth.DxUser{ID: "delegator", DelegateeID: "caller", AppID: "app-1", AgentSubject: "agent-8",
				DelegatorID: "did-claim"},
			identity.KindUser, "caller",
		},
		"bare delegation token": {
			auth.DxUser{ID: "holder", DelegatorID: "delegator"},
			identity.KindUser, "delegator",
		},
	} {
		s, ok := subjectmap.FromUser(tc.user)
		d := s.Delegation
		if !ok || d == nil {
			t.Fatalf("%s: no delegation: %+v", name, s)
		}
		if d.Kind != tc.kind || d.Actor != tc.actor {
			t.Errorf("%s: kind %q actor %q, want %q %q", name, d.Kind, d.Actor, tc.kind, tc.actor)
		}
		if d.Delegator != tc.user.DelegatorID || d.Agent != tc.user.AgentSubject || d.Delegatee != tc.user.DelegateeID {
			t.Errorf("%s: delegator %q agent %q delegatee %q, want %q %q %q", name, d.Delegator, d.Agent, d.Delegatee,
				tc.user.DelegatorID, tc.user.AgentSubject, tc.user.DelegateeID)
		}
	}
}

// A delegatee and a delegation token's delegator both become a KindUser
// Actor; the new fields are what tell them apart, also when the ids are equal.
func TestFromUserTellsDelegateeFromDelegator(t *testing.T) {
	delegatee, _ := subjectmap.FromUser(auth.DxUser{ID: "u-1", DelegateeID: "same"})
	delegator, _ := subjectmap.FromUser(auth.DxUser{ID: "u-1", DelegatorID: "same"})
	if delegatee.Delegation.Actor != delegator.Delegation.Actor {
		t.Fatal("test premise: both name the same KindUser Actor")
	}
	if delegatee.Delegation.Delegatee != "same" || delegatee.Delegation.Delegator != "" {
		t.Errorf("resolved delegation: %+v", delegatee.Delegation)
	}
	if delegator.Delegation.Delegator != "same" || delegator.Delegation.Delegatee != "" {
		t.Errorf("delegation token: %+v", delegator.Delegation)
	}
}
