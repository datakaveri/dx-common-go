package dxappid

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	perrors "github.com/datakaveri/dx-common-go/platform/errors"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// Middleware returns middleware that authenticates machine clients sending
// `Authorization: Basic base64(appId:appSecret)` via the controlplane's
// VerifyAppId gRPC and publishes the resolved identity.Subject onto the
// request context. Requests without a Basic header fall through to next
// untouched (typically the JWT middleware), so the two schemes compose.
func Middleware(client *Client) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			appID, secret, ok := basicCredentials(r)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}

			sub, err := client.VerifyAppId(r.Context(), appID, secret)
			if err != nil {
				var verr *VerificationError
				if errors.As(err, &verr) {
					httpx.RespondProblem(w, httpx.ToProblem(perrors.Unauthorized("app credentials rejected: "+verr.Code), nil))
					return
				}
				httpx.RespondProblem(w, httpx.ToProblem(perrors.Internal("app credential verification unavailable"), nil))
				return
			}

			next.ServeHTTP(w, r.WithContext(identity.With(r.Context(), sub)))
		})
	}
}

// basicCredentials extracts appId/appSecret from a Basic Authorization header.
func basicCredentials(r *http.Request) (string, string, bool) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", "", false
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "basic") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(parts[1]))
	if err != nil {
		return "", "", false
	}
	id, secret, found := strings.Cut(string(decoded), ":")
	if !found || id == "" || secret == "" {
		return "", "", false
	}
	return id, secret, true
}
