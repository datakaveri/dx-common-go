package amqp

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/datakaveri/dx-common-go/dxtest/containers"
	"github.com/datakaveri/dx-common-go/platform/events"
)

// revocation is the shape of the appid revocation message.
type revocation struct {
	AppID string `json:"appId"`
}

// counter collects what one subscriber received.
type counter struct {
	mu  sync.Mutex
	got []string
}

func (c *counter) handle(_ context.Context, r revocation) error {
	c.mu.Lock()
	c.got = append(c.got, r.AppID)
	c.mu.Unlock()
	return nil
}

func (c *counter) received() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.got...)
}

// openCopy stands for one running copy of a service: its own bus (its own
// connection) with one broadcast subscription.
func openCopy(t *testing.T, url string, c *counter) *Bus {
	t.Helper()
	bus, err := Open(Config{URL: url, Exchange: "contract-broadcast"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	topic := events.NewTopic[revocation]("appid.revoked").Raw()
	if err := topic.Subscribe(bus, "gw.appid-revocations", c.handle,
		events.Queue("gw.appid-revocations"), events.Broadcast()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "broadcast consumer", func() bool { return bus.Check(context.Background()) == nil })
	return bus
}

// Every copy receives every message, where members of one group would share
// them; and a message sent while no copy is connected is not kept for later.
func TestBroadcastReachesEveryCopy(t *testing.T) {
	url := containers.RabbitMQURL(t)
	var a, b counter
	busA := openCopy(t, url, &a)
	busB := openCopy(t, url, &b)

	ctx := context.Background()
	topic := events.NewTopic[revocation]("appid.revoked").Raw()
	for _, id := range []string{"app-1", "app-2"} {
		if err := topic.Publish(ctx, busA, revocation{AppID: id}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "both copies, both messages", func() bool {
		return len(a.received()) == 2 && len(b.received()) == 2
	})

	// Both copies go away; their queues go with them, so this message has
	// nowhere to wait and a copy started afterwards does not receive it.
	if err := busA.Close(); err != nil {
		t.Fatal(err)
	}
	if err := busB.Close(); err != nil {
		t.Fatal(err)
	}
	pub, err := Open(Config{URL: url, Exchange: "contract-broadcast"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pub.Close() })
	if err := pub.WaitConnected(ctx); err != nil {
		t.Fatal(err)
	}
	if err := topic.Publish(ctx, pub, revocation{AppID: "while-down"}); err != nil {
		t.Fatal(err)
	}
	var later counter
	openCopy(t, url, &later)
	if err := topic.Publish(ctx, pub, revocation{AppID: "app-3"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the message sent after the copy started", func() bool { return len(later.received()) > 0 })
	time.Sleep(200 * time.Millisecond) // room for a wrongly kept message to arrive too
	if got := later.received(); len(got) != 1 || got[0] != "app-3" {
		t.Errorf("late copy received %v, want [app-3]", got)
	}
}

// The queue name is the subscription's queue, the host and a random part, so
// an operator can tell the copies' queues apart on the broker.
func TestBroadcastQueueName(t *testing.T) {
	host, _ := os.Hostname()
	name := broadcastQueue("gw.appid-revocations")
	rest, ok := strings.CutPrefix(name, "gw.appid-revocations."+host+".")
	if !ok || uuid.Validate(rest) != nil {
		t.Errorf("queue name %q, want gw.appid-revocations.%s.<uuid>", name, host)
	}
	first, second := broadcastQueue("q"), broadcastQueue("q")
	if first == second {
		t.Error("two subscribers got the same queue name")
	}
}

// A broadcast queue belongs to its connection alone and goes when the
// connection does: another connection cannot use it, and after the owner
// disconnects it no longer exists.
func TestBroadcastQueueIsPrivateAndTemporary(t *testing.T) {
	bus, err := Open(Config{URL: containers.RabbitMQURL(t), Exchange: "contract-broadcast-topology"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	owner, closeOwner, err := bus.adminChannel()
	if err != nil {
		t.Fatal(err)
	}
	const queue = "contract-broadcast-topology.copy-1"
	if err := bus.prepareExchange(owner, bus.exchange); err != nil {
		t.Fatal(err)
	}
	if err := declareBroadcast(owner, bus.exchange, queue, []string{"##"}); err != nil {
		t.Fatal(err)
	}

	exists := func() error {
		ch, closeOther, err := bus.adminChannel()
		if err != nil {
			t.Fatal(err)
		}
		defer closeOther()
		_, err = ch.QueueDeclarePassive(queue, false, true, true, false, nil)
		return err
	}
	if err := exists(); err == nil || !strings.Contains(err.Error(), "RESOURCE_LOCKED") {
		t.Errorf("another connection reached the queue: %v, want RESOURCE_LOCKED", err)
	}
	closeOwner()
	waitFor(t, "the queue to go with its connection", func() bool {
		err := exists()
		return err != nil && strings.Contains(err.Error(), "NOT_FOUND")
	})
}

// On a bus whose exchange belongs to someone else (SkipDeclare), a
// subscription waits for the exchange instead of creating it, and never
// redeclares it: the owner's exchange here is not durable, which a declare
// by the subscriber (durable) would refuse with PRECONDITION_FAILED.
func TestSubscribeLeavesAForeignExchangeAlone(t *testing.T) {
	url := containers.RabbitMQURL(t)
	for name, opts := range map[string][]events.SubscribeOption{
		"group":     {events.Queue("contract-foreign-group")},
		"broadcast": {events.Queue("contract-foreign-copy"), events.Broadcast()},
	} {
		t.Run(name, func(t *testing.T) {
			exchange := "contract-foreign-" + name
			bus, err := Open(Config{URL: url, Exchange: exchange, SkipDeclare: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = bus.Close() })
			var c counter
			topic := events.NewTopic[revocation]("##").Raw()
			if err := topic.Subscribe(bus, "contract", c.handle, opts...); err != nil {
				t.Fatal(err)
			}

			admin, closeAdmin, err := bus.adminChannel()
			if err != nil {
				t.Fatal(err)
			}
			defer closeAdmin()
			time.Sleep(time.Second) // the subscription's first setup attempt
			if bus.Check(context.Background()) == nil {
				t.Error("ready although its exchange does not exist")
			}
			check, closeCheck, err := bus.adminChannel()
			if err != nil {
				t.Fatal(err)
			}
			if err := check.ExchangeDeclarePassive(exchange, "topic", false, false, false, false, nil); err == nil {
				t.Error("the subscription created the exchange")
			}
			closeCheck()

			// The owner creates it, with arguments of its own.
			if err := admin.ExchangeDeclare(exchange, "topic", false, false, false, false, nil); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the subscription once the exchange exists", func() bool {
				return bus.Check(context.Background()) == nil
			})
			if err := topic.Publish(context.Background(), bus, revocation{AppID: "app-1"}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the message", func() bool { return len(c.received()) == 1 })
		})
	}
}
