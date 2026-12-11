// Package sqlopen holds the options platform/database/sql.Open reads.
//
// They live here, not as unexported fields of the sql package, so that two
// packages can fill them: the sql package itself (WithLogger) and the pgx
// escape hatch (pgx.Tracer). A pgx.QueryTracer is a driver type; keeping the
// option that carries it out of the sql package keeps the public API of the
// SQL port free of driver types, while the escape hatch can still install one.
//
// Nothing outside this module can import an internal package, so nothing
// outside it can build a sql.Option by hand either: the only options that
// exist are the ones the SDK declares.
package sqlopen

import (
	"log/slog"

	"github.com/jackc/pgx/v5"
)

// Options configures one Open call.
type Options struct {
	// Tracers are extra driver query tracers, run after the SDK's own.
	Tracers []pgx.QueryTracer
	// Logger receives slow-query lines. Nil means the platform logger.
	Logger *slog.Logger
}
