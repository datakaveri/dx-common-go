package ratelimit_test

import (
	"context"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/datakaveri/dx-common-go/platform/ratelimit"
)

// The decisions metric must reach the default registry (what /metrics serves)
// without the service doing anything. Nothing in this test registers it, so
// only New can have done so.
func TestDecisionsMetricRegistersItself(t *testing.T) {
	l, err := ratelimit.New(&fakeStore{allowed: true}, validPolicy())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := l.Allow(context.Background(), "k"); err != nil {
		t.Fatalf("Allow: %v", err)
	}

	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	found := false
	for _, f := range families {
		if f.GetName() == "dx_ratelimit_decisions_total" {
			found = true
		}
	}
	if !found {
		t.Fatal("dx_ratelimit_decisions_total is not in the default registry after a decision")
	}
}
