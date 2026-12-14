package metrics_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/observability/metrics"
)

func scrape(t *testing.T) string {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

func TestMetricsAreServed(t *testing.T) {
	c := metrics.NewCounter("sdktest_grants_total", "Grants.", "outcome")
	c.Inc("approved")
	c.Add(2, "approved")
	g := metrics.NewGauge("sdktest_queue_depth", "Depth.")
	g.Set(5)
	g.Dec()
	h := metrics.NewHistogram("sdktest_call_seconds", "Calls.", nil, "peer")
	h.Observe(0.02, "credits")

	body := scrape(t)
	for _, want := range []string{
		`sdktest_grants_total{outcome="approved"} 3`,
		`sdktest_queue_depth 4`,
		`sdktest_call_seconds_count{peer="credits"} 1`,
		`sdktest_call_seconds_bucket{peer="credits",le="0.025"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// The same metric created twice is the same metric, so a constructor that
// runs twice (two instances, a test) does not panic or split the count.
func TestSameMetricTwiceIsShared(t *testing.T) {
	a := metrics.NewCounter("sdktest_twice_total", "Twice.", "k")
	b := metrics.NewCounter("sdktest_twice_total", "Twice.", "k")
	a.Inc("x")
	b.Inc("x")
	if !strings.Contains(scrape(t), `sdktest_twice_total{k="x"} 2`) {
		t.Error("two constructions did not share one counter")
	}
}

func TestConflictingMetricPanics(t *testing.T) {
	metrics.NewCounter("sdktest_conflict_total", "C.", "a")
	defer func() {
		if recover() == nil {
			t.Error("same name with other labels did not panic")
		}
	}()
	metrics.NewCounter("sdktest_conflict_total", "C.", "b")
}
