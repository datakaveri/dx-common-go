package email_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/email"
	"github.com/datakaveri/dx-common-go/platform/events"
)

type wire struct {
	exchange, key, body, messageID, kind string
}

type busRecorder struct{ got []wire }

func (b *busRecorder) Publish(_ context.Context, topic string, e events.Event) error {
	ex := "default"
	switch e.Destination {
	case "":
	case events.Direct:
		ex = ""
	default:
		ex = e.Destination
	}
	if e.Format != events.Raw {
		panic("email must publish raw")
	}
	b.got = append(b.got, wire{ex, topic, string(e.Payload), e.ID, e.Kind})
	return nil
}
func (*busRecorder) Subscribe(string, string, events.Handler) error { return nil }
func (*busRecorder) Close() error                                   { return nil }

func message() email.Message {
	return email.Message{
		EventID: "e-1", EmailType: "user.account.created", Source: "dx-user-go",
		OccurredAt: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC), ActorID: "a",
		RecipientIDs: []string{"u-1"}, Entity: &email.Entity{Type: "user", ID: "u-1"},
		Variables: map[string]string{"name": "Ada"},
	}
}

func TestSendWireRouting(t *testing.T) {
	cases := []struct {
		cfg          email.Config
		wantExchange string
		wantKey      string
	}{
		{email.Config{Enabled: true, Exchange: "notifications", RoutingKey: "email"}, "notifications", "email"},
		{email.Config{Enabled: true, Exchange: "notifications"}, "notifications", "user.account.created"},
		{email.Config{Enabled: true}, "", email.DefaultQueue},
		{email.Config{Enabled: true, Queue: "custom-queue"}, "", "custom-queue"},
	}
	for _, tc := range cases {
		rec := &busRecorder{}
		if err := email.New(tc.cfg, rec, "dx-user-go", nil).Send(context.Background(), message()); err != nil {
			t.Fatal(err)
		}
		if len(rec.got) != 1 {
			t.Fatalf("config %+v: sent %d messages, want 1", tc.cfg, len(rec.got))
		}
		got := rec.got[0]
		if got.exchange != tc.wantExchange || got.key != tc.wantKey || got.messageID != "e-1" || got.kind != "user.account.created" {
			t.Errorf("config %+v: got %+v, want exchange=%q key=%q", tc.cfg, got, tc.wantExchange, tc.wantKey)
		}
		var decoded email.Message
		if err := json.Unmarshal([]byte(got.body), &decoded); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if decoded.SchemaVersion != email.SchemaVersion || decoded.EventID != "e-1" {
			t.Errorf("decoded = %+v", decoded)
		}
	}
}

func TestSendTemplateWire(t *testing.T) {
	cfg := email.Config{Enabled: true, TemplateType: email.TemplateTypePath, TemplateStructure: "t.html"}
	req := email.TemplateRequest{ConsumerUserID: "u-1", IsCreated: true, ItemID: "i-1"}
	rec := &busRecorder{}
	if err := email.New(cfg, rec, "svc", nil).SendTemplate(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 1 {
		t.Fatalf("sent %d messages, want 1", len(rec.got))
	}
	if rec.got[0].exchange != "" || rec.got[0].key != email.DefaultQueue {
		t.Errorf("got %+v", rec.got[0])
	}
}

func TestDisabledOrNoBusSendsNothing(t *testing.T) {
	rec := &busRecorder{}
	if err := email.New(email.Config{}, rec, "s", nil).Send(context.Background(), message()); err != nil {
		t.Fatal(err)
	}
	if err := email.New(email.Config{Enabled: true}, nil, "s", nil).Send(context.Background(), message()); err != nil {
		t.Fatal(err)
	}
	var nilSender *email.Sender
	if nilSender.Enabled() || len(rec.got) != 0 {
		t.Error("a disabled sender sent")
	}
}

func TestInvalidMessageIsRefused(t *testing.T) {
	m := message()
	m.EmailType = "Not A Type"
	if err := email.New(email.Config{Enabled: true}, &busRecorder{}, "s", nil).Send(context.Background(), m); err == nil {
		t.Fatal("invalid emailType accepted")
	}
}
