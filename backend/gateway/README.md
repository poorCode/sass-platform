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
`/v1/models*`, `/v1/embeddings`, `/healthz` and `/readyz`. IMP-11 adds:

- **SSE streaming** (`stream: true`): forces `stream_options.include_usage: true`
  upstream, relays every frame verbatim (`data:` prefix, order, chunk bytes),
  strips the `choices: []` usage chunk when the client did not request usage
  (`stream_options.include_usage`), passes `[DONE]` through, records `ttft_ms`
  on the first frame, and only parses usage / error / `[DONE]`.
- **Mid-stream errors**: a Router error frame, abrupt close, read error or
  idle/total timeout emits one `data: {"error":{...}}` frame (the /v1 envelope
  including `request_id`), then closes without `[DONE]`; metering records
  `status: interrupted`, `estimated: true` + `usage_note` when the upstream
  gave no usage, and `error_code` (`upstream_error` / `upstream_timeout` /
  `service_unavailable`). A client disconnect cancels the upstream request and
  meters the received content as interrupted.
- **Timeout ladder**: connect (incl. TLS) 1s, non-stream total 300s, stream
  first byte 60s, inter-frame idle 120s, single request total 30m (all
  configurable; tests use short values).
- **Retry**: only when no response byte was received yet (dial failure /
  refused / request not sent), once on another Router instance with the same
  `x-request-id`; no retry after a response (5xx) or after the first byte.
- **Per-instance circuit breaker** (`core/breaker`, one per Router endpoint):
  open instances are skipped (another healthy instance is used) and when no
  instance is usable the gateway fast-fails `503 service_unavailable` +
  `Retry-After: 1` + `x-should-retry: true`. Open breakers recover
  automatically once the instance is healthy again.
- **Connection pool**: HTTP/1.1 only (`ForceAttemptHTTP2=false`, ALPN
  `http/1.1`), `MaxIdleConnsPerHost=100`, `MaxConnsPerHost=500`,
  `IdleConnTimeout=90s`; response-header timeouts come from the per-request
  context / first-byte timer.
- **Full upstream error mapping** (`data-plane-gateway` §10) for both stream
  and non-stream calls; upstream messages never leak, `error.param` preserved.
- **Snapshot hot reload** (ADR-0012, T-GW-12): one `atomic.Value` snapshot of
  the models table, per-project quotas and the platform default quota; preloaded
  at startup, refreshed every 30s from PG and whenever `catalog:version`
  changes (checked every 1s); failed refreshes keep the last good snapshot;
  no snapshot → 503. The rate limiter reads quotas from this snapshot.
- **Graceful shutdown** (T-GW-11): on SIGTERM the wrap-up listener marks the
  gateway draining (`/readyz` and new `/v1` requests → 503, in-flight streams
  continue); the shutdown listener waits up to `Graceful.DrainTimeout` (60s),
  force-cancels remaining streams (they get a `service_unavailable` error frame
  and an `interrupted` metering event), stops the snapshot loop and lets
  go-zero close the HTTP server. `Shutdown.WaitTime` is 70s (drain 60s + wrap-up
  1s + margin), below the pod's `terminationGracePeriodSeconds: 75`.
- **Dependency degradation** (`data-plane-gateway` §11): auth Redis down → PG
  fail-closed; limiter Redis down → fail-open; PG catalog/quota read failure →
  last snapshot / 503 without cache; Router all down or all breakers open →
  503 + `Retry-After: 1` + `x-should-retry: true`; metering `XADD` failure
  never fails the request.

IMP-12 adds the metering fallback chain (XADD → direct PG → disk spool →
replay) and the `usage` consumer (`backend/usage`).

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
    catalog/         catalog/quota snapshot (atomic.Value; Resolve/List/Get/Quota;
                     30s poll + catalog:version watch; hot reload)
    config/          config.Config (rest.RestConf + DatabaseURL/Redis/Auth/Router/Metering/Catalog/DefaultQuota/PersonalQuota/Graceful)
    httpmw/          RequestID middleware + X-Client-Request-Id validation
    proxy/           Router Forwarder: body model rewrite, streaming body
                     rewrite (forced include_usage), headers, per-instance
                     breaker, retry-before-response, error mapping, stream and
                     non-stream usage backfill
    server/          server.New / NewWithClock: explicit routes, 404/405
                     handlers, /healthz, /readyz, chat/embeddings pipeline
                     (SSE streaming), /v1/models handlers, graceful drain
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
| `Router.StreamFirstByteTimeout` / `StreamIdleTimeout` / `StreamTotalTimeout` | `60s` / `120s` / `30m` | streaming first-byte, inter-frame idle and total timeouts |
| `Router.MaxRetries` | `1` | retries on another instance before any response byte |
| `Router.MaxIdleConnsPerHost` / `MaxConnsPerHost` / `IdleConnTimeout` | `100` / `500` / `90s` | upstream HTTP/1.1 connection pool |
| `Metering.Stream` | `metering:events` | Redis Stream name |
| `Metering.MaxLen` | `100000` | approximate MAXLEN trim |
| `Metering.SpoolDir` | `${METERING_SPOOL_DIR}` (default `/var/lib/sass/spool`) | per-pod emptyDir spool when XADD and direct PG write both fail |
| `Metering.PGRetries` | `2` | direct PG write attempts after XADD fails |
| `Metering.ReplayInterval` | `30s` | spool compensation replay cadence |
| `Catalog.RefreshInterval` / `VersionPollInterval` | `30s` / `1s` | full snapshot poll / `catalog:version` watch |
| `DefaultQuota.*` | `600` / `200000` / `50` / `10000000` | platform default RPM / TPM / concurrency / monthly tokens (snapshot) |
| `PersonalQuota.DefaultMonthlyPTMicro` / `CacheTTL` | `200000000` (200 pt) / `10s` | platform default Personal Quota (micro-pt) for members without a `personal_quotas` row / TTL of the `quota:personal:cfg:<org_id>:<user_id>` cache |
| `Graceful.DrainTimeout` | `60s` | in-flight drain window before streams are force-cancelled |
| `Shutdown.WaitTime` | `70s` | go-zero force-kill wait (must exceed wrap-up 1s + drain 60s; keep < pod `terminationGracePeriodSeconds: 75`) |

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
or small custom `httptest` handlers. Acceptance IDs covered: T-GW-01..T-GW-12
(including T-GW-02 SSE frames & usage stripping, T-GW-03 mid-stream error,
T-GW-04 timeout ladder, T-GW-05 retry, T-GW-06 breaker, T-GW-07 full error
table, T-GW-11 graceful shutdown & health, T-GW-12 snapshot hot reload),
T-AUTH-02/T-AUTH-03 (auth package), T-CAT-01 (`/v1/models*`), T-MT-04 (XADD →
direct PG → spool → replay fault injection), T-AUD-10 (`upstream_error`
whitelist/scrub).

## Observability (IMP-17)

- **Logs**: stdout JSON via go-zero `logx` with unified key names (`ts`,
  `level`, `service`, `msg`, `trace_id`, `span_id`; `internal/obslog`); one
  summary info log per request with `request_id`, `org_id`, `project_id`,
  `api_key_id`, `model`, `endpoint`, `http_status`, `error_code`,
  `latency_ms`, `ttft_ms` (streams); failed requests add an error log with
  scrubbed detail. No request/response body, SSE frame or credential is ever
  logged (`redact.Scrub` writer). `Verbose` and native `Log`/`Trace`/`DetailedLogHandler`
  stay off.
- **Tracing**: server span `POST /v1/chat/completions` (ends when a stream
  ends, carries `ttft_ms`) with child spans `auth`, `quota`,
  `router.forward` (client span with the W3C `traceparent` injected for the
  Router) and `meter.enqueue`; `otlpgrpc` exporter via
  `OTEL_EXPORTER_OTLP_ENDPOINT` / `OTEL_SAMPLING_RATIO` (prod 0.1, else 1.0).
  Unsampled requests still forward a valid `traceparent` with flags `00`.
- **Metrics** (internal `DevServer` port `6060`, pprof off): data-plane
  `gateway_requests_total` (endpoint, model, class),
  `gateway_request_duration_ms`, `gateway_ttft_ms`,
  `gateway_streams_total`, `gateway_stream_interruptions_total`,
  `gateway_inflight_requests`, `gateway_breaker_open_instances`,
  `gateway_auth_redis_fallbacks_total`; Router per instance
  `router_requests_total`, `router_request_duration_ms`,
  `router_breaker_state`; metering `metering_xadd_failures_total`,
  `metering_spool_files`, `metering_dead_letter_length`,
  `metering_daily_reconciliation_diff`; infrastructure `infra_dependency_up`,
  `infra_pg_pool_connections` (refreshed on `/readyz`).
