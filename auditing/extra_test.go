package auditing

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datakaveri/dx-common-go/auth"
)

// A side-effect record copies the caller and the call, not the main record's
// action, asset or context, and is published after it on an audited status.
func TestAddRecord(t *testing.T) {
	user := auth.DxUser{ID: f22User, Name: "Admin", Roles: []string{"org_admin"}, OrganisationID: f22Org}
	var main, extra *Record
	var ex *extras
	h := Middleware(nil, OriginAAA)(authenticate(user, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		main = SetAction(r.Context(), "Revoke kyc")
		main.AssetID, main.Context = "a", json.RawMessage(`{"x":1}`)
		extra = AddRecord(r.Context(), "UPDATE_COMPUTE_REQUEST")
		extra.Context = json.RawMessage(`{"event":"compute_request.rejected"}`)
		ex, _ = r.Context().Value(extraKey{}).(*extras)
		w.WriteHeader(http.StatusOK)
	})))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/iudx/v2/auth/kyc/revoke", nil))

	if main.Action != "Revoke kyc" || string(main.Context) != `{"x":1}` {
		t.Errorf("main record changed: %+v", main)
	}
	if extra.ID == "" || extra.ID == main.ID || extra.Action != "UPDATE_COMPUTE_REQUEST" ||
		extra.UserID != f22User || extra.OrgID != f22Org || extra.Role != "org_admin" ||
		extra.API != main.API || extra.Method != "POST" || extra.OriginServer != OriginAAA ||
		extra.CreatedAt != main.CreatedAt || extra.AssetID != "" {
		t.Errorf("extra = %+v", extra)
	}
	if got := toPublish(main, ex, http.StatusOK); len(got) != 2 || got[0] != main || got[1] != extra {
		t.Errorf("published %v, want main then extra", got)
	}
	if got := toPublish(main, ex, http.StatusConflict); got != nil {
		t.Errorf("published %v on 409", got)
	}
	main.Action = ""
	if got := toPublish(main, ex, http.StatusOK); len(got) != 1 || got[0] != extra {
		t.Errorf("published %v, want the extra alone when the call sets no action", got)
	}
}

func TestAddRecordWithoutMiddleware(t *testing.T) {
	if r := AddRecord(httptest.NewRequest("GET", "/", nil).Context(), "X"); r != nil {
		t.Errorf("got %+v, want nil", r)
	}
}
