package schedule

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	dxerrors "github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/observability/log/logtest"
)

// A job's failure is logged at the level a reader acts on: a dependency
// outage (retried by the next tick) at WARN, a bug at ERROR, and a panic at
// ERROR with the stack of the panic site.
func TestRunOnceLogLevels(t *testing.T) {
	cases := []struct {
		name  string
		run   func(context.Context) error
		msg   string
		level string
		stack bool
	}{
		{"dependency down", func(context.Context) error {
			return dxerrors.Dependency("apis.acl", "", status.Error(codes.Unavailable, "refused"))
		}, "scheduler: job failed: dependency unavailable", "warn", false},
		{"bug", func(context.Context) error { return errors.New("bad row") }, "scheduler: job failed", "error", false},
		{"panic", func(context.Context) error { panic("boom") }, "scheduler: job panicked", "error", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, rec := logtest.New(t)
			r := New(logger)
			r.runOnce(context.Background(), &registeredJob{job: Job{Name: "j-" + tc.name, Run: tc.run}})

			lines := rec.Entries()
			if len(lines) != 1 {
				t.Fatalf("got %d lines, want 1: %v", len(lines), lines)
			}
			if lines[0].Message != tc.msg || lines[0].Level != tc.level {
				t.Errorf("got %s %q, want %s %q", lines[0].Level, lines[0].Message, tc.level, tc.msg)
			}
			hasStack := lines[0].Has("stack")
			if hasStack != tc.stack {
				t.Errorf("stack field present = %v, want %v", hasStack, tc.stack)
			}
		})
	}
}
