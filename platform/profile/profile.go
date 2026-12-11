// Package profile holds the platform's built-in stack profiles and drivers.
//
// A profile is a curated set of drivers plus the defaults for which ones run
// (see platform/stack). An application picks one in main and adjusts it in
// config.yaml:
//
//	bootstrap.Run(bootstrap.Spec[Config]{
//		Name:    "orders",
//		Profile: profile.Plain(),
//		Wire:    wire,
//	})
//
//	# config.yaml
//	stack:
//	  cache: redis
//	  storage: minio
//
// Two profiles are built in:
//
//   - Plain: a plain JSON API on PostgreSQL. RFC 9457 errors; any OpenID
//     Connect provider for login. Nothing else runs unless config turns it on.
//   - DX: the DX platform's conventions: the DX response envelope and urn:dx
//     errors, and DX caller resolution (gateway headers, workload identity,
//     Keycloak tokens).
//
// Both offer the same infrastructure drivers: postgres; redis or memory for
// the cache; rabbitmq or memory for events; minio, s3 or memory for storage;
// elasticsearch or memory for search.
//
// A project's own profile starts from one of these:
//
//	func P3DX() stack.Profile {
//		return profile.Plain().Named("p3dx").
//			Describe("P3DX governance services").
//			Enable(stack.API, "envelope").
//			Enable(stack.Identity, "keycloak").
//			Enable(stack.Storage, "minio")
//	}
//
// Importing this package links every built-in driver into the binary. That is
// the price of switching drivers by configuration alone; a profile built from
// the exported drivers it needs links only those.
package profile

import "github.com/datakaveri/dx-common-go/platform/stack"

// infrastructure is what both built-in profiles offer.
var infrastructure = []stack.Driver{
	Postgres,
	Redis, MemoryCache,
	RabbitMQ, MemoryEvents,
	MinIO, S3, MemoryStorage,
	Elasticsearch, MemorySearch,
}

// Plain is a plain JSON API on PostgreSQL.
//
// On by default: database (postgres), api (plain). Everything else is off
// until config.yaml turns it on.
func Plain() stack.Profile {
	return stack.NewProfile("plain", "plain JSON API on PostgreSQL").
		With(infrastructure...).
		With(OIDC, Keycloak).
		With(PlainAPI, EnvelopeAPI).
		Enable(stack.Database, "postgres").
		Enable(stack.API, "plain")
}

// DX is the DX platform's conventions.
//
// On by default: database (postgres), identity (dx), api (dx). A DX service
// turns on the cache, events, storage and search it uses in config.yaml, and
// one without a database writes `database: off` there. The database stays on
// by default because most DX services use one (12 of 20 on 2026-12-11; owner
// decision the same day): forgetting the line fails at start-up, asking for
// postgres.dsn, rather than silently running without it.
func DX() stack.Profile {
	return stack.NewProfile("dx", "DX platform conventions").
		With(infrastructure...).
		With(DXIdentity, OIDC, Keycloak).
		With(DXAPI, PlainAPI, EnvelopeAPI).
		Enable(stack.Database, "postgres").
		Enable(stack.Identity, "dx").
		Enable(stack.API, "dx")
}
