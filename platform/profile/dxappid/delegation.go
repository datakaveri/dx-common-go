package dxappid

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	perrors "github.com/datakaveri/dx-common-go/platform/errors"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	pmiddleware "github.com/datakaveri/dx-common-go/platform/http/middleware"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// User-to-user delegation the Java way — dx-common AuthenticationHandler
// .postAuthentication + GrpcDelegationResolver (F58-r). A caller that
// authenticated (Bearer JWT, or Basic appId:appSecret as the app's owner) and
// sent a `did` header names the delegator it acts for; ResolveDelegation
// answers the delegator's identity with the scopes capped by the delegation,
// and that identity REPLACES the caller's for the rest of the request.

// HeaderDID is the request header naming the delegator (Java
// AuthConstants.HEADER_DID).
const HeaderDID = "did"

// Java GrpcDelegationResolver cache: 1000 entries, 2 minutes after write,
// successes only.
const (
	delegationCacheMax = 1000
	delegationCacheTTL = 2 * time.Minute
)

// ErrNoActiveDelegation is a definitive refusal from ResolveDelegation (any
// success=false answer). Java: DxForbiddenException("No active delegation").
var ErrNoActiveDelegation = errors.New("No active delegation")

// DelegationError carries the refusal's error code (NO_ACTIVE_DELEGATION |
// EXPIRED | DELEGATOR_INACTIVE | INVALID_REQUEST | INTERNAL_ERROR); it
// matches ErrNoActiveDelegation with errors.Is.
type DelegationError struct{ Code string }

func (e *DelegationError) Error() string        { return "No active delegation (" + e.Code + ")" }
func (e *DelegationError) Is(target error) bool { return target == ErrNoActiveDelegation }

type delegationEntry struct {
	subject   identity.Subject
	expiresAt time.Time
}

type delegationCache struct {
	mu      sync.Mutex
	entries map[string]delegationEntry
	now     func() time.Time
}

func (c *delegationCache) get(key string) (identity.Subject, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || !c.now().Before(e.expiresAt) {
		delete(c.entries, key)
		return identity.Subject{}, false
	}
	return cloneSubject(e.subject), true
}

func (c *delegationCache) put(key string, sub identity.Subject) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]delegationEntry)
	}
	now := c.now()
	if len(c.entries) >= delegationCacheMax {
		var oldest string
		for k, e := range c.entries {
			if !now.Before(e.expiresAt) {
				delete(c.entries, k)
				continue
			}
			if oldest == "" || e.expiresAt.Before(c.entries[oldest].expiresAt) {
				oldest = k
			}
		}
		if len(c.entries) >= delegationCacheMax && oldest != "" {
			delete(c.entries, oldest)
		}
	}
	c.entries[key] = delegationEntry{subject: cloneSubject(sub), expiresAt: now.Add(delegationCacheTTL)}
}

func cloneSubject(s identity.Subject) identity.Subject {
	if s.Delegation != nil {
		d := *s.Delegation
		s.Delegation = &d
	}
	return s
}

func callerAppID(caller identity.Subject) string {
	if caller.Delegation == nil {
		return ""
	}
	if caller.Delegation.Kind == identity.KindApp {
		return caller.Delegation.Actor
	}
	return caller.Delegation.App
}

// ResolveDelegator returns the identity the request continues as when caller
// names delegatorSub in `did`: the delegator, with the delegation's capped
// scopes, Delegatee = caller.ID, and the caller's AppID kept (Java keeps the
// app id on the request, Basic + did). Successful answers are cached for
// 2 minutes per delegator:delegatee, as Java does. A refusal is a
// *DelegationError (errors.Is ErrNoActiveDelegation); anything else is a
// transport failure.
func (c *Client) ResolveDelegator(ctx context.Context, delegatorSub string, caller identity.Subject) (identity.Subject, error) {
	key := delegatorSub + ":" + caller.ID
	appID := callerAppID(caller)
	if sub, ok := c.delegations.get(key); ok {
		if sub.Delegation != nil {
			sub.Delegation.App = appID
		}
		return sub, nil
	}
	resp, err := c.ResolveDelegation(ctx, delegatorSub, caller.ID)
	if err != nil {
		return identity.Subject{}, err
	}
	if !resp.GetSuccess() {
		return identity.Subject{}, &DelegationError{Code: resp.GetErrorCode()}
	}
	var scopes []identity.Scope
	if len(resp.GetScopes()) > 0 {
		scopes = make([]identity.Scope, 0, len(resp.GetScopes()))
		for _, s := range resp.GetScopes() {
			scopes = append(scopes, identity.Scope{Name: s})
		}
	}
	delegatee := resp.GetDelegateeSub()
	if delegatee == "" {
		delegatee = caller.ID
	}
	sub := identity.Subject{
		ID:      resp.GetSub(),
		Email:   resp.GetEmail(),
		Name:    resp.GetName(),
		Roles:   resp.GetRoles(),
		Org:     resp.GetOrganisationId(),
		OrgName: resp.GetOrganisationName(),
		Delegation: &identity.Delegation{
			Actor:     delegatee,
			Delegatee: delegatee,
			Kind:      identity.KindUser,
			Scopes:    scopes,
		},
	}
	c.delegations.put(key, sub)
	sub = cloneSubject(sub)
	sub.Delegation.App = appID
	return sub, nil
}

// DelegationMiddleware runs AFTER authentication (JWT and/or Basic app
// credentials): when the authenticated request carries a non-blank `did`
// header it resolves the delegation and replaces the identity.Subject on the
// request context with the delegator's (Java postAuthentication). No identity,
// or no `did`: the request passes untouched. A refusal is 403 "No active
// delegation"; a failed call is 500, as Java's failure handler answers a
// non-Dx error.
func DelegationMiddleware(client *Client) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			did := strings.TrimSpace(r.Header.Get(HeaderDID))
			caller, ok := pmiddleware.SubjectFrom(r)
			if did == "" || !ok || caller.ID == "" {
				next.ServeHTTP(w, r)
				return
			}
			sub, err := client.ResolveDelegator(r.Context(), did, caller)
			if err != nil {
				if errors.Is(err, ErrNoActiveDelegation) {
					httpx.RespondProblem(w, httpx.ToProblem(perrors.Forbidden("No active delegation"), nil))
					return
				}
				httpx.RespondProblem(w, httpx.ToProblem(perrors.Internal("delegation verification unavailable"), nil))
				return
			}
			next.ServeHTTP(w, r.WithContext(identity.With(r.Context(), sub)))
		})
	}
}
