package logtest_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/observability/log/logtest"
)

func TestRecorder(t *testing.T) {
	logger, rec := logtest.New(t)
	ctx := dxlog.With(context.Background(), slog.String("request_id", "r-1"))

	logger.DebugContext(ctx, "probe")
	logger.WarnContext(ctx, "mail not sent", slog.String("delegation_id", "d-1"), dxlog.Err(errors.New("smtp down")))
	logger.WarnContext(ctx, "mail not sent", slog.String("delegation_id", "d-2"))
	logger.InfoContext(ctx, "secret", slog.String("password", "x"))

	e, ok := rec.Find("mail not sent")
	require.True(t, ok)
	assert.Equal(t, "warn", e.Level)
	assert.Equal(t, "d-1", e.Str("delegation_id"))
	assert.Equal(t, "smtp down", e.Str("error"))
	assert.Equal(t, "r-1", e.Str("request_id"))
	assert.Equal(t, "test", e.Str("service"))
	assert.Regexp(t, `^logtest/logtest_test\.go:\d+$`, e.Caller)
	assert.Equal(t, 2, rec.Count("mail not sent"))

	s, _ := rec.Find("secret")
	assert.False(t, s.Has("password"), "the recorder sees production redaction")

	_, ok = rec.Find("never logged")
	assert.False(t, ok)

	assert.Len(t, rec.Entries(), 4)
	rec.Reset()
	assert.Empty(t, rec.Entries())
}

func TestRecorderConcurrent(t *testing.T) {
	logger, rec := logtest.New(t)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				logger.Info("tick")
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, 200, rec.Count("tick"), "no sampling in tests")
}
