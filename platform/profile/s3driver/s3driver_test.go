package s3driver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/profile"
	"github.com/datakaveri/dx-common-go/platform/profile/s3driver"
	"github.com/datakaveri/dx-common-go/platform/stack"
)

func source(t *testing.T, yaml string) *config.Source {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := config.Open(config.Options{Paths: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// TestAddedToAProfile: With links both drivers and removes the "(opt-in)"
// suggestion; the documented custom profile turns MinIO on by default.
func TestAddedToAProfile(t *testing.T) {
	p := profile.Plain().With(s3driver.MinIO, s3driver.S3)
	if got := strings.Join(p.DriverNames(stack.Storage), ","); got != "memory,minio,s3" {
		t.Errorf("storage drivers = %s", got)
	}
	p3dx := profile.Plain().Named("p3dx").With(s3driver.MinIO).Enable(stack.Storage, "minio")
	plan, err := stack.Resolve(p3dx, source(t, "stack:\n  database: off\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Running(stack.Storage) || strings.Contains(plan.String(), "minio (opt-in)") {
		t.Errorf("plan:\n%s", plan)
	}
}

// TestBucketIsRequired: an incomplete minio block is refused before
// anything is opened, and the error says what to set.
func TestBucketIsRequired(t *testing.T) {
	plan, err := stack.Resolve(profile.Plain().With(s3driver.MinIO), source(t, "stack:\n  database: off\n  storage: minio\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = plan.CheckConfig(source(t, ""))
	if err == nil || !strings.Contains(err.Error(), "storage: minio") || !strings.Contains(err.Error(), "bucket is required") {
		t.Errorf("err = %v", err)
	}
}
