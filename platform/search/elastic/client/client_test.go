package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// newTestClient spins up a fake Elasticsearch on httptest and returns a Client
// wired to it. handler receives every request except the startup ping. Every
// response carries the X-Elastic-Product header — the official client refuses
// to talk to a server without it ("unknown product"), so any ES mock must set it.
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Elastic-Product", "Elasticsearch")
		if r.URL.Path == "/" { // startup ping
			_, _ = w.Write([]byte(`{}`))
			return
		}
		handler(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, err := New(Config{Addresses: []string{srv.URL}, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New against fake ES: %v", err)
	}
	return c
}

func TestHealthCheck(t *testing.T) {
	status := "yellow"
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_cluster/health" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"status":"` + status + `"}`))
	})

	if err := c.HealthCheck(context.Background()); err != nil {
		t.Fatalf("yellow cluster should be healthy (single-node dev is always yellow): %v", err)
	}
	status = "red"
	if err := c.HealthCheck(context.Background()); err == nil {
		t.Fatal("red cluster should be unhealthy")
	}
}

func TestRetryOn503(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"unavailable","reason":"shard init"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"green"}`))
	})

	status, err := c.ClusterHealth(context.Background())
	if err != nil {
		t.Fatalf("ClusterHealth should have succeeded after retry: %v", err)
	}
	if status != "green" || calls.Load() < 2 {
		t.Fatalf("status=%q calls=%d — expected a transparent retry then success", status, calls.Load())
	}
}

// roundTripFunc adapts a function into an http.RoundTripper — the canned-
// response mocking path that needs no server at all.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTransportInjectionMock(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{}`
		if strings.HasSuffix(r.URL.Path, "/_cluster/health") {
			body = `{"status":"green"}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":      []string{"application/json"},
				"X-Elastic-Product": []string{"Elasticsearch"}, // required by the official client's product check
			},
			Body:    io.NopCloser(strings.NewReader(body)),
			Request: r,
		}, nil
	})

	c, err := New(Config{Addresses: []string{"http://mock:9200"}, Transport: rt})
	if err != nil {
		t.Fatalf("New with injected transport: %v", err)
	}
	status, err := c.ClusterHealth(context.Background())
	if err != nil || status != "green" {
		t.Fatalf("mocked ClusterHealth = (%q, %v), want (green, nil)", status, err)
	}
}

func TestBuildTransportTracing(t *testing.T) {
	tests := []struct {
		name          string
		cfg           Config
		wantOTelWrap  bool
		wantNilResult bool
	}{
		{
			name:          "no observability leaves transport at library default",
			cfg:           Config{},
			wantNilResult: true,
		},
		{
			name:         "tracing alone wraps with otelhttp",
			cfg:          Config{EnableTracing: true},
			wantOTelWrap: true,
		},
		{
			name:         "tracing wraps outermost over metrics",
			cfg:          Config{EnableTracing: true, EnableMetrics: true},
			wantOTelWrap: true,
		},
		{
			name:         "tracing wraps even an explicit transport",
			cfg:          Config{EnableTracing: true, Transport: http.DefaultTransport},
			wantOTelWrap: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, err := buildTransport(tt.cfg)
			if err != nil {
				t.Fatalf("buildTransport: %v", err)
			}
			if tt.wantNilResult && rt != nil {
				t.Fatalf("want nil (library default) transport, got %T", rt)
			}
			_, isOTel := rt.(*otelhttp.Transport)
			if isOTel != tt.wantOTelWrap {
				t.Fatalf("otelhttp wrap = %v, want %v (type %T)", isOTel, tt.wantOTelWrap, rt)
			}
		})
	}
}

// TestLoggerRecordsRequests pins the request log lines: one Debug line per
// answered request and one Warn line per request that got no answer, each
// with the method, the path and how long it took.
func TestLoggerRecordsRequests(t *testing.T) {
	// failNext makes the fake transport fail the next request the way a
	// dropped connection does: with an error and no response.
	var failNext atomic.Bool
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if failNext.Load() {
			return nil, errors.New("connection reset")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":      []string{"application/json"},
				"X-Elastic-Product": []string{"Elasticsearch"},
			},
			Body:    io.NopCloser(strings.NewReader(`{"status":"green"}`)),
			Request: r,
		}, nil
	})

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	// DisableRetry keeps the failure to one request, so one Warn line.
	c, err := New(Config{Addresses: []string{"http://mock:9200"}, Transport: rt, Logger: logger, DisableRetry: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := c.ClusterHealth(context.Background()); err != nil {
		t.Fatalf("ClusterHealth: %v", err)
	}
	failNext.Store(true)
	if _, err := c.ClusterHealth(context.Background()); err == nil {
		t.Fatal("ClusterHealth should fail when the transport does")
	}

	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line is not JSON: %q", raw)
		}
		// The official client checks the server's product once, with GET /,
		// before the first real request. That line is not under test.
		if line["path"] == "/" {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) != 2 {
		t.Fatalf("got %d log lines, want 2:\n%s", len(lines), buf.String())
	}

	ok, failed := lines[0], lines[1]
	if ok["level"] != "DEBUG" || ok["msg"] != "elasticsearch request" || ok["status"] != "200" {
		t.Errorf("answered request logged as %v", ok)
	}
	if failed["level"] != "WARN" || failed["msg"] != "elasticsearch request failed" {
		t.Errorf("failed request logged as %v", failed)
	}
	if errText, _ := failed["error"].(string); !strings.Contains(errText, "connection reset") {
		t.Errorf("failed request's error = %v, want it to name the cause", failed["error"])
	}
	for _, line := range lines {
		if line["method"] != http.MethodGet || line["path"] != "/_cluster/health" {
			t.Errorf("line %v: want method GET and path /_cluster/health", line)
		}
		if _, hasDuration := line["duration"]; !hasDuration {
			t.Errorf("line %v has no duration", line)
		}
	}
}
