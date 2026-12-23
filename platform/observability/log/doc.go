// Package log is the platform's logging subsystem: the one way a dx-common-go
// service, and the SDK itself, writes a log line.
//
// # The contract
//
// Code that logs depends on the standard library only:
//
//	type Service struct{ log *slog.Logger }
//
//	s.log.WarnContext(ctx, "mail not sent",
//		slog.String("delegation_id", id),
//		dxlog.Err(err))
//
// The logger comes from bootstrap (App.Logger) and is passed down through
// constructors. Nothing outside this package knows which library formats or
// writes the line. That is deliberate: the handler behind *slog.Logger is the
// only place that changes if the output library ever does.
//
// The package is imported as dxlog by convention, so it never shadows the
// standard library's log package (which services must not use anyway).
//
// # Front end and back end
//
// log/slog is split in two. *slog.Logger is the front end: a concrete,
// standard-library type whose methods never change (Go 1 compatibility
// promise). slog.Handler is the back end: a four-method interface (Enabled,
// Handle, WithAttrs, WithGroup) that decides what a record becomes. This
// package owns the back end. New returns a logger whose handler runs every
// record through one pipeline:
//
//	slog.Logger → level gate → sampler → enrich → error facts → redact → backend → stderr
//
// Each stage, in order:
//
//   - level gate: drops records below Config.Level.
//   - sampler: in JSON output, the first 100 records per second with the same
//     level and message are written, then every 100th (zap's production
//     sampling, kept so log volume does not change).
//   - enrich: adds the correlation attributes boundary code put on the context
//     with With (request_id, user_id, job, message_id …) and the active span's
//     trace_id and span_id. A service never builds these itself.
//   - error facts: an attribute named "error" whose value is an error is
//     written as its message, followed by the facts a reader filters on:
//     dependency, target, grpc_code, timeout. Err builds that attribute.
//   - redact: keys that only ever hold a secret (authorization, password,
//     token, dsn, …) are dropped across top-level attributes, slog groups, and
//     string/any maps (including http.Header); bearer, basic, and URL userinfo
//     credentials inside strings, error messages, and log messages are masked.
//     Avoid logging raw arbitrary structs via slog.Any when they hold secret
//     fields (implement slog.LogValuer instead).
//   - backend: backend.go, the single swap point. JSON for machines (the fleet
//     shape: ts, level, caller, msg, service, version, then attributes) or
//     text for a terminal.
//
// # Context, not loggers, carries correlation
//
// No logger is stored in a context. Boundary code — the HTTP stack, the gRPC
// interceptors, an event consumer, a scheduled job — calls With to add
// correlation attributes to the request's context, and every *Context log call
// made under that context carries them:
//
//	ctx = dxlog.With(ctx, slog.String("job", "outbox-drain"))
//	s.log.InfoContext(ctx, "drained", slog.Int("rows", n)) // → … job=outbox-drain rows=…
//
// That is why the *Context methods are the only ones service code uses (the
// sloglint "context: all" rule enforces it): a call without the context loses
// request_id and trace_id.
//
// # Testing
//
// Package logtest provides a logger that records what was written, run through
// this same pipeline, so a test asserts on exactly what production would emit.
//
// # Not exported, on purpose
//
// The handler types, the field shape and the backend are unexported. A service
// that could construct them could also depend on them, and then they could not
// be changed in one place.
package log
