package email

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// SchemaVersion is the version of Message. A message without a schemaVersion is
// the controlplane's legacy Request.
const SchemaVersion = 2

// RoleCosAdmin addresses the platform's cos admins. Publishers never know who
// they are: dx-notification-go turns the role into addresses from its own
// config.
const RoleCosAdmin = "COS_ADMIN"

// Limits that keep one message bounded. They are generous for every email the
// platform sends; a value past them is a publisher bug, not a long email.
const (
	maxRecipients    = 100
	maxVariables     = 100
	maxVariableKey   = 64
	maxVariableValue = 8 << 10

	// Attachment limits per event; the notification service may enforce lower ones.
	MaxAttachments     = 5
	MaxAttachmentBytes = 25 << 20
	maxFileName        = 200
)

// emailTypePattern is "<domain>.<thing>.<event>[.<more>]": lowercase segments
// of letters, digits and underscores, at least three of them, e.g.
// "org.join_request.submitted" or "marketplace.mor_application.decided".
var emailTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){2,}$`)

// contentTypePattern matches a media type without parameters.
var contentTypePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/[a-z0-9][a-z0-9!#$&^_.+-]*$`)

// sha256Pattern matches a lowercase hex SHA-256.
var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// variableKeyPattern is a camelCase-friendly identifier usable from a template
// as {{.Vars.key}}.
var variableKeyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// Entity names what an email is about, e.g. {Type: "org_join_request", ID: …}.
// It is not shown in the mail by itself; templates use it for links, and the
// notification service for logs and its send log.
type Entity struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Attachment is a file passed by link (e.g. a presigned URL), never inline.
// The notification service downloads it and verifies Size and SHA256; if it
// cannot, the email is sent without it.
type Attachment struct {
	URL         string `json:"url"`         // absolute http(s) URL
	FileName    string `json:"fileName"`    // name shown to the recipient
	ContentType string `json:"contentType"` // e.g. "application/pdf"
	Size        int64  `json:"size"`        // bytes
	SHA256      string `json:"sha256"`      // lowercase hex
}

// Validate checks one attachment.
func (a Attachment) Validate() error {
	var errs []error
	u, err := url.Parse(a.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		errs = append(errs, errors.New("url must be an absolute http(s) URL without credentials"))
	}
	if !validFileName(a.FileName) {
		errs = append(errs, fmt.Errorf("fileName must be 1-%d printable characters with no path separator", maxFileName))
	}
	if !contentTypePattern.MatchString(a.ContentType) {
		errs = append(errs, fmt.Errorf("contentType %q must be a bare media type such as application/pdf", a.ContentType))
	}
	if a.Size <= 0 || a.Size > MaxAttachmentBytes {
		errs = append(errs, fmt.Errorf("size must be 1-%d bytes", MaxAttachmentBytes))
	}
	if !sha256Pattern.MatchString(a.SHA256) {
		errs = append(errs, errors.New("sha256 must be 64 lowercase hex characters"))
	}
	return errors.Join(errs...)
}

func validFileName(s string) bool {
	if s == "" || len(s) > maxFileName || s == "." || s == ".." || strings.ContainsAny(s, `/\";`) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// Message is the platform's e-mail notification message (schemaVersion 2).
//
// It says what happened, for whom, and with what values — never how the mail
// reads or where it goes: the subject, salutation, body and footer come from
// dx-notification-go's catalogue, and addresses and names from Keycloak (users)
// or its config (roles). So it carries no email address, no name, no subject
// and no HTML.
type Message struct {
	SchemaVersion int `json:"schemaVersion"`
	// EventID is unique per message (a UUID). The consumer uses it to drop
	// redeliveries; Sender fills it when empty.
	EventID string `json:"eventId"`
	// EmailType selects the template, e.g. "org.join_request.submitted".
	EmailType string `json:"emailType"`
	// Source is the publishing service, e.g. "dx-marketplace".
	Source string `json:"source"`
	// OccurredAt is when the event happened, not when the mail goes out.
	OccurredAt time.Time `json:"occurredAt"`

	// ActorID is the Keycloak user id of whoever triggered the event — the
	// requester, the approver. Empty for system events (a scheduler, a
	// webhook). The actor is mentioned in the mail, not mailed.
	ActorID string `json:"actorId,omitempty"`
	// RecipientIDs are Keycloak user ids, each mailed separately. The
	// publisher resolves domain recipients itself (the org admin of X, the
	// owner of a MOR).
	RecipientIDs []string `json:"recipientIds,omitempty"`
	// RecipientRoles are platform-wide recipients resolved by the notification
	// service from its config. Only RoleCosAdmin exists today.
	RecipientRoles []string `json:"recipientRoles,omitempty"`

	Entity *Entity `json:"entity,omitempty"`
	// Variables are the domain values the template shows: plain text, never
	// HTML (they are escaped when rendered).
	Variables map[string]string `json:"variables,omitempty"`
	// TraceID is the trace of the request that caused the event, for logs.
	TraceID string `json:"traceId,omitempty"`
	// Attachments are optional; older consumers ignore them.
	Attachments []Attachment `json:"attachments,omitempty"`
}

// Validate checks the event as the notification service will. A publisher
// gets the error at publish time instead of a silently dropped email.
func (e Message) Validate() error {
	var errs []error
	if e.SchemaVersion != SchemaVersion {
		errs = append(errs, fmt.Errorf("schemaVersion must be %d", SchemaVersion))
	}
	if strings.TrimSpace(e.EventID) == "" {
		errs = append(errs, errors.New("eventId is required"))
	}
	if !emailTypePattern.MatchString(e.EmailType) {
		errs = append(errs, fmt.Errorf("emailType %q must look like <domain>.<thing>.<event> (lowercase, dot-separated)", e.EmailType))
	}
	if strings.TrimSpace(e.Source) == "" {
		errs = append(errs, errors.New("source is required"))
	}
	if e.OccurredAt.IsZero() {
		errs = append(errs, errors.New("occurredAt is required"))
	}

	n := len(e.RecipientIDs) + len(e.RecipientRoles)
	switch {
	case n == 0:
		errs = append(errs, errors.New("at least one of recipientIds or recipientRoles is required"))
	case n > maxRecipients:
		errs = append(errs, fmt.Errorf("at most %d recipients", maxRecipients))
	}
	for _, id := range e.RecipientIDs {
		if strings.TrimSpace(id) == "" {
			errs = append(errs, errors.New("recipientIds must not contain an empty id"))
			break
		}
	}
	for _, r := range e.RecipientRoles {
		if strings.TrimSpace(r) == "" {
			errs = append(errs, errors.New("recipientRoles must not contain an empty role"))
			break
		}
	}

	if e.Entity != nil && (strings.TrimSpace(e.Entity.Type) == "" || strings.TrimSpace(e.Entity.ID) == "") {
		errs = append(errs, errors.New("entity needs both type and id"))
	}

	if len(e.Variables) > maxVariables {
		errs = append(errs, fmt.Errorf("at most %d variables", maxVariables))
	}
	for k, v := range e.Variables {
		if len(k) > maxVariableKey || !variableKeyPattern.MatchString(k) {
			errs = append(errs, fmt.Errorf("variable name %q must be an identifier of at most %d characters", k, maxVariableKey))
		}
		if len(v) > maxVariableValue {
			errs = append(errs, fmt.Errorf("variable %q is longer than %d bytes", k, maxVariableValue))
		}
	}

	if len(e.Attachments) > MaxAttachments {
		errs = append(errs, fmt.Errorf("at most %d attachments", MaxAttachments))
	}
	for i, a := range e.Attachments {
		if err := a.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("attachments[%d]: %w", i, err))
		}
	}
	return errors.Join(errs...)
}
