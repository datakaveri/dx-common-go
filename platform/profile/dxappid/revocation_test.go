package dxappid

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/events"
)

type recordedInvalidator struct {
	apps []string
}

func (r *recordedInvalidator) Invalidate(appID string) {
	r.apps = append(r.apps, appID)
}

// Services register RevocationConsumer.Run under bootstrap.App.Background,
// which restarts any worker that returns before ctx is cancelled. When cfg.URL
// is empty, Run must log the disabled warning once and wait for ctx.Done().
func TestRevocationConsumerDisabledBlocksUntilContextCancelledAndLogsOnce(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	cons := NewRevocationConsumer("dataplane-rs.appid-revocations.", log)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		cons.Run(ctx, RevocationConfig{})
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("disabled RevocationConsumer.Run returned before context cancellation")
	case <-time.After(40 * time.Millisecond):
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disabled RevocationConsumer.Run did not exit after context cancellation")
	}

	if got := strings.Count(buf.String(), "appId revocation consumer disabled"); got != 1 {
		t.Fatalf("disabled warning count = %d, want 1; logs:\n%s", got, buf.String())
	}
}

func TestRevocationConsumerHandleInvalidatesEveryCacheAndDropsBlankAppID(t *testing.T) {
	first := &recordedInvalidator{}
	second := &recordedInvalidator{}
	cons := NewRevocationConsumer("gateway.appid-revocations.", slog.Default(), first, second)

	if err := cons.handle(context.Background(), revocation{AppID: "   "}); !errors.Is(err, events.ErrDrop) {
		t.Fatalf("blank appId err = %v, want events.ErrDrop", err)
	}
	if len(first.apps) != 0 || len(second.apps) != 0 {
		t.Fatalf("blank appId invalidated caches: %v / %v", first.apps, second.apps)
	}

	if err := cons.handle(context.Background(), revocation{AppID: "app-42"}); err != nil {
		t.Fatalf("handle valid appId: %v", err)
	}
	if len(first.apps) != 1 || first.apps[0] != "app-42" || len(second.apps) != 1 || second.apps[0] != "app-42" {
		t.Fatalf("invalidated = %v / %v, want [app-42] on both", first.apps, second.apps)
	}
}
