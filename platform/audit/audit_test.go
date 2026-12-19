package audit_test

import (
	"context"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/audit"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

func TestSetActorFromIdentitySubjectDistinguishesDelegationKinds(t *testing.T) {
	cases := []struct {
		name         string
		subj         identity.Subject
		wantActor    string
		wantDelegate string
		wantDelegID  string
	}{
		{
			name: "self",
			subj: identity.Subject{ID: userID, Name: "Ada", Issuer: "https://kc.example.org/realms/dx"},
			wantActor: audit.ActorSelf,
		},
		{
			name: "delegation token without resolved did",
			subj: identity.Subject{
				ID: userID, Name: "Ada", Issuer: "https://kc.example.org/realms/dx",
				Delegation: &identity.Delegation{
					Kind:      identity.KindUser,
					Actor:     callerID,
					Delegator: callerID,
				},
			},
			wantActor:   audit.ActorSelf,
			wantDelegID: callerID,
		},
		{
			name: "resolved did delegation",
			subj: identity.Subject{
				ID: userID, Name: "Ada",
				Delegation: &identity.Delegation{
					Kind:      identity.KindUser,
					Actor:     callerID,
					Delegatee: callerID,
				},
			},
			wantActor:    audit.ActorDelegate,
			wantDelegate: callerID,
		},
		{
			name: "hand-built KindUser actor fallback",
			subj: identity.Subject{
				ID: userID, Name: "Ada",
				Delegation: &identity.Delegation{
					Kind:  identity.KindUser,
					Actor: callerID,
				},
			},
			wantActor:    audit.ActorDelegate,
			wantDelegate: callerID,
		},
		{
			name: "app credential",
			subj: identity.Subject{
				ID: userID, Name: "Ada",
				Delegation: &identity.Delegation{
					Kind:  identity.KindApp,
					Actor: "app-1",
				},
			},
			wantActor: audit.ActorApp,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := identity.With(context.Background(), tc.subj)
			rec := audit.NewRecord(ctx, audit.OriginOGCRS, "/download", "GET", "10.0.0.1", "test", reqID)
			if rec.DelegatorID != tc.wantDelegID {
				t.Errorf("NewRecord DelegatorID = %q, want %q", rec.DelegatorID, tc.wantDelegID)
			}
			rec.SetActorFrom(ctx)
			if rec.ActorType != tc.wantActor {
				t.Errorf("ActorType = %q, want %q", rec.ActorType, tc.wantActor)
			}
			if rec.DelegateID != tc.wantDelegate {
				t.Errorf("DelegateID = %q, want %q", rec.DelegateID, tc.wantDelegate)
			}
		})
	}
}
