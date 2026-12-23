// Package metrics is how a service exposes and records metrics, without
// naming the metrics library.
//
// The platform records HTTP RED metrics by route, scheduled job metrics,
// workload verification outcomes, and rate-limit outcomes automatically. A
// service adds its own business counters here and mounts Handler at /metrics:
//
//	var grants = metrics.NewCounter("acl_grants_total", "Grants issued, by outcome.", "outcome")
//	grants.Inc("approved")
//
//	httpx.RouterSpec{…, Metrics: metrics.Handler()}
//
// Every metric lives in the process's one registry, the one Handler serves.
// Creating a metric that already exists with the same name and labels returns
// the existing one, so a constructor may safely run twice (tests, two
// instances of a component); the same name with different labels or another
// type panics, as a programming error.
//
// The library underneath is Prometheus' client_golang; nothing of it is in
// this package's API, so it can change without touching a service.
//
// Layer: L0 (kernel).
package metrics

import (
	"errors"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Handler serves every metric in the Prometheus text format.
func Handler() http.Handler { return promhttp.Handler() }

// DefaultBuckets are the histogram buckets for a latency in seconds, from
// 5 ms to 10 s.
var DefaultBuckets = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}

// Counter is a value that only goes up, per combination of label values.
type Counter struct{ v *prometheus.CounterVec }

// NewCounter registers a counter. Names end in _total by convention.
func NewCounter(name, help string, labels ...string) *Counter {
	v := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
	return &Counter{v: register(v)}
}

// Inc adds one. labelValues are given in the order of the labels.
func (c *Counter) Inc(labelValues ...string) { c.v.WithLabelValues(labelValues...).Inc() }

// Add adds v, which must not be negative.
func (c *Counter) Add(v float64, labelValues ...string) { c.v.WithLabelValues(labelValues...).Add(v) }

// Gauge is a value that goes up and down, per combination of label values.
type Gauge struct{ v *prometheus.GaugeVec }

// NewGauge registers a gauge.
func NewGauge(name, help string, labels ...string) *Gauge {
	v := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
	return &Gauge{v: register(v)}
}

// Set sets the value.
func (g *Gauge) Set(v float64, labelValues ...string) { g.v.WithLabelValues(labelValues...).Set(v) }

// Add adds v (negative to subtract).
func (g *Gauge) Add(v float64, labelValues ...string) { g.v.WithLabelValues(labelValues...).Add(v) }

// Inc adds one.
func (g *Gauge) Inc(labelValues ...string) { g.v.WithLabelValues(labelValues...).Inc() }

// Dec subtracts one.
func (g *Gauge) Dec(labelValues ...string) { g.v.WithLabelValues(labelValues...).Dec() }

// Histogram counts observations into buckets, per combination of label values.
type Histogram struct{ v *prometheus.HistogramVec }

// NewHistogram registers a histogram. Nil buckets means DefaultBuckets.
func NewHistogram(name, help string, buckets []float64, labels ...string) *Histogram {
	if buckets == nil {
		buckets = DefaultBuckets
	}
	v := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets}, labels)
	return &Histogram{v: register(v)}
}

// Observe records one value, such as a duration in seconds.
func (h *Histogram) Observe(v float64, labelValues ...string) {
	h.v.WithLabelValues(labelValues...).Observe(v)
}

// register adds c to the registry, or returns the identical collector that
// is already there.
func register[C prometheus.Collector](c C) C {
	if err := prometheus.Register(c); err != nil {
		var are prometheus.AlreadyRegisteredError
		if errors.As(err, &are) {
			if existing, ok := are.ExistingCollector.(C); ok {
				return existing
			}
		}
		panic("metrics: " + err.Error())
	}
	return c
}
