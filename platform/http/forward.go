package httpx

import (
	"fmt"
	"net/http"

	"github.com/datakaveri/dx-common-go/internal/auth/subjectmap"
	dxheaders "github.com/datakaveri/dx-common-go/internal/transport/headers"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// ForwardSubject sets s on req as the subject of an internal HTTP call,
// delegation included: the request's caller passed on as it arrived, for a
// service (or the gateway) calling a neighbour on that caller's behalf.
//
//	caller, _ := identity.From(r.Context())
//	if err := httpx.ForwardSubject(out, caller); err != nil { … }
//
// The headers are exactly what the legacy transport/headers.Project and Apply
// set for the same caller, so the receiving service sees the same caller
// whichever path the sending service is on: the same names and values, each
// overwriting a value req already had, and no other header touched (an edge
// must still strip client-supplied subject headers itself). That includes the
// legacy projection's choices: the agent, grant, application and delegatee
// travel; scope names travel only for an application credential or a
// resolved delegation; a delegation token's delegator, scope entities and
// expiry do not travel. internal/auth/subjectmap/parity compares the two for
// every combination of the legacy caller's fields.
//
// The receiving service believes these headers only from a caller whose
// workload credential it has verified, so attach one as well.
//
// Refused, leaving req unchanged: a subject with no ID, a role or forwarded
// scope containing a comma (both travel comma-joined), and a delegation the
// SDK's resolver could not have produced, such as Kind and Actor set by hand
// without the Agent, Delegator or Delegatee they name, since part of it would
// not travel.
func ForwardSubject(req *http.Request, s identity.Subject) error {
	u, err := subjectmap.ToUser(s)
	if err != nil {
		return fmt.Errorf("httpx: subject: %w", err)
	}
	h, err := dxheaders.Project(u)
	if err != nil {
		return fmt.Errorf("httpx: subject: %w", err)
	}
	dxheaders.Apply(req, h)
	return nil
}
