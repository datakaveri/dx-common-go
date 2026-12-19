// Package profile holds the platform's built-in stack profiles and drivers.
//
// A profile is a curated set of drivers plus the defaults for which ones run
// (see platform/stack). An application picks one in main and adjusts it in
// config.yaml:
//
//	bootstrap.Run(bootstrap.Spec[Config]{
//		Name:    "orders",
//		Profile: profile.Plain().With(redisdriver.Redis, s3driver.MinIO),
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
// Both link the same infrastructure drivers: postgres; memory for the cache;
// rabbitmq or memory for events; memory for storage and for search.
//
// The drivers whose libraries are large are opt-in, each in its own package:
// redisdriver.Redis (about 5 MB of binary), s3driver.MinIO and s3driver.S3
// (about 10 MB), elasticdriver.Elasticsearch (about 17 MB). A service adds the
// ones it uses with With, and only those are linked. Both profiles still name
// them, so `dx stack` lists them as "(opt-in)" and a config.yaml that turns
// one on without the import stops the boot with what to import.
//
// A project's own profile starts from one of these:
//
//	func P3DX() stack.Profile {
//		return profile.Plain().Named("p3dx").
//			Describe("P3DX governance services").
//			With(s3driver.MinIO).
//			Enable(stack.API, "envelope").
//			Enable(stack.Identity, "keycloak").
//			Enable(stack.Storage, "minio")
//	}
//
// Importing this package links the light drivers above; switching between
// them needs config.yaml alone.
package profile

import (
	"fmt"

	"github.com/datakaveri/dx-common-go/platform/stack"
)

// infrastructure is what both built-in profiles offer out of the core module.
// Heavy broker/storage/cache/search drivers live in drivers/* modules and are
// added with Profile.With(...).
var infrastructure = []stack.Driver{
	Postgres,
	MemoryCache,
	MemoryEvents,
	MemoryStorage,
	MemorySearch,
}

// optIn names the drivers kept in separate drivers/* Go modules, so the
// profile can say how to add one when config.yaml asks for it.
func optIn(p stack.Profile) stack.Profile {
	return p.
		Suggest(stack.Events, "rabbitmq", howToAdd("amqp", "RabbitMQ")).
		Suggest(stack.Cache, "redis", howToAdd("redis", "Redis")).
		Suggest(stack.Storage, "minio", howToAdd("s3", "MinIO")).
		Suggest(stack.Storage, "s3", howToAdd("s3", "S3")).
		Suggest(stack.Search, "elasticsearch", howToAdd("elastic", "Elasticsearch"))
}

func howToAdd(pkg, driver string) string {
	return fmt.Sprintf("import \"github.com/datakaveri/dx-common-go/drivers/%s\" "+
		"and add it to the profile in main, for example profile.DX().With(%s.%s)", pkg, pkg, driver)
}

// Plain is a plain JSON API on PostgreSQL.
//
// On by default: database (postgres), api (plain). Everything else is off
// until config.yaml turns it on.
func Plain() stack.Profile {
	return optIn(stack.NewProfile("plain", "plain JSON API on PostgreSQL")).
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
	return optIn(stack.NewProfile("dx", "DX platform conventions")).
		With(infrastructure...).
		With(DXIdentity, OIDC, Keycloak).
		With(DXAPI, PlainAPI, EnvelopeAPI).
		Enable(stack.Database, "postgres").
		Enable(stack.Identity, "dx").
		Enable(stack.API, "dx")
}
