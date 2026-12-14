// Package elasticdriver is the stack's Elasticsearch search driver.
//
// It lives apart from package profile so that only services that import it
// link the Elasticsearch client (about 17 MB of binary). Add it to a
// profile, then turn it on in config.yaml:
//
//	Profile: profile.DX().With(elasticdriver.Elasticsearch)
//
//	# config.yaml
//	stack:
//	  search: elasticsearch
package elasticdriver

import (
	"context"

	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/search/elastic"
	"github.com/datakaveri/dx-common-go/platform/stack"
)

// Elasticsearch is search on Elasticsearch (or OpenSearch). Block
// `elasticsearch:` (addresses, username, password, index_prefix, …).
var Elasticsearch = stack.Driver{
	Kind: stack.Search, Name: "elasticsearch", Summary: "Elasticsearch",
	Defaults: map[string]any{"addresses": []string{"http://localhost:9200"}},
	Config:   func() any { return new(elastic.Config) },
	Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
		var cfg elastic.Config
		if err := env.Config(&cfg); err != nil {
			return nil, err
		}
		if cfg.IndexPrefix == "" {
			cfg.IndexPrefix = env.Service + "-"
		}
		e, err := elastic.Open(cfg)
		if err != nil {
			return nil, err
		}
		return &stack.Unit{Value: search.Engine(e), Check: e.Check,
			Close: func(context.Context) error { return e.Close() }}, nil
	},
}
