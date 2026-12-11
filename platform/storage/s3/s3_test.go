package s3_test

import (
	"os"
	"testing"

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
