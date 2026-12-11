package elastic_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/search/elastic"
	"github.com/datakaveri/dx-common-go/platform/search/searchtest"
)

func TestTranslate(t *testing.T) {
	body, err := elastic.Translate(search.Query{
		Text:       "red shoes",
		TextFields: []string{"name"},
		Filters:    []search.Filter{search.Eq("colour", "red"), search.AtLeast("price", 10), search.Missing("note")},
		Sort:       []search.Sort{search.Desc("price")},
		Size:       5, From: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(body)
	want := `{"from":10,"query":{"bool":{"filter":[{"term":{"colour":"red"}},{"range":{"price":{"gte":10}}}],` +
		`"must":[{"multi_match":{"fields":["name.text"],"operator":"or","query":"red shoes"}}],` +
		`"must_not":[{"exists":{"field":"note"}}]}},"size":5,` +
		`"sort":[{"price":{"missing":"_last","order":"desc","unmapped_type":"keyword"}},"_score"],"track_total_hits":true}`
	if string(got) != want {
		t.Errorf("Translate =\n%s\nwant\n%s", got, want)
	}
}

func TestTranslateEmptyIsMatchAll(t *testing.T) {
	body, err := elastic.Translate(search.Query{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(body["query"])
	if string(got) != `{"match_all":{}}` {
		t.Errorf("query = %s", got)
	}
	if body["size"] != search.DefaultSize {
		t.Errorf("size = %v, want the default", body["size"])
	}
}

func TestTranslateRejectsInvalid(t *testing.T) {
	if _, err := elastic.Translate(search.Query{Size: -1}); err == nil {
		t.Error("negative size accepted")
	}
}

// TestConformance runs the shared suite against a real cluster when
// DX_TEST_ELASTICSEARCH_URL is set, e.g. http://127.0.0.1:9200.
func TestConformance(t *testing.T) {
	addr := os.Getenv("DX_TEST_ELASTICSEARCH_URL")
	if addr == "" {
		t.Skip("DX_TEST_ELASTICSEARCH_URL not set")
	}
	prefix := "dxtest-" + strings.ToLower(time.Now().Format("150405.000000"))
	searchtest.Run(t, prefix, func(t *testing.T) search.Engine {
		e, err := elastic.Open(elastic.Config{Addresses: []string{addr}})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		return e
	})
}
