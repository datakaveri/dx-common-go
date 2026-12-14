package amqp

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/datakaveri/dx-common-go/dxtest/containers"
	"github.com/datakaveri/dx-common-go/platform/events"
)

type orgMessage struct {
	Action         string `json:"action"`
	OrganisationID string `json:"organisation_id"`
	UserID         string `json:"user_id"`
}

// A raw topic sent to another exchange puts exactly the payload's JSON on the
// wire — what dx-authz-go reads from dx-user-go today — with the event id as
// the AMQP message id. Read with a bare queue, not through the bus, so the
// bytes are checked as a non-SDK consumer would see them.
func TestRawTopicPublishesThePayloadAlone(t *testing.T) {
	url := containers.RabbitMQURL(t)
	bus, err := Open(Config{URL: url, ExchangeName: "contract-default"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	if bus.exchange != "contract-default" {
		t.Fatalf("exchange_name not used: exchange = %q", bus.exchange)
	}
	ctx := context.Background()
	if err := bus.WaitConnected(ctx); err != nil {
		t.Fatal(err)
	}

	ch, closeAdmin, err := bus.adminChannel()
	if err != nil {
		t.Fatal(err)
	}
	defer closeAdmin()
	if err := ch.ExchangeDeclare("contract-authz", "topic", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	q, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.QueueBind(q.Name, "org.member.#", "contract-authz", false, nil); err != nil {
		t.Fatal(err)
	}
	deliveries, err := ch.Consume(q.Name, "", true, true, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	topic := events.NewTopic[orgMessage]("org.member.added").Raw().To("contract-authz")
	msg := orgMessage{Action: "added", OrganisationID: "org-1", UserID: "user-1"}
	if err := topic.Publish(ctx, bus, msg, events.WithID("evt-1")); err != nil {
		t.Fatal(err)
	}
	d := <-deliveries
	want, _ := json.Marshal(msg)
	if string(d.Body) != string(want) {
		t.Errorf("body = %s, want exactly %s", d.Body, want)
	}
	if d.MessageId != "evt-1" || d.RoutingKey != "org.member.added" {
		t.Errorf("message id %q, key %q", d.MessageId, d.RoutingKey)
	}
}

// A subscription with options consumes an existing queue under several
// patterns from another exchange, and reads flat and enveloped messages alike.
func TestSubscribeWithExistingQueueAndBindings(t *testing.T) {
	url := containers.RabbitMQURL(t)
	bus, err := Open(Config{URL: url, Exchange: "contract-own"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })

	var mu sync.Mutex
	var got []string
	topic := events.NewTopic[orgMessage]("org.member").Raw()
	err = topic.Subscribe(bus, "authz", func(_ context.Context, m orgMessage) error {
		mu.Lock()
		got = append(got, m.Action)
		mu.Unlock()
		return nil
	}, events.Queue("contract-authz-org"), events.Bind("org.member.added", "org.member.removed"),
		events.From("contract-src"))
	if err != nil {
		t.Fatal(err)
	}
	waitForQueueName(t, bus, "contract-authz-org")

	ctx := context.Background()
	raw := events.NewTopic[orgMessage]("org.member.added").Raw().To("contract-src")
	env := events.NewTopic[orgMessage]("org.member.removed").To("contract-src")
	other := events.NewTopic[orgMessage]("org.created").Raw().To("contract-src")
	for _, p := range []func() error{
		func() error { return raw.Publish(ctx, bus, orgMessage{Action: "added"}) },
		func() error { return env.Publish(ctx, bus, orgMessage{Action: "removed"}) },
		func() error { return other.Publish(ctx, bus, orgMessage{Action: "unbound"}) },
	} {
		if err := p(); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "both bound messages", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) >= 2
	})
	mu.Lock()
	defer mu.Unlock()
	seen := map[string]bool{}
	for _, a := range got {
		seen[a] = true
	}
	if len(got) != 2 || !seen["added"] || !seen["removed"] {
		t.Errorf("received %v, want added and removed only", got)
	}
}

func waitForQueueName(t *testing.T, bus *Bus, queue string) {
	t.Helper()
	waitFor(t, "queue "+queue, func() bool {
		ch, closeAdmin, err := bus.adminChannel()
		if err != nil {
			return false
		}
		defer closeAdmin()
		_, derr := ch.QueueDeclarePassive(queue, true, false, false, false, nil)
		return derr == nil
	})
}

// events.Direct reaches a queue nobody binds, by its name: the controlplane's
// e-mail queue is read that way.
func TestDirectReachesANamedQueue(t *testing.T) {
	bus, err := Open(Config{URL: containers.RabbitMQURL(t), Exchange: "contract-direct"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	ctx := context.Background()
	if err := bus.WaitConnected(ctx); err != nil {
		t.Fatal(err)
	}
	ch, closeAdmin, err := bus.adminChannel()
	if err != nil {
		t.Fatal(err)
	}
	defer closeAdmin()
	if _, err := ch.QueueDeclare("contract-email-notification", false, true, false, false, nil); err != nil {
		t.Fatal(err)
	}
	deliveries, err := ch.Consume("contract-email-notification", "", true, true, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	topic := events.NewTopic[orgMessage]("contract-email-notification").Raw().To(events.Direct)
	if err := topic.Publish(ctx, bus, orgMessage{Action: "mail"}); err != nil {
		t.Fatal(err)
	}
	if d := <-deliveries; string(d.Body) != `{"action":"mail","organisation_id":"","user_id":""}` {
		t.Errorf("body = %s", d.Body)
	}
}
