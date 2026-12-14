package elasticdriver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/profile"
	"github.com/datakaveri/dx-common-go/platform/profile/elasticdriver"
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

// TestAddedToAProfile: once added, config.yaml can turn search on, and the
// table no longer calls the driver opt-in.
func TestAddedToAProfile(t *testing.T) {
	p := profile.DX().With(elasticdriver.Elasticsearch)
	plan, err := stack.Resolve(p, source(t, "stack:\n  search: elasticsearch\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Running(stack.Search) || strings.Contains(plan.String(), "elasticsearch (opt-in)") {
		t.Errorf("plan:\n%s", plan)
	}
}
