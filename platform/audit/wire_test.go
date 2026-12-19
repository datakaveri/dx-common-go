package audit_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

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

func TestMiddlewareRecordShape(t *testing.T) {
	var got *audit.Record
	h := audit.Middleware(nil, audit.OriginAAA)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := audit.SetAction(r.Context(), "CREATE")
		rec.SetActorFrom(r.Context())
		got = rec
		w.WriteHeader(http.StatusCreated)
	}))
	r := httptest.NewRequest(http.MethodPost, "/auth/v1/user", nil)
	r.Header.Set("User-Agent", "curl/8")
	r.Header.Set("X-Request-ID", reqID)
	r.RemoteAddr = "10.0.0.7:5555"
	ctx := identity.With(r.Context(), identity.Subject{
		ID: userID, Name: "Ada", Issuer: "https://kc.example.org/realms/dx",
		Org: orgID, OrgName: "Org", Roles: []string{"consumer", "provider"},
	})
	ctx = dxlog.With(ctx, slog.String("request_id", reqID))
	h.ServeHTTP(httptest.NewRecorder(), r.WithContext(ctx))

	if got == nil {
		t.Fatal("expected audit record")
	}
	if got.UserID != userID || got.OrgID != orgID || got.RequestID != reqID || got.ActorType != audit.ActorSelf {
		t.Errorf("unexpected record: %+v", got)
	}
	if got.Issuer != "https://kc.example.org/realms/dx" || got.Action != "CREATE" || got.IPAddress != "10.0.0.7" {
		t.Errorf("unexpected record metadata: %+v", got)
	}
}

// The record goes to exchange "auditing" with key "##" as its bare JSON.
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

func TestRecordFromSubjectOnly(t *testing.T) {
	ctx := context.Background()
	if r := audit.NewRecord(ctx, audit.OriginAAA, "/x", "GET", "", "", "nope"); r.UserID != "" || r.RequestID != "" {
		t.Errorf("anonymous record = %+v", r)
	}
}

func TestRecordFromSubjectKeepsIssuer(t *testing.T) {
	ctx := identity.With(context.Background(), identity.Subject{ID: userID, Issuer: "https://kc.example.org/realms/dx"})
	if r := audit.NewRecord(ctx, audit.OriginAAA, "/x", "GET", "", "", ""); r.Issuer != "https://kc.example.org/realms/dx" {
		t.Errorf("issuer %q", r.Issuer)
	}
}
