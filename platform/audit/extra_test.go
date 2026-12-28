package audit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// TestAddRecordCopiesCallerAndPublishesAfterPrimary verifies that a side-effect
// record copies caller and call metadata with a fresh ID, does not copy or
// mutate the primary record's action/asset/context, and is queued after the
// primary record only on audited 2xx statuses.
func TestAddRecordCopiesCallerAndPublishesAfterPrimary(t *testing.T) {
	const (
		testUser = "11111111-1111-4111-8111-111111111111"
		testOrg  = "22222222-2222-4222-8222-222222222222"
	)
	subj := identity.Subject{
		ID:    testUser,
		Name:  "Admin",
		Roles: []string{"org_admin"},
		Org:   testOrg,
	}

	var main, extra *Record
	var ex *extras

	authMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(identity.With(r.Context(), subj)))
		})
	}

	h := Middleware(nil, OriginAAA)(authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		main = SetAction(r.Context(), "Revoke kyc")
		main.AssetID = "a"
		main.Context = json.RawMessage(`{"x":1}`)

		extra = AddRecord(r.Context(), "UPDATE_COMPUTE_REQUEST")
		extra.Context = json.RawMessage(`{"event":"compute_request.rejected"}`)

		ex, _ = r.Context().Value(extraKey{}).(*extras)
		w.WriteHeader(http.StatusOK)
	})))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/iudx/v2/auth/kyc/revoke", nil))

	if main.Action != "Revoke kyc" || string(main.Context) != `{"x":1}` {
		t.Errorf("main record changed: %+v", main)
	}
	if extra.ID == "" || extra.ID == main.ID || extra.Action != "UPDATE_COMPUTE_REQUEST" ||
		extra.UserID != testUser || extra.OrgID != testOrg || extra.Role != "org_admin" ||
		extra.API != main.API || extra.Method != http.MethodPost || extra.OriginServer != OriginAAA ||
		extra.CreatedAt != main.CreatedAt || extra.AssetID != "" {
		t.Errorf("extra = %+v", extra)
	}
	if got := toPublish(main, ex, http.StatusOK); len(got) != 2 || got[0] != main || got[1] != extra {
		t.Errorf("published %v, want main then extra", got)
	}
	if got := toPublish(main, ex, http.StatusConflict); got != nil {
		t.Errorf("published %v on 409, want nil", got)
	}
	main.Action = ""
	if got := toPublish(main, ex, http.StatusOK); len(got) != 1 || got[0] != extra {
		t.Errorf("published %v, want the extra alone when the call sets no action", got)
	}
}

// TestAddRecordReturnsNilOutsideMiddleware ensures handlers running without
// audit.Middleware can call AddRecord safely without nil-pointer panics.
func TestAddRecordReturnsNilOutsideMiddleware(t *testing.T) {
	if r := AddRecord(httptest.NewRequest(http.MethodGet, "/", nil).Context(), "X"); r != nil {
		t.Errorf("got %+v, want nil", r)
	}
}
