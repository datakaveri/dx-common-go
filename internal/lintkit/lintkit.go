// Package lintkit holds the service lint configuration (the enforcement kit)
// and merges it with a service's ratchet block.
//
// The kit is embedded so that a service gets the rules of the SDK version it
// builds against: `go run github.com/datakaveri/dx-common-go/cmd/dx lint
// config` in a service resolves cmd/dx through the service's own require (or
// replace) line. golangci-lint has no "extends", so the file is written into
// the service rather than referenced.
//
// Everything in the service's .golangci.yml comes from the kit except the
// lines between the ratchet markers, which belong to the service.
package lintkit

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
)

// Config is the kit as shipped, with an empty ratchet block.
//
//go:embed golangci.yml
var Config []byte

// Markers delimit the service-owned ratchet block. They are whole lines in
// the YAML (comments), so the file stays valid with or without entries.
const (
	BeginMarker = "# BEGIN dx-lint-ratchet"
	EndMarker   = "# END dx-lint-ratchet"
)

// ErrNoMarkers means an existing file has no ratchet block: it was written by
// hand (or by an older template), not by `dx lint config`.
var ErrNoMarkers = errors.New("no ratchet block (" + BeginMarker + " … " + EndMarker + ")")

// Ratchet returns the lines between the markers of an existing config, without
// the markers themselves.
func Ratchet(existing []byte) ([]byte, error) {
	begin, end, err := block(existing)
	if err != nil {
		return nil, err
	}
	return existing[begin:end], nil
}

// Render returns the kit with ratchet placed inside its markers.
func Render(ratchet []byte) []byte {
	begin, end, err := block(Config)
	if err != nil {
		// The embedded kit is tested to have its markers; this cannot happen
		// in a released SDK.
		panic("lintkit: embedded config: " + err.Error())
	}
	out := make([]byte, 0, len(Config)+len(ratchet))
	out = append(out, Config[:begin]...)
	out = append(out, ratchet...)
	out = append(out, Config[end:]...)
	return out
}

// Merge renders the kit around the ratchet block of existing. With no
// existing file (nil) the ratchet is empty. A file without markers is an
// error rather than silently losing its exclusions: the caller moves them into
// the block by hand once.
func Merge(existing []byte) ([]byte, error) {
	if existing == nil {
		return Render(nil), nil
	}
	r, err := Ratchet(existing)
	if err != nil {
		return nil, err
	}
	return Render(r), nil
}

// block finds the byte range of the lines strictly between the begin and end
// marker lines: begin is the offset just after the begin marker's newline,
// end is the offset where the end marker's line starts (its indentation
// included).
func block(b []byte) (begin, end int, err error) {
	bi := bytes.Index(b, []byte(BeginMarker))
	ei := bytes.Index(b, []byte(EndMarker))
	if bi < 0 || ei < 0 {
		return 0, 0, ErrNoMarkers
	}
	if bytes.Count(b, []byte(BeginMarker)) != 1 || bytes.Count(b, []byte(EndMarker)) != 1 {
		return 0, 0, fmt.Errorf("ratchet markers must appear exactly once")
	}
	if ei < bi {
		return 0, 0, fmt.Errorf("%s comes before %s", EndMarker, BeginMarker)
	}
	nl := bytes.IndexByte(b[bi:], '\n')
	if nl < 0 {
		return 0, 0, fmt.Errorf("%s is the last line", BeginMarker)
	}
	begin = bi + nl + 1
	end = bytes.LastIndexByte(b[:ei], '\n') + 1
	if end < begin {
		return 0, 0, fmt.Errorf("%s and %s share a line", BeginMarker, EndMarker)
	}
	return begin, end, nil
}
