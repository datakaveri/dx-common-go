package dxaccess

import "testing"

// ── RoleSet ──────────────────────────────────────────────────────────────────

func TestRoleSet_HasAndHasAny(t *testing.T) {
	s := NewRoleSet(RoleConsumer, RoleProvider)
	if !s.Has(RoleConsumer) || s.Has(RoleCosAdmin) {
		t.Fatal("Has wrong")
	}
	if !s.HasAny([]DxRole{RoleCosAdmin, RoleProvider}) {
		t.Fatal("HasAny should match provider")
	}
	if s.HasAny([]DxRole{RoleCosAdmin, RoleOrgAdmin}) {
		t.Fatal("HasAny should not match")
	}
	if NewRoleSet().HasAny([]DxRole{RoleConsumer}) {
		t.Fatal("empty set matches nothing")
	}
}

// Role values are the role names in DX tokens and in the Java services; a
// renamed constant would make every route gated on it refuse real callers.
func TestRoles_TokenValues(t *testing.T) {
	want := map[DxRole]string{
		RoleProvider: "provider", RoleConsumer: "consumer", RoleCosAdmin: "cos_admin",
		RoleOrgAdmin: "org_admin", RoleDelegate: "delegate",
	}
	for role, str := range want {
		if string(role) != str {
			t.Fatalf("role value mismatch: got %q want %q", string(role), str)
		}
	}
}

// ── ScopeSet ─────────────────────────────────────────────────────────────────

func TestScopeSet_WildcardGrantsAll(t *testing.T) {
	s := NewScopeSet(ScopeWildcard)
	if !s.Has(ScopeDataAccess) {
		t.Fatal("wildcard scope set should grant any scope")
	}
	if NewScopeSet(ScopeUserManagement).Has(ScopeDataAccess) {
		t.Fatal("non-wildcard set should not grant unrelated scope")
	}
}

// Scope string values must match the Java dx platform (kebab-case) so they line
// up with token claims; a regression here silently breaks scoped authz.
func TestScopes_JavaParityValues(t *testing.T) {
	want := map[DelegationScope]string{
		ScopeDataAccess: "data-access", ScopeOwnAssetManagement: "own-asset-management",
		ScopeOrgAssetManagement: "org-asset-management", ScopeAssetManagement: "asset-management",
		ScopeOrgUserManagement: "org-user-management", ScopeUserManagement: "user-management",
		ScopeOrgAssetPublish: "org-asset-publish", ScopeAssetPublish: "asset-publish",
		ScopeOrgPublisherManagement: "org-publisher-management", ScopePublisherManagement: "publisher-management",
		ScopeOrgManagement: "org-management", ScopeRoleManagement: "role-management",
		ScopeComputeManagement: "compute-management", ScopeCreditManagement: "credit-management",
	}
	for sc, str := range want {
		if string(sc) != str {
			t.Fatalf("scope value mismatch: got %q want %q", string(sc), str)
		}
	}
	if len(AllSystemScopes) != 14 {
		t.Fatalf("expected 14 system scopes, got %d", len(AllSystemScopes))
	}
}
