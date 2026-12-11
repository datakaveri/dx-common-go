package search_test

import (
	"testing"

	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/search/searchtest"
)

func TestMemoryConformance(t *testing.T) {
	searchtest.Run(t, "memory", func(*testing.T) search.Engine { return search.NewMemory() })
}
