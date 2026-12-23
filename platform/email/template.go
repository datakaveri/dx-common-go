package email

import (
	"errors"
	"fmt"
	"strings"
)

// DefaultQueue matches the controlplane's default emailQueue config.
const DefaultQueue = "email-notification"

// Template types understood by the Java TemplateRef.Type enum.
const (
	TemplateTypePath   = "PATH"   // templateStructure is a classpath resource path
	TemplateTypeInline = "INLINE" // templateStructure is raw HTML
)

// TemplateRequest mirrors org.cdpg.dx.email.model.EmailRequest. ConsumerUserID,
// TemplateType, TemplateStructure and IsCreated are required by the Java side;
// the rest are template-dependent.
type TemplateRequest struct {
	ConsumerUserID    string `json:"consumerUserId"`
	TemplateType      string `json:"templateType"`      // PATH | INLINE
	TemplateStructure string `json:"templateStructure"` // resource path or raw HTML
	IsCreated         bool   `json:"isCreated"`
	ProviderUserID    string `json:"providerUserId,omitempty"`
	AssetType         string `json:"assetType,omitempty"`
	ItemID            string `json:"itemId,omitempty"`
	ShortDescription  string `json:"shortDescription,omitempty"`
	Status            string `json:"status,omitempty"`
	AssetName         string `json:"assetName,omitempty"`
	ExpiryAt          string `json:"expiryAt,omitempty"`
	// Subject is the mail's subject line. Go-only and optional: Java's
	// controlplane sends SMTP itself with its own subject, and its queue
	// consumer (EmailRequest.fromJson) ignores the field. dx-notification-go
	// uses it when set (F39 delegations, Ankit 2026-11-03).
	Subject string `json:"subject,omitempty"`
}

// Validate reports a request the controlplane would reject.
func (r TemplateRequest) Validate() error {
	if r.ConsumerUserID == "" {
		return errors.New("email: consumerUserId is required")
	}
	if r.TemplateType != TemplateTypePath && r.TemplateType != TemplateTypeInline {
		return fmt.Errorf("email: templateType must be %s or %s", TemplateTypePath, TemplateTypeInline)
	}
	if r.TemplateStructure == "" {
		return errors.New("email: templateStructure is required")
	}
	if r.TemplateType == TemplateTypePath && (strings.Contains(r.TemplateStructure, "..") || strings.ContainsAny(r.TemplateStructure, "\r\n\x00")) {
		return errors.New("email: templateStructure path must not contain '..' or control characters")
	}
	if strings.ContainsAny(r.Subject, "\r\n\x00") {
		return errors.New("email: subject must not contain CR/LF or NUL characters")
	}
	return nil
}
