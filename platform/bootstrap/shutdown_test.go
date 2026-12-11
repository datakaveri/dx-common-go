package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/observability/log/logtest"
)

// serveAsync starts app.serve on a free port and returns the base it used, a
// cancel func that plays the role of a stop signal, and the serve result.
func serveAsync(t *testing.T, app *App[testConfig], base config.Base) (config.Base, context.CancelFunc, <-chan error) {
	t.Helper()
	base.Server.Port = freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	done := make(chan error, 1)
	go func() { done <- app.serve(ctx, handler, base) }()
	waitListening(t, base.Server.Port)
	return base, cancel, done
}

func waitListening(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port)); err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server on port %d never started listening", port)
}

func waitResult(t *testing.T, done <-chan error, within time.Duration) (time.Duration, error) {
	t.Helper()
	start := time.Now()
	select {
	case err := <-done:
		return time.Since(start), err
	case <-time.After(within):
		t.Fatalf("serve did not return within %s", within)
		return 0, nil
	}
}

// TestDrainDelayKeepsServingWhileNotReady: after a stop signal the replica
// reports not-ready but keeps answering requests for drain_delay, so traffic
// already routed to it is not dropped; then the listener closes.
func TestDrainDelayKeepsServingWhileNotReady(t *testing.T) {
	app, logs := newApp(t)
	var base config.Base
	base.Server.ShutdownTimeout = 2 * time.Second
	base.Server.DrainDelay = 600 * time.Millisecond
	base, stop, done := serveAsync(t, app, base)

	if app.Health.Draining() {
		t.Fatal("draining before any stop signal")
	}
	stop()
	time.Sleep(150 * time.Millisecond) // inside the drain delay

	if !app.Health.Draining() {
		t.Error("readiness still advertised after the stop signal")
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", base.Server.Port))
	if err != nil {
		t.Fatalf("request during drain delay failed: %v", err)
	}
	resp.Body.Close()

	if _, err := waitResult(t, done, 5*time.Second); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if _, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", base.Server.Port)); err == nil {
		t.Error("listener still open after shutdown")
	}
	if logs.Count("reporting not-ready before closing the listener") != 1 {
		t.Error("drain delay was not logged")
	}
}

// TestNoDrainDelayWhenAComponentFails: a failing worker means this replica
// should exit promptly; lingering for drain_delay would only delay restart.
func TestNoDrainDelayWhenAComponentFails(t *testing.T) {
	app, logs := newApp(t)
	app.Go("broken", func(context.Context) error { return errors.New("boom") })

	var base config.Base
	base.Server.Port = freePort(t)
	base.Server.ShutdownTimeout = 2 * time.Second
	base.Server.DrainDelay = 5 * time.Second

	done := make(chan error, 1)
	go func() {
		done <- app.serve(context.Background(), http.NotFoundHandler(), base)
	}()
	took, err := waitResult(t, done, 4*time.Second)
	if err == nil {
		t.Fatal("serve returned nil after a worker failed")
	}
	if took > 3*time.Second {
		t.Errorf("shutdown took %s; drain delay must not apply to a failure", took)
	}
	if !app.Health.Draining() {
		t.Error("readiness still advertised while shutting down")
	}
	if logs.Count("reporting not-ready before closing the listener") != 0 {
		t.Error("drain delay applied to a failure-triggered shutdown")
	}
	if e, ok := logs.Find("shutting down"); !ok || e.Str("cause") != "a server or worker failed" {
		t.Errorf("shutdown cause not logged as a failure: %+v", e)
	}
}

// TestShutdownTimeoutIsATotalBudget: a worker that ignores cancellation and a
// closer that blocks must not stretch shutdown beyond shutdown_timeout. With
// the old per-phase limits this test took three times the budget.
func TestShutdownTimeoutIsATotalBudget(t *testing.T) {
	app, _ := newApp(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	app.Go("stuck", func(context.Context) error { <-release; return nil })

	var closerCalled atomic.Bool
	var closerHadTime atomic.Bool
	app.Closer("slow", func(ctx context.Context) error {
		closerCalled.Store(true)
		deadline, ok := ctx.Deadline()
		closerHadTime.Store(ok && time.Until(deadline) > 0)
		<-ctx.Done()
		return ctx.Err()
	})

	var base config.Base
	base.Server.ShutdownTimeout = 800 * time.Millisecond
	_, stop, done := serveAsync(t, app, base)
	stop()

	took, err := waitResult(t, done, 5*time.Second)
	if err == nil {
		t.Error("serve returned nil although a worker outlived the budget")
	}
	if took > 1300*time.Millisecond {
		t.Errorf("shutdown took %s, budget was 800ms", took)
	}
	if !closerCalled.Load() || !closerHadTime.Load() {
		t.Error("closer was skipped or given an already-expired context")
	}
}

// TestShutdownIsObservable: the start-up summary names the close order, and
// every closer and phase is logged, so the order can be read from the logs.
func TestShutdownIsObservable(t *testing.T) {
	app, logs := newApp(t)
	app.Closer("postgres", func(context.Context) error { return nil })
	app.Closer("rabbitmq", func(context.Context) error { return nil })
	app.Closer("auditing", func(context.Context) error { return errors.New("flush failed") })

	var base config.Base
	base.Server.ShutdownTimeout = 2 * time.Second
	_, stop, done := serveAsync(t, app, base)
	stop()
	if _, err := waitResult(t, done, 5*time.Second); err != nil {
		t.Fatalf("serve: %v", err)
	}

	if logs.Count("started") != 1 {
		t.Fatalf("started summary lines = %d, want 1", logs.Count("started"))
	}
	started, _ := logs.Find("started")
	if order := fmt.Sprint(started.Attrs["close_order"]); order != "[auditing rabbitmq postgres]" {
		t.Errorf("close_order = %v", order)
	}

	var closed []string
	for _, e := range logs.Entries() {
		if e.Message == "closed" {
			closed = append(closed, e.Str("name"))
		}
	}
	if fmt.Sprint(closed) != "[rabbitmq postgres]" {
		t.Errorf("closed = %v, want rabbitmq then postgres (auditing failed)", closed)
	}
	if logs.Count("closer failed") != 1 {
		t.Error("failing closer not logged")
	}
	for _, msg := range []string{"http drained", "workers stopped", "stopped"} {
		if logs.Count(msg) != 1 {
			t.Errorf("missing %q log line", msg)
		}
	}
}

// fakeGRPC stands in for the gRPC server: it records when its context is
// cancelled and how long it then takes to drain.
type fakeGRPC struct {
	stoppedAt atomic.Int64 // unix nanos when Serve's ctx was cancelled
	drainFor  time.Duration
}

func (f *fakeGRPC) Serve(ctx context.Context) error {
	<-ctx.Done()
	f.stoppedAt.Store(time.Now().UnixNano())
	time.Sleep(f.drainFor)
	return nil
}

// TestGRPCDrainsInTheOrderedShutdown: the gRPC server keeps serving through
// the drain delay (it used to stop at the signal itself), and it has finished
// draining before the workers are told to stop.
func TestGRPCDrainsInTheOrderedShutdown(t *testing.T) {
	app, _ := newApp(t)
	g := &fakeGRPC{drainFor: 100 * time.Millisecond}
	app.grpc = g

	var workerStoppedAt atomic.Int64
	app.Go("consumer", func(ctx context.Context) error {
		<-ctx.Done()
		workerStoppedAt.Store(time.Now().UnixNano())
		return nil
	})

	var base config.Base
	base.Server.ShutdownTimeout = 2 * time.Second
	base.Server.DrainDelay = 300 * time.Millisecond
	_, stop, done := serveAsync(t, app, base)

	signalAt := time.Now()
	stop()
	if _, err := waitResult(t, done, 5*time.Second); err != nil {
		t.Fatalf("serve: %v", err)
	}

	grpcStop := time.Unix(0, g.stoppedAt.Load())
	if grpcStop.Sub(signalAt) < 250*time.Millisecond {
		t.Errorf("gRPC stopped %s after the signal; it must keep serving through the drain delay",
			grpcStop.Sub(signalAt))
	}
	workerStop := time.Unix(0, workerStoppedAt.Load())
	if workerStop.Before(grpcStop.Add(g.drainFor)) {
		t.Error("workers were stopped before gRPC finished draining")
	}
}

// TestSupervisedBackoffResetsAfterAHealthyRun: one failure after a long healthy
// run starts again from the base delay instead of the accumulated one.
func TestSupervisedBackoffResetsAfterAHealthyRun(t *testing.T) {
	setWorkerTiming(t, 10*time.Millisecond, time.Second, 80*time.Millisecond)
	app, logs := newApp(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	go func() {
		_ = app.runWorker(ctx, worker{name: "consumer", supervised: true, fn: func(c context.Context) error {
			switch n := calls.Add(1); {
			case n <= 3:
				return errors.New("quick failure") // delays 10, 20, 40ms
			case n == 4:
				time.Sleep(120 * time.Millisecond) // a healthy run
				return errors.New("failure after a healthy run")
			default:
				<-c.Done()
				return c.Err()
			}
		}})
	}()

	waitCalls(t, &calls, 5)
	cancel()

	delays := restartDelays(logs, "background worker failed — restarting")
	if len(delays) != 4 {
		t.Fatalf("restart log lines = %d, want 4", len(delays))
	}
	if delays[2] != 0.04 {
		t.Errorf("third quick-failure delay = %vs, want 0.04 (doubling)", delays[2])
	}
	if delays[3] != 0.01 {
		t.Errorf("delay after a healthy run = %vs, want the base 0.01", delays[3])
	}
}

// TestSupervisedEarlyReturnIsRestarted: a Background worker that returns nil
// before shutdown has stopped doing its job by mistake. It is restarted with
// backoff (not left stopped, not restarted in a busy loop), and logged.
func TestSupervisedEarlyReturnIsRestarted(t *testing.T) {
	setWorkerTiming(t, 10*time.Millisecond, time.Second, time.Minute)
	app, logs := newApp(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- app.runWorker(ctx, worker{name: "loop", supervised: true, fn: func(c context.Context) error {
			if calls.Add(1) <= 2 {
				return nil // exits early, twice
			}
			<-c.Done()
			return c.Err()
		}})
	}()

	waitCalls(t, &calls, 3)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runWorker: %v", err)
	}
	delays := restartDelays(logs, "background worker returned early — restarting")
	if len(delays) != 2 || delays[0] != 0.01 || delays[1] != 0.02 {
		t.Errorf("early-return restarts = %v, want [0.01 0.02] (backoff applies)", delays)
	}
}

func waitCalls(t *testing.T, calls *atomic.Int32, n int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for calls.Load() < n && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() < n {
		t.Fatalf("worker ran %d times, want at least %d", calls.Load(), n)
	}
}

// restartDelays returns the "in" attribute (seconds) of every line with msg.
func restartDelays(logs *logtest.Recorder, msg string) []float64 {
	var out []float64
	for _, e := range logs.Entries() {
		if e.Message == msg {
			v, _ := e.Attrs["in"].(float64)
			out = append(out, v)
		}
	}
	return out
}

func setWorkerTiming(t *testing.T, base, maxDelay, healthy time.Duration) {
	t.Helper()
	oldBase, oldMax, oldHealthy := workerRetryBase, workerRetryMax, workerHealthyRun
	workerRetryBase, workerRetryMax, workerHealthyRun = base, maxDelay, healthy
	t.Cleanup(func() { workerRetryBase, workerRetryMax, workerHealthyRun = oldBase, oldMax, oldHealthy })
}
