package s3

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestNormalizeEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		useSSL   bool
		want     string
	}{
		{name: "empty is AWS default", endpoint: "", useSSL: true, want: ""},
		{name: "bare host, no ssl", endpoint: "minio:9000", useSSL: false, want: "http://minio:9000"},
		{name: "bare host, ssl", endpoint: "minio:9000", useSSL: true, want: "https://minio:9000"},
		{name: "full http url kept verbatim", endpoint: "http://minio:9000", useSSL: true, want: "http://minio:9000"},
		{name: "full https url kept verbatim", endpoint: "https://s3.example.com", useSSL: false, want: "https://s3.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeEndpoint(tt.endpoint, tt.useSSL); got != tt.want {
				t.Fatalf("normalizeEndpoint(%q, %v) = %q, want %q", tt.endpoint, tt.useSSL, got, tt.want)
			}
		})
	}
}

func TestWithDelimiter(t *testing.T) {
	var o listOptions
	WithDelimiter("/")(&o)
	if o.delimiter != "/" {
		t.Fatalf("WithDelimiter did not set delimiter: got %q", o.delimiter)
	}
}

type codedErr string

func (e codedErr) Error() string     { return string(e) }
func (e codedErr) ErrorCode() string { return string(e) }

func TestIsNotFound(t *testing.T) {
	if !IsNotFound(fmt.Errorf("wrapped: %w", &types.NotFound{})) {
		t.Error("a wrapped NotFound must be recognised")
	}
	if !IsNotFound(&types.NoSuchKey{}) {
		t.Error("NoSuchKey must be recognised")
	}
	if !IsNotFound(fmt.Errorf("wrapped: %w", &types.NoSuchUpload{})) {
		t.Error("a wrapped NoSuchUpload must be recognised")
	}
	for _, code := range []string{"NotFound", "NoSuchKey", "NoSuchUpload"} {
		if !IsNotFound(fmt.Errorf("wrapped: %w", codedErr(code))) {
			t.Errorf("unmodeled ErrorCode %q must be recognised", code)
		}
	}
	for _, code := range []string{"NoSuchBucket", "AccessDenied"} {
		if IsNotFound(codedErr(code)) {
			t.Errorf("ErrorCode %q must not be treated as not-found", code)
		}
	}
	if IsNotFound(errors.New("connection refused")) || IsNotFound(nil) {
		t.Error("a transport failure is not a not-found")
	}
}

// Presigned URLs are signed over the host, so they must name the address the
// browser uses. Before PublicEndpoint, a service reaching MinIO as
// http://minio:9000 handed browsers URLs no browser could resolve.
func TestPresignedURLsNamePublicEndpoint(t *testing.T) {
	base := Config{
		Endpoint: "http://minio:9000", Region: "us-east-1", Bucket: "b",
		AccessKeyID: "k", SecretAccessKey: "s", ForcePathStyle: true,
	}
	tests := []struct {
		name     string
		public   string
		wantHost string
	}{
		{name: "unset keeps the service endpoint", public: "", wantHost: "minio:9000"},
		{name: "set names the public endpoint", public: "http://localhost:9002", wantHost: "localhost:9002"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			cfg.PublicEndpoint = tt.public
			c, err := NewClient(cfg)
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			for name, presign := range map[string]func() (string, error){
				"get":  func() (string, error) { return c.PresignGetURL(context.Background(), "k1", time.Minute) },
				"part": func() (string, error) { return c.PresignUploadPart(context.Background(), "k1", "u1", 1, time.Minute) },
			} {
				raw, err := presign()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				u, err := url.Parse(raw)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if u.Host != tt.wantHost {
					t.Errorf("%s URL host = %q, want %q (%s)", name, u.Host, tt.wantHost, raw)
				}
			}
		})
	}
}
