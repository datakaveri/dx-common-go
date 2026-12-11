package ratelimit

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// A service following the old instructions registered Collector() BEFORE its
// first limiter. Building a limiter afterwards must not panic.
//
// Internal so it can put the process back into "nothing registered yet": the
// public test cannot reset the once.
func TestRegisterMetricsToleratesEarlierRegistration(t *testing.T) {
	prometheus.Unregister(decisions)
	registerOnce = sync.Once{}
	t.Cleanup(func() { prometheus.Unregister(decisions); registerOnce = sync.Once{} })

	if err := prometheus.Register(Collector()); err != nil {
		t.Fatalf("pre-registration: %v", err)
	}
	registerMetrics() // panics on anything but "already registered"
}
