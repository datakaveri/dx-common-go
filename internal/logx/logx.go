// Package logx connects the deprecated zap bridge (package logging) to the
// platform log pipeline (platform/observability/log) without making the
// pipeline public API.
//
// It lives under the module's internal/ directory, so the Go toolchain lets
// packages inside dx-common-go import it and refuses every other module: a
// service cannot reach the pipeline, wrap its own backend, and so start a
// second way of logging.
package logx

import "log/slog"

// Wrap runs h behind the platform pipeline: context correlation, error facts
// and redaction, with h deciding levels and encoding. The log package sets it
// in its init; it is nil only if that package is not linked, which cannot
// happen for a caller that also imports the bridge.
var Wrap func(h slog.Handler) slog.Handler

// Unwrap returns the handler Wrap was given when h is a Wrap result with
// nothing attached since, and h otherwise. It lets the bridge hand a foreign
// zap logger back as itself after a round trip through slog.
var Unwrap = func(h slog.Handler) slog.Handler { return h }
