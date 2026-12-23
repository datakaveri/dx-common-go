package log

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"log/slog"
)

func TestRedactionCoversURLCredentialsBasicStdBase64AndHeaderMaps(t *testing.T) {
	l, buf := newJSON(t)

	hdr := http.Header{
		"Authorization":    {"Bearer abc+def/ghi=="},
		"X-Dx-Attestation": {"eyJhbGciOiJFUzI1NiJ9.payload.sig"},
		"Accept":           {"application/json"},
	}
	l.Info("outbound call",
		slog.String("broker", "dial amqp://dxuser:s3cr3t!@rabbitmq:5672/vhost failed"),
		slog.String("basic", "Authorization: Basic dXNlcjpwYXNz"),
		slog.String("bearer_std", "Bearer abc+def/ghi=="),
		slog.String("secret_access_key", "minio-secret"),
		slog.Any("headers", hdr),
	)

	got := lines(t, buf)
	require.Len(t, got, 1)
	line := got[0]

	assert.Equal(t, "dial amqp://***:***@rabbitmq:5672/vhost failed", line["broker"])
	assert.Equal(t, "Authorization: basic ***", line["basic"])
	assert.Equal(t, "bearer ***", line["bearer_std"])
	assert.NotContains(t, line, "secret_access_key")

	headersMap, ok := line["headers"].(map[string]any)
	require.True(t, ok, "headers should serialize as a JSON object")
	assert.Equal(t, []any{"application/json"}, headersMap["Accept"])
	assert.NotContains(t, headersMap, "Authorization")
	assert.NotContains(t, headersMap, "X-Dx-Attestation")
}
