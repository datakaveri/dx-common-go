package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"

	"github.com/datakaveri/dx-common-go/internal/lintkit"
)

// errDrift is returned by `dx lint config -check` when the file is not what
// the kit renders. main prints it and exits 1, which is what fails CI.
var errDrift = errors.New("differs from the enforcement kit of this SDK version: run `dx lint config` and commit the result")

// cmdLintConfig writes the service's .golangci.yml from the kit embedded in
// this SDK version, keeping the service's ratchet block. With -check it only
// compares, so CI can fail when someone edits the kit part by hand or the SDK
// moved on without the file being regenerated.
func cmdLintConfig(args []string) error {
	fset := flag.NewFlagSet("dx lint config", flag.ContinueOnError)
	file := fset.String("file", ".golangci.yml", "the service's golangci-lint config")
	check := fset.Bool("check", false, "do not write; fail if the file differs from the kit")
	printOut := fset.Bool("print", false, "write the kit (with the file's ratchet, if any) to stdout instead")
	if err := fset.Parse(args); err != nil {
		return err
	}

	existing, err := os.ReadFile(*file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		existing = nil
	case err != nil:
		return err
	}

	want, err := lintkit.Merge(existing)
	if errors.Is(err, lintkit.ErrNoMarkers) {
		if *printOut {
			// Printing the bare kit is useful even next to a hand-written
			// file: it is how fleet-check lints a service that has not
			// adopted the kit.
			_, err = os.Stdout.Write(lintkit.Config)
			return err
		}
		return fmt.Errorf("%s: %w. Move its service-specific exclusions into the block of `dx lint config -print` output by hand, once", *file, err)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", *file, err)
	}

	switch {
	case *printOut:
		_, err = os.Stdout.Write(want)
		return err
	case *check:
		if existing == nil {
			return fmt.Errorf("%s: missing; run `dx lint config`", *file)
		}
		if !bytes.Equal(existing, want) {
			return fmt.Errorf("%s %w", *file, errDrift)
		}
		return nil
	default:
		if bytes.Equal(existing, want) {
			return nil
		}
		// 0o644: a config file checked into the repo, readable by CI.
		return os.WriteFile(*file, want, 0o644) //nolint:gosec // G306: not a secret
	}
}
