// Package audit records user activity and gateway security events in the
// formats the platform's audit consumers persist.
//
// A Record is one row of user_activity_audit_log (the Java controlplane's
// AuditMessageConsumer and dx-audit-go read it); a GatewayEvent is one row of
// gateway_access_log. Both travel byte for byte as they did from the legacy
// auditing package: raw JSON on the "auditing" exchange (routing key "##",
// vhost /internal by default), which the SDK does not declare because the
// controlplane owns it.
//
//	pub, err := audit.Open(app.Cfg.Auditing, app.Logger)   // nil when disabled
//	router.Use(audit.Middleware(pub, audit.OriginAAA))
//	…
//	audit.SetAction(ctx, "CREATE_USER")   // in the handler; published on 2xx
//
// Layer: L2 (edge). Depends on platform/events.
package audit

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	iauth "github.com/datakaveri/dx-common-go/internal/auth"
	"github.com/datakaveri/dx-common-go/internal/transport/clientip"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// caller is what a record needs to know about who made the request.
type caller struct {
	id, name, issuer         string
	org, orgName             string
	roles                    []string
	delegatorID, delegateeID string
	appID                    string
}

// callerFrom reads the caller from ctx. The platform's HTTP stack puts both
// the platform Subject and the identity the resolver produced on the context;
// the latter is read first because it alone distinguishes a resolved `did`
// delegation (DelegateeID) from a delegation token (DelegatorID), and the
// record must say which, exactly as before.
func callerFrom(ctx context.Context) (caller, bool) {
	if u, ok := iauth.UserFromCtx(ctx); ok {
		return caller{id: u.ID, name: u.Name, issuer: u.Issuer, org: u.OrganisationID, orgName: u.OrganisationName,
			roles: u.Roles, delegatorID: u.DelegatorID, delegateeID: u.DelegateeID, appID: u.AppID}, true
	}
	s, ok := identity.From(ctx)
	if !ok {
		return caller{}, false
	}
	c := caller{id: s.ID, name: s.Name, issuer: s.Issuer, org: s.Org, orgName: s.OrgName, roles: s.Roles}
	if d := s.Delegation; d != nil {
		c.delegatorID = d.Delegator
		c.delegateeID = d.Delegatee
		switch d.Kind {
		case identity.KindUser:
			// Hand-built test subjects that only set KindUser + Actor without
			// populating Delegator or Delegatee still map to a resolved delegatee.
			if c.delegateeID == "" && c.delegatorID == "" {
				c.delegateeID = d.Actor
			}
			c.appID = d.App
		case identity.KindApp:
			c.appID = d.Actor
		}
	}
	return c, true
}

// NewRecord pre-fills a record from the request's caller and technical
// fields, the way the Java AuditLogHelper.createBaseAudit does. The handler
// sets the action and asset fields later.
func NewRecord(ctx context.Context, originServer, api, method, ip, userAgent, requestID string) *Record {
	r := &Record{
		ID:           uuid.NewString(),
		API:          api,
		Method:       method,
		OriginServer: originServer,
		LogType:      LogTypeUserAction,
		IPAddress:    ip,
		UserAgent:    userAgent,
		CreatedAt:    time.Now().UTC().Format(createdAtLayout),
	}
	if c, ok := callerFrom(ctx); ok {
		r.fillIdentity(c)
	}
	if _, err := uuid.Parse(requestID); err == nil {
		r.RequestID = requestID
	}
	return r
}

// fillIdentity copies the caller into the record. UUID-typed columns get
// only well-formed UUIDs: the consumer parses them and would reject the row.
func (r *Record) fillIdentity(c caller) {
	r.UserName = c.name
	r.Issuer = c.issuer
	r.Role = EffectiveRole(c.roles)
	if _, err := uuid.Parse(c.id); err == nil {
		r.UserID = c.id
	}
	if _, err := uuid.Parse(c.org); err == nil {
		r.OrgID = c.org
		r.OrgName = c.orgName
	}
	if _, err := uuid.Parse(c.delegatorID); err == nil {
		r.DelegatorID = c.delegatorID
	}
}

// SetActorFrom fills delegate_id and actor_type from the request's caller, the
// Java auditing/v2 way: a resolved `did` delegation is DELEGATE (delegate_id
// the original caller), an application credential APP, anything else SELF.
// The legacy v1 delegator_id and delegator_role are cleared. Safe on nil.
func (r *Record) SetActorFrom(ctx context.Context) {
	if r == nil {
		return
	}
	c, _ := callerFrom(ctx)
	r.DelegatorID, r.DelegatorRole, r.DelegateID = "", "", ""
	switch {
	case c.delegateeID != "":
		r.ActorType = ActorDelegate
		if _, err := uuid.Parse(c.delegateeID); err == nil {
			r.DelegateID = c.delegateeID
		}
	case c.appID != "":
		r.ActorType = ActorApp
	default:
		r.ActorType = ActorSelf
	}
}

type ctxKey struct{}

// FromCtx returns the request's record, or nil outside Middleware.
func FromCtx(ctx context.Context) *Record {
	r, _ := ctx.Value(ctxKey{}).(*Record)
	return r
}

// SetAction names what the request did, which is what makes Middleware
// publish the record. It fills the caller's identity if the record has none
// yet (the caller was resolved after the record was made). Returns the
// record, or nil outside Middleware.
func SetAction(ctx context.Context, action string) *Record {
	r := FromCtx(ctx)
	if r != nil {
		r.Action = action
		if r.UserID == "" {
			if c, ok := callerFrom(ctx); ok {
				r.fillIdentity(c)
			}
		}
	}
	return r
}

// statusesToAudit: a record is published only for a successful request.
var statusesToAudit = map[int]struct{}{
	http.StatusOK:        {},
	http.StatusCreated:   {},
	http.StatusNoContent: {},
}

// Middleware puts a record on every request's context and publishes it when
// the handler named an action (SetAction) and the response is 200, 201 or
// 204. Publishing happens after the response, detached from the request, so
// a slow broker never slows a request down. A nil pub records nothing.
func Middleware(pub *Publisher, originServer string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			requestID := ""
			if v, ok := dxlog.Lookup(ctx, "request_id"); ok {
				requestID = v.String()
			}
			rec := NewRecord(ctx, originServer, req.URL.Path, req.Method, clientip.From(req, 0),
				req.UserAgent(), requestID)
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(sw, req.WithContext(context.WithValue(ctx, ctxKey{}, rec)))
			if pub == nil || rec.Action == "" {
				return
			}
			if _, ok := statusesToAudit[sw.status]; !ok {
				return
			}
			go pub.Publish(context.WithoutCancel(ctx), rec)
		})
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the real writer (flush, deadlines).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
