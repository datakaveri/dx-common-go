package elastic

import (
	"context"

	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/stack"
)

// Elasticsearch is the stack driver for search on Elasticsearch (or
// OpenSearch). Block `elasticsearch:` (addresses, username, password,
// index_prefix, …).
var Elasticsearch = stack.Driver{
	Kind: stack.Search, Name: "elasticsearch", Summary: "Elasticsearch",
	Defaults: map[string]any{"addresses": []string{"http://localhost:9200"}},
	Config:   func() any { return new(Config) },
	Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
		var cfg Config
		if err := env.Config(&cfg); err != nil {
			return nil, err
		}
		if cfg.IndexPrefix == "" {
			cfg.IndexPrefix = env.Service + "-"
		}
		e, err := Open(cfg)
		if err != nil {
			return nil, err
		}
		return &stack.Unit{Value: search.Engine(e), Check: e.Check,
			Close: func(context.Context) error { return e.Close() }}, nil
	},
}
