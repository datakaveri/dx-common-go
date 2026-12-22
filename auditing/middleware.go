package auditing

import (
	"context"
	"net/http"
	"sync"

	"github.com/google/uuid"

	"github.com/datakaveri/dx-common-go/transport/clientip"

	"github.com/datakaveri/dx-common-go/auth"
	dxmw "github.com/datakaveri/dx-common-go/middleware"
)

// statusesToAudit mirrors the Java AuditingHandler.STATUS_CODES_TO_AUDIT.
var statusesToAudit = map[int]struct{}{
	http.StatusOK:        {},
	http.StatusCreated:   {},
	http.StatusNoContent: {},
}

type ctxKey struct{}

type extraKey struct{}

// extras are the records AddRecord added to the request.
type extras struct {
	mu   sync.Mutex
	recs []*Record
}

// FromCtx returns the request's audit record for handler enrichment
// (set Action, asset fields, Context). Nil when the middleware isn't
// installed — callers may write through the nil-safe setters below.
func FromCtx(ctx context.Context) *Record {
	r, _ := ctx.Value(ctxKey{}).(*Record)
	return r
}

// SetAction marks the request auditable with the given business action.
// No-op when auditing isn't wired (nil record). Mirrors the Java pattern of
// handlers attaching an audit log to the routing context.
//
// It also fills the caller's identity when the record has none. Services mount
// Middleware on the route prefix, which runs BEFORE the authentication
// resolver, so BaseRecord saw no user and every record went out without
// user_id — a NOT NULL column in the audit table, so all were dropped (F22).
// The handler's ctx is past authentication, so the user is there now. An
// identity the middleware did see is never overwritten.
func SetAction(ctx context.Context, action string) *Record {
	r := FromCtx(ctx)
	if r != nil {
		r.Action = action
		if r.UserID == "" {
			if user, ok := auth.UserFromCtx(ctx); ok {
				r.fillIdentity(user)
			}
		}
	}
	return r
}

// AddRecord adds another record to the request, for a side effect of the call
// (e.g. a request it closed). It starts as a copy of the request's record with
// a new id, the given action and no asset or context, and is published with it
// under the same status rule; the request's own record is unchanged. Nil when
// auditing isn't wired.
func AddRecord(ctx context.Context, action string) *Record {
	base := FromCtx(ctx)
	ex, _ := ctx.Value(extraKey{}).(*extras)
	if base == nil || ex == nil {
		return nil
	}
	if base.UserID == "" {
		if user, ok := auth.UserFromCtx(ctx); ok {
			base.fillIdentity(user)
		}
	}
	r := &Record{
		ID: uuid.NewString(), Action: action, LogType: LogTypeUserAction,
		UserID: base.UserID, UserName: base.UserName, Role: base.Role, Issuer: base.Issuer,
		OrgID: base.OrgID, OrgName: base.OrgName, OrgType: base.OrgType, AppID: base.AppID,
		DelegateID: base.DelegateID, ActorType: base.ActorType,
		DelegatorID: base.DelegatorID, DelegatorRole: base.DelegatorRole,
		API: base.API, Method: base.Method, OriginServer: base.OriginServer,
		RequestID: base.RequestID, IPAddress: base.IPAddress, UserAgent: base.UserAgent,
		CreatedAt: base.CreatedAt,
	}
	ex.mu.Lock()
	ex.recs = append(ex.recs, r)
	ex.mu.Unlock()
	return r
}

// toPublish is what the middleware sends once the response is written: the
// request's record when it has an action, then the added ones, all only on an
// audited status.
func toPublish(rec *Record, ex *extras, status int) []*Record {
	if _, ok := statusesToAudit[status]; !ok {
		return nil
	}
	var out []*Record
	if rec.Action != "" {
		out = append(out, rec)
	}
	ex.mu.Lock()
	defer ex.mu.Unlock()
	for _, r := range ex.recs {
		if r.Action != "" {
			out = append(out, r)
		}
	}
	return out
}

// Middleware injects a pre-filled audit Record into the request context and,
// after the response completes with status 200/201/204 AND the handler set an
// Action, publishes it asynchronously, followed by any AddRecord records. Endpoints that never set an Action are
// not audited — auditing is opt-in per endpoint, exactly like the Java
// per-route audit helpers.
//
// pub may be nil (auditing disabled): the middleware then only injects the
// record so handler enrichment code stays unconditional.
func Middleware(pub *Publisher, originServer string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			user, _ := auth.UserFromCtx(req.Context())
			rec := BaseRecord(
				user,
				originServer,
				req.URL.Path,
				req.Method,
				clientIP(req),
				req.UserAgent(),
				dxmw.RequestIDFromCtx(req.Context()),
			)
			ex := &extras{}
			ctx := context.WithValue(context.WithValue(req.Context(), ctxKey{}, rec), extraKey{}, ex)

			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(sw, req.WithContext(ctx))

			if pub == nil {
				return
			}
			recs := toPublish(rec, ex, sw.status)
			if len(recs) == 0 {
				return
			}
			// Fire-and-forget off the request path, in order.
			go func() { //nolint:contextcheck // fire-and-forget audit publish, deliberately detached from the request lifetime
				for _, r := range recs {
					pub.Publish(r)
				}
			}()
		})
	}
}

// statusWriter captures the response status code.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// clientIP derives the caller's address in a way the caller cannot choose.
//
// It used to return RemoteAddr, which chi's RealIP has already rewritten from
// the client-supplied X-Forwarded-For — so this audit field recorded whatever
// address the caller asked it to, in an audit trail whose purpose is
// attribution (ROADMAP P1-4).
func clientIP(req *http.Request) string {
	return clientip.From(req, 0)
}
