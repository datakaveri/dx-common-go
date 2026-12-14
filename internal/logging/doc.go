// Package logging is the zap-era logging API, kept only as a bridge while the
// fleet moves to slog.
//
// Deprecated: use log/slog with
// github.com/datakaveri/dx-common-go/platform/observability/log (imported as
// dxlog). Services get their logger from bootstrap as App.Logger
// (*slog.Logger), log with the *Context methods, and log errors with
// dxlog.Err. See the migration guide in dx-common-go-docs
// (guides/migrate-zap-to-slog).
//
// Everything here now writes through the platform's slog pipeline, so a
// service that has not migrated keeps compiling and its lines keep the same
// shape and redaction as everyone else's:
//
//   - New builds a *zap.Logger over platform/observability/log.New.
//   - ToZap and ToSlog convert between the two logger types; Compat lets an
//     SDK function accept either while both exist.
//   - Into, From and FromOr keep their behaviour; From and FromOr now attach
//     the request context, so lines still carry request_id and trace_id.
//
// This package is deleted, and go.uber.org/zap leaves dx-common-go's go.mod,
// once no service imports it (roadmap Phase 5).
package logging
