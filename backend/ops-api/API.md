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
| models | GET | `/ops/api/models` | `models.ListModelsHandler` | all-status models (status filter, `q`, cursor) + current price |
| models | POST | `/ops/api/models` | `models.CreateModelHandler` | create model (`status=active`) |
| models | GET | `/ops/api/models/:id` | `models.GetModelHandler` | detail + all price versions |
| models | PATCH | `/ops/api/models/:id` | `models.PatchModelHandler` | edit fields, optimistic lock `version`; `model_name` immutable |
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

> IMP-04 generates the handler/logic skeletons and types. The business logic is
> implemented in IMP-15; each logic file currently returns a `todo` stub.

## Configuration

`etc/ops-api.yaml` (env via `conf.UseEnv()`):

```yaml
Name: ops-api
Host: 0.0.0.0
Port: 8082
Mode: pro
DevServer:
  Port: 6060
  EnableMetrics: true
  EnablePprof: false
```

Additional values in staging/prod (see `docs/operations/deployment.md` §3.2):
`COOKIE_DOMAIN`, `SITE_ORIGIN`, `RETIRE_NOTICE_DAYS` (default 30).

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
curl -sS -X POST http://localhost:8082/ops/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"ops@example.com","password":"..."}'
```

## Testing

```sh
make test
make test-integration
```
