package amqp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/datakaveri/dx-common-go/platform/audit"
	"github.com/datakaveri/dx-common-go/platform/events"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/stack"
)

func init() {
	// Register this driver as the opener for platform/audit.Open so core
	// platform/audit stays free of amqp091-go while services importing
	// drivers/amqp keep calling audit.Open unchanged.
	audit.RegisterOpener(func(brokerURL, exchange string) (events.Bus, error) {
		return Open(Config{URL: brokerURL, Exchange: exchange, SkipDeclare: true})
	})
}

// RabbitMQ is the stack driver for the event bus on RabbitMQ. Block
// `rabbitmq:` (url, exchange, …); url is required, and the exchange defaults
// to the service name.
var RabbitMQ = stack.Driver{
	Kind: stack.Events, Name: "rabbitmq", Summary: "RabbitMQ",
	Config: func() any { return new(driverConfig) },
	Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
		var rc driverConfig
		if err := env.Config(&rc); err != nil {
			return nil, err
		}
		cfg := rc.Config
		if cfg.Exchange == "" && cfg.ExchangeName == "" {
			cfg.Exchange = env.Service
		}
		bus, err := Open(cfg) //nolint:contextcheck // Open takes no context; WaitConnected below uses ctx
		if err != nil {
			return nil, fmt.Errorf("rabbitmq: %w", redactURL(err, cfg.URL))
		}
		// The publisher redials in the background instead of failing, so
		// wait for the first connection: a wrong URL must fail the boot.
		waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := bus.WaitConnected(waitCtx); err != nil {
			if !env.Optional {
				_ = bus.Close()
				return nil, fmt.Errorf("rabbitmq at %s: %w", hostOf(cfg.URL), err)
			}
			env.Logger.WarnContext(ctx, "rabbitmq not reachable yet — connecting in the background",
				slog.String("host", hostOf(cfg.URL)), dxlog.Err(err))
		}
		check := func(ctx context.Context) error {
			if !bus.Connected() {
				return errors.New("rabbitmq: not connected")
			}
			return bus.Check(ctx)
		}
		return &stack.Unit{Value: events.Bus(bus), Check: check,
			Close: func(context.Context) error { return bus.Close() }}, nil
	},
}

type driverConfig struct {
	Config `mapstructure:",squash"`
}

func (c driverConfig) Validate() error {
	if strings.TrimSpace(c.URL) == "" {
		return errors.New("url is required (set rabbitmq.url, or RABBITMQ_URL)")
	}
	return nil
}

// hostOf is the host:port of an amqp URL, for an error message.
func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return "the configured url"
}

// redactURL keeps a broker password out of a boot error.
func redactURL(err error, rawURL string) error {
	if i := strings.Index(rawURL, "@"); i > 0 {
		if j := strings.Index(rawURL, "://"); j > 0 && j < i {
			return errors.New(strings.ReplaceAll(err.Error(), rawURL[j+3:i], "***"))
		}
	}
	return err
}
