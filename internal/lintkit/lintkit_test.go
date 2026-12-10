package lintkit

import (
	"bytes"
	"errors"
	"testing"
)

const entry = "      - path: internal/token/issuer\\.go\n        linters: [depguard]\n        text: golang-jwt # reason: mints user tokens\n"

// The shipped kit must carry the markers exactly once and an empty block:
// Render panics otherwise, and a service would start with someone else's
// exceptions.
func TestEmbeddedKitHasEmptyBlock(t *testing.T) {
	r, err := Ratchet(Config)
	if err != nil {
		t.Fatal(err)
	}
	if len(r) != 0 {
		t.Fatalf("shipped ratchet block is not empty: %q", r)
	}
	if got := Render(nil); !bytes.Equal(got, Config) {
		t.Fatal("Render(nil) is not the shipped kit")
	}
}

// Merge keeps the service's block and replaces everything else, which is how
// an SDK upgrade reaches a service without losing its exceptions.
func TestMergeKeepsRatchetReplacesRest(t *testing.T) {
	service := Render([]byte(entry))
	// A hand edit outside the block, and an old kit line, are both replaced.
	edited := bytes.Replace(service, []byte("max-same-issues: 0"), []byte("max-same-issues: 3"), 1)
	got, err := Merge(edited)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, service) {
		t.Fatalf("Merge did not restore the kit around the ratchet:\n%s", got)
	}
	if r, _ := Ratchet(got); string(r) != entry {
		t.Fatalf("ratchet = %q, want %q", r, entry)
	}
}

func TestMergeNew(t *testing.T) {
	got, err := Merge(nil)
	if err != nil || !bytes.Equal(got, Config) {
		t.Fatalf("Merge(nil) = %v, want the kit", err)
	}
}

func TestMergeRejectsBadMarkers(t *testing.T) {
	for name, in := range map[string]string{
		"none":      "version: \"2\"\n",
		"reversed":  "# END dx-lint-ratchet\n# BEGIN dx-lint-ratchet\n",
		"twice":     "# BEGIN dx-lint-ratchet\n# END dx-lint-ratchet\n# BEGIN dx-lint-ratchet\n# END dx-lint-ratchet\n",
		"last line": "# END dx-lint-ratchet\n# BEGIN dx-lint-ratchet",
	} {
		if _, err := Merge([]byte(in)); err == nil {
			t.Errorf("%s: Merge accepted %q", name, in)
		}
	}
	if _, err := Merge([]byte("x: 1\n")); !errors.Is(err, ErrNoMarkers) {
		t.Errorf("no markers: err = %v, want ErrNoMarkers", err)
	}
}
