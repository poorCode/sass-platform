# ops-api

Internal ops API service (`/ops/api`) — the 4th deployment unit of the platform
(docs/architecture/ops-console.md, ADR-0020). It is reachable only on the
internal network (`web` proxies `/ops/api` to it over the internal Higress
gateway); it has its own ops identity (`ops_users`/`ops_sessions`,
`__Host-ops_session`, Redis `ops_session:<sha256>`, idle 30m / absolute 8h),
completely separate from the tenant console.

The full contract lives in `ops-api.api` (22 endpoints across auth, models and
prices, orgs, project quotas and users; 2 health probes); it is validated with
`goctl api validate` and handlers/types/routes are generated with goctl
`--style go_zero`. Endpoint reference: `API.md`.

## Behaviour summary

- **Session-only auth**: `POST /ops/api/auth/login` (public) issues the
  `__Host-ops_session` cookie and `{user, csrf_token}`. Every other endpoint
  requires the ops session (`AuthMiddleware`, 401 `unauthenticated`) and writes
  additionally require `X-CSRF-Token` + matching `Origin`/`Referer`
  (`CSRFMiddleware`, 403 `csrf_failed`). Login failure counting is per
  (email, IP): 10 failures / 15m → 429 `too_many_attempts` + `Retry-After`;
  unknown email, wrong password and disabled account all return the same 401
  `invalid_credentials`.
- **Models / prices**: `GET /models` (all statuses, status/q filters, cursor
  pagination, current price), `POST /models` (`status` fixed `active`),
  `GET /models/:id` (all price versions), `PATCH /models/:id`
  (`model_name` immutable → 400 `validation_failed` param `model_name`,
  `version` optimistic lock → 409 `conflict`), `POST /models/:id/status`
  (state machine `active↔disabled`, `active→deprecated`, `deprecated→active|retired`,
  `retired` terminal; illegal → 409 `invalid_state_transition`; `→retired`
  requires `now - deprecated_at ≥ retire_notice_days` default 30 → 409
  `retire_too_early`), `GET /models/:id/prices` (ascending),
  `POST /models/:id/prices` (append-only, duplicate `effective_from` → 409
  `conflict`, adjacent half-open `effective_to` recalculated in the same
  transaction; past/future allowed; integer micro-units non-negative).
- **Orgs / projects / quotas**: `GET /orgs`, `POST /orgs` (one tx: org +
  first-Owner invitation, role `owner`, `invited_by=system`, 7 days, one-time
  token returning the invite link + token once), `GET /orgs/:id`,
  `POST /orgs/:id/suspend`, `POST /orgs/:id/resume`,
  `GET /orgs/:id/projects`, `GET /projects/:id/quota`,
  `PATCH /projects/:id/quota` (`project_version` optimistic lock; after commit
  deletes `quota:cfg:<project_id>` and increments `catalog:version`).
- **Users**: `GET /users?email=` (exact match), `POST /users/:id/disable`
  (revokes all tenant sessions, keeps memberships), `POST /users/:id/enable`,
  `POST /users/:id/reset-password` (one-time `password_reset_tokens` 1h, revokes
  tenant sessions, invalidates prior unused tokens, returns reset link + token
  once).
- **Catalog version**: every model/price/quota write increments Redis
  `catalog:version` after commit (ADR-0012).
- **Audit**: every write runs in the same transaction as an `ops_audit_events`
  row (actor `opu_...`); tenant-affecting operations (org create/suspend/resume,
  quota update, user disable/enable/password-reset) dual-write `audit_events`
  with `actor=ops_admin:<opu_id>`. Model/price changes go to
  `ops_audit_events` only. `before`/`after` follow the audit whitelist and email
  masking (docs/operations/audit-and-privacy.md §1).

## Configuration

`etc/ops-api.yaml` (env via `conf.UseEnv()`):

```yaml
Name: ops-api
Host: 0.0.0.0
Port: 8082
Mode: pro
DatabaseURL: "${DATABASE_URL}"
Redis:
  Host: "${REDIS_ADDR}"
  Type: node
Auth:
  SiteOrigin: "${SITE_ORIGIN}"
  SessionSecret: "${OPS_SESSION_SECRET}"
ConsoleBaseURL: "${CONSOLE_BASE_URL}"
RetireNoticeDays: ${RETIRE_NOTICE_DAYS}
DevServer:
  Port: 6060
  EnableMetrics: true
  EnablePprof: false
```

`OPS_SESSION_SECRET` must differ from the tenant console `SESSION_SECRET`.
Other tunables (with defaults, set in `etc/` or by env): `Auth.CookieSecure`
(true), `Auth.IdleTTL` (30m), `Auth.AbsoluteTTL` (8h),
`Auth.LoginMaxFailures` (10), `Auth.LoginWindow` (15m). Empty `${ENV}`
placeholders fall back to local defaults in `svc.NewServiceContextWithClock`
(`SiteOrigin`/`ConsoleBaseURL` = `http://localhost:3000`,
`SessionSecret` = dev placeholder, `RetireNoticeDays` = 30).

## opsctl (ops account bootstrap)

`backend/cmd/opsctl` is a direct-to-PG CLI (ops-console §3.2) that never runs
migrations or touches tenant data:

```sh
# create (password via stdin or OPSCTL_PASSWORD; never a command-line argument)
printf '%s\n' 'a-strong-password-123' | go run ./cmd/opsctl ops-admin create ops@example.com
go run ./cmd/opsctl ops-admin list
go run ./cmd/opsctl ops-admin disable ops@example.com      # revokes all ops sessions
go run ./cmd/opsctl ops-admin enable  ops@example.com
printf '%s\n' 'new-strong-password-123' | go run ./cmd/opsctl ops-admin reset-password ops@example.com
# canary set (Redis Set canary:projects, deployment.md §6.2)
go run ./cmd/opsctl canary add prj_...
go run ./cmd/opsctl canary list
go run ./cmd/opsctl canary remove prj_...
```

`-dsn` overrides `DATABASE_URL`/`TEST_DATABASE_URL`; `-redis` overrides
`REDIS_ADDR`/`TEST_REDIS_ADDR` for the `canary` commands. The Redis password
(for password-protected Redis in staging/prod) is read from the
`REDIS_PASSWORD` env var only — it is never accepted as a command-line flag:
`REDIS_PASSWORD=... opsctl canary list -redis "$REDIS_ADDR"`. Account actions
write `ops_audit_events` (`actor=system`, action `ops_admin.*`, masked email +
status only, no IP/UA).

## Layout

```
ops-api/
  ops-api.api       contract (22 /ops/api endpoints + 2 health probes)
  API.md            endpoint reference + error codes + examples
  etc/              ops-api.yaml
  ops.go            main (sql pgx + redis + server.New)
  internal/
    auth/           ops session service, cookie, CSRF derivation, cookiejar
    config/         config.Config
    handler/        generated handlers by group + routes.go
    logic/          logic layer per group + shared view/actor helpers
    middleware/     AuthMiddleware, CSRFMiddleware
    ops/            business service (models/prices/orgs/quotas/users)
    server/         server.New / NewWithClock + global middleware
    svc/            ServiceContext
    types/          generated request/response types
```

```sh
goctl api validate -api ops-api.api
goctl api go -api ops-api.api -dir . --style go_zero
go run . -f etc/ops-api.yaml
```

Quick start (local; `/ops` is reachable only on the internal ops host in
staging/prod — web's `OPS_ALLOWED_HOSTS` guard):

```sh
# health probes
curl -sS http://localhost:8082/healthz
curl -sS http://localhost:8082/readyz          # 200 {"status":"ready"} or 503 service_unavailable

# ops login (writes __Host-ops_session; CSRF token in the JSON body)
curl -sS -c ops-cookies.txt -X POST http://localhost:8082/ops/api/auth/login \
  -H 'Content-Type: application/json' -H 'Origin: http://localhost:3000' \
  -d '{"email":"ops@example.com","password":"a-strong-password-123"}'

# authenticated read
curl -sS -b ops-cookies.txt http://localhost:8082/ops/api/models
curl -sS -b ops-cookies.txt http://localhost:8082/ops/api/orgs

# write (cookie + X-CSRF-Token from login + matching Origin)
curl -sS -b ops-cookies.txt -X POST http://localhost:8082/ops/api/orgs \
  -H 'Content-Type: application/json' -H 'Origin: http://localhost:3000' \
  -H "X-CSRF-Token: $CSRF" -d '{"name":"Acme","owner_email":"owner@example.com"}'
```

Every response (including 404/405/5xx) carries `x-request-id` and the unified
envelope (`docs/architecture/ops-console.md` §4.3); `API.md` lists every
endpoint.

## Observability (IMP-17)

- **Logs**: stdout JSON with the unified fields (`internal/obslog`); one
  summary info log per request (`request_id`, `endpoint`, `http_status`,
  `error_code`, `latency_ms`) and an error log with scrubbed detail on
  failures; no body/cookies/passwords. Native go-zero `Log`/`Trace` are
  disabled.
- **Tracing**: OTel server span per handler (`internal/otelx`), W3C
  `traceparent`, `otlpgrpc` exporter (`OTEL_EXPORTER_OTLP_ENDPOINT`,
  `OTEL_SAMPLING_RATIO`; prod 0.1, staging/local 1.0).
- **Metrics**: `DevServer` internal port `6060` (`/metrics`), pprof off;
  public port `8082` exposes only `/ops/api` + `/healthz` + `/readyz`.
  Control-plane metrics (`console_api_requests_total`,
  `console_login_{failures,successes}_total`,
  `console_session_redis_fallbacks_total`, `infra_dependency_up`,
  `infra_pg_pool_connections`).

## Testing

```sh
# unit + integration (needs the Compose test stack: make compose-up from the repo root)
go test -race ./ops-api/...
```

Integration tests use `internal/dbtest` (`TEST_DATABASE_URL` /
`TEST_REDIS_ADDR`, throwaway databases via `dbtest.TempDB(t)`, per-test Redis
keys; never `FLUSHDB`) and `clock.Fake` for TTLs/retire windows. HTTP tests in
`internal/server` run serially (no `t.Parallel`) because go-zero's server
registry and `proc.Shutdown()` are process-global. `goctl api validate -api
ops-api.api`, the `internal/contract` fixtures and `TestHTTP_GoldenOpsEnvelopesMatchFixtures`
guard the contract; `go run ./cmd/opsctl` is covered by `cmd/opsctl` tests.
Coverage gate: `scripts/ci/coverage-packages.txt` (`ops-api/internal/...`, ≥80%).
