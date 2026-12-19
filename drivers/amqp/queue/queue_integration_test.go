package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"os"
)

// handWritten is the topology a consumer that owns its queue declared with
// the driver before this package (dx-notification-go's, verbatim): a direct
// dead-letter exchange, its queue bound with the queue's name, and the queue
// pointing at the exchange.
func handWritten(ch *amqp091.Channel, queue string) error {
	dlx, dlq := queue+".dlx", queue+".dlq"
	if err := ch.ExchangeDeclare(dlx, "direct", true, false, false, false, nil); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(dlq, true, false, false, false, nil); err != nil {
		return err
	}
	if err := ch.QueueBind(dlq, queue, dlx, false, nil); err != nil {
		return err
	}
	_, err := ch.QueueDeclare(queue, true, false, false, false, amqp091.Table{"x-dead-letter-exchange": dlx})
	return err
}

func sameAsHandWritten(queue string) Topology {
	return Topology{
		Exchange(queue+".dlx", "direct"),
		Queue(queue + ".dlq"),
		Bind(queue+".dlq", queue, queue+".dlx"),
		Queue(queue, DeadLetterTo(queue+".dlx")),
	}
}

func dial(t *testing.T, url string) *amqp091.Channel {
	t.Helper()
	conn, err := amqp091.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

// The broker refuses to redeclare an exchange or queue with any other type,
// durability or argument (PRECONDITION_FAILED, closing the channel). So
// declaring one topology over the other, both ways round, proves they are the
// same on the broker.
func TestTopologyDeclaresWhatTheDriverCallsDid(t *testing.T) {
	url := os.Getenv("DX_TEST_RABBITMQ_URL"); if url == "" { t.Skip("set DX_TEST_RABBITMQ_URL to run live RabbitMQ integration tests") }
	for _, order := range []string{"hand-written first", "topology first"} {
		t.Run(order, func(t *testing.T) {
			name := "parity-" + map[string]string{"hand-written first": "a", "topology first": "b"}[order]
			ch := dial(t, url)
			first, second := func() error { return handWritten(ch, name) }, func() error { return sameAsHandWritten(name).declare(ch) }
			if order == "topology first" {
				first, second = second, first
			}
			if err := first(); err != nil {
				t.Fatal(err)
			}
			if err := second(); err != nil {
				t.Fatalf("redeclare refused, so the topologies differ: %v", err)
			}
		})
	}

	// And the check has teeth: a different argument is refused.
	ch := dial(t, url)
	if err := handWritten(ch, "parity-c"); err != nil {
		t.Fatal(err)
	}
	other := Topology{Queue("parity-c", DeadLetterTo("elsewhere"))}
	var amqpErr *amqp091.Error
	if err := other.declare(ch); !errors.As(err, &amqpErr) || amqpErr.Code != amqp091.PreconditionFailed {
		t.Fatalf("a different dead-letter exchange was accepted: %v", err)
	}
}

// dx-authz-go declared its queue with a dead-letter exchange and a 24-hour
// message TTL as an int32. The same queue through this package must be the
// same queue to the broker, both ways round, and a different TTL refused.
func TestMessageTTLDeclaresWhatTheDriverCallDid(t *testing.T) {
	url := os.Getenv("DX_TEST_RABBITMQ_URL"); if url == "" { t.Skip("set DX_TEST_RABBITMQ_URL to run live RabbitMQ integration tests") }
	handWritten := func(ch *amqp091.Channel, name string) error {
		_, err := ch.QueueDeclare(name, true, false, false, false, amqp091.Table{
			"x-dead-letter-exchange": "authz.dlx",
			"x-message-ttl":          int32(86400000),
		})
		return err
	}
	topology := func(name string) Topology {
		return Topology{Queue(name, DeadLetterTo("authz.dlx"), MessageTTL(24*time.Hour))}
	}
	for _, order := range []string{"hand-written first", "topology first"} {
		t.Run(order, func(t *testing.T) {
			name := "ttl-" + map[string]string{"hand-written first": "a", "topology first": "b"}[order]
			ch := dial(t, url)
			first, second := func() error { return handWritten(ch, name) }, func() error { return topology(name).declare(ch) }
			if order == "topology first" {
				first, second = second, first
			}
			if err := first(); err != nil {
				t.Fatal(err)
			}
			if err := second(); err != nil {
				t.Fatalf("redeclare refused, so the queues differ: %v", err)
			}
		})
	}

	ch := dial(t, url)
	if err := handWritten(ch, "ttl-c"); err != nil {
		t.Fatal(err)
	}
	other := Topology{Queue("ttl-c", DeadLetterTo("authz.dlx"), MessageTTL(time.Hour))}
	var amqpErr *amqp091.Error
	if err := other.declare(ch); !errors.As(err, &amqpErr) || amqpErr.Code != amqp091.PreconditionFailed {
		t.Fatalf("a different message TTL was accepted: %v", err)
	}
}

// A message published with headers reaches the handler with the same
// properties and header types; Requeue brings it back marked redelivered, and
// DeadLetter sends it through the dead-letter exchange to the DLQ.
func TestConsumerRoundTrip(t *testing.T) {
	url := os.Getenv("DX_TEST_RABBITMQ_URL"); if url == "" { t.Skip("set DX_TEST_RABBITMQ_URL to run live RabbitMQ integration tests") }
	const q = "roundtrip"
	cons := NewConsumer(ConsumerConfig{URL: url, Queue: q, Tag: "test", Prefetch: 1, Topology: sameAsHandWritten(q)})

	got := make(chan Delivery, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cons.Run(ctx, func(_ context.Context, d Delivery) Outcome {
		got <- d
		if !d.Redelivered {
			return Requeue
		}
		return DeadLetter
	})
	waitReady(t, cons)

	pub, err := NewPublisher(PublisherConfig{URL: url, Confirms: true})
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	err = pub.Publish(ctx, "", q, []byte(`{"n":1}`), PublishOptions{
		MessageID: "m-1", Type: "org.join_request.decided",
		Headers: map[string]any{"x-dx-attempt": int64(2), "x-dx-delivered": "a@b.in"},
	})
	if err != nil {
		t.Fatal(err)
	}

	first, second := next(t, got), next(t, got)
	for _, d := range []Delivery{first, second} {
		if string(d.Body) != `{"n":1}` || d.MessageID != "m-1" || d.Type != "org.join_request.decided" || d.RoutingKey != q {
			t.Fatalf("delivery = %+v", d)
		}
		if v, ok := d.Headers["x-dx-attempt"].(int64); !ok || v != 2 {
			t.Fatalf("x-dx-attempt = %T %v, want int64 2", d.Headers["x-dx-attempt"], d.Headers["x-dx-attempt"])
		}
		if d.Headers["x-dx-delivered"] != "a@b.in" {
			t.Fatalf("x-dx-delivered = %v", d.Headers["x-dx-delivered"])
		}
	}
	if first.Redelivered || !second.Redelivered {
		t.Fatalf("redelivered flags = %v, %v; want false then true", first.Redelivered, second.Redelivered)
	}

	// The dead-lettered message is in the DLQ, with the broker's x-death
	// record naming the queue it came from.
	ch := dial(t, url)
	var dl amqp091.Delivery
	deadline := time.Now().Add(10 * time.Second)
	for {
		m, ok, err := ch.Get(q+".dlq", true)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			dl = m
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing reached the DLQ")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if string(dl.Body) != `{"n":1}` || dl.MessageId != "m-1" {
		t.Fatalf("DLQ message = %q %q", dl.Body, dl.MessageId)
	}
	if _, ok := dl.Headers["x-death"]; !ok {
		t.Fatalf("no x-death header: %v", dl.Headers)
	}
}

// With no Topology nothing is declared: consuming a queue that does not
// exist fails, the consumer reports not ready, and the queue is not created.
func TestNilTopologyNeedsAnExistingQueue(t *testing.T) {
	url := os.Getenv("DX_TEST_RABBITMQ_URL"); if url == "" { t.Skip("set DX_TEST_RABBITMQ_URL to run live RabbitMQ integration tests") }
	cons := NewConsumer(ConsumerConfig{URL: url, Queue: "never-declared", Tag: "test"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cons.Run(ctx, func(context.Context, Delivery) Outcome { return Ack })
	time.Sleep(time.Second)
	if err := cons.Check(ctx); err == nil {
		t.Fatal("consumer reports ready on a queue that does not exist")
	}
	ch := dial(t, url)
	if _, err := ch.QueueDeclarePassive("never-declared", true, false, false, false, nil); err == nil {
		t.Fatal("the queue was created")
	}
}

func waitReady(t *testing.T, c *Consumer) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for c.Check(context.Background()) != nil {
		if time.Now().After(deadline) {
			t.Fatal("consumer never became ready")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func next(t *testing.T, ch <-chan Delivery) Delivery {
	t.Helper()
	select {
	case d := <-ch:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("no delivery")
		return Delivery{}
	}
}
