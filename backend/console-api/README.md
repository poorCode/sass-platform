# console-api

Control-plane API service (`/console/api`), generated with goctl `--style go_zero`.
The full contract lives in `console-api.api` (59 endpoints across auth/session,
org/members/invitations, projects, API keys, personal API key, personal quota,
personal usage, quota requests, quota, usage, call records, model catalog and
audit); handlers, logic and types are generated from it.
Endpoint reference: `API.md`.

IMP-04 defines the contract and generated skeletons. IMP-05 implements the
auth/session endpoints (login, logout, accept-invite, change-password,
forgot-password, reset-password, session, session/org) in `internal/auth`,
`internal/middleware`, `internal/handler/{auth,session}` and
`internal/server` (server wiring + global middleware), plus `/healthz` and
`/readyz`. IMP-06 implements the org/members/invitations group
(`GET/PATCH /org`, `/members*`, `/invitations*`) in `internal/org`,
`internal/rbac` (role matrix) and `internal/middleware/rbac_middleware.go`.
IMP-07 implements the projects and API keys groups
(`GET/POST /projects`, `GET/PATCH /projects/:id`, archive/unarchive/delete,
`GET/POST /projects/:id/keys`, `PATCH /keys/:id`, disable/enable/rotate/revoke,
`GET /keys/:id/events`) in `internal/projects`, `internal/keys` and
`internal/access`, plus the `Idempotency-Key` support (`internal/idempotency`,
wired on create project / create key / rotate key / create invitation; created
resources return 201). IMP-08 implements quota, usage + CSV exports, call
records, model catalog, audit events and client-errors (`internal/quota`,
`internal/usage`, `internal/callrecords`, `internal/catalog`,
`internal/audit`, `internal/clienterrors`, `internal/timeparams`). PQ-05
adds Personal Quota reads/settings (`GET /personal/quota`,
`PATCH /members/:id/personal-quota`, `GET /members` `personal_quota`) in
`internal/personalquota`, `internal/org/personal_quota.go`,
`internal/handler/personal`, `internal/handler/org` and the shared config-cache
helpers in `internal/ratelimit/personal_quota.go`; the platform default
personal quota is configurable via `PersonalQuota.DefaultMonthlyPTMicro`
(default 200 pt = `200000000` micro-pt, code fallback 200 pt). PQ-07 adds Quota Requests
(`POST/GET /personal/quota-requests`, `POST /personal/quota-requests/:id/cancel`,
`GET /quota-requests`, `POST /quota-requests/:id/approve|reject`, and
`GET /members` `pending_quota_request` for Owner/Admin) in
`internal/quotarequests`, `internal/handler/personal`,
`internal/handler/quotarequests` and `internal/logic/{personal,quotarequests}`;
approval sets the member's `personal_quotas.monthly_pt_micro` to the requested
value in the same transaction and invalidates the quota config cache after
commit. Personal
quota PQ-02 implements the Personal API Key endpoints
(`GET/POST /personal/api-key`, `POST /personal/api-key/rotate`) in
`internal/personalkeys`, `internal/handler/personal` and
`internal/logic/personal` (all active roles, own key only; optional
`Idempotency-Key` on create/rotate). All contract endpoints are implemented.

```sh
goctl api validate -api console-api.api
goctl api go -api console-api.api -dir . --style go_zero
go run . -f etc/console-api.yaml
```

Quick start (local: PG/Redis from `backend/docker-compose.test.yml`, migration
via `go run ./cmd/migrate migrate`; see `docs/operations/deployment.md` §1):

```sh
# health probes
curl -sS http://localhost:8081/healthz
curl -sS http://localhost:8081/readyz          # 200 {"status":"ready"} or 503 service_unavailable

# login (writes the host-only __Host-session cookie; CSRF token in the JSON body)
curl -sS -c cookies.txt -X POST http://localhost:8081/console/api/auth/login \
  -H 'Content-Type: application/json' -H 'Origin: http://localhost:3000' \
  -d '{"email":"owner@example.com","password":"correct-horse-battery"}'

# authenticated read
curl -sS -b cookies.txt http://localhost:8081/console/api/session
curl -sS -b cookies.txt http://localhost:8081/console/api/projects

# write (cookie + session CSRF token + matching Origin)
curl -sS -b cookies.txt -X POST http://localhost:8081/console/api/projects \
  -H 'Content-Type: application/json' -H 'Origin: http://localhost:3000' \
  -H "X-CSRF-Token: $CSRF" -d '{"name":"demo"}'
```

Every response (including 404/405/5xx) carries `x-request-id` and a JSON error
envelope (`docs/api/console-api.md` §5). `API.md` documents every endpoint.

Test-only seed subcommand (E2E fixtures; `internal/seed`, never part of the
server's default behaviour — docs/operations/testing-strategy.md §6):

```sh
go run . seed -database-url "$TEST_DATABASE_URL" -suffix e2e_local \
  -site-origin http://127.0.0.1:3200 -out .e2e/seed.json
```

It creates the database when missing, applies migrations, seeds the model
catalog and writes deterministic Organization/Owner/Viewer/Project/API Key/
call record/usage aggregate/invitation/reset-token fixtures for the suffix,
plus an ops backoffice account (`ops_users`, `ops_admin` in the seed result)
for the `(ops)` E2E flows (IMP-16) and one tenant User per (viewport, retry)
slot (`ops_users` in the seed result) for the ops disable/enable and
password-reset specs. Mutable one-time-token flows (invite accept, reset
password) are seeded with one token per (viewport, retry) slot
(`TokenSlots = 18`); re-running with the same suffix is idempotent.

Environment guard (`SEED_ALLOW`): the seed command refuses to run when
`APP_ENV`/`ENV` is `production`/`prod` (always), and refuses a DSN whose host
is not loopback (`localhost`, `127.0.0.1`, `::1`) unless `SEED_ALLOW=1` is
set explicitly. The binary is packaged in the `console-api` image (next to the
Helm `migrate`/`seed-catalog` Jobs), so the guard is the safety net against an
accidental `console-api seed` against production data.

Layout:

```
console-api/
  console-api.api   contract (59 /console/api endpoints + 2 health probes)
  API.md            endpoint reference + error codes + examples
  etc/              console-api.yaml (port 8081, DevServer metrics 6060, pprof off)
  internal/
    auth/           console session service: password policy, Argon2id, session
                    (Redis hot path + PG), CSRF derivation, failure counter,
                    accept-invite, reset-password, cookies
    config/         config.Config (rest.RestConf + DatabaseURL/Redis/Auth)
    handler/        generated handlers by group + routes.go
    logic/          generated logic by group (auth/session/org/projects/keys implemented)
    middleware/     AuthMiddleware + CSRFMiddleware + RBACMiddleware
    access/         shared live-permission, tenant-scope, password and name helpers (IMP-07)
    org/            org/member/invitation business logic (IMP-06)
    projects/       project lifecycle business logic (IMP-07)
    keys/           API key lifecycle business logic (IMP-07)
    quota/          project quota read (IMP-08)
    usage/          usage summary/time series + async CSV export worker (IMP-08)
    callrecords/    call-record list/detail with filters (IMP-08)
    catalog/        model catalog + current prices (IMP-08)
    audit/          tenant audit-event query (IMP-08)
    clienterrors/   POST /client-errors whitelist + rate limit, no DB (IMP-08)
    timeparams/     from/to time-range parsing (IMP-08)
    seed/           test-only E2E fixture seeder (IMP-13)
    server/         server.New: routes + global middleware + httpx hooks
    svc/            ServiceContext
    types/          generated request/response types
```

## Testing

```sh
# unit + integration (needs the Compose test stack: make compose-up from the repo root)
go test -race ./console-api/...
```

Integration tests use `internal/dbtest` (`TEST_DATABASE_URL` /
`TEST_REDIS_ADDR`, throwaway databases via `dbtest.TempDB(t)`, per-test Redis
keys; never `FLUSHDB`). HTTP tests live in `internal/server` and run serially
(no `t.Parallel`) because go-zero's server registry and `proc.Shutdown()` are
process-global. `goctl api validate -api console-api.api` and the
`internal/contract` golden tests guard the contract. Coverage gate:
`scripts/ci/coverage-packages.txt` (`console-api/internal/...`, ≥80%).

## Observability (IMP-17)

- **Logs**: stdout JSON via go-zero `logx` with the unified field keys (`ts`,
  `level`, `service`, `msg`, `trace_id`, `span_id`) configured by
  `internal/obslog.ApplyLogConf`; one info summary log per request
  (`internal/obslog.Middleware`) with `request_id`, `org_id`, `endpoint`,
  `http_status`, `error_code`, `latency_ms`. Failed requests (>= 400) add an
  error log with the scrubbed internal detail; every log line passes
  `redact.Scrub`. go-zero's native `Log`/`Trace` middlewares are disabled.
- **Tracing**: OpenTelemetry server span per handler (`internal/otelx`),
  W3C `traceparent` extracted/injected, `otlpgrpc` exporter.
  Config via env: `OTEL_EXPORTER_OTLP_ENDPOINT` (collector host:port; empty
  disables export) and `OTEL_SAMPLING_RATIO` (ParentBased(TraceIDRatio);
  prod 0.1, staging/local 1.0). `request_id` stays the unsampled lookup key.
- **Metrics**: go-zero `DevServer` on internal port `6060`
  (`EnableMetrics: true`, `EnablePprof: false`); `/metrics` is not on the
  public port `8081`. Control-plane metrics: `console_api_requests_total`,
  `console_login_failures_total` / `console_login_successes_total`,
  `console_session_redis_fallbacks_total`, `console_client_errors_total`,
  `infra_dependency_up`, `infra_pg_pool_connections` (refreshed on `/readyz`).
- **Error catalog data**: `/docs` and the call-record detail consume
  `web/src/lib/error-catalog.json`, generated from
  `docs/api/v1-contract.md` §5.2 by `go run ./cmd/errorcatalog`.
