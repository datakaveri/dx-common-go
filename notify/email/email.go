// Package email publishes email notifications to the "email-notification"
// RabbitMQ queue. Exactly one consumer reads that queue in a deployment: the
// dx-controlplane email verticle or dx-notification-go. It resolves the
// recipients, renders the template and sends the mail over SMTP — Go services
// never talk to SMTP directly.
//
// Two message shapes exist:
//
//   - Event (event.go) is the platform contract, schemaVersion 2: the service
//     says what happened (emailType), to whom (recipientIds/recipientRoles) and
//     with what values (variables). Subjects, wording and addresses live in
//     dx-notification-go. Publish it with Sender. New code uses this.
//   - Request (this file) is the controlplane's legacy shape, kept so existing
//     publishers keep working. dx-notification-go still accepts it.
package email

import (
	"context"
	"fmt"

	"go.uber.org/zap"

	"github.com/datakaveri/dx-common-go/logging"
	pemail "github.com/datakaveri/dx-common-go/platform/email"
)

// Publisher is the minimal publishing capability the notifier needs.
// dx-common-go's messaging/rabbitmq.Client satisfies it; services with their
// own AMQP wrappers provide a one-line adapter.
type Publisher interface {
	PublishJSON(exchange, routingKey string, v any) error
}

// The message types live in platform/email; these names keep existing code
// building.
const (
	DefaultQueue       = pemail.DefaultQueue
	TemplateTypePath   = pemail.TemplateTypePath
	TemplateTypeInline = pemail.TemplateTypeInline
	SchemaVersion      = pemail.SchemaVersion
	RoleCosAdmin       = pemail.RoleCosAdmin
	MaxAttachments     = pemail.MaxAttachments
	MaxAttachmentBytes = pemail.MaxAttachmentBytes
)

type (
	// Request is platform/email.TemplateRequest.
	Request = pemail.TemplateRequest
	// Event is platform/email.Message.
	Event = pemail.Message
	// Entity is platform/email.Entity.
	Entity = pemail.Entity
	// Attachment is platform/email.Attachment.
	Attachment = pemail.Attachment
)

// Config controls the notifier.
type Config struct {
	// Enabled gates all sends; when false Send is a logged no-op so callers
	// never need their own flag checks.
	Enabled bool `mapstructure:"enabled"`
	// Queue is the RabbitMQ queue the controlplane email consumer reads. Used
	// only when Exchange is empty: the message then goes to the default
	// exchange with the queue name as routing key (the controlplane's way).
	Queue string `mapstructure:"queue"`
	// Exchange, when set, is where Sender publishes Events instead, with
	// RoutingKey (or each event's emailType) as routing key. The publisher
	// knows no queue — dx-notification-go reads its own queue, bound to this
	// exchange. Sender only publishes; whoever owns the topology creates the
	// exchange (a topic exchange, so consumers can bind with wildcards).
	Exchange string `mapstructure:"exchange"`
	// RoutingKey is the key events are published to Exchange with, like
	// auditing.routing_key; the consumer's binding_key must match it. Empty:
	// each event's emailType, so a consumer can bind per type or domain
	// ("marketplace.#").
	RoutingKey string `mapstructure:"routing_key"`
	// TemplateType / TemplateStructure are applied to requests that don't set
	// their own, so call sites stay template-agnostic.
	TemplateType      string `mapstructure:"template_type"`
	TemplateStructure string `mapstructure:"template_structure"`
}

// Notifier publishes email requests. Sends are best-effort: a failed publish
// is logged, never propagated as a request failure.
type Notifier struct {
	cfg    Config
	client Publisher
	logger *zap.Logger
}

// NewNotifier wraps an existing publisher. logger may be nil.
func NewNotifier[L logging.Compat](cfg Config, client Publisher, logger L) *Notifier {
	if cfg.Queue == "" {
		cfg.Queue = DefaultQueue
	}
	return &Notifier{cfg: cfg, client: client, logger: logging.AsZap(logger)}
}

// Send publishes req to the email queue. Returns an error only for invalid
// requests or when the notifier is enabled and the publish fails; disabled
// notifiers return nil immediately.
func (n *Notifier) Send(ctx context.Context, req Request) error {
	if n == nil || !n.cfg.Enabled {
		return nil
	}
	if req.TemplateType == "" {
		req.TemplateType = n.cfg.TemplateType
	}
	if req.TemplateStructure == "" {
		req.TemplateStructure = n.cfg.TemplateStructure
	}
	if err := req.Validate(); err != nil {
		return err
	}
	// Publish to the default exchange with the queue name as routing key —
	// the controlplane consumer reads the queue directly.
	if err := n.client.PublishJSON("", n.cfg.Queue, req); err != nil {
		n.logger.Error("email notification publish failed",
			zap.String("queue", n.cfg.Queue),
			zap.String("consumerUserId", req.ConsumerUserID),
			zap.Error(err))
		return fmt.Errorf("email: publish: %w", err)
	}
	return nil
}
