package s3_test

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/storage"
	"github.com/datakaveri/dx-common-go/platform/storage/s3"
	"github.com/datakaveri/dx-common-go/platform/storage/storagetest"
)

// TestConformance runs the shared suite against a real S3-compatible server
// when DX_TEST_S3_ENDPOINT is set (e.g. a MinIO at 127.0.0.1:9000, with
// DX_TEST_S3_ACCESS_KEY, DX_TEST_S3_SECRET_KEY and an existing DX_TEST_S3_BUCKET).
func TestConformance(t *testing.T) {
	endpoint := os.Getenv("DX_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("DX_TEST_S3_ENDPOINT not set")
	}
	storagetest.Run(t, func(t *testing.T) storage.Store {
		s, err := s3.Open(s3.Config{
			Endpoint: endpoint, Bucket: os.Getenv("DX_TEST_S3_BUCKET"),
			AccessKeyID: os.Getenv("DX_TEST_S3_ACCESS_KEY"), SecretAccessKey: os.Getenv("DX_TEST_S3_SECRET_KEY"),
			ForcePathStyle: true,
		})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		return s
	})
}

// The driver copies its Config into the older client field by field, so a
// field it forgets is silently ignored. This pins that public_endpoint
// reaches the presigner: signing is offline, so no server is needed.
func TestPresignedURLsNamePublicEndpoint(t *testing.T) {
	base := s3.Config{
		Endpoint: "http://minio:9000", Bucket: "b",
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
			st, err := s3.Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			for name, presign := range map[string]func() (string, error){
				"get": func() (string, error) { return st.PresignGet(context.Background(), "k1", time.Minute) },
				"put": func() (string, error) {
					return st.PresignPut(context.Background(), "k1", "text/plain", time.Minute)
				},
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
