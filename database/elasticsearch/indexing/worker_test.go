package indexing

import (
	"context"
	"testing"
	"time"
)

func TestWorkerRunsAndStops(t *testing.T) {
	runs := make(chan struct{}, 4)
	w := &Worker{
		Name:       "test",
		Interval:   5 * time.Millisecond,
		RunOnStart: true,
		Job: func(context.Context) error {
			runs <- struct{}{}
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Start(ctx) }()

	// RunOnStart guarantees at least one run promptly.
	select {
	case <-runs:
	case <-time.After(time.Second):
		t.Fatal("worker did not run within 1s")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Start should return ctx.Err() after cancel")
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not stop after cancel")
	}
}

func TestWorkerValidatesConfig(t *testing.T) {
	if err := (&Worker{Name: "x", Job: func(context.Context) error { return nil }}).Start(context.Background()); err == nil {
		t.Fatal("Worker with zero Interval should fail fast")
	}
	if err := (&Worker{Name: "x", Interval: time.Second}).Start(context.Background()); err == nil {
		t.Fatal("Worker with nil Job should fail fast")
	}
}
