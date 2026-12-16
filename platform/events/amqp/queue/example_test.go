package queue_test

import (
	"context"
	"log/slog"

	"github.com/datakaveri/dx-common-go/platform/events/amqp/queue"
)

// A consumer that owns its queue and its dead-letter pair. It runs until the
// context is cancelled; bootstrap's app.Background is where a service starts
// it, and app.Probe("rabbitmq", c) makes readiness follow it.
func ExampleNewConsumer() {
	const name = "email-notification"
	c := queue.NewConsumer(queue.ConsumerConfig{
		URL:      "amqp://guest:guest@localhost:5672/",
		Queue:    name,
		Tag:      "dx-notification-consumer",
		Prefetch: 10,
		Topology: queue.Topology{
			queue.Exchange(name+".dlx", "direct"),
			queue.Queue(name + ".dlq"),
			queue.Bind(name+".dlq", name, name+".dlx"),
			queue.Queue(name, queue.DeadLetterTo(name+".dlx")),
		},
		Logger: slog.Default(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // stop at once: this example only shows the wiring
	c.Run(ctx, func(_ context.Context, d queue.Delivery) queue.Outcome {
		if attempt, ok := d.Headers["x-dx-attempt"].(int64); ok && attempt > 5 {
			return queue.DeadLetter
		}
		return queue.Ack
	})
}
