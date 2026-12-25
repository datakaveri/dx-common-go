package dxappid

// RevocationConsumer drops a revoked application credential from this
// process's caches as soon as the revocation is published: the Go side of
// Java's AppIdRevocationConsumer (dx-common). Without it a revoked app keeps
// working until its cache entries expire. The gateway feeds it the
// VerifyAppId cache (Client.Invalidate); a dataplane its item-access cache.

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/drivers/amqp"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// RevocationConfig wires the consumer. The keys are the ones services'
// configs already use under app_id_revocation.
type RevocationConfig struct {
	// URL is the AMQP URL of the vhost the revocation is published on (Java:
	// the internal vhost), not the service's own bus. Empty disables the
	// consumer.
	URL string `mapstructure:"url"`
	// Exchange is Java's appIdRevokeExchange. Empty: "revoked-appid".
	Exchange string `mapstructure:"exchange"`
}

// defaultExchange is the exchange Java publishes revocations to.
const defaultExchange = "revoked-appid"

// revocationKey is the routing key Java publishes with, and the key the
// consumer binds. It is Java's literal key, not a wildcard: a topic-exchange
// wildcard is a whole word "#".
const revocationKey = "##"

// Invalidator is a cache to clear (*Client is one).
type Invalidator interface{ Invalidate(appID string) }

// RevocationConsumer listens for revocations.
type RevocationConsumer struct {
	inv []Invalidator
	log *slog.Logger
	// queuePrefix names this process's private queue, e.g.
	// "gateway.appid-revocations.".
	queuePrefix string
}

// revocation is Java's message: {"appId": "..."}.
type revocation struct {
	AppID string `json:"appId"`
}

// NewRevocationConsumer builds the consumer; every invalidator is told about
// each revoked app. A nil log logs to slog.Default.
func NewRevocationConsumer(queuePrefix string, log *slog.Logger, inv ...Invalidator) *RevocationConsumer {
	if log == nil {
		log = slog.Default()
	}
	return &RevocationConsumer{inv: inv, log: log, queuePrefix: queuePrefix}
}

// Run consumes until ctx is cancelled. When cfg.URL is empty, it logs a single
// disabled warning and blocks until ctx is cancelled so services supervising
// Run via bootstrap.App.Background do not trigger an early-return restart loop.
//
// It opens a bus of its own on cfg.URL, because revocations are published
// on another vhost than the service's events. Every copy of the service
// needs every revocation (each holds its own cache), so the subscription is
// a broadcast: a private queue per copy, "<queuePrefix><host>.<uuid>", which
// the broker deletes when the copy disconnects. One shared queue would hand
// each message to one copy only, leaving the others with the revoked app
// cached. The exchange is Java's and is never declared here, only checked
// (SkipDeclare): a missing one is a logged, retried setup failure, not a
// broker object this service created.
func (c *RevocationConsumer) Run(ctx context.Context, cfg RevocationConfig) {
	if cfg.URL == "" {
		c.log.WarnContext(ctx, "appId revocation consumer disabled; a revoked app stays valid until its cache entry expires")
		<-ctx.Done()
		return
	}
	exchange := cfg.Exchange
	if exchange == "" {
		exchange = defaultExchange
	}
	//nolint:contextcheck // Open takes no context: the bus owns its consumers' lifetime until Close
	bus, err := amqp.Open(amqp.Config{URL: cfg.URL, Exchange: exchange, SkipDeclare: true})
	if err != nil {
		c.log.ErrorContext(ctx, "appId revocation consumer not started", dxlog.Err(err))
		return
	}
	defer func() {
		//nolint:contextcheck // Close takes no context: it bounds its own wait for in-flight handlers
		if err := bus.Close(); err != nil {
			c.log.WarnContext(ctx, "appId revocation consumer did not close cleanly", dxlog.Err(err))
		}
	}()

	// The queue name and consumer tag keep the legacy listener's shape: the
	// prefix without its trailing dot names the subscriber, and the bus adds
	// ".<host>.<uuid>" to it.
	name := strings.TrimSuffix(c.queuePrefix, ".")
	topic := events.NewTopic[revocation](revocationKey).Raw()
	if err := topic.Subscribe(bus, name, c.handle, events.Queue(name), events.Broadcast()); err != nil {
		c.log.ErrorContext(ctx, "appId revocation consumer not started", dxlog.Err(err))
		return
	}
	<-ctx.Done()
}

// handle clears every cache of the revoked app. A message without an appId is
// dropped with a warning, as Java's handler does; one that is not the JSON
// object Java sends never reaches here (the bus drops it, logged).
func (c *RevocationConsumer) handle(ctx context.Context, r revocation) error {
	if strings.TrimSpace(r.AppID) == "" {
		return fmt.Errorf("appId revocation message without appId: %w", events.ErrDrop)
	}
	c.log.InfoContext(ctx, "revoking cached app credential", slog.String("app_id", r.AppID))
	for _, inv := range c.inv {
		inv.Invalidate(r.AppID)
	}
	return nil
}
