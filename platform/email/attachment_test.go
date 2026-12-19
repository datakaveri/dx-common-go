package email

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validAttachment() Attachment {
	return Attachment{
		URL:         "https://minio.example.org/reports/a.pdf?X-Amz-Signature=abc",
		FileName:    "pending-access-2026-12-15.pdf",
		ContentType: "application/pdf",
		Size:        1234,
		SHA256:      strings.Repeat("ab", 32),
	}
}

func messageWith(atts ...Attachment) Message {
	return Message{
		SchemaVersion: SchemaVersion, EventID: "e1", EmailType: "report.pending_access.generated",
		Source: "dx-report-go", OccurredAt: time.Now(), RecipientIDs: []string{"u1"},
		Attachments: atts,
	}
}

func TestAttachmentValid(t *testing.T) {
	if err := messageWith(validAttachment()).Validate(); err != nil {
		t.Fatalf("valid attachment rejected: %v", err)
	}
	local := validAttachment()
	local.URL = "http://localhost:9000/reports/a.pdf"
	if err := local.Validate(); err != nil {
		t.Fatalf("http URL rejected: %v", err)
	}
}

func TestAttachmentInvalid(t *testing.T) {
	cases := map[string]func(*Attachment){
		"relative url":       func(a *Attachment) { a.URL = "/reports/a.pdf" },
		"file scheme":        func(a *Attachment) { a.URL = "file:///etc/passwd" },
		"credentials in url": func(a *Attachment) { a.URL = "https://u:p@minio.example.org/a.pdf" },
		"empty name":         func(a *Attachment) { a.FileName = "" },
		"path in name":       func(a *Attachment) { a.FileName = "../a.pdf" },
		"backslash in name":  func(a *Attachment) { a.FileName = `a\b.pdf` },
		"control in name":    func(a *Attachment) { a.FileName = "a\r\nb.pdf" },
		"long name":          func(a *Attachment) { a.FileName = strings.Repeat("a", maxFileName+1) },
		"content type param": func(a *Attachment) { a.ContentType = "application/pdf; charset=x" },
		"no subtype":         func(a *Attachment) { a.ContentType = "pdf" },
		"zero size":          func(a *Attachment) { a.Size = 0 },
		"too big":            func(a *Attachment) { a.Size = MaxAttachmentBytes + 1 },
		"upper-case sha":     func(a *Attachment) { a.SHA256 = strings.Repeat("AB", 32) },
		"short sha":          func(a *Attachment) { a.SHA256 = "abc" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			a := validAttachment()
			mutate(&a)
			err := messageWith(a).Validate()
			if err == nil || !strings.Contains(err.Error(), "attachments[0]") {
				t.Fatalf("want an attachments[0] error, got %v", err)
			}
		})
	}
}

func TestTooManyAttachments(t *testing.T) {
	atts := make([]Attachment, MaxAttachments+1)
	for i := range atts {
		atts[i] = validAttachment()
	}
	if err := messageWith(atts...).Validate(); err == nil {
		t.Fatal("want an error for too many attachments")
	}
}

func TestAttachmentsOmittedWhenEmpty(t *testing.T) {
	b, err := json.Marshal(messageWith())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "attachments") {
		t.Fatalf("empty attachments must be omitted: %s", b)
	}
}
