// Package amqp is the RabbitMQ implementation of events.Bus.
//
// It is the only package under platform/events permitted to touch a broker
// driver — depguard enforces that, on the same principle as
// platform/database/sql/pgx: the dependency is not hidden, it is made
// locatable. Services depend on events.Bus and never import this for
// publishing.
//
// # Wire format — the decision
//
// The body is the platform Event envelope, with the service's existing domain
// message as its Payload:
//
//	{"id":"…","type":"policy.create","version":1,"occurredAt":"…",
//	 "payload":{"action":"create","policy":{…},"request_id":"…"}}
//
// The alternative was to keep publishing the bare domain body for
// compatibility. That was rejected: the envelope is what carries the id
// consumers deduplicate on and the version they gate on, and a transport that
// strips it would leave every consumer inventing both again — which is the
// state this package exists to end. Consumers accept both shapes during the
// transition; see dx-authz-go's decoder.
//
// The exception is an existing contract: a raw topic (events.Topic.Raw)
// publishes its payload alone, byte for byte what its consumers read today.
// On the consuming side a message is an envelope when it is a JSON object
// with a non-empty "type" and a "payload" — the same structural rule
// dx-authz-go applies — and raw otherwise; a body that is not JSON at all is
// quarantined.
//
// # Delivery guarantees
//
// Publishing is confirmed (see Open). Consuming is at-least-once with a
// bounded attempt count: an event whose handler keeps failing is dead-lettered
// to "<group>.<topic>.dlq" after Config.MaxAttempts, never silently discarded.
// Both halves delegate to messaging/rabbitmq rather than reimplementing —
// Subscribe's doc comment records the two defects that reimplementation cost.
//
// Layer: L3 (adapter).
package amqp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	amqp091 "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"

	"github.com/datakaveri/dx-common-go/internal/logging"
	dxmq "github.com/datakaveri/dx-common-go/internal/messaging/rabbitmq"
	"github.com/datakaveri/dx-common-go/platform/events"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

const (
	// defaultMaxAttempts bounds redeliveries before an event is dead-lettered.
	defaultMaxAttempts = 5
	// closeTimeout bounds how long Close waits for in-flight handlers.
	closeTimeout = 15 * time.Second
)

// Config wires the broker.
type Config struct {
	URL      string `mapstructure:"url"`
	Exchange string `mapstructure:"exchange"`
	// ExchangeName is another name for Exchange, the key several services'
	// configs already use (rabbitmq.exchange_name). Exchange wins when both
	// are set.
	ExchangeName string `mapstructure:"exchange_name"`
	// SkipDeclare leaves the exchange alone: it belongs to someone else (the
	// controlplane's "auditing" exchange), and declaring it with other
	// arguments than its owner's would close the connection. Subscriptions
	// to it check that it exists and never create it; until it does, they
	// retry and Check reports them not ready.
	SkipDeclare bool `mapstructure:"skip_declare"`
	// ExchangeType defaults to "topic". Topic is what allows a consumer to
	// bind a pattern ("policy.*") rather than enumerate every routing key.
	ExchangeType string `mapstructure:"exchange_type"`
	// Prefetch bounds unacknowledged deliveries per consumer. Without it a
	// broker hands one consumer the whole backlog and the rest idle.
	Prefetch int `mapstructure:"prefetch"`
	// MaxAttempts caps redeliveries of a failing event before it is
	// dead-lettered. Defaults to 5. Zero would mean unlimited, which is how a
	// poison event stalls everything behind it, so Open rewrites 0 to the
	// default rather than honouring it.
	MaxAttempts int `mapstructure:"max_attempts"`
}

// Bus is an events.Bus over RabbitMQ.
type Bus struct {
	pub      *dxmq.ReliablePublisher
	cfg      Config
	log      *slog.Logger
	mu       sync.Mutex
	runners  []*dxmq.ConsumerRunner
	closed   bool
	exchange string

	// ctx bounds every consumer's lifetime. Subscribe takes no context (the
	// events.Bus interface does not offer one), so the bus owns it and Close
	// cancels it.
	ctx    context.Context
	cancel context.CancelFunc
}

// Open connects.
//
// Publishing reuses messaging/rabbitmq.ReliablePublisher rather than
// reimplementing: it already has publisher confirms, redial-and-retry and W3C
// trace propagation, all of which the outbox depends on. Confirms in
// particular are load-bearing — the dispatcher marks a row sent when Publish
// returns nil, so nil must mean the broker HAS the message, not "written to a
// socket". That is transitional reuse of a legacy package, and the only reason
// this file does not own its own publisher.
func Open(cfg Config) (*Bus, error) {
	if cfg.Exchange == "" {
		cfg.Exchange = cfg.ExchangeName
	}
	if cfg.ExchangeType == "" {
		cfg.ExchangeType = "topic"
	}
	if cfg.Prefetch <= 0 {
		cfg.Prefetch = 32
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = defaultMaxAttempts
	}
	declare := cfg.Exchange
	if cfg.SkipDeclare {
		declare = "" // the publisher declares only a named exchange
	}
	pub, err := dxmq.NewReliablePublisher(dxmq.PublisherConfig{
		URL:          cfg.URL,
		Exchange:     declare,
		ExchangeType: cfg.ExchangeType,
		Confirms:     true,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Bus{
		pub:      pub,
		cfg:      cfg,
		log:      slog.Default(),
		exchange: cfg.Exchange,
		ctx:      ctx,
		cancel:   cancel,
	}, nil
}

// WithLogger sets the logger used for consumer-side reporting. Without it the
// bus logs to the platform logger that bootstrap installs (App.Logger), which
// is what a service wants: do not call it.
//
// Deprecated: kept so services that pass a *zap.Logger keep compiling; a
// method cannot take both logger types. It takes an optional *slog.Logger once
// no service calls it with zap (roadmap Phase 5).
func (b *Bus) WithLogger(l *zap.Logger) *Bus {
	if l != nil {
		b.log = logging.ToSlog(l)
	}
	return b
}

// Publish sends the envelope with the topic as the routing key, to the
// event's Destination exchange when it names one and the bus's otherwise. A
// Raw event sends its Payload alone.
//
// MessageID carries Event.ID so the broker's own tooling — and any consumer
// reading headers rather than the body — can deduplicate without parsing.
// For a raw event it is the only place the id travels.
func (b *Bus) Publish(ctx context.Context, topic string, e events.Event) error {
	body := []byte(e.Payload)
	if e.Format != events.Raw {
		var err error
		if body, err = json.Marshal(e); err != nil {
			return fmt.Errorf("amqp: encoding %s: %w", topic, err)
		}
	}
	exchange := b.exchange
	switch e.Destination {
	case "":
	case events.Direct:
		exchange = "" // the default exchange routes by queue name
	default:
		exchange = e.Destination
	}
	return b.pub.Publish(ctx, exchange, topic, body, dxmq.PublishOptions{MessageID: e.ID, Type: e.Kind})
}

// Subscribe binds a durable queue for the group and consumes it.
//
// The queue is named "<group>.<topic>" and is DURABLE, so a group that is
// offline still accumulates its messages. One queue per group is what gives
// the semantics events.Bus promises: members of a group share that queue
// (competing consumers), while a distinct group has its own and therefore
// sees every message.
//
// Consuming delegates to messaging/rabbitmq.ConsumerRunner, for the same
// reason Open delegates publishing to ReliablePublisher: the runner already
// owns the dial → declare → consume → ack loop with a reconnect supervisor,
// an attempt cap, and W3C trace continuation. The hand-rolled loop this
// replaced had neither of the first two, and both absences were silent:
//
//   - No reconnect. It ranged over one channel's deliveries, so when that
//     channel closed the goroutine RETURNED and the group stopped consuming
//     for the life of the process. Nothing logged it as fatal, because from
//     the range's point of view the stream simply ended. This is the defect
//     ConsumerRunner was built to fix (ROADMAP P0-5), reintroduced here.
//   - No dead-letter queue. A failing event was requeued once and then
//     ACKNOWLEDGED — silently destroyed, with only a log line. At-least-once
//     delivery was the promise; at-most-twice-then-discard was the behaviour.
//
// DeclareQueueWithDLQ supplies the topology, so an event that exhausts
// MaxAttempts lands in "<group>.<topic>.dlq" via AMQP's native dead-lettering
// and can be inspected and replayed.
func (b *Bus) Subscribe(topic, group string, h events.Handler) error {
	return b.SubscribeWith(events.Subscription{Topic: topic, Group: group}, h)
}

// SubscribeWith is Subscribe with the subscription's options: a named queue
// (an existing one keeps the messages already in it), several binding
// patterns, a source exchange other than the bus's, and broadcast.
//
// A broadcast subscription consumes a private queue instead: not durable,
// exclusive to this connection and deleted by the broker when it closes,
// named by broadcastQueue. It has no dead-letter queue, because the queue
// itself does not outlive the subscriber; a message its handler keeps
// failing is logged and, after MaxAttempts, dropped.
//
// The topology is declared the way Subscribe declares it — a durable queue
// with a dead-letter queue "<queue>.dlq", bound to the exchange once per
// pattern. Declaring an existing queue with different arguments fails with
// the broker's PRECONDITION_FAILED, which the runner logs and retries: check
// an existing queue's arguments before pointing a subscription at it.
func (b *Bus) SubscribeWith(sub events.Subscription, h events.Handler) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return fmt.Errorf("amqp: bus is closed")
	}
	b.mu.Unlock()

	topic, group := sub.Topic, sub.Group
	queue := sub.QueueName()
	if sub.Broadcast {
		// Named once, here: on a reconnect Setup declares the same name again,
		// so the logs and the broker's view keep one name per subscriber.
		queue = broadcastQueue(queue)
	}
	exchange := b.exchange
	if sub.Source != "" {
		exchange = sub.Source
	}
	patterns := sub.Patterns()
	runner := dxmq.NewConsumerRunner(dxmq.ConsumerConfig{
		URL:           b.cfg.URL,
		Queue:         queue,
		ConsumerTag:   group,
		PrefetchCount: b.cfg.Prefetch,
		MaxAttempts:   b.cfg.MaxAttempts,
		Logger:        logging.ToZap(b.log),
		// Setup runs on every (re)connect, so the topology is re-declared
		// after a broker restart that lost it. Declaration is idempotent.
		Setup: func(ch *amqp091.Channel) error {
			if err := b.prepareExchange(ch, exchange); err != nil {
				return err
			}
			if sub.Broadcast {
				return declareBroadcast(ch, exchange, queue, patterns)
			}
			// The exchange is ready (declared or checked) above, so only the
			// queue and its dead-letter pair are declared here.
			if _, err := dxmq.DeclareQueueWithDLQOnExchange(ch, exchange, queue, patterns[0], true); err != nil {
				return err
			}
			for _, p := range patterns[1:] {
				if err := ch.QueueBind(queue, p, exchange, false, nil); err != nil {
					return fmt.Errorf("bind %s to %s with %q: %w", queue, exchange, p, err)
				}
			}
			return nil
		},
	})

	b.mu.Lock()
	b.runners = append(b.runners, runner)
	b.mu.Unlock()

	go runner.Run(b.ctx, b.dispatch(topic, group, h))
	return nil
}

// Check implements the platform's health.Checker: the bus is ready when every
// subscription is consuming. A bus with no subscriptions (publish only) is
// ready. Register it as a readiness probe when the service's routes depend on
// its consumers:
//
//	app.Probe("events", bus)
func (b *Bus) Check(ctx context.Context) error {
	b.mu.Lock()
	runners := append([]*dxmq.ConsumerRunner(nil), b.runners...)
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return fmt.Errorf("amqp: bus is closed")
	}
	for _, r := range runners {
		if err := r.Check(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Connected reports whether the publishing connection to the broker is up.
// Check does not include it (it reports the consumers), so a publish-only
// service can make readiness depend on it explicitly.
func (b *Bus) Connected() bool { return b.pub.IsConnected() }

// ErrExchangeNotFound is CheckExchange's answer when the named exchange does
// not exist on the broker. A service that checks externally owned exchanges at
// startup matches it with errors.Is to fail closed on a missing exchange while
// still degrading on an unreachable broker.
var ErrExchangeNotFound = dxmq.ErrExchangeNotFound

// ErrNotConnected is CheckExchange's answer while the publishing connection is
// not yet up, so a startup exchange check can wait briefly for the initial
// dial without treating it as a missing exchange.
var ErrNotConnected = dxmq.ErrNotConnected

// CheckExchange reports whether exchange exists on the broker, without
// creating it (a passive declare). For startup confirmation or readiness on an
// exchange another system owns. Returns ErrExchangeNotFound when the exchange
// is missing, ErrNotConnected while the publishing connection is down, and nil
// when exchange is empty.
func (b *Bus) CheckExchange(ctx context.Context, exchange string) error {
	return b.pub.CheckExchange(ctx, exchange)
}

// WaitConnected waits until the publishing connection is up, or ctx ends.
//
// Open does not fail when the broker is unreachable: the publisher keeps
// redialling in the background, which is right for a broker restart while
// the service runs but wrong at start-up, where a wrong URL should stop the
// boot with the address named. A caller that wants that calls this after
// Open.
func (b *Bus) WaitConnected(ctx context.Context) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for !b.Connected() {
		select {
		case <-ctx.Done():
			return fmt.Errorf("amqp: broker not reachable: %w", ctx.Err())
		case <-tick.C:
		}
	}
	return nil
}

// prepareExchange makes sure a subscription's exchange exists. The bus's own
// exchange under Config.SkipDeclare is someone else's: it is only checked (a
// passive declare), so a missing one is a logged, retried setup failure, not
// an exchange this service created and nobody publishes to. Any other
// exchange is declared, as it always was.
func (b *Bus) prepareExchange(ch *amqp091.Channel, exchange string) error {
	if b.cfg.SkipDeclare && exchange == b.exchange {
		if err := ch.ExchangeDeclarePassive(exchange, b.cfg.ExchangeType, true, false, false, false, nil); err != nil {
			return fmt.Errorf("exchange %s (owned elsewhere) is not there: %w", exchange, err)
		}
		return nil
	}
	if err := ch.ExchangeDeclare(exchange, b.cfg.ExchangeType, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare exchange %s: %w", exchange, err)
	}
	return nil
}

// declareBroadcast declares a broadcast subscriber's private queue and binds it
// once per pattern, to an exchange prepareExchange has made ready.
func declareBroadcast(ch *amqp091.Channel, exchange, queue string, patterns []string) error {
	// durable=false, autoDelete=true, exclusive=true: the queue lives exactly
	// as long as this connection, which is what makes it this copy's alone.
	if _, err := ch.QueueDeclare(queue, false, true, true, false, nil); err != nil {
		return fmt.Errorf("declare queue %s: %w", queue, err)
	}
	for _, p := range patterns {
		if err := ch.QueueBind(queue, p, exchange, false, nil); err != nil {
			return fmt.Errorf("bind %s to %s with %q: %w", queue, exchange, p, err)
		}
	}
	return nil
}

// broadcastQueue names one subscriber's private queue: base, the host name and
// a random part. The host name tells an operator looking at the broker which
// copy of the service a queue belongs to; the random part keeps apart two
// copies on one host, and a restarted copy from the queue of its previous
// run that the broker has not yet removed. It is the shape the appid
// revocation listener has always used, so operators see the same queue names
// when it moves onto the bus.
func broadcastQueue(base string) string {
	host, _ := os.Hostname()
	return base + "." + host + "." + uuid.NewString()
}

// queueName is the durable queue for a subscription.
//
// One definition, because DLQName derives from it: an operator tool that
// computed the queue name differently from Subscribe would inspect a queue that
// does not exist and report an empty quarantine.
func queueName(topic, group string) string {
	return events.Subscription{Topic: topic, Group: group}.QueueName()
}

// dispatch adapts an events.Handler to the runner's Outcome vocabulary.
func (b *Bus) dispatch(topic, group string, h events.Handler) dxmq.Handler {
	return func(ctx context.Context, d dxmq.Delivery) dxmq.Outcome {
		ctx = dxlog.With(ctx, slog.String("topic", topic), slog.String("group", group))
		e, err := decode(d)
		if err != nil {
			// Unparseable: DEAD-LETTER, do not acknowledge. The previous
			// comment here reasoned that "there is no structured payload to
			// inspect on replay" — but the raw BODY is exactly what is worth
			// keeping, and acknowledging destroyed it (ROADMAP P0-6). Requeue
			// would indeed spin the same bytes forever; the DLQ is the third
			// option that was missing.
			b.log.ErrorContext(ctx, "amqp: undecodable event quarantined", dxlog.Err(err))
			return dxmq.DeadLetter
		}
		// Every line the handler logs under ctx now names the event.
		ctx = dxlog.With(ctx, slog.String("event_id", e.ID))

		switch err := h(ctx, e); {
		case err == nil:
			return dxmq.Ack
		case isQuarantine(err):
			// Business data this consumer cannot read — a version ahead of it,
			// or a payload that will not decode. It must not be retried and it
			// must not be discarded, so it goes to the DLQ with its body
			// intact, where its depth is an alertable signal and an operator
			// can replay it once a compatible reader ships.
			b.log.ErrorContext(ctx, "amqp: event quarantined",
				slog.Int("version", e.Version), dxlog.Err(err))
			return dxmq.DeadLetter
		case isDrop(err):
			// Deliberate, documented noise. This is now the ONLY path that
			// destroys a message, and reaching it requires a handler to say so
			// explicitly with ErrDrop.
			b.log.WarnContext(ctx, "amqp: event dropped by handler", dxlog.Err(err))
			return dxmq.Ack
		default:
			// Transient: requeue. The runner converts this to DeadLetter once
			// MaxAttempts is exhausted, so a poison event reaches the DLQ
			// instead of cycling forever or being discarded.
			b.log.WarnContext(ctx, "amqp: event failed, requeueing", dxlog.Err(err))
			return dxmq.Requeue
		}
	}
}

// decode reads a delivery as an envelope or, when it is not one, as a raw
// message. Structural, like dx-authz-go's decoder: an envelope is a JSON
// object with a non-empty "type" and a "payload"; a producer's flat message
// has neither. A body that is not JSON at all is an error.
func decode(d dxmq.Delivery) (events.Event, error) {
	if !json.Valid(d.Body) {
		return events.Event{}, errors.New("body is not JSON")
	}
	var e events.Event
	if err := json.Unmarshal(d.Body, &e); err == nil && e.Type != "" && len(e.Payload) > 0 {
		e.Kind = d.Type
		return e, nil
	}
	return events.Event{ID: d.MessageId, Type: d.RoutingKey, Format: events.Raw, Kind: d.Type,
		OccurredAt: d.Timestamp, Payload: d.Body}, nil
}

// isDrop reports whether the handler asked for the message to be discarded.
//
// errors.Is, not a hand-rolled unwrap loop: the previous version compared with
// == at each level, which misses any sentinel wrapped by a type implementing
// Is() rather than Unwrap().
func isDrop(err error) bool { return errors.Is(err, events.ErrDrop) }

// isQuarantine reports whether the message must be preserved for inspection
// and replay rather than acknowledged.
func isQuarantine(err error) bool { return errors.Is(err, events.ErrQuarantine) }

// Close stops every consumer and the publisher.
//
// It waits for each runner's in-flight handler to return before closing the
// publisher, so a handler that itself publishes cannot be cut off mid-call.
// The wait is bounded: a handler wedged on a hung dependency must not hold
// shutdown open indefinitely.
func (b *Bus) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	runners := append([]*dxmq.ConsumerRunner(nil), b.runners...)
	b.mu.Unlock()

	// Cancel first, so every runner's Run observes the cancellation and begins
	// unwinding; only then wait for them.
	b.cancel()

	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	for _, r := range runners {
		if err := r.Stop(ctx); err != nil {
			b.log.WarnContext(ctx, "amqp: consumer did not stop before the deadline", dxlog.Err(err))
			break
		}
	}

	b.pub.Close()
	return nil
}
