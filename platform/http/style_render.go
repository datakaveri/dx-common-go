package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"

	"github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/observability/health"
	"github.com/datakaveri/dx-common-go/platform/paging"
)

// App is what a booted application offers its router. *bootstrap.App
// implements it, so
//
//	httpx.NewRouter(httpx.RouterSpec{Base: "/api", App: app}, routes)
//
// gets the readiness checks, the login check and the response style the
// application's stack runs, without naming any of them.
type App interface {
	// HealthChecks is the readiness registry, mounted at /healthz/*.
	HealthChecks() *health.Registry
	// Authenticator verifies callers, or is nil when the stack runs no
	// identity component.
	Authenticator() func(http.Handler) http.Handler
	// ResponseStyle is the stack's API style, or nil for the DX style.
	ResponseStyle() *style.Style
}

// fromApp fills the fields of spec that the service left unset from app.
func (spec RouterSpec) fromApp() RouterSpec {
	if spec.App == nil {
		return spec
	}
	if spec.Health == nil {
		spec.Health = spec.App.HealthChecks()
	}
	if spec.Auth.Authenticate == nil {
		spec.Auth.Authenticate = spec.App.Authenticator()
		if spec.Auth.OptionalAuthenticate == nil {
			if opt, ok := spec.App.(interface {
				OptionalAuthenticator() func(http.Handler) http.Handler
			}); ok {
				spec.Auth.OptionalAuthenticate = opt.OptionalAuthenticator()
			}
		}
	}
	if spec.Style == nil {
		spec.Style = spec.App.ResponseStyle()
	}
	return spec
}

type styleKey struct{}

// withStyle puts the router's response style on every request, for the
// handler adapters and the error writers to read; the same channel the
// ProblemWriter uses, for the same reason (see mapperKey).
func withStyle(s *style.Style) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), styleKey{}, s)))
		})
	}
}

// styleOf returns the request's style when it is not DX; nil means the DX
// shape, which the original writers render unchanged.
func styleOf(r *http.Request) *style.Style {
	s, _ := r.Context().Value(styleKey{}).(*style.Style)
	if s == nil || s.Format == style.DX {
		return nil
	}
	return s
}

// writeStyledResult renders a successful result in a non-DX style. Called
// with the status and body writeResult already worked out; page is set for a
// paginated result, none for a handler that returns no payload.
func writeStyledResult(w http.ResponseWriter, r *http.Request, s *style.Style, status int,
	body any, page *paging.Info, none bool, log *slog.Logger) {
	if none {
		if status == http.StatusOK {
			status = http.StatusNoContent
		}
		if s.Format == style.Plain || status == http.StatusNoContent && len(s.Success.Fields) == 0 {
			w.WriteHeader(status)
			return
		}
	}

	var out any
	switch s.Format {
	case style.Plain:
		out = body
		if page != nil {
			out = map[string]any{"items": body, "pagination": page}
		}
	case style.Envelope:
		m := map[string]any{}
		switch {
		case none:
		case page != nil:
			m[s.Success.Items], m[s.Success.Pagination] = body, page
		case s.Success.Result != "":
			m[s.Success.Result] = body
		default:
			if obj, ok := asObject(body); ok {
				m = obj
			} else {
				m["result"] = body
			}
		}
		// The fixed fields win over a result field of the same name: they
		// are the contract every client checks first.
		maps.Copy(m, s.Success.Fields)
		out = m
	}
	if none && status == http.StatusNoContent {
		status = http.StatusOK // there are fixed fields to send
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(out); err != nil && !IsClientGone(err) {
		log.ErrorContext(r.Context(), "writing response failed", slog.String("error", err.Error()))
	}
}

// asObject returns v's JSON object form, when v encodes to one.
func asObject(v any) (map[string]any, bool) {
	b, err := json.Marshal(v)
	if err != nil || len(bytes.TrimSpace(b)) == 0 || bytes.TrimSpace(b)[0] != '{' {
		return nil, false
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // keep large integers exact
	if dec.Decode(&m) != nil {
		return nil, false
	}
	return m, true
}

// writeStyledProblem renders an error in a non-DX style.
func writeStyledProblem(w http.ResponseWriter, s *style.Style, p Problem) {
	code := p.Code
	if code == "" {
		code = string(errors.CodeForStatus(p.Status))
	}
	switch s.Format {
	case style.Plain:
		// RFC 9457. type "about:blank" says the status is the whole story;
		// code is an extension member a client can branch on.
		body := map[string]any{
			"type":   "about:blank",
			"title":  http.StatusText(p.Status),
			"status": p.Status,
			"detail": p.Detail,
			"code":   code,
		}
		if len(p.Errors) > 0 {
			body["errors"] = p.Errors
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(p.Status)
		_ = json.NewEncoder(w).Encode(body)
	case style.Envelope:
		e := s.Error
		body := maps.Clone(e.Fields)
		if body == nil {
			body = map[string]any{}
		}
		body[e.Code] = code
		body[e.Message] = p.Detail
		if len(p.Errors) > 0 {
			body[e.Details] = p.Errors
		}
		if e.Status != "" {
			body[e.Status] = p.Status
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(p.Status)
		_ = json.NewEncoder(w).Encode(body)
	}
}
