package redis

import (
	"context"
	"fmt"

	"github.com/datakaveri/dx-common-go/platform/cache"
	"github.com/datakaveri/dx-common-go/platform/stack"
)

// Redis is the stack driver for caching on Redis. Block `redis:` (addr,
// password, db, …).
var Redis = stack.Driver{
	Kind: stack.Cache, Name: "redis", Summary: "Redis",
	Defaults: map[string]any{"addr": "localhost:6379", "dial_timeout": "5s"},
	Config:   func() any { return new(Config) },
	Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
		var cfg Config
		if err := env.Config(&cfg); err != nil {
			return nil, err
		}
		st, err := Open(ctx, cfg)
		if err != nil {
			return nil, fmt.Errorf("redis at %s: %w", cfg.Addr, err)
		}
		// Keys are prefixed with the service name, so services sharing
		// one Redis cannot collide.
		return &stack.Unit{Value: cache.New(st, cache.WithPrefix(env.Service)), Check: st.Check,
			Close: func(context.Context) error { return st.Close() }}, nil
	},
}
