package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
)

// newID returns a random event id.
//
// Random, not sequential: ids are used for consumer-side deduplication across
// replicas, so they must not collide and must not be guessable enough to be
// forged into a dedup table by a hostile producer.
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing means the platform is unusable; a degraded id
		// would silently break deduplication, which is worse than the panic.
		panic("events: cannot read random bytes: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Memory is an in-process Bus.
//
// Its purpose is testing a real handler against a real bus with no broker: a
// service's subscription wiring, decoding, version check and idempotency all
// execute exactly as they will in production.
//
// It delivers SYNCHRONOUSLY, inside Publish. That is deliberate for a test
// bus — an asynchronous one turns every assertion into a sleep or a channel
// dance, which is how event tests become flaky. It also means Memory is not a
// production transport: there is no persistence, no retry and no cross-process
// delivery, and it says so rather than pretending.
type Memory struct {
	mu   sync.RWMutex
	subs []subscription
}

type subscription struct {
	queue    string
	patterns []string
	h        Handler
}

// NewMemory builds an in-process bus.
func NewMemory() *Memory { return &Memory{} }

// Publish delivers to every queue bound to the topic.
//
// One handler per queue, mirroring the real semantics: members of a group
// share one queue and therefore the work, distinct groups each have their own
// queue and see the message. With one handler per group registered — the
// normal case in a test — that is one delivery each.
//
// A Raw event is delivered as a broker would deliver it: Payload alone, Type
// set to the topic, no version. Destinations and sources are ignored: there
// is one bus.
func (m *Memory) Publish(ctx context.Context, topic string, e Event) error {
	m.mu.RLock()
	subs := append([]subscription(nil), m.subs...)
	m.mu.RUnlock()

	if e.Format == Raw {
		e = Event{ID: e.ID, Type: topic, Format: Raw, Kind: e.Kind, Payload: e.Payload}
	}
	e.Destination = ""
	seen := make(map[string]bool, len(subs))
	for _, s := range subs {
		if seen[s.queue] || !s.matches(topic) {
			continue // queue members share the work; deliver once per queue
		}
		seen[s.queue] = true
		if err := s.h(ctx, e); err != nil {
			// Surfaced, not swallowed: a test asserting a handler failed must
			// be able to see it. A real transport would retry or DLQ instead.
			return err
		}
	}
	return nil
}

func (s subscription) matches(topic string) bool {
	for _, p := range s.patterns {
		if Matches(p, topic) {
			return true
		}
	}
	return false
}

// Subscribe registers a handler for a topic and group.
func (m *Memory) Subscribe(topic, group string, h Handler) error {
	return m.SubscribeWith(Subscription{Topic: topic, Group: group}, h)
}

// SubscribeWith registers a handler for a subscription with options: its
// queue decides which handlers share the work, its bindings which topics
// reach it (with the topic-exchange wildcard rules). A broadcast
// subscription gets a queue of its own, so it receives every message even
// when another handler subscribed with the same group and queue.
func (m *Memory) SubscribeWith(s Subscription, h Handler) error {
	queue := s.QueueName()
	if s.Broadcast {
		queue += "." + newID()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subs = append(m.subs, subscription{queue: queue, patterns: s.Patterns(), h: h})
	return nil
}

// Close drops every subscription.
func (m *Memory) Close() error {
	m.mu.Lock()
	m.subs = nil
	m.mu.Unlock()
	return nil
}
