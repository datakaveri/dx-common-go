package httpx_test

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/observability/log/logtest"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// A handler logs with nothing but its context, and the line still names the
// request and the caller. This is the whole point of putting correlation on the
// context instead of handing handlers a request-scoped logger: no signature in
// a service carries a logger for it, and no handler can forget it.
func TestCorrelation_HandlerLinesCarryRequestAndUser(t *testing.T) {
	log, rec := logtest.New(t)
	prev := slog.Default()
	slog.SetDefault(log) // what bootstrap does with App.Logger
	t.Cleanup(func() { slog.SetDefault(prev) })

	h := httpx.Handle(func(ctx context.Context, _ httpx.None) (map[string]string, error) {
		slog.InfoContext(ctx, "handler working")
		return map[string]string{"ok": "yes"}, nil
	}, httpx.WithURNs(urns))
	r := httpx.NewRouter(
		httpx.RouterSpec{
			Base: "/iudx/v2/acl",
			URNs: urns,
			Auth: httpx.AuthSpec{Authenticate: authAs(identity.Subject{ID: "u-1"})},
		},
		httpx.Routes("/policies", httpx.GET("", h)),
	)

	resp := get(r, "/iudx/v2/acl/policies")
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.Code, resp.Body.String())
	}
	reqID := resp.Header().Get("X-Request-ID")

	for _, msg := range []string{"handler working", "request"} {
		e, ok := rec.Find(msg)
		if !ok {
			t.Fatalf("no %q line; got %v", msg, rec.Lines())
		}
		if e.Str("request_id") == "" || e.Str("request_id") != reqID {
			t.Errorf("%q request_id = %q, want the response's %q", msg, e.Str("request_id"), reqID)
		}
		if e.Str("user_id") != "u-1" {
			t.Errorf("%q user_id = %q, want %q", msg, e.Str("user_id"), "u-1")
		}
	}
	// The request line names request_id once, though both the stack and the
	// context supply it.
	for _, line := range rec.Lines() {
		if n := strings.Count(line, `"request_id"`); n > 1 {
			t.Errorf("request_id written %d times: %s", n, line)
		}
	}
}
