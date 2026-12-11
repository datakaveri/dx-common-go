// Package pgx is the deliberate, greppable escape hatch to the raw driver.
//
// Importing this package is an explicit act of stepping outside the platform:
// LISTEN/NOTIFY, COPY-protocol streaming, custom type registration, pgvector.
// The point is not to hide pgx — the platform has no useful opinion about those
// features — it is to make the dependency LOCATABLE.
//
// Before: pgx appeared in 23 exported signatures across 6 packages, so
// answering "what depends on the driver?" meant auditing all of them. After:
//
//	grep -rl "platform/database/sql/pgx"
//
// is the complete answer. That is the whole design, and it is why the depguard
// rule in .golangci.yml bans pgx everywhere else under platform/.
package pgx

import (
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/datakaveri/dx-common-go/internal/sqlopen"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
)

// Pool returns the underlying pgx pool, or nil if db is not pgx-backed (a fake
// in a test, say).
//
// Anything reached through it bypasses the platform's error mapping and
// transaction propagation — a query run on the pool will NOT join an ambient
// transaction. Use dxsql.Conn(ctx, db) when you need that.
func Pool(db dxsql.DB) *pgxpool.Pool {
	p, ok := db.(interface{ Pool() *pgxpool.Pool })
	if !ok {
		return nil
	}
	return p.Pool()
}

// Tracer installs an additional query tracer at open time.
//
// Instrumentation belongs at the driver seam — that is the locked platform rule,
// and it is why repository interceptor chains were rejected. A tracer here sees
// every statement, including raw SQL and sqlc-generated code, which a
// repository-level hook never would.
//
// It fills the SDK-internal open options directly rather than calling
// dxsql.WithTracer, which is deprecated: this package is the one place a
// driver type may cross the API.
func Tracer(t pgx.QueryTracer) dxsql.Option {
	return func(o *sqlopen.Options) { o.Tracers = append(o.Tracers, t) }
}

// There was a Tx(ctx) here, returning the driver transaction the platform
// manager had put on the context. It existed for exactly one thing:
// messaging/outbox.PGStore.Insert takes a concrete pgx.Tx, so a repository
// could not adopt platform/database/sql without silently splitting its outbox
// write away from the row it is supposed to be atomic with.
//
// platform/events removed the reason. Its outbox takes a sql.Querier, so the
// same call joins an ambient transaction natively, and dx-acl-go — the only
// caller — now is. Handing the raw transaction out is not something the
// platform should make easy, so it is deleted rather than deprecated.
//
// Ordinary queries never needed it: use dxsql.Conn(ctx, db).
