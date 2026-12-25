# gateway

Data-plane `/v1` API gateway (docs/architecture/data-plane-gateway.md). A
stateless go-zero `rest.Server` with explicit per-route handlers (no goctl
`.api`, no `gateway` package, no `httputil.ReverseProxy`) that:

1. generates a `req_` + ULID request ID before auth and returns `x-request-id`
   on every response;
2. validates the optional `X-Client-Request-Id` header (ASCII, ≤512 chars);
3. authenticates API keys (`Authorization: Bearer sk-...`) via a single Redis
   `GET apikey:auth:<sha256>` (positive cache 60s, negative cache 5s) with a
   fail-closed PostgreSQL fallback;
4. validates the requested `model` against the in-process catalog snapshot
   (`active`/`deprecated` only; else 404 `model_not_found`, checked before rate
   limiting);
5. applies quota/rate limits through `internal/ratelimit` (concurrency → RPM →
   TPM reserve → monthly quota, single Lua script; Redis failures fail open);
6. forwards non-streaming requests to the upstream Router with `model` replaced
   by `router_model_id`, the client `Authorization` replaced by the internal
   service token header (`X-Platform-Service-Token`), plus `x-request-id` and a
   W3C `traceparent`;
7. maps upstream errors to the platform `/v1` envelope
   (docs/architecture/data-plane-gateway.md §10), backfills missing `usage`
   with the local estimator (`internal/estimator`) and emits a metering event
   (`CallRecord` + optional `UsageEvent`) to the Redis Stream `metering:events`.

Scope: IMP-10 covers the non-streaming request pipeline, auth, catalog,
`/v1/models*`, `/v1/embeddings`, `/healthz` and `/readyz`. IMP-11 adds SSE
streaming, upstream retries/breaker/timeouts and catalog snapshot refresh
(`catalog:version` + 30s poll); IMP-12 adds the metering fallback chain (XADD →
direct PG → disk spool → replay) and the `usage` consumer (`backend/usage`).
`stream: true` currently returns 400 `invalid_request` until IMP-11 replaces
the placeholder.

Metering delivery (ADR-0011, T-MT-04, `docs/architecture/data-plane-gateway.md`
§6): the enqueuer (`internal/metering.FallbackEnqueuer`) tries `XADD
metering:events`, then a short-retry direct PG write (same transactional dedup
+ detail rows + incremental aggregates), then writes a local disk spool file
(`Metering.SpoolDir`, atomic temp+rename) with a structured alert. A periodic
spool replay task (`Metering.ReplayInterval`) replays spooled events into PG
idempotently and removes each file after success. Metering never fails the
request. Upstream non-2xx responses record the whitelisted, scrubbed
`call_record.upstream_error` summary (`type`/`code`/`message` ≤1KB).

```sh
go run ./gateway -f gateway/etc/gateway.yaml
```

Endpoint reference and error codes: `API.md`.

Layout:

```
gateway/
  gateway.go         main package (conf.MustLoad, pgx, Redis, server.New, Start)
  etc/gateway.yaml   port 8080, DatabaseURL/Redis via env, Router endpoints,
                     timeouts, auth cache TTLs, metering stream, catalog refresh
  README.md          this file
  API.md             endpoint reference, configuration, examples, error codes
  internal/
    auth/            API-key authenticator (Redis cache + PG fallback using the
                     shared internal/apikey cache key/entry convention)
    catalog/         model catalog snapshot (atomic.Value; Resolve/List/Get)
    config/          config.Config (rest.RestConf + DatabaseURL/Redis/Auth/Router/Metering/Catalog)
    httpmw/          RequestID middleware + X-Client-Request-Id validation
    proxy/           Router Forwarder: body model rewrite, headers, error
                     mapping, non-stream usage backfill
    server/          server.New / NewWithClock: explicit routes, 404/405
                     handlers, /healthz, /readyz, chat/embeddings pipeline,
                     /v1/models handlers
    tracing/         W3C traceparent generation/validation (OTel seam for IMP-17)
```

Shared packages used: `internal/apperror` (envelope), `internal/apikey` (key
hash + auth-cache key/entry/negative-sentinel convention, ADR-0003),
`internal/reqid`, `internal/ratelimit` (IMP-09), `internal/estimator` (IMP-03),
`internal/metering` (event shape + Redis Stream enqueuer), `internal/dbtest`
and `internal/testutil/fakerouter` in tests.

## Configuration

`etc/gateway.yaml` (environment variables expanded with `conf.UseEnv()`):

| Key | Default | Meaning |
|---|---|---|
| `Port` | `8080` | HTTP listen port |
| `Timeout` | `300000` | go-zero network timeout (ms) |
| `DatabaseURL` | `${DATABASE_URL}` | PostgreSQL DSN |
| `Redis.Host` | `${REDIS_ADDR}` | data-plane Redis (auth cache, limiter, metering stream) |
| `Auth.CacheTTL` | `60s` | positive `apikey:auth:<sha256>` cache TTL |
| `Auth.NegativeTTL` | `5s` | negative cache TTL for unknown key hashes |
| `Router.Endpoints` | `${ROUTER_ENDPOINTS}` | static Router endpoints as a YAML/JSON flow list, e.g. `["http://router-1:9000","http://router-2:9000"]` (round-robin) |
| `Router.ServiceToken` | `${X_PLATFORM_SERVICE_TOKEN}` | internal service credential value |
| `Router.TokenHeader` | `X-Platform-Service-Token` | header carrying the internal credential |
| `Router.ConnectTimeout` | `1s` | dial timeout |
| `Router.NonStreamTimeout` | `300s` | non-stream total timeout |
| `Router.StreamFirstByteTimeout` / `StreamIdleTimeout` / `StreamTotalTimeout` | `60s` / `120s` / `30m` | streaming timeouts (IMP-11) |
| `Metering.Stream` | `metering:events` | Redis Stream name |
| `Metering.MaxLen` | `100000` | approximate MAXLEN trim |
| `Metering.SpoolDir` | `${METERING_SPOOL_DIR}` (default `/var/lib/sass/spool`) | per-pod emptyDir spool when XADD and direct PG write both fail |
| `Metering.PGRetries` | `2` | direct PG write attempts after XADD fails |
| `Metering.ReplayInterval` | `30s` | spool compensation replay cadence |
| `Catalog.RefreshInterval` / `VersionPollInterval` | `30s` / `1s` | snapshot refresh knobs (IMP-11) |

The go-zero native timeout/max-bytes/breaker/shedding middlewares are disabled
in `Middlewares` because the gateway enforces its own 8MB `http.MaxBytesReader`
limit, timeouts and rate limiting.

## Testing

Integration tests use the Compose stack (PostgreSQL `127.0.0.1:15432`, Redis
`127.0.0.1:16379`, overridable with `TEST_DATABASE_URL` / `TEST_REDIS_ADDR`):

```sh
cd backend
go test -race ./gateway/... ./internal/metering/...
```

Each test creates a throwaway database (`internal/dbtest.TempDB`) and uses
unique IDs/streams; the shared Redis is never flushed. Upstream behaviour is
provided by `internal/testutil/fakerouter` (an in-process `httptest.Server`)
or small custom `httptest` handlers. Acceptance IDs covered: T-GW-01, T-GW-08
(HTTP/404/405/413/embeddings), T-GW-09, T-GW-10, T-AUTH-02/T-AUTH-03 (auth
package), T-CAT-01 (`/v1/models*`), T-MT-04 (XADD → direct PG → spool → replay
fault injection), T-AUD-10 (`upstream_error` whitelist/scrub).
