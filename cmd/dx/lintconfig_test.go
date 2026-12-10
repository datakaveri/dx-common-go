package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/internal/lintkit"
)

// The service workflow end to end: write the kit, check passes; edit the kit
// part, check fails with errDrift; rewrite restores it and keeps the ratchet.
func TestLintConfigWriteCheckDrift(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".golangci.yml")
	args := []string{"-file", file}

	if err := cmdLintConfig(append(args, "-check")); err == nil {
		t.Fatal("check passed with no file")
	}
	if err := cmdLintConfig(args); err != nil {
		t.Fatal(err)
	}
	if err := cmdLintConfig(append(args, "-check")); err != nil {
		t.Fatalf("check after write: %v", err)
	}

	entry := "      - path: a\\.go\n        linters: [depguard]\n        text: pgx # reason: test\n"
	b := []byte(strings.Replace(string(lintkit.Render([]byte(entry))), "contextcheck", "contextcheckx", 1))
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdLintConfig(append(args, "-check")); !errors.Is(err, errDrift) {
		t.Fatalf("check on an edited kit: err = %v, want errDrift", err)
	}
	if err := cmdLintConfig(args); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(file)
	if string(got) != string(lintkit.Render([]byte(entry))) {
		t.Fatal("rewrite did not restore the kit and keep the ratchet entry")
	}
}

// A hand-written config (today's fleet files) is not overwritten: its
// exclusions would be lost.
func TestLintConfigRefusesUnmarkedFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".golangci.yml")
	if err := os.WriteFile(file, []byte("version: \"2\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdLintConfig([]string{"-file", file}); !errors.Is(err, lintkit.ErrNoMarkers) {
		t.Fatalf("err = %v, want ErrNoMarkers", err)
	}
}
