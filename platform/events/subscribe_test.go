package events_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/events"
)

func TestMatchesFollowsTopicExchangeRules(t *testing.T) {
	tests := []struct {
		pattern, key string
		want         bool
	}{
		{"policy.create", "policy.create", true},
		{"policy.create", "policy.delete", false},
		{"policy.*", "policy.create", true},
		{"policy.*", "policy.create.v2", false},
		{"policy.*", "policy", false},
		{"org.member.#", "org.member", true},
		{"org.member.#", "org.member.added", true},
		{"org.member.#", "org.member.added.late", true},
		{"#", "anything.at.all", true},
		{"#.removed", "org.member.removed", true},
		{"#.removed", "org.member.added", false},
		{"*.member.*", "org.member.added", true},
		{"##", "##", true}, // dx-user-go's app-revocation key, a literal word here
	}
	for _, tt := range tests {
		if got := events.Matches(tt.pattern, tt.key); got != tt.want {
			t.Errorf("Matches(%q, %q) = %v, want %v", tt.pattern, tt.key, got, tt.want)
		}
	}
}

type orgMessage struct {
	Action         string `json:"action"`
	OrganisationID string `json:"organisation_id"`
}

// A raw topic keeps an existing contract: the subscriber still gets the typed
// payload, and the event says it travelled without an envelope.
func TestRawTopicRoundTrip(t *testing.T) {
	bus := events.NewMemory()
	topic := events.NewTopic[orgMessage]("org.member.added").Raw().To("authz")

	var got orgMessage
	var format events.Format
	if err := events.Subscribe(bus, topic.Name(), "authz", func(ctx context.Context, e events.Event) error {
		format = e.Format
		return json.Unmarshal(e.Payload, &got)
	}); err != nil {
		t.Fatal(err)
	}
	want := orgMessage{Action: "added", OrganisationID: "org-1"}
	if err := topic.Publish(context.Background(), bus, want); err != nil {
		t.Fatal(err)
	}
	if got != want || format != events.Raw {
		t.Errorf("got %+v (format %q), want %+v (raw)", got, format, want)
	}
}

// A typed subscriber on a raw topic reads both shapes: a producer that moves
// to the envelope does not break it.
func TestRawTopicSubscriberReadsEnvelopeToo(t *testing.T) {
	bus := events.NewMemory()
	raw := events.NewTopic[orgMessage]("org.member.added").Raw()
	enveloped := events.NewTopic[orgMessage]("org.member.added")

	var n int
	if err := raw.Subscribe(bus, "authz", func(context.Context, orgMessage) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := raw.Publish(ctx, bus, orgMessage{Action: "added"}); err != nil {
		t.Fatal(err)
	}
	if err := enveloped.Publish(ctx, bus, orgMessage{Action: "added"}); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("deliveries = %d, want 2 (one raw, one envelope)", n)
	}
}

// Bindings decide which topics reach a subscription; the queue decides who
// shares the work.
func TestSubscribeOptionsOnMemory(t *testing.T) {
	bus := events.NewMemory()
	var policy, members, shared int
	count := func(n *int) events.Handler {
		return func(context.Context, events.Event) error { *n++; return nil }
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(events.Subscribe(bus, "policy", "authz", count(&policy), events.Bind("policy.*")))
	must(events.Subscribe(bus, "org", "authz", count(&members), events.Bind("org.member.#")))
	// Two members of one existing queue: one delivery between them.
	must(events.Subscribe(bus, "x", "a", count(&shared), events.Queue("audit-messages"), events.Bind("#")))
	must(events.Subscribe(bus, "x", "b", count(&shared), events.Queue("audit-messages"), events.Bind("#")))

	ctx := context.Background()
	for _, key := range []string{"policy.create", "policy.delete", "org.member.added", "item.created"} {
		must(bus.Publish(ctx, key, events.Event{ID: key, Type: key, Version: 1, Payload: json.RawMessage(`{}`)}))
	}
	if policy != 2 || members != 1 || shared != 4 {
		t.Errorf("policy=%d members=%d shared=%d, want 2, 1, 4", policy, members, shared)
	}
}

// Broadcast subscribers each receive every message, even with the same group
// and queue, where group members share one delivery between them.
func TestBroadcastReachesEverySubscriberOnMemory(t *testing.T) {
	bus := events.NewMemory()
	var first, second, shared int
	count := func(n *int) events.Handler {
		return func(context.Context, events.Event) error { *n++; return nil }
	}
	for _, sub := range []struct {
		n    *int
		opts []events.SubscribeOption
	}{
		{&first, []events.SubscribeOption{events.Queue("gw.revocations"), events.Broadcast()}},
		{&second, []events.SubscribeOption{events.Queue("gw.revocations"), events.Broadcast()}},
		{&shared, []events.SubscribeOption{events.Queue("gw.revocations")}},
		{&shared, []events.SubscribeOption{events.Queue("gw.revocations")}},
	} {
		if err := events.Subscribe(bus, "appid.revoked", "gw", count(sub.n), sub.opts...); err != nil {
			t.Fatal(err)
		}
	}
	if err := bus.Publish(context.Background(), "appid.revoked",
		events.Event{ID: "1", Type: "appid.revoked", Version: 1, Payload: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if first != 1 || second != 1 || shared != 1 {
		t.Errorf("first=%d second=%d shared=%d, want 1 each", first, second, shared)
	}
}

// bareBus implements only Bus.
type bareBus struct{ events.Bus }

func (bareBus) Subscribe(string, string, events.Handler) error { return nil }

// A bus that cannot honour an option must say so: consuming from the wrong
// queue silently is the failure this prevents.
func TestOptionsOnABusWithoutSupportAreRefused(t *testing.T) {
	h := func(context.Context, events.Event) error { return nil }
	if err := events.Subscribe(bareBus{}, "t", "g", h); err != nil {
		t.Errorf("no options: %v", err)
	}
	if err := events.Subscribe(bareBus{}, "t", "g", h, events.Queue("existing")); err == nil {
		t.Fatal("options on a bus without SubscribeWith were accepted")
	}
}

func TestSubscriptionDefaults(t *testing.T) {
	s := events.Subscription{Topic: "policy.created", Group: "authz-sync"}
	if s.QueueName() != "authz-sync.policy.created" {
		t.Errorf("queue = %q", s.QueueName())
	}
	if p := s.Patterns(); len(p) != 1 || p[0] != "policy.created" {
		t.Errorf("patterns = %v", p)
	}
}
