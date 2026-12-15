package authorization

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/go-chi/chi/v5"

	"github.com/datakaveri/dx-common-go/auth"
	dxerrors "github.com/datakaveri/dx-common-go/errors"
)

// ForRoles returns a middleware that allows a request only when the authenticated
// user holds at least one of the given roles. It must be placed after the JWT
// middleware which populates the DxUser in context.
//
// Deprecated: gate the route with platform/http's Route.Roles, which the
// router checks against the authenticated subject. No service calls this
// function; it is removed in roadmap Phase 6.
func ForRoles(roles ...DxRole) func(http.Handler) http.Handler {
	required := NewRoleSet(roles...)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := auth.UserFromCtx(r.Context())
			if !ok {
				dxerrors.WriteError(w, dxerrors.NewUnauthorized("no authenticated user in context"))
				return
			}

			userRoles := make([]DxRole, 0, len(user.Roles))
			for _, s := range user.Roles {
				userRoles = append(userRoles, DxRole(s))
			}

			if !required.HasAny(userRoles) {
				dxerrors.WriteError(w, dxerrors.NewForbidden("insufficient role: one of "+rolesToString(roles)+" required"))
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// ForScope returns a middleware that allows a request only when the
// authenticated user's delegation scopes contain scope for the entity
// identified by the URL parameter entityIDParam (a chi route parameter name).
//
// A wildcard scope ("*") always grants access.
//
// Deprecated: no service calls this function, and the platform has no
// per-entity scope middleware; a handler that needs one checks the subject's
// scopes itself. It is removed in roadmap Phase 6.
func ForScope(scope DelegationScope, entityIDParam string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := auth.UserFromCtx(r.Context())
			if !ok {
				dxerrors.WriteError(w, dxerrors.NewUnauthorized("no authenticated user in context"))
				return
			}

			entityID := chi.URLParam(r, entityIDParam)

			for _, entry := range user.Scopes {
				if entry.EntityID == entityID || entry.EntityID == "*" {
					if DelegationScope(entry.Scope) == scope || DelegationScope(entry.Scope) == ScopeWildcard {
						next.ServeHTTP(w, r)
						return
					}
				}
			}

			dxerrors.WriteError(w, dxerrors.NewForbidden("delegation scope "+string(scope)+" not granted for this entity"))
		})
	}
}

// ForRolesGin is the gin equivalent of ForRoles.
//
// Deprecated: gin leaves the SDK in roadmap Phase 6; see ForRoles.
func ForRolesGin(roles ...DxRole) gin.HandlerFunc {
	required := NewRoleSet(roles...)
	return func(c *gin.Context) {
		user, ok := auth.UserFromCtx(c.Request.Context())
		if !ok {
			dxerrors.WriteGinError(c, dxerrors.NewUnauthorized("no authenticated user in context"))
			return
		}

		userRoles := make([]DxRole, 0, len(user.Roles))
		for _, s := range user.Roles {
			userRoles = append(userRoles, DxRole(s))
		}

		if !required.HasAny(userRoles) {
			dxerrors.WriteGinError(c, dxerrors.NewForbidden("insufficient role: one of "+rolesToString(roles)+" required"))
			return
		}

		c.Next()
	}
}

// ForScopeGin is the gin equivalent of ForScope. entityIDParam is a gin route
// parameter name (registered as :entityIDParam in the route path).
//
// Deprecated: gin leaves the SDK in roadmap Phase 6; see ForScope.
func ForScopeGin(scope DelegationScope, entityIDParam string) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := auth.UserFromCtx(c.Request.Context())
		if !ok {
			dxerrors.WriteGinError(c, dxerrors.NewUnauthorized("no authenticated user in context"))
			return
		}

		entityID := c.Param(entityIDParam)

		for _, entry := range user.Scopes {
			if entry.EntityID == entityID || entry.EntityID == "*" {
				if DelegationScope(entry.Scope) == scope || DelegationScope(entry.Scope) == ScopeWildcard {
					c.Next()
					return
				}
			}
		}

		dxerrors.WriteGinError(c, dxerrors.NewForbidden("delegation scope "+string(scope)+" not granted for this entity"))
	}
}

// rolesToString is a helper for human-readable error messages.
func rolesToString(roles []DxRole) string {
	out := ""
	for i, r := range roles {
		if i > 0 {
			out += ", "
		}
		out += string(r)
	}
	return out
}
