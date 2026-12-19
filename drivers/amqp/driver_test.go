package amqp_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/drivers/amqp"
	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/platform/profile"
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

func TestRabbitMQBlockRequiresURL(t *testing.T) {
	p := profile.DX().With(amqp.RabbitMQ)
	plan, err := stack.Resolve(p, source(t, "stack:\n  database: off\n  events: rabbitmq\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = plan.CheckConfig(source(t, "workload_verifier:\n  enforcement: \"off\"\n"))
	if err == nil || !strings.Contains(err.Error(), "events: rabbitmq") || !strings.Contains(err.Error(), "url is required") {
		t.Fatalf("err = %v, want events: rabbitmq url is required", err)
	}
}

// An optional RabbitMQ that is down at start-up gives a working bus that
// keeps connecting (owner decision 2026-12-14), where a required one stops the
// boot with the host named. Port 1 on loopback refuses at once.
func TestOptionalRabbitMQConnectsInTheBackground(t *testing.T) {
	p := profile.Plain().With(amqp.RabbitMQ)
	for _, c := range []struct {
		name, yaml string
		optional   bool
	}{
		{"required", "stack:\n  database: off\n  events: rabbitmq\n", false},
		{"optional", "stack:\n  database: off\n  events:\n    use: rabbitmq\n    optional: true\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := source(t, c.yaml+"rabbitmq:\n  url: amqp://guest:guest@127.0.0.1:1/\n  exchange_name: authz\n")
			plan, err := stack.Resolve(p, src)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			log := slog.New(slog.DiscardHandler)
			s, err := stack.Start(ctx, plan, src, log, "svc")
			if !c.optional {
				if err == nil || !strings.Contains(err.Error(), "127.0.0.1:1") {
					t.Fatalf("required broker down: err = %v, want one naming the host", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("optional broker down stopped the start: %v", err)
			}
			defer s.Stop(context.Background(), log)
			v, _ := s.Value(stack.Events)
			bus, ok := v.(events.Bus)
			if !ok || bus == nil {
				t.Fatalf("optional events handle = %T, want a bus that keeps connecting", v)
			}
			if err := bus.Publish(context.Background(), "t", events.Event{ID: "x", Type: "t", Payload: []byte(`{}`)}); err == nil {
				t.Error("publish with no broker reported success")
			}
		})
	}
}
