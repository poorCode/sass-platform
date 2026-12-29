# ops-api API (`/ops/api`)

Contract: `ops-api.api` (validated with `goctl api validate`).
Design source: `docs/architecture/ops-console.md` §4 (endpoints §4.2, error
codes §4.3, password reset §4.4, write rules §4.5, ops audit §4.6), ADR-0020.

- Prefix `/ops/api`, no URL version. Ops session cookie only
  (`__Host-ops_session`), separate from tenant console cookies.
- Internal network only; no public entry.
- Only `application/json`; CSRF double check (`X-CSRF-Token` + Origin/Referer)
  on every write except login; `x-request-id` on every response.
- Cross-Organization by design: endpoints scope explicitly per operation and
  every write is audited in `ops_audit_events` (tenant-affecting ops are
  dual-written to `audit_events` with `actor=ops_admin:<opu_id>`).
- Cursor pagination: `limit` default 50 max 100, opaque base64url `cursor`,
  response `{"items":[...],"next_cursor":"..."|null}`.
- Errors: unified envelope plus `invalid_state_transition`, `retire_too_early`,
  `conflict` (`docs/architecture/ops-console.md` §4.3).

## Endpoints (22 API endpoints + 2 health probes)

| Group | Method | Path | Handler | Logic |
|---|---|---|---|---|
| health | GET | `/healthz` | `health.HealthzHandler` | liveness probe |
| health | GET | `/readyz` | `health.ReadyzHandler` | readiness probe |
| auth | POST | `/ops/api/auth/login` | `auth.LoginHandler` | email + password → cookie + `{user, csrf_token}` |
| auth | POST | `/ops/api/auth/logout` | `auth.LogoutHandler` | delete current ops session |
| auth | GET | `/ops/api/session` | `auth.SessionHandler` | current ops user + CSRF token |
| models | GET | `/ops/api/models` | `models.ListModelsHandler` | all-status models (status filter, `q`, cursor) + current price + `pt_multiplier_micro` |
| models | POST | `/ops/api/models` | `models.CreateModelHandler` | create model (`status=active`); optional `pt_multiplier_micro` (default `1000000`) |
| models | GET | `/ops/api/models/:id` | `models.GetModelHandler` | detail + all price versions + `pt_multiplier_micro` |
| models | PATCH | `/ops/api/models/:id` | `models.PatchModelHandler` | edit fields incl. `pt_multiplier_micro` (non-negative), optimistic lock `version`; `model_name` immutable |
| models | POST | `/ops/api/models/:id/status` | `models.SetModelStatusHandler` | state machine; `retire_too_early` / `invalid_state_transition` |
| models | GET | `/ops/api/models/:id/prices` | `models.ListModelPricesHandler` | price versions (ascending) |
| models | POST | `/ops/api/models/:id/prices` | `models.AddModelPriceHandler` | add price version (half-open intervals) |
| orgs | GET | `/ops/api/orgs` | `orgs.ListOrgsHandler` | orgs (status filter, `q`, cursor) |
| orgs | POST | `/ops/api/orgs` | `orgs.CreateOrgHandler` | provision org + first Owner invitation (one-time token) |
| orgs | GET | `/ops/api/orgs/:id` | `orgs.GetOrgHandler` | org detail + counts |
| orgs | POST | `/ops/api/orgs/:id/suspend` | `orgs.SuspendOrgHandler` | active → suspended (audited + dual write) |
| orgs | POST | `/ops/api/orgs/:id/resume` | `orgs.ResumeOrgHandler` | suspended → active |
| orgs | GET | `/ops/api/orgs/:id/projects` | `orgs.ListOrgProjectsHandler` | org's projects |
| quotas | GET | `/ops/api/projects/:id/quota` | `quotas.GetProjectQuotaHandler` | effective quota + 30d peaks |
| quotas | PATCH | `/ops/api/projects/:id/quota` | `quotas.PatchProjectQuotaHandler` | update quota (optimistic `project_version`), invalidate cache, `INCR catalog:version` |
| users | GET | `/ops/api/users` | `users.SearchUsersHandler` | exact email search |
| users | POST | `/ops/api/users/:id/disable` | `users.DisableUserHandler` | disable + revoke all tenant sessions |
| users | POST | `/ops/api/users/:id/enable` | `users.EnableUserHandler` | enable |
| users | POST | `/ops/api/users/:id/reset-password` | `users.ResetUserPasswordHandler` | one-time reset link (1h, hashed) |

> All 22 endpoints are implemented (IMP-15) on top of the goctl-generated
> types/routes. Auth rules: `POST /auth/login` is the only public endpoint; the
> other 21 require the `__Host-ops_session` cookie (`AuthMiddleware`) and writes
> require `X-CSRF-Token` + matching Origin/Referer (`CSRFMiddleware`).

## Auth and sessions

- Login: `POST /auth/login` `{email, password}` → `200 {user{id,email}, csrf_token}` + `Set-Cookie: __Host-ops_session=<token>; Path=/; Max-Age=28800; HttpOnly; Secure; SameSite=Lax`. Failure: uniform `401 invalid_credentials`; 10 failures / 15m per (email, IP) → `429 too_many_attempts` + `Retry-After`.
- `GET /session` → `200 {user, csrf_token}`; missing/invalid session → `401 unauthenticated` (the `(ops)` layout redirects to `/ops/login`).
- `POST /auth/logout` (CSRF-protected write) revokes the ops session and clears the cookie (`Max-Age=0`); `200 {"status":"ok"}`.
- Session TTLs: idle 30m (sliding) / absolute 8h. `logout`, disabling the ops user, `opsctl ops-admin disable`, and `opsctl ops-admin reset-password` revoke immediately. Redis `ops_session:<sha256>` is the hot path, PG fallback when Redis is unavailable.

## Write semantics and errors

- **Optimistic locks**: `PATCH /models/:id` and `POST /models/:id/status` carry `version`; `PATCH /projects/:id/quota` carries `project_version`. Stale → `409 conflict`.
- **Model state machine**: `active ↔ disabled`, `active → deprecated`, `deprecated → active|retired`, `retired` terminal; illegal → `409 invalid_state_transition`; `→ retired` before `retire_notice_days` (default 30) after `deprecated_at` → `409 retire_too_early`. Entering `deprecated` records `deprecated_at`; restoring to `active` clears it.
- **pt 倍率**: `pt_multiplier_micro` is a non-negative integer micro-unit multiplier (`1000000` = `1.000000` list price, `0` = 不扣预算模型). Create defaults to `1000000`; negative → `400 validation_failed` param `pt_multiplier_micro`; edits go through `PATCH` with the `version` lock (stale → `409 conflict`), write `model.updated` with `pt_multiplier_micro` in `before`/`after`, and bump `catalog:version`.
- **Prices** are append-only: `POST /models/:id/prices` rejects a duplicate `effective_from` (`409 conflict`) and recomputes adjacent `[effective_from, effective_to)` intervals in the same transaction; amounts are non-negative integer micro-units per 1M tokens; `cache_write_price`/`reasoning_price` are nullable.
- **Org provisioning** returns `invite_link` + one-time `token`; reset-password returns `reset_link` + one-time `token`. Both plaintext tokens are shown once and never stored/audited.
- **`catalog:version`**: every model/price/quota write commits then `INCR catalog:version` (ADR-0012).
- **Quota**: `PATCH /projects/:id/quota` bumps `catalog:version` after commit so the gateway catalog snapshot (which carries the project quotas) refreshes; values take effect without interrupting in-flight requests.
- **Audit**: each write is in the same transaction as its `ops_audit_events` row; tenant-affecting ops dual-write `audit_events` (`actor=ops_admin:<opu_id>`).
- Pagination: `limit` default 50 / max 100, opaque base64url `cursor`, `{"items":[...],"next_cursor":...}`. Invalid `limit`/`cursor` → `400 validation_failed` with `param`.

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

Additional values in staging/prod (see `docs/operations/deployment.md` §3.2):
`OPS_SESSION_SECRET` (distinct from the console secret), `SITE_ORIGIN`,
`CONSOLE_BASE_URL`, `RETIRE_NOTICE_DAYS` (default 30); optional `Auth.CookieSecure`
(true), `Auth.IdleTTL` (30m), `Auth.AbsoluteTTL` (8h), `Auth.LoginMaxFailures`
(10), `Auth.LoginWindow` (15m).

## Regenerate

```sh
goctl api validate -api backend/ops-api/ops-api.api
goctl api go -api backend/ops-api/ops-api.api -dir backend/ops-api --style go_zero
```

## Error codes

`docs/architecture/ops-console.md` §4.3 adds `invalid_state_transition`,
`retire_too_early`, `conflict` to the shared envelope; the rest is shared with
the v1/console tables (`validation_failed`, `invalid_request`,
`unauthenticated`, `invalid_credentials`, `csrf_failed`, `not_found`,
`too_many_attempts`, `internal_error`).

## Example

```sh
# login (stores the __Host-ops_session cookie)
curl -sS -c /tmp/ops.cookies -X POST http://localhost:8082/ops/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"ops@example.com","password":"..."}'

# session + csrf token
CSRF=$(curl -sS -b /tmp/ops.cookies http://localhost:8082/ops/api/session | sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p')

# create a model (write requires X-CSRF-Token + Origin)
curl -sS -b /tmp/ops.cookies -X POST http://localhost:8082/ops/api/models \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -H 'Origin: http://localhost:3000' \
  -d '{"model_name":"gpt-x","provider":"openai","router_model_id":"openai/gpt-x","modalities":["text"],"context_window":128000,"max_output_tokens":4096}'
```

## Error response example

```json
{"error":{"message":"The state transition is not allowed.","type":"invalid_request_error","param":null,"code":"invalid_state_transition","request_id":"req_..."}}
```

## Testing

```sh
make test
make test-integration
```
