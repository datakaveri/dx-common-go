// Package logtest gives tests a logger whose output they can inspect.
//
// The logger is built by the platform's own log.New, with JSON output into a
// buffer and sampling off, so a test sees exactly the lines production would
// write: the same field shape, the same redaction, the same context
// enrichment. It replaces zap's zaptest/observer.
//
//	logger, rec := logtest.New(t)
//	svc := delegation.NewService(store, users, owners, mail, logger)
//	svc.Create(ctx, req)
//
//	e, ok := rec.Find("delegation mail not sent")
//	require.True(t, ok)
//	assert.Equal(t, "warn", e.Level)
//	assert.Equal(t, "d-1", e.Attrs["delegation_id"])
//
// A test that does not care about logs passes slog.New(slog.DiscardHandler).
package logtest

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// Entry is one decoded log line.
type Entry struct {
	Level   string         // "debug", "info", "warn", "error"
	Message string         // msg
	Caller  string         // "dir/file.go:line"
	Attrs   map[string]any // every other key; numbers decode as float64
}

// Str returns the string attribute key, or "" when it is absent or not a
// string.
func (e Entry) Str(key string) string {
	s, _ := e.Attrs[key].(string)
	return s
}

// Has reports whether the line carries key.
func (e Entry) Has(key string) bool {
	_, ok := e.Attrs[key]
	return ok
}

// Recorder holds what the logger wrote. It is safe for concurrent use.
type Recorder struct {
	t   testing.TB
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write implements io.Writer for the logger's backend.
func (r *Recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}

// New returns a debug-level logger and the recorder it writes to. Lines carry
// service "test".
func New(t testing.TB) (*slog.Logger, *Recorder) {
	t.Helper()
	rec := &Recorder{t: t}
	off := false
	logger, err := dxlog.New(dxlog.Config{
		Level:    "debug",
		Format:   dxlog.FormatJSON,
		Service:  "test",
		Output:   rec,
		Sampling: &off,
	})
	if err != nil {
		t.Fatalf("logtest: %v", err)
	}
	return logger, rec
}

// Lines returns the raw JSON lines written so far.
func (r *Recorder) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw := strings.TrimRight(r.buf.String(), "\n")
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\n")
}

// Entries decodes every line written so far, in order.
func (r *Recorder) Entries() []Entry {
	r.t.Helper()
	lines := r.Lines()
	out := make([]Entry, 0, len(lines))
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			r.t.Fatalf("logtest: line is not JSON: %v\n%s", err, line)
		}
		e := Entry{Attrs: m}
		e.Level, _ = m["level"].(string)
		e.Message, _ = m["msg"].(string)
		e.Caller, _ = m["caller"].(string)
		for _, k := range []string{"level", "msg", "caller", "ts"} {
			delete(m, k)
		}
		out = append(out, e)
	}
	return out
}

// Find returns the first line with message msg.
func (r *Recorder) Find(msg string) (Entry, bool) {
	r.t.Helper()
	for _, e := range r.Entries() {
		if e.Message == msg {
			return e, true
		}
	}
	return Entry{}, false
}

// Count returns how many lines have message msg.
func (r *Recorder) Count(msg string) int {
	r.t.Helper()
	n := 0
	for _, e := range r.Entries() {
		if e.Message == msg {
			n++
		}
	}
	return n
}

// Reset discards everything recorded so far.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf.Reset()
}
