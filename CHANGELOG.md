# Changelog

All notable changes to dx-common-go. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and releases follow [Semantic Versioning](https://semver.org/): until v1.0.0 a minor release may change the public
API, and says so here under **Changed** or **Removed**, with what a service has to do.

The `v2.4.RC*` tags predate this policy. Go does not accept them as module versions; `v0.3.0` is the first tag a
service can require.

## [Unreleased] — v1.0.0

Roadmap Phase 6 (delete legacy tree & split modules, 2026-12-19): removes the legacy top-level packages, the
`go.uber.org/zap` logging bridge, `github.com/gin-gonic/gin`, and all Phase 6 deprecated API escape hatches;
consolidates all shared gRPC contracts into `apis/`.

### Added

- **Nested Go modules (Option 3 layout, v1.0.0 structure):** split all heavy drivers and test helpers into
  independent nested Go modules so the core module (`github.com/datakaveri/dx-common-go`) and
  `examples/quickstart` carry **zero** AWS SDK, Elasticsearch, RabbitMQ, Redis, Testcontainers, Gin, or Zap
  dependencies (PostgreSQL `pgx` + `golang-migrate` stay in core):
  - `github.com/datakaveri/dx-common-go/drivers/s3` (`s3`, `s3/sts`, `s3.MinIO`, `s3.S3`)
  - `github.com/datakaveri/dx-common-go/drivers/elastic` (`elastic`, `elastic/{client,indexing,mapping,query,repository}`, `elastic.Elasticsearch`)
  - `github.com/datakaveri/dx-common-go/drivers/amqp` (`amqp`, `amqp/queue`, `amqp.RabbitMQ`; registers itself with `platform/audit.RegisterOpener` in `init()`)
  - `github.com/datakaveri/dx-common-go/drivers/redis` (`redis`, `redis.Redis`)
  - `github.com/datakaveri/dx-common-go/dxtest` (`dxtest/{containers,keycloak,fixtures,coverage,integration/*}`)
  - `github.com/datakaveri/dx-common-go/platform/profile/dxappid` (isolated because it depends on `apis/appidpb` and `drivers/amqp`)
  - `examples/quickstart/go.mod` standalone module proving a plain Postgres API requires only core `dx-common-go`.
- **`platform/audit.RegisterOpener`:** decouples `platform/audit.Open` from `amqp091-go` via driver registration
  (implemented automatically by `drivers/amqp` on import).
- **`apis/{appidpb,cataloguepb,creditspb,userpb}`:** moved the four active gRPC protobuf packages unchanged
  from `grpc/*pb` into the standalone `apis` module, preserving exact protobuf service names, RPC names, and
  wire descriptors (pinned in `apis/contract_test.go`).
- **`platform/email`:** carried `Attachment`, `MaxAttachments`, `MaxAttachmentBytes`, and `Message.Attachments`
  validation from `origin/dev` PR #49.
- **`platform/audit.AddRecord`:** carried side-effect audit record support from `origin/dev` PR #50 (`Middleware`
  publishes extra records after the primary record in order under the same 2xx rule).
- **`platform/http/openapi`:** exposed `Rule.MinProps` and `Rule.MaxProps` so services mapping schema failures
  need not import `kin-openapi`.

### Fixed

- **Pre-promotion live fleet audit fixes (`platform/grpc/client`, `platform/profile/dxappid`):**
  - `platform/grpc/client.WithWorkload` (and `dxappid.Client.WithWorkload`) now normalize typed-nil `TokenSource` /
    `WorkloadTokens` pointers (such as `(*issuer.Source)(nil)` when `workload_issuer.enabled` is `false`) to `nil`,
    preventing a nil-receiver panic on outbound RPCs when a service passes its optional workload signer
    unconditionally.
  - `dxappid.RevocationConsumer.Run` now blocks on `<-ctx.Done()` after logging its single disabled warning when
    `RevocationConfig.URL` is empty, satisfying `bootstrap.App.Background`'s run-until-cancelled contract without
    spurious early-return restart warnings.
- **Security, runtime, SQL, HTTP, and API-seal hardening:**
  - `platform/errors.Wrap` now returns the `error` interface directly instead of `*Error`, preventing typed-nil
    panics when `Wrap(nil, ...)` is assigned to `error`.
  - `platform/security/jwt.Config` (aliased as `platform/http/middleware.JWTConfig`) replaces the unimportable
    `internal/auth/jwt.Config` field type on `middleware.AuthConfig.JWT`, and fails closed on
    `skip_expiry_check=true` (and standalone `BearerJWT` with `enabled=false`) outside an explicit local/dev
    `DX_ENV` allowlist (`""`, `"dev"`, `"development"`, `"local"`, `"test"`).
  - `platform/profile/dxappid` now returns `*identity.Subject` from `VerifyAppId` and `ResolveDelegator`,
    bounds its in-memory token cache, and removes all cross-module `dx-common-go/internal/*` imports.
  - `platform/authz/authzgrpc` now exposes `Evaluator`, `Register`, and `NewClient` over
    `decision.EvaluationRequest` / `EvaluationResponse` instead of leaking `internal/grpc/authzpb` types.
  - `platform/http` & `platform/http/openapi`: enforce `MaxBodyBytes` ahead of `OpenAPI.Validator`, decompress
    `gzip` responses in `ValidateResponses`, render middleware 401/403 responses in `profile.Plain()` as RFC 9457
    `application/problem+json`, wire `OptionalAuthenticate` for `httpx.Optional()` routes, clear socket write
    deadlines on `httpx.Streaming()` routes, propagate `RouterSpec.URNs` to handlers, pass `*http.Request` into
    `Response.Write` (fixing `httpx.Redirect`), keep panics inside correlation/logging/metrics middleware, and
    support pointer query scalars plus integer overflow checks in `bind`.
  - `platform/database/sql` & `platform/events`: prevent `DoRetry` from re-running an already-committed
    transaction on `AfterCommit` errors, run all post-commit hooks on `context.WithoutCancel`, record real query
    SQL in slow-query logs, quote `"schema.table"` identifiers, use `IS NULL` for `nil` soft-delete active
    markers, preserve 64-bit integer precision in `DecodeKeysetCursor`, and order outbox drains by
    `attempts, created_at`.
  - `drivers/s3`, `drivers/redis`, `platform/cache`, `platform/email`, `platform/security/{envelope,trust}`,
    `platform/authz/attestation`, `platform/grpc/server`, and `platform/observability/log`: reject wildcard or
    traversal prefixes in `sts.PrefixPolicy`, allow ambient AWS credential chains when static keys are omitted,
    escape Redis globs in `DeletePrefix`, verify `SID`/`RID` and zero derived secrets in `envelope.Open`, verify
    CRL signatures/expiry and intermediate revocation in `trust.Store`, add stream gRPC interceptors, and expand
    structured log redaction to URL credentials, `Basic`, standard-base64 `Bearer`, and header maps.
- **`platform/audit`:** `callerFrom` now reads `Delegation.Delegator` and `Delegation.Delegatee` from
  `identity.Subject` directly (distinguishing delegation tokens without a resolved `did` from resolved
  delegations when legacy `auth.DxUser` is absent).

### Removed

- **Legacy top-level packages:** deleted `auditing`, `auth`, `cache`, `config`, `crypto`, `database`, `errors`,
  `grpc`, `health`, `httpserver`, `logging`, `messaging`, `metrics`, `middleware`, `model`, `mtls`, `notify`,
  `observability`, `openapi`, `pagination`, `proto`, `request`, `resilience`, `response`, `scheduler`, `storage`,
  `transport`, `trust`, and `validation`.
- **Zap bridge & Gin:** removed `go.uber.org/zap` and `github.com/gin-gonic/gin` from `dx-common-go`'s `go.mod`,
  deleted `internal/logging`, `internal/logx`, and `internal/errors.WriteGinError`, and removed deprecated
  zap-typed signatures (`App.Log`, `RouterSpec.Logger`, `Options.Log`, `Bus.WithLogger`, `NewShadow`,
  `executor.New`, `dxsql.WithLogger`, `httpx.WithLogger` now take `*slog.Logger` directly).
- **Phase 6 deprecated escape hatches:** removed `dxsql.WithTracer`, `manifest.FromOpenAPI`, `redis.NewStore`,
  and `ratelimit.Collector` (down to 14 permanent protocol/driver escape hatches in `api-escape-hatches.txt`).

## [Unreleased] — v0.6.0

Roadmap Phase 4, "fill the gaps" (owner's order, 2026-12-14): the platform stops depending on the legacy tree,
then gets homes for event consumers, gRPC clients, e-mail, auditing, metrics, migrations, scheduling and a TLS
listener. Every service builds and passes its tests against this release unchanged.

Roadmap Phase 5 (fleet migration, 2026-12-14 on): homes for what services still import from the legacy tree.

### Added

- **Platform `identity.Subject` propagation in `platform/grpc/server`** (Phase 5, for `dx-catalogue-go`):
  `subjectInterceptor` now publishes `identity.Subject` (via `subjectmap.FromUser`) onto the RPC context alongside the
  legacy `auth.DxUser`, matching `platform/http/middleware.Resolve`. Migrated gRPC handlers can read
  `identity.From(ctx)` directly without importing legacy `auth`, while unmigrated gRPC servers continue working
  unchanged.

- **Passive exchange-check error sentinels on `platform/events/amqp`** (Phase 5, for `dx-marketplace-go`), so a
  service confirming externally owned exchanges at startup can distinguish a missing exchange from an unreachable
  broker without importing the legacy `messaging/rabbitmq` package:
  - `amqp.ErrExchangeNotFound` and `amqp.ErrNotConnected` re-export the exact sentinels returned by
    `Bus.CheckExchange` and `audit.Publisher.Check`.

- **Edge helpers on `platform/http`** (Phase 5, for `dx-gateway-go`), so an ingress proxy outside `httpx.NewRouter`
  can leave legacy `transport/headers` and `middleware` without duplicating security-sensitive lists:
  - `httpx.StripSubjectHeaders(h)` removes every `X-Subject-*` / `X-Agent-*` / `X-Delegation-Id` header that
    `ForwardSubject` can mint, backed by the single canonical list in `internal/transport/headers`.
  - `httpx.HeaderAttestation` (`"X-Dx-Attestation"`) names the Policy Decision Point (PDP) signed data-access
    attestation header.
  - `httpx.RequestID` exports the platform's correlation-ID middleware (honouring valid inbound `X-Request-ID`,
    generating a UUID otherwise, echoing it, and populating `httpx.RequestIDFrom`).
  - `platform/http/middleware.BearerJWT(cfg)` validates direct end-user Bearer JWTs and publishes `identity.Subject`
    without trusting inbound `X-Subject-*` headers or installing a mandatory workload gate, preserving dev-mode
    synthetic user injection when `jwt.enabled` is false.

- **Delimiter hierarchy listing and multipart uploads on `platform/storage/s3`** (Phase 5, for
  `dx-files-connect-api-go`), so a service that lists virtual folders or streams large or browser-driven multipart
  uploads can leave the legacy `storage/s3` package:
  - `s3.Store.ListLevel(ctx, prefix, delimiter)` returns a `s3.ListResult` (`Objects` directly beneath `prefix` and
    grouped `Prefixes` sub-folders; an empty delimiter defaults to `"/"`).
  - `s3.Store` gains the multipart upload lifecycle (`InitiateMultipartUpload`, `UploadPart`, `PresignUploadPart`,
    `CompleteMultipartUpload`, `AbortMultipartUpload`, `ListMultipartUploads`) along with `s3.CompletedPart` and
    `s3.MultipartUpload` — with zero AWS software development kit (SDK) types in the exported signatures.
    `PresignUploadPart` honours `Config.PublicEndpoint` so browser clients upload parts straight to the public host.
  - All `*s3.Store` operations pass backend errors through `mapErr`, turning S3 not-found responses (`NotFound`,
    `NoSuchKey`, and `NoSuchUpload`, including unmodeled operations whose error code carries them) into
    `storage.ErrNotFound` while keeping the underlying cause in the chain.
  - `platform/storage/s3/s3_test.go` and `platform/storage/s3/parity_test.go` verify `ListLevel` pagination, the
    multipart lifecycle, `PublicEndpoint` presigning, and `ErrNotFound` parity against the internal client.

- **Delegated callers on the platform side** (owner's choice (a), 2026-12-16), so a service that stores or forwards
  its caller's delegation can leave the legacy `auth` and `transport/headers` packages:
  - `identity.Delegation` gains `Delegator` (a delegation token's `did`), `Agent` (`act.sub`) and `Delegatee` (the
    caller of a resolved `did` delegation, Java `delegatee_sub`), each as the credential stated it, whatever `Kind`
    and `Actor` say. `Kind` and `Actor` name one mechanism per request, so a credential carrying several (a `did`
    with an agent's `act`, say) used to lose the rest, and a `KindUser` `Actor` could not say whether it was a
    delegatee or a delegator. `middleware.SubjectFrom` fills them; every field the Subject already had keeps the
    value it had for every input.
  - `platform/grpc.ForwardSubject(ctx, subject)` and `httpx.ForwardSubject(req, subject)` pass the caller on as it
    arrived, delegation included, in exactly the headers (metadata) the legacy `headers.Project` (+ `Apply`) sends
    for the same caller, so the receiving service cannot tell which path the sender is on. They refuse what
    `Project` refuses, and a delegation the resolver could not have produced (`Kind`/`Actor` set by hand without the
    claim they name), since part of it would not travel. `WithSubject` is unchanged and still refuses a delegated
    subject. Users: dx-subscription-go (gRPC, to the catalogue) now; dx-gateway-go and dx-catalogue-go (HTTP,
    `headers.Project(user)` + `Apply` today) at their service steps.
  - Proof: `internal/auth/subjectmap/parity` runs every combination of the legacy caller's 13 fields (124,416
    callers, including equal ids and the commas `Project` refuses): the Subject's existing fields equal the previous
    `SubjectFrom`'s, the Subject converted back equals the legacy caller, and both forwarders' output equals
    `Project`'s byte for byte. The one input not carried: a grant id (`delegation_id`, `X-Delegation-Id`) with no
    delegator, agent, app, delegatee or scope. The Subject has no delegation to hold it in (making one would change
    `IsDelegated`), so the forwarders do not send it; the test names that case.
  - The conversion between the legacy and platform callers now lives in `internal/auth/subjectmap` (both
    directions), moved unchanged from `middleware.SubjectFrom`.

- **`platform/http/openapi`, the home for OpenAPI** (replaces the legacy `openapi` package, which stays until Phase
  6). `Load`/`LoadFile` give a `*Document`; `RouterSpec{OpenAPI: doc.Mount(openapi.FromConfig(cfg.OpenAPI))}` makes
  the router serve it at `DocsPath` (`/openapi.json`, plus the Swagger UI page with `swagger_ui_enabled`) and check
  requests (`validate_requests`) and JSON responses (`validate_responses`) against it. A refusal goes through the
  router's error path, so a `ProblemWriter` or response style shapes it like any other error; with neither, the
  bytes are the legacy middleware's (`openapi/parity_test.go` compares both, with and without a service writer,
  wording hook and response checks). `Options.Detail func(Failure) string` words the 400: a `Failure` says where
  (parameter or body), what kind (`KindMissing`, `KindEmpty`, `KindMalformed` with the raw text, `KindInvalid` with
  the broken `Rule`: keyword, field path, limits; `KindContentType`, `KindNotJSON` with line and column) without the
  checking library's types, so services stop importing kin-openapi to word errors. A forbidden extra property is
  reported as `additionalProperties` (the library calls it `properties`). `platform/http` itself does not import the
  library: `RouterSpec.OpenAPI` is a small interface, so a service without a document does not build it in.
- **`platform/authz/policy` and `platform/authz/check`, the homes for `auth/fga`** (owner's choices, 2026-12-15;
  `auth/fga` stays unchanged until Phase 6). `auth/fga` was dx-authz-go's contract, not a library wrapper, and it is
  split by what each part is:
  - `policy.Request` and `policy.SubjectType`: the body of the `policy.create`/`policy.delete` messages dx-acl-go
    and dx-catalogue-go send dx-authz-go (was `fga.PolicyRequest`, `fga.SubjectType`).
  - `check.Request` and `check.Response`: the contract of dx-authz-go's `POST /v1/check` (was `fga.CheckRequest`,
    `fga.CheckResponse`). Not deprecated: dx-authz-go still serves the endpoint.
  - `check.Client`, `check.New`, `check.Config`, `check.AuthzWorkload`: the `/v1/check` client (was `fga.Client`).
    **Deprecated on arrival**: decisions go through `platform/authz/client` (AuthZEN). It has a home because
    dx-gateway-go still enforces through `/v1/check` (`AUTHZEN_MODE` legacy or shadow) and three services keep
    `authz.mode=legacy`; it goes when they have moved. Same requests, headers, timeout, circuit breaker, workload
    credential and answer reading; only the error prefix is new (`authz check:`; no service matches on it). The
    retry policy is not carried over because it never applied: a check is a POST, which is not retried.
    `Config.ServiceName` is kept, unused, so config files that set `service_name` still load.
  - Not carried over: `CreatePolicy`, `DeletePolicy`, `ListPolicies`, `AddGroupMember`, `RemoveGroupMember` and
    their types. They call `/v1/policies` and `/v1/groups/…`, which dx-authz-go does not serve, and no service calls
    them.
  `auth/fga/parity_test.go` pins old and new together: the same fields and tags, and both clients sending the same
  request and reading the same decision for eight kinds of answer.
- **`platform/search/elastic/{client,query,repository,mapping,indexing}`, the home for the Elasticsearch packages**
  (owner's choices, 2026-12-15). They are for what `platform/search`'s engine-neutral `Query` cannot say
  (aggregations, geo filters, fuzzy matching, script updates, deep paging); start with `platform/search`. The code
  moved unchanged from `database/elasticsearch/*` (and the client from `internal/`). The old paths forward to it
  (generated aliases, so old and new values are the same types) until Phase 6. Two differences:
  - `client.Config.Logger` is a `*slog.Logger` (was `*zap.Logger`), at the old path too, since that `Config` is an
    alias. A struct field cannot take either logger type; no service sets it. Request lines now carry the
    request's context (request id, trace).
  - `indexing.Worker` stays at the old path only. Run a periodic sync as a `platform/schedule` Job, which adds
    metrics, tracing and singleton runs.
- **`platform/http/conditional`, the home for conditional GET** (the last part of the legacy `health`, `middleware`
  and `httpserver` packages without a platform equivalent; those stay until Phase 6). `ETag(body)`,
  `NotModified(w, r, etag)` and `Middleware(maxBytes)` replace `middleware.ETagFor`, `middleware.NotModified` and
  `middleware.Conditional`, with the same tags, so tags clients cached before a service moves still match
  (`middleware/conditional_parity_test.go` compares both). One fix: a handler that sets its own `ETag` and writes
  without calling `WriteHeader` keeps its tag (the legacy middleware replaced it). Not carried over:
  `NotModifiedSince` (no service calls it). The rest of those three packages already has a home, so a service step
  maps it rather than waiting for new code:
  - `httpserver.New`/`Start`: `bootstrap` runs the HTTP server (timeouts, graceful drain, TLS listener).
  - `health.NewHandler`, `Register` and the checkers: `platform/observability/health` (`Registry.Add`, `AddOptional`,
    `CheckerFunc`), which the router mounts at the same `/healthz/live` and `/healthz/ready` with the same status
    codes. The bodies differ (`{"status":"up"}` for `{"status":"alive"}`; `{"status":…,"checks":[…]}` for
    `{"ready":…,"services":{…}}`); dx-gitops reads only the status (Kubernetes probes in `charts/dx-service`,
    `curl` smoke tests). Database and stack components register their own probes; `health.NewCustomChecker(name, f)`
    becomes `Add(name, health.CheckerFunc(f))`.
  - `middleware.RequestID`, `Logger`, `StandardGin`/`StandardStack` and chi's `Recoverer`: `httpx.NewRouter` installs
    the same chain (request id with the same header checks, request log, real IP, CORS, compression, recovery,
    timeout); `middleware.RequestIDFromCtx` is `httpx.RequestIDFrom`.
  - `middleware.Wrap` (gin adapter): no home; gin leaves the fleet with the SADx steps.
- **The Redis home is `platform/cache`** (the legacy `cache` and `database/redis` packages stay until Phase 6). It
  needed no new code, so a service step maps the old names; two services use them (dx-dataplane-ogc-go,
  dx-gateway-go). `platform/cache/memory_parity_test.go` and `platform/cache/redis/parity_test.go` run old and new
  side by side:
  - `cache.Cache`, `cache.NewMemoryCache`, `database/redis.NewCache`: a `cache.Cache` from `bootstrap`
    (`app.Cache()`, `stack: cache: redis` or `memory`), or one built with `cache.New` over `cache.NewMemory()` or
    `rediscache.Open`.
  - `cache.GetOrLoad(ctx, c, key, ttl, load)`: `cache.GetOrLoad(ctx, c.TTL(ttl), key, load)`. The same bytes under
    the same key with the same expiry, so old and new pods share entries during a rolling deploy, and both serve from
    the loader when Redis is down. `bootstrap`'s cache puts the service name in front of every key (see
    `ExampleScope_Key`), so a service whose first step goes through `bootstrap` starts with an empty cache once.
  - `database/redis.NewClient`, `Config`: `rediscache.Open`, `rediscache.Config`, with the same `addr`, `password`,
    `db` and `pool_size` keys. Both check the connection when they start. `enable_tracing` goes: tracing is always
    on, and records nothing until the service turns tracing on.
  - `database/redis.Allow`: `rediscache.Store.Allow`. The store is a `platform/ratelimit.Store`, so
    `ratelimit.New(store, policy)` takes it with no adapter. The same counter under the same key and the same
    decisions; both refuse with an error when Redis is down. One fix: a counter that has no expiry (the legacy code
    set it in a second step, which could be lost) now gets one, where the legacy code blocked that key for good. It
    uses `EXPIRE … NX`, which needs Redis 7 or later; the legacy code did not.
  - `Client.Underlying()`: `Store.Client()`, the named way out to the Redis driver for commands `platform/cache` does
    not have (for example `SCAN`).
  - Not carried over, because no service uses them: `CacheHelper`, `CacheKey`, `RedisCache`, and in
    `database/redis` `SetJSON`, `GetJSON`, `GetOrSet`, `Delete`, `Exists`, `TTL`, `Increment` and `Mutex` (their
    platform forms are the `Scope` methods `Set`, `Get`, `Delete`, `Exists` and `Lock`).
- **Existing message contracts on the event bus** (owner decision 2026-12-14: wire format unchanged). `Topic.Raw()`
  publishes the payload alone, byte for byte what today's consumers read (dx-authz-go's `org.member.*` and `policy.*`
  messages); `Topic.To(destination)` publishes to another exchange, `To(events.Direct)` straight to the queue the
  topic names (RabbitMQ's default exchange: the controlplane's e-mail queue is read that way). `Event.Format`
  (`Envelope`, `Raw`) and `Event.Destination` say how an event travels and are not part of the envelope; the outbox
  keeps both beside the stored envelope (old rows read as envelopes). On receipt a message is an envelope when it is a
  JSON object with a non-empty `type` and a `payload` (dx-authz-go's rule), raw otherwise (then `Type` is the routing
  key and `ID` the AMQP message id); a body that is not JSON is still quarantined. A typed subscriber on a raw topic
  reads both shapes.
- **The consumer runner's home is the bus.** Subscribe options attach a consumer to an existing topology instead of
  the `<group>.<topic>` queue: `events.Queue(name)`, `events.Bind(patterns...)` (topic-exchange wildcards, which the
  in-memory bus now follows too: `events.Matches`), `events.From(exchange)`. `Topic.Subscribe` and the new
  `events.Subscribe` take them; a bus implements `events.SubscriberWith` to honour them (both SDK buses do), and one
  that does not refuses options rather than ignoring them. The RabbitMQ bus keeps the runner it had (reconnect,
  attempt cap, dead-letter queue, trace continuation).
- `rabbitmq.exchange_name` is accepted as another name for `rabbitmq.exchange` (several services' configs use it);
  `exchange` wins when both are set.
- **Optional components connect in the background.** `stack.Env.Optional` tells a driver the component was
  declared `optional: true`; the RabbitMQ driver then keeps a bus that is down at start-up (publishes fail until it
  connects, consumers start when it does, readiness reports it without depending on it) instead of handing the
  application nil. A required broker that is down still stops the boot with its host named.

- **`platform/grpc/client`**, the home for outbound gRPC: `Dial(cfg, opts...)` gives a `*Conn` (a
  `grpc.ClientConnInterface` for generated clients) with keepalive, TLS from config, tracing, retry with a circuit
  breaker, the caller's `request_id` passed on as `x-request-id`, and `WithWorkload(signer, audience)` putting this
  service's workload credential on every call (a nil signer adds nothing). `Conn.Reachable` and `Conn.Check` for
  start-up logs and readiness. Config keys are those of `grpc/client` (`target`, `tls`, `ca_cert_path`, …).
  `dxlog.Lookup(ctx, key)` reads a correlation value back from the context.
- **`platform/email`**, the home for e-mail notifications: `email.New(cfg, bus, source, log)` sends `Message`
  (schemaVersion 2) with `Send`/`SendAsync` and the controlplane's `TemplateRequest` with `SendTemplate`, over the
  event bus. A parity test shows the same exchange, routing key, body, message id and type property as
  `notify/email`'s `Sender` and `Notifier`. The message types moved here; `notify/email.Event`, `Request`, `Entity`
  and the constants are aliases of them.
- **`platform/audit`**, the home for auditing: `Record` and `GatewayEvent` (same JSON, including the
  `asset_sort_discription` spelling the consumer expects), `Middleware`, `SetAction`, `FromCtx`, `NewRecord(ctx,…)`,
  `Record.SetActorFrom(ctx)`, and a `Publisher` (`Open(cfg, log)` on its own connection, or `New(bus, cfg, log)`).
  A parity test shows the same record as `auditing` for a direct user, a delegation token, a resolved `did`
  delegation, an app credential and non-UUID ids.
- `events.WithKind` / `Event.Kind`: a transport label (RabbitMQ's message type property), kept by the outbox.
  `amqp.Config.SkipDeclare` (`skip_declare`): leave an exchange another system owns undeclared.
  `amqp.Bus.CheckExchange`.

- **`platform/schedule`**, the home for periodic jobs (the legacy `scheduler`, moved): `New(*slog.Logger)`,
  `Register(Job, ...JobOption)`, `Kick`, `Start`; panic recovery, metrics (same names: `scheduler_runs_total`, …),
  a span per run, jittered first tick. `WithSingleton(locker)` takes any `Locker` — `App.Transactions()` gives a
  PostgreSQL advisory lock with the same key as before, so old and new replicas exclude each other during a rolling
  deploy. `scheduler` forwards (aliases; `New` still takes either logger, `WithSingleton` still a `*pgxpool.Pool`).
- **`platform/observability/metrics`**: `Handler()` for `/metrics`, and `NewCounter` / `NewGauge` / `NewHistogram`
  with label values, so a service records its own metrics without importing Prometheus. Creating the same metric
  twice returns the existing one. `metrics.Handler` (legacy) serves the same registry.
- **HTTPS and mutual TLS in bootstrap** (`server.tls`: `cert_file`, `key_file`, `client_ca_file`, `min_version`):
  the HTTP listener serves TLS when a certificate is set, re-reads a rotated certificate without a restart (a bad
  re-read keeps the last good one), and with `client_ca_file` requires a client certificate signed by those CAs.
  `Spec.TLS` adjusts the TLS configuration for what config cannot say (a trust store that changes at run time).
  Misconfiguration stops the boot with the file named. The `listening` log line says `tls=true|false`.
- `platform/grpc.WithSubject(ctx, subject)`: the end user an outgoing gRPC call is made for, in the metadata the
  SDK's gRPC server reads back (it replaces building `transport/headers.Project` by hand). A delegated subject is
  refused rather than forwarded without its delegation.
- `platform/security/mtls` and `platform/security/trust`: the legacy `mtls` and `trust` packages, moved; the old
  paths forward.
- `platform/security/envelope`: the legacy `crypto/envelope` package (encrypt-then-sign on P-256), moved without
  change (Phase 5, 2026-12-15); `crypto/envelope` forwards. Same token format, so a token sealed through either path
  opens through the other. Users: dx-officer-app-backend-go (`internal/sealer`), dx-sadx-adaptor-go (`internal/dpoe`);
  their service steps change the import path only.
- `platform/storage/s3/sts`: the legacy `storage/s3/sts` package (short-lived, prefix-scoped S3 credentials through
  AWS STS AssumeRole), moved without change (Phase 5, 2026-12-15); `storage/s3/sts` forwards. Same policy JSON and
  calls. `ReadActions` and `ReadWriteActions` are copies at the old path (assigning to one there would not reach the
  new package; nobody does). User: dx-files-connect-api-go (`internal/service`), whose service step changes the
  import path only.
- `platform/profile/dxaccess`: the DX role names (`RoleCosAdmin` = `"cos_admin"`, …), delegation-scope names
  (`ScopeDataAccess` = `"data-access"`, …), `RoleSet`, `ScopeSet` and `AllSystemScopes`, moved from
  `auth/authorization` without change (Phase 5, 2026-12-15). They sit on the DX-profile side because they are the
  strings in DX tokens, a DX convention. `auth/authorization` forwards every name (aliases and the same typed
  constants), so the strings a service puts in `Route.Roles` are unchanged. A new test pins the five role strings,
  as one already pinned the scopes. Users: 10 services (29 files), whose steps change the import path only.
- From `dev` (PRs #46, #47, synced 2026-12-15), carried to the platform so a migrated service sends and records
  what it does on `dev`: `identity.Subject.Issuer` (the caller's token issuer; `middleware.SubjectFrom` fills it),
  `platform/grpc.WithSubject` now forwards the display name and issuer (`X-Subject-Name`, `X-Subject-Issuer`, the
  headers the legacy `headers.Project` writes), `platform/audit` records fill `issuer`, and
  `audit.Record.SetAsset(item)` fills the asset fields from a catalogue item (same code and mapping as
  `auditing.Record.SetAsset`; parity-tested). `transport/headers` forwards the two new header names.
- From `dev` (5e5b0ad, synced 2026-12-16), carried to the platform: `platform/storage/s3.Config.PublicEndpoint`
  (key `public_endpoint`, also under `stack:` `minio:`/`s3:`), the address presigned URLs name when the service
  reaches the store at an address its users cannot. Empty keeps today's URLs. Same key and behaviour as the older
  `storage/s3` package, which gained it on `dev`. The PEP client's operation stamp from the same commit arrived in
  `platform/authz/client` with the merge.
- `openapi.DefineStringFormat(name, pattern)` (`platform/http/openapi`): request checking enforces `format: <name>` on
  strings. A format the OpenAPI standard does not define (such as `uuid`) is otherwise not checked. Process-wide;
  define before serving. For dx-registry-go, which registered `uuid` on kin-openapi itself.
- `platform/events/amqp/queue`: RabbitMQ for a service that owns its queue, with no driver type in its API.
  `NewConsumer` (an ordered `Topology` of `Exchange`, `Queue(name, DeadLetterTo(x))` and `Bind`, declared on every
  connect; nil declares nothing), a `Handler` that receives a `Delivery` (body, message id, type, headers as decoded)
  and returns `Ack`, `Requeue` or `DeadLetter`, `NewPublisher` with message id, type and headers, slog loggers, and
  `Broker` (the `databroker` block). The legacy runner and publisher underneath, unchanged. For dx-notification-go,
  whose queue names and retry headers are an existing contract `events.Bus` would change. Tested on a real RabbitMQ.
- `queue.MessageTTL(d)` (`platform/events/amqp/queue`): a queue's message time-to-live (`x-message-ttl`). A TTL that
  fits in 32 bits is declared as a 32-bit integer, the type a service's own `int32(…)` declaration used, so the queue
  is declared the same way; a longer one as a 64-bit integer. For dx-authz-go's `policy.operations` queue (24 hours,
  dead-lettered to `authz.dlx`); a real-RabbitMQ test redeclares that hand-written queue and the `Topology` over each
  other both ways.
- `profile.DXAuth.OptionalAuthenticator()`: the dx identity component's caller check in optional mode
  (`middleware.Optional`), built from the same `jwt`, `workload_verifier` and `auth` blocks as `Authenticator`. A
  request with no credential goes on with no caller; a present but invalid one is still refused, and with a workload
  verifier a call without a valid workload credential still is. For a service whose callers are other services
  asking about someone named in the request (dx-authz-go, the decision point); use it in `RouterSpec.Auth` with
  `AllowAnonymous`.
- `events.Broadcast()` (`Subscription.Broadcast`): every running copy of a service receives every message, each on a
  private queue (on RabbitMQ: not durable, exclusive, deleted with its connection, named `<queue>.<host>.<uuid>`; no
  dead-letter queue). For news every copy must act on, such as dropping a revoked credential from its cache. The
  in-memory bus gives each broadcast subscription its own delivery. Tested on a real RabbitMQ.
- **`platform/profile/dxappid`, the home for `auth/appid`** (Phase 5, owner's option (a), 2026-12-15). The client
  (`VerifyAppId` with its cache, `ResolveDelegation`, `CheckItemAccess`, `GetItem`, `Invalidate`), `Middleware`,
  `DelegationMiddleware` and the token source moved without change (same 401/403 bodies, gRPC calls and error
  strings); `auth/appid` forwards them. `RevocationConsumer` is new on `platform/events` (broadcast subscription on its
  own bus with `SkipDeclare`): same config keys, exchange, binding key `##`, queue names and handling of each message;
  it takes a `*slog.Logger`. `auth/appid/revocation_parity_test.go` runs old and new on a real RabbitMQ. One
  difference an operator can see: the new listener holds two connections to the revocation vhost (the bus opens a
  publishing connection it does not use), where the old held one. Users: dx-gateway-go, dx-dataplane-proxy-go,
  dx-dataplane-rs-go.
- `filter.Spec.Alias(old, canonical)` and `Spec.Allow(names...)` (owner decision 2026-12-14: move list endpoints
  without breaking clients). `Alias` accepts an older parameter name for one the spec parses: the legacy list
  parser and the Java services name the end of a time range `endtime`, this package `endTime`, so
  `spec.Alias("endtime", "endTime")` keeps those clients working; a request with both names is a 400. `Allow`
  accepts names the spec does not parse (a search term the handler reads, or parameters existing clients send
  that the endpoint ignores). Both return a new spec and panic on a contract mistake, like `MustNew`.
- `filter.Request.Without(keys...)`: a copy of a parsed request without some exact-match filters, for a service that
  decides those filters itself (a column pinned to the caller, a value rewritten into other predicates).
- `dxsql.OrderBy(orders)`: renders a resolved order (`ListSchema.Compile`) as an ORDER BY clause, the sibling of
  `dxsql.Where`, for hand-written statements the query builder cannot express (dx-user-go reads asset requests
  as `to_jsonb`).

### Changed

- `grpc/client` and `grpc/appidpb` moved into `internal/` (as `grpc/authzpb` did in Phase 4) so
  `platform/profile/dxappid` can use them; both old paths forward. Generated code and wire contract unchanged.
- **No `platform/` package imports a legacy package any more, directly or indirectly** (Phase 4 exit criterion).
  The 14 legacy packages the platform was built on moved into `internal/`, where only the SDK can import them:
  `auth`, `auth/jwt`, `auth/resolver`, `errors`, `logging`, `messaging/rabbitmq`, `resilience`, `observability`,
  `transport/headers`, `transport/clientip`, `database/elasticsearch/client`, `storage/s3`, `grpc/authzpb`. Each
  old import path keeps a generated `forward.go` that re-exports every name (types as aliases, so values pass
  between old and new code), so no service changes; the forwarders go in Phase 6. `apidiff` reports each moved type
  as "changed from T to internal/…T", which is how it shows an alias; no name was removed and no signature changed.
- The migration runner's home is now **`platform/database/migrate`**, and its `Run` takes a context and a
  `*slog.Logger`: `Run(ctx, cfg, fsys, dir, logger)`. `database/postgres/migrate` keeps the old zap signature and
  forwards. Bootstrap's `Spec.Migrations` is unchanged.
- `Topic.Subscribe` takes trailing `...SubscribeOption`. Calls compile unchanged; only a method value stored in a
  variable of the old function type would need the new type (none in the fleet).
- `executor.New` accepts a `*zap.Logger` again, as well as a `*slog.Logger`, until Phase 5 (the same bridge as
  `scheduler.New` and `httpserver.New`). v0.3.0 made it slog-only on the grounds that no service called it, but
  dx-agent-runtime-go, which was not yet in the fleet check, passes a zap logger; it builds against `dev-next`
  again. A bare `executor.New(nil)` no longer compiles, because Go cannot tell which logger type `nil` is: write
  `executor.New(slog.Default())`, which is what `nil` meant (no service passes `nil`).

### Deprecated

- `auth/appid.RevocationConsumer`, `NewRevocationConsumer`: use `platform/profile/dxappid`'s, parity-tested.
- `auth/authorization.ForRoles`, `ForScope`, `ForRolesGin`, `ForScopeGin`: not carried to the platform. Routes are
  gated with `platform/http`'s `Route.Roles`; no service calls these (checked on `dev` and `dev-next`). Removed in
  Phase 6 with the rest of the legacy tree.

### Fixed

- `platform/events/amqp`: a subscription on a bus with `SkipDeclare` no longer declares the exchange; it checks that
  it exists and waits for it (not ready until then), as the option's doc always said. Nobody subscribed on such a bus
  before, so nothing changes for existing services.
- `executor`: a task's panic is logged before the task counts as finished. Before, `Shutdown` could return, and
  the process exit, before the line saying why the task died was written.

## [Unreleased] — v0.5.0

Roadmap Phase 3, in two parts.

**Sealing the public API:** the public API under `platform/` shows no third-party type except the escape hatches
named in `api-escape-hatches.txt`, and a check keeps it that way. The only service-visible behaviour change from
this part is one more metric on `/metrics` (below).

**The stack** (owner decision 2026-12-11): an application names a **profile** and switches **components** on and
off in `config.yaml`; bootstrap starts them in order, checks them, hands them to the application as interfaces, and
closes them in reverse. Also the bootstrap fixes of the closed PR #35 and the two bootstrap gaps.

Every service builds and passes its tests against this release unchanged. The one removal, `dxlog.GRPCCode`,
existed only on `dev-next`. Behaviour changes for existing services are listed under **Changed**.

### Added

- `api-escape-hatches.txt` and `scripts/apiguard.sh`: every third-party type the public API may show, each with a
  kind (`hatch` stays, `deprecated` goes in the phase its godoc names, `bridge` is the zap parameter of a symbol
  that stays) and a reason. The check fails on an unlisted type, on a `deprecated` entry whose symbol's godoc has
  no `Deprecated:` paragraph, and on an entry that matches nothing, so the list only shrinks. CI job `apiguard`.
  The checker is `vet/apiguard` + `vet/cmd/apiguard` in the vet module.
- `manifest.FromOpenAPIData(data []byte, opts)`: compiles an OpenAPI document given as YAML or JSON bytes, so a
  caller no longer imports the OpenAPI parser library to build the argument. A document that does not parse is
  `ErrInvalid`.
- `platform/stack`: component kinds (database, cache, events, storage, search, identity, api), `Driver` (plain data
  plus one `Open` function), `Profile` (a value: `Named`, `With`, `Enable`, `Disable`, `Optional`, `Suggest`),
  `Resolve` (profile defaults + the `stack:` block, every mistake reported with the choices that would work), `Start`
  (dependency waves, parallel within a wave, rollback on a required failure, nil handle for a failed optional one).
- `platform/profile`: the built-in profiles `Plain()` (PostgreSQL + plain JSON) and `DX()` (DX envelope, DX caller
  resolution), and the drivers they link: postgres; memory cache; rabbitmq, memory events; memory storage; memory
  search; oidc, keycloak, dx; api dx, plain, envelope.
- Opt-in drivers, each in its own package so only a service that adds one links its library:
  `profile/redisdriver.Redis` (about 5 MB of binary), `profile/s3driver.MinIO` and `.S3` (about 10 MB),
  `profile/elasticdriver.Elasticsearch` (about 17 MB). A service adds them in main:
  `profile.DX().With(s3driver.MinIO)`. Linking all of them from `platform/profile` made every service on a profile
  about 33 MB larger (dx-user-go: 55 → 89 MB); the built-in profiles name them with `Profile.Suggest`, so `dx stack`
  lists them as `(opt-in)` and a `config.yaml` turning one on without the import stops the boot with the package to
  import. A test keeps `platform/profile` free of the Redis, AWS and Elasticsearch libraries.
- `bootstrap.Spec.Profile`; `App.Database()`, `Transactions()`, `Cache()`, `Events()`, `Storage()`, `Search()`,
  `bootstrap.Use[T]` (custom kinds), `App.Stack()`; `App.HealthChecks()`, `Authenticator()`, `ResponseStyle()` for
  `httpx.RouterSpec{App: app}`. Asking for a kind that is off stops the boot with the `config.yaml` lines that would
  turn it on. `Database()` and `Transactions()` work with or without a profile (they return what `Deps.Postgres`
  opened) and, unlike the `DB` and `Tx` fields, stop the boot when there is no database instead of returning nil.
  Accessors may also be used in `Spec.GRPC`.
  `DX_BOOT_MODE=config-check` prints the stack and validates every enabled component's block.
- `profile.DXAuth`, the dx identity component's handle: `Authenticator()` for the router and `Workload()`, the
  workload verifier to give the gRPC server, so both transports check callers with one verifier.
  `stack.AuthenticatorProvider` lets an identity handle carry its HTTP check; `App.Authenticator` accepts either.
- `dx stack [main package]`: prints a service's stack (profile, driver per kind, who chose it, start wave) by
  running its main (`./cmd/server`, else `.`) in config-check mode; says so when the service declares no profile.
- `platform/storage` (object storage port, memory store, `storage/s3` for S3 and MinIO, `storagetest` conformance
  suite) and `platform/search` (search port with a small query type, memory engine, `search/elastic`,
  `searchtest`), pulled forward from Phase 4.
- `platform/http/style` and `RouterSpec.Style`: response styles `dx` (the default, unchanged), `plain` (RFC 9457
  errors) and `envelope` (fixed fields and key names from config). `RouterSpec.App`. `Problem.Code`.
- `errors.Define(code, status)` for an application's own error codes; `errors.CodeForStatus`.
- `config.Open` / `config.Source`: reads blocks the service's struct does not declare, with Load's rules.
- `server.drain_delay` (default 5s); `health.Registry.SetDraining`, `Draining`, `Names`.
- `events/amqp` `Bus.Connected` and `Bus.WaitConnected(ctx)`: `Open` does not fail on an unreachable broker (the
  publisher redials in the background), so the stack's rabbitmq driver waits up to 10 s for the first connection
  and fails the boot with the broker's address otherwise; its readiness check includes the publisher.
- `examples/quickstart` (a JSON API on PostgreSQL in about 90 lines) and `examples/stack-tour` (every component,
  with a `compose.yaml`).

### Changed

- The dx identity driver builds its workload verifier with `workload.FromConfig`: an unset
  `workload_verifier.enforcement` now stops the boot instead of switching verification off (ROADMAP P0-17).
- `ratelimit`: the `dx_ratelimit_decisions_total` metric registers itself in the default registry (the one
  `/metrics` serves) when the first limiter is built. Before, the caller had to register `Collector()`, and the
  only caller (dx-gateway-go) never did, so the metric that shows a limit failing open was never exported. A
  service that registers `Collector()` itself still works (it gets "already registered").
- `dxsql.Option`'s parameter is now an SDK-internal type, so options come only from SDK constructors
  (`dxsql.WithLogger`, `pgx.Tracer`). No service builds an `Option` by hand.
- Shutdown: `server.shutdown_timeout` is one total budget (drain ≤50%, workers ≤75%, closers ≥25%), not a
  per-phase limit. After a stop signal readiness reports 503 while the listeners keep serving for `drain_delay`.
  **A service's shutdown now takes up to 5 s longer by default**: keep `drain_delay + shutdown_timeout` under the
  orchestrator's grace period (Kubernetes 30 s; Docker Compose 10 s unless `stop_grace_period` is set), or set
  `SERVER_DRAIN_DELAY=0s`.
- gRPC keeps serving through the drain delay and drains beside HTTP, before workers stop (it used to stop at the
  signal itself).
- A `Background` worker that returns early (nil, before shutdown) is restarted with backoff instead of staying
  stopped; backoff resets after a minute of healthy running.
- New log lines: `boot stage done` (config, telemetry, migrations, components, wire), `component started`,
  `stack`, one `started` summary, and one line per shutdown phase and closer.
- openapi request validation: the problem's `errors` list names the failing field and never echoes the input; the
  `ValidationDetail` hook still sets the detail.

### Deprecated

- `dxsql.WithTracer` (a pgx type in the SQL port's API): use `platform/database/sql/pgx.Tracer`. No caller.
- `manifest.FromOpenAPI(*openapi3.T, …)`: use `FromOpenAPIData`. Caller: dx-gateway-go `internal/oppolicy`.
- `cache/redis.NewStore(*redis.Client)`: use `Open`. No caller.
- `ratelimit.Collector()`: nothing to do, the metric registers itself. No caller.

### Removed

- `dxlog.GRPCCode` (added in v0.3.0, only on `dev-next`): it put a gRPC type into the API of the logging package
  every service imports. `dxlog.Err` still logs `grpc_code`; to act on a downstream's gRPC failure use
  `platform/grpc.FromStatus`. The deprecated `logging.GRPCCode` keeps working.

## v0.4.0 — not yet tagged

The enforcement kit (roadmap Phase 2): one lint configuration and one set of analyzers for every service, shipped with
the SDK, so a service is held to the SDK's "one way" rules by the version it builds against. Nothing here changes a
service's build: the public API is unchanged (`scripts/apidiff.sh`), the library's `go.mod` is unchanged, and every
service builds and passes its tests against this release unchanged. A service adopts the kit when it chooses to.

### Added

- `dx lint config [-check] [-print]`: writes a service's `.golangci.yml` from the kit embedded in this SDK version,
  keeping the service's ratchet block (`# BEGIN dx-lint-ratchet` … `# END dx-lint-ratchet`); `-check` fails when
  the file differs, for CI. The kit: `depguard` lists `one-way-to-log`, `-serve-http`, `-sql`, `-message`, `-cache`,
  `-configure`, `-handle-tokens` (zap, logrus, std `log`, gin, chi, pgx, amqp091, go-redis, viper, godotenv,
  golang-jwt and their siblings); `sloglint` as the SDK uses it; `forbidigo` on `fmt.Print*` and `os.Getenv`/
  `LookupEnv`/`Environ` outside tests; paths relative to `go.mod`.
- `vet/`, a new Go module (`github.com/datakaveri/dx-common-go/vet`) with `dxvet` and two analyzers: `sqlpaging`
  (hand-written SQL `LIMIT`/`OFFSET`; page with `dxsql` `Query.Paged(ctx, paging.Request)` or `Query.Keyset`) and
  `ownserver` (a service starting its own HTTP/gRPC server or listener; `bootstrap.Run` serves `Spec.Wire` and
  `Spec.GRPC`). Exceptions are `//dxvet:allow <analyzer> <reason>`; a directive without a reason, or one that
  suppresses nothing, is itself reported. It is a separate module so `golang.org/x/tools` never enters the
  library's or a service's dependency graph.
- `dx vet [packages]`: builds `dxvet` from the SDK checkout the service resolves (its `replace` or `go.work`) and
  runs it. Not a `tool` directive in the service: that would raise the service's `x/crypto`, `x/net` and `x/sys`.
- `scripts/fleet-check.sh --lint`: per service, the findings of the bare kit and of `dxvet`, against this tree
  through a throwaway `go.work`. A report, not a gate.
- `scripts/apidiff.sh [BASE]`: every public API change since the merge base. CI runs it on pull requests and fails
  when there are incompatible changes and `CHANGELOG.md` does not change.
- CI: runs on `dev-next` pushes; jobs `vet` (the vet module), `lint-kit` (the kit loads; `examples/` passes it and
  `dxvet` with no exceptions) and `apidiff`.

### Changed

- `examples/minimal-service` no longer carries a default Postgres DSN in code (the kit's `gosec` flags it); the DSN
  comes from `config.yaml` or `POSTGRES_DSN`.

## v0.3.0 — not yet tagged

Logging moves from zap to the standard library's `log/slog` (ADR-0001). Every service builds and passes its tests
against this release unchanged (checked with `fleet-check`); nothing here requires a service change today.

### Added

- `platform/observability/log` (imported as `dxlog`): the one way to log.
  - `New(Config) (*slog.Logger, error)` builds the service logger. Bootstrap calls it; services do not.
  - `Err(err)` logs an error. The pipeline adds `dependency`, `target`, `grpc_code` and `timeout` when the error
    carries them, and masks credentials in its text.
  - `With(ctx, attrs...)` adds correlation attributes to a context; every `*Context` log call under it carries
    them.
  - `IsDependencyFailure(err)`, `GRPCCode(err)`.
  - `logtest.New(t)` records lines for assertions, replacing `zaptest/observer`.
- `bootstrap.App.Logger` (`*slog.Logger`), also installed as `slog.Default`, so the standard `log` package and any
  library on `slog` write to the same stream.
- Log correlation without code in services: `request_id` and `user_id` on every line logged during an HTTP request;
  `request_id` from the `x-request-id` metadata during a gRPC call; `topic`, `group` and `event_id` in event
  consumers; `worker` in `app.Go`/`app.Background` workers; `task` in executor tasks. `trace_id` and `span_id` come
  from the active span.
- `.golangci.yml`: `sloglint`; `depguard` rules that deny `go.uber.org/zap` outside the bridge (with a ratchet list
  that only shrinks) and the standard `log` package.
- `CHANGELOG.md`.

### Changed

- A component given no logger now logs to the platform logger. Before, a nil logger meant `zap.NewNop()` and its
  lines were dropped. This affects `RouterSpec.Logger`, `grpc/server.Options.Log`, `events/amqp`, `executor`,
  `authz/client.NewShadow`, `database/sql.Open`, the events outbox dispatcher and the legacy `notify/email`,
  `messaging`, `database/postgres/migrate` and `scheduler` packages.
- The console format (`log_format: console`, or `auto` at a terminal) is now slog's text format, without colour:
  `time=15:04:05.000 level=INFO caller=file.go:12 msg="order created" order_id=o-1`. The JSON format is unchanged:
  the same keys (`ts`, `level`, `caller`, `msg`, `service`, `version`) and values; only key order may differ.
- `logging.New` (deprecated) now writes the timestamp under `ts`, as bootstrap always has, instead of `time`.
- `httpx.WithLogger`, `dxsql.WithLogger`, `auditing.NewPublisher`, `notify/email.NewNotifier`, `scheduler.New`,
  `httpserver.New` and `appid.NewRevocationConsumer` accept a `*slog.Logger` as well as a `*zap.Logger`.
- `executor.New` takes a `*slog.Logger`. (No service called it.)
- The events outbox dispatcher logs errors under the key `error` (was `err`), so the pipeline expands them.
- CI reads the Go version from `go.mod` (it had drifted to 1.25) and runs golangci-lint v2.15.0.
- `examples/minimal-service` is rewritten on `bootstrap`, `platform/http`, `platform/database/sql` and `log/slog`.

### Deprecated

Removed in roadmap Phase 5, once no service uses them:

- The `logging` package: `New`, `Config`, `Into`, `From`, `FromOr`, `ErrorFields`, `TraceFields`,
  `NewRedactingCore`; and the bridge `Compat`, `ToSlog`, `ToZap`, `ToZapContext`, `AsZap`.
- `bootstrap.App.Log`: use `App.Logger`.
- `*zap.Logger` in `RouterSpec.Logger`, `grpc/server.Options.Log`, `events/amqp.Bus.WithLogger`,
  `authz/client.NewShadow`, `notify/email.NewSender`. Leave them nil: the platform logger is the default.

### Migrating a service

Nothing is required for this release. To move a service off zap, follow `guides/migrate-zap-to-slog` in
dx-common-go-docs; dx-user-go is the worked example.
