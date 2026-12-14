package redisdriver_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/profile"
	"github.com/datakaveri/dx-common-go/platform/profile/redisdriver"
	"github.com/datakaveri/dx-common-go/platform/stack"
)

func source(t *testing.T, yaml string) *config.Source {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := config.Open(config.Options{Paths: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// TestUnreachableRedisNamesTheAddress: a required driver that cannot connect
// fails its start with the address, so the boot error points at the setting.
func TestUnreachableRedisNamesTheAddress(t *testing.T) {
	src := source(t, "stack:\n  database: off\n  cache: redis\nredis:\n  addr: 127.0.0.1:1\n  dial_timeout: 200ms\n")
	plan, err := stack.Resolve(profile.Plain().With(redisdriver.Redis), src)
	if err != nil {
		t.Fatal(err)
	}
	_, err = stack.Start(context.Background(), plan, src, slog.New(slog.DiscardHandler), "svc")
	if err == nil || !strings.Contains(err.Error(), "redis at 127.0.0.1:1") {
		t.Fatalf("err = %v", err)
	}
}
