package ownserver_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/datakaveri/dx-common-go/vet/ownserver"
)

// TestAnalyzer checks the `// want` expectations in testdata/src/svc: every
// banned call by its full name (package functions, *http.Server methods,
// net.Listen, (*grpc.Server).Serve), and the cases that must not match (a
// method value, a local type with the same method name, test files, an
// allowed line).
func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), ownserver.Analyzer, "svc")
}

// TestShortName pins the message form, which is what a reader greps for.
func TestShortName(t *testing.T) {
	for full, want := range map[string]string{
		"net/http.ListenAndServe":                "http.ListenAndServe",
		"(*net/http.Server).Serve":               "http.Server.Serve",
		"net.Listen":                             "net.Listen",
		"(*google.golang.org/grpc.Server).Serve": "grpc.Server.Serve",
	} {
		if got := ownserver.ShortName(full); got != want {
			t.Errorf("ShortName(%q) = %q, want %q", full, got, want)
		}
	}
}
