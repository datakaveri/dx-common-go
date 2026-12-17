// Package queue is RabbitMQ for a service that owns its queue: it says what
// to declare, receives each message as it arrived (body, message id, type,
// headers) and decides itself whether to acknowledge, requeue or dead-letter
// it. It can also republish with headers of its own.
//
// Most services consume through events.Bus (platform/events), which owns the
// queue's name, its dead-letter queue, the message envelope and the retry
// count. A service whose queue, dead-letter names and retry bookkeeping are
// already an existing contract cannot hand those over without changing them;
// dx-notification-go is one (its email queue is read by name, and it writes
// its own x-dx-* retry headers). This package gives such a service the
// broker without the driver: no amqp091 type appears in its API, so the
// service itself never imports the driver.
//
// It is a thin layer over the SDK's RabbitMQ runner and publisher, the same
// ones events.Bus uses: the reconnect loop, the readiness check, trace
// propagation and the delivery metrics are theirs, unchanged.
//
// Layer: L3 (adapter).
package queue

import (
	"context"
	"log/slog"
	"math"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/datakaveri/dx-common-go/internal/logging"
	dxmq "github.com/datakaveri/dx-common-go/internal/messaging/rabbitmq"
)

// Broker is the databroker configuration block every DX service reads
// (url, or host/port/username/password/ssl, and the vhosts). It is the
// legacy package's type, unchanged, so the config keys stay the same.
type Broker = dxmq.Broker

// Delivery is one message as it arrived.
//
// It is a copy of the fields a consumer reads; acknowledging is done by
// returning an Outcome, never by the handler, so the driver's delivery (and
// its Ack/Nack methods) stays inside this package.
type Delivery struct {
	Body []byte
	// MessageID is the AMQP message-id property.
	MessageID string
	// Type is the AMQP type property.
	Type string
	// Exchange and RoutingKey are where the message was published.
	Exchange   string
	RoutingKey string
	// Headers are the application headers, values as the broker decoded them
	// (an AMQP long is an int64, a long string a string). Nil when there are
	// none.
	Headers map[string]any
	// Redelivered is the broker's flag: an earlier delivery of this message
	// was not acknowledged.
	Redelivered bool
	Timestamp   time.Time
}

// Outcome is a handler's decision for one delivery.
type Outcome = dxmq.Outcome

const (
	// Ack: the message is done with; the broker forgets it.
	Ack = dxmq.Ack
	// Requeue: the broker keeps the message and delivers it again.
	Requeue = dxmq.Requeue
	// DeadLetter: the broker rejects the message without requeueing; it goes
	// to the queue's dead-letter exchange, if the queue has one.
	DeadLetter = dxmq.DeadLetter
)

// Handler processes one delivery. ctx carries the publisher's trace.
type Handler func(ctx context.Context, d Delivery) Outcome

// Declaration is one step of a Topology.
type Declaration struct {
	kind     string // "exchange", "queue" or "bind"
	name     string // exchange or queue name
	exchange string // bind: the exchange
	typ      string // exchange: its type
	key      string // bind: the routing key
	args     amqp091.Table
}

// Exchange declares a durable exchange of the given type ("direct",
// "topic", "fanout", "headers").
func Exchange(name, kind string) Declaration {
	return Declaration{kind: "exchange", name: name, typ: kind}
}

// QueueOption adds an argument to a declared queue. It is a value, not a
// function over the driver's argument table, so no driver type is part of
// this package's API.
type QueueOption struct {
	key   string
	value any
}

// DeadLetterTo sets the queue's dead-letter exchange
// (x-dead-letter-exchange): a message the consumer dead-letters, or that
// expires, is sent there.
func DeadLetterTo(exchange string) QueueOption {
	return QueueOption{key: "x-dead-letter-exchange", value: exchange}
}

// MessageTTL sets how long a message may wait in the queue (x-message-ttl);
// one that waits longer expires and, with DeadLetterTo, is dead-lettered.
//
// The broker stores the argument with the integer type it was declared with.
// A TTL that fits in 32 bits is sent as a 32-bit integer, the type a
// service's own int32(…) declaration sent before it moved onto this package,
// so the declaration is the same one; a longer TTL is sent as a 64-bit
// integer. A fraction of a millisecond is dropped.
func MessageTTL(d time.Duration) QueueOption {
	ms := d.Milliseconds()
	if ms <= math.MaxInt32 {
		return QueueOption{key: "x-message-ttl", value: int32(ms)}
	}
	return QueueOption{key: "x-message-ttl", value: ms}
}

// Queue declares a durable queue.
func Queue(name string, opts ...QueueOption) Declaration {
	var args amqp091.Table
	if len(opts) > 0 {
		args = amqp091.Table{}
		for _, o := range opts {
			args[o.key] = o.value
		}
	}
	return Declaration{kind: "queue", name: name, args: args}
}

// Bind binds queue to exchange with routing key.
func Bind(queue, key, exchange string) Declaration {
	return Declaration{kind: "bind", name: queue, key: key, exchange: exchange}
}

// Topology is what a consumer declares, in order, every time it connects:
// after a broker restart that lost them, the exchanges, queues and bindings
// come back. Every declaration is idempotent; one whose arguments differ
// from what the broker already has fails, and the consumer retries.
//
// The order is kept as given, so a service moving onto this package declares
// exactly what it declared before, in the same order.
type Topology []Declaration

func (t Topology) declare(ch *amqp091.Channel) error {
	for _, d := range t {
		var err error
		switch d.kind {
		case "exchange":
			err = ch.ExchangeDeclare(d.name, d.typ, true, false, false, false, nil)
		case "queue":
			_, err = ch.QueueDeclare(d.name, true, false, false, false, d.args)
		case "bind":
			err = ch.QueueBind(d.name, d.key, d.exchange, false, nil)
		}
		if err != nil {
			return &declareError{d: d, err: err}
		}
	}
	return nil
}

type declareError struct {
	d   Declaration
	err error
}

func (e *declareError) Error() string {
	if e.d.kind == "bind" {
		return "bind " + e.d.name + " to " + e.d.exchange + " with " + e.d.key + ": " + e.err.Error()
	}
	return "declare " + e.d.kind + " " + e.d.name + ": " + e.err.Error()
}

func (e *declareError) Unwrap() error { return e.err }

// ConsumerConfig configures a Consumer.
type ConsumerConfig struct {
	// URL is the broker, amqp:// or amqps:// (Broker.InternalURL gives it).
	URL string
	// Queue is the queue consumed. It must exist, or be declared by Topology.
	Queue string
	// Tag names this consumer in the broker's management view.
	Tag string
	// Prefetch bounds the unacknowledged messages held at once.
	Prefetch int
	// Topology is declared on every connect, before consuming. Nil declares
	// nothing: the queue was made by hand, and the broker user then needs no
	// "configure" permission.
	Topology Topology
	// Logger receives the connection lifecycle (dropped, reconnecting). Nil:
	// the platform logger.
	Logger *slog.Logger
}

// Consumer consumes one queue, reconnecting on any failure.
type Consumer struct {
	runner *dxmq.ConsumerRunner
}

// NewConsumer prepares a consumer. Nothing is dialled until Run, so a
// service starts whether or not the broker is up.
func NewConsumer(cfg ConsumerConfig) *Consumer {
	rc := dxmq.ConsumerConfig{
		URL:           cfg.URL,
		Queue:         cfg.Queue,
		ConsumerTag:   cfg.Tag,
		PrefetchCount: cfg.Prefetch,
		Setup:         cfg.Topology.declare,
		// MaxAttempts stays 0: the runner never turns a Requeue into a
		// DeadLetter. A service that owns its queue counts its own attempts.
	}
	if cfg.Logger != nil {
		// The runner still logs through zap inside the SDK; nil leaves it on
		// the platform logger, as for every other caller.
		rc.Logger = logging.ToZap(cfg.Logger)
	}
	return &Consumer{runner: dxmq.NewConsumerRunner(rc)}
}

// Run consumes until ctx is cancelled, reconnecting with backoff (1s to 30s)
// whenever the connection or channel drops. Call it once.
func (c *Consumer) Run(ctx context.Context, h Handler) {
	c.runner.Run(ctx, func(ctx context.Context, d dxmq.Delivery) Outcome {
		return h(ctx, fromDriver(d))
	})
}

// Check implements the platform's health.Checker: an error while the queue
// is not being consumed. Register it as a readiness probe when consuming is
// the service's job:
//
//	app.Probe("rabbitmq", consumer)
func (c *Consumer) Check(ctx context.Context) error { return c.runner.Check(ctx) }

// fromDriver copies what a handler reads out of the driver's delivery.
func fromDriver(d amqp091.Delivery) Delivery {
	var headers map[string]any
	if d.Headers != nil {
		headers = map[string]any(d.Headers)
	}
	return Delivery{
		Body: d.Body, MessageID: d.MessageId, Type: d.Type,
		Exchange: d.Exchange, RoutingKey: d.RoutingKey,
		Headers: headers, Redelivered: d.Redelivered, Timestamp: d.Timestamp,
	}
}

// PublisherConfig configures a Publisher.
type PublisherConfig struct {
	// URL is the broker.
	URL string
	// Confirms waits for the broker to confirm each message: Publish then
	// returns nil only once the broker has it.
	Confirms bool
	// Logger receives the connection lifecycle. Nil: the platform logger.
	Logger *slog.Logger
}

// PublishOptions are a message's properties.
type PublishOptions struct {
	// MessageID is the AMQP message-id property.
	MessageID string
	// Type is the AMQP type property.
	Type string
	// Headers are the application headers. A key that collides with a trace
	// header the publisher adds loses to it.
	Headers map[string]any
}

// Publisher publishes to any exchange, reconnecting in the background.
// Safe for concurrent use.
type Publisher struct {
	p *dxmq.ReliablePublisher
}

// NewPublisher dials the broker. A failed first dial is not an error: the
// publisher keeps redialling in the background, so a service starts whether
// or not the broker is up.
func NewPublisher(cfg PublisherConfig) (*Publisher, error) {
	pc := dxmq.PublisherConfig{URL: cfg.URL, Confirms: cfg.Confirms}
	if cfg.Logger != nil {
		pc.Logger = logging.ToZap(cfg.Logger)
	}
	p, err := dxmq.NewReliablePublisher(pc)
	if err != nil {
		return nil, err
	}
	return &Publisher{p: p}, nil
}

// Publish sends body to exchange with routing key ("" is the default
// exchange, which routes by queue name). It retries once on a closed
// channel.
func (p *Publisher) Publish(ctx context.Context, exchange, routingKey string, body []byte, opts PublishOptions) error {
	return p.p.Publish(ctx, exchange, routingKey, body, dxmq.PublishOptions{
		MessageID: opts.MessageID, Type: opts.Type, Headers: opts.Headers,
	})
}

// Check implements the platform's health.Checker: an error while the
// publisher has no connection.
func (p *Publisher) Check(ctx context.Context) error { return p.p.Check(ctx) }

// Close stops the publisher and its reconnect loop.
func (p *Publisher) Close() { p.p.Close() }
