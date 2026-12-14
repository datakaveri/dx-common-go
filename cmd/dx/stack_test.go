package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The examples compile against this checkout (their go.mod replaces the SDK
// with ../), so they are real services to run `dx stack` on.
const examplesDir = "../../examples"

func TestStackPrintsTheServicesStack(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an example service")
	}
	// STACK_<KIND> must reach the service: it is how one binary is checked
	// with a component switched.
	t.Setenv("STACK_CACHE", "memory")
	var out bytes.Buffer
	if err := printStack(filepath.Join(examplesDir, "quickstart"), "", &out); err != nil {
		t.Fatalf("dx stack: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{"profile plain", "KIND", "database", "postgres", "cache", "memory", "config ok"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "declares no profile") {
		t.Errorf("a service with a profile was reported as having none:\n%s", got)
	}
}

func TestStackWithoutAProfileSaysSo(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an example service")
	}
	var out bytes.Buffer
	if err := printStack(filepath.Join(examplesDir, "minimal-service"), "", &out); err != nil {
		t.Fatalf("dx stack: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "declares no profile") {
		t.Errorf("no note for a service without a profile:\n%s", out.String())
	}
}

func TestStackPassesOnTheServicesFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an example service")
	}
	// An unknown driver fails config-check; dx stack must fail too,
	// with the service's message, so CI can use it.
	t.Setenv("STACK_DATABASE", "mysql")
	var out bytes.Buffer
	err := printStack(filepath.Join(examplesDir, "quickstart"), "", &out)
	var code errExit
	if !errors.As(err, &code) || code == 0 {
		t.Fatalf("err = %v, want the service's non-zero exit status", err)
	}
	if !strings.Contains(out.String(), "mysql") {
		t.Errorf("the service's error was not shown:\n%s", out.String())
	}
}

func TestMainPackage(t *testing.T) {
	dir := t.TempDir()
	if got := mainPackage(dir); got != "." {
		t.Errorf("without cmd/server: %q, want .", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "server"), 0o750); err != nil {
		t.Fatal(err)
	}
	if got := mainPackage(dir); got != "./cmd/server" {
		t.Errorf("with cmd/server: %q, want ./cmd/server", got)
	}
}

func TestStackRejectsFlags(t *testing.T) {
	for _, args := range [][]string{{"-v"}, {"./a", "./b"}} {
		if err := cmdStack(args); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("cmdStack(%q) = %v, want usage error", args, err)
		}
	}
}
