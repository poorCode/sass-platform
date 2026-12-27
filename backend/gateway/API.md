# gateway API (`/v1`)

Data-plane OpenAI-compatible API gateway. Contract source of truth:
`docs/api/v1-contract.md`; pipeline and error mapping:
`docs/architecture/data-plane-gateway.md`. All responses carry
`x-request-id` (`req_` + ULID). Errors use the unified envelope (§5):

```json
{"error":{"message":"...","type":"...","param":null,"code":"...","request_id":"req_01H..."}}
```

## Endpoints

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/v1/chat/completions` | API key | Chat completion (non-streaming or SSE with `stream: true`) |
| POST | `/v1/embeddings` | API key | Embeddings passthrough |
| GET | `/v1/models` | API key | List `active` + `deprecated` catalog models |
| GET | `/v1/models/:id` | API key | One catalog model |
| GET | `/healthz` | none | Liveness: `{"status":"ok"}` |
| GET | `/readyz` | none | Readiness: not draining, catalog snapshot loaded, PG/Redis reachable |

Unknown paths → 404 `not_found`; wrong method on a known path → 405
`method_not_allowed` (both with `x-request-id` and the error envelope).

### Auth

`Authorization: Bearer sk-...`. Auth errors (401/403) never produce a metering
CallRecord (no project identity):

| HTTP | code |
|---|---|
| 401 | `missing_api_key` (absent / non-Bearer header) |
| 401 | `invalid_api_key` (non-`sk-` token, unknown/deleted key) |
| 401 | `api_key_revoked` / `api_key_disabled` / `api_key_expired` |
| 403 | `project_archived` / `organization_suspended` |
| 503 | `service_unavailable` (cache miss and PG unreachable: fail-closed) |

The auth cache is a single Redis `GET apikey:auth:<sha256(key)>`. Positive
entries are cached 60s, unknown keys 5s (sentinel `!not_found`); a miss,
malformed/untrusted value or Redis error falls back to PostgreSQL and refills
the cache. Status/expiry/project/org decisions are re-evaluated on every read,
so an expired cached key is still rejected. The key hash, cache key and cache
entry JSON format are the canonical shared convention in `internal/apikey`
(ADR-0003); the control plane invalidates the cache via
`apikey.InvalidateAuthCache` on key/project state changes.

### Request pipeline (POST endpoints)

1. RequestID middleware (`x-request-id` set before auth on all responses).
2. `X-Client-Request-Id` (optional): printable ASCII, ≤512 bytes; invalid →
   400 `invalid_request`, `param: "X-Client-Request-Id"`; valid → echoed in the
   response header and recorded in `call_records.client_request_id`.
3. Auth (above).
4. Body read with `http.MaxBytesReader` 8MB (covers chunked) → 413
   `request_too_large`. Invalid JSON → 400 `invalid_request`.
5. Minimal parse: `model` (required non-empty string), `stream` (chat only,
   boolean). Every other field is forwarded verbatim.
6. Catalog check: `model` must be `active`/`deprecated` → else 404
   `model_not_found` (before rate limiting).
7. Rate limit/quota (`internal/ratelimit`): concurrency → RPM → TPM reserve →
   monthly quota → personal pt quota (Personal API Keys on models with
   `pt_multiplier_micro > 0` only; 不扣预算模型 skip the dimension) in one Lua
   script. On success the six `x-ratelimit-*` headers (Project values) are set;
   rejection → 429 with `code` `rate_limit_exceeded` /
   `concurrency_limit_exceeded` / `quota_exceeded` plus `Retry-After`,
   `retry-after-ms`, `x-should-retry` (`quota_exceeded` — project monthly or
   personal quota — carries `x-should-retry: false` and no Retry-After). Redis
   failures fail open; the lease is released at the end with the actual token
   count and actual pt (`ptcalc.EventPT` with the request-start price/multiplier
   snapshot, corrected by `actual - reserved`).
8. Forward to a Router endpoint (round-robin, per-instance circuit breaker):
   - body `model` replaced with the catalog `router_model_id` (other fields
     unchanged; only key order may change);
   - `Authorization` dropped; `X-Platform-Service-Token` set;
   - `x-request-id` and a W3C `traceparent` sent (a valid incoming
     `traceparent` keeps its trace ID with a new span ID);
   - Router response `x-request-id` recorded as `upstream_request_id`;
   - a transport failure before any response byte (dial failure, connection
     refused, request not sent) is retried once on another instance with the
     same `x-request-id`; no retry after a response or first byte;
   - instances whose breaker is open are skipped; when no instance is usable
     (all breakers open / no endpoints configured) the response is
     `503 service_unavailable` + `Retry-After: 1` + `x-should-retry: true`.
9. Non-stream response: 2xx JSON is returned; if `usage` is missing or zero,
   usage is estimated with `internal/estimator` (local tokenizer or
   `ceil(bytes/4)` fallback), written into the response, and the metering
   event is marked `estimated=true`, `usage_note=usage_missing_interrupted`.
   Embeddings usage is `{prompt_tokens, total_tokens}`.
10. A metering event (`CallRecord` + `UsageEvent` when metered) is delivered
    through the fallback chain: `XADD` to Redis Stream `metering:events` → on
    failure direct PG write (short retry) → on failure a local disk spool file
    in `Metering.SpoolDir` + structured alert; a periodic replay task drains
    the spool into PG idempotently. Preflight rejections (400/404/413/429) emit
    a CallRecord with `metered=false`, `usage_note=preflight_rejected`. Enqueue
    failures are logged and never fail the request.
    Upstream non-2xx errors record `call_records.upstream_error` as the
    whitelisted, `redact.Scrub`-ed summary `{type, code, message}` (≤1KB);
    `error_message` is the platform-generated text. An upstream error before
    the first token produces no UsageEvent (`metered=false`), except an
    interruption after generation started (streaming, IMP-11), which produces
    `status=interrupted` (estimated when the upstream gave no usage).

### `POST /v1/chat/completions`

Request: `model` (required), `messages` (required, passthrough), `stream`
(boolean), `stream_options`, and any other OpenAI field (passed through
verbatim). `max_completion_tokens` is used for the TPM/monthly reservation.

Non-stream `200`: the upstream `chat.completion` object (with `usage`, possibly
backfilled).

#### Streaming (`stream: true`, `v1-contract` §3)

Response: `200 Content-Type: text/event-stream; charset=utf-8`. The gateway
always requests `stream_options.include_usage: true` from the Router (client's
value preserved; an explicit `false` is still overridden upstream):

- Frames are forwarded verbatim (data-only `data: <json>\n\n`, frame order,
  chunk bytes unchanged); `data: [DONE]` passes through.
- If the client did not ask for usage (`stream_options.include_usage` absent
  or false), the trailing `choices: []` usage chunk is stripped from the
  client stream (the platform still meters with it).
- TTFT is recorded on the first frame (`call_records.ttft_ms`).
- `stream_options` not an object, or `include_usage` not a boolean → 400
  `invalid_request` (`param` = `stream_options` / `stream_options.include_usage`).
- Mid-stream failures after `200` (Router error frame, abrupt close, read
  error, inter-frame idle timeout, total timeout, shutdown drain timeout)
  emit one `data: {"error":{...}}` frame (the §5 envelope, including
  `request_id`; `code` `upstream_error` / `upstream_timeout` /
  `service_unavailable`) and close the connection **without `[DONE]`**. The
  call record carries the mapped `error_code`; metering records
  `status: interrupted`, with upstream usage when the usage chunk already
  arrived, otherwise `estimated: true` + `usage_note=usage_missing_interrupted`.
- A client disconnect cancels the upstream request and meters what was
  received as `interrupted`.
- Timeouts: first byte 60s (before the SSE response starts it is a regular
  `504 upstream_timeout`), inter-frame idle 120s, total 30m.

```sh
curl -N -sS http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-x","stream":true,"messages":[{"role":"user","content":"Hello"}],"max_completion_tokens":64}'
```

```sh
curl -sS http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -H "X-Client-Request-Id: cli-123" \
  -d '{"model":"gpt-x","messages":[{"role":"user","content":"Hello"}],"max_completion_tokens":64}'
```

### `POST /v1/embeddings`

Request: `model` (required), `input` (string / string[] / …), `encoding_format`,
`dimensions`, `user`. Response `200`: `{object:"list", data:[...], model,
usage:{prompt_tokens,total_tokens}}`; missing usage is estimated from the input
and backfilled.

```sh
curl -sS http://localhost:8080/v1/embeddings \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"embed-x","input":"hello world"}'
```

### `GET /v1/models`

Lists `active` and `deprecated` models (`disabled`/`retired` are excluded).
Query: `limit` (default/max 10000; integer 1..10000 else 400
`invalid_request` param `limit`), `order` (`desc` default | `asc`; else 400
`invalid_request` param `order`), `after` (exclusive cursor: previous
`last_id`).

Response (`object: "list"`, `data[]` of `{id, object:"model", created, owned_by}`
where `id` = `model_name`, `created` = `created_at` Unix seconds, `owned_by` =
`provider`), `first_id`, `last_id` (`null` when empty), `has_more`:

```json
{
  "object": "list",
  "data": [
    {"id": "gpt-x", "object": "model", "created": 1730000000, "owned_by": "openai"},
    {"id": "embed-x", "object": "model", "created": 1730000001, "owned_by": "internal"}
  ],
  "first_id": "gpt-x",
  "last_id": "embed-x",
  "has_more": false
}
```

```sh
curl -sS "http://localhost:8080/v1/models?order=desc&limit=2" \
  -H "Authorization: Bearer sk-..."
```

### `GET /v1/models/:id`

Returns the model object when callable; otherwise 404 `model_not_found`.

```sh
curl -sS http://localhost:8080/v1/models/gpt-x -H "Authorization: Bearer sk-..."
```

## Upstream error mapping (`data-plane-gateway` §10)

| Router response | Platform response |
|---|---|
| dial/refused/protocol error (after 1 retry on another instance) | 502 `upstream_error` |
| all instances circuit-broken / no endpoints | 503 `service_unavailable` + `Retry-After: 1` + `x-should-retry: true` |
| timeout (dial / total) | 504 `upstream_timeout` |
| 400 with `error.code` in `invalid_request`, `context_length_exceeded`, `unsupported_parameter` | keep the code (400 `invalid_request_error`), `param` preserved |
| 400 other | 400 `invalid_request` |
| 401 / 403 / 404 / 500 / 502 | 502 `upstream_error` |
| 429 | 503 `service_unavailable`, `x-should-retry: true`, `Retry-After` passed through (default 1s) + `retry-after-ms` |
| 503 | 503 `service_unavailable`, `x-should-retry: true` |
| 504 | 504 `upstream_timeout` |

The upstream error message is never echoed; platform messages are used.

## Error codes

| HTTP | type | code |
|---|---|---|
| 400 | `invalid_request_error` | `invalid_request`, `context_length_exceeded`, `unsupported_parameter` |
| 401 | `authentication_error` | `missing_api_key`, `invalid_api_key`, `api_key_disabled`, `api_key_revoked`, `api_key_expired` |
| 403 | `permission_error` | `project_archived`, `organization_suspended`, `model_not_allowed` |
| 404 | `not_found_error` | `model_not_found`, `not_found` |
| 405 | `invalid_request_error` | `method_not_allowed` |
| 413 | `invalid_request_error` | `request_too_large` |
| 429 | `rate_limit_error` | `rate_limit_exceeded`, `concurrency_limit_exceeded`, `quota_exceeded` |
| 500 | `server_error` | `internal_error` |
| 502 | `upstream_error` | `upstream_error` |
| 503 | `service_unavailable_error` | `service_unavailable` |
| 504 | `upstream_timeout` | `upstream_timeout` |

## Configuration

See `README.md` and `etc/gateway.yaml`. Start locally with:

```sh
DATABASE_URL=postgres://sass:sass@127.0.0.1:15432/sass_platform_test_v1?sslmode=disable \
REDIS_ADDR=127.0.0.1:16379 \
ROUTER_ENDPOINTS=http://127.0.0.1:9000 \
X_PLATFORM_SERVICE_TOKEN=dev-service-token \
go run ./gateway -f gateway/etc/gateway.yaml
```

## Testing

```sh
cd backend
go test -race ./gateway/... ./internal/metering/...
```

See `README.md` for the test harness notes (temp PG database per test, shared
Redis never flushed, `fakerouter` for upstream scenarios).
