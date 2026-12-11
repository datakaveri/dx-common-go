// Package search is the platform's full-text and filtered search over JSON
// documents.
//
// Services depend on this package, never on a search engine. Whether the
// documents live in Elasticsearch or in memory during a test is decided by
// configuration (`stack: search: elasticsearch`), not by the code that queries
// them:
//
//	products := app.Search().Index("products")
//	_ = products.Put(ctx, p.ID, p)
//	res, err := products.Search(ctx, search.Query{
//		Text:    "red shoes",
//		Filters: []search.Filter{search.Eq("in_stock", true), search.Between("price", 10, 50)},
//		Sort:    []search.Sort{search.Desc("price")},
//		Size:    20,
//	})
//	items, err := search.Decode[Product](res)
//
// The Query type covers what most services need: words to match, exact and
// range filters, sorting and paging. A query that needs more than that is a
// sign the service is using engine-specific features, which this package does
// not hide; that code keeps using the engine's own client until it has a home
// here.
//
// Layer: L1 (port). Standard library only.
package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrNotFound reports that no document has the id.
var ErrNotFound = errors.New("search: document not found")

// Engine is a search backend: a set of named indexes.
type Engine interface {
	// Index returns the index with this name. It does not create anything;
	// the backend creates the index on first write if it does not exist.
	Index(name string) Index
	// Check reports whether the backend is reachable; it backs readiness.
	Check(ctx context.Context) error
	// Close releases the engine's resources.
	Close() error
}

// Index holds documents of one kind, each under an id.
type Index interface {
	// Put stores doc (any value that encodes to a JSON object) under id,
	// replacing any earlier version. It is searchable once Put returns.
	Put(ctx context.Context, id string, doc any) error
	// Get decodes the document into dest, or returns ErrNotFound.
	Get(ctx context.Context, id string, dest any) error
	// Delete removes the document. Deleting an absent id is not an error.
	Delete(ctx context.Context, id string) error
	// Search runs q and returns one page of matches.
	Search(ctx context.Context, q Query) (Result, error)
}

// Query selects and orders documents. The zero Query matches everything.
type Query struct {
	// Text is free text matched against the document's text fields (or only
	// against TextFields, when set). Documents matching more words rank
	// higher. Empty means no text condition.
	Text       string
	TextFields []string
	// Filters must ALL hold for a document to match. They do not affect
	// ranking.
	Filters []Filter
	// Sort orders the results. Empty means by relevance when Text is set,
	// and unspecified otherwise.
	Sort []Sort
	// Size is the page size (default 10, at most 1000). From skips that many
	// matches, for paging.
	Size int
	From int
}

// Op is a filter operator.
type Op string

// Filter operators.
const (
	OpEq      Op = "eq"      // field equals Value
	OpIn      Op = "in"      // field equals one of Values
	OpRange   Op = "range"   // Min <= field <= Max; a nil bound is open
	OpExists  Op = "exists"  // field is present and not null
	OpMissing Op = "missing" // field is absent or null
)

// Filter is one condition on a field. Build it with Eq, In, Between, AtLeast,
// AtMost, Exists or Missing. Field names use dots for nested objects
// ("address.city").
type Filter struct {
	Field    string
	Op       Op
	Value    any
	Values   []any
	Min, Max any
}

// Eq matches documents whose field equals v exactly.
func Eq(field string, v any) Filter { return Filter{Field: field, Op: OpEq, Value: v} }

// In matches documents whose field equals any of vs.
func In(field string, vs ...any) Filter { return Filter{Field: field, Op: OpIn, Values: vs} }

// Between matches min <= field <= max (numbers, or RFC 3339 time strings).
func Between(field string, minV, maxV any) Filter {
	return Filter{Field: field, Op: OpRange, Min: minV, Max: maxV}
}

// AtLeast matches field >= v.
func AtLeast(field string, v any) Filter { return Filter{Field: field, Op: OpRange, Min: v} }

// AtMost matches field <= v.
func AtMost(field string, v any) Filter { return Filter{Field: field, Op: OpRange, Max: v} }

// Exists matches documents that have the field.
func Exists(field string) Filter { return Filter{Field: field, Op: OpExists} }

// Missing matches documents that lack the field.
func Missing(field string) Filter { return Filter{Field: field, Op: OpMissing} }

// Sort orders by one field.
type Sort struct {
	Field string
	Desc  bool
}

// Asc sorts by field, smallest first.
func Asc(field string) Sort { return Sort{Field: field} }

// Desc sorts by field, largest first.
func Desc(field string) Sort { return Sort{Field: field, Desc: true} }

// Result is one page of matches.
type Result struct {
	// Total is the number of matching documents, across all pages.
	Total int64
	Hits  []Hit
}

// Hit is one matching document.
type Hit struct {
	ID    string
	Score float64
	// Source is the document as stored.
	Source json.RawMessage
}

// Decode decodes every hit's document into a T, in result order.
func Decode[T any](r Result) ([]T, error) {
	out := make([]T, 0, len(r.Hits))
	for _, h := range r.Hits {
		var v T
		if err := json.Unmarshal(h.Source, &v); err != nil {
			return nil, fmt.Errorf("search: decode hit %q: %w", h.ID, err)
		}
		out = append(out, v)
	}
	return out, nil
}

// Validate reports a malformed query before it reaches a backend, so every
// driver rejects the same queries with the same message.
func (q Query) Validate() error {
	if q.Size < 0 || q.From < 0 {
		return fmt.Errorf("search: size and from must not be negative")
	}
	if q.Size > MaxSize {
		return fmt.Errorf("search: size %d exceeds the maximum %d", q.Size, MaxSize)
	}
	for _, f := range q.Filters {
		if f.Field == "" {
			return fmt.Errorf("search: filter with no field")
		}
		switch f.Op {
		case OpEq, OpExists, OpMissing:
		case OpIn:
			if len(f.Values) == 0 {
				return fmt.Errorf("search: In(%q) needs at least one value", f.Field)
			}
		case OpRange:
			if f.Min == nil && f.Max == nil {
				return fmt.Errorf("search: range on %q has no bound", f.Field)
			}
		default:
			return fmt.Errorf("search: unknown filter operator %q on %q", f.Op, f.Field)
		}
	}
	for _, s := range q.Sort {
		if s.Field == "" {
			return fmt.Errorf("search: sort with no field")
		}
	}
	return nil
}

// Page sizes.
const (
	DefaultSize = 10
	MaxSize     = 1000
)

// PageSize is q.Size with the default applied.
func (q Query) PageSize() int {
	if q.Size == 0 {
		return DefaultSize
	}
	return q.Size
}
