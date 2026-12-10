package sqlpaging_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/datakaveri/dx-common-go/vet/sqlpaging"
)

// TestAnalyzer checks every `// want` expectation in testdata: the paging
// forms that are reported, the near misses that are not, the allow directive
// in both positions, and the directives that are themselves reported (no
// reason; nothing suppressed). Test files and generated files are skipped.
func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), sqlpaging.Analyzer, "repo", "gen")
}
