package audit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/datakaveri/dx-common-go/platform/events"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// Opener dials an event bus for audit.Open (registered by drivers/amqp).
type Opener func(url, exchange string) (events.Bus, error)

var (
	openerMu sync.RWMutex
	opener   Opener
)

// RegisterOpener installs the event-bus opener used by Open. Driver modules
// (such as github.com/datakaveri/dx-common-go/drivers/amqp) call this in init
// so core platform/audit stays free of broker client dependencies.
func RegisterOpener(fn Opener) {
	openerMu.Lock()
	opener = fn
	openerMu.Unlock()
}

// publishTimeout bounds one publish; records are sent after the request.
const publishTimeout = 5 * time.Second

// Config is the `auditing:` block, with the keys services use today. The
// exchange lives on the controlplane's internal vhost (Java default: exchange
// "auditing", routing key "##", vhost /internal), hence a URL of its own
// rather than the service's broker.
type Config struct {
	Enabled    bool   `mapstructure:"enabled"`
	URL        string `mapstructure:"url"` // AMQP URL including the /internal vhost
	Exchange   string `mapstructure:"exchange"`
	RoutingKey string `mapstructure:"routing_key"`
}

func (c *Config) applyDefaults() {
	if c.Exchange == "" {
		c.Exchange = "auditing"
	}
	if c.RoutingKey == "" {
		c.RoutingKey = "##"
	}
}

// Publisher sends audit records. A nil *Publisher is a no-op, so a service
// wires it unconditionally and lets config decide.
type Publisher struct {
	bus        events.Bus
	own        bool // the publisher opened bus and closes it
	exchange   string
	routingKey string
	log        *slog.Logger
}

// Open connects to cfg.URL and returns a publisher, or nil when cfg is
// disabled. The connection redials in the background, as the legacy
// publisher's did: an audit broker that is down does not stop the service.
// The exchange is not declared; it belongs to the controlplane.
func Open(cfg Config, log *slog.Logger) (*Publisher, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	cfg.applyDefaults()
	openerMu.RLock()
	openFn := opener
	openerMu.RUnlock()
	if openFn == nil {
		return nil, errors.New("audit: no AMQP driver registered; import github.com/datakaveri/dx-common-go/drivers/amqp")
	}
	bus, err := openFn(cfg.URL, cfg.Exchange)
	if err != nil {
		return nil, err
	}
	p := New(bus, cfg, log)
	p.own = true
	return p, nil
}

// New publishes on an existing bus, to cfg's exchange and routing key (with
// the same defaults as Open). Enabled is not consulted: the caller decided.
func New(bus events.Bus, cfg Config, log *slog.Logger) *Publisher {
	cfg.applyDefaults()
	if log == nil {
		log = slog.Default()
	}
	return &Publisher{bus: bus, exchange: cfg.Exchange, routingKey: cfg.RoutingKey, log: log}
}

// Publish sends rec. Failures are logged, not returned: an audit outage must
// not fail the request that is being audited.
func (p *Publisher) Publish(ctx context.Context, rec *Record) {
	if p == nil || rec == nil {
		return
	}
	if err := p.send(ctx, rec); err != nil {
		p.log.WarnContext(ctx, "audit publish failed",
			slog.String("action", rec.Action), slog.String("api", rec.API), dxlog.Err(err))
	}
}

// PublishEvent sends a gateway security event, like Publish.
func (p *Publisher) PublishEvent(ctx context.Context, ev *GatewayEvent) {
	if p == nil || ev == nil {
		return
	}
	if err := p.send(ctx, ev); err != nil {
		p.log.WarnContext(ctx, "gateway event publish failed", slog.String("event", ev.Event), dxlog.Err(err))
	}
}

func (p *Publisher) send(ctx context.Context, v any) error {
	if p.bus == nil {
		return errNoBus
	}
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	return p.bus.Publish(ctx, p.routingKey, events.Event{Type: p.routingKey, Format: events.Raw,
		Destination: p.exchange, Payload: body})
}

// Check reports whether the exchange exists, for readiness. A bus that cannot
// tell (the in-memory one) reports ready.
func (p *Publisher) Check(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if c, ok := p.bus.(interface {
		CheckExchange(context.Context, string) error
	}); ok {
		return c.CheckExchange(ctx, p.exchange)
	}
	return nil
}

// Exchange is the exchange records go to ("" for a nil publisher).
func (p *Publisher) Exchange() string {
	if p == nil {
		return ""
	}
	return p.exchange
}

// Close closes the connection Open made; a publisher made with New leaves its
// bus to the owner.
func (p *Publisher) Close() error {
	if p == nil || !p.own {
		return nil
	}
	return p.bus.Close()
}

// errNoBus guards New(nil, …), which would otherwise panic on first publish.
var errNoBus = errors.New("audit: no event bus")
