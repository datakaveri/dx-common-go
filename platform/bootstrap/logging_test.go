package bootstrap

import (
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/datakaveri/dx-common-go/platform/config"
)

// captureStderr runs fn with os.Stderr swapped for a pipe and returns what was
// written. The logger resolves its default output when it is built, so the
// swap must cover newLogger as well as the log call.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = orig }()

	fn()

	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out)
}

// TestNewLoggerRedactsProhibitedFields is the bootstrap-side half of the CI-3
// privacy canary (platform/observability/log covers the pipeline in
// isolation): it proves the WIRING, through the real stderr sink every
// bootstrap.Run service writes to.
func TestNewLoggerRedactsProhibitedFields(t *testing.T) {
	got := captureStderr(t, func() {
		logger, err := newLogger(config.Base{LogLevel: "info", LogFormat: "json"}, "svc", "v1")
		require.NoError(t, err)
		logger.Info("upstream call",
			slog.String("authorization", "Bearer super-secret-token"),
			slog.String("route", "/policies"),
		)
	})

	assert.NotContains(t, got, "super-secret-token", "a bootstrap.Run service must never write a bearer credential to stderr")
	assert.NotContains(t, got, "authorization", "the prohibited key itself must not reach the encoded line")
	assert.Contains(t, got, "/policies", "a non-prohibited field must still be logged")
	assert.Contains(t, got, `"service":"svc"`, "every JSON line names its service")
}

// An ERROR line is one line. zap's production default attached a full stack
// trace to every ERROR, so one expected "dependency down" became ~80 lines.
func TestNewLoggerPutsNoStackOnErrors(t *testing.T) {
	got := captureStderr(t, func() {
		logger, err := newLogger(config.Base{LogLevel: "info", LogFormat: "json"}, "svc", "v1")
		require.NoError(t, err)
		logger.Error("request failed", slog.String("dependency", "apis.user"))
	})

	assert.Contains(t, got, "request failed")
	assert.NotContains(t, got, `"stacktrace"`, "ERROR lines must not carry a stack trace")
}
