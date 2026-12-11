// Package searchtest is the conformance test for search.Engine drivers.
//
// A driver passes it to show it behaves like every other driver, so a service
// can switch engines by configuration alone:
//
//	func TestConformance(t *testing.T) {
//		searchtest.Run(t, func(t *testing.T) search.Engine { return openTestEngine(t) })
//	}
//
// Each subtest writes to its own index, named with the prefix the caller
// passes, so a shared cluster can run the suite.
package searchtest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/search"
)

// Product is the document the suite stores.
type Product struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Colour  string   `json:"colour"`
	Price   float64  `json:"price"`
	InStock bool     `json:"in_stock"`
	Tags    []string `json:"tags,omitempty"`
	Note    *string  `json:"note,omitempty"`
}

func catalogue() []Product {
	note := "limited edition"
	return []Product{
		{ID: "p1", Name: "Red running shoes", Colour: "red", Price: 40, InStock: true, Tags: []string{"sport"}},
		{ID: "p2", Name: "Blue running shoes", Colour: "blue", Price: 55, InStock: false, Tags: []string{"sport"}},
		{ID: "p3", Name: "Red dress", Colour: "red", Price: 80, InStock: true, Note: &note},
		{ID: "p4", Name: "Green hat", Colour: "green", Price: 15, InStock: true},
	}
}

// Run executes the conformance suite. newEngine returns a ready engine;
// prefix names the indexes the suite creates.
func Run(t *testing.T, prefix string, newEngine func(t *testing.T) search.Engine) {
	t.Helper()
	ctx := context.Background()
	seq := 0
	fresh := func(t *testing.T) search.Index {
		t.Helper()
		seq++
		ix := newEngine(t).Index(fmt.Sprintf("%s-%d", prefix, seq))
		for _, p := range catalogue() {
			if err := ix.Put(ctx, p.ID, p); err != nil {
				t.Fatalf("Put %s: %v", p.ID, err)
			}
		}
		return ix
	}
	ids := func(t *testing.T, r search.Result) string {
		t.Helper()
		ps, err := search.Decode[Product](r)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		var out []string
		for _, p := range ps {
			out = append(out, p.ID)
		}
		return strings.Join(out, ",")
	}
	run := func(t *testing.T, ix search.Index, q search.Query) search.Result {
		t.Helper()
		r, err := ix.Search(ctx, q)
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		return r
	}

	t.Run("PutGetDelete", func(t *testing.T) {
		ix := fresh(t)
		var p Product
		if err := ix.Get(ctx, "p3", &p); err != nil || p.Name != "Red dress" {
			t.Fatalf("Get p3 = %+v, %v", p, err)
		}
		if err := ix.Delete(ctx, "p3"); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if err := ix.Get(ctx, "p3", &p); !errors.Is(err, search.ErrNotFound) {
			t.Errorf("Get after delete: err = %v, want ErrNotFound", err)
		}
		if err := ix.Delete(ctx, "p3"); err != nil {
			t.Errorf("second Delete: %v, want nil", err)
		}
	})

	t.Run("TextRanksByWordsMatched", func(t *testing.T) {
		ix := fresh(t)
		r := run(t, ix, search.Query{Text: "red shoes"})
		if r.Total != 3 {
			t.Fatalf("Total = %d, want 3 (p1, p2, p3)", r.Total)
		}
		if got := ids(t, r); !strings.HasPrefix(got, "p1,") {
			t.Errorf("order = %s, want p1 (both words) first", got)
		}
		if got := ids(t, run(t, ix, search.Query{Text: "RED", TextFields: []string{"colour"},
			Sort: []search.Sort{search.Asc("price")}})); got != "p1,p3" {
			t.Errorf("text on colour = %s, want p1,p3", got)
		}
	})

	t.Run("Filters", func(t *testing.T) {
		ix := fresh(t)
		cases := []struct {
			name    string
			filters []search.Filter
			want    string
		}{
			{"eq string", []search.Filter{search.Eq("colour", "red")}, "p1,p3"},
			{"eq bool", []search.Filter{search.Eq("in_stock", false)}, "p2"},
			{"in", []search.Filter{search.In("colour", "blue", "green")}, "p2,p4"},
			{"between", []search.Filter{search.Between("price", 15, 55)}, "p1,p2,p4"},
			{"at least", []search.Filter{search.AtLeast("price", 55)}, "p2,p3"},
			{"at most", []search.Filter{search.AtMost("price", 40)}, "p1,p4"},
			{"exists", []search.Filter{search.Exists("note")}, "p3"},
			{"missing", []search.Filter{search.Missing("tags")}, "p3,p4"},
			{"array element", []search.Filter{search.Eq("tags", "sport")}, "p1,p2"},
			{"all must hold", []search.Filter{search.Eq("colour", "red"), search.Eq("in_stock", true),
				search.AtLeast("price", 50)}, "p3"},
		}
		for _, c := range cases {
			got := ids(t, run(t, ix, search.Query{Filters: c.filters, Sort: []search.Sort{search.Asc("id")}}))
			if got != c.want {
				t.Errorf("%s: got %s, want %s", c.name, got, c.want)
			}
		}
	})

	t.Run("SortAndPage", func(t *testing.T) {
		ix := fresh(t)
		if got := ids(t, run(t, ix, search.Query{Sort: []search.Sort{search.Desc("price")}})); got != "p3,p2,p1,p4" {
			t.Errorf("by price desc = %s", got)
		}
		r := run(t, ix, search.Query{Sort: []search.Sort{search.Asc("price")}, Size: 2, From: 1})
		if r.Total != 4 {
			t.Errorf("Total on a page = %d, want 4", r.Total)
		}
		if got := ids(t, r); got != "p1,p2" {
			t.Errorf("page 2 of size 2 from 1 = %s, want p1,p2", got)
		}
	})

	t.Run("InvalidQueryIsRejected", func(t *testing.T) {
		ix := newEngine(t).Index(prefix + "-invalid")
		for _, q := range []search.Query{
			{Size: -1},
			{Size: search.MaxSize + 1},
			{Filters: []search.Filter{{Op: search.OpEq}}},
			{Filters: []search.Filter{search.In("colour")}},
			{Filters: []search.Filter{{Field: "price", Op: search.OpRange}}},
		} {
			if _, err := ix.Search(ctx, q); err == nil {
				t.Errorf("query %+v accepted, want an error", q)
			}
		}
	})

	t.Run("EmptyIndexFindsNothing", func(t *testing.T) {
		r := run(t, newEngine(t).Index(prefix+"-never-written"), search.Query{Text: "anything"})
		if r.Total != 0 || len(r.Hits) != 0 {
			t.Errorf("unwritten index returned %d hits", r.Total)
		}
	})
}
