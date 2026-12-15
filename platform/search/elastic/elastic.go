// Package elastic is the Elasticsearch search.Engine driver (OpenSearch
// speaks the same API for everything used here).
//
// A service does not import it. The stack's search component opens it from
// configuration (`stack: search: elasticsearch`), and the service sees only
// search.Engine. It is exported so a service in the middle of migrating, or a
// custom profile, can open one directly.
//
// # Index layout
//
// The driver creates an index the first time a document is written to it,
// with one rule for every string field: it is stored as an exact value (so
// Eq, In and Sort work on the field as named) and also as analysed text under
// "<field>.text" (so Query.Text finds words in it). A service never sees the
// ".text" names; the driver adds them. An index created elsewhere with a
// different layout still works for filters on keyword fields, but text search
// then needs the same ".text" sub-fields.
//
// It uses the client subpackage for transport, retries, metrics and tracing,
// so the official Elasticsearch library appears in this package's
// dependencies and in no platform package's API.
//
// # Elasticsearch-only features
//
// search.Query covers words, exact and range filters, sorting and paging. A
// service that needs more (aggregations, geo filters, fuzzy matching, script
// updates, deep paging) uses the subpackages directly and is then tied to
// Elasticsearch, on purpose:
//
//   - client: the connection and the raw request primitive (Do, DoNDJSON);
//   - query: builds Elasticsearch's query language as plain Go values;
//   - repository: runs queries and reads results into the service's types;
//   - mapping: index layouts, aliases and versioned reindexing;
//   - indexing: bulk writes, reindex and syncing an index from a source.
//
// Layer: L3 (driver).
package elastic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/datakaveri/dx-common-go/platform/search"
	esclient "github.com/datakaveri/dx-common-go/platform/search/elastic/client"
)

// Config is the connection configuration. The keys match the older
// database/elasticsearch client, so an existing deployment's settings bind
// unchanged.
type Config struct {
	// Addresses are the node URLs, e.g. ["http://elasticsearch:9200"].
	Addresses []string `mapstructure:"addresses"`
	Username  string   `mapstructure:"username"`
	Password  string   `mapstructure:"password"`
	APIKey    string   `mapstructure:"api_key"`
	// Timeout bounds each request (default 10s).
	Timeout time.Duration `mapstructure:"timeout"`
	// CACertPath is a PEM bundle to trust, for a cluster with a private CA.
	CACertPath string `mapstructure:"ca_cert_path"`
	// IndexPrefix is put in front of every index name, so services sharing a
	// cluster cannot collide ("orders-" + "products").
	IndexPrefix string `mapstructure:"index_prefix"`
}

// Engine implements search.Engine over Elasticsearch.
type Engine struct {
	c      *esclient.Client
	prefix string

	mu      sync.Mutex
	created map[string]bool // indexes known to exist, so creation is tried once
}

var _ search.Engine = (*Engine)(nil)

// Open connects and pings the cluster, so a wrong address fails the boot
// rather than the first search.
func Open(cfg Config) (*Engine, error) {
	c, err := esclient.New(esclient.Config{
		Addresses: cfg.Addresses, Username: cfg.Username, Password: cfg.Password,
		APIKey: cfg.APIKey, Timeout: cfg.Timeout, CACertPath: cfg.CACertPath,
		EnableMetrics: true, EnableTracing: true,
	})
	if err != nil {
		return nil, err
	}
	return &Engine{c: c, prefix: cfg.IndexPrefix, created: map[string]bool{}}, nil
}

// Index implements search.Engine.
func (e *Engine) Index(name string) search.Index {
	return &index{e: e, name: e.prefix + name}
}

// Check implements search.Engine.
func (e *Engine) Check(ctx context.Context) error { return e.c.HealthCheck(ctx) }

// Close implements search.Engine. The HTTP client needs no release.
func (e *Engine) Close() error { return nil }

type index struct {
	e    *Engine
	name string
}

func (ix *index) path(parts ...string) string {
	p := "/" + url.PathEscape(ix.name)
	for _, s := range parts {
		p += "/" + url.PathEscape(s)
	}
	return p
}

// layout is the mapping every driver-created index gets (see the package doc).
var layout = map[string]any{
	"mappings": map[string]any{
		"dynamic_templates": []any{map[string]any{
			"strings": map[string]any{
				"match_mapping_type": "string",
				"mapping": map[string]any{
					"type":         "keyword",
					"ignore_above": 8191,
					"fields":       map[string]any{"text": map[string]any{"type": "text"}},
				},
			},
		}},
	},
}

func (ix *index) ensure(ctx context.Context) error {
	ix.e.mu.Lock()
	known := ix.e.created[ix.name]
	ix.e.mu.Unlock()
	if known {
		return nil
	}
	_, err := ix.e.c.Do(ctx, http.MethodPut, ix.path(), layout)
	if err != nil && !strings.Contains(err.Error(), "resource_already_exists_exception") {
		return fmt.Errorf("search: create index %q: %w", ix.name, err)
	}
	ix.e.mu.Lock()
	ix.e.created[ix.name] = true
	ix.e.mu.Unlock()
	return nil
}

func (ix *index) Put(ctx context.Context, id string, doc any) error {
	if id == "" {
		return fmt.Errorf("search: empty document id")
	}
	if err := ix.ensure(ctx); err != nil {
		return err
	}
	// wait_for: the document is searchable when Put returns, as the port
	// promises, without forcing a refresh of the whole index.
	_, err := ix.e.c.Do(ctx, http.MethodPut, ix.path("_doc", id)+"?refresh=wait_for", doc)
	return err
}

func (ix *index) Get(ctx context.Context, id string, dest any) error {
	raw, err := ix.e.c.Do(ctx, http.MethodGet, ix.path("_doc", id), nil)
	if esclient.IsNotFound(err) {
		return fmt.Errorf("%w: %q", search.ErrNotFound, id)
	}
	if err != nil {
		return err
	}
	var body struct {
		Found  bool            `json:"found"`
		Source json.RawMessage `json:"_source"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return fmt.Errorf("search: decode get response: %w", err)
	}
	if !body.Found {
		return fmt.Errorf("%w: %q", search.ErrNotFound, id)
	}
	return json.Unmarshal(body.Source, dest)
}

func (ix *index) Delete(ctx context.Context, id string) error {
	_, err := ix.e.c.Do(ctx, http.MethodDelete, ix.path("_doc", id)+"?refresh=wait_for", nil)
	if esclient.IsNotFound(err) {
		return nil
	}
	return err
}

func (ix *index) Search(ctx context.Context, q search.Query) (search.Result, error) {
	body, err := Translate(q)
	if err != nil {
		return search.Result{}, err
	}
	raw, err := ix.e.c.Do(ctx, http.MethodPost, ix.path("_search"), body)
	if esclient.IsNotFound(err) {
		return search.Result{}, nil // the index was never written: nothing matches
	}
	if err != nil {
		return search.Result{}, err
	}
	return parse(raw)
}

func parse(raw json.RawMessage) (search.Result, error) {
	var body struct {
		Hits struct {
			Total struct {
				Value int64 `json:"value"`
			} `json:"total"`
			Hits []struct {
				ID     string          `json:"_id"`
				Score  *float64        `json:"_score"`
				Source json.RawMessage `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return search.Result{}, fmt.Errorf("search: decode search response: %w", err)
	}
	out := search.Result{Total: body.Hits.Total.Value, Hits: make([]search.Hit, 0, len(body.Hits.Hits))}
	for _, h := range body.Hits.Hits {
		hit := search.Hit{ID: h.ID, Source: h.Source}
		if h.Score != nil {
			hit.Score = *h.Score
		}
		out.Hits = append(out.Hits, hit)
	}
	return out, nil
}

// Translate renders q as an Elasticsearch search request body. It is exported
// for tests and for debugging a query; services never call it.
func Translate(q search.Query) (map[string]any, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	var must, filter, mustNot []any
	if strings.TrimSpace(q.Text) != "" {
		fields := []string{"*.text"}
		if len(q.TextFields) > 0 {
			fields = fields[:0]
			for _, f := range q.TextFields {
				fields = append(fields, f+".text")
			}
		}
		must = append(must, map[string]any{"multi_match": map[string]any{
			"query": q.Text, "fields": fields, "operator": "or",
		}})
	}
	for _, f := range q.Filters {
		switch f.Op {
		case search.OpEq:
			filter = append(filter, map[string]any{"term": map[string]any{f.Field: f.Value}})
		case search.OpIn:
			filter = append(filter, map[string]any{"terms": map[string]any{f.Field: f.Values}})
		case search.OpRange:
			r := map[string]any{}
			if f.Min != nil {
				r["gte"] = f.Min
			}
			if f.Max != nil {
				r["lte"] = f.Max
			}
			filter = append(filter, map[string]any{"range": map[string]any{f.Field: r}})
		case search.OpExists:
			filter = append(filter, map[string]any{"exists": map[string]any{"field": f.Field}})
		case search.OpMissing:
			mustNot = append(mustNot, map[string]any{"exists": map[string]any{"field": f.Field}})
		default:
			return nil, errors.New("search: unreachable operator") // Validate rejects it
		}
	}
	boolQ := map[string]any{}
	if len(must) > 0 {
		boolQ["must"] = must
	}
	if len(filter) > 0 {
		boolQ["filter"] = filter
	}
	if len(mustNot) > 0 {
		boolQ["must_not"] = mustNot
	}
	query := map[string]any{"match_all": map[string]any{}}
	if len(boolQ) > 0 {
		query = map[string]any{"bool": boolQ}
	}

	body := map[string]any{
		"query":            query,
		"size":             q.PageSize(),
		"from":             q.From,
		"track_total_hits": true,
	}
	if len(q.Sort) > 0 {
		var sort []any
		for _, s := range q.Sort {
			order := "asc"
			if s.Desc {
				order = "desc"
			}
			// unmapped_type: sorting on a field no document has yet must
			// not fail the whole search.
			sort = append(sort, map[string]any{s.Field: map[string]any{
				"order": order, "missing": "_last", "unmapped_type": "keyword",
			}})
		}
		// Relevance breaks ties between equal sort values.
		sort = append(sort, "_score")
		body["sort"] = sort
	}
	return body, nil
}
