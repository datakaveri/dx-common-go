package events

import (
	"fmt"
	"strings"
)

// Subscription is everything a bus needs to attach one consumer.
//
// Topic and Group are what Bus.Subscribe takes; the other fields are set by
// SubscribeOptions and say how to reach messages that an existing topology
// already routes somewhere: a service moving onto the bus keeps its queue,
// its bindings and its exchange, and so keeps every message already waiting.
type Subscription struct {
	// Topic is the routing name, and the default binding.
	Topic string
	// Group shares work between its members; distinct groups each see every
	// message.
	Group string
	// Queue is the durable queue to consume. Empty: "<group>.<topic>".
	Queue string
	// Bindings are the routing patterns the queue is bound with. Empty:
	// Topic alone. "*" matches one dot-separated word, "#" zero or more
	// (the RabbitMQ topic-exchange rules, which the in-memory bus follows).
	Bindings []string
	// Source is where the messages come from when it is not the bus's
	// default (on RabbitMQ, the exchange). Empty: the bus's default.
	Source string
	// Broadcast gives this subscriber a private queue instead of the group's
	// shared one, so every running copy of the service receives every
	// message. Its name starts with QueueName, and the bus adds what tells
	// the copies apart.
	//
	// The broker deletes a private queue when its subscriber disconnects, so
	// a message published while a copy is down is not kept for it, and there
	// is no dead-letter queue. Broadcast is for news every copy must hear at
	// once, such as "drop this entry from your cache"; work that must be done
	// once and survive a restart uses a group.
	Broadcast bool
}

// QueueName is the durable queue the subscription consumes.
func (s Subscription) QueueName() string {
	if s.Queue != "" {
		return s.Queue
	}
	return s.Group + "." + s.Topic
}

// Patterns are the routing patterns the subscription receives.
func (s Subscription) Patterns() []string {
	if len(s.Bindings) > 0 {
		return s.Bindings
	}
	return []string{s.Topic}
}

// SubscribeOption adjusts a Subscription.
type SubscribeOption func(*Subscription)

// Queue consumes the named durable queue instead of "<group>.<topic>".
func Queue(name string) SubscribeOption { return func(s *Subscription) { s.Queue = name } }

// Bind receives every routing pattern given instead of the topic name alone.
// Patterns follow the topic-exchange rules: "policy.*", "org.member.#".
func Bind(patterns ...string) SubscribeOption {
	return func(s *Subscription) { s.Bindings = append(s.Bindings, patterns...) }
}

// From receives from the named source instead of the bus's default (on
// RabbitMQ, the exchange).
func From(source string) SubscribeOption { return func(s *Subscription) { s.Source = source } }

// Broadcast delivers every message to every running copy of the service, each
// on a private queue that goes away with it (see Subscription.Broadcast).
// With Queue, the name given starts each copy's queue name.
func Broadcast() SubscribeOption { return func(s *Subscription) { s.Broadcast = true } }

// SubscriberWith is a Bus that honours SubscribeOptions. Both of the SDK's
// buses implement it; Bus itself stays as it is so a hand-written bus keeps
// compiling.
type SubscriberWith interface {
	SubscribeWith(s Subscription, h Handler) error
}

// Subscribe registers h with options, on any bus. With no options it is
// exactly b.Subscribe(topic, group, h).
func Subscribe(b Bus, topic, group string, h Handler, opts ...SubscribeOption) error {
	return subscribe(b, Subscription{Topic: topic, Group: group}, opts, h)
}

func subscribe(b Bus, s Subscription, opts []SubscribeOption, h Handler) error {
	for _, o := range opts {
		o(&s)
	}
	if sw, ok := b.(SubscriberWith); ok {
		return sw.SubscribeWith(s, h)
	}
	if len(opts) > 0 {
		// Ignoring a queue or binding would consume from the wrong place
		// silently; refusing is the only safe answer.
		return fmt.Errorf("events: %T does not support subscribe options (queue %q, bindings %v)",
			b, s.Queue, s.Bindings)
	}
	return b.Subscribe(s.Topic, s.Group, h)
}

// Matches reports whether routing name key matches pattern under the
// topic-exchange rules: words are separated by dots, "*" matches exactly one
// word and "#" matches zero or more.
func Matches(pattern, key string) bool {
	return match(strings.Split(pattern, "."), strings.Split(key, "."))
}

func match(p, k []string) bool {
	for len(p) > 0 {
		switch p[0] {
		case "#":
			if len(p) == 1 {
				return true
			}
			for i := 0; i <= len(k); i++ {
				if match(p[1:], k[i:]) {
					return true
				}
			}
			return false
		case "*":
			if len(k) == 0 {
				return false
			}
		default:
			if len(k) == 0 || k[0] != p[0] {
				return false
			}
		}
		p, k = p[1:], k[1:]
	}
	return len(k) == 0
}
