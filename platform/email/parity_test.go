package email_test

// Parity with the legacy notify/email senders: the same message must reach
// RabbitMQ as the same exchange, routing key, body and properties. Delete
// with notify/email (roadmap Phase 6).

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	dxmq "github.com/datakaveri/dx-common-go/messaging/rabbitmq"
	legacy "github.com/datakaveri/dx-common-go/notify/email"
	"github.com/datakaveri/dx-common-go/platform/email"
	"github.com/datakaveri/dx-common-go/platform/events"
)

// wire is what a message looks like to the broker.
type wire struct {
	exchange, key, body, messageID, kind string
}

// recorder is the legacy publisher interface.
type recorder struct{ got []wire }

func (r *recorder) Publish(_ context.Context, exchange, key string, body []byte, o dxmq.PublishOptions) error {
	r.got = append(r.got, wire{exchange, key, string(body), o.MessageID, o.Type})
	return nil
}

func (r *recorder) PublishJSON(exchange, key string, v any) error {
	b, _ := json.Marshal(v)
	r.got = append(r.got, wire{exchange: exchange, key: key, body: string(b)})
	return nil
}

// busRecorder maps a bus publish to the wire the RabbitMQ bus produces for a
// raw event: Destination "" is the bus's default exchange (here "default"),
// events.Direct the AMQP default exchange "".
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

func TestSendMatchesLegacySender(t *testing.T) {
	for _, cfg := range []email.Config{
		{Enabled: true, Exchange: "notifications", RoutingKey: "email"},
		{Enabled: true, Exchange: "notifications"},
		{Enabled: true},
		{Enabled: true, Queue: "custom-queue"},
	} {
		old := &recorder{}
		legacySender := legacy.NewSender(legacy.Config{Enabled: true, Exchange: cfg.Exchange,
			RoutingKey: cfg.RoutingKey, Queue: cfg.Queue}, old, "dx-user-go", nil)
		if err := legacySender.Send(context.Background(), message()); err != nil {
			t.Fatal(err)
		}
		now := &busRecorder{}
		if err := email.New(cfg, now, "dx-user-go", nil).Send(context.Background(), message()); err != nil {
			t.Fatal(err)
		}
		if len(old.got) != 1 || len(now.got) != 1 || old.got[0] != now.got[0] {
			t.Errorf("config %+v:\n legacy %+v\n    now %+v", cfg, old.got, now.got)
		}
	}
}

func TestSendTemplateMatchesLegacyNotifier(t *testing.T) {
	cfg := email.Config{Enabled: true, TemplateType: email.TemplateTypePath, TemplateStructure: "t.html"}
	req := email.TemplateRequest{ConsumerUserID: "u-1", IsCreated: true, ItemID: "i-1"}

	old := &recorder{}
	n := legacy.NewNotifier(legacy.Config{Enabled: true, TemplateType: cfg.TemplateType,
		TemplateStructure: cfg.TemplateStructure}, old, (*slog.Logger)(nil))
	if err := n.Send(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	now := &busRecorder{}
	if err := email.New(cfg, now, "svc", nil).SendTemplate(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(old.got) != 1 || len(now.got) != 1 || old.got[0] != now.got[0] {
		t.Errorf("legacy %+v\n   now %+v", old.got, now.got)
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
