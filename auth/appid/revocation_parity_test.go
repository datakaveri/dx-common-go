package appid_test

// Parity with the legacy revocation listener: both read Java's revocation
// exchange the same way and clear the same apps. Delete with the legacy
// listener (roadmap Phase 6).

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/datakaveri/dx-common-go/auth/appid"
	"github.com/datakaveri/dx-common-go/dxtest/containers"
	"github.com/datakaveri/dx-common-go/platform/profile/dxappid"
)

// recorder is a cache that records which apps it was told to drop.
type recorder struct {
	mu  sync.Mutex
	ids []string
}

func (r *recorder) Invalidate(appID string) {
	r.mu.Lock()
	r.ids = append(r.ids, appID)
	r.mu.Unlock()
}

func (r *recorder) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ids)
}

// java publishes the way Java's revocation publisher does: a bare JSON body
// on the exchange with routing key "##".
type java struct {
	t        *testing.T
	ch       *amqp091.Channel
	exchange string
}

func newJava(t *testing.T, url, exchange string) *java {
	t.Helper()
	conn, err := amqp091.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	return &java{t: t, ch: ch, exchange: exchange}
}

// declare creates the exchange as its owner does (topic, durable).
func (j *java) declare() {
	j.t.Helper()
	if err := j.ch.ExchangeDeclare(j.exchange, "topic", true, false, false, false, nil); err != nil {
		j.t.Fatal(err)
	}
}

func (j *java) publish(body string) {
	j.t.Helper()
	err := j.ch.PublishWithContext(context.Background(), j.exchange, "##", false, false,
		amqp091.Publishing{ContentType: "application/json", Body: []byte(body)})
	if err != nil {
		j.t.Fatal(err)
	}
}

// exists reports whether the exchange is on the broker, asking on a channel
// of its own (a failed passive declare closes the channel it ran on).
func exists(t *testing.T, url, exchange string) bool {
	t.Helper()
	conn, err := amqp091.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	return ch.ExchangeDeclarePassive(exchange, "topic", true, false, false, false, nil) == nil
}

// startBoth runs the legacy and the new listener against one exchange, each
// with its own recorder, until the test ends.
func startBoth(t *testing.T, url, exchange string) (legacy, platform *recorder) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })

	legacy, platform = &recorder{}, &recorder{}
	cfg := appid.RevocationConfig{URL: url, Exchange: exchange}
	wg.Add(2)
	go func() {
		defer wg.Done()
		appid.NewRevocationConsumer("parity.legacy.", slog.New(slog.DiscardHandler), legacy).Run(ctx, cfg)
	}()
	go func() {
		defer wg.Done()
		dxappid.NewRevocationConsumer("parity.platform.", nil, platform).
			Run(ctx, dxappid.RevocationConfig{URL: cfg.URL, Exchange: cfg.Exchange})
	}()
	return legacy, platform
}

// warmUp publishes a probe until both listeners have it, so the messages
// that follow find both queues bound, then forgets the probes.
func warmUp(t *testing.T, j *java, legacy, platform *recorder) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !slices.Contains(legacy.seen(), "warm-up") || !slices.Contains(platform.seen(), "warm-up") {
		if time.Now().After(deadline) {
			t.Fatalf("listeners not consuming: legacy %v, platform %v", legacy.seen(), platform.seen())
		}
		j.publish(`{"appId":"warm-up"}`)
		time.Sleep(200 * time.Millisecond)
	}
	for _, r := range []*recorder{legacy, platform} {
		r.mu.Lock()
		r.ids = nil
		r.mu.Unlock()
	}
}

// waitBoth waits until both recorders hold want, then checks they hold
// exactly want, in order.
func waitBoth(t *testing.T, legacy, platform *recorder, want []string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for len(legacy.seen()) < len(want) || len(platform.seen()) < len(want) {
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // room for anything that should not arrive
	if got := legacy.seen(); !slices.Equal(got, want) {
		t.Errorf("legacy dropped %v, want %v", got, want)
	}
	if got := platform.seen(); !slices.Equal(got, want) {
		t.Errorf("platform dropped %v, want %v", got, want)
	}
}

// The same revocations clear the same apps; the messages Java's handler
// ignores (blank, missing or non-string appId, not JSON) clear nothing and
// do not stop either listener. No exchange is configured, so both use the
// default, Java's "revoked-appid".
func TestRevocationListenersAgree(t *testing.T) {
	url := containers.RabbitMQURL(t)
	j := newJava(t, url, "revoked-appid")
	j.declare()
	legacy, platform := startBoth(t, url, "")
	warmUp(t, j, legacy, platform)

	for _, body := range []string{
		`{"appId":"app-1"}`,
		`not json`,
		`{}`,
		`{"appId":"  "}`,
		`{"appId":5}`,
		`{"appId":"app-2","extra":true}`,
	} {
		j.publish(body)
	}
	waitBoth(t, legacy, platform, []string{"app-1", "app-2"})
}

// Neither listener creates Java's exchange when it is missing; both start
// receiving once Java declares it.
func TestRevocationListenersWaitForTheExchange(t *testing.T) {
	url := containers.RabbitMQURL(t)
	const exchange = "parity-late-revoked-appid"
	legacy, platform := startBoth(t, url, exchange)
	time.Sleep(2 * time.Second) // both have tried to set up at least once
	if exists(t, url, exchange) {
		t.Fatal("a listener created the exchange")
	}

	j := newJava(t, url, exchange)
	j.declare()
	warmUp(t, j, legacy, platform) // the listeners retry their setup
	j.publish(`{"appId":"app-late"}`)
	waitBoth(t, legacy, platform, []string{"app-late"})
}

// An empty URL turns the listener off at once, as before.
func TestRevocationListenerDefaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		dxappid.NewRevocationConsumer("x.", nil).Run(ctx, dxappid.RevocationConfig{})
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Run with no URL did not return at once")
	}
}

// Every running copy hears every revocation, with either listener: two copies
// of each, started with the same queue prefix as copies of one service are,
// all drop the app. A queue shared between copies would hand the message to
// one of them only.
func TestEveryCopyHearsEveryRevocation(t *testing.T) {
	url := containers.RabbitMQURL(t)
	const exchange = "parity-copies-revoked-appid"
	j := newJava(t, url, exchange)
	j.declare()
	legacyA, platformA := startBoth(t, url, exchange)
	legacyB, platformB := startBoth(t, url, exchange)
	warmUp(t, j, legacyA, platformA)
	warmUp(t, j, legacyB, platformB)

	j.publish(`{"appId":"app-1"}`)
	waitBoth(t, legacyA, platformA, []string{"app-1"})
	waitBoth(t, legacyB, platformB, []string{"app-1"})
}
