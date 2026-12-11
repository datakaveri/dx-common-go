package search

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Memory is an in-process Engine, for tests and for running a service on a
// laptop with no search engine (`stack: search: memory`). Documents are lost
// when the process exits.
//
// It follows the same rules as the Elasticsearch driver: text matches whole
// words case-insensitively and ranks by how many query words a document
// contains; filters are exact; strings compare as strings and numbers as
// numbers. It is not built for large data sets — every search scans.
type Memory struct {
	mu      sync.RWMutex
	indexes map[string]*memIndex
}

// NewMemory returns an empty in-memory engine.
func NewMemory() *Memory { return &Memory{indexes: make(map[string]*memIndex)} }

var _ Engine = (*Memory)(nil)

// Index implements Engine.
func (m *Memory) Index(name string) Index {
	m.mu.Lock()
	defer m.mu.Unlock()
	ix, ok := m.indexes[name]
	if !ok {
		ix = &memIndex{docs: make(map[string]memDoc)}
		m.indexes[name] = ix
	}
	return ix
}

// Check implements Engine.
func (m *Memory) Check(context.Context) error { return nil }

// Close implements Engine.
func (m *Memory) Close() error { return nil }

type memIndex struct {
	mu   sync.RWMutex
	docs map[string]memDoc
}

type memDoc struct {
	raw    json.RawMessage
	fields map[string]any
}

func (ix *memIndex) Put(_ context.Context, id string, doc any) error {
	if id == "" {
		return fmt.Errorf("search: empty document id")
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("search: encode document %q: %w", id, err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("search: document %q is not a JSON object", id)
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.docs[id] = memDoc{raw: raw, fields: fields}
	return nil
}

func (ix *memIndex) Get(_ context.Context, id string, dest any) error {
	ix.mu.RLock()
	d, ok := ix.docs[id]
	ix.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %q", ErrNotFound, id)
	}
	return json.Unmarshal(d.raw, dest)
}

func (ix *memIndex) Delete(_ context.Context, id string) error {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	delete(ix.docs, id)
	return nil
}

func (ix *memIndex) Search(_ context.Context, q Query) (Result, error) {
	if err := q.Validate(); err != nil {
		return Result{}, err
	}
	words := tokenize(q.Text)
	ix.mu.RLock()
	var hits []Hit
	values := map[string]map[string]any{} // id -> doc fields, for sorting
	for id, d := range ix.docs {
		if !matchesAll(d.fields, q.Filters) {
			continue
		}
		score := 0.0
		if len(words) > 0 {
			score = textScore(d.fields, q.TextFields, words)
			if score == 0 {
				continue
			}
		}
		hits = append(hits, Hit{ID: id, Score: score, Source: d.raw})
		values[id] = d.fields
	}
	ix.mu.RUnlock()

	slices.SortFunc(hits, func(a, b Hit) int {
		for _, s := range q.Sort {
			va, vb := lookup(values[a.ID], s.Field), lookup(values[b.ID], s.Field)
			// A document without the field sorts last in either direction,
			// as Elasticsearch does.
			if (va == nil) != (vb == nil) {
				if va == nil {
					return 1
				}
				return -1
			}
			c := compareValues(va, vb)
			if s.Desc {
				c = -c
			}
			if c != 0 {
				return c
			}
		}
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID) // deterministic order
	})

	total := int64(len(hits))
	from := min(q.From, len(hits))
	to := min(from+q.PageSize(), len(hits))
	return Result{Total: total, Hits: hits[from:to]}, nil
}

func matchesAll(doc map[string]any, filters []Filter) bool {
	for _, f := range filters {
		v, present := lookupOK(doc, f.Field)
		present = present && v != nil
		switch f.Op {
		case OpExists:
			if !present {
				return false
			}
		case OpMissing:
			if present {
				return false
			}
		case OpEq:
			if !present || !anyEqual(v, normalize(f.Value)) {
				return false
			}
		case OpIn:
			if !present || !slices.ContainsFunc(f.Values, func(x any) bool { return anyEqual(v, normalize(x)) }) {
				return false
			}
		case OpRange:
			if !present {
				return false
			}
			if f.Min != nil && compareValues(v, normalize(f.Min)) < 0 {
				return false
			}
			if f.Max != nil && compareValues(v, normalize(f.Max)) > 0 {
				return false
			}
		}
	}
	return true
}

// anyEqual reports whether a document value (or, for an array field, any of
// its elements) equals want.
func anyEqual(v, want any) bool {
	if arr, ok := v.([]any); ok {
		return slices.ContainsFunc(arr, func(x any) bool { return compareValues(x, want) == 0 })
	}
	return compareValues(v, want) == 0
}

// textScore counts how many query words occur in the text fields.
func textScore(doc map[string]any, fields []string, words []string) float64 {
	var text []string
	if len(fields) == 0 {
		collectStrings(doc, &text)
	} else {
		for _, f := range fields {
			if v, ok := lookupOK(doc, f); ok {
				collectStrings(v, &text)
			}
		}
	}
	have := map[string]bool{}
	for _, t := range text {
		for _, w := range tokenize(t) {
			have[w] = true
		}
	}
	score := 0.0
	for _, w := range words {
		if have[w] {
			score++
		}
	}
	return score
}

func collectStrings(v any, out *[]string) {
	switch x := v.(type) {
	case string:
		*out = append(*out, x)
	case []any:
		for _, e := range x {
			collectStrings(e, out)
		}
	case map[string]any:
		for _, e := range x {
			collectStrings(e, out)
		}
	}
}

func tokenize(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func lookup(doc map[string]any, path string) any {
	v, _ := lookupOK(doc, path)
	return v
}

func lookupOK(doc map[string]any, path string) (any, bool) {
	var cur any = doc
	for part := range strings.SplitSeq(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// normalize turns a Go value into what JSON decoding would produce, so an int
// filter value compares equal to a float64 document value.
func normalize(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	return out
}

// compareValues orders JSON values: numbers numerically, strings and bools by
// their natural order. Mixed or missing values sort after present ones.
func compareValues(a, b any) int {
	switch x := a.(type) {
	case float64:
		if y, ok := b.(float64); ok {
			return cmp.Compare(x, y)
		}
	case string:
		if y, ok := b.(string); ok {
			return cmp.Compare(x, y)
		}
	case bool:
		if y, ok := b.(bool); ok {
			switch {
			case x == y:
				return 0
			case !x:
				return -1
			default:
				return 1
			}
		}
	}
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(fmt.Sprint(a), fmt.Sprint(b))
}
