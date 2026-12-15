// Package dxaccess holds the DX platform's role and delegation-scope names, and
// the sets services check them with.
//
// The names are part of the DX profile, not of the core: they are the strings
// Keycloak puts in DX tokens ("cos_admin", "org-user-management", …) and that
// the Java DX services use, so a service outside DX has no use for them. The
// values must not change: a renamed role or scope would silently fail every
// check against a real token. The tests pin each one.
//
// Routes are gated by role through platform/http (Route.Roles takes the role
// strings), not by middleware from this package:
//
//	{Method: http.MethodDelete, Path: "/items/{id}", Handler: h,
//	    Roles: []string{string(dxaccess.RoleCosAdmin)}}
//
// This package was auth/authorization's names and sets; that path forwards
// here until roadmap Phase 6.
package dxaccess
