package audit_test

// Parity with the legacy auditing package: the same request produces the same
// record. Delete with auditing (roadmap Phase 6).

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	legacy "github.com/datakaveri/dx-common-go/auditing"
	legacyauth "github.com/datakaveri/dx-common-go/auth"
	legacymw "github.com/datakaveri/dx-common-go/middleware"
	"github.com/datakaveri/dx-common-go/platform/audit"
	"github.com/datakaveri/dx-common-go/platform/events"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

const (
	userID   = "6f1c2a8e-1111-4a5b-9c3d-000000000001"
	orgID    = "6f1c2a8e-2222-4a5b-9c3d-000000000002"
	callerID = "6f1c2a8e-3333-4a5b-9c3d-000000000003"
	reqID    = "6f1c2a8e-4444-4a5b-9c3d-000000000004"
)

// normal drops the fields that differ by construction (random id, clock).
func normal(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "id")
	delete(m, "created_at")
	return m
}

func TestMiddlewareRecordMatchesLegacy(t *testing.T) {
	users := map[string]legacyauth.DxUser{
		"self": {ID: userID, Name: "Ada", Issuer: "https://kc.example.org/realms/dx", Roles: []string{"consumer", "provider"},
			OrganisationID: orgID, OrganisationName: "Org"},
		"delegation token": {ID: userID, Name: "Ada", Roles: []string{"consumer"}, DelegatorID: callerID},
		"did delegation":   {ID: userID, Name: "Ada", Roles: []string{"org_admin"}, DelegateeID: callerID},
		"app credential":   {ID: userID, Name: "Ada", Roles: []string{"consumer"}, AppID: "app-1"},
		"not uuids":        {ID: "user", OrganisationID: "org", DelegatorID: "x"},
	}
	for name, user := range users {
		t.Run(name, func(t *testing.T) {
			var oldRec, newRec any
			handler := func(record func(ctx context.Context) any) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					record(r.Context())
					w.WriteHeader(http.StatusCreated)
				})
			}
			req := func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/auth/v1/user", nil)
				r.Header.Set("User-Agent", "curl/8")
				r.Header.Set("X-Request-ID", reqID)
				r.RemoteAddr = "10.0.0.7:5555"
				ctx := legacyauth.WithUser(r.Context(), user)
				ctx = dxlog.With(ctx, slog.String("request_id", reqID))
				return r.WithContext(ctx)
			}

			legacyChain := legacymw.RequestID()(legacy.Middleware(nil, legacy.OriginAAA)(handler(func(ctx context.Context) any {
				rec := legacy.SetAction(ctx, "CREATE")
				rec.SetActor(user)
				oldRec = rec
				return nil
			})))
			legacyChain.ServeHTTP(httptest.NewRecorder(), req())

			audit.Middleware(nil, audit.OriginAAA)(handler(func(ctx context.Context) any {
				rec := audit.SetAction(ctx, "CREATE")
				rec.SetActorFrom(ctx)
				newRec = rec
				return nil
			})).ServeHTTP(httptest.NewRecorder(), req())

			o, n := normal(t, oldRec), normal(t, newRec)
			if len(o) == 0 || len(o) != len(n) {
				t.Fatalf("legacy %v\n   new %v", o, n)
			}
			for k, v := range o {
				if n[k] != v {
					t.Errorf("%s: legacy %v, new %v", k, v, n[k])
				}
			}
		})
	}
}

// wire records what the RabbitMQ bus would send for a raw event.
type wire struct {
	topic string
	e     events.Event
}

type busRecorder struct{ got []wire }

func (b *busRecorder) Publish(_ context.Context, topic string, e events.Event) error {
	b.got = append(b.got, wire{topic, e})
	return nil
}
func (*busRecorder) Subscribe(string, string, events.Handler) error { return nil }
func (*busRecorder) Close() error                                   { return nil }

// The record goes to exchange "auditing" with key "##" as its bare JSON — the
// legacy publisher's PublishJSON("auditing", "##", rec).
func TestPublishWire(t *testing.T) {
	bus := &busRecorder{}
	p := audit.New(bus, audit.Config{}, nil)
	rec := &audit.Record{ID: "r", Action: "CREATE", Amount: "1.50"}
	p.Publish(context.Background(), rec)
	p.PublishEvent(context.Background(), audit.NewGatewayEvent(audit.EventAuthFailed))

	if len(bus.got) != 2 {
		t.Fatalf("published %d", len(bus.got))
	}
	want, _ := json.Marshal(rec)
	w := bus.got[0]
	if w.topic != "##" || w.e.Destination != "auditing" || w.e.Format != events.Raw || string(w.e.Payload) != string(want) || w.e.ID != "" {
		t.Errorf("record went out as %+v", w)
	}
	if p.Exchange() != "auditing" {
		t.Errorf("exchange %q", p.Exchange())
	}
	var nilPub *audit.Publisher
	nilPub.Publish(context.Background(), rec) // no panic
	if err := nilPub.Close(); err != nil {
		t.Fatal(err)
	}
}

// Without a resolver identity the platform Subject is read.
func TestRecordFromSubjectOnly(t *testing.T) {
	ctx := context.Background()
	if r := audit.NewRecord(ctx, audit.OriginAAA, "/x", "GET", "", "", "nope"); r.UserID != "" || r.RequestID != "" {
		t.Errorf("anonymous record = %+v", r)
	}
}

// SetAsset fills the same asset fields from the same catalogue item, including
// the type mapping and the rule that a malformed id leaves the field alone.
func TestSetAssetMatchesLegacy(t *testing.T) {
	items := []map[string]any{
		{"name": "Crops", "shortDescription": "short", "type": []any{"iudx:Resource", "adex:AiModel"},
			"accessPolicy": "RESTRICTED", "organizationId": orgID, "organization": "Org",
			"organizationType": "Public", "ownerUserId": userID, "ownerUserName": "Ada"},
		{"type": "Apps", "organizationId": "not-a-uuid", "ownerUserId": nil, "name": 5},
		{"type": []string{"iudx:AI-Model"}},
		{},
	}
	for i, item := range items {
		oldRec := &legacy.Record{AssetID: "x", AssetType: "adex:DataBank"}
		newRec := &audit.Record{AssetID: "x", AssetType: "adex:DataBank"}
		oldRec.SetAsset(item)
		newRec.SetAsset(item)
		o, n := normal(t, oldRec), normal(t, newRec)
		if len(o) != len(n) {
			t.Fatalf("item %d: legacy %v\n   new %v", i, o, n)
		}
		for k, v := range o {
			if n[k] != v {
				t.Errorf("item %d: %s: legacy %v, new %v", i, k, v, n[k])
			}
		}
	}
}

// A caller known only as a platform Subject (no resolver identity) still puts
// its token's issuer on the record.
func TestRecordFromSubjectKeepsIssuer(t *testing.T) {
	ctx := identity.With(context.Background(), identity.Subject{ID: userID, Issuer: "https://kc.example.org/realms/dx"})
	if r := audit.NewRecord(ctx, audit.OriginAAA, "/x", "GET", "", "", ""); r.Issuer != "https://kc.example.org/realms/dx" {
		t.Errorf("issuer %q", r.Issuer)
	}
}
