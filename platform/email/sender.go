// Package email sends e-mail notifications through the event bus.
//
// A service never talks to SMTP: it says what happened, to whom and with what
// values, and the notification service (dx-notification-go, or the Java
// controlplane's e-mail verticle) resolves addresses, renders the template and
// sends the mail. Two message shapes exist, and both travel byte for byte as
// they did before this package:
//
//   - Message, schemaVersion 2, the platform contract: Send and SendAsync. New
//     code uses this.
//   - TemplateRequest, the controlplane's older shape: SendTemplate. Kept for
//     the services whose mail the controlplane still sends.
//
// Messages go over the application's events.Bus (App.Events()), as raw
// messages to the configured exchange, or straight to the queue when no
// exchange is set:
//
//	mail := email.New(app.Cfg.Email, app.Events(), "dx-user-go", app.Logger)
//	mail.SendAsync(ctx, email.Message{EmailType: "user.account.created", RecipientIDs: []string{id}})
//
// Layer: L2 (edge). Depends on platform/events.
package email

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/datakaveri/dx-common-go/platform/events"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// asyncTimeout bounds a SendAsync publish, which runs after the request ends.
const asyncTimeout = 10 * time.Second

// Config is the `email:` block. The keys are the ones services use today.
type Config struct {
	// Enabled gates every send. Off: Send is a no-op, so callers never check
	// a flag of their own.
	Enabled bool `mapstructure:"enabled"`
	// Exchange, when set, is where messages go, with RoutingKey (or, when
	// that is empty, each message's emailType) as the routing key. The
	// notification service binds its own queue to it.
	Exchange string `mapstructure:"exchange"`
	// RoutingKey is a fixed routing key for Exchange.
	RoutingKey string `mapstructure:"routing_key"`
	// Queue receives the messages directly when Exchange is empty (the
	// controlplane's way). Default "email-notification". SendTemplate always
	// uses it.
	Queue string `mapstructure:"queue"`
	// TemplateType and TemplateStructure fill a TemplateRequest that sets
	// neither, so call sites stay template-agnostic.
	TemplateType      string `mapstructure:"template_type"`
	TemplateStructure string `mapstructure:"template_structure"`
}

// Sender sends e-mail notifications. A nil *Sender is disabled.
type Sender struct {
	cfg    Config
	bus    events.Bus
	source string
	log    *slog.Logger
	now    func() time.Time
	newID  func() string
}

// New builds a sender publishing on bus. source names the publishing service
// (Message.Source). A nil log logs to slog.Default(); a nil bus disables the
// sender, so a service without a broker can still build one.
func New(cfg Config, bus events.Bus, source string, log *slog.Logger) *Sender {
	if cfg.Queue == "" {
		cfg.Queue = DefaultQueue
	}
	if log == nil {
		log = slog.Default()
	}
	return &Sender{
		cfg: cfg, bus: bus, source: source, log: log,
		now:   func() time.Time { return time.Now().UTC() },
		newID: uuid.NewString,
	}
}

// Enabled reports whether sends do anything.
func (s *Sender) Enabled() bool { return s != nil && s.cfg.Enabled && s.bus != nil }

// Send fills the fields the sender owns (schema version, id, source, time,
// trace id), checks the message and publishes it. A message the notification
// service would reject is an error here, before it is sent.
func (s *Sender) Send(ctx context.Context, m Message) error {
	if !s.Enabled() {
		return nil
	}
	m = s.stamp(ctx, m)
	if err := m.Validate(); err != nil {
		return fmt.Errorf("email: invalid %s message: %w", m.EmailType, err)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("email: encode message: %w", err)
	}
	topic, dest := s.route(m.EmailType)
	e := events.Event{ID: m.EventID, Type: topic, Format: events.Raw, Destination: dest, Kind: m.EmailType,
		OccurredAt: m.OccurredAt, Payload: body}
	if err := s.bus.Publish(ctx, topic, e); err != nil {
		return fmt.Errorf("email: publish %s: %w", m.EmailType, err)
	}
	return nil
}

// SendAsync sends in the background, after the request that caused it has
// returned, and logs a failure. The message is copied first, so the caller
// may reuse its slices and maps.
func (s *Sender) SendAsync(ctx context.Context, m Message) {
	if !s.Enabled() {
		return
	}
	m = s.stamp(ctx, m)
	m.RecipientIDs = slices.Clone(m.RecipientIDs)
	m.RecipientRoles = slices.Clone(m.RecipientRoles)
	m.Attachments = slices.Clone(m.Attachments)
	m.Variables = maps.Clone(m.Variables)
	if m.Entity != nil {
		entity := *m.Entity
		m.Entity = &entity
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, asyncTimeout)
		defer cancel()
		if err := s.Send(ctx, m); err != nil {
			s.log.WarnContext(ctx, "email notification not published",
				slog.String("email_type", m.EmailType), slog.String("event_id", m.EventID), dxlog.Err(err))
		}
	}()
}

// SendTemplate publishes a controlplane template request to the queue.
// Template type and structure default from Config.
func (s *Sender) SendTemplate(ctx context.Context, r TemplateRequest) error {
	if !s.Enabled() {
		return nil
	}
	if r.TemplateType == "" {
		r.TemplateType = s.cfg.TemplateType
	}
	if r.TemplateStructure == "" {
		r.TemplateStructure = s.cfg.TemplateStructure
	}
	if err := r.Validate(); err != nil {
		return err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("email: encode request: %w", err)
	}
	e := events.Event{Type: s.cfg.Queue, Format: events.Raw, Destination: events.Direct, Payload: body}
	if err := s.bus.Publish(ctx, s.cfg.Queue, e); err != nil {
		s.log.ErrorContext(ctx, "email notification publish failed",
			slog.String("queue", s.cfg.Queue), slog.String("consumer_user_id", r.ConsumerUserID), dxlog.Err(err))
		return fmt.Errorf("email: publish: %w", err)
	}
	return nil
}

// route is where a message goes: the exchange with the fixed routing key or
// the message's type, or straight to the queue.
func (s *Sender) route(emailType string) (topic, dest string) {
	if s.cfg.Exchange != "" {
		if s.cfg.RoutingKey != "" {
			return s.cfg.RoutingKey, s.cfg.Exchange
		}
		return emailType, s.cfg.Exchange
	}
	return s.cfg.Queue, events.Direct
}

func (s *Sender) stamp(ctx context.Context, m Message) Message {
	m.SchemaVersion = SchemaVersion
	if m.EventID == "" {
		m.EventID = s.newID()
	}
	if m.Source == "" {
		m.Source = s.source
	}
	if m.OccurredAt.IsZero() {
		m.OccurredAt = s.now()
	}
	if m.TraceID == "" {
		if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
			m.TraceID = sc.TraceID().String()
		}
	}
	return m
}
