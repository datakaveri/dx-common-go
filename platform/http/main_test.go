package httpx

import (
	"log/slog"
	"os"
	"testing"
)

// TestMain silences the platform logger. Routers built without a logger write
// to slog.Default, as they do in a service; these tests assert on responses,
// and the ones that assert on log lines give the router a logger of their own.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	os.Exit(m.Run())
}
